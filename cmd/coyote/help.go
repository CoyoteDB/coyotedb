package main

import (
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"

	"coyotedb.com/coyote/internal/agent"
	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/control"
	"coyotedb.com/coyote/internal/pg"
)

// Help in plain words (audit #9): `coyote help`, `coyote help CMD`, and
// -h / --help / -help on every command print the same friendly text to
// standard output and exit 0. A mistyped command or option gets one line,
// a "did you mean", and where to see the help.

// helpGroup is one heading of the main help.
type helpGroup struct {
	title string
	lines [][2]string // usage, what it does
}

func helpGroups() []helpGroup {
	return []helpGroup{
		{"Start", [][2]string{
			{"up", "start the database on this computer (on a new computer: make a new one)"},
			{"setup", "the same, step by step in your web browser"},
		}},
		{"Add a computer", [][2]string{
			{"invite", "make a code (it works once) for the next computer; --witness for a witness"},
			{"join", "on the new computer: join with that code (it asks for it)"},
			{"witness", "on a small extra computer: holds no data; it only helps the others agree"},
		}},
		{"Connect an app", [][2]string{
			{"conninfo", "the connection string for your app"},
			{"migrate", "copy an existing PostgreSQL database in"},
		}},
		{"Look", [][2]string{
			{"status", "is everything all right, and what to do if not"},
			{"dashboard", "open the control panel in your web browser"},
			{"explain CODE", "what a problem code means and how to fix it"},
		}},
		{"Keep safe", [][2]string{
			{"backup", "backups: where they go, restore to a moment, check one"},
			{"service install", "keep it running in the background, also after a restart"},
		}},
		{"Change", [][2]string{
			{"switch --to NAME", "make another computer the main computer"},
			{"remove NAME", "take another computer out of the database"},
			{"leave", "take this computer out of the database"},
			{"settings", "what happens when a computer stops"},
			{"node set-address NAME HOST:PORT", "record a computer's new address"},
			{"update", "update CoyoteDB in Docker to a new version, one computer at a time"},
		}},
		{"For coding tools", [][2]string{
			{"agent-setup", "let coding tools (Claude Code, Codex, Cursor, Antigravity, ...) use the database"},
			{"agent-guide", "the guide for coding agents"},
			{"mcp", "the MCP server those tools start (agent-setup sets it up)"},
		}},
	}
}

func usage(w io.Writer) {
	c := brand.Command
	fmt.Fprintf(w, "%s runs a PostgreSQL database for you, on one computer or several.\n", brand.Product)
	for _, g := range helpGroups() {
		fmt.Fprintf(w, "\n%s\n", g.title)
		for _, l := range g.lines {
			u := c + " " + l[0]
			if len(u) > 26 {
				fmt.Fprintf(w, "  %s\n  %-26s %s\n", u, "", l[1])
				continue
			}
			fmt.Fprintf(w, "  %-26s %s\n", u, l[1])
		}
	}
	fmt.Fprintf(w, "\nMore about one command: %s COMMAND --help. The version: %s version.\n", c, c)
}

// commandNames are the commands people type (for "did you mean").
var commandNames = []string{"up", "setup", "join", "witness", "invite", "status", "leave", "remove", "conninfo",
	"dashboard", "migrate", "node", "explain", "service", "switch", "settings", "backup", "mcp", "agent-setup",
	"agent-guide", "update", "version", "help"}

// unknownCommand: one line, a suggestion, where to see the help.
func unknownCommand(name string, stderr io.Writer) int {
	fmt.Fprintf(stderr, "Unknown command %q.", name)
	if s := closest(name, commandNames); s != "" {
		fmt.Fprintf(stderr, " Did you mean: %s %s?", brand.Command, s)
	}
	fmt.Fprintf(stderr, "\nAll commands: %s help\n", brand.Command)
	return 2
}

// closest is the candidate nearest to s (at most 2 edits, or s is the
// start of it), or "".
func closest(s string, candidates []string) string {
	best, bestD := "", 3
	for _, c := range candidates {
		d := editDistance(strings.ToLower(s), c)
		if len(s) >= 3 && strings.HasPrefix(c, strings.ToLower(s)) {
			d = min(d, 1)
		}
		if d < bestD {
			best, bestD = c, d
		}
	}
	return best
}

// editDistance is the optimal string alignment distance: inserts,
// deletes, changes and swaps of two neighbours ("statsu") count one each.
func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	d := make([][]int, len(ra)+1)
	for i := range d {
		d[i] = make([]int, len(rb)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(ra); i++ {
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
			if i > 1 && j > 1 && ra[i-1] == rb[j-2] && ra[i-2] == rb[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(ra)][len(rb)]
}

// isHelpFlag is -h, -help or --help.
func isHelpFlag(a string) bool { return a == "-h" || a == "-help" || a == "--help" }

// wantsHelp: a help flag among the arguments (before a "--").
func wantsHelp(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if isHelpFlag(a) {
			return true
		}
	}
	return false
}

// helpKey is the help topic for a command line: "backup check", "node
// set-address", "service install", or the command alone.
func helpKey(args []string) string {
	if len(args) == 0 {
		return ""
	}
	if len(args) > 1 && !strings.HasPrefix(args[1], "-") {
		if k := args[0] + " " + args[1]; commandHelp(k) != "" {
			return k
		}
	}
	return args[0]
}

// printHelp prints the help for args (a command and maybe its
// subcommand) and returns the exit code.
func printHelp(args []string, stdout, stderr io.Writer) int {
	k := helpKey(args)
	if k == "dev" {
		devUsage(stdout)
		return 0
	}
	h := commandHelp(k)
	if h == "" {
		return unknownCommand(k, stderr)
	}
	fmt.Fprint(stdout, h)
	return 0
}

// Common option lines.
func optDataDir() string {
	return fmt.Sprintf("  --data-dir DIR        the folder this computer keeps its data in (default: %s)\n", defaultDataDirHint())
}

const optControlPort = "  --control-port N      the local control port, when it is not the saved one\n"
const optJSON = "  --json                print JSON (for scripts)\n"

// commandHelp is the help text of one command ("" when unknown).
func commandHelp(k string) string {
	c := brand.Command
	startOpts := func(witness bool) string {
		s := optDataDir() +
			"  --name NAME           this computer's name: a-z, 0-9 and - (default: from the computer's name)\n" +
			"  --advertise HOST:PORT the address the other computers use to reach this one, for example\n" +
			"                        192.168.1.10:7481 (default: found at the first start and kept;\n" +
			"                        the environment variable " + advertiseEnv + " does the same)\n" +
			fmt.Sprintf("  --listen HOST:PORT    the cluster port this computer listens on (default %s)\n", agent.DefaultListen)
		if !witness {
			s += fmt.Sprintf("  --client-port N       the port apps connect to (default %d)\n", agent.DefaultClientPort) +
				fmt.Sprintf("  --pg-port N           PostgreSQL's own port on 127.0.0.1 (default %d)\n", pg.DefaultPort) +
				"  --pg-cache DIR        where to keep the PostgreSQL program files (remembered for later starts)\n" +
				"  --pg-archive FILE     use this PostgreSQL .tar.gz instead of downloading it (still checked)\n"
		}
		s += fmt.Sprintf("  --control-port N      the local control port on 127.0.0.1 (default %d)\n", control.DefaultPort) +
			"  --foreground          run in this window even if the background service is installed\n" +
			"  --dashboard-listen HOST:PORT\n" +
			"                        (containers) let the browser on the container's computer reach the\n" +
			"                        control panel; publish it as -p 127.0.0.1:PORT:PORT\n"
		return s
	}
	inviteOpts := "  --invite-file FILE    read the invite code from FILE (\"-\" = standard input) instead of\n" +
		"                        asking; or set " + inviteEnv + "\n"
	switch k {
	case "up":
		return fmt.Sprintf(`%[1]s up: start the database on this computer. On a new computer it makes a
new database here; on a computer that is already set up it starts it again.
It runs in this window: closing the window stops it (%[1]s service install
keeps it running in the background).

Usage: %[1]s up [options]

`, c) + startOpts(false)
	case "setup":
		return fmt.Sprintf(`%[1]s setup: set up this computer step by step in your web browser: make a new
database, or join one with an invite code. On a computer that is already set
up it just starts it.

Usage: %[1]s setup [options]

  --no-open             only print the sign-in link, do not open a browser
`, c) + startOpts(false)
	case "join":
		return fmt.Sprintf(`%[1]s join: add this computer to a database as a data computer. It copies the
data, then follows the main computer live, and can take over when it stops.
It asks for the invite code (made with %[1]s invite on a computer that is
already in the database).

Usage: %[1]s join [options]

`, c) + inviteOpts +
			"  --allow-mixed-os      join although the other data computers are another kind of computer\n" +
			"                        (system or processor); still refused unless this one stores and\n" +
			"                        compares data exactly like them\n" + startOpts(false)
	case "witness":
		return fmt.Sprintf(`%[1]s witness: add this computer as a witness. It holds no data; it only helps
the others agree, so with two data computers and a witness a copy takes over
by itself when the main computer stops. It asks for the invite code, or reads
it from a pipe: %[1]s invite --witness prints the whole line to paste.

Where a witness can run (any computer that stays on, other than the two data
computers; it needs little memory and almost no disk):

  The computer your app runs on, when it is not one of the data computers
  (it is often on all the time anyway). On Linux:
      sudo %[1]s service install && echo CODE | sudo %[1]s witness
  A small always-on computer at home or in the office (a mini PC, a home
  server, a NAS that runs Docker):
      the same line, or the Docker line from %[1]s invite --witness
  A cheap rented server (any provider, the smallest size is enough):
      the Docker line from %[1]s invite --witness, or the same line as above
  Docker Desktop on a Mac or Windows: the Docker Desktop line from
      %[1]s invite --witness, in the Mac Terminal or in PowerShell (not
      cmd). It publishes port 7481; the database finds the address it sees
      that computer at, and the witness takes that computer's name.
  A Mac or Windows without Docker Desktop: echo CODE | %[1]s witness
      (in Terminal, PowerShell or cmd) runs it in that window only: it
      stops when the window closes. To have it start again by itself, use
      the Docker Desktop line.

The Docker image runs on Linux on Intel/AMD and ARM (64-bit). The witness must
reach the data computers on their port 7481, and they must reach it on its own.

Usage: %[1]s witness [options]

`, c) + inviteOpts + startOpts(true)
	case "invite":
		return fmt.Sprintf(`%[1]s invite: make an invite code for the next computer. It works once.
It prints one line to paste on the new computer, per kind of computer
(Linux, Docker on Linux, Docker Desktop on a Mac or Windows, and one that
runs in that window only): the line installs CoyoteDB's background service
or starts the container, and joins with the code. The code alone works in the
setup page too (%[1]s setup).

Usage: %[1]s invite [--witness] [--ttl 1h] [--code-only | --json]

  --witness             the code is for a witness (holds no data; it only helps the others agree)
  --ttl TIME            how long the code stays valid: 30m, 24h or 7d (default 1h, at most 7d)
  --code-only           print only the code and a newline (for scripts: pass it on through a
                        pipe or a file, for example --invite-file, never as a command's argument)
`, c) + optDataDir() + optControlPort + optJSON
	case "status":
		return fmt.Sprintf(`%[1]s status: is everything all right, and what to do if not. The first line
is the short answer (All good, Running on one copy, Switching over, Needs
attention or Down), then the computers, backups and any problems, each with
one next step.

Usage: %[1]s status [--details] [--json]

  --details             also the technical view: main computer and leader, lease, the group
                        of copies that confirm writes, and the long form of every problem
`, c) + optJSON + optDataDir() + optControlPort + fmt.Sprintf(`
Exit code: 0 the database is running (even with problems), 1 Down (no main
computer, or the main computer does not answer this one and no copy is taking
over, or the computers cannot agree), 3 CoyoteDB is not running here.
`)
	case "explain":
		return fmt.Sprintf(`%[1]s explain: what a problem code from %[1]s status means and how to fix it.
It works without a running database.

Usage: %[1]s explain           list every code
       %[1]s explain CODE      one code, for example: %[1]s explain address_gone
`, c)
	case "conninfo":
		return fmt.Sprintf(`%[1]s conninfo: print the connection string for your app (with its password).
Put it in your app's settings (for example its .env file). Any computer of the
database works: each one passes the connection to the main computer, also after
a switch-over.

Usage: %[1]s conninfo [options]

  --new-password        give the app a new password (the old one stops working within seconds)
  --admin               the administrator connection instead: this computer only, straight to
                        PostgreSQL's own port (not for apps)
  --inside              in Docker: the string for an app in the same Docker network (another
                        container, a compose service)

In Docker (docker exec NAME %[1]s conninfo) it prints the string for an app outside
Docker, with the docker cp line that copies the certificate out. If the
computers know each other only by container names, set COYOTE_APP_HOSTS to the
published addresses (HOST:PORT,HOST:PORT) so it can print them.
`, c) + optJSON + optDataDir() + optControlPort
	case "dashboard":
		return fmt.Sprintf(`%[1]s dashboard: open the control panel in your web browser. It prints a
sign-in link that works once, for 2 minutes, on this computer only.

Usage: %[1]s dashboard [--no-open]

  --no-open             only print the link, do not open a browser
  --host NAME           the host name in the link: 127.0.0.1 (default), localhost or ::1
`, c) + optDataDir() + optControlPort
	case "migrate":
		return migrateHelp()
	case "update":
		return updateHelp()
	case "switch":
		return fmt.Sprintf(`%[1]s switch: make another computer the main computer, as planned. No saved
write is lost; apps are disconnected for a moment and reconnect by themselves.

Usage: %[1]s switch --to NAME

  --to NAME             the computer that becomes the main computer (a copy that is following live)
`, c) + optDataDir() + optControlPort
	case "remove":
		return fmt.Sprintf(`%[1]s remove: take another computer out of the database. Its database stops and
it can come back only with a new invite code into an empty folder. It asks you
to type the computer's name first.

Usage: %[1]s remove NAME [--yes]

  --yes                 do not ask (for scripts)
`, c) + optDataDir() + optControlPort
	case "leave":
		return fmt.Sprintf(`%[1]s leave: take this computer out of the database. Its database stops for good
here; the other computers carry on. It asks you to type this computer's name first.

Usage: %[1]s leave [--yes]

  --yes                 do not ask (for scripts)
`, c) + optDataDir() + optControlPort
	case "settings":
		return fmt.Sprintf(`%[1]s settings: what happens when a computer stops.

Usage: %[1]s settings                  show them
       %[1]s settings set KEY=VALUE    change them, for example:
           %[1]s settings set when-alone=keep-going wait=30s
           %[1]s settings set when-alone=wait

  when-alone=keep-going   when only one data computer is left: wait a little for the copy, then
                          carry on alone (the default; "wait" is how long, for example 30s)
  when-alone=wait         never confirm a write that is on one computer only: writes stop
                          until the copy is back
  gone-after=30m          a computer away longer than this copies all the data again
  --advanced              also show the lease timing (lease_duration, lease_renew_interval)
`, c) + optJSON + optDataDir() + optControlPort
	case "node", "node set-address":
		return nodeUsageText()
	case "backup":
		var b strings.Builder
		backupUsage(&b)
		return b.String()
	case "backup list", "backup now", "backup schedule", "backup folder", "backup s3", "backup key", "backup on", "backup off", "backup restore", "backup check", "backup status", "backup show":
		return backupSubHelp(strings.TrimPrefix(k, "backup "))
	case "service":
		var b strings.Builder
		serviceUsage(&b)
		return b.String()
	case "service install", "service uninstall", "service start", "service stop", "service status":
		return serviceSubHelp(strings.TrimPrefix(k, "service "))
	case "agent-setup":
		return agentSetupHelp()
	case "agent-guide":
		return fmt.Sprintf("%[1]s agent-guide: print the guide for coding agents (Markdown).\n\nUsage: %[1]s agent-guide\n", c)
	case "mcp":
		return mcpHelp()
	case "version":
		return fmt.Sprintf("%[1]s version: print the version.\n\nUsage: %[1]s version\n", c)
	case "help":
		var b strings.Builder
		usage(&b)
		return b.String()
	}
	return ""
}

func backupSubHelp(sub string) string {
	c := brand.Command
	common := optDataDir() + optControlPort
	switch sub {
	case "status", "show":
		return fmt.Sprintf("%[1]s backup: where backups go, the last one, and how far back you can restore.\n\nUsage: %[1]s backup [--json]\n\n", c) + optJSON + common
	case "list":
		return fmt.Sprintf("%[1]s backup list: the full backups this computer keeps.\n\nUsage: %[1]s backup list [--json]\n\n", c) + optJSON + common
	case "now":
		return fmt.Sprintf("%[1]s backup now: take a full backup now; your database keeps running.\n\nUsage: %[1]s backup now [--wait]\n\n  --wait                wait until it is done\n", c) + common
	case "schedule":
		return fmt.Sprintf("%[1]s backup schedule: when full backups are taken and how long they are kept.\n\nUsage: %[1]s backup schedule [every=24h] [at=03:00] [keep=7d]\n\n", c) + common
	case "folder":
		return fmt.Sprintf("%[1]s backup folder: keep backups in a folder on every data computer (use another disk if\nyou can).\n\nUsage: %[1]s backup folder PATH [--encrypt]\n\n  --encrypt             encrypt them (keep the key: without it they cannot be read)\n", c) + common
	case "s3":
		return fmt.Sprintf("%[1]s backup s3: keep backups in S3-compatible cloud storage (AWS S3, Backblaze B2,\nCloudflare R2, MinIO). Always encrypted. The secret key is read from %[2]s or asked for.\n\nUsage: %[1]s backup s3 --endpoint URL --bucket NAME --access-key ID [--prefix P] [--region R]\n\n", c, s3SecretEnv) + common
	case "key":
		return fmt.Sprintf("%[1]s backup key: show the backup key. Keep a copy away from these computers.\n\nUsage: %[1]s backup key\n\n", c) + common
	case "on", "off":
		return fmt.Sprintf("%[1]s backup on | off: turn backups on or off.\n\nUsage: %[1]s backup on\n       %[1]s backup off\n\n", c) + common
	case "restore":
		return fmt.Sprintf(`%[1]s backup restore: restore a backup into a NEW folder. The running database is never
touched. Then start the restored copy as a new database with %[1]s up --data-dir FOLDER.

Usage: %[1]s backup restore --into FOLDER [--to TIME] [--from PLACE]

  --into FOLDER         a new or empty folder to restore into
  --to TIME             the moment: "2026-11-24 14:05" (this computer's time) or "15m ago"
                        (default: everything saved so far)
  --from PLACE          where the backups are when this computer is not set up: a folder, or
                        s3://BUCKET/PREFIX with --endpoint URL --access-key ID
  --pg-port N           PostgreSQL's port while restoring (default: a free one)
`, c) + optDataDir()
	case "check":
		return fmt.Sprintf(`%[1]s backup check: restore the newest backup into a temporary folder, read every
page to check nothing is damaged, and delete it again.

Usage: %[1]s backup check [--to TIME] [--from PLACE]

  --to TIME             check the backup for this moment instead of the newest
  --from PLACE          where the backups are when this computer is not set up
  --pg-port N           PostgreSQL's port while checking (default: a free one)
`, c) + optDataDir()
	}
	return ""
}

func serviceSubHelp(sub string) string {
	c := brand.Command
	switch sub {
	case "install":
		return fmt.Sprintf(`%[1]s service install: run CoyoteDB in the background, also after a restart of
the computer. Needs administrator rights (sudo, or an administrator PowerShell).
On macOS and Linux the data folder must be outside your home folder.

Usage: %[1]s service install [--data-dir DIR] [--no-start]

  --data-dir DIR        the data folder (default: the system folder for the service)
  --no-start            install only; it starts at the next restart, or with %[1]s service start
`, c)
	case "uninstall":
		return fmt.Sprintf("%[1]s service uninstall: remove the background service. The data stays unless --purge.\n\nUsage: %[1]s service uninstall [--purge]\n\n  --purge               also delete the data folder (the database!) and the service's user\n", c)
	case "start", "stop":
		return fmt.Sprintf("%[1]s service start | stop: start or stop the background service.\n\nUsage: %[1]s service start\n       %[1]s service stop\n", c)
	case "status":
		return fmt.Sprintf("%[1]s service status: whether the background service is installed and running.\n\nUsage: %[1]s service status [--json]\n\nExit code: 0 running, 3 installed but stopped, 4 not installed.\n", c)
	}
	return ""
}

// unexpected reports extra words after a command that takes none (or
// too many): one line and where the help is.
func unexpected(fs *flag.FlagSet, pos []string) bool {
	if len(pos) == 0 {
		return false
	}
	fmt.Fprintf(fs.Output(), "Unexpected %q after %s %s. See: %s %s --help\n", pos[0], brand.Command, fs.Name(), brand.Command, fs.Name())
	return true
}

// flagError prints a flag mistake in one line with a suggestion.
func flagError(fs *flag.FlagSet, err error) {
	w := fs.Output()
	cmd := brand.Command + " " + fs.Name()
	see := fmt.Sprintf("All options: %s --help", cmd)
	msg := err.Error()
	var names []string
	fs.VisitAll(func(f *flag.Flag) { names = append(names, f.Name) })
	slices.Sort(names)
	switch {
	case strings.HasPrefix(msg, "flag provided but not defined: "):
		name := strings.TrimLeft(strings.TrimPrefix(msg, "flag provided but not defined: "), "-")
		fmt.Fprintf(w, "Unknown option --%s for %s.", name, cmd)
		if s := closest(name, names); s != "" {
			fmt.Fprintf(w, " Did you mean --%s?", s)
		}
		fmt.Fprintf(w, " %s\n", see)
	case strings.HasPrefix(msg, "flag needs an argument: "):
		name := strings.TrimLeft(strings.TrimPrefix(msg, "flag needs an argument: "), "-")
		fmt.Fprintf(w, "--%s needs a value. %s\n", name, see)
	case strings.HasPrefix(msg, "invalid value ") || strings.HasPrefix(msg, "invalid boolean value "):
		// invalid value "x" for flag -ttl: parse error
		what := msg
		if i := strings.Index(msg, " for flag -"); i > 0 {
			name := msg[i+len(" for flag -"):]
			if j := strings.IndexByte(name, ':'); j > 0 {
				name = name[:j]
			}
			what = fmt.Sprintf("--%s %s is not a valid value", name, strings.TrimPrefix(msg[:i], "invalid value "))
		}
		fmt.Fprintf(w, "%s. %s\n", what, see)
	default:
		fmt.Fprintf(w, "%s. %s\n", upperFirst(msg), see)
	}
}

func nodeUsageText() string {
	return fmt.Sprintf(`%[1]s node set-address: record a computer's new address, so the others reach it
there. Each address is checked first from this computer: it must answer as
that computer of this database, or nothing changes. Run it on any of your
computers when %[1]s status shows address_gone, with the address it names:

  %[1]s node set-address node2 192.168.1.35:7481

Usage: %[1]s node set-address NAME HOST:PORT[,HOST:PORT...] [--local] [--force]

  --local               only tell this computer where NAME is: for when the computers cannot
                        agree because they all got new addresses. Run it on each computer,
                        for each other computer
  --force               record the address although it does not answer from here (that
                        computer is off, or only other computers can reach it)
`, brand.Command) + optJSON + optDataDir() + optControlPort
}

func agentSetupHelp() string { return agentSetupUsage() }

func mcpHelp() string { return mcpUsage() }

func migrateHelp() string {
	return fmt.Sprintf(`%[1]s migrate: copy an existing PostgreSQL database (12 or newer: Supabase, Neon,
RDS, Heroku, another server, a laptop) into %[2]s. The source is only read.
The copy is checked table by table against the source before it is switched
in; if anything goes wrong, nothing changes here and you can run it again.

It asks for the connection string (postgresql://user:password@host:5432/dbname),
or reads it from COYOTE_MIGRATE_SOURCE, so the password never shows in the
list of running programs.

Two ways, the same as the control panel's "Move a database in" page: "Copy
once (app paused)" is this command; "Keep in sync, switch when ready" is
--live, which keeps the copy in step with the source while your app runs,
until --cutover switches it in with only a short stop (the source needs
wal_level = logical). Only one move runs at a time.

In Docker, localhost is the container itself: for a database on your own
computer use host.docker.internal on Docker Desktop (Mac, Windows), or the
computer's own network address on Linux.

Usage: %[1]s migrate [options]
       %[1]s migrate --live | --status | --cutover | --cancel

  --dry-run             only check the source and this database and report; copy nothing
  --database NAME       the database that receives the copy (default %[3]s; made if missing)
  --replace             replace the contents of a database that is not empty (asks first)
  --yes                 answer the questions with yes (for scripts)
  --keep-going          switch the copy in even if some non-table parts (a policy, a trigger)
                        could not be made; they are listed
  --exclude-schema S    leave a schema out (may be repeated)
  --skip-extension E    leave an extension out (may be repeated)
  --jobs N              tables copied at the same time (default: up to 4)
  --work-dir DIR        folder for the temporary copy (default: the system's temporary folder)
  --live                start a live copy that follows the source until --cutover
  --status              show how the live copy is doing
  --cutover             finish the live copy and switch it in (stop your app's writes first)
  --cancel              stop and remove the live copy (this database is not touched)
`, brand.Command, brand.Product, pg.AppDatabase) + optDataDir() + optControlPort
}
