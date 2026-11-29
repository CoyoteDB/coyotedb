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
	"strings"

	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/durable"
)

// Tools agent-setup knows. Each one's file and format was checked against
// the tool's own published documentation.
const (
	ToolClaude = "claude" // Claude Code: <project>/.mcp.json, "mcpServers"
	ToolCodex  = "codex"  // Codex: <project>/.codex/config.toml, [mcp_servers.NAME] (trusted projects only)
	ToolCursor = "cursor" // Cursor: <project>/.cursor/mcp.json, "mcpServers"
	ToolAgents = "agents" // AGENTS.md: a marked block any agent reads
)

// AllTools in the order they are written.
var AllTools = []string{ToolClaude, ToolCodex, ToolCursor, ToolAgents}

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
	Note    string
}

// PlanSetup works out every change without touching anything.
func PlanSetup(o SetupOptions) ([]Change, error) {
	if o.Dir == "" {
		return nil, errors.New("no project folder")
	}
	if !o.Remove && (o.Command == "" || len(o.Args) == 0 || o.Args[0] != "mcp") {
		return nil, errors.New("the command must be `" + brand.Command + " mcp ...`")
	}
	var out []Change
	for _, t := range o.Tools {
		var c Change
		var err error
		switch t {
		case ToolClaude:
			c, err = planJSON(t, filepath.Join(o.Dir, ".mcp.json"), o)
		case ToolCursor:
			c, err = planJSON(t, filepath.Join(o.Dir, ".cursor", "mcp.json"), o)
		case ToolCodex:
			c, err = planCodex(filepath.Join(o.Dir, ".codex", "config.toml"), o)
		case ToolAgents:
			c, err = planAgentsMD(filepath.Join(o.Dir, "AGENTS.md"), o)
		default:
			return nil, fmt.Errorf("unknown tool %q (known: %s)", t, strings.Join(AllTools, ", "))
		}
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// ApplySetup writes the changes (each file replaced atomically).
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
			// A folder we may have made (.cursor, .codex) goes if empty.
			if d := filepath.Dir(c.Path); filepath.Base(d) == ".cursor" || filepath.Base(d) == ".codex" {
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
		return nil, false, fmt.Errorf("read %s: %w", path, err)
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
	c := Change{Tool: tool, Path: path}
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

// isOurs: an entry that starts `coyote mcp`.
func isOurs(raw json.RawMessage) bool {
	var e serverEntry
	if json.Unmarshal(raw, &e) != nil || len(e.Args) == 0 || e.Args[0] != "mcp" {
		return false
	}
	// Either separator: a config written on Windows may be read anywhere.
	base := e.Command[strings.LastIndexAny(e.Command, `/\`)+1:]
	base = strings.TrimSuffix(strings.ToLower(base), ".exe")
	return base == brand.Command
}

func planJSON(tool, path string, o SetupOptions) (Change, error) {
	old, existed, err := readMaybe(path)
	if err != nil {
		return Change{}, err
	}
	var top []member
	if existed && len(bytes.TrimSpace(old)) > 0 {
		top, err = parseObject(old)
		if err != nil {
			return Change{}, fmt.Errorf("%s is not plain JSON (%v), so it was left alone. Add this under \"mcpServers\" by hand: %s", path, err, entryJSON(o))
		}
	}
	si := -1
	for i, m := range top {
		if m.Key == "mcpServers" {
			si = i
		}
	}
	var servers []member
	if si >= 0 {
		servers, err = parseObject(top[si].Val)
		if err != nil {
			return Change{}, fmt.Errorf("%s: \"mcpServers\" is not an object, so the file was left alone", path)
		}
	}
	ei := -1
	for i, m := range servers {
		if m.Key == ServerName {
			ei = i
		}
	}
	if ei >= 0 && !isOurs(servers[ei].Val) {
		return Change{}, fmt.Errorf("%s already has a server named %q that does not run `%s mcp`, so the file was left alone. Rename or remove that entry, then run this again", path, ServerName, brand.Command)
	}
	if o.Remove {
		if ei < 0 {
			return Change{Tool: tool, Path: path, Action: "unchanged"}, nil
		}
		servers = append(servers[:ei], servers[ei+1:]...)
		if len(servers) == 0 && len(top) == 1 {
			// Only our entry was in it: the file goes (we made it).
			return decide(tool, path, old, existed, nil, true), nil
		}
	} else {
		val, _ := json.Marshal(serverEntry{Type: "stdio", Command: o.Command, Args: o.Args})
		if ei >= 0 {
			servers[ei].Val = val
		} else {
			servers = append(servers, member{ServerName, val})
		}
	}
	sv, err := encodeObject(servers, "")
	if err != nil {
		return Change{}, err
	}
	if si >= 0 {
		top[si].Val = sv
	} else {
		top = append(top, member{"mcpServers", sv})
	}
	next, err := encodeObject(top, "")
	if err != nil {
		return Change{}, err
	}
	nl := newline(old)
	next = append(bytes.ReplaceAll(next, []byte("\n"), []byte(nl)), nl...)
	if existed && !o.Remove && ei >= 0 && semanticallyEqual(old, next) {
		return Change{Tool: tool, Path: path, Action: "unchanged"}, nil
	}
	return decide(tool, path, old, existed, next, false), nil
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

func entryJSON(o SetupOptions) string {
	b, _ := json.Marshal(map[string]serverEntry{ServerName: {Type: "stdio", Command: o.Command, Args: o.Args}})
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
		return Change{}, fmt.Errorf("%s: %v, so it was left alone. Fix or remove the %s block by hand, then run this again", path, err, ServerName)
	}
	if o.Remove && existed && strings.TrimSpace(next) == "" {
		return decide(tool, path, old, existed, nil, true), nil
	}
	if !existed && o.Remove {
		return Change{Tool: tool, Path: path, Action: "unchanged"}, nil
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

func planCodex(path string, o SetupOptions) (Change, error) {
	if !o.Remove {
		old, _, err := readMaybe(path)
		if err != nil {
			return Change{}, err
		}
		// A table of that name outside our block would be a duplicate.
		outside, err := replaceBlock(string(old), tomlBegin, tomlEnd, "")
		if err == nil && strings.Contains(outside, "[mcp_servers."+ServerName+"]") {
			return Change{}, fmt.Errorf("%s already has [mcp_servers.%s] outside the part %s manages, so it was left alone. Remove that table, then run this again", path, ServerName, brand.Command)
		}
	}
	args := make([]string, len(o.Args))
	for i, a := range o.Args {
		args[i] = tomlString(a)
	}
	block := fmt.Sprintf("%s (written by `%s agent-setup`; `%s agent-setup --remove` takes it out)\n[mcp_servers.%s]\ncommand = %s\nargs = [%s]\n%s\n",
		tomlBegin, brand.Command, brand.Command, ServerName, tomlString(o.Command), strings.Join(args, ", "), tomlEnd)
	return planBlock(ToolCodex, path, tomlBegin, tomlEnd, block, o)
}

func planAgentsMD(path string, o SetupOptions) (Change, error) {
	return planBlock(ToolAgents, path, mdBegin, mdEnd, agentsBlock(o), o)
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
