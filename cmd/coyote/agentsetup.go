package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/mcp"
	"coyotedb.com/coyote/internal/netdetect"
)

// antigravityGemini is one entry for two tools (D85): Gemini CLI's users
// were moved to Antigravity CLI, and either key sets up both files.
const antigravityGemini = "Antigravity / Gemini CLI"

var toolNames = map[string]string{
	mcp.ToolClaude:      "Claude Code",
	mcp.ToolCodex:       "Codex",
	mcp.ToolCursor:      "Cursor",
	mcp.ToolAntigravity: antigravityGemini,
	mcp.ToolGemini:      antigravityGemini,
	mcp.ToolGrok:        "Grok Build",
	mcp.ToolOpenCode:    "OpenCode",
	mcp.ToolVSCode:      "VS Code",
	mcp.ToolAgents:      "instructions for coding agents",
}

// toolAliases are other names people type for a tool.
var toolAliases = map[string]string{
	"agents.md": mcp.ToolAgents, "claude-code": mcp.ToolClaude, "cursor-agent": mcp.ToolCursor,
	"agy": mcp.ToolAntigravity, "antigravity-cli": mcp.ToolAntigravity, "gemini-cli": mcp.ToolGemini, "grok-build": mcp.ToolGrok,
	"code": mcp.ToolVSCode, "copilot": mcp.ToolVSCode, "vs-code": mcp.ToolVSCode,
}

// toolNext is the one thing the person does in each tool after the files
// are written: what each tool asked for when it was tried. Tools that share
// a line (the Antigravity / Gemini CLI pair) print it once.
var toolNext = map[string]string{
	mcp.ToolClaude:      "Claude Code: start `claude` in this folder; it asks once whether to use the coyotedb server from .mcp.json: answer yes. Check: `claude mcp list`.",
	mcp.ToolCodex:       "Codex: start `codex` in this folder and trust the project when it asks (Codex reads .codex/config.toml only in trusted projects). Check: `codex mcp list`.",
	mcp.ToolCursor:      "Cursor: open this folder in Cursor and turn on coyotedb when Cursor asks (in the terminal: `cursor-agent mcp enable coyotedb`).",
	mcp.ToolAntigravity: antigravityGeminiNext,
	mcp.ToolGemini:      antigravityGeminiNext,
	mcp.ToolGrok:        "Grok Build: start `grok` in this folder and trust the folder when it asks. Check: `grok --trust mcp doctor coyotedb`.",
	mcp.ToolOpenCode:    "OpenCode: start `opencode` in this folder (OpenCode 2 or newer); the coyotedb tools are there.",
	mcp.ToolVSCode:      "VS Code: open this folder and trust it if VS Code asks; Copilot Chat starts coyotedb from .mcp.json by itself. Check: Command Palette > \"MCP: List Servers\". Chatting needs your own GitHub Copilot sign-in (or a model of your own).",
}

const antigravityGeminiNext = "Antigravity / Gemini CLI: run `agy` in this folder and trust it when it asks; `/mcp` shows coyotedb from .agents/mcp_config.json (`agy mcp list` shows only global servers, not this one). Allow the coyotedb tools when it asks. In the Antigravity app, add this folder as a project: a conversation there starts coyotedb (Customizations > MCP Servers lists only global servers). Gemini CLI: run `gemini` in this folder, trust it, and check with `/mcp`."

// cmdAgentSetup is `coyote agent-setup`: it writes the MCP config of the
// coding tools into a project folder, so they start `coyote mcp`. Only
// our own entry or marked block is written; everything else in those
// files stays as it is. No secret is written: the config names the
// command only. Only files in the project folder are written, never a
// tool's settings in the home folder.
func cmdAgentSetup(args []string, stdout, stderr io.Writer) int {
	c := brand.Command
	fs := flag.NewFlagSet("agent-setup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, agentSetupUsage()) }
	dir := fs.String("dir", "", "the project folder (default: this folder)")
	tools := fs.String("tools", "", "which tools, comma-separated: "+strings.Join(mcp.AllTools, ", ")+", or all")
	allow := fs.Bool("allow-writes", false, "let coding agents create databases and users and apply migrations")
	readOnly := fs.Bool("read-only", false, "coding agents only read (do not ask)")
	dry := fs.Bool("dry-run", false, "print exactly what would be written, and write nothing")
	remove := fs.Bool("remove", false, "take "+c+"'s entries out of the files again")
	printOnly := fs.Bool("print", false, "only print the command and arguments for any other coding tool; write nothing")
	dataDir := dataDirFlag(fs)
	if pos, err := parseArgs(fs, args); err != nil || unexpected(fs, pos) {
		return 2
	}
	if *allow && *readOnly {
		fmt.Fprintln(stderr, "--allow-writes and --read-only cannot both be given. Next: pick one.")
		return 2
	}
	if kind, _ := netdetect.Container(); mcp.ContainerRuntime(kind) != "" {
		rt := mcp.ContainerRuntime(kind)
		if *printOnly {
			fmt.Fprint(stdout, genericForm(rt, strings.Split(strings.TrimPrefix(mcp.ExecCommand(rt), rt+" "), " "), true))
			return 0
		}
		fmt.Fprint(stderr, agentSetupInContainer(rt))
		return 1
	}

	cmdPath, pathNote := mcpCommand()
	mcpArgs := []string{"mcp"}
	if *dataDir != "" {
		abs, err := filepath.Abs(*dataDir)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %v. Next: check --data-dir.\n", err)
			return 1
		}
		mcpArgs = append(mcpArgs, "--data-dir", abs)
	}
	if *printOnly {
		if *allow {
			mcpArgs = append(mcpArgs, "--allow-writes")
		}
		fmt.Fprint(stdout, genericForm(cmdPath, mcpArgs, false))
		if pathNote != "" {
			fmt.Fprintln(stdout, pathNote)
		}
		return 0
	}

	project := *dir
	if project == "" {
		wd, err := os.Getwd()
		if err != nil {
			fmt.Fprintf(stderr, "Error: %v. Next: pass the project folder with --dir.\n", err)
			return 1
		}
		project = wd
	}
	project, err := filepath.Abs(project)
	if err == nil {
		var st os.FileInfo
		if st, err = os.Stat(project); err == nil && !st.IsDir() {
			err = fmt.Errorf("%s is not a folder", project)
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v. Next: pass the project folder with --dir.\n", err)
		return 1
	}

	var chosen []string
	detected := ""
	switch {
	case *tools == "" && *remove:
		chosen = mcp.AllTools // take ours out wherever it is
	case *tools == "":
		chosen, detected = detectTools(project)
	case *tools == "all":
		chosen = mcp.AllTools
	default:
		for t := range strings.SplitSeq(*tools, ",") {
			t = strings.ToLower(strings.TrimSpace(t))
			if a, ok := toolAliases[t]; ok {
				t = a
			}
			if _, ok := toolNames[t]; !ok {
				fmt.Fprintf(stderr, "Unknown tool %q. Next: use %s or all (for any other tool: %s agent-setup --print).\n", t, strings.Join(mcp.AllTools, ", "), c)
				return 2
			}
			if !slices.Contains(chosen, t) {
				chosen = append(chosen, t)
			}
		}
	}

	writes := *allow
	if !*remove && !*allow && !*readOnly && !*dry {
		if isTerminal(os.Stdin) {
			fmt.Fprint(stderr, "Let coding agents create databases and users and change tables? They show you what they will do first, and deleting data always needs your yes. [y/N] ")
			line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
			a := strings.ToLower(strings.TrimSpace(line))
			writes = a == "y" || a == "yes"
		}
	}
	if writes {
		mcpArgs = append(mcpArgs, "--allow-writes")
	}
	changes, err := mcp.PlanSetup(mcp.SetupOptions{Dir: project, Command: cmdPath, Args: mcpArgs, Tools: chosen, Remove: *remove, AllowWrites: writes})
	if err != nil {
		fmt.Fprintf(stderr, "Nothing was written: %v.\n", err)
		return 1
	}
	// A file that is not there and stays so is not worth a line.
	changes = slices.DeleteFunc(changes, func(ch mcp.Change) bool { return ch.Action == "unchanged" && !ch.Existed })
	// One file that cannot be changed never blocks the others: it is a
	// "skip" row, and the exit code is 1 so scripts and AIs notice.
	skipped := 0
	var written []string // tools whose MCP config is in place
	for _, ch := range changes {
		switch {
		case ch.Action == "skip":
			skipped++
		case !ch.Instr && !ch.Legacy:
			for _, t := range append([]string{ch.Tool}, ch.Also...) {
				if !slices.Contains(written, t) {
					written = append(written, t)
				}
			}
		}
	}
	exit := 0
	if skipped > 0 {
		exit = 1
	}
	skipLine := func(ch mcp.Change) string {
		return fmt.Sprintf("%-9s %s (%s): %s.", "Skipped", relTo(project, ch.Path), label(ch, *remove), ch.Note)
	}
	if detected != "" && !*dry {
		fmt.Fprintln(stdout, detected)
	}
	if *dry {
		mode := "read only"
		if writes {
			mode = "changes allowed"
		}
		fmt.Fprintf(stdout, "Dry run: nothing is written. This is exactly what would be written (coding agents: %s):\n", mode)
		if len(changes) == 0 {
			fmt.Fprintln(stdout, "\nNothing: no file to change.")
		}
		for _, ch := range changes {
			rel := relTo(project, ch.Path)
			switch ch.Action {
			case "skip":
				fmt.Fprintf(stdout, "\n%s\n", skipLine(ch))
			case "unchanged":
				fmt.Fprintf(stdout, "\n%s (%s): unchanged\n", rel, label(ch, *remove))
			case "delete":
				fmt.Fprintf(stdout, "\n%s (%s): would be deleted (only %s's entry was in it)\n", rel, label(ch, *remove), c)
			default:
				fmt.Fprintf(stdout, "\n%s (%s): would be %sd, whole new content:\n", rel, label(ch, *remove), ch.Action)
				fmt.Fprintln(stdout, "----")
				fmt.Fprint(stdout, string(ch.Content))
				if !strings.HasSuffix(string(ch.Content), "\n") {
					fmt.Fprintln(stdout)
				}
				fmt.Fprintln(stdout, "----")
			}
		}
		return exit
	}
	if err := mcp.ApplySetup(changes); err != nil {
		fmt.Fprintf(stderr, "Error: %v. Next: fix the problem named above and run the same command again (it is safe to repeat).\n", err)
		return 1
	}
	if len(changes) == 0 {
		fmt.Fprintf(stdout, "Nothing to change: no file here has %s's entry.\n", c)
	}
	for _, ch := range changes {
		if ch.Action == "skip" {
			fmt.Fprintln(stdout, skipLine(ch))
			continue
		}
		verb := map[string]string{"create": "Created", "update": "Updated", "delete": "Deleted", "unchanged": "Unchanged"}[ch.Action]
		fmt.Fprintf(stdout, "%-9s %s (%s)\n", verb, relTo(project, ch.Path), label(ch, *remove))
	}
	if skipped > 0 {
		what, it := "1 file was", "it"
		if skipped > 1 {
			what, it = fmt.Sprintf("%d files were", skipped), "them"
		}
		fmt.Fprintf(stdout, "\n%s left alone (the Skipped lines say why); the others were done. Do the Skipped step by hand, or fix %s and run this again (it is safe to repeat).\n", what, it)
	}
	if *remove {
		fmt.Fprintln(stdout, "\nDone. Restart the coding tools so they stop the server.")
		return exit
	}
	if len(written) == 0 {
		return exit
	}
	if writes {
		fmt.Fprintln(stdout, "\nCoding agents may create databases and users and change tables (deleting data still needs your yes).")
		fmt.Fprintf(stdout, "To make them read only again: %s agent-setup --read-only\n", c)
	} else {
		fmt.Fprintln(stdout, "\nCoding agents can only read (status, tables, read-only SQL, the connection string).")
		fmt.Fprintf(stdout, "To let them create databases and change tables: %s agent-setup --allow-writes\n", c)
	}
	if pathNote != "" {
		fmt.Fprintln(stdout, pathNote)
	}
	fmt.Fprintln(stdout, "\nNext, in each coding tool (restart it if it is open):")
	var said []string
	for _, t := range written {
		if n := toolNext[t]; n != "" && !slices.Contains(said, n) {
			said = append(said, n)
			fmt.Fprintln(stdout, "  "+n)
		}
	}
	fmt.Fprintf(stdout, "  Any other tool that speaks MCP: `%s agent-setup --print` shows the command to give it.\n", c)
	if cmdPath == c && *dataDir == "" {
		fmt.Fprintf(stdout, "\nThese files hold no password and no path of this computer, so they may be committed. Undo: %s agent-setup --remove\n", c)
	} else {
		fmt.Fprintf(stdout, "\nThese files hold no password, but they name folders of this computer: better not to commit them. Undo: %s agent-setup --remove\n", c)
	}
	if !alreadyJoined(*dataDir) {
		fmt.Fprintf(stdout, "Note: this computer has no %s database set up yet. Run `%s setup` (or `%s join`) so the tools have a database to talk to.\n", brand.Product, c, c)
	}
	return exit
}

// label names the tools a row is for. The root .mcp.json serves
// Claude Code and VS Code; our old .vscode/mcp.json entry says why it went.
func label(ch mcp.Change, remove bool) string {
	if ch.Legacy {
		if remove {
			return toolNames[ch.Tool] + ", old place"
		}
		return toolNames[ch.Tool] + ": our old entry taken out; VS Code reads .mcp.json now"
	}
	names := []string{toolNames[ch.Tool]}
	for _, t := range ch.Also {
		names = append(names, toolNames[t])
	}
	return strings.Join(names, ", ")
}

// genericForm is the server for any coding tool that speaks MCP over
// stdio: the command, its arguments, and the usual JSON shape.
func genericForm(cmd string, args []string, container bool) string {
	var b strings.Builder
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = quoteArg(a)
	}
	fmt.Fprintln(&b, "For any coding tool that speaks MCP over stdio (standard input and output), add a server with:")
	fmt.Fprintf(&b, "  name         %s\n", mcp.ServerName)
	fmt.Fprintf(&b, "  command      %s\n", quoteArg(cmd))
	fmt.Fprintf(&b, "  arguments    %s\n", strings.Join(quoted, " "))
	fmt.Fprintln(&b, "  environment  none (it needs no password or key)")
	entry := struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}{cmd, args}
	js, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{mcp.ServerName: entry}})
	fmt.Fprintf(&b, "Most tools take it as JSON like this (some call the list \"servers\" or want \"type\": \"stdio\"):\n  %s\n", js)
	if container {
		fmt.Fprintf(&b, "%s is the container's name (`%s ps` shows yours). ", mcp.ContainerName, cmd)
	} else {
		fmt.Fprint(&b, "The tool must run on this computer. ")
	}
	fmt.Fprintln(&b, "Read only; to let the AI create databases and users, add --allow-writes at the end of the arguments.")
	return b.String()
}

// detectTools picks the tools found for this project: their folder or
// file in it, or their program on this computer. AGENTS.md always. VS Code
// only when asked for: a .vscode folder is common without Copilot, and
// VS Code reads the .mcp.json written for Claude Code anyway (D84).
func detectTools(project string) ([]string, string) {
	has := func(names ...string) bool {
		for _, n := range names {
			if _, err := os.Stat(filepath.Join(project, n)); err == nil {
				return true
			}
		}
		return false
	}
	onPath := func(ps ...string) bool {
		for _, p := range ps {
			if _, err := exec.LookPath(p); err == nil {
				return true
			}
		}
		return false
	}
	var out []string
	if has(".mcp.json", ".claude", "CLAUDE.md") || onPath("claude") {
		out = append(out, mcp.ToolClaude)
	}
	if has(".codex") || onPath("codex") {
		out = append(out, mcp.ToolCodex)
	}
	if has(".cursor", ".cursorrules") || onPath("cursor", "cursor-agent") {
		out = append(out, mcp.ToolCursor)
	}
	// Antigravity and Gemini CLI are one entry (D85): either one's folder,
	// file or program picks both.
	if has(".agents", ".agent", ".gemini", "GEMINI.md") || onPath("agy", "antigravity", "gemini") {
		out = append(out, mcp.ToolAntigravity, mcp.ToolGemini)
	}
	if has(".grok") || onPath("grok") {
		out = append(out, mcp.ToolGrok)
	}
	if has("opencode.json", "opencode.jsonc", ".opencode") || onPath("opencode") {
		out = append(out, mcp.ToolOpenCode)
	}
	note := ""
	if len(out) == 0 {
		out = []string{mcp.ToolClaude, mcp.ToolCodex, mcp.ToolCursor}
		note = "No coding tool found here, so Claude Code, Codex and Cursor are set up (choose with --tools)."
	} else {
		var names []string
		for _, t := range out {
			if !slices.Contains(names, toolNames[t]) {
				names = append(names, toolNames[t])
			}
		}
		note = "Found: " + strings.Join(names, ", ") + " (choose others with --tools)."
	}
	return append(out, mcp.ToolAgents), note
}

// mcpCommand is how the coding tool starts this program: its name when
// it is on the PATH (configs then work on other computers too), else its
// full path.
func mcpCommand() (string, string) {
	self, err := os.Executable()
	if err != nil {
		return brand.Command, ""
	}
	if r, err := filepath.EvalSymlinks(self); err == nil {
		self = r
	}
	if p, err := exec.LookPath(brand.Command); err == nil {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		if a, err := os.Stat(p); err == nil {
			if b, err := os.Stat(self); err == nil && os.SameFile(a, b) {
				return brand.Command, ""
			}
		}
	}
	return self, fmt.Sprintf("Note: %s is not on the PATH, so the config names its full path (%s). If you move the program, run this again.", brand.Command, self)
}

func relTo(base, p string) string {
	if r, err := filepath.Rel(base, p); err == nil {
		return r
	}
	return p
}

// agentSetupInContainer: inside a container, agent-setup would write into
// the container's own folder, and the config would name a `coyote` the
// host does not have. The project and the coding tool are on the host, so
// the person adds the docker exec form there (the control panel's Coding
// agents page says the same).
func agentSetupInContainer(runtime string) string {
	cmd := mcp.ExecCommand(runtime)
	engine := "Docker"
	if runtime == "podman" {
		engine = "Podman"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s runs in a container here, so agent-setup cannot write your project's files: they are on the computer that runs %s, not in the container. Nothing was written.\n", brand.Product, engine)
	fmt.Fprintf(&b, "Next: on that computer, in your project folder, add %s to your coding tool:\n", brand.Product)
	fmt.Fprintf(&b, "  Claude Code:   claude mcp add %s -- %s\n", mcp.ServerName, cmd)
	fmt.Fprintf(&b, "  Codex:         codex mcp add %s -- %s\n", mcp.ServerName, cmd)
	fmt.Fprintf(&b, "  Gemini CLI:    gemini mcp add %s %s -- %s\n", mcp.ServerName, runtime, strings.TrimPrefix(cmd, runtime+" "))
	fmt.Fprintf(&b, "  Grok Build:    grok mcp add --scope project %s -- %s\n", mcp.ServerName, cmd)
	fmt.Fprintf(&b, "  OpenCode:      opencode mcp add %s -- %s\n", mcp.ServerName, cmd)
	fmt.Fprintf(&b, "  Cursor, Antigravity, others: an MCP server named %s that runs the command %s with the arguments %s\n", mcp.ServerName, runtime, strings.TrimPrefix(cmd, runtime+" "))
	fmt.Fprintf(&b, "Read only by default. To let the AI create databases and users, add --allow-writes at the end (%s --allow-writes). %s is the container's name; `%s ps` shows yours.\n", cmd, mcp.ContainerName, runtime)
	return b.String()
}

// agentSetupUsage is the help of `coyote agent-setup`.
func agentSetupUsage() string {
	return fmt.Sprintf(`%[1]s agent-setup: let the coding tools in a project folder use this computer's
%[2]s. It writes, in the project folder only:
  claude       Claude Code    .mcp.json                (also read by VS Code and Grok Build)
  codex        Codex          .codex/config.toml       (read in projects Codex trusts)
  cursor       Cursor         .cursor/mcp.json
  antigravity  Antigravity / Gemini CLI: one entry, and either name writes both files:
  gemini                      .agents/mcp_config.json  (read by Antigravity CLI, agy)
                              .gemini/settings.json    (read by Gemini CLI, in folders it trusts)
                              and, with agents, GEMINI.md (read by both)
  grok         Grok Build     .grok/config.toml        (read in folders Grok trusts)
  opencode     OpenCode 2     opencode.json
  vscode       VS Code        .mcp.json                (the same file as claude; an old
                              coyotedb entry in .vscode/mcp.json is taken out)
  agents       instructions   AGENTS.md (and CLAUDE.md when the project has one, GEMINI.md
                              for Antigravity / Gemini CLI): how to use the database
Only %[1]s's own entry or marked block is written; the rest of each file is
kept. No password or connection string goes into these files. Without --tools
it sets up the tools it finds, plus AGENTS.md. The tools only read unless you
allow more; without --allow-writes or --read-only it asks. Run it again to
change the choice. Any other tool that speaks MCP: --print shows what to give it.

Usage: %[1]s agent-setup [--dir PROJECT] [--tools claude,codex,...]
                         [--allow-writes | --read-only] [--dry-run] [--remove]
       %[1]s agent-setup --print [--allow-writes]

  --dir PROJECT         the project folder (default: this folder)
  --tools LIST          which tools, comma-separated: claude, codex, cursor, antigravity,
                        gemini, grok, opencode, vscode, agents, or all
  --allow-writes        let them create databases and users and change tables (deleting data
                        still needs your yes)
  --read-only           they only read (do not ask)
  --dry-run             print exactly what would be written, and write nothing
  --remove              take %[1]s's entries out of the files again
  --print               write nothing: print the command, arguments and JSON for any other
                        coding tool that speaks MCP
`, brand.Command, brand.Product) + optDataDir()
}
