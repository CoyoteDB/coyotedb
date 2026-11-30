//go:build integration

// Integration tests for M7's agent kit: `coyote mcp` driven by the official
// MCP Go SDK client over stdio (exactly as a coding tool starts it),
// against a real cluster (two data nodes and a witness) of real agents
// and real PostgreSQL on localhost. Nothing is mocked. Every wait is a
// poll with a deadline. Passwords are never logged by these tests.
package integration

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// mcpSession starts `coyote mcp` for data folder dir and connects to it.
func mcpSession(t *testing.T, dir string, writes bool) *mcp.ClientSession {
	t.Helper()
	args := []string{"mcp", "--data-dir", dir}
	if writes {
		args = append(args, "--allow-writes")
	}
	cmd := exec.Command(coyoteBin, args...)
	cmd.Env = withoutPGEnv()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "itest", Version: "1"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatalf("start coyote mcp: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// mcpCall calls a tool and returns its text and whether it is an error
// result. A protocol error fails the test.
func mcpCall(t *testing.T, cs *mcp.ClientSession, tool string, args map[string]any) (string, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: protocol error: %v", tool, err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

// mcpOK calls a tool that must succeed and decodes its JSON answer.
func mcpOK(t *testing.T, cs *mcp.ClientSession, tool string, args map[string]any, out any) string {
	t.Helper()
	text, isErr := mcpCall(t, cs, tool, args)
	if isErr {
		t.Fatalf("%s failed: %s", tool, text)
	}
	if out != nil {
		if err := json.Unmarshal([]byte(text), out); err != nil {
			t.Fatalf("%s: not JSON: %v\n%s", tool, err, text)
		}
	}
	return text
}

// mcpRefused calls a tool that must fail and checks its words.
func mcpRefused(t *testing.T, cs *mcp.ClientSession, tool string, args map[string]any, want ...string) string {
	t.Helper()
	text, isErr := mcpCall(t, cs, tool, args)
	if !isErr {
		t.Fatalf("%s %v was not refused: %s", tool, args, text)
	}
	for _, w := range append(want, "Next") {
		if !strings.Contains(text, w) {
			t.Fatalf("%s %v: answer lacks %q:\n%s", tool, args, w, text)
		}
	}
	return text
}

func pgConnect(u string) (*pgx.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return pgx.Connect(ctx, u)
}

func pgCode(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Code
	}
	return ""
}

type mcpConn struct {
	URL        string `json:"connection_string"`
	SingleHost string `json:"single_host_connection_string"`
	EnvLine    string `json:"env_line"`
	CAFile     string `json:"ca_file"`
}

type mcpUser struct {
	User    string  `json:"user"`
	Created bool    `json:"created"`
	Checked string  `json:"login_checked"`
	Conn    mcpConn `json:"connection"`
}

type mcpQuery struct {
	Columns   []string    `json:"columns"`
	Rows      [][]*string `json:"rows"`
	Truncated bool        `json:"truncated"`
}

func (q mcpQuery) cell(r, c int) string {
	if r >= len(q.Rows) || c >= len(q.Rows[r]) || q.Rows[r][c] == nil {
		return "<null>"
	}
	return *q.Rows[r][c]
}

type mcpStatus struct {
	Summary   string `json:"summary"`
	MainNode  string `json:"main_node"`
	Computers []struct {
		Name      string `json:"name"`
		Reachable bool   `json:"reachable"`
	} `json:"computers"`
	Problems []struct {
		Code string `json:"code"`
	} `json:"problems"`
	AgentAccess string `json:"agent_access"`
}

func queryOne(t *testing.T, c *pgx.Conn, sql string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var s string
	if err := c.QueryRow(ctx, sql).Scan(&s); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return s
}

func execErr(c *pgx.Conn, sql string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err := c.Exec(ctx, sql)
	return err
}

// TestMCPAgentKit: the whole agent kit on one cluster (node-a main, node-b
// copy, a witness): handshake, tools, status, schema, read-only SQL that
// the database enforces, write tools off by default, then on: database,
// users that can do only what they should, migrations with the
// destructive-statement confirmation, the plan/apply flow; and a failover
// with a session open on the copy, which reports it in plain words and
// works again after.
func TestMCPAgentKit(t *testing.T) {
	root := t.TempDir()
	a, b := newCNode(t, root, "node-a"), newCNode(t, root, "node-b")
	w := newWitness(t, root, "wit")
	a.bootstrap()
	b.join(a)
	w.join(a)
	syncFull(t, a, b)
	var secrets []string // every password handed out, for the log check

	// Not a member, and a member whose agent is not running: plain words
	// with the command to run.
	lone := mcpSession(t, filepath.Join(root, "not-a-member"), false)
	mcpRefused(t, lone, "status", nil, "no CoyoteDB database set up", "coyote setup", "coyote join")

	ro := mcpSession(t, a.dir, false)
	init := ro.InitializeResult()
	if init.ServerInfo.Name != "coyotedb" || !strings.Contains(init.Instructions, "Changes are OFF") {
		t.Fatalf("initialize: %+v", init.ServerInfo)
	}
	ctx := context.Background()
	tools := map[string]bool{}
	for tl, err := range ro.Tools(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		tools[tl.Name] = tl.Annotations != nil && tl.Annotations.ReadOnlyHint
	}
	for _, n := range []string{"status", "explain_problem", "list_databases", "inspect_schema", "run_readonly_sql", "get_connection_string", "plan_project_database"} {
		if ro, ok := tools[n]; !ok || !ro {
			t.Fatalf("tool %s missing or not read-only (%v)", n, tools)
		}
	}
	for _, n := range []string{"create_database", "create_app_user", "apply_migration", "make_backup", "apply_project_plan"} {
		if ro, ok := tools[n]; !ok || ro {
			t.Fatalf("write tool %s missing or marked read-only", n)
		}
	}

	var st mcpStatus
	waitFor(t, 60*time.Second, "status healthy with node-a main", func() bool {
		st = mcpStatus{}
		text, isErr := mcpCall(t, ro, "status", nil)
		return !isErr && json.Unmarshal([]byte(text), &st) == nil && st.MainNode == "node-a" && len(st.Computers) == 3 && strings.HasPrefix(st.Summary, "Healthy")
	})
	if !strings.HasPrefix(st.AgentAccess, "read-only") {
		t.Fatalf("access %q", st.AgentAccess)
	}
	if text, _ := mcpCall(t, ro, "explain_problem", map[string]any{"code": "no_main"}); !strings.Contains(text, "no_main") || !strings.Contains(text, "Fix:") {
		t.Fatalf("explain: %s", text)
	}

	// A table with data, made by the app role directly (as an app would).
	var ci struct {
		URL      string `json:"url"`
		Password string `json:"password"`
	}
	a.cliJSON(&ci, "conninfo", "--json")
	secrets = append(secrets, ci.Password)
	appConn, err := pgConnect(ci.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer appConn.Close(ctx)
	mustExec(t, appConn, "CREATE TABLE notes (id int PRIMARY KEY, body text NOT NULL, owner_id int)")
	mustExec(t, appConn, "INSERT INTO notes SELECT g, 'note ' || g, g % 3 FROM generate_series(1, 300) g")
	mustExec(t, appConn, "CREATE INDEX notes_owner ON notes (owner_id)")
	mustExec(t, appConn, "CREATE TABLE owners (id int PRIMARY KEY)")
	mustExec(t, appConn, "INSERT INTO owners VALUES (0), (1), (2)")
	mustExec(t, appConn, "ALTER TABLE notes ADD CONSTRAINT notes_owner_fk FOREIGN KEY (owner_id) REFERENCES owners (id)")
	mustExec(t, appConn, "CREATE FUNCTION add_note(i int) RETURNS int LANGUAGE sql AS 'INSERT INTO notes VALUES (i, ''sneaky'', 0) RETURNING id'")
	mustExec(t, appConn, "CREATE SEQUENCE ticket")

	// Schema inspection: columns, types, keys, indexes, foreign keys.
	var schema struct {
		Tables []struct {
			Name    string `json:"name"`
			Columns []struct {
				Name, Type string
				Nullable   bool
			} `json:"columns"`
			Indexes     []string `json:"indexes"`
			Constraints []string `json:"constraints"`
		} `json:"tables"`
		Extensions []string `json:"extensions"`
	}
	mcpOK(t, ro, "inspect_schema", map[string]any{"table": "notes"}, &schema)
	if len(schema.Tables) != 1 || len(schema.Tables[0].Columns) != 3 || schema.Tables[0].Columns[1].Type != "text" || schema.Tables[0].Columns[1].Nullable {
		t.Fatalf("schema: %+v", schema)
	}
	joined := strings.Join(append(schema.Tables[0].Indexes, schema.Tables[0].Constraints...), "\n")
	for _, want := range []string{"notes_owner", "PRIMARY KEY (id)", "FOREIGN KEY (owner_id) REFERENCES owners(id)"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("schema lacks %q:\n%s", want, joined)
		}
	}
	// A table PostgreSQL has not counted yet (no ANALYZE, autovacuum off
	// for it): no approx_rows (a 0 reads as empty to an AI; seen with
	// Claude Code), but a note that says how to count; after ANALYZE the estimate.
	mustExec(t, appConn, "CREATE TABLE fresh (id int) WITH (autovacuum_enabled = false)")
	mustExec(t, appConn, "INSERT INTO fresh SELECT generate_series(1, 5)")
	var counted struct {
		Tables []struct {
			Rows *int64 `json:"approx_rows"`
			Note string `json:"approx_rows_note"`
		} `json:"tables"`
	}
	mcpOK(t, ro, "inspect_schema", map[string]any{"table": "fresh"}, &counted)
	if len(counted.Tables) != 1 || counted.Tables[0].Rows != nil || !strings.Contains(counted.Tables[0].Note, "count(*)") {
		t.Fatalf("uncounted table: %+v", counted)
	}
	mustExec(t, appConn, "ANALYZE fresh")
	counted.Tables = nil
	mcpOK(t, ro, "inspect_schema", map[string]any{"table": "fresh"}, &counted)
	if len(counted.Tables) != 1 || counted.Tables[0].Rows == nil || *counted.Tables[0].Rows != 5 || counted.Tables[0].Note != "" {
		t.Fatalf("counted table: %+v", counted)
	}
	mustExec(t, appConn, "DROP TABLE fresh")

	text := mcpOK(t, ro, "list_databases", nil, nil)
	if !strings.Contains(text, `"name": "app"`) {
		t.Fatalf("list_databases: %s", text)
	}

	// Read-only SQL works, over TLS as the read-only role (never the app
	// role, D77), and is bounded.
	var q mcpQuery
	mcpOK(t, ro, "run_readonly_sql", map[string]any{"sql": "SELECT current_user, (SELECT ssl FROM pg_stat_ssl WHERE pid = pg_backend_pid())::text, count(*)::text FROM notes"}, &q)
	if q.cell(0, 0) != "coyote_reader" || q.cell(0, 1) != "true" || q.cell(0, 2) != "300" {
		t.Fatalf("query: %+v", q)
	}
	q = mcpQuery{}
	mcpOK(t, ro, "run_readonly_sql", map[string]any{"sql": "SELECT g, repeat('x', 1000) FROM generate_series(1, 100000) g", "max_rows": 5000}, &q)
	if !q.Truncated || len(q.Rows) >= 2000 || len(q.Rows) == 0 {
		t.Fatalf("not bounded: %d rows, truncated %v", len(q.Rows), q.Truncated)
	}
	mcpRefused(t, ro, "run_readonly_sql", map[string]any{"sql": "SELECT pg_sleep(30)", "timeout_seconds": 1}, "too long")

	// Writes through run_readonly_sql: the database refuses every one.
	for _, c := range []struct{ sql, want string }{
		{"INSERT INTO notes VALUES (1000, 'x', 0)", "refused"},
		{"WITH n AS (INSERT INTO notes VALUES (1001, 'x', 0) RETURNING id) SELECT * FROM n", "refused"},
		{"SET TRANSACTION READ WRITE", "refused"},
		{"SELECT add_note(1002)", "refused"},
		{"SELECT nextval('ticket')", "permission denied for sequence"}, // the reader may not use it at all
		{"UPDATE notes SET body = 'gone'", "refused"},
		{"DROP TABLE notes", "refused"},
		{"COMMIT", ""},
		{"SELECT 1; INSERT INTO notes VALUES (1003, 'x', 0)", "one statement"},
		{"SET TRANSACTION READ WRITE; INSERT INTO notes VALUES (1004, 'x', 0)", "one statement"},
	} {
		text, isErr := mcpCall(t, ro, "run_readonly_sql", map[string]any{"sql": c.sql})
		if c.want == "" { // COMMIT ends the read-only transaction and does nothing else
			continue
		}
		if !isErr || !strings.Contains(text, c.want) {
			t.Fatalf("%q: error=%v %s", c.sql, isErr, text)
		}
	}
	if got := queryOne(t, appConn, "SELECT count(*)::text || ':' || count(*) FILTER (WHERE body <> 'note ' || id)::text FROM notes"); got != "300:0" {
		t.Fatalf("a read-only call changed data: %s", got)
	}
	if got := queryOne(t, appConn, "SELECT last_value::text || is_called::text FROM ticket"); got != "1false" {
		t.Fatalf("the sequence moved: %s", got)
	}

	// Write tools are refused with changes off, and change nothing.
	for tool, args := range map[string]map[string]any{
		"create_database":    {"name": "shop"},
		"create_app_user":    {"database": "app", "access": "read_only"},
		"apply_migration":    {"database": "app", "sql": "CREATE TABLE should_not (id int)"},
		"make_backup":        {},
		"apply_project_plan": {"database": "shop"},
	} {
		mcpRefused(t, ro, tool, args, "Nothing was changed", "agent-setup --allow-writes")
	}
	if got := queryOne(t, appConn, "SELECT (count(*) FILTER (WHERE datname = 'shop'))::text || (to_regclass('should_not') IS NULL)::text FROM pg_database"); got != "0true" {
		t.Fatalf("a refused write changed something: %s", got)
	}

	// Changes on.
	rw := mcpSession(t, a.dir, true)
	var cdb struct {
		Created bool `json:"created"`
	}
	mcpOK(t, rw, "create_database", map[string]any{"name": "shop"}, &cdb)
	if !cdb.Created {
		t.Fatal("shop not created")
	}
	cdb.Created = true
	mcpOK(t, rw, "create_database", map[string]any{"name": "shop"}, &cdb)
	if cdb.Created {
		t.Fatal("second create_database is not a no-op")
	}
	mcpRefused(t, rw, "create_database", map[string]any{"name": "Bad-Name"}, "lower-case")

	var owner mcpUser
	mcpOK(t, rw, "create_app_user", map[string]any{"database": "shop"}, &owner)
	if owner.User != "shop_app" || !owner.Created || !strings.HasPrefix(owner.Checked, "yes") || !strings.Contains(owner.Conn.URL, "sslmode=verify-full") {
		t.Fatalf("owner user: %+v", owner.Checked)
	}
	ownerPW, _ := url.Parse(owner.Conn.URL)
	pw, _ := ownerPW.User.Password()
	secrets = append(secrets, pw)
	mcpRefused(t, rw, "create_app_user", map[string]any{"database": "shop"}, "already exists", "reset_password")
	mcpRefused(t, rw, "create_app_user", map[string]any{"database": "app", "user": "app_owner", "access": "owner"}, "shared")
	mcpRefused(t, rw, "create_app_user", map[string]any{"database": "shop", "user": "app", "access": "read_only"}, "system uses")

	// The owner's connection string really connects over TLS, as that user,
	// through the client port, and may change its own database only.
	oc, err := pgConnect(owner.Conn.URL)
	if err != nil {
		t.Fatalf("owner connection string does not connect: %v", err)
	}
	defer oc.Close(ctx)
	if got := queryOne(t, oc, "SELECT current_user || ':' || current_database() || ':' || (SELECT ssl FROM pg_stat_ssl WHERE pid = pg_backend_pid())::text || ':' || (SELECT rolsuper FROM pg_roles WHERE rolname = current_user)::text"); got != "shop_app:shop:true:false" {
		t.Fatalf("owner session: %s", got)
	}
	mustExec(t, oc, "CREATE TABLE direct (id int)")
	single, err := pgConnect(owner.Conn.SingleHost)
	if err != nil {
		t.Fatalf("single-host form does not connect: %v", err)
	}
	single.Close(ctx)
	ownerOnApp, _ := url.Parse(owner.Conn.URL)
	ownerOnApp.Path = "/app"
	if c, err := pgConnect(ownerOnApp.String()); err == nil {
		if e := execErr(c, "SELECT count(*) FROM notes"); pgCode(e) != "42501" {
			t.Fatalf("shop_app read another database's table: %v", e)
		}
		if e := execErr(c, "CREATE TABLE intruder (id int)"); pgCode(e) != "42501" {
			t.Fatalf("shop_app created a table in another database: %v", e)
		}
		c.Close(ctx)
	}

	// Migration: all in one transaction, objects owned by the database's
	// owner; a failing one changes nothing.
	var mig struct {
		Applied bool   `json:"applied"`
		AsUser  string `json:"ran_as"`
	}
	mcpOK(t, rw, "apply_migration", map[string]any{"database": "shop", "sql": `
		CREATE TABLE products (id bigserial PRIMARY KEY, name text NOT NULL, price numeric(10,2));
		CREATE INDEX products_name ON products (name);
		INSERT INTO products (name, price) VALUES ('tea', 3.5), ('cake', 4), ('jam', 2.25);`}, &mig)
	if !mig.Applied || mig.AsUser != "shop_app" {
		t.Fatalf("migration: %+v", mig)
	}
	if got := queryOne(t, oc, "SELECT tableowner FROM pg_tables WHERE tablename = 'products'"); got != "shop_app" {
		t.Fatalf("products owned by %s", got)
	}
	mcpRefused(t, rw, "apply_migration", map[string]any{"database": "shop", "sql": "CREATE TABLE half (id int); INSERT INTO missing VALUES (1)"}, "rolled back")
	mcpRefused(t, rw, "apply_migration", map[string]any{"database": "shop", "sql": "BEGIN; CREATE TABLE x (id int); COMMIT;"}, "BEGIN")
	if got := queryOne(t, oc, "SELECT (to_regclass('half') IS NULL)::text"); got != "true" {
		t.Fatal("a failed migration left a table")
	}

	// Destructive statements: refused without the confirmation, nothing
	// changes; applied with it.
	for _, sql := range []string{"DELETE FROM products", "DROP TABLE products", "TRUNCATE products", "UPDATE products SET price = 0",
		"ALTER TABLE products DROP COLUMN price", "WITH d AS (DELETE FROM products RETURNING 1) SELECT count(*) FROM d"} {
		mcpRefused(t, rw, "apply_migration", map[string]any{"database": "shop", "sql": sql}, "Nothing was changed", "confirm_destructive")
	}
	if got := queryOne(t, oc, "SELECT count(*)::text FROM products"); got != "3" {
		t.Fatalf("refused destructive SQL changed data: %s rows", got)
	}
	mcpOK(t, rw, "apply_migration", map[string]any{"database": "shop", "sql": "DELETE FROM products WHERE name = 'jam'"}, nil)
	mcpOK(t, rw, "apply_migration", map[string]any{"database": "shop", "sql": "DROP TABLE direct", "confirm_destructive": true}, nil)
	if got := queryOne(t, oc, "SELECT count(*)::text || (to_regclass('direct') IS NULL)::text FROM products"); got != "2true" {
		t.Fatalf("after confirmed changes: %s", got)
	}
	mcpOK(t, rw, "apply_migration", map[string]any{"database": "shop", "sql": "CREATE INDEX CONCURRENTLY products_price ON products (price)", "in_transaction": false}, nil)

	// A read-only user: reads, and the database refuses its writes; tables
	// made later are readable too.
	var reader mcpUser
	mcpOK(t, rw, "create_app_user", map[string]any{"database": "shop", "user": "shop_reader", "access": "read_only"}, &reader)
	ru, _ := url.Parse(reader.Conn.URL)
	rpw, _ := ru.User.Password()
	secrets = append(secrets, rpw)
	rc, err := pgConnect(reader.Conn.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close(ctx)
	if got := queryOne(t, rc, "SELECT count(*)::text FROM products"); got != "2" {
		t.Fatal(got)
	}
	for _, sql := range []string{"INSERT INTO products (name) VALUES ('x')", "UPDATE products SET price = 1 WHERE id = 1", "DELETE FROM products WHERE id = 1", "CREATE TABLE r (id int)", "DROP TABLE products"} {
		if e := execErr(rc, sql); pgCode(e) != "42501" {
			t.Fatalf("shop_reader: %s: %v", sql, e)
		}
	}
	mcpOK(t, rw, "apply_migration", map[string]any{"database": "shop", "sql": "CREATE TABLE later (id int); INSERT INTO later VALUES (7)"}, nil)
	if got := queryOne(t, rc, "SELECT id::text FROM later"); got != "7" {
		t.Fatal(got)
	}
	// A new password only for a user this tool made, and only when asked.
	var again mcpUser
	mcpOK(t, rw, "create_app_user", map[string]any{"database": "shop", "user": "shop_reader", "reset_password": true}, &again)
	nu, _ := url.Parse(again.Conn.URL)
	npw, _ := nu.User.Password()
	secrets = append(secrets, npw)
	if again.Created || npw == rpw {
		t.Fatal("reset_password did not give a new password")
	}
	if c, err := pgConnect(reader.Conn.URL); err == nil || pgCode(err) != "28P01" {
		if c != nil {
			c.Close(ctx)
		}
		t.Fatalf("the old password still works: %v", err)
	}

	// The plan/apply flow: plan (changes nothing), apply, connect with the
	// env line's value. Another project's user cannot reach shop.
	var plan struct {
		Database  string         `json:"database"`
		ApplyArgs map[string]any `json:"apply_project_plan_arguments"`
		Steps     []struct {
			Who string `json:"who"`
		} `json:"steps"`
		CanApply bool `json:"can_apply_now"`
	}
	mcpOK(t, rw, "plan_project_database", map[string]any{"project_name": "Blog Engine", "orm": "pgx", "env_files": []string{".env"}, "migration_tool": "goose"}, &plan)
	if plan.Database != "blog_engine" || !plan.CanApply || len(plan.Steps) < 6 {
		t.Fatalf("plan: %+v", plan)
	}
	if got := queryOne(t, appConn, "SELECT count(*)::text FROM pg_database WHERE datname = 'blog_engine'"); got != "0" {
		t.Fatal("the plan changed something")
	}
	var applied struct {
		DatabaseCreated bool     `json:"database_created"`
		User            string   `json:"user"`
		Conn            mcpConn  `json:"connection"`
		YourSteps       []string `json:"your_steps"`
	}
	mcpOK(t, rw, "apply_project_plan", plan.ApplyArgs, &applied)
	if !applied.DatabaseCreated || applied.User != "blog_engine_app" || !strings.HasPrefix(applied.Conn.EnvLine, `DATABASE_URL="postgresql://blog_engine_app:`) || len(applied.YourSteps) == 0 {
		t.Fatalf("apply: %+v", applied.YourSteps)
	}
	envURL := strings.TrimSuffix(strings.TrimPrefix(applied.Conn.EnvLine, `DATABASE_URL="`), `"`)
	bu, _ := url.Parse(envURL)
	bpw, _ := bu.User.Password()
	secrets = append(secrets, bpw)
	bc, err := pgConnect(envURL)
	if err != nil {
		t.Fatalf("env line does not connect: %v", err)
	}
	mustExec(t, bc, "CREATE TABLE posts (id int PRIMARY KEY)")
	bc.Close(ctx)
	bu.Path = "/shop"
	if c, err := pgConnect(bu.String()); err == nil || pgCode(err) != "42501" {
		if c != nil {
			c.Close(ctx)
		}
		t.Fatalf("blog_engine_app connected to shop: %v", err)
	}
	if text := mcpOK(t, rw, "make_backup", nil, nil); text == "" {
		t.Fatal("make_backup: empty answer")
	}

	// Failover with a session open on the copy: while node-a is gone the
	// answers say so in plain words; after it, node-b is the main node
	// and the same session works.
	onB := mcpSession(t, b.dir, false)
	mcpOK(t, onB, "status", nil, nil)
	// The harness checks that nothing naming node-a's folder runs after
	// the kill: our MCP processes for node-a end first (as when the
	// coding tool on that computer is closed).
	for _, cs := range []*mcp.ClientSession{ro, rw} {
		if err := cs.Close(); err != nil {
			t.Logf("close session: %v", err)
		}
	}
	start := time.Now()
	a.killAgent()
	sawPlain := false
	waitFor(t, 90*time.Second, "status on node-b to name node-b the main node", func() bool {
		st = mcpStatus{}
		text, isErr := mcpCall(t, onB, "status", nil)
		if isErr {
			sawPlain = sawPlain || strings.Contains(text, "Next")
			return false
		}
		if json.Unmarshal([]byte(text), &st) != nil {
			return false
		}
		if st.MainNode != "node-b" {
			sawPlain = sawPlain || st.Summary != ""
			return false
		}
		return true
	})
	t.Logf("node-b named main %s after the kill; summary: %s", time.Since(start).Round(time.Millisecond), st.Summary)
	if !sawPlain && len(st.Problems) == 0 {
		t.Fatalf("status never said anything about node-a being gone: %+v", st)
	}
	waitFor(t, 60*time.Second, "read-only SQL on the new main node", func() bool {
		q = mcpQuery{}
		text, isErr := mcpCall(t, onB, "run_readonly_sql", map[string]any{"database": "shop", "sql": "SELECT count(*)::text, pg_is_in_recovery()::text FROM products"})
		if isErr {
			if !strings.Contains(text, "Next") {
				t.Fatalf("an error without a next step: %s", text)
			}
			return false
		}
		return json.Unmarshal([]byte(text), &q) == nil && q.cell(0, 0) == "2" && q.cell(0, 1) == "false"
	})
	// The killed node's own data folder: not running, with the command.
	onA := mcpSession(t, a.dir, false)
	mcpRefused(t, onA, "status", nil, "not running", "coyote up")
	_ = onA.Close()
	_ = onB.Close()

	// No password reached a log: agents', PostgreSQL's, mcp.log.
	for _, n := range []*cnode{a, b, w} {
		_ = filepath.WalkDir(filepath.Join(n.dir, "logs"), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			body, _ := os.ReadFile(p)
			for _, s := range secrets {
				if s != "" && strings.Contains(string(body), s) {
					t.Errorf("a password appears in %s", p)
				}
			}
			return nil
		})
	}
	if _, err := os.Stat(filepath.Join(a.dir, "logs", "mcp.log")); err != nil {
		t.Errorf("no mcp.log: %v", err)
	}
	stopAll(b, w)
}
