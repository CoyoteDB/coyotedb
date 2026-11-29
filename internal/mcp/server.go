// Package mcp is `coyote mcp`: a Model Context Protocol server over stdio
// for coding agents (Claude Code, Codex, Cursor and others). It runs on a
// computer of the cluster, asks the local agent for status and the
// application connection over the control channel, and reaches the
// database only through the client port, over TLS checked against the
// cluster CA (rule 11, D31): every tool that only reads as the read-only
// role pg.ReaderUser (D77; it cannot write, make objects, or end the
// app's sessions), the change tools as the application role. The one
// exception is
// creating a database user (the application role may not create roles):
// that logs in as the superuser on this computer's own PostgreSQL over
// 127.0.0.1, and only while this computer is the main node, like
// `coyote migrate` does for extensions (D47).
//
// Safe by default: every tool only reads unless the person turned changes
// on (`coyote mcp --allow-writes`, written by `coyote agent-setup
// --allow-writes`). Statements that delete data need an explicit
// confirmation argument even then. The server never edits the person's
// project files; it tells the AI which steps are the AI's own.
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"coyotedb.com/coyote/internal/brand"
)

// Options configure the server.
type Options struct {
	Backend     Backend
	AllowWrites bool
	Version     string
	// StartCommand starts this computer's node ("coyote up --data-dir X").
	StartCommand string
	// Log receives one line per tool call: the tool, the result, the time.
	// Never arguments or results (SQL and connection strings stay out).
	Log *slog.Logger
	// Container is "docker" or "podman" when this server runs in such a
	// container and the coding tool starts it with `docker exec -i`
	// (ContainerRuntime); the answers then speak of that (container.go).
	Container string
}

type server struct {
	b        Backend
	writes   bool
	startCmd string
	log      *slog.Logger
	// container: "docker", "podman" or "" (Options.Container).
	container string
}

// ServerName is the name the server gives in the handshake and the key
// agent-setup writes into tool configs.
const ServerName = "coyotedb"

// NewServer builds the MCP server with every tool and prompt.
func NewServer(o Options) *mcp.Server {
	s := &server{b: o.Backend, writes: o.AllowWrites, startCmd: o.StartCommand, log: o.Log, container: o.Container}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if s.startCmd == "" {
		s.startCmd = brand.Command + " up"
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: ServerName, Title: brand.Product, Version: o.Version},
		&mcp.ServerOptions{Instructions: s.instructions(), Capabilities: &mcp.ServerCapabilities{}})
	s.addTools(srv)
	s.addPrompts(srv)
	return srv
}

// Run serves one session over stdin/stdout until the client goes away.
func Run(ctx context.Context, o Options) error {
	return NewServer(o).Run(ctx, &mcp.StdioTransport{})
}

func (s *server) instructions() string {
	access := "Changes are OFF: you can look (status, schema, read-only SQL) but not change anything. If the person wants you to create databases or tables, tell them to " +
		s.turnOnWrites() + "."
	if s.writes {
		access = "Changes are ON: you may create databases and users and apply migrations. Always show the person what you will change and wait for a yes first."
	}
	return brand.Product + " is a PostgreSQL database that keeps running when a computer stops: several computers keep live copies, and one of them, the main computer, takes the writes. " +
		access + "\n\n" +
		"Rules: (1) To set up a project, first call plan_project_database with what you found in the project and show the plan to the person; only then apply_project_plan. " +
		"(2) Connection strings hold a password: put them only in the project's env file (for example .env), make sure that file is in .gitignore, and never commit it, print it in logs, or paste it into code. " +
		"(3) Statements that delete data (DROP, TRUNCATE, DELETE or UPDATE without WHERE) need the person's explicit yes; pass confirm_destructive only after they said yes, and offer make_backup first. " +
		"(4) When something fails, the answer says what to do next; relay it in plain words. " +
		"Words: 'main computer' is the computer that takes writes, 'copy' a computer that follows it live, 'witness' a small computer that holds no data and only helps the others agree."
}

// ---- results ----

// jsonResult returns v as indented JSON text for the AI to read.
func jsonResult(v any) (*mcp.CallToolResult, any, error) {
	// No HTML escaping: an AI copies text as it reads it, and a connection
	// string's "&" must not turn into "&" in an env file.
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	if err := e.Encode(v); err != nil {
		return nil, nil, err
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: strings.TrimSuffix(b.String(), "\n")}}}, nil, nil
}

// textResult returns plain text.
func textResult(s string) (*mcp.CallToolResult, any, error) {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}, nil, nil
}

// failText is a tool error: the AI sees it (IsError) and can tell the person.
type failText string

func (f failText) Error() string { return string(f) }

func fail(format string, a ...any) error { return failText(fmt.Sprintf(format, a...)) }

// handle wraps a typed handler: logs the call (name, outcome, time) and
// turns errors that are not already plain words into plain words.
func handle[In any](s *server, name string, h func(context.Context, In) (*mcp.CallToolResult, any, error)) mcp.ToolHandlerFor[In, any] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		start := time.Now()
		res, out, err := h(ctx, in)
		if err != nil {
			if _, ok := err.(failText); !ok {
				err = s.plainErr(err)
			}
			s.log.Info("tool", "name", name, "ok", false, "ms", time.Since(start).Milliseconds())
			return nil, nil, err
		}
		s.log.Info("tool", "name", name, "ok", true, "ms", time.Since(start).Milliseconds())
		return res, out, nil
	}
}

func ptr[T any](v T) *T { return &v }

// readTool and writeTool set the hints clients show (read-only, may
// delete).
func readTool(name, title, desc string) *mcp.Tool {
	return &mcp.Tool{Name: name, Title: title, Description: desc,
		Annotations: &mcp.ToolAnnotations{Title: title, ReadOnlyHint: true, OpenWorldHint: ptr(false)}}
}

func writeTool(name, title, desc string, destructive, idempotent bool) *mcp.Tool {
	return &mcp.Tool{Name: name, Title: title, Description: desc,
		Annotations: &mcp.ToolAnnotations{Title: title, DestructiveHint: ptr(destructive), IdempotentHint: idempotent, OpenWorldHint: ptr(false)}}
}

func (s *server) addTools(srv *mcp.Server) {
	off := ""
	if !s.writes {
		off = " Changes are OFF on this computer right now: this tool answers with how the person turns them on, and changes nothing."
	}
	mcp.AddTool(srv, readTool("status", "Cluster health",
		"Shows whether the database is healthy in plain words: which computer is the main computer (takes the writes), which computers keep copies, "+
			"and every problem with its code and the exact command that fixes it. Call it first, and whenever something fails."),
		handle(s, "status", s.status))
	mcp.AddTool(srv, readTool("explain_problem", "Explain a problem code",
		"Explains a problem code from status (for example address_gone): what it means, likely causes, and how to fix it. Without a code it lists every code."),
		handle(s, "explain_problem", s.explainProblem))
	mcp.AddTool(srv, readTool("list_databases", "List databases",
		"Lists the databases, who owns each, and its size."),
		handle(s, "list_databases", s.listDatabases))
	mcp.AddTool(srv, readTool("inspect_schema", "Inspect tables",
		"Describes the tables of one database: columns and their types, primary keys, indexes, foreign keys and other constraints, approximate row counts, and installed extensions. "+
			"Large schemas are cut at max_tables; pass schema or table to narrow it."),
		handle(s, "inspect_schema", s.inspectSchema))
	mcp.AddTool(srv, readTool("run_readonly_sql", "Run read-only SQL",
		"Runs ONE SQL statement that only reads (SELECT, WITH ... SELECT, SHOW, EXPLAIN) and returns the rows. The database itself refuses any change: "+
			"the statement runs in a read-only transaction that is always rolled back, with a time limit, and the answer is cut at max_rows rows or about 64 kB, "+
			"as a read-only login that may read every database but cannot change anything or end the app's connections. "+
			"Several statements at once are refused. To change data or tables use apply_migration."),
		handle(s, "run_readonly_sql", s.runReadonlySQL))
	mcp.AddTool(srv, readTool("get_connection_string", "Get the app's connection string",
		"Returns the connection string an application uses (the shared app user), with the exact env-file line. It contains a password: "+
			"write it only into the project's env file (for example .env), make sure that file is listed in .gitignore, and never commit it, log it or put it in code."),
		handle(s, "get_connection_string", s.getConnectionString))
	mcp.AddTool(srv, readTool("plan_project_database", "Plan a project's database",
		"Step 1 of setting up a project's database. Pass what you found in the project (framework, ORM, migration tool, env files, whether .gitignore covers them). "+
			"Returns a short step-by-step plan: which steps "+brand.Product+" does (create the database and its user) and which are yours (env file, ORM settings, migrations). "+
			"Changes nothing. Show the plan to the person and wait for a yes, then call apply_project_plan with the arguments the plan gives."),
		handle(s, "plan_project_database", s.planProject))

	mcp.AddTool(srv, writeTool("apply_project_plan", "Set up a project's database",
		"Step 2, after the person said yes to the plan from plan_project_database: creates the database and its own user (if they do not exist yet) and returns "+
			"the connection string and the exact env-file line, plus the steps that are yours to do in the project. It never edits project files."+off, false, false),
		handle(s, "apply_project_plan", s.applyProject))
	mcp.AddTool(srv, writeTool("create_database", "Create a database",
		"Creates an empty database (name: lower-case letters, digits and _). Only its owner, the users you create for it and this server's read-only tools can connect. Does nothing if it already exists."+off, false, true),
		handle(s, "create_database", s.createDatabase))
	mcp.AddTool(srv, writeTool("create_app_user", "Create a database user",
		"Creates a login for one application on one database, with only the rights it needs: access=owner (default: may change tables; right for an ORM that runs migrations), "+
			"read_write (data only) or read_only. Returns its connection string once: the password is not kept anywhere else, so write it into the env file right away. "+
			"Runs on the main computer only."+off, false, false),
		handle(s, "create_app_user", s.createAppUser))
	mcp.AddTool(srv, writeTool("apply_migration", "Apply a migration",
		"Runs SQL that changes tables or data, all in one transaction: if any statement fails, nothing is changed. "+
			"DESTRUCTIVE statements (DROP, TRUNCATE, DELETE or UPDATE without WHERE, dropping a column, DO blocks and CALL) are refused unless confirm_destructive is true: "+
			"show the person exactly what would be deleted, offer make_backup, and set it only after they said yes. Prefer the project's own migration tool when it has one."+off, true, false),
		handle(s, "apply_migration", s.applyMigration))
	mcp.AddTool(srv, writeTool("make_backup", "Make a backup now",
		"Starts a full backup of the database now, to where backups are set to go. The database keeps running while it is made."+off, false, false),
		handle(s, "make_backup", s.makeBackup))
}

func (s *server) needWrites(tool string) error {
	if !s.writes {
		return failText(s.writesOffMsg(tool))
	}
	return nil
}
