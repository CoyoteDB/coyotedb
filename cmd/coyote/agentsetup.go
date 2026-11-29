package main

import (
	"bufio"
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

var toolNames = map[string]string{
	mcp.ToolClaude: "Claude Code",
	mcp.ToolCodex:  "Codex",
	mcp.ToolCursor: "Cursor",
	mcp.ToolAgents: "Codex and other agents that read AGENTS.md",
}

// cmdAgentSetup is `coyote agent-setup`: it writes the MCP config of the
// coding tools into a project folder, so they start `coyote mcp`. Only
// our own entry or marked block is written; everything else in those
// files stays as it is. No secret is written: the config names the
// command only.
func cmdAgentSetup(args []string, stdout, stderr io.Writer) int {
	c := brand.Command
	fs := flag.NewFlagSet("agent-setup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, agentSetupHelp()) }
	dir := fs.String("dir", "", "the project folder (default: this folder)")
	tools := fs.String("tools", "", "which tools, comma-separated: claude, codex, cursor, agents, or all")
	allow := fs.Bool("allow-writes", false, "let coding agents create databases and users and apply migrations")
	readOnly := fs.Bool("read-only", false, "coding agents only read (do not ask)")
	dry := fs.Bool("dry-run", false, "print exactly what would be written, and write nothing")
	remove := fs.Bool("remove", false, "take "+c+"'s entries out of the files again")
	dataDir := dataDirFlag(fs)
	if pos, err := parseArgs(fs, args); err != nil || unexpected(fs, pos) {
		return 2
	}
	if *allow && *readOnly {
		fmt.Fprintln(stderr, "--allow-writes and --read-only cannot both be given. Next: pick one.")
		return 2
	}
	if kind, _ := netdetect.Container(); mcp.ContainerRuntime(kind) != "" {
		fmt.Fprint(stderr, agentSetupInContainer(mcp.ContainerRuntime(kind)))
		return 1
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
			if t == "agents.md" {
				t = mcp.ToolAgents
			}
			if _, ok := toolNames[t]; !ok {
				fmt.Fprintf(stderr, "Unknown tool %q. Next: use claude, codex, cursor, agents or all.\n", t)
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
	if writes {
		mcpArgs = append(mcpArgs, "--allow-writes")
	}
	changes, err := mcp.PlanSetup(mcp.SetupOptions{Dir: project, Command: cmdPath, Args: mcpArgs, Tools: chosen, Remove: *remove, AllowWrites: writes})
	if err != nil {
		fmt.Fprintf(stderr, "Nothing was written: %v.\n", err)
		return 1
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
		for _, ch := range changes {
			rel := relTo(project, ch.Path)
			switch ch.Action {
			case "unchanged":
				fmt.Fprintf(stdout, "\n%s (%s): unchanged\n", rel, toolNames[ch.Tool])
			case "delete":
				fmt.Fprintf(stdout, "\n%s (%s): would be deleted (only %s's entry was in it)\n", rel, toolNames[ch.Tool], c)
			default:
				fmt.Fprintf(stdout, "\n%s (%s): would be %sd, whole new content:\n", rel, toolNames[ch.Tool], ch.Action)
				fmt.Fprintln(stdout, "----")
				fmt.Fprint(stdout, string(ch.Content))
				if !strings.HasSuffix(string(ch.Content), "\n") {
					fmt.Fprintln(stdout)
				}
				fmt.Fprintln(stdout, "----")
			}
		}
		return 0
	}
	if err := mcp.ApplySetup(changes); err != nil {
		fmt.Fprintf(stderr, "Error: %v. Next: fix the problem named above and run the same command again (it is safe to repeat).\n", err)
		return 1
	}
	for _, ch := range changes {
		verb := map[string]string{"create": "Created", "update": "Updated", "delete": "Deleted", "unchanged": "Unchanged"}[ch.Action]
		fmt.Fprintf(stdout, "%-9s %s (%s)\n", verb, relTo(project, ch.Path), toolNames[ch.Tool])
	}
	if *remove {
		fmt.Fprintln(stdout, "\nDone. Restart the coding tools so they stop the server.")
		return 0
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
	fmt.Fprintln(stdout, "Next: restart the coding tool in this folder. Claude Code asks once whether to use the server from .mcp.json; Codex reads .codex/config.toml only in projects it trusts.")
	if cmdPath == c && *dataDir == "" {
		fmt.Fprintf(stdout, "These files hold no password and no path of this computer, so they may be committed. Undo: %s agent-setup --remove\n", c)
	} else {
		fmt.Fprintf(stdout, "These files hold no password, but they name folders of this computer: better not to commit them. Undo: %s agent-setup --remove\n", c)
	}
	if !alreadyJoined(*dataDir) {
		fmt.Fprintf(stdout, "Note: this computer has no %s database set up yet. Run `%s setup` (or `%s join`) so the tools have a database to talk to.\n", brand.Product, c, c)
	}
	return 0
}

// detectTools picks the tools found for this project: their folder or
// file in it, or their program on this computer. AGENTS.md always.
func detectTools(project string) ([]string, string) {
	has := func(names ...string) bool {
		for _, n := range names {
			if _, err := os.Stat(filepath.Join(project, n)); err == nil {
				return true
			}
		}
		return false
	}
	onPath := func(p string) bool { _, err := exec.LookPath(p); return err == nil }
	var out []string
	if has(".mcp.json", ".claude", "CLAUDE.md") || onPath("claude") {
		out = append(out, mcp.ToolClaude)
	}
	if has(".codex") || onPath("codex") {
		out = append(out, mcp.ToolCodex)
	}
	if has(".cursor", ".cursorrules") || onPath("cursor") {
		out = append(out, mcp.ToolCursor)
	}
	note := ""
	if len(out) == 0 {
		out = []string{mcp.ToolClaude, mcp.ToolCodex, mcp.ToolCursor}
		note = "No coding tool found here, so all of them are set up (choose with --tools)."
	} else {
		var names []string
		for _, t := range out {
			names = append(names, toolNames[t])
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
	fmt.Fprintf(&b, "  Cursor, others: an MCP server named %s that runs the command %s with the arguments %s\n", mcp.ServerName, runtime, strings.TrimPrefix(cmd, runtime+" "))
	fmt.Fprintf(&b, "Read only by default. To let the AI create databases and users, add --allow-writes at the end (%s --allow-writes). %s is the container's name; `%s ps` shows yours.\n", cmd, mcp.ContainerName, runtime)
	return b.String()
}
