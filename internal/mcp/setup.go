package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/durable"
)

// Tools agent-setup knows. Each one's file and format was checked against
// the tool's own documentation and, where the tool runs without an
// account, against the tool itself (the coding-tools test report).
const (
	ToolClaude      = "claude"      // Claude Code: <project>/.mcp.json, "mcpServers" (also read by Grok Build and VS Code)
	ToolCodex       = "codex"       // Codex: <project>/.codex/config.toml, [mcp_servers.NAME] (trusted projects only)
	ToolCursor      = "cursor"      // Cursor: <project>/.cursor/mcp.json, "mcpServers"
	ToolAntigravity = "antigravity" // Antigravity CLI (agy): <project>/.agents/mcp_config.json, "mcpServers"; always with ToolGemini (D85)
	ToolGemini      = "gemini"      // Gemini CLI: <project>/.gemini/settings.json, "mcpServers" (trusted folders only); always with ToolAntigravity (D85)
	ToolGrok        = "grok"        // Grok Build: <project>/.grok/config.toml, [mcp_servers.NAME] (trusted folders only)
	ToolOpenCode    = "opencode"    // OpenCode 2: <project>/opencode.json, "mcp" > "servers", command as a list
	ToolVSCode      = "vscode"      // VS Code (Copilot): <project>/.mcp.json, the same entry as Claude Code (D84); our old entry in .vscode/mcp.json is taken out
	ToolAgents      = "agents"      // AGENTS.md (and CLAUDE.md, GEMINI.md where those tools read them): a marked block
)

// AllTools in the order they are written.
var AllTools = []string{ToolClaude, ToolCodex, ToolCursor, ToolAntigravity, ToolGemini, ToolGrok, ToolOpenCode, ToolVSCode, ToolAgents}

// pairedTools are set up together: choosing one chooses all of its group.
// Antigravity CLI (agy) is Gemini CLI's successor, but each reads only its
// own MCP file (.agents/mcp_config.json, .gemini/settings.json; both
// checked with the real tools), so both files are written, plus GEMINI.md
// (D85).
var pairedTools = [][]string{{ToolAntigravity, ToolGemini}}

// WithPairs is tools plus every tool paired with one of them, in the order
// given; the partner follows the first of its group.
func WithPairs(tools []string) []string {
	var out []string
	add := func(t string) {
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	for _, t := range tools {
		add(t)
		for _, g := range pairedTools {
			if slices.Contains(g, t) {
				for _, p := range g {
					add(p)
				}
			}
		}
	}
	return out
}

// SetupOptions say what agent-setup writes.
type SetupOptions struct {
	Dir         string   // the project folder
	Command     string   // the program the tool starts ("coyote" or a full path)
	Args        []string // its arguments, starting with "mcp"
	Tools       []string // which of AllTools
	Remove      bool     // take our entries out instead
	AllowWrites bool     // for the AGENTS.md text
}

// Change is one file agent-setup writes, deletes or leaves alone.
type Change struct {
	Tool    string
	Path    string
	Action  string // "create", "update", "delete", "unchanged"
	Content []byte // the whole new file (create, update)
	Existed bool   // the file was there before
	Instr   bool   // an instructions file (AGENTS.md, CLAUDE.md, GEMINI.md), not a tool's MCP config
	// Also: other tools that read this same file. The root .mcp.json serves
	// Claude Code and VS Code and is written once (D84).
	Also []string
	// Legacy: our old entry in .vscode/mcp.json, taken out because VS Code
	// now reads the root .mcp.json (D84). Not a tool's config being set up.
	Legacy bool
	// Note, for "skip": why the file was left alone and what to do by hand.
	Note string
}

// SkipError is a file agent-setup leaves alone: it cannot read it, or it
// holds something that is not ours. The other files are still written.
type SkipError struct{ Reason string }

func (e *SkipError) Error() string { return e.Reason }

func skipf(format string, a ...any) error { return &SkipError{fmt.Sprintf(format, a...)} }

// jsonFile is where a tool keeps its servers in a JSON file: the keys down
// to the object of servers, and how one entry looks.
type jsonFile struct {
	rel   []string // the file, relative to the project
	keys  []string // down to the object that holds the servers
	entry func(o SetupOptions) any
}

func stdioEntry(o SetupOptions) any {
	return serverEntry{Type: "stdio", Command: o.Command, Args: o.Args}
}

// plainEntry: command and args only, as Antigravity's and Gemini CLI's
// documentation write it (neither lists a "type" for a local server).
func plainEntry(o SetupOptions) any {
	return struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}{o.Command, o.Args}
}

// openCodeEntry: OpenCode 2 wants "type": "local" and the command and its
// arguments in one list.
func openCodeEntry(o SetupOptions) any {
	return struct {
		Type    string   `json:"type"`
		Command []string `json:"command"`
	}{"local", append([]string{o.Command}, o.Args...)}
}

var jsonFiles = map[string]jsonFile{
	ToolClaude:      {[]string{".mcp.json"}, []string{"mcpServers"}, stdioEntry},
	ToolCursor:      {[]string{".cursor", "mcp.json"}, []string{"mcpServers"}, stdioEntry},
	ToolAntigravity: {[]string{".agents", "mcp_config.json"}, []string{"mcpServers"}, plainEntry},
	ToolGemini:      {[]string{".gemini", "settings.json"}, []string{"mcpServers"}, plainEntry},
	ToolOpenCode:    {[]string{"opencode.json"}, []string{"mcp", "servers"}, openCodeEntry},
	ToolVSCode:      {[]string{".mcp.json"}, []string{"mcpServers"}, stdioEntry},
}

// vscodeLegacy is where agent-setup wrote VS Code's entry before D84. The
// Copilot agent of VS Code 1.148 does not read it (it reads the root
// .mcp.json and asks to migrate .vscode/mcp.json), so our entry there is
// taken out; other servers and keys in that file stay.
var vscodeLegacy = jsonFile{[]string{".vscode", "mcp.json"}, []string{"servers"}, stdioEntry}

// tomlFiles: tools that keep [mcp_servers.NAME] tables in a TOML file.
var tomlFiles = map[string][]string{
	ToolCodex: {".codex", "config.toml"},
	ToolGrok:  {".grok", "config.toml"},
}

// madeFolders are folders agent-setup may create; --remove takes them
// away again when they end up empty.
var madeFolders = []string{".cursor", ".codex", ".agents", ".gemini", ".grok", ".vscode"}

// PlanSetup works out every change without touching anything.
func PlanSetup(o SetupOptions) ([]Change, error) {
	if o.Dir == "" {
		return nil, errors.New("no project folder")
	}
	if !o.Remove && (o.Command == "" || len(o.Args) == 0 || o.Args[0] != "mcp") {
		return nil, errors.New("the command must be `" + brand.Command + " mcp ...`")
	}
	for _, t := range o.Tools {
		if !slices.Contains(AllTools, t) {
			return nil, fmt.Errorf("unknown tool %q (known: %s)", t, strings.Join(AllTools, ", "))
		}
	}
	o.Tools = WithPairs(o.Tools)
	var out []Change
	for _, t := range AllTools {
		if !slices.Contains(o.Tools, t) {
			continue
		}
		if t == ToolAgents {
			out = append(out, planInstructions(o)...)
			continue
		}
		if t == ToolVSCode && slices.Contains(o.Tools, ToolClaude) {
			// The same .mcp.json as Claude Code: written once, in the
			// Claude Code row, which names VS Code too.
			for i := range out {
				if out[i].Tool == ToolClaude && !out[i].Instr {
					out[i].Also = append(out[i].Also, ToolVSCode)
					out = append(out, planVSCodeLegacy(o, out[i])...)
					break
				}
			}
			continue
		}
		var c Change
		var err error
		var path string
		if rel := tomlFiles[t]; rel != nil {
			path = filepath.Join(append([]string{o.Dir}, rel...)...)
			c, err = planTOML(t, path, o)
		} else {
			f := jsonFiles[t]
			path = filepath.Join(append([]string{o.Dir}, f.rel...)...)
			if t == ToolOpenCode {
				path = openCodePath(o.Dir)
			}
			c, err = planJSON(t, path, f, o)
		}
		c = orSkip(t, path, c, err)
		out = append(out, c)
		if t == ToolVSCode {
			out = append(out, planVSCodeLegacy(o, c)...)
		}
	}
	return out, nil
}

// planVSCodeLegacy takes our entry out of an old .vscode/mcp.json, the way
// --remove does (the file goes only when nothing else is left in it). On
// setup it runs only once the root .mcp.json is in place (main is not a
// skip), so VS Code never ends up with neither; an entry named coyotedb
// that is not ours is then left alone without a row. On --remove such an
// entry gets the usual "delete it by hand" row.
func planVSCodeLegacy(o SetupOptions, main Change) []Change {
	if !o.Remove && main.Action == "skip" {
		return nil
	}
	path := filepath.Join(append([]string{o.Dir}, vscodeLegacy.rel...)...)
	ro := o
	ro.Remove = true
	c, err := planJSON(ToolVSCode, path, vscodeLegacy, ro)
	if err != nil && !o.Remove {
		return nil
	}
	c = orSkip(ToolVSCode, path, c, err)
	if c.Action == "unchanged" {
		return nil
	}
	c.Legacy = true
	return []Change{c}
}

// orSkip turns a file that cannot be planned into a "skip" row, so one
// file never blocks the others.
func orSkip(tool, path string, c Change, err error) Change {
	if err == nil {
		return c
	}
	_, existed, _ := readMaybe(path)
	return Change{Tool: tool, Path: path, Action: "skip", Existed: existed, Note: err.Error()}
}

// openCodePath: OpenCode reads opencode.json or opencode.jsonc at the
// project's top; the one that is there, else opencode.json.
func openCodePath(dir string) string {
	if c := filepath.Join(dir, "opencode.jsonc"); fileExists(c) && !fileExists(filepath.Join(dir, "opencode.json")) {
		return c
	}
	return filepath.Join(dir, "opencode.json")
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// ApplySetup writes the changes (each file replaced atomically).
//
// "skip" and "unchanged" rows are not touched.
func ApplySetup(changes []Change) error {
	for _, c := range changes {
		switch c.Action {
		case "create", "update":
			if err := os.MkdirAll(filepath.Dir(c.Path), 0o755); err != nil {
				return fmt.Errorf("create the folder for %s: %w", c.Path, err)
			}
			perm := fs.FileMode(0o644)
			if st, err := os.Stat(c.Path); err == nil {
				perm = st.Mode().Perm()
			}
			if err := durable.WriteFile(c.Path, c.Content, perm); err != nil {
				return fmt.Errorf("write %s: %w", c.Path, err)
			}
		case "delete":
			if err := os.Remove(c.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("delete %s: %w", c.Path, err)
			}
			// A folder we may have made (.cursor, .codex, ...) goes if empty.
			if d := filepath.Dir(c.Path); slices.Contains(madeFolders, filepath.Base(d)) {
				_ = os.Remove(d) // only succeeds when empty
			}
		}
	}
	return nil
}

func readMaybe(path string) ([]byte, bool, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return nil, false, skipf("could not be read (%v), so it was left alone", err)
	}
	return b, true, nil
}

func newline(b []byte) string {
	if bytes.Contains(b, []byte("\r\n")) {
		return "\r\n"
	}
	return "\n"
}

func decide(tool, path string, old []byte, existed bool, next []byte, del bool) Change {
	c := Change{Tool: tool, Path: path, Existed: existed}
	switch {
	case del && existed:
		c.Action = "delete"
	case del || (existed && bytes.Equal(old, next)):
		c.Action = "unchanged"
	case existed:
		c.Action, c.Content = "update", next
	default:
		c.Action, c.Content = "create", next
	}
	return c
}

// ---- JSON (Claude Code .mcp.json, Cursor .cursor/mcp.json) ----

// member is one key of a JSON object, its value kept as written.
type member struct {
	Key string
	Val json.RawMessage
}

// parseObject reads a JSON object keeping the order of its keys.
func parseObject(b []byte) ([]member, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	t, err := d.Token()
	if err != nil {
		return nil, err
	}
	if t != json.Delim('{') {
		return nil, errors.New("it is not a JSON object")
	}
	var out []member
	for d.More() {
		kt, err := d.Token()
		if err != nil {
			return nil, err
		}
		k, _ := kt.(string)
		var v json.RawMessage
		if err := d.Decode(&v); err != nil {
			return nil, err
		}
		for _, m := range out {
			if m.Key == k {
				return nil, fmt.Errorf("the key %q appears twice", k)
			}
		}
		out = append(out, member{k, v})
	}
	if _, err := d.Token(); err != nil {
		return nil, err
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errors.New("there is more text after the JSON object")
	}
	return out, nil
}

// encodeObject writes members as indented JSON.
func encodeObject(ms []member, indent string) ([]byte, error) {
	if len(ms) == 0 {
		return []byte("{}"), nil
	}
	var b bytes.Buffer
	b.WriteString("{\n")
	for i, m := range ms {
		k, _ := json.Marshal(m.Key)
		var v bytes.Buffer
		if err := json.Indent(&v, m.Val, indent+"  ", "  "); err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "%s  %s: %s", indent, k, v.Bytes())
		if i < len(ms)-1 {
			b.WriteByte(',')
		}
		b.WriteByte('\n')
	}
	b.WriteString(indent + "}")
	return b.Bytes(), nil
}

type serverEntry struct {
	Type    string   `json:"type,omitempty"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

// isOurs: an entry that starts `coyote mcp`, with the command and its
// arguments apart ("command": "coyote", "args": ["mcp"]) or in one list
// ("command": ["coyote", "mcp"], OpenCode).
func isOurs(raw json.RawMessage) bool {
	var e struct {
		Command json.RawMessage `json:"command"`
		Args    []string        `json:"args"`
	}
	if json.Unmarshal(raw, &e) != nil {
		return false
	}
	var cmd string
	args := e.Args
	if json.Unmarshal(e.Command, &cmd) != nil {
		var list []string
		if json.Unmarshal(e.Command, &list) != nil || len(list) == 0 {
			return false
		}
		cmd, args = list[0], list[1:]
	}
	if len(args) == 0 || args[0] != "mcp" {
		return false
	}
	// Either separator: a config written on Windows may be read anywhere.
	base := cmd[strings.LastIndexAny(cmd, `/\`)+1:]
	base = strings.TrimSuffix(strings.ToLower(base), ".exe")
	return base == brand.Command
}

// editServers sets (val != nil) or takes out (val == nil) the member name
// of the object found by following keys from raw. It returns the new
// object (nil when it ends up empty after a removal) and the old value of
// name. where names the place for error messages.
func editServers(raw json.RawMessage, keys []string, name string, val json.RawMessage, where string) (json.RawMessage, json.RawMessage, error) {
	var ms []member
	if len(bytes.TrimSpace(raw)) > 0 {
		var err error
		if ms, err = parseObject(raw); err != nil {
			return nil, nil, fmt.Errorf("%s is not an object", where)
		}
	}
	key := name
	if len(keys) > 0 {
		key = keys[0]
	}
	i := slices.IndexFunc(ms, func(m member) bool { return m.Key == key })
	var old json.RawMessage
	next := val
	if len(keys) > 0 {
		var child json.RawMessage
		if i >= 0 {
			child = ms[i].Val
		}
		var err error
		next, old, err = editServers(child, keys[1:], name, val, where+` > "`+keys[0]+`"`)
		if err != nil {
			return nil, nil, err
		}
	} else if i >= 0 {
		old = ms[i].Val
		if !isOurs(old) {
			return nil, old, nil // the caller refuses
		}
	}
	switch {
	case next == nil && i >= 0:
		ms = slices.Delete(ms, i, i+1)
	case next == nil:
	case i >= 0:
		ms[i].Val = next
	default:
		ms = append(ms, member{key, next})
	}
	if len(ms) == 0 && val == nil {
		return nil, old, nil
	}
	out, err := encodeObject(ms, "")
	return out, old, err
}

func planJSON(tool, path string, f jsonFile, o SetupOptions) (Change, error) {
	old, existed, err := readMaybe(path)
	if err != nil {
		return Change{}, err
	}
	if existed && len(bytes.TrimSpace(old)) > 0 {
		if _, err := parseObject(old); err != nil {
			if o.Remove {
				return Change{}, skipf("could not be read (it is not plain JSON: %v), so it was left alone. If it has a %s server, delete that entry by hand", err, ServerName)
			}
			return Change{}, skipf("it is not plain JSON (%v; comments are not read), so it was left alone. Add this under %s by hand: %s", err, keyPath(f.keys), entryJSON(f, o))
		}
	}
	var val json.RawMessage
	if !o.Remove {
		val, _ = json.Marshal(f.entry(o))
	}
	src := old
	if !existed {
		src = nil
	}
	next, prev, err := editServers(src, f.keys, ServerName, val, filepath.Base(path))
	if err != nil {
		if o.Remove {
			return Change{}, skipf("could not be read (%v), so it was left alone. If it has a %s server, delete that entry by hand", err, ServerName)
		}
		return Change{}, skipf("%v, so it was left alone. Add this under %s by hand: %s", err, keyPath(f.keys), entryJSON(f, o))
	}
	if prev != nil && !isOurs(prev) {
		if o.Remove {
			return Change{}, skipf("its %s server does not run `%s mcp` (you added it yourself, for example the docker exec form), so it was left alone. Delete it by hand if you no longer want it", ServerName, brand.Command)
		}
		return Change{}, skipf("it already has a server named %s that does not run `%s mcp`, so it was left alone. Rename or remove that entry, then run this again", ServerName, brand.Command)
	}
	if o.Remove {
		if prev == nil {
			return Change{Tool: tool, Path: path, Action: "unchanged", Existed: existed}, nil
		}
		if next == nil {
			// Only our entry was in it: the file goes (we made it).
			return decide(tool, path, old, existed, nil, true), nil
		}
	}
	nl := newline(old)
	next = append(bytes.ReplaceAll(next, []byte("\n"), []byte(nl)), nl...)
	if existed && !o.Remove && prev != nil && semanticallyEqual(old, next) {
		return Change{Tool: tool, Path: path, Action: "unchanged", Existed: true}, nil
	}
	return decide(tool, path, old, existed, next, false), nil
}

func keyPath(keys []string) string {
	q := make([]string, len(keys))
	for i, k := range keys {
		q[i] = `"` + k + `"`
	}
	return strings.Join(q, " > ")
}

func semanticallyEqual(a, b []byte) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	xa, _ := json.Marshal(x)
	ya, _ := json.Marshal(y)
	return bytes.Equal(xa, ya)
}

func entryJSON(f jsonFile, o SetupOptions) string {
	b, _ := json.Marshal(map[string]any{ServerName: f.entry(o)})
	return string(b)
}

// ---- marked blocks (Codex config.toml, AGENTS.md) ----

// replaceBlock puts block between the lines that start with begin and
// equal end, replacing what is there, or appends it; with block == ""
// it takes the block (and the blank line before it) out. Text outside
// the markers is never changed.
func replaceBlock(old, begin, end, block string) (string, error) {
	nl := newline([]byte(old))
	lines := strings.SplitAfter(old, "\n")
	bi, ei := -1, -1
	for i, l := range lines {
		t := strings.TrimRight(l, "\r\n")
		if strings.HasPrefix(t, begin) {
			if bi >= 0 {
				return "", errors.New("it has our start marker twice")
			}
			bi = i
		}
		if t == end && bi >= 0 && ei < 0 {
			ei = i
		}
	}
	if bi >= 0 && ei < 0 || bi < 0 && ei >= 0 {
		return "", errors.New("it has only one of our two markers (someone edited them)")
	}
	block = strings.ReplaceAll(block, "\n", nl)
	if bi < 0 {
		if block == "" {
			return old, nil
		}
		s := old
		if s != "" && !strings.HasSuffix(s, "\n") {
			s += nl
		}
		if strings.TrimSpace(s) != "" {
			s += nl
		}
		return s + block, nil
	}
	before := strings.Join(lines[:bi], "")
	after := strings.Join(lines[ei+1:], "")
	if block == "" {
		before = strings.TrimSuffix(before, nl)
		if after == "" {
			before = strings.TrimRight(before, "\r\n")
			if before != "" {
				before += nl
			}
		}
		return before + after, nil
	}
	return before + block + after, nil
}

func planBlock(tool, path, begin, end, block string, o SetupOptions) (Change, error) {
	old, existed, err := readMaybe(path)
	if err != nil {
		return Change{}, err
	}
	if o.Remove {
		block = ""
	}
	next, err := replaceBlock(string(old), begin, end, block)
	if err != nil {
		return Change{}, skipf("%v, so it was left alone. Fix or remove the %s block by hand, then run this again", err, ServerName)
	}
	if o.Remove && existed && strings.TrimSpace(next) == "" {
		return decide(tool, path, old, existed, nil, true), nil
	}
	if !existed && o.Remove {
		return Change{Tool: tool, Path: path, Action: "unchanged"}, nil
	}
	if o.Remove && next == string(old) {
		return Change{Tool: tool, Path: path, Action: "unchanged", Existed: true}, nil
	}
	return decide(tool, path, old, existed, []byte(next), false), nil
}

const (
	tomlBegin = "# BEGIN " + ServerName
	tomlEnd   = "# END " + ServerName
	mdBegin   = "<!-- BEGIN " + ServerName
	mdEnd     = "<!-- END " + ServerName + " -->"
)

// tomlString is a TOML basic string.
func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, "\\u%04X", r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// planTOML: Codex and Grok Build keep [mcp_servers.NAME] tables in TOML.
func planTOML(tool, path string, o SetupOptions) (Change, error) {
	if !o.Remove {
		old, _, err := readMaybe(path)
		if err != nil {
			return Change{}, err
		}
		// A table of that name outside our block would be a duplicate.
		outside, err := replaceBlock(string(old), tomlBegin, tomlEnd, "")
		if err == nil && strings.Contains(outside, "[mcp_servers."+ServerName+"]") {
			return Change{}, skipf("it already has [mcp_servers.%s] outside the part %s manages, so it was left alone. Remove that table, then run this again", ServerName, brand.Command)
		}
	}
	args := make([]string, len(o.Args))
	for i, a := range o.Args {
		args[i] = tomlString(a)
	}
	block := fmt.Sprintf("%s (written by `%s agent-setup`; `%s agent-setup --remove` takes it out)\n[mcp_servers.%s]\ncommand = %s\nargs = [%s]\n%s\n",
		tomlBegin, brand.Command, brand.Command, ServerName, tomlString(o.Command), strings.Join(args, ", "), tomlEnd)
	return planBlock(tool, path, tomlBegin, tomlEnd, block, o)
}

// Instruction files. AGENTS.md is read by Codex, Cursor, Antigravity, Grok
// Build, OpenCode and VS Code. Claude Code reads AGENTS.md only when the
// project has no CLAUDE.md (.claude/CLAUDE.md, CLAUDE.local.md); then it
// reads only those, so the block goes into that file too. Gemini CLI reads
// GEMINI.md (Antigravity reads it too); it is written whenever the
// Antigravity / Gemini CLI pair is chosen. One text for all: agentsBlock.
var claudeFiles = [][]string{{"CLAUDE.md"}, {".claude", "CLAUDE.md"}, {"CLAUDE.local.md"}}

func planInstructions(o SetupOptions) []Change {
	block := agentsBlock(o)
	targets := []struct{ tool, path string }{{ToolAgents, filepath.Join(o.Dir, "AGENTS.md")}}
	if o.Remove {
		// Ours goes wherever it is.
		for _, f := range claudeFiles {
			targets = append(targets, struct{ tool, path string }{ToolClaude, filepath.Join(append([]string{o.Dir}, f...)...)})
		}
		targets = append(targets, struct{ tool, path string }{ToolGemini, filepath.Join(o.Dir, "GEMINI.md")})
	} else {
		if slices.Contains(o.Tools, ToolClaude) {
			for _, f := range claudeFiles {
				if p := filepath.Join(append([]string{o.Dir}, f...)...); fileExists(p) {
					targets = append(targets, struct{ tool, path string }{ToolClaude, p})
					break
				}
			}
		}
		if slices.Contains(o.Tools, ToolGemini) {
			targets = append(targets, struct{ tool, path string }{ToolGemini, filepath.Join(o.Dir, "GEMINI.md")})
		}
	}
	var out []Change
	for _, t := range targets {
		c, err := planBlock(t.tool, t.path, mdBegin, mdEnd, block, o)
		c = orSkip(t.tool, t.path, c, err)
		c.Instr = true
		out = append(out, c)
	}
	return out
}

func agentsBlock(o SetupOptions) string {
	c := brand.Command
	access := "Changes are off: the tools only read. To let agents create databases and change tables, the person runs `" + c + " agent-setup --allow-writes`."
	if o.AllowWrites {
		access = "Changes are on: agents may create databases and users and apply migrations, after showing the person what will change."
	}
	return mdBegin + " (written by `" + c + " agent-setup`; `" + c + " agent-setup --remove` takes it out) -->\n" +
		"## Database: " + brand.Product + "\n\n" +
		"This project's database is " + brand.Product + ": PostgreSQL that keeps running when a computer stops.\n\n" +
		"- Use the `" + ServerName + "` MCP tools (the server is `" + c + " mcp`). Start with `status`; look with `inspect_schema` and `run_readonly_sql`.\n" +
		"- Setting the project up: call `plan_project_database`, show the plan to the person, and only after a yes call `apply_project_plan`.\n" +
		"- The connection string holds a password: keep it only in the env file (for example `.env`), make sure `.gitignore` lists that file, never commit it or put it in code or logs.\n" +
		"- Statements that delete data (DROP, TRUNCATE, DELETE or UPDATE without WHERE) need the person's yes first.\n" +
		"- " + access + "\n" +
		"- `" + c + " agent-guide` prints the full guide.\n" +
		mdEnd + "\n"
}
