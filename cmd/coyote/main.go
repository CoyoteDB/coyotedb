// Command coyote runs a PostgreSQL node. See README.md and docs/.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"coyotedb.com/coyote/internal/agent"
	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/cluster"
	"coyotedb.com/coyote/internal/control"
	"coyotedb.com/coyote/internal/invite"
	"coyotedb.com/coyote/internal/netdetect"
	"coyotedb.com/coyote/internal/paths"
	"coyotedb.com/coyote/internal/pg"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		guide(stdout)
		return 0
	}
	switch {
	case args[0] == "help" || isHelpFlag(args[0]):
		if len(args) > 1 && !isHelpFlag(args[1]) {
			return printHelp(args[1:], stdout, stderr)
		}
		usage(stdout)
		return 0
	case args[0] != "dev" && args[0] != pg.WatchdogCommand && wantsHelp(args[1:]):
		// -h / --help on any command: its own help, exit 0 (audit #9).
		return printHelp(args, stdout, stderr)
	}
	switch args[0] {
	case "up":
		return cmdAgent(agent.ModeUp, args[1:], stdout, stderr)
	case "setup":
		return cmdSetup(args[1:], stdout, stderr)
	case "join":
		return cmdAgent(agent.ModeJoin, args[1:], stdout, stderr)
	case "witness":
		return cmdAgent(agent.ModeWitness, args[1:], stdout, stderr)
	case "invite":
		return cmdInvite(args[1:], stdout, stderr)
	case "status":
		return cmdStatus(args[1:], stdout, stderr)
	case "leave":
		return cmdLeave(args[1:], stdout, stderr)
	case "remove":
		return cmdRemove(args[1:], stdout, stderr)
	case "conninfo":
		return cmdConninfo(args[1:], stdout, stderr)
	case "dashboard":
		return cmdDashboard(args[1:], stdout, stderr)
	case "migrate":
		return cmdMigrate(args[1:], stdout, stderr)
	case "node":
		return cmdNode(args[1:], stdout, stderr)
	case "explain":
		return cmdExplain(args[1:], stdout, stderr)
	case "service":
		return cmdService(args[1:], stdout, stderr)
	case "switch":
		return cmdSwitch(args[1:], stdout, stderr)
	case "update":
		return cmdUpdate(args[1:], stdout, stderr)
	case "settings":
		return cmdSettings(args[1:], stdout, stderr)
	case "backup":
		return cmdBackup(args[1:], stdout, stderr)
	case "mcp":
		return cmdMCP(args[1:], stdout, stderr)
	case "agent-setup":
		return cmdAgentSetup(args[1:], stdout, stderr)
	case "agent-guide":
		return cmdAgentGuide(args[1:], stdout, stderr)
	case "dev":
		return cmdDev(args[1:], stdout, stderr)
	case "version", "--version", "-v":
		fmt.Fprintf(stdout, "%s %s (PostgreSQL %s, %s/%s)\n", brand.Command, version, pg.Version, runtime.GOOS, runtime.GOARCH)
		return 0
	case pg.WatchdogCommand:
		return pg.RunWatchdog(args[1:])
	}
	return unknownCommand(args[0], stderr)
}

// dataDirFlag adds --data-dir with the OS default.
func dataDirFlag(fs *flag.FlagSet) *string {
	return fs.String("data-dir", "", "the folder this computer keeps its data in (default: "+defaultDataDirHint()+")")
}

func controlPortFlag(fs *flag.FlagSet) *int {
	return fs.Int("control-port", 0, fmt.Sprintf("the local control port (default: as saved, else %d)", control.DefaultPort))
}

func defaultDataDirHint() string {
	d, err := paths.DefaultDataDir()
	if err != nil {
		return "OS default"
	}
	return d
}

func resolveDataDir(s string) (pg.Node, error) {
	if s == "" {
		if st, ok := installedService(""); ok {
			return pg.NewNode(st.DataDir) // the service's folder
		}
		d, err := paths.DefaultDataDir()
		if err != nil {
			return pg.Node{}, fmt.Errorf("pick a default data dir: %w", err)
		}
		s = d
	}
	return pg.NewNode(s)
}

// alreadyJoined reports whether the data folder already belongs to a
// cluster (its node identity exists).
func alreadyJoined(dataDir string) bool {
	node, err := resolveDataDir(dataDir)
	if err != nil {
		return false
	}
	has, err := cluster.HasState(filepath.Join(node.StateDir, "cluster"))
	return err == nil && has
}

// parseArgs parses flags that may come before or after positional
// arguments (`join <code> --name b` and `join --name b <code>`).
//
// A mistake (an unknown option, a missing value) is said in one line with
// a suggestion (flagError), never as Go's list of every flag.
func parseArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	out, use := fs.Output(), fs.Usage
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	defer func() { fs.SetOutput(out); fs.Usage = use }()
	for {
		if err := fs.Parse(args); err != nil {
			fs.SetOutput(out)
			flagError(fs, err)
			return nil, err
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func isClusterNode(node pg.Node) bool {
	has, err := cluster.HasState(filepath.Join(node.StateDir, "cluster"))
	return err == nil && has
}

func cmdAgent(mode agent.Mode, args []string, stdout, stderr io.Writer) int {
	return runAgentCmd(map[agent.Mode]string{agent.ModeUp: "up", agent.ModeJoin: "join", agent.ModeWitness: "witness"}[mode], mode, args, stdout, stderr)
}

// cmdSetup is `coyote setup`: start this computer's node and finish the
// first run in the browser (create a cluster, or join one with an invite
// code; D50).
func cmdSetup(args []string, stdout, stderr io.Writer) int {
	return runAgentCmd("setup", agent.ModeUp, args, stdout, stderr)
}

func runAgentCmd(cmd string, mode agent.Mode, args []string, stdout, stderr io.Writer) int {
	wizard := cmd == "setup"
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := dataDirFlag(fs)
	name := fs.String("name", "", "this computer's name: a-z, 0-9, '-' (default: from the host name; fixed once it is in a database)")
	listen := fs.String("listen", "", "the port the computers talk on (default: as saved, else "+agent.DefaultListen+")")
	advertise := fs.String("advertise", "", "comma-separated HOST:PORT addresses the other computers use to reach this one (default: $"+advertiseEnv+", else detected)")
	port := fs.Int("pg-port", 0, fmt.Sprintf("port for Postgres on 127.0.0.1 (default: as saved, else %d)", pg.DefaultPort))
	ctlPort := controlPortFlag(fs)
	clientPort := fs.Int("client-port", 0, fmt.Sprintf("the port apps connect to (data computers; default: as saved, else %d)", agent.DefaultClientPort))
	archive := fs.String("pg-archive", "", "use this Postgres .tar.gz instead of downloading (still checksum-verified)")
	foreground := fs.Bool("foreground", false, "run in this terminal even if the background service is installed")
	cacheDir := fs.String("pg-cache", "", "where to keep the Postgres program files (default: $"+brand.EnvPrefix+"PG_CACHE or <data-dir>/cache)")
	dashListen := fs.String("dashboard-listen", "", "also accept dashboard browsers that are not on this computer's loopback, on HOST:PORT "+
		"(for a container whose port is published to its host as -p 127.0.0.1:PORT:PORT; the sign-in link is still required). Default: off")
	allowMixed := new(bool)
	inviteFile := new(string)
	if mode == agent.ModeJoin {
		allowMixed = fs.Bool("allow-mixed-os", false, "join although the other data computers are a different kind of computer (operating system or processor); "+
			"refused anyway unless this computer stores and compares data exactly like them. Linux is the recommended system for data computers")
	}
	if mode != agent.ModeUp {
		inviteFile = fs.String("invite-file", "", "read the invite code from this file (\"-\" = standard input) instead of asking for it")
	}
	noOpen := new(bool)
	if wizard {
		noOpen = fs.Bool("no-open", false, "only print the sign-in link, do not open a browser")
	}
	pos, err := parseArgs(fs, args)
	if err != nil {
		return 2
	}
	var code string
	switch {
	case mode == agent.ModeUp && len(pos) > 0:
		fmt.Fprintf(stderr, "Unexpected %q. To join an existing database, use `%s join` (it asks for the invite code).\n", pos[0], brand.Command)
		return 2
	case mode != agent.ModeUp:
		c, warn, err := readInvite(inviteSource{
			Positional: pos, File: *inviteFile, Env: os.Getenv(inviteEnv),
			Stdin: os.Stdin, StdinTTY: isTerminal(os.Stdin), Prompt: stderr, Cmd: cmd,
		})
		// The code must not reach anything this process starts.
		_ = os.Unsetenv(inviteEnv)
		switch {
		case errors.Is(err, errNoInvite) && alreadyJoined(*dataDir):
			// A folder that already joined needs no code: `join` just
			// starts it, like `up` (D62; Docker re-creates a container
			// with the same command line).
			fmt.Fprintln(stderr, "This computer already joined the database; starting it (no invite code needed).")
		case errors.Is(err, errNoInvite):
			fmt.Fprintln(stderr, noInviteHelp(cmd))
			return 2
		case err != nil:
			fmt.Fprintf(stderr, "%s.\n%s\n", upperFirst(err.Error()), noInviteHelp(cmd))
			return 2
		}
		if warn != "" {
			fmt.Fprintln(stderr, warn)
		}
		code = c
		// Checked here, before any setup or network use.
		if _, err := invite.Decode(code); err != nil && code != "" {
			fmt.Fprintln(stderr, agent.InviteCodeProblem(err))
			return 1
		}
	}
	if *port < 0 || *port > 65535 || *ctlPort < 0 || *ctlPort > 65535 || *clientPort < 0 || *clientPort > 65535 {
		fmt.Fprintln(stderr, "Ports must be between 1 and 65535.")
		return 2
	}
	advText := *advertise
	if advText == "" {
		// COYOTE_ADVERTISE is the same as --advertise (containers, D51).
		advText = os.Getenv(advertiseEnv)
	}
	var adv []string
	for a := range strings.SplitSeq(advText, ",") {
		if a = strings.TrimSpace(a); a != "" {
			adv = append(adv, a)
		}
	}
	listenNote := "" // said only when this command runs the program itself
	if *dashListen == "" {
		// The image's COYOTE_DASHBOARD_LISTEN (D68): used only inside a
		// container on its own network, where the host reaches the port
		// through -p 127.0.0.1:7480:7480.
		var l string
		l, listenNote = agent.ContainerDashboardListen(os.Getenv(agent.DashboardListenEnv), *ctlPort, netdetect.Container, agent.LocalAddrs, netdetect.Links)
		*dashListen = l
	}
	if *dashListen != "" {
		p, err := checkDashListen(*dashListen, *ctlPort)
		if err != nil {
			fmt.Fprintf(stderr, "--dashboard-listen %s: %v.\n", *dashListen, err)
			return 2
		}
		*ctlPort = p
	}
	if !*foreground {
		if st, ok := installedService(*dataDir); ok {
			if wizard {
				// The service already serves the setup page (D50): sign in.
				return cmdDashboard(append(dataDirArgs(st.DataDir), noOpenArgs(*noOpen)...), stdout, stderr)
			}
			return handOver(st, agent.ServiceRequest{
				Mode: cmd, Invite: code, Name: *name, Listen: *listen, Advertise: adv,
				PGPort: *port, ClientPort: *clientPort, ControlPort: *ctlPort, AllowMixedOS: *allowMixed,
			}, stdout, stderr)
		}
	}
	node, err := resolveDataDir(*dataDir)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return 1
	}
	if code != "" {
		// A program already waits for its setup page here (coyote setup,
		// the Docker image): give it the code instead (handover.go).
		if rc, ok := handToSetupPage(node, handoverReq{cmd: cmd, code: code, name: *name, advertise: adv, mixed: *allowMixed}, stdout, stderr); ok {
			return rc
		}
	}
	if msg, ok := alreadyRunning(node, cmd); ok {
		fmt.Fprintln(stdout, msg)
		return 0
	}
	if listenNote != "" {
		fmt.Fprintln(stderr, listenNote)
	}
	if err := node.Prepare(); err != nil {
		fmt.Fprintf(stderr, "Error: could not create the data folder %s: %v\n%s\n", node.StateDir, err, prepareHint(node.StateDir, err))
		return 1
	}
	logPath := filepath.Join(node.LogDir(), brand.Command+".log")
	lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		fmt.Fprintf(stderr, "Error: could not open log file: %v\n", err)
		return 1
	}
	defer lf.Close()
	log := slog.New(slog.NewTextHandler(lf, &slog.HandlerOptions{Level: slog.LevelInfo})).With("agent_pid", os.Getpid())
	log.Info(cmd, "version", version, "data_dir", node.StateDir)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg := agent.Config{
		DataDir: node.StateDir, Mode: mode, Invite: code, Name: *name,
		Listen: *listen, Advertise: adv, PGPort: *port, ControlPort: *ctlPort, ClientPort: *clientPort,
		Archive: *archive, Cache: *cacheDir, Out: stdout, Logger: log, LogPath: logPath, Version: version,
		AllowMixedOS: *allowMixed, Wizard: wizard, DashboardListen: *dashListen,
	}
	if _, ok := netdetect.Container(); ok {
		*noOpen = true // no browser in a container; the link is printed (docker logs)
	}
	if wizard && !*noOpen {
		cfg.OpenLink = func(url string) bool {
			if err := openBrowser(url); err != nil {
				log.Warn("could not open a browser", "err", err)
				return false
			}
			return true
		}
	}
	err = agent.Run(ctx, cfg)
	var ee *agent.ExitError
	switch {
	case err == nil:
		fmt.Fprintf(stdout, "Stopped. The other computers carry on without this one. Start it again: %s up%s\n", brand.Command, dataDirHint(dirArg(node)))
		return 0
	case errors.As(err, &ee):
		log.Error(cmd+" stopped", "err", err)
		fmt.Fprintf(stderr, "\n%s\n", ee.Msg)
		return ee.Code
	case errors.Is(err, context.Canceled):
		fmt.Fprintln(stdout, "Cancelled.")
		return 130
	}
	log.Error(cmd+" failed", "err", err)
	fmt.Fprintf(stderr, "\nError: %v\n%s\nMore detail in %s\n", err, agent.NextStep(err, node.StateDir), logPath)
	return 1
}

func dataDirArgs(dir string) []string { return []string{"--data-dir", dir} }

func noOpenArgs(noOpen bool) []string {
	if noOpen {
		return []string{"--no-open"}
	}
	return nil
}

// client connects to the running agent of --data-dir.
func client(dataDir string, port int) (*control.Client, pg.Node, error) {
	node, err := resolveDataDir(dataDir)
	if err != nil {
		return nil, node, err
	}
	c, err := control.NewClient(node.StateDir, port)
	return c, node, err
}

// apiFail prints a control API error in plain words and returns the exit code.
func apiFail(stderr io.Writer, node pg.Node, err error) int {
	if errors.Is(err, control.ErrNotRunning) {
		fmt.Fprintln(stderr, notRunningText(node))
		return 3
	}
	var ae *control.APIError
	if errors.As(err, &ae) {
		if ae.Status == http.StatusUnauthorized {
			fmt.Fprintln(stderr, "CoyoteDB on this computer refused the request: the control token in the data folder does not match (was the folder copied?). Run the command as the account that started it.")
			return 1
		}
		if ae.Code == "not_set_up" {
			fmt.Fprintf(stderr, "This computer is not set up yet: finish the setup page first (%s dashboard%s prints a sign-in link).\n", brand.Command, dataDirHint(dirArg(node)))
			return 1
		}
		fmt.Fprintf(stderr, "%s\n", upperFirst(ae.Message))
		return 1
	}
	fmt.Fprintf(stderr, "Error: %v\n", err)
	return 1
}

// notRunningText is why a command found nothing to talk to, and the one
// next step (audit #6): a folder that was never set up must not be told
// to `up`, which would make a second, separate database there.
func notRunningText(node pg.Node) string {
	if !isClusterNode(node) {
		return fmt.Sprintf("This folder has no database set up: %s\n"+
			"If your database is in another folder, add --data-dir with that folder. To set up this computer: %s setup", node.StateDir, brand.Command)
	}
	return fmt.Sprintf("CoyoteDB is set up in %s but not running. Start it: %s up%s (or %s service start, if you installed the background service).",
		node.StateDir, brand.Command, dataDirHint(dirArg(node)), brand.Command)
}

// dirArg is the folder for a --data-dir hint: "" for the default one.
func dirArg(node pg.Node) string {
	if d, err := paths.DefaultDataDir(); err == nil {
		if a, b := filepath.Clean(d), filepath.Clean(node.StateDir); a == b {
			return ""
		}
	}
	return node.StateDir
}

// upperFirst starts a sentence with a capital, except when its first word
// is a name or a setting key (audit B3): those are lowercase identifiers
// ("node-b", "lease_duration", "owl") and stay as they are. Messages that
// start with a name are worded to start with a plain word instead; this is
// the safety net.
func upperFirst(s string) string {
	if s == "" {
		return s
	}
	first := s
	if i := strings.IndexAny(s, " :;,."); i >= 0 {
		first = s[:i]
	}
	if strings.ContainsAny(first, "-_0123456789`\"'") {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func cmdInvite(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("invite", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := dataDirFlag(fs)
	ctlPort := controlPortFlag(fs)
	ttlText := fs.String("ttl", "1h", "how long the code stays valid: 30m, 24h or 7d (it works once)")
	witness := fs.Bool("witness", false, "the code is for a witness (it holds no data; it only helps the others agree)")
	asJSON := fs.Bool("json", false, "print JSON")
	codeOnly := fs.Bool("code-only", false, "print only the code and a newline, for scripts (send it on through a pipe or a file, never as a command's argument)")
	if pos, err := parseArgs(fs, args); err != nil || unexpected(fs, pos) {
		return 2
	}
	if *codeOnly && *asJSON {
		fmt.Fprintln(stderr, "Use --code-only or --json, not both.")
		return 2
	}
	ttl, err := parseTTL(*ttlText)
	if err != nil {
		fmt.Fprintf(stderr, "%s.\n", upperFirst(err.Error()))
		return 2
	}
	c, node, err := client(*dataDir, *ctlPort)
	if err != nil {
		return apiFail(stderr, node, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	role := string(cluster.RoleData)
	if *witness {
		role = string(cluster.RoleWitness)
	}
	var r agent.DashInviteResponse
	if err := c.Do(ctx, http.MethodPost, "/invites", agent.DashInviteRequest{TTL: ttl.String(), Role: role}, &r); err != nil {
		var ae *control.APIError
		if errors.As(err, &ae) && ae.Code == cluster.ErrDataFull.Code {
			// No code for a data computer beyond the most supported (D83).
			fmt.Fprintf(stderr, "%s\nFor a witness: %s invite --witness\n", upperFirst(ae.Message), brand.Command)
			return 1
		}
		return apiFail(stderr, node, err)
	}
	if *asJSON {
		return printJSON(stdout, r)
	}
	if *codeOnly {
		// For scripts such as docker/docker-compose.yml: the code on a
		// line of its own, nothing else (D50: it goes on through a pipe or
		// a file, never onto a command line).
		fmt.Fprintln(stdout, r.Code)
		return 0
	}
	_, inContainer := netdetect.Container()
	printInvite(stdout, r, role, inContainer)
	return 0
}

// printInvite is `coyote invite`'s answer: one line to paste on the new
// computer for each kind of computer, the code in it through a pipe (never
// as a command's argument, D50), and the code alone for the setup page.
func printInvite(w io.Writer, r agent.DashInviteResponse, role string, inContainer bool) {
	cmd := brand.Command
	what, does := "a data computer", "It joins, copies the data, and starts again by itself after a restart (all but the window-only line)."
	if role == string(cluster.RoleWitness) {
		what, does = "a witness", "It joins, and starts again by itself after a restart (all but the window-only line)."
	}
	fmt.Fprintf(w, "Invite code for %s. It works once, until %s.\n\n", what, r.Expires.Local().Format("15:04 MST Mon 2 Jan"))
	p := r.Paste
	if p == nil { // an older agent: the code and the command, as before
		fmt.Fprintf(w, "%s\n\nOn the new computer run `%s %s` and paste the code when it asks.\n", r.Code, cmd, map[bool]string{true: "witness", false: "join"}[role == string(cluster.RoleWitness)])
		return
	}
	where := "the new computer"
	if role == string(cluster.RoleWitness) {
		where = "the witness computer"
	}
	fmt.Fprintf(w, "On %s, paste the line that fits it. %s\n", where, does)
	docker := func() {
		fmt.Fprintf(w, "\nLinux with Docker (a server, a small always-on computer, a rented server):\n  %s\n", p.Docker)
	}
	desktop := func() {
		if p.DockerDesktop != "" {
			fmt.Fprintf(w, "\nDocker Desktop (in the Mac Terminal, or PowerShell on Windows; not cmd):\n  %s\n", p.DockerDesktop)
		}
	}
	if inContainer {
		// Run from a container: the next computer most likely runs Docker
		// too, so its two lines come first; the lines that need the coyote
		// program itself follow under their own heading (a stranger on a
		// Mac copied the sudo line first, 2026-12-05).
		docker()
		desktop()
		fmt.Fprintf(w, "\nWithout Docker, on a computer that has the %s program itself:\n", cmd)
	}
	fmt.Fprintf(w, "\nLinux:\n  %s\n", p.Service)
	fmt.Fprintf(w, "  (On a Mac or Windows: use the Docker Desktop line, or the window-only line below.)\n")
	if !inContainer {
		docker()
		desktop()
	}
	fmt.Fprintf(w, "\nMac, Windows or Linux, in that window only (Terminal, PowerShell or cmd; no administrator rights needed):\n  %s\n", p.Window)
	fmt.Fprintf(w, "  It stops when the window closes. On a Mac or Windows, the Docker Desktop line is the way to have it start again by itself.\n")
	if inContainer {
		fmt.Fprintf(w, "\nThe code alone, for the setup page (Join with an invite code):\n  %s\n", r.Code)
	} else {
		fmt.Fprintf(w, "\nThe code alone, for the setup page (%s setup, Join with an invite code):\n  %s\n", cmd, r.Code)
	}
	if role == string(cluster.RoleWitness) {
		fmt.Fprintf(w, "\nA witness holds no data; it only helps the others agree. Where it can run: %s help witness\n", cmd)
		return
	}
	fmt.Fprintln(w)
	if r.Platform != nil && r.Platform.OS != "" {
		fmt.Fprintf(w, "Data computers must all be the same kind; yours run %s. A witness can be any kind.\n", platformWords(*r.Platform))
	}
	if inContainer {
		fmt.Fprintln(w, "For a witness instead: the same command with --witness at the end.")
		return
	}
	fmt.Fprintf(w, "For a witness instead: %s invite --witness\n", cmd)
}

// platformWords is a system in words, as the control panel says it
// (dashboard/src/lib/format.ts platformLabel).
func platformWords(p agent.PlatformView) string {
	if p.OS == "darwin" && p.Arch == "arm64" {
		return "macOS on Apple silicon"
	}
	if p.OS == "darwin" && p.Arch == "amd64" {
		return "macOS on Intel"
	}
	os := map[string]string{"darwin": "macOS", "linux": "Linux", "windows": "Windows"}[p.OS]
	if os == "" {
		os = p.OS
	}
	arch := map[string]string{"amd64": "Intel/AMD 64-bit", "arm64": "ARM 64-bit", "386": "Intel 32-bit"}[p.Arch]
	if arch == "" {
		arch = p.Arch
	}
	return os + " on " + arch
}

func printJSON(w io.Writer, v any) int {
	e := json.NewEncoder(w)
	e.SetIndent("", "  ")
	if err := e.Encode(v); err != nil {
		return 1
	}
	return 0
}

func cmdStatus(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := dataDirFlag(fs)
	ctlPort := controlPortFlag(fs)
	asJSON := fs.Bool("json", false, "print JSON")
	details := fs.Bool("details", false, "the long form of every problem: what happened, likely causes, evidence, fix commands")
	if pos, err := parseArgs(fs, args); err != nil || unexpected(fs, pos) {
		return 2
	}
	node, err := resolveDataDir(*dataDir)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return 1
	}
	c, err := control.NewClient(node.StateDir, *ctlPort)
	var raw json.RawMessage
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err = c.Do(ctx, http.MethodGet, "/status", nil, &raw)
	}
	if errors.Is(err, control.ErrNotRunning) && !isClusterNode(node) && (!*asJSON || node.Initialized()) {
		return legacyStatus(node, stdout, stderr)
	}
	if ae := (*control.APIError)(nil); errors.As(err, &ae) && ae.Code == "not_set_up" {
		// Running and serving the setup page (D50): healthy, not set up
		// yet. The container's health check passes while it waits (D68).
		if *asJSON {
			return printJSON(stdout, map[string]any{"running": true, "set_up": false})
		}
		kind, _ := netdetect.Container()
		fmt.Fprint(stdout, waitingForSetupText(kind, netdetect.ContainerID()))
		return 0
	}
	if err != nil {
		if *asJSON && errors.Is(err, control.ErrNotRunning) {
			printJSON(stdout, map[string]any{"running": false})
			return 3
		}
		if errors.Is(err, control.ErrNotRunning) {
			fmt.Fprintln(stdout, notRunningText(node))
			return 3
		}
		return apiFail(stderr, node, err)
	}
	if *asJSON {
		// Unchanged: the Status fields only, and exit 0 whenever the agent
		// answers (scripts read the state from the JSON; D76).
		var st agent.Status
		if err := json.Unmarshal(raw, &st); err != nil {
			fmt.Fprintf(stderr, "Error: the answer could not be read: %v\n", err)
			return 1
		}
		return printJSON(stdout, st)
	}
	var ds agent.DashStatus
	if err := json.Unmarshal(raw, &ds); err != nil {
		fmt.Fprintf(stderr, "Error: the answer could not be read: %v\n", err)
		return 1
	}
	v := statusVerdict(ds)
	printPlainStatus(stdout, ds, v, *details)
	if *details {
		fmt.Fprintf(stdout, "\n-- Technical view --\n")
		printStatus(stdout, dashToStatus(ds), true)
	}
	if v.Down() {
		return 1 // Down (D76): scripts can check it
	}
	return 0
}

// dashToStatus is the Status inside a /v1/status answer.
func dashToStatus(d agent.DashStatus) agent.Status {
	s := agent.Status{Self: d.Self, Cluster: d.Cluster.ClusterView, Warnings: d.Warnings, Controller: d.Controller,
		Health: d.Health.Health, Waiting: d.Waiting, Backup: d.Backup, Problems: d.Problems}
	for _, n := range d.Nodes {
		s.Nodes = append(s.Nodes, n.MemberView)
	}
	return s
}

// legacyStatus is the M1 answer for a node that is not in a cluster.
func legacyStatus(node pg.Node, stdout, stderr io.Writer) int {
	st, err := node.Status()
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return 1
	}
	if !st.Running {
		if node.Initialized() {
			fmt.Fprintf(stdout, "The database in %s is not running. Start it: %s up%s\n", node.StateDir, brand.Command, dataDirHint(dirArg(node)))
		} else {
			fmt.Fprintln(stdout, notRunningText(node))
		}
		return 3
	}
	fmt.Fprintf(stdout, "Running: pid %d, 127.0.0.1:%d, state %s.\n", st.PID, st.Port, st.State)
	return 0
}

// printMixed shows, for a cluster that mixes kinds of machines (D37), each
// data node's system, fingerprint and latest checks.
func printMixed(w io.Writer, s agent.Status) {
	if !s.Cluster.MixedOS {
		return
	}
	fmt.Fprintln(w, "\nMixed systems: on. Each data node checks the data can be shared between kinds of machines (after every change of the database's structure, and every 10 minutes).")
	fmt.Fprintln(w, "  Text sorts with the built-in rules only. After a failover, results of decimal maths like corr() may differ in the last digits; the stored data never changes.")
	for _, n := range s.Nodes {
		if n.Role != string(cluster.RoleData) {
			continue
		}
		fp := n.Fingerprint
		if fp == "" {
			fp = "not measured yet"
		}
		checks := "no checks yet"
		if g := n.Guard; g != nil {
			var parts []string
			if !g.AuditAt.IsZero() {
				r := "clean"
				if g.AuditBlocking {
					r = "PROBLEM"
				}
				parts = append(parts, fmt.Sprintf("audit %s %s ago", r, time.Since(g.AuditAt).Round(time.Second)))
			}
			if !g.VerifyAt.IsZero() {
				r := "clean"
				if g.VerifyDamaged {
					r = "DAMAGE"
				}
				parts = append(parts, fmt.Sprintf("integrity %s %s ago", r, time.Since(g.VerifyAt).Round(time.Second)))
			}
			if g.Drift != "" {
				parts = append(parts, "CHANGED since joining")
			}
			if len(parts) > 0 {
				checks = strings.Join(parts, ", ")
			}
		}
		fmt.Fprintf(w, "  %s: %s, fingerprint %s; %s\n", n.Name, n.System, fp, checks)
	}
}

func printStatus(w io.Writer, s agent.Status, details bool) {
	main := s.Cluster.PrimaryName
	if main == "" {
		main = "none"
	}
	leader := s.Cluster.LeaderName
	if leader == "" {
		leader = "none"
	}
	if s.Waiting != nil {
		// No copy of the cluster state yet (D62): nothing below is known.
		fmt.Fprintln(w, "Waiting to reach the other nodes: this node has not heard from the cluster since it started.")
		printProblems(w, s, details)
		return
	}
	fmt.Fprintf(w, "Cluster %s, term %d. Main node: %s. Leader: %s.\n", short(s.Cluster.ID), s.Cluster.Epoch, main, leader)
	h := s.Health
	if s.Cluster.PrimaryName != "" {
		switch h.Lease {
		case "renewed":
			fmt.Fprintf(w, "Main node lease: healthy (%s keeps renewing it).\n", main)
		case "unknown":
			fmt.Fprintln(w, "Main node lease: unknown (the leader did not answer).")
		default:
			fmt.Fprintf(w, "Main node lease: %s.\n", h.Lease)
		}
	}
	if h.Copies != "" {
		fmt.Fprintln(w, h.Copies)
	}
	if len(s.Cluster.SyncSet) > 0 {
		fmt.Fprintf(w, "Sync set (nodes that may take over): %s; each write needs %d of them.\n", strings.Join(s.Cluster.SyncSet, ", "), max(s.Cluster.SyncK, 1))
	}
	if s.Cluster.Mode == cluster.ModeStrict {
		fmt.Fprintln(w, "Mode: strict (writes wait rather than run on one copy).")
	}
	if h.Failover != "" {
		fmt.Fprintf(w, "Automatic failover: %s\n", h.Failover)
	}
	fmt.Fprintln(w)
	tw := tabwriter.NewWriter(w, 2, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NODE\tKIND\tVOTES\tDOING\tREPLICATION\tBEHIND\t")
	for _, n := range s.Nodes {
		name := n.Name
		if n.This {
			name += " (this)"
		}
		kind := "data"
		if n.Role == string(cluster.RoleWitness) {
			kind = "witness"
		}
		votes := "yes"
		if n.Suffrage != string(cluster.Voter) {
			votes = "no"
		}
		doing := "unreachable"
		if n.Report != nil {
			doing = describe(*n.Report)
		}
		repl := n.Replication
		if repl == "" {
			repl = "-"
		}
		behind := "-"
		if n.LagBytes >= 0 && n.Replication != "" {
			behind = humanBytes(n.LagBytes)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t\n", name, kind, votes, doing, repl, behind)
	}
	tw.Flush()
	printMixed(w, s)
	printBackupStatus(w, s.Backup) // backup.go (D63)
	printProblems(w, s, details)
}

func humanBytes(n int64) string {
	switch {
	case n == 0:
		return "0 (caught up)"
	case n < 1<<10:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f kB", float64(n)/(1<<10))
	case n < 1<<30:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
}

func describe(r agent.NodeReport) string {
	switch r.State {
	case "primary":
		return "main node (read-write)"
	case "standby":
		if r.PG != nil && r.PG.Streaming {
			return "copy, following live"
		}
		return "copy, not streaming"
	case "witness":
		return "witness"
	case "cloning":
		if r.Progress != nil {
			return fmt.Sprintf("copying data %d%%", *r.Progress)
		}
		return "copying data"
	case "":
		return "starting"
	case "waiting":
		if r.Marker != "" {
			return "stopped, will rejoin as a copy"
		}
		return "waiting"
	}
	return r.State
}

func short(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func cmdLeave(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("leave", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := dataDirFlag(fs)
	ctlPort := controlPortFlag(fs)
	yes := fs.Bool("yes", false, "do not ask (for scripts)")
	if pos, err := parseArgs(fs, args); err != nil || unexpected(fs, pos) {
		return 2
	}
	c, node, err := client(*dataDir, *ctlPort)
	if err != nil {
		return apiFail(stderr, node, err)
	}
	ms := members(c)
	name := "this computer"
	for _, m := range ms {
		if m.This {
			name = m.Name
			if m.Primary {
				fmt.Fprintf(stderr, "Nothing was done: %s is the main computer. Make another computer the main one first: %s switch --to %s%s, then leave.\n",
					m.Name, brand.Command, switchTarget(ms), dataDirHint(*dataDir))
				return 1
			}
		}
	}
	if !*yes {
		switch confirmTyped(stdinConsole(stderr), leaveQuestion(name), name, yesCmd("leave", "--yes"+dataDirHint(*dataDir))) {
		case confirmNoTerminal:
			return 2
		case confirmNo:
			return 1
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	var r map[string]string
	if err := c.Do(ctx, http.MethodPost, "/leave", nil, &r); err != nil {
		return apiFail(stderr, node, err)
	}
	fmt.Fprintln(stdout, r["message"])
	return 0
}

func cmdRemove(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("remove", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := dataDirFlag(fs)
	ctlPort := controlPortFlag(fs)
	yes := fs.Bool("yes", false, "do not ask (for scripts)")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return 2
	}
	if len(pos) != 1 {
		fmt.Fprintf(stderr, "Which computer? Usage: %s remove NAME (%s status lists them).\n", brand.Command, brand.Command)
		return 2
	}
	c, node, err := client(*dataDir, *ctlPort)
	if err != nil {
		return apiFail(stderr, node, err)
	}
	ms := members(c)
	target := agent.MemberView{Name: pos[0]}
	if ms != nil {
		m, ok := findByName(ms, pos[0])
		switch {
		case !ok:
			fmt.Fprintf(stderr, "Nothing was done: there is no computer called %q in this database. The computers are: %s.\n", pos[0], names(ms))
			return 1
		case m.This:
			fmt.Fprintf(stderr, "Nothing was done: %s is this computer. To take it out, use %s leave%s.\n", m.Name, brand.Command, dataDirHint(*dataDir))
			return 1
		case m.Primary:
			fmt.Fprintf(stderr, "Nothing was done: %s is the main computer. Make another computer the main one first: %s switch --to %s%s\n",
				m.Name, brand.Command, switchTarget(ms), dataDirHint(*dataDir))
			return 1
		}
		target = m
	}
	if !*yes {
		q := removeQuestion(target)
		if ms == nil {
			q = fmt.Sprintf("Remove %s from this database? Its database stops, and it can come back only with a new invite code into an empty folder.", pos[0])
		}
		switch confirmTyped(stdinConsole(stderr), q, target.Name, yesCmd("remove", target.Name, "--yes"+dataDirHint(*dataDir))) {
		case confirmNoTerminal:
			return 2
		case confirmNo:
			return 1
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	var r map[string]string
	if err := c.Do(ctx, http.MethodDelete, "/members/"+pos[0], nil, &r); err != nil {
		return apiFail(stderr, node, err)
	}
	fmt.Fprintln(stdout, r["message"])
	return 0
}

func cmdConninfo(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("conninfo", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := dataDirFlag(fs)
	ctlPort := controlPortFlag(fs)
	asJSON := fs.Bool("json", false, "print as JSON")
	admin := fs.Bool("admin", false, "print the administrator connection string instead: this computer only, straight to PostgreSQL's own port (not for apps)")
	newPW := fs.Bool("new-password", false, "give the application role a new random password (the old one stops working within seconds; open sessions stay)")
	inside := fs.Bool("inside", false, "in Docker: the string for an app in the same Docker network (another container, a compose service) instead of one outside Docker")
	if pos, err := parseArgs(fs, args); err != nil || unexpected(fs, pos) {
		return 2
	}
	if *admin {
		node, err := resolveDataDir(*dataDir)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return 1
		}
		info, err := node.ReadInfo()
		if err != nil {
			fmt.Fprintf(stderr, "This computer has no database of its own (a witness, or not started yet): %v. Run %s conninfo --admin on a data computer.\n", err, brand.Command)
			return 1
		}
		pw, err := node.Password()
		if err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, pg.ConnString(info.Port, pw, true))
		return 0
	}
	c, node, err := client(*dataDir, *ctlPort)
	if err != nil {
		return apiFail(stderr, node, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var ci agent.ConnInfo
	method, path := http.MethodGet, "/conninfo"
	if *newPW {
		method, path = http.MethodPost, "/app-password"
	}
	if err := c.Do(ctx, method, path, nil, &ci); err != nil {
		return apiFail(stderr, node, err)
	}
	if *asJSON {
		return printJSON(stdout, ci)
	}
	if ci.Pending {
		fmt.Fprintf(stderr, "Not ready yet: %s. Try again in a moment.\n", ci.Note)
		return 1
	}
	_, noData := node.ReadInfo()
	if !*inside {
		// D87: in Docker the default is the string for an app outside.
		if code, done := conninfoInContainer(ctx, stdout, stderr, ci, noData != nil); done {
			if code == 0 && *newPW {
				fmt.Fprintln(stderr, "The password was changed: give your apps the new string above.")
			}
			return code
		}
	}
	fmt.Fprintln(stdout, ci.URL)
	fmt.Fprintf(stderr, "\nPut this in your app's settings (for example its .env file). User %s, database %s, TLS required.\n", ci.User, ci.Database)
	if len(ci.Hosts) > 1 {
		fmt.Fprintln(stderr, "Any of the computers in it works: each one passes the connection to the main computer, also after a switch-over.")
	}
	if noData != nil {
		fmt.Fprintln(stderr, "This computer holds no data (a witness): the string points at the data computers.")
	}
	fmt.Fprintln(stderr, "If the main computer stops, a new connection waits for the next one instead of failing; keep connect_timeout and tcp_user_timeout as they are.")
	if *inside {
		fmt.Fprint(stderr, insideNote(ci.CAFile))
	} else {
		fmt.Fprintf(stderr, "For an app on another computer, copy %s there and point sslrootcert at it.\n", ci.CAFile)
	}
	if ci.CANote != "" {
		fmt.Fprintf(stderr, "Note: %s\n", ci.CANote)
	}
	if *newPW {
		fmt.Fprintln(stderr, "The password was changed: give your apps the new string above.")
	}
	return 0
}

func cmdNode(args []string, stdout, stderr io.Writer) int {
	usageLine := func() {
		fmt.Fprintf(stderr, `Usage: %[1]s node set-address <node> HOST:PORT[,HOST:PORT...] [--local] [--force]

Changes the addresses the other computers use to reach <node>. Each address
is checked first from this computer: it must answer as <node> of this
cluster, or nothing changes. Run it on any computer of the cluster when
`+"`%[1]s status`"+` shows address_gone, with the address it names:

  %[1]s node set-address node2 192.168.1.35:7481

  --local  only tell this computer where <node> is, without the cluster: for
           when the cluster has no leader because the computers got new
           addresses. Run it on each computer, for each other node.
  --force  record the address although it does not answer from here (the
           node is down, or only other computers can reach it).
`, brand.Command)
	}
	if len(args) == 0 || args[0] != "set-address" {
		usageLine()
		return 2
	}
	fs := flag.NewFlagSet("node set-address", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dataDir := dataDirFlag(fs)
	ctlPort := controlPortFlag(fs)
	force := fs.Bool("force", false, "record the addresses even if none answers from this computer (that computer is off)")
	local := fs.Bool("local", false, "only tell this computer where NAME is, without the others (when the computers cannot agree because they got new addresses)")
	asJSON := fs.Bool("json", false, "print as JSON")
	pos, err := parseArgs(fs, args[1:])
	if err != nil {
		return 2
	}
	if len(pos) != 2 {
		usageLine()
		return 2
	}
	c, node, err := client(*dataDir, *ctlPort)
	if err != nil {
		return apiFail(stderr, node, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req := agent.SetAddressRequest{Addresses: strings.Split(pos[1], ","), Force: *force, Local: *local}
	var resp agent.SetAddressResponse
	if err := c.Do(ctx, http.MethodPost, "/members/"+pos[0]+"/addresses", req, &resp); err != nil {
		var ae *control.APIError
		if errors.As(err, &ae) && ae.Code != "" && ae.Status != http.StatusUnauthorized {
			// Code, plain sentence, next command (D66).
			fmt.Fprintf(stderr, "Not changed [%s]: %s\n", ae.Code, upperFirst(ae.Message))
			switch ae.Code {
			case "no_leader", "not_leader":
				fmt.Fprintf(stderr, "Next: %s node set-address --local %s %s   (on each other computer; it works even when the computers cannot agree)\n", brand.Command, pos[0], pos[1])
			case "unknown_member":
				fmt.Fprintf(stderr, "Next: %s status   (lists the computers' names)\n", brand.Command)
			case "bad_request":
				fmt.Fprintf(stderr, "Next: %s node set-address %s HOST:PORT   (for example 192.168.1.35:7481)\n", brand.Command, pos[0])
			default:
				fmt.Fprintf(stderr, "More: %s explain %s\n", brand.Command, ae.Code)
			}
			return 1
		}
		return apiFail(stderr, node, err)
	}
	if *asJSON {
		if code := printJSON(stdout, resp); code != 0 || resp.Recorded {
			return code
		}
		return 1
	}
	fmt.Fprintf(stdout, "Checking from this computer that %s answers there:\n", resp.Node)
	for _, p := range resp.Probes {
		if p.OK {
			fmt.Fprintf(stdout, "  %-28s answers as %s (%.1f ms)\n", p.Addr, resp.Node, p.RTTMS)
		} else {
			fmt.Fprintf(stdout, "  %-28s no [%s]: %s\n", p.Addr, p.Code, p.Error)
		}
	}
	if !resp.Recorded {
		fmt.Fprintf(stderr, "Not changed [%s]: %s\n", cmp.Or(resp.Code, "address_no_answer"), resp.Message)
		switch {
		case resp.Code == "address_not_this_node":
			fmt.Fprintf(stderr, "Next: check which computer has %s now, then %s node set-address %s HOST:PORT. More: %s explain %s\n", pos[1], brand.Command, pos[0], brand.Command, resp.Code)
		case *local:
			fmt.Fprintf(stderr, "Next: start %s, or check the address; to keep it anyway: %s node set-address --local --force %s %s\n", resp.Node, brand.Command, pos[0], pos[1])
		default:
			fmt.Fprintf(stderr, "Next: check the address and that %s runs; to record it anyway: %s node set-address --force %s %s\n", resp.Node, brand.Command, pos[0], pos[1])
		}
		return 1
	}
	fmt.Fprintln(stdout, resp.Message)
	return 0
}

// quoteArg quotes a path for display if it contains spaces.
func quoteArg(s string) string {
	for _, r := range s {
		if r == ' ' || r == '\t' {
			return `"` + s + `"`
		}
	}
	return s
}
