package mcp

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"coyotedb.com/coyote/internal/agent"
	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/pg"
)

// ---- status ----

type statusIn struct{}

type computerOut struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"` // data or witness
	Doing       string `json:"doing"`
	Reachable   bool   `json:"reachable"`
	This        bool   `json:"this_computer,omitempty"`
	Replication string `json:"replication,omitempty"`
	Behind      string `json:"behind,omitempty"`
}

type problemOut struct {
	Code     string   `json:"code"`
	Severity string   `json:"severity"`
	Node     string   `json:"computer,omitempty"`
	Summary  string   `json:"summary"`
	Fix      string   `json:"fix,omitempty"`
	Commands []string `json:"commands,omitempty"`
}

type statusOut struct {
	Summary     string        `json:"summary"`
	Healthy     bool          `json:"healthy"`
	MainNode    string        `json:"main_node"`
	Computers   []computerOut `json:"computers"`
	Copies      string        `json:"copies,omitempty"`
	Failover    string        `json:"automatic_failover,omitempty"`
	WritesWait  bool          `json:"writes_wait"`
	Problems    []problemOut  `json:"problems"`
	Notes       []string      `json:"notes,omitempty"`
	Backups     string        `json:"backups,omitempty"`
	AgentAccess string        `json:"agent_access"`
	Next        string        `json:"next"`
}

func (s *server) status(ctx context.Context, _ statusIn) (*mcp.CallToolResult, any, error) {
	st, err := s.b.Status(ctx)
	if err != nil {
		return nil, nil, err
	}
	return jsonResult(s.statusView(st))
}

func (s *server) statusView(st agent.Status) statusOut {
	o := statusOut{MainNode: st.Cluster.PrimaryName, Copies: st.Health.Copies, Failover: st.Health.Failover, WritesWait: st.Health.WritesWait,
		Problems: []problemOut{}, Computers: []computerOut{}}
	o.AgentAccess = "read-only (changes are off)"
	if s.writes {
		o.AgentAccess = "read and write (changes are on; destructive statements still need the person's yes)"
	}
	for _, n := range st.Nodes {
		c := computerOut{Name: n.Name, Kind: n.Role, Reachable: n.Reachable, This: n.This, Replication: n.Replication}
		c.Doing = "not reachable"
		if n.Report != nil {
			c.Doing = doing(*n.Report)
		}
		if n.LagBytes > 0 && n.Replication != "" {
			c.Behind = fmt.Sprintf("%d bytes", n.LagBytes)
		}
		o.Computers = append(o.Computers, c)
	}
	for _, p := range st.Problems {
		o.Problems = append(o.Problems, problemOut{Code: p.Code, Severity: p.Severity, Node: p.Node, Summary: p.Summary, Fix: p.Fix, Commands: p.Commands})
	}
	for _, w := range st.Warnings {
		dup := false
		for _, p := range st.Problems {
			dup = dup || p.Summary == w
		}
		if !dup {
			o.Notes = append(o.Notes, w)
		}
	}
	if b := st.Backup; b != nil {
		switch {
		case !b.Enabled:
			o.Backups = fmt.Sprintf("Backups are off. `%s backup on` turns them on.", brand.Command)
		case b.Problem != "":
			o.Backups = b.Problem
		case b.LastBackup != nil:
			o.Backups = "On. Last full backup: " + b.LastBackup.ID + "."
		default:
			o.Backups = "On, no full backup made yet."
		}
	}
	nProblems := 0
	for _, p := range st.Problems {
		if p.Severity == "problem" {
			nProblems++
		}
	}
	switch {
	case st.Waiting != nil:
		o.Summary = "This computer has not reached the other computers since it started, so nothing about the database is known yet."
		o.Next = "Check that the other computers are on and reachable; the problems below say which addresses were tried."
	case st.Cluster.PrimaryName == "":
		o.Summary = "No computer is the main one right now, so the database does not take writes. The computers may be choosing a new one."
		o.Next = "Call status again in a few seconds; if it stays like this, follow the commands in problems."
	case len(st.Problems) == 0:
		o.Healthy = true
		o.Summary = fmt.Sprintf("Healthy. The main computer is %s.", st.Cluster.PrimaryName)
		if st.Health.Copies != "" {
			o.Summary += " " + st.Health.Copies
		}
		o.Next = "Nothing to do."
	default:
		o.Summary = fmt.Sprintf("The main computer is %s, with %d thing(s) that need attention: %s", st.Cluster.PrimaryName, len(st.Problems), st.Problems[0].Summary)
		o.Healthy = nProblems == 0
		o.Next = "Tell the person what the problems say and the command that fixes each; explain_problem gives the long form of a code."
	}
	if st.Health.WritesWait {
		o.Summary += " Writes are waiting for a copy right now."
	}
	return o
}

func doing(r agent.NodeReport) string {
	switch r.State {
	case "primary":
		return "main computer (takes the writes)"
	case "standby":
		if r.PG != nil && r.PG.Streaming {
			return "copy, following live"
		}
		return "copy, not following right now"
	case "witness":
		return "witness (votes, keeps no data)"
	case "cloning":
		if r.Progress != nil {
			return fmt.Sprintf("copying the data (%d%%)", *r.Progress)
		}
		return "copying the data"
	case "", "starting":
		return "starting"
	case "waiting":
		if r.Marker != "" {
			return "stopped, will come back as a copy"
		}
		if r.Message != "" {
			return "waiting: " + r.Message
		}
		return "waiting"
	case "needs-attention":
		if r.Message != "" {
			return "needs attention: " + r.Message
		}
		return "needs attention"
	}
	return r.State
}

// ---- explain_problem ----

type explainIn struct {
	Code string `json:"code,omitempty" jsonschema:"a problem code from status, for example address_gone; leave empty to list every code"`
}

func (s *server) explainProblem(_ context.Context, in explainIn) (*mcp.CallToolResult, any, error) {
	code := strings.TrimSpace(in.Code)
	if code == "" {
		var b strings.Builder
		b.WriteString("Problem codes (explain_problem with a code gives the long form):\n\n")
		for _, c := range agent.ProblemCodes() {
			fmt.Fprintf(&b, "- %s: %s\n", c.Code, c.Title)
		}
		return textResult(b.String())
	}
	c, ok := agent.LookupCode(code)
	if !ok {
		return nil, nil, fail("There is no problem code %q. Next: call explain_problem without a code to list them, or status to see the current ones.", code)
	}
	return textResult(agent.ExplainText(c))
}

// ---- connections ----

// appConn opens the application role on database db (default: app).
func (s *server) appConn(ctx context.Context, db string) (*pgx.Conn, agent.ConnInfo, error) {
	ci, err := s.b.ConnInfo(ctx)
	if err != nil {
		return nil, ci, err
	}
	if ci.Pending {
		return nil, ci, fail("The database is not ready yet: %s. Next: wait a few seconds and try again; status shows the progress.", ci.Note)
	}
	if db == "" {
		db = pg.AppDatabase
	}
	cfg, err := appConfig(ci, db)
	if err != nil {
		return nil, ci, err
	}
	conn, err := openApp(ctx, cfg)
	if err != nil {
		switch sqlState(err) {
		case "3D000":
			return nil, ci, fail("There is no database named %q. Next: call list_databases to see the names, or create_database to make it.", db)
		case "42501":
			return nil, ci, fail("The app user may not connect to database %q (it belongs to another user). Next: use a database the app user owns; list_databases shows the owners.", db)
		}
		return nil, ci, err
	}
	return conn, ci, nil
}

// readerConn opens the read-only role (pg.ReaderUser, D77) on database
// db (default: app). Every tool that only reads uses it, never the app
// role: the reader may read every table but cannot write, make objects,
// or end or cancel the app's sessions. Without it (a main computer on an
// older release) the tools stop with what to do; they never fall back to
// the app role.
func (s *server) readerConn(ctx context.Context, db string) (*pgx.Conn, error) {
	ci, err := s.b.ReaderInfo(ctx)
	if err != nil {
		return nil, err
	}
	if ci.Pending {
		return nil, fail("The database is not ready yet: %s. Next: wait a few seconds and try again; status shows the progress.", ci.Note)
	}
	if db == "" {
		db = pg.AppDatabase
	}
	cfg, err := appConfig(ci, db)
	if err != nil {
		return nil, err
	}
	conn, err := openApp(ctx, cfg)
	if err == nil {
		return conn, nil
	}
	switch sqlState(err) {
	case "3D000":
		return nil, fail("There is no database named %q. Next: call list_databases to see the names, or create_database to make it.", db)
	case "28P01", "28000":
		// PostgreSQL says "password authentication failed" also for a
		// role that does not exist: the main computer has not made it.
		main := "the main computer"
		if st, serr := s.b.Status(ctx); serr == nil && st.Cluster.PrimaryName != "" {
			main = st.Cluster.PrimaryName
		}
		return nil, fail("The read-only login for coding agents (%s) is not ready on the main computer (%s): it is made there by this release of %s, and the main computer may still run an older one. "+
			"Nothing was read. Next: update %s on %s (or wait if an update is going on); the login is made within seconds after, then try again.",
			pg.ReaderUser, main, brand.Product, brand.Product, main)
	case "42501":
		return nil, fail("The read-only login for coding agents may not open database %q yet (a database made a moment ago gets it within a few seconds). Next: try again in a few seconds; if it keeps failing, call status.", db)
	case "53300":
		return nil, fail("Too many coding-tool connections are open at once (at most %d). Next: wait for the other calls to finish, then try again.", pg.ReaderConnLimit)
	}
	return nil, err
}

func closeConn(ctx context.Context, c *pgx.Conn) {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	_ = c.Close(cctx)
}

// ---- list_databases ----

type listDBIn struct{}

type databaseOut struct {
	Name      string `json:"name"`
	Owner     string `json:"owner"`
	SizeBytes *int64 `json:"size_bytes,omitempty"`
	Note      string `json:"note,omitempty"`
}

func (s *server) listDatabases(ctx context.Context, _ listDBIn) (*mcp.CallToolResult, any, error) {
	conn, err := s.readerConn(ctx, "")
	if err != nil {
		return nil, nil, err
	}
	defer closeConn(ctx, conn)
	var out []databaseOut
	err = readOnlyTx(ctx, conn, func(tx pgx.Tx) error {
		// Read as the reader; whether the app user may connect is what
		// the person's app needs to know.
		rows, err := tx.Query(ctx, `SELECT d.datname, pg_get_userbyid(d.datdba),
			CASE WHEN has_database_privilege(d.oid, 'CONNECT') THEN pg_database_size(d.oid) END,
			has_database_privilege($1, d.oid, 'CONNECT')
			FROM pg_database d WHERE NOT d.datistemplate ORDER BY d.datname`, pg.AppUser)
		if err != nil {
			return err
		}
		for rows.Next() {
			var d databaseOut
			var appMay bool
			if err := rows.Scan(&d.Name, &d.Owner, &d.SizeBytes, &appMay); err != nil {
				return err
			}
			switch {
			case d.Name == "postgres":
				d.Note = "system database; keep your tables elsewhere"
			case d.Name == pg.AppDatabase:
				d.Note = "the default database for apps"
			case strings.HasSuffix(d.Name, "__migrating"):
				d.Note = "a copy being moved in by `" + brand.Command + " migrate`"
			case !appMay:
				d.Note = "the app user may not connect to it"
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, nil, err
	}
	return jsonResult(map[string]any{"databases": out})
}

// ---- inspect_schema ----

type inspectIn struct {
	Database  string `json:"database,omitempty" jsonschema:"the database (default: app)"`
	Schema    string `json:"schema,omitempty" jsonschema:"only this schema, for example public"`
	Table     string `json:"table,omitempty" jsonschema:"only this table"`
	MaxTables int    `json:"max_tables,omitempty" jsonschema:"at most this many tables (default 50, at most 200)"`
}

type columnOut struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Nullable bool   `json:"nullable"`
	Default  string `json:"default,omitempty"`
	Identity string `json:"identity,omitempty"`
	Gen      string `json:"generated,omitempty"`
}

type tableOut struct {
	Schema      string      `json:"schema"`
	Name        string      `json:"name"`
	Kind        string      `json:"kind"`
	RowEstimate *int64      `json:"approx_rows,omitempty"` // nil: not counted yet, or a view
	RowsNote    string      `json:"approx_rows_note,omitempty"`
	Comment     string      `json:"comment,omitempty"`
	Columns     []columnOut `json:"columns"`
	Indexes     []string    `json:"indexes,omitempty"`
	Constraints []string    `json:"constraints,omitempty"`
	ViewDef     string      `json:"view_definition,omitempty"`
}

type schemaOut struct {
	Database   string     `json:"database"`
	Tables     []tableOut `json:"tables"`
	Extensions []string   `json:"extensions"`
	Truncated  bool       `json:"truncated"`
	Note       string     `json:"note,omitempty"`
}

func (s *server) inspectSchema(ctx context.Context, in inspectIn) (*mcp.CallToolResult, any, error) {
	limit := in.MaxTables
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 200)
	conn, err := s.readerConn(ctx, in.Database)
	if err != nil {
		return nil, nil, err
	}
	defer closeConn(ctx, conn)
	out := schemaOut{Database: conn.Config().Database, Tables: []tableOut{}, Extensions: []string{}}
	err = readOnlyTx(ctx, conn, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT c.oid, n.nspname, c.relname, c.relkind::text, CASE WHEN c.relkind IN ('r', 'm', 'f') AND c.reltuples >= 0 THEN c.reltuples::bigint END,
				coalesce(obj_description(c.oid, 'pg_class'), ''),
				CASE WHEN c.relkind IN ('v', 'm') THEN coalesce(pg_get_viewdef(c.oid, true), '') ELSE '' END
			FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f') AND NOT c.relispartition
			  AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg\_toast%' AND n.nspname NOT LIKE 'pg\_temp%'
			  AND ($1 = '' OR n.nspname = $1) AND ($2 = '' OR c.relname = $2)
			ORDER BY n.nspname, c.relname LIMIT $3`, in.Schema, in.Table, limit+1)
		if err != nil {
			return err
		}
		var oids []uint32
		index := map[uint32]int{}
		for rows.Next() {
			var oid uint32
			var t tableOut
			if err := rows.Scan(&oid, &t.Schema, &t.Name, &t.Kind, &t.RowEstimate, &t.Comment, &t.ViewDef); err != nil {
				return err
			}
			if len(out.Tables) == limit {
				out.Truncated = true
				continue
			}
			// PostgreSQL has not counted a new table's rows until VACUUM or
			// ANALYZE: say so instead of 0, which reads as empty.
			if t.RowEstimate == nil && t.Kind != "v" {
				t.RowsNote = "not counted yet: use run_readonly_sql with SELECT count(*)"
			}
			t.Kind = map[string]string{"r": "table", "p": "partitioned table", "v": "view", "m": "materialized view", "f": "foreign table"}[t.Kind]
			t.ViewDef = shorten(t.ViewDef, 2000)
			t.Columns = []columnOut{}
			index[oid] = len(out.Tables)
			oids = append(oids, oid)
			out.Tables = append(out.Tables, t)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if out.Truncated {
			out.Note = fmt.Sprintf("Only the first %d tables are shown. Pass schema or table to narrow it, or a larger max_tables (at most 200).", limit)
		}
		if len(oids) > 0 {
			rows, err = tx.Query(ctx, `SELECT a.attrelid, a.attname, format_type(a.atttypid, a.atttypmod), NOT a.attnotnull,
					coalesce(pg_get_expr(d.adbin, d.adrelid), ''), a.attidentity::text, a.attgenerated::text
				FROM pg_attribute a LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
				WHERE a.attrelid = ANY($1::oid[]) AND a.attnum > 0 AND NOT a.attisdropped
				ORDER BY a.attrelid, a.attnum`, oids)
			if err != nil {
				return err
			}
			for rows.Next() {
				var oid uint32
				var c columnOut
				var ident, gen string
				if err := rows.Scan(&oid, &c.Name, &c.Type, &c.Nullable, &c.Default, &ident, &gen); err != nil {
					return err
				}
				c.Identity = map[string]string{"a": "always", "d": "by default"}[ident]
				if gen == "s" || gen == "v" {
					c.Gen, c.Default = c.Default, ""
				}
				t := &out.Tables[index[oid]]
				t.Columns = append(t.Columns, c)
			}
			if err := rows.Err(); err != nil {
				return err
			}
			rows, err = tx.Query(ctx, `SELECT i.indrelid, pg_get_indexdef(i.indexrelid) FROM pg_index i
				WHERE i.indrelid = ANY($1::oid[]) ORDER BY i.indrelid, i.indisprimary DESC, i.indexrelid`, oids)
			if err != nil {
				return err
			}
			for rows.Next() {
				var oid uint32
				var def string
				if err := rows.Scan(&oid, &def); err != nil {
					return err
				}
				t := &out.Tables[index[oid]]
				t.Indexes = append(t.Indexes, def)
			}
			if err := rows.Err(); err != nil {
				return err
			}
			rows, err = tx.Query(ctx, `SELECT conrelid, conname || ': ' || pg_get_constraintdef(oid) FROM pg_constraint
				WHERE conrelid = ANY($1::oid[]) AND contype IN ('p', 'f', 'u', 'c', 'x')
				ORDER BY conrelid, contype, conname`, oids)
			if err != nil {
				return err
			}
			for rows.Next() {
				var oid uint32
				var def string
				if err := rows.Scan(&oid, &def); err != nil {
					return err
				}
				t := &out.Tables[index[oid]]
				t.Constraints = append(t.Constraints, def)
			}
			if err := rows.Err(); err != nil {
				return err
			}
		}
		rows, err = tx.Query(ctx, `SELECT extname || ' ' || extversion FROM pg_extension ORDER BY extname`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var e string
			if err := rows.Scan(&e); err != nil {
				return err
			}
			out.Extensions = append(out.Extensions, e)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, nil, err
	}
	if len(out.Tables) == 0 && out.Note == "" {
		out.Note = "No tables yet."
		if in.Table != "" || in.Schema != "" {
			out.Note = "No table matches; call inspect_schema without schema and table to see them all."
		}
	}
	return jsonResult(out)
}

// ---- run_readonly_sql ----

type readonlyIn struct {
	SQL            string `json:"sql" jsonschema:"one SQL statement that only reads"`
	Database       string `json:"database,omitempty" jsonschema:"the database (default: app)"`
	MaxRows        int    `json:"max_rows,omitempty" jsonschema:"at most this many rows (default 200, at most 2000)"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty" jsonschema:"stop the statement after this many seconds (default 15, at most 120)"`
}

func (s *server) runReadonlySQL(ctx context.Context, in readonlyIn) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(in.SQL) == "" {
		return nil, nil, fail("No SQL given. Next: pass one statement in sql, for example SELECT count(*) FROM my_table.")
	}
	if name := namesSecretCatalog(in.SQL); name != "" {
		return nil, nil, fail(secretCatalogMsg, name)
	}
	conn, err := s.readerConn(ctx, in.Database)
	if err != nil {
		return nil, nil, err
	}
	defer closeConn(ctx, conn)
	res, err := runReadOnly(ctx, conn, in.SQL, QueryLimits{MaxRows: in.MaxRows, Timeout: time.Duration(in.TimeoutSeconds) * time.Second})
	if err != nil {
		if _, ok := err.(failText); ok {
			return nil, nil, err
		}
		return nil, nil, readOnlyErr(err)
	}
	return jsonResult(res)
}

// readOnlyErr explains a refusal of run_readonly_sql.
func readOnlyErr(err error) error {
	switch sqlState(err) {
	case "25006": // read_only_sql_transaction
		return fail("The database refused it: run_readonly_sql only reads, and this statement changes something (%s). Next: to change data or tables, use apply_migration (changes must be turned on).", dbMessage(err))
	case "42601":
		if strings.Contains(dbMessage(err), "multiple commands") {
			return fail("Only one statement at a time. Next: send each statement in its own call.")
		}
	case "25001", "0B000":
		return fail("The database refused it: transaction commands are not allowed here (%s). Next: send only the query itself.", dbMessage(err))
	case "57014":
		return fail("The statement took too long and was stopped by the database. Next: add a WHERE or LIMIT, or pass a larger timeout_seconds (at most 120).")
	case "55P03":
		return fail("A table it needs is locked by another session right now. Next: try again in a moment.")
	}
	if sqlState(err) != "" {
		return fail("The database said: %s Next: fix the SQL and try again.", dbMessage(err))
	}
	return err
}

// ---- get_connection_string ----

type connIn struct {
	Database string `json:"database,omitempty" jsonschema:"the database the app uses (default: app)"`
	EnvVar   string `json:"env_var,omitempty" jsonschema:"the variable name the project reads (default DATABASE_URL)"`
}

type connOut struct {
	URL           string `json:"connection_string"`
	SingleHostURL string `json:"single_host_connection_string"`
	EnvLine       string `json:"env_line"`
	User          string `json:"user"`
	Database      string `json:"database"`
	CAFile        string `json:"ca_file"`
	// CACertificate: the CA file's contents (PEM; not a secret), given
	// where the app cannot open CAFile itself (inside a container).
	CACertificate  string `json:"ca_certificate,omitempty"`
	CANote         string `json:"ca_note,omitempty"`
	WhereToPutIt   string `json:"where_to_put_it"`
	Warning        string `json:"warning"`
	OtherComputers string `json:"other_computers"`
}

func (s *server) getConnectionString(ctx context.Context, in connIn) (*mcp.CallToolResult, any, error) {
	ci, err := s.b.ConnInfo(ctx)
	if err != nil {
		return nil, nil, err
	}
	if ci.Pending {
		return nil, nil, fail("The database is not ready yet: %s. Next: wait a few seconds and try again.", ci.Note)
	}
	db := in.Database
	if db == "" {
		db = pg.AppDatabase
	} else if err := checkDBNameForURL(db); err != nil {
		return nil, nil, err
	}
	envVar, err := checkEnvVar(in.EnvVar)
	if err != nil {
		return nil, nil, err
	}
	u, err := urlFor(ci.URL, "", "", db)
	if err != nil {
		return nil, nil, err
	}
	return jsonResult(s.connectionOut(u, ci.User, db, envVar, ci))
}

func checkDBNameForURL(db string) error {
	if db == pg.AppDatabase || db == "postgres" {
		return nil
	}
	if !nameRe.MatchString(db) {
		return fail("%q is not a database name this tool uses. Next: call list_databases for the names.", db)
	}
	return nil
}

func (s *server) connectionOut(u, user, db, envVar string, ci agent.ConnInfo) connOut {
	single, err := singleHost(u)
	if err != nil {
		single = u
	}
	o := connOut{
		URL: u, SingleHostURL: single, EnvLine: envVar + `="` + u + `"`, User: user, Database: db,
		CAFile: ci.CAFile, CANote: ci.CANote,
		WhereToPutIt: "Put env_line into the project's env file (for example .env or .env.local), and make sure that file is listed in .gitignore before saving it. " +
			"connection_string lists every computer, so the app reaches the main computer even if one computer is down; it needs a libpq-style driver (psql, psycopg, Rails, Go pgx, JDBC). " +
			"For drivers that take one host (most Node.js drivers, Prisma), use single_host_connection_string.",
		Warning: "This contains a password. Never commit it, print it in logs or chat summaries, or paste it into source code.",
		OtherComputers: "On this computer it works as is. For an app on another computer, copy " + ci.CAFile +
			" there and change sslrootcert in the string to that path; the server is checked against this certificate (sslmode=verify-full).",
	}
	if s.container != "" {
		// The hosts are the computers' advertised addresses with their
		// published client ports: right outside the container, here and
		// on other computers. Only the CA path is the container's.
		if pem, err := os.ReadFile(ci.CAFile); err == nil {
			o.CACertificate = string(pem)
		}
		o.CANote = s.caFromContainer(ci.CAFile)
		o.OtherComputers = "The hosts are this database's computers as other computers reach them (their addresses and published ports), so the string works for an app on this computer outside the container and on other computers alike. " +
			"Only sslrootcert must change: point it at a copy of the certificate on the computer the app runs on (see ca_note); the server is checked against it (sslmode=verify-full)."
	}
	return o
}

// checkEnvVar checks an env variable name (default DATABASE_URL).
func checkEnvVar(v string) (string, error) {
	if v == "" {
		return "DATABASE_URL", nil
	}
	for i, r := range v {
		if !(r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || i > 0 && r >= '0' && r <= '9') {
			return "", fail("%q is not an env variable name. Next: use letters, digits and _, for example DATABASE_URL.", v)
		}
	}
	return v, nil
}
