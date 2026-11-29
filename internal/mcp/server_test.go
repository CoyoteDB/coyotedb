package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"coyotedb.com/coyote/internal/agent"
	"coyotedb.com/coyote/internal/control"
)

// fakeBackend stands in for the local agent: these tests are about the
// MCP server (handshake, tools, refusals, words), not about the agent.
type fakeBackend struct {
	status    agent.Status
	err       error
	readerErr error // ReaderInfo only
	backups   int
}

func (f *fakeBackend) Status(context.Context) (agent.Status, error) { return f.status, f.err }
func (f *fakeBackend) ConnInfo(context.Context) (agent.ConnInfo, error) {
	if f.err != nil {
		return agent.ConnInfo{}, f.err
	}
	return agent.ConnInfo{Pending: true, Note: "the application role is not set up yet"}, nil
}
func (f *fakeBackend) ReaderInfo(ctx context.Context) (agent.ConnInfo, error) {
	if f.readerErr != nil {
		return agent.ConnInfo{}, f.readerErr
	}
	return f.ConnInfo(ctx)
}
func (f *fakeBackend) BackupNow(context.Context) (agent.BackupNowResult, error) {
	f.backups++
	return agent.BackupNowResult{Message: "Full backup started on node-a."}, f.err
}
func (f *fakeBackend) Admin(context.Context, string) (*pgx.Conn, error) {
	return nil, &NotMainError{Main: "node-b"}
}

func connect(t *testing.T, b Backend, writes bool) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	srv := NewServer(Options{Backend: b, AllowWrites: writes, Version: "test", StartCommand: "coyote up --data-dir /x"})
	st, ct := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: protocol error: %v", name, err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

var readTools = []string{"status", "explain_problem", "list_databases", "inspect_schema", "run_readonly_sql", "get_connection_string", "plan_project_database"}
var writeTools = []string{"apply_project_plan", "create_database", "create_app_user", "apply_migration", "make_backup"}

func TestHandshakeAndTools(t *testing.T) {
	cs := connect(t, &fakeBackend{}, false)
	init := cs.InitializeResult()
	if init.ServerInfo.Name != ServerName || init.ServerInfo.Version != "test" {
		t.Fatalf("server info %+v", init.ServerInfo)
	}
	if !strings.Contains(init.Instructions, "Changes are OFF") {
		t.Fatalf("instructions do not say changes are off: %q", init.Instructions)
	}
	if init.Capabilities.Tools == nil || init.Capabilities.Prompts == nil {
		t.Fatalf("capabilities %+v", init.Capabilities)
	}
	ctx := context.Background()
	got := map[string]*mcp.Tool{}
	for tool, err := range cs.Tools(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		got[tool.Name] = tool
	}
	if len(got) != len(readTools)+len(writeTools) {
		t.Fatalf("got %d tools, want %d", len(got), len(readTools)+len(writeTools))
	}
	for _, n := range readTools {
		tl := got[n]
		if tl == nil {
			t.Fatalf("no tool %s", n)
		}
		if tl.Annotations == nil || !tl.Annotations.ReadOnlyHint {
			t.Errorf("%s is not marked read-only", n)
		}
	}
	for _, n := range writeTools {
		tl := got[n]
		if tl == nil {
			t.Fatalf("no tool %s", n)
		}
		if tl.Annotations == nil || tl.Annotations.ReadOnlyHint {
			t.Errorf("%s is marked read-only", n)
		}
		if !strings.Contains(tl.Description, "Changes are OFF") {
			t.Errorf("%s description does not say changes are off", n)
		}
	}
	if d := got["apply_migration"].Annotations.DestructiveHint; d == nil || !*d {
		t.Error("apply_migration is not marked destructive")
	}
	if !strings.Contains(got["apply_migration"].Description, "DESTRUCTIVE") {
		t.Error("apply_migration does not describe the confirmation")
	}
	// Input schemas: required fields.
	schema, _ := json.Marshal(got["run_readonly_sql"].InputSchema)
	if !strings.Contains(string(schema), `"required":["sql"]`) {
		t.Errorf("run_readonly_sql schema %s", schema)
	}

	var prompts []string
	for p, err := range cs.Prompts(ctx, nil) {
		if err != nil {
			t.Fatal(err)
		}
		prompts = append(prompts, p.Name)
	}
	if len(prompts) != 1 || prompts[0] != "plan_project_database" {
		t.Fatalf("prompts %v", prompts)
	}
	pr, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: "plan_project_database", Arguments: map[string]string{"goal": "add a database"}})
	if err != nil {
		t.Fatal(err)
	}
	text := pr.Messages[0].Content.(*mcp.TextContent).Text
	for _, w := range []string{"add a database", "plan_project_database", "apply_project_plan", "yes"} {
		if !strings.Contains(text, w) {
			t.Errorf("prompt lacks %q", w)
		}
	}
}

func TestWritesOffRefused(t *testing.T) {
	b := &fakeBackend{}
	cs := connect(t, b, false)
	args := map[string]map[string]any{
		"apply_project_plan": {"database": "shop"},
		"create_database":    {"name": "shop"},
		"create_app_user":    {"database": "shop"},
		"apply_migration":    {"database": "shop", "sql": "CREATE TABLE x (id int)"},
		"make_backup":        {},
	}
	for _, n := range writeTools {
		text, isErr := call(t, cs, n, args[n])
		if !isErr || !strings.Contains(text, "Nothing was changed") || !strings.Contains(text, "agent-setup --allow-writes") {
			t.Errorf("%s with changes off: error=%v %q", n, isErr, text)
		}
	}
	if b.backups != 0 {
		t.Fatal("make_backup reached the agent with changes off")
	}
}

func TestWritesOnInstructions(t *testing.T) {
	cs := connect(t, &fakeBackend{}, true)
	if !strings.Contains(cs.InitializeResult().Instructions, "Changes are ON") {
		t.Fatal("instructions do not say changes are on")
	}
	text, isErr := call(t, cs, "make_backup", nil)
	if isErr || !strings.Contains(text, "Full backup started") {
		t.Fatalf("make_backup: %v %q", isErr, text)
	}
}

func TestDestructiveNeedsConfirmation(t *testing.T) {
	cs := connect(t, &fakeBackend{}, true)
	text, isErr := call(t, cs, "apply_migration", map[string]any{"database": "shop", "sql": "CREATE TABLE a (id int); DROP TABLE b; DELETE FROM c"})
	if !isErr || !strings.Contains(text, "Nothing was changed") || !strings.Contains(text, "DROP TABLE b") ||
		!strings.Contains(text, "DELETE FROM c") || !strings.Contains(text, "confirm_destructive") {
		t.Fatalf("got %v %q", isErr, text)
	}
	text, isErr = call(t, cs, "apply_migration", map[string]any{"database": "shop", "sql": "BEGIN; CREATE TABLE a (id int); COMMIT"})
	if !isErr || !strings.Contains(text, "BEGIN") {
		t.Fatalf("transaction control: %v %q", isErr, text)
	}
}

func TestPlainErrors(t *testing.T) {
	for _, c := range []struct {
		err  error
		want []string
	}{
		{ErrNotMember, []string{"no CoyoteDB database set up", "coyote setup", "coyote join"}},
		{control.ErrNotRunning, []string{"not running", "coyote up --data-dir /x"}},
		{&control.APIError{Status: 401}, []string{"does not match"}},
		{&control.APIError{Status: 409, Code: "not_set_up"}, []string{"first setup"}},
		{&NotMainError{Main: "node-b"}, []string{"node-b", "get_connection_string"}},
		{&NotMainError{}, []string{"No computer is the main one"}},
		{ErrNoLocalDB, []string{"witness"}},
		{errors.New("boom"), []string{"Boom.", "Next:"}},
	} {
		cs := connect(t, &fakeBackend{err: c.err}, false)
		text, isErr := call(t, cs, "status", nil)
		if !isErr {
			t.Fatalf("%v: no error", c.err)
		}
		for _, w := range c.want {
			if !strings.Contains(text, w) {
				t.Errorf("%v: %q lacks %q", c.err, text, w)
			}
		}
		if !strings.Contains(text, "Next") {
			t.Errorf("%v: %q has no next step", c.err, text)
		}
	}
}

// TestReaderErrors: the read-only tools never fall back to the app role
// when the reader's connection cannot be had: they stop with what to do.
func TestReaderErrors(t *testing.T) {
	for _, c := range []struct {
		err  error
		want []string
	}{
		{ErrOldAgent, []string{"older release", "coyote up --data-dir /x", "Nothing was read"}},
		{control.ErrNotRunning, []string{"not running"}},
	} {
		cs := connect(t, &fakeBackend{readerErr: c.err}, false)
		for tool, args := range map[string]map[string]any{"run_readonly_sql": {"sql": "SELECT 1"}, "inspect_schema": nil, "list_databases": nil} {
			text, isErr := call(t, cs, tool, args)
			if !isErr {
				t.Fatalf("%s with %v: no error: %s", tool, c.err, text)
			}
			for _, w := range append(c.want, "Next") {
				if !strings.Contains(text, w) {
					t.Errorf("%s with %v: %q lacks %q", tool, c.err, text, w)
				}
			}
		}
	}
}

func TestStatusView(t *testing.T) {
	st := agent.Status{Self: "id-a"}
	st.Cluster.PrimaryID, st.Cluster.PrimaryName = "id-a", "node-a"
	st.Health.Copies = "1 copy follows live."
	st.Nodes = []agent.MemberView{
		{Name: "node-a", Role: "data", Reachable: true, This: true, Report: &agent.NodeReport{State: "primary"}},
		{Name: "node-b", Role: "data", Reachable: true, Replication: "streaming (sync)", Report: &agent.NodeReport{State: "standby", PG: &agent.PGReport{Streaming: true}}},
		{Name: "wit", Role: "witness"},
	}
	cs := connect(t, &fakeBackend{status: st}, false)
	text, isErr := call(t, cs, "status", nil)
	if isErr {
		t.Fatal(text)
	}
	var o statusOut
	if err := json.Unmarshal([]byte(text), &o); err != nil {
		t.Fatal(err)
	}
	if !o.Healthy || o.MainNode != "node-a" || !strings.HasPrefix(o.Summary, "Healthy. The main computer is node-a.") ||
		o.Computers[1].Doing != "copy, following live" || o.Computers[2].Doing != "not reachable" || !strings.HasPrefix(o.AgentAccess, "read-only") {
		t.Fatalf("%+v", o)
	}

	st.Problems = []agent.Problem{{Code: "one_copy", Severity: "warning", Summary: "Writes run on one copy.", Commands: []string{"coyote status --details"}}}
	st.Warnings = []string{"Writes run on one copy.", "A note without a code."}
	cs = connect(t, &fakeBackend{status: st}, false)
	text, _ = call(t, cs, "status", nil)
	o = statusOut{}
	_ = json.Unmarshal([]byte(text), &o)
	if len(o.Problems) != 1 || o.Problems[0].Code != "one_copy" || len(o.Notes) != 1 || !strings.Contains(o.Summary, "need attention") {
		t.Fatalf("%+v", o)
	}
}

func TestExplainProblem(t *testing.T) {
	cs := connect(t, &fakeBackend{err: errors.New("agent is not needed")}, false)
	text, isErr := call(t, cs, "explain_problem", map[string]any{"code": "address_gone"})
	if isErr || !strings.Contains(text, "address_gone") || !strings.Contains(text, "Fix:") {
		t.Fatalf("%v %q", isErr, text)
	}
	text, isErr = call(t, cs, "explain_problem", nil)
	if isErr || !strings.Contains(text, "no_main") {
		t.Fatalf("list: %v %q", isErr, text)
	}
	text, isErr = call(t, cs, "explain_problem", map[string]any{"code": "nope"})
	if !isErr || !strings.Contains(text, "Next") {
		t.Fatalf("unknown: %v %q", isErr, text)
	}
}

func TestPendingConnection(t *testing.T) {
	cs := connect(t, &fakeBackend{}, false)
	text, isErr := call(t, cs, "get_connection_string", nil)
	if !isErr || !strings.Contains(text, "not ready yet") || !strings.Contains(text, "Next") {
		t.Fatalf("%v %q", isErr, text)
	}
	text, isErr = call(t, cs, "run_readonly_sql", map[string]any{"sql": "SELECT 1"})
	if !isErr || !strings.Contains(text, "not ready yet") {
		t.Fatalf("%v %q", isErr, text)
	}
	text, isErr = call(t, cs, "run_readonly_sql", map[string]any{})
	if !isErr {
		t.Fatalf("missing sql accepted: %q", text)
	}
}

func TestPlanOffline(t *testing.T) {
	st := agent.Status{Self: "id-a"}
	st.Cluster.PrimaryID, st.Cluster.PrimaryName = "id-b", "node-b"
	cs := connect(t, &fakeBackend{status: st}, false)
	no := false
	text, isErr := call(t, cs, "plan_project_database", map[string]any{
		"project_name": "Acme Shop", "orm": "Prisma", "env_files": []string{".env", ".env.local"},
		"gitignore_covers_env": no, "migration_tool": "prisma migrate",
	})
	if isErr {
		t.Fatal(text)
	}
	var p planOut
	if err := json.Unmarshal([]byte(text), &p); err != nil {
		t.Fatal(err)
	}
	if p.Database != "acme_shop" || p.User != "acme_shop_app" || p.EnvVar != "DATABASE_URL" || p.EnvFile != ".env.local" || p.CanApplyNow {
		t.Fatalf("%+v", p)
	}
	if p.ApplyArgs["create_user"] != false {
		t.Fatalf("not on the main node, but the plan creates a user: %+v", p.ApplyArgs)
	}
	joined := text
	for _, w := range []string{".gitignore", "prisma migrate", "Prisma", "agent-setup --allow-writes", "single_host_connection_string", "node-b"} {
		if !strings.Contains(joined, w) {
			t.Errorf("plan lacks %q", w)
		}
	}
	var us, me int
	for _, s := range p.Steps {
		if s.Who == "coyotedb" {
			us++
		} else {
			me++
		}
	}
	if us < 2 || me < 3 {
		t.Fatalf("steps %+v", p.Steps)
	}
}

func TestLimitsClamp(t *testing.T) {
	l := QueryLimits{}.clamp()
	if l.MaxRows != DefaultMaxRows || l.MaxBytes != DefaultMaxBytes || l.Timeout != DefaultTimeout {
		t.Fatalf("%+v", l)
	}
	l = QueryLimits{MaxRows: 1 << 30, MaxBytes: 1 << 30, Timeout: time.Hour}.clamp()
	if l.MaxRows != MaxRowsCap || l.MaxBytes != MaxBytesCap || l.Timeout != MaxTimeout {
		t.Fatalf("%+v", l)
	}
}

func TestTextValue(t *testing.T) {
	if s, cut := textValue([]byte("héllo")); s != "héllo" || cut {
		t.Fatal(s)
	}
	long := []byte(strings.Repeat("é", maxCell)) // 2 bytes each
	s, cut := textValue(long)
	if !cut || len(s) > maxCell+len("…") || !strings.HasSuffix(s, "…") || strings.Contains(s, "\\x") {
		t.Fatalf("cut %v len %d", cut, len(s))
	}
	if s, _ := textValue([]byte{0xff, 0x00}); s != "\\xff00" {
		t.Fatal(s)
	}
}

func TestScramVerifier(t *testing.T) {
	v, err := scramVerifierSalt("pencil", []byte("0123456789abcdef"), 4096)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(v, "$")
	if len(parts) != 3 || parts[0] != "SCRAM-SHA-256" || !strings.HasPrefix(parts[1], "4096:") || len(strings.Split(parts[2], ":")) != 2 {
		t.Fatalf("format %q", v)
	}
	v2, _ := scramVerifierSalt("pencil", []byte("0123456789abcdef"), 4096)
	if v != v2 {
		t.Fatal("not deterministic for one salt")
	}
	a, _ := scramVerifier("pencil")
	b, _ := scramVerifier("pencil")
	if a == b || strings.Contains(a, "pencil") {
		t.Fatal("random salt not used, or the password shows")
	}
}

func TestGeneratePassword(t *testing.T) {
	seen := map[string]bool{}
	for range 50 {
		p, err := generatePassword()
		if err != nil {
			t.Fatal(err)
		}
		if len(p) != 32 || seen[p] || strings.ContainsAny(p, "\"'\\ %&@:/?#=+") {
			t.Fatalf("bad password %q", p)
		}
		seen[p] = true
	}
}

func TestURLHelpers(t *testing.T) {
	raw := "postgresql://app:pw@10.0.0.1:5432,10.0.0.2:5432/app?sslmode=verify-full&sslrootcert=%2FUsers%2Fa%20b%2Fca.crt&target_session_attrs=read-write&connect_timeout=10"
	u, err := urlFor(raw, "shop_app", "secret", "shop")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(u, "postgresql://shop_app:secret@10.0.0.1:5432,10.0.0.2:5432/shop?") || !strings.Contains(u, "a%20b") {
		t.Fatalf("urlFor %q", u)
	}
	s, err := singleHost(u)
	if err != nil {
		t.Fatal(err)
	}
	if s != "postgresql://shop_app:secret@10.0.0.1:5432/shop?sslmode=verify-full&sslrootcert=%2FUsers%2Fa%20b%2Fca.crt&connect_timeout=10" {
		t.Fatalf("singleHost %q", s)
	}
}

func TestCreateUserSharedDatabase(t *testing.T) {
	cs := connect(t, &fakeBackend{}, true)
	text, isErr := call(t, cs, "create_app_user", map[string]any{"database": "app"})
	if !isErr || !strings.Contains(text, "shared") || !strings.Contains(text, "Next") {
		t.Fatalf("%v %q", isErr, text)
	}
	// read_only on app passes the name checks (and then needs the cluster).
	text, isErr = call(t, cs, "create_app_user", map[string]any{"database": "app", "access": "read_only"})
	if !isErr || strings.Contains(text, "shared") || !strings.Contains(text, "not ready") {
		t.Fatalf("%v %q", isErr, text)
	}
}
