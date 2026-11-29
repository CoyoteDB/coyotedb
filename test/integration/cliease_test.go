//go:build integration

// The command line in plain words (D74, D76), with real agents and
// Postgres on localhost: a folder that was never set up, `up` twice, the
// first line and exit code of `status` in each state of two computers,
// and `remove` / `leave` asking before they act.
package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// statusLine is the first line of `status` and whether it exited 1 (Down).
func (n *cnode) statusLine() (line string, down bool, ok bool) {
	out, err := n.cli("status")
	if err != nil && !isExit(err, 1) {
		return "", false, false
	}
	line, _, _ = strings.Cut(out, "\n")
	return line, isExit(err, 1), true
}

// waitStatusLine waits until `status` starts with prefix, with exit code
// 1 exactly when down.
func (n *cnode) waitStatusLine(within time.Duration, prefix string, down bool) {
	n.t.Helper()
	var last string
	waitFor(n.t, within, n.name+": status starting "+prefix, func() bool {
		line, d, ok := n.statusLine()
		last = line
		return ok && strings.HasPrefix(line, prefix) && d == down
	})
	n.t.Logf("%s: %s", n.name, last)
}

func TestCLIEmptyFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nothing-here")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range [][]string{{"status"}, {"conninfo"}, {"invite"}, {"remove", "node-b", "--yes"}} {
		out, err := runCoyoteDB(append(cmd, "--data-dir", dir)...)
		if !isExit(err, 3) || !strings.Contains(out, "This folder has no database set up") || !strings.Contains(out, "coyote setup") ||
			strings.Contains(out, "coyote up") {
			t.Fatalf("%v on an empty folder: %v\n%s", cmd, err, out)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "cluster")); err == nil {
		t.Fatal("a command made a database in a folder that had none")
	}
}

func TestCLIStatusUpTwiceRemove(t *testing.T) {
	root := t.TempDir()
	a, b := newCNode(t, root, "node-a"), newCNode(t, root, "node-b")
	a.bootstrap()
	itemsOn(t, a.conn())
	a.waitStatusLine(30*time.Second, "All good: ", false)

	// `up` again on a running folder: said at once, exit 0, nothing started.
	start := time.Now()
	out, err := runCoyoteDB(a.args("up", "")...)
	if err != nil || !strings.Contains(out, "CoyoteDB is already running here (node-a, the main computer). Nothing to do.") {
		t.Fatalf("up twice: %v\n%s", err, out)
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Fatalf("up twice took %s", d)
	}
	if !a.isPrimary() {
		t.Fatal("node-a stopped being the main computer after a second `up`")
	}

	b.join(a)
	syncFull(t, a, b)
	a.waitStatusLine(60*time.Second, "All good: ", false)

	// remove without a yes and without a terminal: refused, nothing done.
	out, err = a.cli("remove", "node-b")
	if !isExit(err, 2) || !strings.Contains(out, "Nothing was done") || !strings.Contains(out, "coyote remove node-b --yes") {
		t.Fatalf("remove without --yes: %v\n%s", err, out)
	}
	out, err = b.cli("leave")
	if !isExit(err, 2) || !strings.Contains(out, "coyote leave --yes") {
		t.Fatalf("leave without --yes: %v\n%s", err, out)
	}
	out, err = a.cli("remove", "node-z", "--yes")
	if !isExit(err, 1) || !strings.Contains(out, `no computer called "node-z"`) || !strings.Contains(out, "node-a, node-b") {
		t.Fatalf("remove an unknown name: %v\n%s", err, out)
	}
	out, err = b.cli("remove", "node-a", "--yes")
	if !isExit(err, 1) || !strings.Contains(out, "coyote switch --to node-b") || strings.Contains(out, "coyote dev") {
		t.Fatalf("remove the main computer: %v\n%s", err, out)
	}
	if s := a.clusterStatus(); len(s.Nodes) != 2 {
		t.Fatalf("a refused remove changed the members: %+v", s.Nodes)
	}

	// The copy stops: writes wait, then run on one copy (two computers,
	// keep going, D17).
	b.killAgent()
	a.waitStatusLine(2*time.Minute, "Running on one copy: ", false)
	b.restart()
	syncFull(t, a, b)
	a.waitStatusLine(2*time.Minute, "All good: ", false)

	// The main computer stops: with two computers and no witness nobody
	// takes over, and the copy says Down (exit 1) with one next step.
	a.killAgent()
	b.waitStatusLine(90*time.Second, "Down: node-a, the main computer, is not responding.", true)
	out, _ = b.cli("status")
	if !strings.Contains(out, "Next: Start node-a again") {
		t.Fatalf("status while down:\n%s", out)
	}
	if js, err := b.cli("status", "--json"); err != nil || !strings.Contains(js, `"primary_name"`) {
		t.Fatalf("status --json while down must still exit 0: %v\n%s", err, js)
	}
	a.restart()
	waitFor(t, 90*time.Second, "node-a main again, node-b following", func() bool { return a.isPrimary() && b.isStreaming() })

	// With --yes it is removed.
	out = a.mustCLI("remove", "node-b", "--yes")
	if !strings.Contains(out, "Removed node-b") {
		t.Fatalf("remove --yes: %s", out)
	}
	select {
	case <-b.a.exited:
	case <-time.After(60 * time.Second):
		t.Fatalf("removed computer kept running:\n%s", b.a.out.String())
	}
	waitFor(t, 30*time.Second, "one computer left", func() bool { return len(a.clusterStatus().Nodes) == 1 })
	stopAll(a)
}
