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

// skipNote plans o and returns the note of its one "skip" row ("" when no
// row is skipped).
func skipNote(t *testing.T, o SetupOptions) string {
	t.Helper()
	ch, err := PlanSetup(o)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range ch {
		if c.Action == "skip" {
			return c.Note
		}
	}
	return ""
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
		if c.Existed && c.Action != "delete" || !c.Existed && c.Action != "unchanged" {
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
	if n := skipNote(t, opts(dir, ToolClaude)); !strings.Contains(n, "left alone") {
		t.Fatalf("foreign entry: %q", n)
	}
	o := opts(dir, ToolClaude)
	o.Remove = true
	apply(t, o)
	if n := skipNote(t, o); !strings.Contains(n, "does not run `coyote mcp`") || strings.Contains(n, "Add this") {
		t.Fatalf("remove of a foreign entry: %q", n)
	}
	if read(t, p) != foreign {
		t.Fatal("file changed")
	}
	write(t, p, "{ // comment\n}")
	if n := skipNote(t, opts(dir, ToolClaude)); !strings.Contains(n, "by hand") || !strings.Contains(n, `"mcpServers"`) {
		t.Fatalf("bad JSON: %q", n)
	}
	write(t, p, `[1]`)
	if skipNote(t, opts(dir, ToolClaude)) == "" {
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
	if n := skipNote(t, opts(dir, ToolCodex)); !strings.Contains(n, "outside") {
		t.Fatalf("duplicate table: %q", n)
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
	if n := skipNote(t, opts(dir, ToolAgents)); !strings.Contains(n, "markers") {
		t.Fatalf("broken markers: %q", n)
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

// Every tool's file has the shape its documentation gives, and a second run
// changes nothing.
func TestSetupEveryToolsShape(t *testing.T) {
	dir := t.TempDir()
	o := opts(dir, AllTools...)
	o.Args = []string{"mcp", "--allow-writes"}
	apply(t, o)
	decode := func(rel string, v any) {
		t.Helper()
		if err := json.Unmarshal([]byte(read(t, filepath.Join(dir, rel))), v); err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
	}
	// Antigravity and Gemini CLI: command and args, no type.
	for _, rel := range []string{".agents/mcp_config.json", ".gemini/settings.json"} {
		var cfg struct {
			MCPServers map[string]map[string]any `json:"mcpServers"`
		}
		decode(rel, &cfg)
		e := cfg.MCPServers[ServerName]
		if e["command"] != "coyote" || len(e) != 2 || len(e["args"].([]any)) != 2 {
			t.Fatalf("%s: %v", rel, e)
		}
	}
	// VS Code: the root .mcp.json it shares with Claude Code (D84); no
	// .vscode folder is made.
	var vs struct {
		MCPServers map[string]serverEntry `json:"mcpServers"`
	}
	decode(".mcp.json", &vs)
	if e := vs.MCPServers[ServerName]; e.Type != "stdio" || e.Command != "coyote" || len(e.Args) != 2 {
		t.Fatalf("vscode: %+v", e)
	}
	if fileExists(filepath.Join(dir, ".vscode")) {
		t.Fatal(".vscode made")
	}
	// OpenCode 2: mcp > servers, type local, command as one list.
	var oc struct {
		MCP struct {
			Servers map[string]struct {
				Type    string   `json:"type"`
				Command []string `json:"command"`
			} `json:"servers"`
		} `json:"mcp"`
	}
	decode("opencode.json", &oc)
	if e := oc.MCP.Servers[ServerName]; e.Type != "local" || strings.Join(e.Command, " ") != "coyote mcp --allow-writes" {
		t.Fatalf("opencode: %+v", e)
	}
	// Grok Build: the same table as Codex.
	if g := read(t, filepath.Join(dir, ".grok", "config.toml")); !strings.Contains(g, "[mcp_servers.coyotedb]\ncommand = \"coyote\"\nargs = [\"mcp\", \"--allow-writes\"]\n") {
		t.Fatalf("grok:\n%s", g)
	}
	// Gemini CLI reads GEMINI.md, not AGENTS.md: the block is in both.
	for _, rel := range []string{"AGENTS.md", "GEMINI.md"} {
		if md := read(t, filepath.Join(dir, rel)); !strings.Contains(md, "plan_project_database") {
			t.Fatalf("%s:\n%s", rel, md)
		}
	}
	for _, c := range apply(t, o) {
		if c.Action != "unchanged" {
			t.Fatalf("second run: %s %s", c.Path, c.Action)
		}
	}
}

// OpenCode's config is the project's whole opencode.json: the rest of it,
// and other servers, stay; remove gives the file back.
func TestSetupOpenCodeKeepsConfig(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "opencode.json")
	orig := `{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "timeout": {"startup": 30000},
    "servers": {"other": {"type": "local", "command": ["x"]}}
  }
}
`
	write(t, p, orig)
	apply(t, opts(dir, ToolOpenCode))
	got := read(t, p)
	if !strings.Contains(got, `"other"`) || !strings.Contains(got, `"startup": 30000`) || !strings.Contains(got, `"coyotedb"`) {
		t.Fatalf("got:\n%s", got)
	}
	o := opts(dir, ToolOpenCode)
	o.Remove = true
	apply(t, o)
	var back, want any
	_ = json.Unmarshal([]byte(read(t, p)), &back)
	_ = json.Unmarshal([]byte(orig), &want)
	if b1, b2 := mustJSON(back), mustJSON(want); string(b1) != string(b2) {
		t.Fatalf("remove did not restore:\n%s\nwant\n%s", b1, b2)
	}
	// Our entry in the list form is recognised; a foreign one is not taken.
	if !isOurs(json.RawMessage(`{"type":"local","command":["C:\\Tools\\coyote.exe","mcp"]}`)) {
		t.Fatal("list form not recognised")
	}
	write(t, p, `{"mcp": {"servers": {"coyotedb": {"type": "local", "command": ["docker", "exec", "-i", "coyote", "coyote", "mcp"]}}}}`)
	if n := skipNote(t, opts(dir, ToolOpenCode)); !strings.Contains(n, "left alone") {
		t.Fatalf("foreign entry: %q", n)
	}
	// opencode.jsonc alone is the file used; with comments it is left alone.
	_ = os.Remove(p)
	write(t, filepath.Join(dir, "opencode.jsonc"), "{\n  // mine\n}\n")
	ch, err := PlanSetup(opts(dir, ToolOpenCode))
	if err != nil || len(ch) != 1 || ch[0].Action != "skip" || filepath.Base(ch[0].Path) != "opencode.jsonc" || !strings.Contains(ch[0].Note, `"mcp" > "servers"`) {
		t.Fatalf("jsonc: %v %+v", err, ch)
	}
}

// Claude Code reads AGENTS.md only when there is no CLAUDE.md: with one,
// the block goes there too; without, no CLAUDE.md is made.
func TestSetupClaudeMD(t *testing.T) {
	dir := t.TempDir()
	for _, c := range apply(t, opts(dir, ToolClaude, ToolAgents)) {
		if strings.Contains(c.Path, "CLAUDE") {
			t.Fatalf("made %s", c.Path)
		}
	}
	p := filepath.Join(dir, ".claude", "CLAUDE.md")
	write(t, p, "# Rules\n")
	apply(t, opts(dir, ToolClaude, ToolAgents))
	if got := read(t, p); !strings.HasPrefix(got, "# Rules\n\n"+mdBegin) {
		t.Fatalf("CLAUDE.md:\n%s", got)
	}
	// Not chosen: not touched.
	q := filepath.Join(dir, "CLAUDE.md")
	write(t, q, "x\n")
	apply(t, opts(dir, ToolCodex, ToolAgents))
	if read(t, q) != "x\n" {
		t.Fatal("CLAUDE.md changed for codex")
	}
	// Remove takes the block out of every file it is in.
	o := opts(dir)
	o.Tools, o.Remove = AllTools, true
	apply(t, o)
	if got := read(t, p); got != "# Rules\n" {
		t.Fatalf("after remove: %q", got)
	}
	if fileExists(filepath.Join(dir, "AGENTS.md")) {
		t.Fatal("AGENTS.md left")
	}
}

// One file that cannot be changed does not block the others: it is a skip
// row, the rest are written; on --remove too, with removal words.
func TestSetupOneBadFileDoesNotBlockOthers(t *testing.T) {
	dir := t.TempDir()
	jsonc := filepath.Join(dir, "opencode.jsonc")
	write(t, jsonc, "{\n  // mine\n  \"theme\": \"x\"\n}\n")
	cur := filepath.Join(dir, ".cursor", "mcp.json")
	foreign := `{"mcpServers": {"coyotedb": {"command": "docker", "args": ["exec", "-i", "coyote", "coyote", "mcp"]}}}`
	write(t, cur, foreign)
	ch := apply(t, opts(dir, AllTools...))
	skips := map[string]string{}
	for _, c := range ch {
		if c.Action == "skip" {
			skips[filepath.Base(c.Path)] = c.Note
		} else if c.Action != "create" {
			t.Fatalf("%s: %s", c.Path, c.Action)
		}
	}
	if len(skips) != 2 || !strings.Contains(skips["opencode.jsonc"], "Add this under") || !strings.Contains(skips["mcp.json"], "Rename or remove") {
		t.Fatalf("skips: %v", skips)
	}
	for _, rel := range []string{".mcp.json", ".codex/config.toml", ".grok/config.toml", "AGENTS.md"} {
		if !strings.Contains(read(t, filepath.Join(dir, rel)), "coyote") {
			t.Fatalf("%s not written", rel)
		}
	}
	// Remove: ours goes everywhere else; the two stay as they were, with
	// words for a removal.
	o := opts(dir, AllTools...)
	o.Remove = true
	ch = apply(t, o)
	skips = map[string]string{}
	for _, c := range ch {
		if c.Action == "skip" {
			skips[filepath.Base(c.Path)] = c.Note
		}
	}
	if n := skips["opencode.jsonc"]; !strings.Contains(n, "could not be read") || !strings.Contains(n, "delete that entry by hand") || strings.Contains(n, "Add this") {
		t.Fatalf("remove words: %q", n)
	}
	if _, ok := skips["mcp.json"]; !ok || len(skips) != 2 {
		t.Fatalf("remove skips: %v", skips)
	}
	if read(t, jsonc) != "{\n  // mine\n  \"theme\": \"x\"\n}\n" || read(t, cur) != foreign {
		t.Fatal("a skipped file changed")
	}
	if fileExists(filepath.Join(dir, ".mcp.json")) || fileExists(filepath.Join(dir, "AGENTS.md")) {
		t.Fatal("ours was not removed from the other files")
	}
}

// rows returns the rows of a plan by file, relative to dir, with "/".
func rows(t *testing.T, dir string, ch []Change) map[string]Change {
	t.Helper()
	m := map[string]Change{}
	for _, c := range ch {
		rel, _ := filepath.Rel(dir, c.Path)
		rel = filepath.ToSlash(rel)
		if _, dup := m[rel]; dup {
			t.Fatalf("two rows for %s", rel)
		}
		m[rel] = c
	}
	return m
}

const legacyOurs = `{
  "servers": {
    "coyotedb": {"type": "stdio", "command": "coyote", "args": ["mcp"]}
  }
}
`

// D84: VS Code alone gets the root .mcp.json, in the shape Claude Code
// uses; nothing under .vscode is made.
func TestSetupVSCodeFresh(t *testing.T) {
	dir := t.TempDir()
	r := rows(t, dir, apply(t, opts(dir, ToolVSCode)))
	c, ok := r[".mcp.json"]
	if len(r) != 1 || !ok || c.Tool != ToolVSCode || c.Action != "create" || c.Legacy || len(c.Also) != 0 {
		t.Fatalf("rows: %+v", r)
	}
	var cfg struct {
		MCPServers map[string]serverEntry `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(read(t, filepath.Join(dir, ".mcp.json"))), &cfg); err != nil {
		t.Fatal(err)
	}
	if e := cfg.MCPServers[ServerName]; e.Type != "stdio" || e.Command != "coyote" || strings.Join(e.Args, " ") != "mcp" {
		t.Fatalf("entry: %+v", e)
	}
	if fileExists(filepath.Join(dir, ".vscode")) {
		t.Fatal(".vscode made")
	}
	for _, c := range apply(t, opts(dir, ToolVSCode)) {
		if c.Action != "unchanged" {
			t.Fatalf("second run: %s %s", c.Path, c.Action)
		}
	}
}

// An old .vscode/mcp.json that only held our entry goes, and so does the
// .vscode folder when nothing else is in it; with other files the folder
// stays.
func TestSetupVSCodeMigratesOnlyOurs(t *testing.T) {
	for _, other := range []bool{false, true} {
		dir := t.TempDir()
		write(t, filepath.Join(dir, ".vscode", "mcp.json"), legacyOurs)
		if other {
			write(t, filepath.Join(dir, ".vscode", "settings.json"), "{}\n")
		}
		r := rows(t, dir, apply(t, opts(dir, ToolVSCode)))
		l := r[".vscode/mcp.json"]
		if !l.Legacy || l.Action != "delete" || r[".mcp.json"].Action != "create" || len(r) != 2 {
			t.Fatalf("rows: %+v", r)
		}
		if fileExists(filepath.Join(dir, ".vscode", "mcp.json")) {
			t.Fatal("old file left")
		}
		if got := fileExists(filepath.Join(dir, ".vscode")); got != other {
			t.Fatalf("other files %v: .vscode exists %v", other, got)
		}
		if other && read(t, filepath.Join(dir, ".vscode", "settings.json")) != "{}\n" {
			t.Fatal("settings.json changed")
		}
		// Again: nothing to do, and no row for the old place.
		r = rows(t, dir, apply(t, opts(dir, ToolVSCode)))
		if len(r) != 1 || r[".mcp.json"].Action != "unchanged" {
			t.Fatalf("second run: %+v", r)
		}
	}
}

// Other servers and keys in .vscode/mcp.json stay; only ours goes.
func TestSetupVSCodeMigratesKeepsOthers(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ".vscode", "mcp.json")
	orig := `{
  "inputs": [{"type": "promptString", "id": "tok", "password": true}],
  "servers": {
    "github": {"type": "http", "url": "https://api.githubcopilot.com/mcp/"},
    "coyotedb": {"type": "stdio", "command": "/opt/coyote/coyote", "args": ["mcp", "--data-dir", "/srv/coyote"]},
    "time": {"command": "uvx", "args": ["mcp-server-time"], "env": {"TZ": "${input:tok}"}}
  }
}
`
	want := `{
  "inputs": [{"type": "promptString", "id": "tok", "password": true}],
  "servers": {
    "github": {"type": "http", "url": "https://api.githubcopilot.com/mcp/"},
    "time": {"command": "uvx", "args": ["mcp-server-time"], "env": {"TZ": "${input:tok}"}}
  }
}
`
	write(t, p, orig)
	r := rows(t, dir, apply(t, opts(dir, ToolVSCode)))
	if l := r[".vscode/mcp.json"]; !l.Legacy || l.Action != "update" {
		t.Fatalf("rows: %+v", r)
	}
	var got, exp any
	if err := json.Unmarshal([]byte(read(t, p)), &got); err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal([]byte(want), &exp)
	if b1, b2 := mustJSON(got), mustJSON(exp); string(b1) != string(b2) {
		t.Fatalf("got\n%s\nwant\n%s", b1, b2)
	}
	// Order kept: inputs, then github before time.
	s := read(t, p)
	if strings.Index(s, `"inputs"`) > strings.Index(s, `"servers"`) || strings.Index(s, `"github"`) > strings.Index(s, `"time"`) {
		t.Fatalf("order changed:\n%s", s)
	}
	if !strings.Contains(read(t, filepath.Join(dir, ".mcp.json")), ServerName) {
		t.Fatal(".mcp.json not written")
	}
	// A coyotedb entry there that is not ours (the docker exec form) is left
	// alone on setup, without a row, and named on --remove.
	foreign := `{"servers": {"coyotedb": {"command": "docker", "args": ["exec", "-i", "coyote", "coyote", "mcp"]}}}`
	write(t, p, foreign)
	if r := rows(t, dir, apply(t, opts(dir, ToolVSCode))); len(r) != 1 {
		t.Fatalf("foreign on setup: %+v", r)
	}
	o := opts(dir, ToolVSCode)
	o.Remove = true
	r = rows(t, dir, apply(t, o))
	if l := r[".vscode/mcp.json"]; l.Action != "skip" || !l.Legacy || !strings.Contains(l.Note, "Delete it by hand") {
		t.Fatalf("foreign on remove: %+v", r)
	}
	if read(t, p) != foreign {
		t.Fatal("foreign file changed")
	}
}

// Claude Code and VS Code together: .mcp.json is planned once, in the
// Claude Code row, which names VS Code too; the old place is still cleaned.
func TestSetupClaudeAndVSCodeOneFile(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, ".vscode", "mcp.json"), legacyOurs)
	ch := apply(t, opts(dir, ToolClaude, ToolVSCode))
	r := rows(t, dir, ch)
	m := r[".mcp.json"]
	if len(r) != 2 || m.Tool != ToolClaude || strings.Join(m.Also, ",") != ToolVSCode || m.Action != "create" || r[".vscode/mcp.json"].Action != "delete" {
		t.Fatalf("rows: %+v", r)
	}
	if n := strings.Count(read(t, filepath.Join(dir, ".mcp.json")), `"coyotedb"`); n != 1 {
		t.Fatalf("%d entries", n)
	}
	// With all tools the same holds.
	r = rows(t, dir, apply(t, opts(dir, AllTools...)))
	if m := r[".mcp.json"]; m.Tool != ToolClaude || strings.Join(m.Also, ",") != ToolVSCode || m.Action != "unchanged" {
		t.Fatalf("all: %+v", m)
	}
	// A .mcp.json that cannot be read: VS Code keeps its old entry.
	write(t, filepath.Join(dir, ".vscode", "mcp.json"), legacyOurs)
	write(t, filepath.Join(dir, ".mcp.json"), "{ // mine\n}\n")
	r = rows(t, dir, apply(t, opts(dir, ToolClaude, ToolVSCode)))
	if r[".mcp.json"].Action != "skip" || len(r) != 1 || read(t, filepath.Join(dir, ".vscode", "mcp.json")) != legacyOurs {
		t.Fatalf("skip: %+v", r)
	}
	r = rows(t, dir, apply(t, opts(dir, ToolVSCode)))
	if r[".mcp.json"].Action != "skip" || len(r) != 1 || read(t, filepath.Join(dir, ".vscode", "mcp.json")) != legacyOurs {
		t.Fatalf("skip, vscode alone: %+v", r)
	}
}

// --remove takes ours out of both places; other servers stay.
func TestSetupVSCodeRemoveBoth(t *testing.T) {
	for _, tools := range [][]string{{ToolVSCode}, AllTools} {
		dir := t.TempDir()
		apply(t, opts(dir, ToolVSCode))
		write(t, filepath.Join(dir, ".vscode", "mcp.json"), `{"servers": {"other": {"command": "x"}, "coyotedb": {"type": "stdio", "command": "coyote", "args": ["mcp"]}}}`)
		o := opts(dir, tools...)
		o.Remove = true
		r := rows(t, dir, apply(t, o))
		if r[".mcp.json"].Action != "delete" || r[".vscode/mcp.json"].Action != "update" || !r[".vscode/mcp.json"].Legacy {
			t.Fatalf("%v: %+v", tools, r)
		}
		if fileExists(filepath.Join(dir, ".mcp.json")) {
			t.Fatal(".mcp.json left")
		}
		got := read(t, filepath.Join(dir, ".vscode", "mcp.json"))
		if strings.Contains(got, ServerName) || !strings.Contains(got, `"other"`) {
			t.Fatalf("after remove:\n%s", got)
		}
		// Only ours in the old file: it goes, and the empty folder too.
		write(t, filepath.Join(dir, ".vscode", "mcp.json"), legacyOurs)
		r = rows(t, dir, apply(t, o))
		if r[".vscode/mcp.json"].Action != "delete" || fileExists(filepath.Join(dir, ".vscode", "mcp.json")) {
			t.Fatalf("%v: %+v", tools, r)
		}
		if os.Remove(filepath.Join(dir, ".vscode")) == nil {
			// It would only succeed if the folder had been left behind empty.
			t.Fatal("empty .vscode left")
		}
	}
}

// D85: Antigravity and Gemini CLI are one entry. Either key writes both MCP
// files (each tool reads only its own), with agents also GEMINI.md, and a
// second run changes nothing.
func TestSetupAntigravityGeminiPair(t *testing.T) {
	for _, key := range []string{ToolAntigravity, ToolGemini} {
		dir := t.TempDir()
		r := rows(t, dir, apply(t, opts(dir, key)))
		if len(r) != 2 || r[".agents/mcp_config.json"].Tool != ToolAntigravity || r[".gemini/settings.json"].Tool != ToolGemini {
			t.Fatalf("%s: rows %+v", key, r)
		}
		for rel, c := range r {
			if c.Action != "create" {
				t.Fatalf("%s: %s %s", key, rel, c.Action)
			}
			var cfg struct {
				MCPServers map[string]map[string]any `json:"mcpServers"`
			}
			if err := json.Unmarshal([]byte(read(t, filepath.Join(dir, rel))), &cfg); err != nil {
				t.Fatalf("%s: %s: %v", key, rel, err)
			}
			if e := cfg.MCPServers[ServerName]; e["command"] != "coyote" || len(e) != 2 {
				t.Fatalf("%s: %s: %v", key, rel, e)
			}
		}
		for _, c := range apply(t, opts(dir, key)) {
			if c.Action != "unchanged" {
				t.Fatalf("%s: second run: %s %s", key, c.Path, c.Action)
			}
		}
		// With the instructions: AGENTS.md and GEMINI.md, whichever key.
		dir = t.TempDir()
		r = rows(t, dir, apply(t, opts(dir, key, ToolAgents)))
		if len(r) != 4 || !r["GEMINI.md"].Instr || r["GEMINI.md"].Tool != ToolGemini || !r["AGENTS.md"].Instr {
			t.Fatalf("%s with agents: rows %+v", key, r)
		}
	}
}

// --remove with either key takes ours out of both files and GEMINI.md;
// other servers in them stay.
func TestSetupAntigravityGeminiRemoveBoth(t *testing.T) {
	for _, key := range []string{ToolAntigravity, ToolGemini} {
		dir := t.TempDir()
		apply(t, opts(dir, ToolGemini, ToolAgents))
		gem := filepath.Join(dir, ".gemini", "settings.json")
		write(t, gem, `{"theme": "dark", "mcpServers": {"coyotedb": {"command": "coyote", "args": ["mcp"]}}}`)
		o := opts(dir, key, ToolAgents)
		o.Remove = true
		r := rows(t, dir, apply(t, o))
		if r[".agents/mcp_config.json"].Action != "delete" || r[".gemini/settings.json"].Action != "update" || r["GEMINI.md"].Action != "delete" {
			t.Fatalf("%s: rows %+v", key, r)
		}
		if fileExists(filepath.Join(dir, ".agents")) || fileExists(filepath.Join(dir, "GEMINI.md")) {
			t.Fatalf("%s: .agents or GEMINI.md left", key)
		}
		if g := read(t, gem); strings.Contains(g, ServerName) || !strings.Contains(g, `"theme": "dark"`) {
			t.Fatalf("%s: settings.json:\n%s", key, g)
		}
	}
}

func TestWithPairs(t *testing.T) {
	for _, c := range []struct{ in, want []string }{
		{[]string{ToolGemini}, []string{ToolGemini, ToolAntigravity}},
		{[]string{ToolClaude, ToolAntigravity, ToolAgents}, []string{ToolClaude, ToolAntigravity, ToolGemini, ToolAgents}},
		{[]string{ToolGemini, ToolAntigravity}, []string{ToolGemini, ToolAntigravity}},
		{[]string{ToolCodex}, []string{ToolCodex}},
		{AllTools, AllTools},
	} {
		if got := WithPairs(c.in); strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("WithPairs(%v) = %v, want %v", c.in, got, c.want)
		}
	}
}
