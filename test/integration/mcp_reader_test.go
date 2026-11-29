//go:build integration

// Integration tests for the coding agents' read-only role (D77): every
// read-only tool of `coyote mcp` logs in as coyote_reader, never as the
// app role. Real agents, real PostgreSQL, the built `coyote mcp` driven by
// the official MCP SDK client over stdio. Every wait is a poll with a
// deadline.
package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	coyoteagent "coyotedb.com/coyote/internal/agent"
	"coyotedb.com/coyote/internal/control"
	"coyotedb.com/coyote/internal/pg"
)

// adminDB connects as the superuser to database db on n's own PostgreSQL
// (127.0.0.1, plain TCP, as `coyote conninfo --admin`).
func adminDB(t *testing.T, n *cnode, db string) *pgx.Conn {
	t.Helper()
	out, err := exec.Command(coyoteBin, "conninfo", "--admin", "--data-dir", n.dir).Output()
	if err != nil {
		t.Fatalf("conninfo --admin: %v", err)
	}
	u, err := url.Parse(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + db
	c, err := pgConnect(u.String())
	if err != nil {
		t.Fatalf("admin connect to %s on %s: %v", db, n.name, err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

// readerInfo is GET /v1/conninfo/reader on n's agent.
func readerInfo(t *testing.T, n *cnode) coyoteagent.ConnInfo {
	t.Helper()
	c, err := control.NewClient(n.dir, n.ctl)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var ci coyoteagent.ConnInfo
	if err := c.Do(ctx, "GET", "/conninfo/reader", nil, &ci); err != nil {
		t.Fatalf("conninfo/reader on %s: %v", n.name, err)
	}
	return ci
}

// readerRoleOK reports whether c's PostgreSQL has the reader role exactly
// as it should be (attributes, settings, memberships, CONNECT everywhere).
func readerRoleOK(t *testing.T, c *pgx.Conn) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var got string
	err := c.QueryRow(ctx, `SELECT r.rolcanlogin::text || r.rolsuper::text || r.rolcreatedb::text || r.rolcreaterole::text || r.rolreplication::text || r.rolbypassrls::text
			|| ':' || r.rolconnlimit
			|| ':' || coalesce((SELECT string_agg(x, ',' ORDER BY x) FROM pg_db_role_setting s, unnest(s.setconfig) x WHERE s.setrole = r.oid AND s.setdatabase = 0), '')
			|| ':' || coalesce((SELECT string_agg(g.rolname || '/' || m.admin_option::text || m.inherit_option::text || m.set_option::text, ',') FROM pg_auth_members m JOIN pg_roles g ON g.oid = m.roleid WHERE m.member = r.oid), '')
			|| ':' || (SELECT count(*) FROM pg_database d WHERE d.datallowconn AND NOT d.datistemplate AND NOT has_database_privilege(r.oid, d.oid, 'CONNECT'))
		FROM pg_roles r WHERE r.rolname = 'coyote_reader'`).Scan(&got)
	if err == pgx.ErrNoRows {
		return false
	}
	if err != nil {
		t.Fatalf("read the reader role: %v", err)
	}
	want := "truefalsefalsefalsefalsefalse:10:default_transaction_read_only=on,idle_in_transaction_session_timeout=140000,idle_session_timeout=600000,lock_timeout=5000,statement_timeout=130000:pg_read_all_data/falsetruefalse:0"
	return got == want
}

// TestMCPReaderRole: the read-only tools run as coyote_reader on a cluster
// that starts like one made by the release before it (no reader role: the
// main computer's agent is held back by a test fault point) and is then
// updated one computer at a time.
//
//   - before the update the read-only tools stop with plain words naming
//     the main computer, and never fall back to the app role;
//   - the updated copy becomes the main computer by a planned switch and
//     makes the role; the role replicates to the copy;
//   - the reader reads tables made by the app role and by another owner,
//     in databases made after the cluster was set up, also ones whose
//     owner took CONNECT away from PUBLIC;
//   - it cannot end or cancel the app's sessions (the app session stays
//     up), write, make tables or temporary tables, take strong locks,
//     become the app role, or open more than its connection limit;
//   - the role is repaired when it is dropped or changed;
//   - after a switch back the other computer serves it the same way.
func TestMCPReaderRole(t *testing.T) {
	root := t.TempDir()
	a, b := newCNode(t, root, "node-a"), newCNode(t, root, "node-b")
	w := newWitness(t, root, "wit")
	old := []string{"COYOTE_TEST_FAULT=old-release-no-reader"}
	a.env, b.env = old, old
	a.bootstrap()
	b.join(a)
	w.join(a)
	syncFull(t, a, b)
	ctx := context.Background()

	// The app's data, made through the client port as the app role.
	var ci struct {
		URL string `json:"url"`
	}
	a.cliJSON(&ci, "conninfo", "--json")
	appC, err := pgConnect(ci.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer appC.Close(ctx)
	mustExec(t, appC, "CREATE DATABASE later_db")
	mustExec(t, appC, "REVOKE CONNECT, TEMPORARY ON DATABASE later_db FROM PUBLIC")
	lu, _ := url.Parse(ci.URL)
	lu.Path = "/later_db"
	laterC, err := pgConnect(lu.String())
	if err != nil {
		t.Fatal(err)
	}
	defer laterC.Close(ctx)
	mustExec(t, laterC, "CREATE TABLE orders (id int PRIMARY KEY, total numeric)")
	mustExec(t, laterC, "INSERT INTO orders SELECT g, g * 1.5 FROM generate_series(1, 42) g")
	mustExec(t, laterC, "CREATE SEQUENCE order_no")

	// The release before: no reader role. The read-only tools stop and
	// say what to do; nothing is read as the app role instead.
	if c := adminDB(t, a, "postgres"); readerRoleOK(t, c) || queryOne(t, c, "SELECT count(*)::text FROM pg_roles WHERE rolname = 'coyote_reader'") != "0" {
		t.Fatal("the reader role exists although the main computer runs the old release")
	}
	onB := mcpSession(t, b.dir, false)
	for _, call := range []struct {
		tool string
		args map[string]any
	}{
		{"run_readonly_sql", map[string]any{"sql": "SELECT current_user"}},
		{"inspect_schema", nil},
		{"list_databases", nil},
	} {
		mcpRefused(t, onB, call.tool, call.args, "coyote_reader", "not ready on the main computer (node-a)", "Nothing was read", "update CoyoteDB on node-a")
	}

	// Update node-b (a copy) first, switch to it: the new main computer
	// makes the role, and the copy gets it by replication.
	_ = onB.Close() // the harness checks nothing of node-b's folder runs after the kill
	b.killAgent()
	b.env = nil
	b.restart()
	b.waitOut("Following ", 2*time.Minute)
	onB = mcpSession(t, b.dir, false)
	syncFull(t, a, b)
	if out := a.mustCLI("switch", "--to", "node-b"); !strings.Contains(out, "node-b is now the main computer") {
		t.Fatalf("switch: %s", out)
	}
	adminB := adminDB(t, b, "postgres")
	waitFor(t, 60*time.Second, "the reader role on node-b (the new main computer)", func() bool { return readerRoleOK(t, adminB) })
	a.waitOut("Following node-b live.", 2*time.Minute)
	// The client ports closed every app connection at the switch (rule
	// 10): the app connects again, as an app would.
	appC.Close(ctx)
	laterC.Close(ctx)
	if appC, err = pgConnect(ci.URL); err != nil {
		t.Fatal(err)
	}
	defer appC.Close(ctx)
	if laterC, err = pgConnect(lu.String()); err != nil {
		t.Fatal(err)
	}
	defer laterC.Close(ctx)
	adminA := adminDB(t, a, "postgres")
	waitFor(t, 30*time.Second, "the reader role replicated to node-a (a copy)", func() bool { return readerRoleOK(t, adminA) })

	// The reader reads the app's tables in a database made after setup,
	// whose owner took CONNECT away from PUBLIC; as coyote_reader, over
	// TLS, from the copy's computer too.
	onA := mcpSession(t, a.dir, false)
	var q mcpQuery
	for _, cs := range []*mcp.ClientSession{onA, onB} {
		q = mcpQuery{}
		mcpOK(t, cs, "run_readonly_sql", map[string]any{"database": "later_db",
			"sql": "SELECT current_user, count(*)::text, sum(total)::text, (SELECT ssl FROM pg_stat_ssl WHERE pid = pg_backend_pid())::text, pg_is_in_recovery()::text FROM orders"}, &q)
		if q.cell(0, 0) != "coyote_reader" || q.cell(0, 1) != "42" || q.cell(0, 2) != "1354.5" || q.cell(0, 3) != "true" || q.cell(0, 4) != "false" {
			t.Fatalf("read as the reader: %+v", q.Rows)
		}
	}
	var schema struct {
		Tables []struct {
			Name string `json:"name"`
		} `json:"tables"`
	}
	mcpOK(t, onA, "inspect_schema", map[string]any{"database": "later_db"}, &schema)
	if len(schema.Tables) != 1 || schema.Tables[0].Name != "orders" {
		t.Fatalf("inspect_schema on later_db: %+v", schema)
	}

	// Another owner's database, made now (by the superuser, as a person
	// with pgAdmin might), closed to PUBLIC: readable within seconds.
	adminMain := adminB
	mustExec(t, adminMain, "CREATE ROLE other_owner LOGIN PASSWORD NULL")
	mustExec(t, adminMain, "CREATE DATABASE other_db OWNER other_owner")
	mustExec(t, adminMain, "REVOKE CONNECT, TEMPORARY ON DATABASE other_db FROM PUBLIC")
	otherC := adminDB(t, b, "other_db")
	mustExec(t, otherC, "SET ROLE other_owner")
	mustExec(t, otherC, "CREATE SCHEMA private")
	mustExec(t, otherC, "CREATE TABLE private.secrets (k text, v text)")
	mustExec(t, otherC, "INSERT INTO private.secrets VALUES ('a', '1'), ('b', '2')")
	mustExec(t, otherC, "RESET ROLE")
	waitFor(t, 30*time.Second, "the reader can read other_db", func() bool {
		q = mcpQuery{}
		text, isErr := mcpCall(t, onA, "run_readonly_sql", map[string]any{"database": "other_db", "sql": "SELECT string_agg(k || v, ',' ORDER BY k) FROM private.secrets"})
		if isErr {
			if !strings.Contains(text, "Next") {
				t.Fatalf("no next step: %s", text)
			}
			return false
		}
		return json.Unmarshal([]byte(text), &q) == nil && q.cell(0, 0) == "a1,b2"
	})
	var dbs struct {
		Databases []struct {
			Name string `json:"name"`
			Note string `json:"note"`
		} `json:"databases"`
	}
	mcpOK(t, onA, "list_databases", nil, &dbs)
	notes := map[string]string{}
	for _, d := range dbs.Databases {
		notes[d.Name] = d.Note
	}
	if notes["other_db"] != "the app user may not connect to it" || notes["later_db"] != "" {
		t.Fatalf("list_databases notes (about the app user, not the reader): %v", notes)
	}

	// The app's live session: the reader can neither end nor cancel it,
	// and it stays up.
	appPID := queryOne(t, appC, "SELECT pg_backend_pid()::text")
	for _, sql := range []string{
		"SELECT pg_terminate_backend(" + appPID + ")",
		"SELECT pg_cancel_backend(" + appPID + ")",
		"SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = 'app'",
	} {
		mcpRefused(t, onA, "run_readonly_sql", map[string]any{"sql": sql}, "permission denied")
	}
	if got := queryOne(t, appC, "SELECT pg_backend_pid()::text"); got != appPID {
		t.Fatalf("the app session changed: %s -> %s", appPID, got)
	}

	// Writes, objects, temporary tables, strong locks, becoming the app
	// role, sequences, large objects: all refused, nothing changed.
	for _, sql := range []string{
		"INSERT INTO orders VALUES (1000, 1)",
		"UPDATE orders SET total = 0",
		"DELETE FROM orders",
		"CREATE TABLE intruder (id int)",
		"CREATE TEMP TABLE scratch (id int)",
		"CREATE TEMP TABLE scratch AS SELECT 1",
		"SELECT * INTO TEMP scratch FROM orders",
		"LOCK TABLE orders IN SHARE MODE",
		"LOCK TABLE orders IN ACCESS EXCLUSIVE MODE",
		"SELECT * FROM orders FOR UPDATE",
		"SET ROLE app",
		"SELECT set_config('role', 'app', false)",
		"SELECT nextval('order_no')",
		"SELECT setval('order_no', 99)",
		"SELECT lo_create(0)",
		"SET SESSION AUTHORIZATION app",
		"VACUUM orders",
		"GRANT SELECT ON orders TO PUBLIC",
	} {
		text, isErr := mcpCall(t, onA, "run_readonly_sql", map[string]any{"database": "later_db", "sql": sql})
		if !isErr || !strings.Contains(text, "Next") {
			t.Fatalf("%q was not refused: %s", sql, text)
		}
	}
	if got := queryOne(t, laterC, "SELECT count(*)::text || ':' || sum(total)::text || ':' || (SELECT last_value::text || is_called::text FROM order_no) || ':' || (SELECT count(*) FROM pg_largeobject_metadata)::text FROM orders"); got != "42:1354.5:1false:0" {
		t.Fatalf("a read-only call changed something: %s", got)
	}
	// What a read-only call can still do touches only itself: a session
	// advisory lock ends with the call; the time limit cannot be lifted
	// from inside; the app's statements stay hidden.
	mcpOK(t, onA, "run_readonly_sql", map[string]any{"sql": "SELECT pg_advisory_lock(4242)"}, nil)
	waitFor(t, 15*time.Second, "the reader's advisory lock gone with its call", func() bool {
		return queryOne(t, appC, "SELECT pg_try_advisory_lock(4242)::text") == "true"
	})
	mustExec(t, appC, "SELECT pg_advisory_unlock(4242)")
	start := time.Now()
	mcpRefused(t, onA, "run_readonly_sql", map[string]any{"sql": "SELECT set_config('statement_timeout', '0', false), pg_sleep(30)", "timeout_seconds": 1}, "too long")
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("the time limit was lifted from inside: stopped after %s", d)
	}
	q = mcpQuery{}
	mcpOK(t, onA, "run_readonly_sql", map[string]any{"sql": "SELECT string_agg(DISTINCT query, ',') FROM pg_stat_activity WHERE usename = 'app'"}, &q)
	if q.cell(0, 0) != "<insufficient privilege>" {
		t.Fatalf("the reader sees the app's statements: %s", q.cell(0, 0))
	}
	// Secrets in the catalogs (best effort, D77): naming pg_authid is
	// refused; a name built at run time gets through, but the verifier in
	// the answer is hidden.
	mcpRefused(t, onA, "run_readonly_sql", map[string]any{"sql": "SELECT rolpassword FROM pg_authid"}, "pg_authid holds password hashes", "pg_roles")
	mcpRefused(t, onA, "run_readonly_sql", map[string]any{"sql": `SELECT subconninfo FROM "pg_catalog"."pg_subscription"`}, "pg_subscription", "pg_stat_subscription")
	dodge := `SELECT query_to_xml('select rolname, rolpassword from pg_' || 'authid where rolname = ''postgres''', true, false, '')`
	dtext := mcpOK(t, onA, "run_readonly_sql", map[string]any{"sql": dodge}, nil)
	var hid struct {
		Rows   [][]*string `json:"rows"`
		Hidden int         `json:"hidden_values"`
		Note   string      `json:"note"`
	}
	if err := json.Unmarshal([]byte(dtext), &hid); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(dtext, "SCRAM-SHA-256$") || hid.Hidden != 1 || len(hid.Rows) != 1 || hid.Rows[0][0] == nil || *hid.Rows[0][0] != "(hidden)" || !strings.Contains(hid.Note, "hidden") {
		t.Fatalf("a verifier got through the dodge (hidden %d): note %q", hid.Hidden, hid.Note)
	}
	// pg_roles still answers (PostgreSQL masks its password column itself).
	q = mcpQuery{}
	mcpOK(t, onA, "run_readonly_sql", map[string]any{"sql": "SELECT rolname FROM pg_roles WHERE rolname = 'app'"}, &q)
	if q.cell(0, 0) != "app" {
		t.Fatalf("pg_roles: %+v", q.Rows)
	}
	// A NOTIFY from the reader is rolled back with its transaction: the
	// app's listener gets only its own marker.
	mustExec(t, appC, "LISTEN reader_chan")
	mcpOK(t, onA, "run_readonly_sql", map[string]any{"sql": "SELECT pg_notify('reader_chan', 'from-reader')"}, nil)
	mustExec(t, appC, "NOTIFY reader_chan, 'marker'")
	nctx, ncancel := context.WithTimeout(ctx, 15*time.Second)
	n, err := appC.WaitForNotification(nctx)
	ncancel()
	if err != nil || n.Payload != "marker" {
		t.Fatalf("first notification: %+v %v", n, err)
	}
	mustExec(t, appC, "UNLISTEN reader_chan")

	// The same login straight from the agent (outside coyote mcp's READ
	// ONLY transaction): read-only by default, and the rights hold even
	// when it turns that off.
	rci := readerInfo(t, a)
	if rci.User != pg.ReaderUser || rci.Password == "" || !strings.Contains(rci.URL, "target_session_attrs=primary") || !strings.Contains(rci.URL, "sslmode=verify-full") {
		t.Fatalf("reader conninfo: user %s, url has primary %v", rci.User, strings.Contains(rci.URL, "target_session_attrs=primary"))
	}
	ru, _ := url.Parse(rci.URL)
	ru.Path = "/later_db"
	direct, err := pgConnect(ru.String())
	if err != nil {
		t.Fatalf("reader direct: %v", err)
	}
	defer direct.Close(ctx)
	if got := queryOne(t, direct, "SELECT current_setting('default_transaction_read_only') || current_setting('statement_timeout') || ':' || current_setting('idle_session_timeout')"); got != "on130s:10min" {
		t.Fatalf("reader session settings: %s", got)
	}
	mustExec(t, direct, "SET default_transaction_read_only = off")
	for _, sql := range []string{"INSERT INTO orders VALUES (2000, 1)", "CREATE TABLE intruder (id int)", "CREATE TEMP TABLE scratch (id int)",
		"SELECT pg_terminate_backend(" + appPID + ")", "SET ROLE app", "SELECT nextval('order_no')"} {
		if e := execErr(direct, sql); pgCode(e) != "42501" {
			t.Fatalf("reader, read-write session: %s: %v", sql, e)
		}
	}
	direct.Close(ctx)

	// The connection limit: no more than 10 sessions at once, and the
	// tools say so in plain words.
	var held []*pgx.Conn
	for i := 0; i < pg.ReaderConnLimit; i++ {
		c, err := pgConnect(rci.URL)
		if err != nil {
			t.Fatalf("reader session %d: %v", i+1, err)
		}
		held = append(held, c)
	}
	if c, err := pgConnect(rci.URL); err == nil || pgCode(err) != "53300" {
		if c != nil {
			c.Close(ctx)
		}
		t.Fatalf("an eleventh reader session: %v", err)
	}
	mcpRefused(t, onA, "run_readonly_sql", map[string]any{"sql": "SELECT 1"}, "Too many coding-tool connections")
	if got := queryOne(t, appC, "SELECT 'app still connects'"); got != "app still connects" {
		t.Fatal(got)
	}
	for _, c := range held {
		c.Close(ctx)
	}

	// Repaired when changed or dropped (as a person with pgAdmin might).
	mustExec(t, adminMain, "GRANT app TO coyote_reader")
	mustExec(t, adminMain, "GRANT pg_signal_backend TO coyote_reader")
	mustExec(t, adminMain, "ALTER ROLE coyote_reader SET default_transaction_read_only = off")
	mustExec(t, adminMain, "ALTER ROLE coyote_reader CONNECTION LIMIT -1 CREATEDB")
	mustExec(t, adminMain, "ALTER ROLE coyote_reader PASSWORD 'changed-by-hand-123'")
	waitFor(t, 30*time.Second, "the changed reader role repaired", func() bool { return readerRoleOK(t, adminMain) })
	mustExec(t, adminMain, "DROP OWNED BY coyote_reader")
	mustExec(t, adminMain, "DROP ROLE coyote_reader")
	waitFor(t, 30*time.Second, "the dropped reader role made again", func() bool { return readerRoleOK(t, adminMain) })
	mcpOK(t, onA, "run_readonly_sql", map[string]any{"database": "other_db", "sql": "SELECT count(*) FROM private.secrets"}, nil)

	// Update node-a too and switch back: node-a, now the main computer,
	// serves the reader the same way.
	for _, cs := range []*mcp.ClientSession{onA} {
		_ = cs.Close()
	}
	a.killAgent()
	a.env = nil
	a.restart()
	a.waitOut("Following ", 2*time.Minute)
	syncFull(t, b, a)
	if out := b.mustCLI("switch", "--to", "node-a"); !strings.Contains(out, "node-a is now the main computer") {
		t.Fatalf("switch back: %s", out)
	}
	waitFor(t, 60*time.Second, "read-only SQL as the reader on node-a, the main computer again", func() bool {
		q = mcpQuery{}
		text, isErr := mcpCall(t, onB, "run_readonly_sql", map[string]any{"database": "later_db",
			"sql": "SELECT current_user, count(*)::text, inet_server_port()::text FROM orders"})
		if isErr {
			if !strings.Contains(text, "Next") {
				t.Fatalf("no next step: %s", text)
			}
			return false
		}
		return json.Unmarshal([]byte(text), &q) == nil && q.cell(0, 0) == "coyote_reader" && q.cell(0, 1) == "42" && q.cell(0, 2) == fmt.Sprint(a.port)
	})
	if !readerRoleOK(t, adminDB(t, a, "postgres")) {
		t.Fatal("reader role on node-a after the switch back")
	}
	_ = onB.Close()

	// The derived password never reaches a log.
	for _, n := range []*cnode{a, b, w} {
		_ = filepath.WalkDir(filepath.Join(n.dir, "logs"), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if body, _ := os.ReadFile(p); strings.Contains(string(body), rci.Password) {
				t.Errorf("the reader password appears in %s", p)
			}
			return nil
		})
	}
	stopAll(a, b, w)
}
