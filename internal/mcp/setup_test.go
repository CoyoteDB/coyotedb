package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func opts(dir string, tools ...string) SetupOptions {
	return SetupOptions{Dir: dir, Command: "coyote", Args: []string{"mcp"}, Tools: tools}
}

func apply(t *testing.T, o SetupOptions) []Change {
	t.Helper()
	ch, err := PlanSetup(o)
	if err != nil {
		t.Fatal(err)
	}
	if err := ApplySetup(ch); err != nil {
		t.Fatal(err)
	}
	return ch
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSetupFreshAndIdempotent(t *testing.T) {
	dir := t.TempDir()
	ch := apply(t, opts(dir, AllTools...))
	for _, c := range ch {
		if c.Action != "create" {
			t.Fatalf("%s: %s", c.Path, c.Action)
		}
	}
	var cfg struct {
		MCPServers map[string]serverEntry `json:"mcpServers"`
	}
	for _, p := range []string{".mcp.json", ".cursor/mcp.json"} {
		if err := json.Unmarshal([]byte(read(t, filepath.Join(dir, p))), &cfg); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		e := cfg.MCPServers[ServerName]
		if e.Type != "stdio" || e.Command != "coyote" || len(e.Args) != 1 || e.Args[0] != "mcp" {
			t.Fatalf("%s: %+v", p, e)
		}
	}
	toml := read(t, filepath.Join(dir, ".codex", "config.toml"))
	if !strings.Contains(toml, "[mcp_servers.coyotedb]\ncommand = \"coyote\"\nargs = [\"mcp\"]\n") {
		t.Fatalf("codex:\n%s", toml)
	}
	md := read(t, filepath.Join(dir, "AGENTS.md"))
	if !strings.HasPrefix(md, mdBegin) || !strings.Contains(md, "plan_project_database") || !strings.HasSuffix(md, mdEnd+"\n") {
		t.Fatalf("AGENTS.md:\n%s", md)
	}
	// Again: nothing changes.
	for _, c := range apply(t, opts(dir, AllTools...)) {
		if c.Action != "unchanged" {
			t.Fatalf("second run: %s %s", c.Path, c.Action)
		}
	}
	// Remove: every file goes (only ours was in them), and the folders.
	o := opts(dir, AllTools...)
	o.Remove = true
	for _, c := range apply(t, o) {
		if c.Action != "delete" {
			t.Fatalf("remove: %s %s", c.Path, c.Action)
		}
	}
	left, _ := os.ReadDir(dir)
	if len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
	// Remove again: nothing to do.
	for _, c := range apply(t, o) {
		if c.Action != "unchanged" {
			t.Fatalf("second remove: %s %s", c.Path, c.Action)
		}
	}
}

func TestSetupKeepsExistingJSON(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ".mcp.json")
	orig := `{
  "mcpServers": {
    "github": {"command": "gh-mcp", "args": ["--x"], "env": {"TOKEN": "${GITHUB_TOKEN}"}}
  },
  "zzz": [1, 2.50, {"keep": true}]
}
`
	write(t, p, orig)
	apply(t, opts(dir, ToolClaude))
	got := read(t, p)
	var v struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
		ZZZ        json.RawMessage            `json:"zzz"`
	}
	if err := json.Unmarshal([]byte(got), &v); err != nil {
		t.Fatal(err)
	}
	if len(v.MCPServers) != 2 || !strings.Contains(string(v.MCPServers["github"]), "${GITHUB_TOKEN}") || !strings.Contains(string(v.ZZZ), "2.50") {
		t.Fatalf("lost content:\n%s", got)
	}
	// Order kept: github before ours, mcpServers before zzz.
	if strings.Index(got, `"github"`) > strings.Index(got, `"coyotedb"`) || strings.Index(got, `"mcpServers"`) > strings.Index(got, `"zzz"`) {
		t.Fatalf("order changed:\n%s", got)
	}
	// Change the mode: our entry is updated in place.
	o := opts(dir, ToolClaude)
	o.Args = []string{"mcp", "--allow-writes"}
	ch := apply(t, o)
	if ch[0].Action != "update" || !strings.Contains(read(t, p), "--allow-writes") {
		t.Fatalf("update: %+v\n%s", ch[0].Action, read(t, p))
	}
	// Remove: only ours goes, the file stays with the rest.
	o.Remove = true
	apply(t, o)
	got = read(t, p)
	if strings.Contains(got, ServerName) || !strings.Contains(got, "${GITHUB_TOKEN}") || !strings.Contains(got, "2.50") {
		t.Fatalf("after remove:\n%s", got)
	}
	var back, want any
	_ = json.Unmarshal([]byte(got), &back)
	_ = json.Unmarshal([]byte(orig), &want)
	b1, _ := json.Marshal(back)
	b2, _ := json.Marshal(want)
	if string(b1) != string(b2) {
		t.Fatalf("remove did not restore the content:\n%s\nwant\n%s", b1, b2)
	}
}

func TestSetupRefusesForeignEntryAndBadJSON(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ".mcp.json")
	foreign := `{"mcpServers": {"coyotedb": {"command": "something-else"}}}`
	write(t, p, foreign)
	if _, err := PlanSetup(opts(dir, ToolClaude)); err == nil || !strings.Contains(err.Error(), "left alone") {
		t.Fatalf("foreign entry: %v", err)
	}
	o := opts(dir, ToolClaude)
	o.Remove = true
	if _, err := PlanSetup(o); err == nil {
		t.Fatal("remove took a foreign entry")
	}
	if read(t, p) != foreign {
		t.Fatal("file changed")
	}
	write(t, p, "{ // comment\n}")
	if _, err := PlanSetup(opts(dir, ToolClaude)); err == nil || !strings.Contains(err.Error(), "by hand") {
		t.Fatalf("bad JSON: %v", err)
	}
	write(t, p, `[1]`)
	if _, err := PlanSetup(opts(dir, ToolClaude)); err == nil {
		t.Fatal("array accepted")
	}
}

func TestSetupWindowsPathAndCRLF(t *testing.T) {
	dir := t.TempDir()
	o := opts(dir, ToolCodex, ToolClaude)
	o.Command = `C:\Program Files\CoyoteDB\coyote.exe`
	o.Args = []string{"mcp", "--data-dir", `C:\ProgramData\CoyoteDB`}
	write(t, filepath.Join(dir, ".codex", "config.toml"), "model = \"x\"\r\n\r\n[profiles.a]\r\nmodel = \"y\"\r\n")
	apply(t, o)
	toml := read(t, filepath.Join(dir, ".codex", "config.toml"))
	if !strings.Contains(toml, `command = "C:\\Program Files\\CoyoteDB\\coyote.exe"`+"\r\n") ||
		!strings.HasPrefix(toml, "model = \"x\"\r\n\r\n[profiles.a]\r\nmodel = \"y\"\r\n\r\n# BEGIN coyotedb") {
		t.Fatalf("codex:\n%q", toml)
	}
	var cfg struct {
		MCPServers map[string]serverEntry `json:"mcpServers"`
	}
	_ = json.Unmarshal([]byte(read(t, filepath.Join(dir, ".mcp.json"))), &cfg)
	if !isOurs(mustJSON(cfg.MCPServers[ServerName])) {
		t.Fatal("a Windows path to coyote.exe is not recognised as ours")
	}
	// Remove gives back exactly the user's file.
	o.Remove = true
	apply(t, o)
	if got := read(t, filepath.Join(dir, ".codex", "config.toml")); got != "model = \"x\"\r\n\r\n[profiles.a]\r\nmodel = \"y\"\r\n" {
		t.Fatalf("after remove: %q", got)
	}
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func TestSetupCodexDuplicateTable(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, ".codex", "config.toml"), "[mcp_servers.coyotedb]\ncommand = \"x\"\n")
	if _, err := PlanSetup(opts(dir, ToolCodex)); err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("duplicate table: %v", err)
	}
}

func TestSetupAgentsMDKeepsText(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "AGENTS.md")
	user := "# My project\n\nRun `make test`.\n\n## More\nText after."
	write(t, p, user)
	apply(t, opts(dir, ToolAgents))
	got := read(t, p)
	if !strings.HasPrefix(got, user+"\n\n"+mdBegin) {
		t.Fatalf("got:\n%s", got)
	}
	// The user adds text after our block; a mode change keeps it.
	write(t, p, got+"\n## Later\nMine.\n")
	o := opts(dir, ToolAgents)
	o.AllowWrites = true
	apply(t, o)
	got = read(t, p)
	if !strings.Contains(got, "Changes are on") || !strings.HasSuffix(got, "## Later\nMine.\n") || !strings.HasPrefix(got, user) {
		t.Fatalf("got:\n%s", got)
	}
	o.Remove = true
	apply(t, o)
	if got := read(t, p); got != user+"\n\n## Later\nMine.\n" {
		t.Fatalf("after remove: %q", got)
	}
	// A broken marker pair: left alone.
	write(t, p, "x\n"+mdBegin+" -->\nhalf\n")
	if _, err := PlanSetup(opts(dir, ToolAgents)); err == nil || !strings.Contains(err.Error(), "markers") {
		t.Fatalf("broken markers: %v", err)
	}
}

func TestSetupDryRunWritesNothing(t *testing.T) {
	dir := t.TempDir()
	ch, err := PlanSetup(opts(dir, AllTools...))
	if err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Fatalf("planning wrote %v", left)
	}
	for _, c := range ch {
		if c.Action != "create" || len(c.Content) == 0 {
			t.Fatalf("%+v", c)
		}
		// What the plan shows is exactly what is written.
		if err := ApplySetup([]Change{c}); err != nil {
			t.Fatal(err)
		}
		if read(t, c.Path) != string(c.Content) {
			t.Fatalf("%s: written content differs from the dry run", c.Path)
		}
	}
}

func TestSetupNoSecrets(t *testing.T) {
	dir := t.TempDir()
	for _, c := range apply(t, opts(dir, AllTools...)) {
		s := read(t, c.Path)
		for _, bad := range []string{"postgresql://", "sslrootcert", "@127.0.0.1"} {
			if strings.Contains(strings.ToLower(s), bad) {
				t.Errorf("%s contains %q", c.Path, bad)
			}
		}
	}
}

func TestSetupJSONIndent(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, ".mcp.json"), `{"mcpServers":{"other":{"command":"x"}}}`)
	apply(t, opts(dir, ToolClaude))
	want := "{\n  \"mcpServers\": {\n    \"other\": {\n      \"command\": \"x\"\n    },\n    \"coyotedb\": {\n      \"type\": \"stdio\",\n      \"command\": \"coyote\",\n      \"args\": [\n        \"mcp\"\n      ]\n    }\n  }\n}\n"
	if got := read(t, filepath.Join(dir, ".mcp.json")); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}
