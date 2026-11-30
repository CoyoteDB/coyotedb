//go:build integration

package integration

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	coyoteagent "coyotedb.com/coyote/internal/agent"
	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/control"
)

// Easy add (2026-11-29): one line to paste on the new computer, printed by
// `coyote invite` (and the control panel, same answer), that does
// everything. These tests take the printed text, parse the line exactly as
// a shell would run it (`echo CODE | coyote witness`: the program with
// the words after "coyote", the code on its standard input) and run it,
// so the printed line can never drift from what works. Only the options a
// test needs to run several computers on one machine (folder, name,
// ports) are added.

// inviteText runs `coyote invite` with extra (for example --witness) and
// returns its printed answer.
func (n *cnode) inviteText(extra ...string) string {
	n.t.Helper()
	return n.mustCLI(append([]string{"invite"}, extra...)...)
}

// lineAfter is the line printed right after the line that starts with
// header (the commands are indented under their heading).
func lineAfter(t *testing.T, out, header string) string {
	t.Helper()
	lines := strings.Split(out, "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, header) && i+1 < len(lines) {
			return strings.TrimSpace(lines[i+1])
		}
	}
	t.Fatalf("no %q in the invite output:\n%s", header, redact(out))
	return ""
}

// redact hides invite codes in output shown on failure.
func redact(s string) string {
	var b strings.Builder
	for _, f := range strings.SplitAfter(s, " ") {
		if strings.HasPrefix(strings.TrimSpace(f), "coyote-") && len(strings.TrimSpace(f)) > 40 {
			b.WriteString("<CODE> ")
			continue
		}
		b.WriteString(f)
	}
	return b.String()
}

// pasted is a printed one-paste line taken apart as the shell runs it.
type pasted struct {
	code string   // what echo writes into the pipe
	args []string // the coyote command's words after "coyote"
}

// parsePipe parses `echo CODE | [sudo ]coyote WORDS…`.
func parsePipe(t *testing.T, line string) pasted {
	t.Helper()
	left, right, ok := strings.Cut(line, " | ")
	if !ok || strings.Count(line, " | ") != 1 {
		t.Fatalf("not one pipe: %q", redact(line))
	}
	code, ok := strings.CutPrefix(left, "echo ")
	if !ok || strings.ContainsAny(code, " \"'$`") {
		t.Fatalf("the left side is not `echo CODE`: %q", redact(left))
	}
	words := strings.Fields(strings.TrimPrefix(right, "sudo "))
	if len(words) < 2 || words[0] != brand.Command {
		t.Fatalf("the right side is not `%s …`: %q", brand.Command, right)
	}
	return pasted{code: code, args: words[1:]}
}

// checkLines checks every printed line of an invite for role ("join" or
// "witness") and returns the one that needs no administrator rights,
// parsed. The service lines cannot run here (they install a system
// service); they are checked to be that same command behind the install.
func checkLines(t *testing.T, out, cmd string) pasted {
	t.Helper()
	window := lineAfter(t, out, "Mac, Windows or Linux, in that window only")
	p := parsePipe(t, window)
	if strings.Join(p.args, " ") != cmd {
		t.Fatalf("the window line runs %q, want %q", p.args, cmd)
	}
	if code := lineAfter(t, out, "The code alone"); code != p.code {
		t.Fatal("the line's code is not the code printed alone")
	}
	c := brand.Command
	pipe := "echo " + p.code + " | "
	if got, want := lineAfter(t, out, "Linux:"), "sudo "+c+" service install && "+pipe+"sudo "+c+" "+cmd; got != want {
		t.Fatalf("Linux line:\n got %q\nwant %q", redact(got), redact(want))
	}
	if strings.Contains(out, "service install;") {
		t.Fatalf("the Windows service line is offered (never run for real): %s", redact(out))
	}
	docker := lineAfter(t, out, "Linux with Docker")
	run, exe, ok := strings.Cut(docker, " setup; ")
	if !ok {
		t.Fatalf("Docker line is not `docker run … setup; echo … | docker exec …`: %q", redact(docker))
	}
	for _, want := range []string{"docker run -d ", "--restart unless-stopped", "--network host", ":/data ", brand.DockerImage} {
		if !strings.Contains(run+" ", want) {
			t.Fatalf("Docker line has no %q: %q", want, redact(docker))
		}
	}
	if strings.Contains(docker, "COYOTE_INVITE") || strings.Count(docker, p.code) != 1 {
		t.Fatalf("the Docker line must carry the code once, through the pipe only: %q", redact(docker))
	}
	left, right, _ := strings.Cut(exe, " | ")
	name := ""
	if f := strings.Fields(right); len(f) >= 4 && f[0] == "docker" && f[1] == "exec" && f[2] == "-i" {
		name, right = f[3], strings.Join(f[4:], " ")
	}
	if left != "echo "+p.code || right != brand.Command+" "+cmd || !strings.Contains(run, "--name "+name+" ") {
		t.Fatalf("the Docker line does not hand the code to its own container with `%s %s`: %q", brand.Command, cmd, redact(docker))
	}
	return p
}

// runPasted runs a parsed line on node n, as a long-running agent: the
// code on standard input, the line's words, then the test's own options.
func (n *cnode) runPasted(p pasted) *agent {
	n.t.Helper()
	args := append(append([]string(nil), p.args...), n.args(p.args[0], "")[1:]...)
	n.a = launchWith(n.t, p.code+"\n", n.env, args...)
	return n.a
}

func (n *cnode) statusText() string {
	n.t.Helper()
	out, _ := n.cli("status") // exit 1 only when Down; the words are what is checked
	return out
}

// waitStatus waits until `coyote status` on n says all of want.
func (n *cnode) waitStatus(within time.Duration, want ...string) string {
	n.t.Helper()
	deadline := time.Now().Add(within)
	for {
		out := n.statusText()
		ok := true
		for _, w := range want {
			ok = ok && strings.Contains(out, w)
		}
		if ok {
			return out
		}
		if time.Now().After(deadline) {
			n.t.Fatalf("status on %s does not say %q after %s:\n%s", n.name, want, within, out)
		}
		time.Sleep(500 * time.Millisecond) // polling interval
	}
}

// The whole path to "stays up by itself", each computer added with the
// one line the program printed, and what the program says at each step:
// one computer (add a second), two (the database waits; add a witness, 2
// minutes), two and a witness, and a third data computer (takes over by
// itself). No code is ever on a command line.
func TestEasyAddPathOnePaste(t *testing.T) {
	root := setupRoot(t)
	a, b, c := newCNode(t, root, "ea"), newCNode(t, root, "eb"), newCNode(t, root, "ec")
	w := newWitness(t, root, "ew")
	defer stopAll(c, w, b, a)

	a.bootstrap()
	a.waitStatus(time.Minute, "All good", "If ea stops, the database stops.", "Add a second computer: "+brand.Command+" invite")

	// A data computer: the line from `coyote invite`.
	out := a.inviteText()
	if !strings.Contains(out, "Invite code for a data computer") || !strings.Contains(out, "For a witness instead: "+brand.Command+" invite --witness") {
		t.Fatalf("data invite text:\n%s", redact(out))
	}
	p := checkLines(t, out, "join")
	b.runPasted(p)
	b.waitOut("Keep this window open", 3*time.Minute)
	b.waitOut("Following ", time.Minute)
	noInviteInArgv(t, b.a.cmd.Process.Pid, p.code)
	a.waitStatus(time.Minute, "All good", "If ea, the main computer, stops, the database waits until it is back.",
		"Add a witness (2 minutes) and the copy takes over by itself: "+brand.Command+" invite --witness")

	// A witness: the line from `coyote invite --witness`.
	out = a.inviteText("--witness")
	for _, want := range []string{"Invite code for a witness", "On the witness computer", "Where it can run: " + brand.Command + " help witness"} {
		if !strings.Contains(out, want) {
			t.Fatalf("witness invite text has no %q:\n%s", want, redact(out))
		}
	}
	p = checkLines(t, out, "witness")
	w.runPasted(p)
	w.waitOut("Keep this window open", 2*time.Minute)
	noInviteInArgv(t, w.a.cmd.Process.Pid, p.code)
	st := a.waitStatus(time.Minute, "All good", "and ew keeps watch. If one stops, the other takes over by itself.")
	if strings.Contains(st, "Next:") {
		t.Fatalf("2 + a witness still asks for something:\n%s", st)
	}

	// The same answer the control panel gets (POST /v1/invites, role witness).
	var r coyoteagent.DashInviteResponse
	a.cliJSON(&r, "invite", "--witness", "--json")
	if r.Paste == nil || r.Role != "witness" || r.Paste.Window != "echo "+r.Code+" | "+brand.Command+" witness" || r.Paste.DockerName != brand.Command+"-witness" {
		t.Fatalf("POST /v1/invites paste for a witness is not the line printed: %+v", r.Paste != nil)
	}

	// A third data computer, with the code from `coyote invite
	// --code-only` (for scripts such as docker/docker-compose.yml): only
	// the code and a newline, and that code joins.
	only := a.mustCLI("invite", "--code-only")
	code, ok := strings.CutSuffix(only, "\n")
	if !ok || !strings.HasPrefix(code, brand.Command+"-") || strings.ContainsAny(code, " \t\r\n") {
		t.Fatalf("invite --code-only printed more than the code and a newline:\n%s", redact(only))
	}
	c.runPasted(pasted{code: code, args: []string{"join"}})
	c.waitOut("Following ", 3*time.Minute)
	a.waitStatus(2*time.Minute, "All good", "If one stops, another takes over by itself.")
}

// `coyote join` / `coyote witness` with a code while `coyote setup` waits
// on the same folder (in Docker: the image's default, then `docker exec`):
// the code is handed to the waiting program, which joins; the command
// follows it and ends when it is done. A refused try (an address nobody
// can reach) leaves the page waiting and the code unused: the same line
// again, fixed, joins.
func TestEasyHandoverToSetupPage(t *testing.T) {
	root := setupRoot(t)
	a := newCNode(t, root, "ha")
	b := newPageNode(t, root, "hb")
	defer stopAll(b.cnode, a)
	a.bootstrap()
	b.start()

	p := checkLines(t, a.inviteText(), "join")
	closed := closedPort(t)
	out, err := runWithStdin(p.code+"\n", append(append([]string(nil), p.args...), "--data-dir", b.dir, "--name", b.name,
		"--advertise", "127.0.0.1:"+strconv.Itoa(closed))...)
	if err == nil || !strings.Contains(out, "could not reach this computer at 127.0.0.1:"+strconv.Itoa(closed)) ||
		!strings.Contains(out, "the invite code still works") {
		t.Fatalf("handover with an unreachable address: err %v:\n%s", err, redact(out))
	}
	if n := len(a.clusterStatus().Nodes); n != 1 {
		t.Fatalf("the refused computer was admitted: %d computers", n)
	}
	if _, err := os.Stat(filepath.Join(b.dir, "cluster", "identity.json")); err == nil {
		t.Fatal("the refused computer has a cluster identity")
	}

	// The same code again, the address now right (the page's own).
	out, err = runWithStdin(p.code+"\n", append(append([]string(nil), p.args...), "--data-dir", b.dir, "--name", b.name)...)
	if err != nil || !strings.Contains(out, "it joins the database now with this code") ||
		!strings.Contains(out, "Done: this computer is a data computer of your database") {
		t.Fatalf("handover: err %v:\n%s", err, redact(out))
	}
	b.waitOut("Following ", time.Minute)
	a.waitStatus(time.Minute, "All good", "Your data is saved on 2 computers")
}

// Mistakes on the new computer, with the one-paste line: a mistyped code,
// a used one, an expired one, a taken port and an address nobody can
// reach. Each is one plain sentence with the next step, and (except the
// used and expired ones) the code still works afterwards.
func TestEasyMistakes(t *testing.T) {
	root := setupRoot(t)
	a, b := newCNode(t, root, "ma"), newCNode(t, root, "mb")
	w := newWitness(t, root, "mw")
	defer stopAll(w, b, a)
	a.bootstrap()

	// Mistyped: one character changed in the middle of the code.
	p := checkLines(t, a.inviteText("--witness"), "witness")
	bad := []byte(p.code)
	i := len(bad) / 2
	bad[i] = map[bool]byte{true: 'b', false: 'a'}[bad[i] == 'a']
	out, err := runWithStdin(string(bad)+"\n", append(append([]string(nil), p.args...), w.args("witness", "")[1:]...)...)
	if err == nil || !strings.Contains(out, "That invite code is incomplete or has a typo.") {
		t.Fatalf("mistyped code: err %v:\n%s", err, redact(out))
	}

	// A taken port (the control port of the first computer): refused before
	// the code is used.
	taken := *w
	taken.ctl = a.ctl
	out, err = runWithStdin(p.code+"\n", append(append([]string(nil), p.args...), taken.args("witness", "")[1:]...)...)
	if err == nil || !strings.Contains(out, "Port "+strconv.Itoa(a.ctl)+", the local control port, is already in use") || !strings.Contains(out, "Nothing was changed.") {
		t.Fatalf("taken port: err %v:\n%s", err, redact(out))
	}

	// An address nobody can reach: refused by the database, code unused.
	adv := append(append([]string(nil), p.args...), w.args("witness", "")[1:]...)
	adv = append(adv, "--advertise", "127.0.0.1:"+strconv.Itoa(closedPort(t)))
	out, err = runWithStdin(p.code+"\n", adv...)
	if err == nil || !strings.Contains(out, "could not reach this computer at") || !strings.Contains(out, "run the same command again") {
		t.Fatalf("unreachable address: err %v:\n%s", err, redact(out))
	}

	// The same code now joins: none of the above used it up.
	w.runPasted(p)
	w.waitOut("Keep this window open", 2*time.Minute)

	// Used: the witness's code again, on another computer.
	out, err = runWithStdin(p.code+"\n", append(append([]string(nil), p.args...), b.args("witness", "")[1:]...)...)
	if err == nil || !strings.Contains(out, "That invite code was already used by another computer.") {
		t.Fatalf("used code: err %v:\n%s", err, redact(out))
	}

	// Expired: a code valid for 2 seconds.
	c, err := control.NewClient(a.dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	var r coyoteagent.DashInviteResponse
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := c.Do(ctx, "POST", "/invites", coyoteagent.DashInviteRequest{TTL: "2s"}, &r); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second) // let it expire
	pe := parsePipe(t, r.Paste.Window)
	out, err = runWithStdin(pe.code+"\n", append(append([]string(nil), pe.args...), b.args("join", "")[1:]...)...)
	if err == nil || !strings.Contains(out, "That invite code has expired.") {
		t.Fatalf("expired code: err %v:\n%s", err, redact(out))
	}
	if n := len(a.clusterStatus().Nodes); n != 2 {
		t.Fatalf("want 2 computers (ma, mw), got %d", n)
	}
}

// closedPort is a 127.0.0.1 port nothing listens on.
func closedPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return p
}

// runWithStdin runs a one-shot coyote command with stdin (the pipe of a
// pasted line) and returns its output.
func runWithStdin(stdin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, coyoteBin, args...)
	cmd.Env = append(os.Environ(), "COYOTE_PG_CACHE="+pgCache)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	return string(out), err
}
