//go:build docker

package docker

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestDockerSelfUpdatePGMinor: the update line across a PostgreSQL minor
// (D70 through D90). Three data computers on a build of this tree that
// carries the earlier pinned PostgreSQL (test/docker/older-pg-image.sh,
// COYOTE_UPD_PG_FROM, default upd-test/coyote:0.3.3-pg1860) are updated
// with the line to NEWER (the current PostgreSQL), with the writer and the
// commit probe running the whole time. Checks: every acknowledged write
// on every data computer, never two main computers, every computer on the
// new image and on the new PostgreSQL (SHOW server_version in each one's
// own PostgreSQL, and the records in status), no warning, no old
// container left aside.
//
//   - line: the plain order, then going back: the older image's line is
//     refused and changes nothing; a copy started by hand on the older
//     image (the by-hand steps with the old tag) must not copy the newer
//     main computer (it waits, saying to update it), and the newer line
//     on it brings it back.
//   - after_switch: the main computer is switched over by hand before its
//     line (what is left when the line is stopped right after its
//     switch-over): the old main computer then waits on the older
//     PostgreSQL, and the same line on it must finish.
func TestDockerSelfUpdatePGMinor(t *testing.T) {
	_, newerImg := updImages(t)
	from := olderPGImage(t)
	fromPG, toPG := imagePG(t, from), imagePG(t, newerImg)
	t.Logf("from %s (PostgreSQL %s) to %s (PostgreSQL %s)", from, fromPG, newerImg, toPG)
	if short(fromPG) == short(toPG) {
		t.Fatalf("both images carry PostgreSQL %s; the test needs two minors", short(toPG))
	}
	for _, variant := range []string{"line", "after_switch"} {
		t.Run(variant, func(t *testing.T) {
			r := newUpdRig(t, from, "n1", "n2", "n3")
			r.formUpd()
			r.pgMinorRoll(from, newerImg, short(fromPG), short(toPG), variant)
		})
	}
}

// TestDockerSelfUpdateGoBack: going back by hand after an update with the
// same PostgreSQL (COYOTE_UPD_FROM_BACK, default the published 0.3.2, to
// NEW): the older image's line is refused; a copy started by hand on the
// older image is watched; the newer line brings it forward; no
// acknowledged write lost, never two main computers.
func TestDockerSelfUpdateGoBack(t *testing.T) {
	newImg, _ := updImages(t)
	from := pulled(t, env("COYOTE_UPD_FROM_BACK", "coyotedb/coyote:0.3.2"))
	pg := short(imagePG(t, from))
	if to := short(imagePG(t, newImg)); to != pg {
		t.Fatalf("%s carries PostgreSQL %s and %s %s; this test is for the same PostgreSQL", from, pg, newImg, to)
	}
	r := newUpdRig(t, from, "n1", "n2", "n3")
	r.formUpd()
	r.pgMinorRoll(from, newImg, pg, pg, "go_back")
}

// short is "18.7" for "18.7.0" (what SHOW server_version and the records say).
func short(v string) string {
	if i := strings.LastIndexByte(v, '.'); strings.Count(v, ".") == 2 && i > 0 {
		return v[:i]
	}
	return v
}

// olderPGImage builds (or, with COYOTE_DOCKER_BUILD=0, finds) the start
// image: this tree with the earlier pinned PostgreSQL as its only build.
func olderPGImage(t *testing.T) string {
	t.Helper()
	img := env("COYOTE_UPD_PG_FROM", "upd-test/coyote:0.3.3-pg1860")
	if os.Getenv("COYOTE_DOCKER_BUILD") == "0" {
		dockerT(t, time.Minute, "image", "inspect", img)
		return img
	}
	src, _ := filepath.Abs(env("COYOTE_DOCKER_SRC", filepath.Join("..", "..")))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", filepath.Join(src, "test", "docker", "older-pg-image.sh"), "", img)
	cmd.Env = append(os.Environ(), "COYOTE_PG_IMAGE_VERSION="+tagOf(img))
	start := time.Now()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("older-pg-image.sh: %v\n%s", err, tail(string(out), 40))
	}
	t.Logf("built %s in %s", img, time.Since(start).Round(time.Second))
	return img
}

// serverVersion is SHOW server_version in n's own PostgreSQL.
func (r *rig) serverVersion(n node) string {
	r.t.Helper()
	var v string
	waitFor(r.t, n.name+"'s PostgreSQL answering", 2*time.Minute, func() error {
		out, err := r.admin(n, "SHOW server_version")
		if err != nil {
			return err
		}
		v = out
		return nil
	})
	full, _ := r.admin(n, "SELECT version()")
	r.t.Logf("%s: SHOW server_version = %s; version() = %s", n.name, v, full)
	return v
}

func (r *rig) pgMinorRoll(from, to, fromPG, toPG, variant string) {
	t := r.t
	for _, n := range r.data() {
		if v := r.serverVersion(n); v != fromPG {
			t.Fatalf("%s runs PostgreSQL %s before the update, want %s", n.name, v, fromPG)
		}
	}
	pr := startProbes(t, r, r.data())
	probesStopped := false
	defer func() {
		if !probesStopped {
			pr.halt()
		}
	}()
	wr := startWriter(t, r.appConfig())
	writerStopped := false
	defer func() {
		if !writerStopped {
			wr.halt()
		}
	}()
	moreWrites := func(what string, n int) {
		t.Helper()
		before := wr.okCount()
		waitFor(t, fmt.Sprintf("%d acknowledged writes %s", n, what), 3*time.Minute, func() error {
			if got := wr.okCount() - before; got < n {
				return fmt.Errorf("%d so far", got)
			}
			return nil
		})
	}
	line := func(img, name string, extra ...string) string {
		t.Helper()
		at := time.Now()
		out, code := r.updateLine(img, r.node(name), nil, extra...)
		if code == 2 && strings.Contains(out, "cannot see which version the other computers run") {
			// A main computer before 0.3.3 asks (TestDockerSelfUpdate checks the words).
			out, code = r.updateLine(img, r.node(name), nil, append(extra, "--yes")...)
		}
		if code != 0 {
			t.Fatalf("%s: the update line failed (exit %d)", name, code)
		}
		moreWrites("after "+name, 50)
		p, pat := longestPause(wr, at, time.Now())
		t.Logf("%s: line done in %s; longest pause of the writer meanwhile %s (at %s)", name, time.Since(at).Round(100*time.Millisecond), p.Round(10*time.Millisecond), pat.Format("15:04:05.000"))
		return out
	}
	recorded := func(from node, name, want string) {
		t.Helper()
		took := waitFor(t, name+" recorded on PostgreSQL "+want, 2*time.Minute, func() error {
			s, err := r.status(from)
			if err != nil {
				return err
			}
			for _, m := range s.Nodes {
				if m.Name == name && m.PostgreSQL != want {
					return fmt.Errorf("%s records %q", m.Name, m.PostgreSQL)
				}
			}
			return nil
		})
		t.Logf("%s recorded on PostgreSQL %s (%s)", name, want, took.Round(100*time.Millisecond))
	}

	moreWrites("before the update", 200)
	start := time.Now()
	// The copies first, in the order the lines say.
	out := line(to, "n2")
	if nx, _ := nextOf(t, out); nx != "n3" {
		t.Errorf("after n2 the line says next %q, want n3", nx)
	}
	recorded(r.node("n1"), "n2", toPG)
	out = line(to, "n3")
	if nx, _ := nextOf(t, out); nx != "n1" {
		t.Errorf("after n3 the line says next %q, want n1", nx)
	}
	recorded(r.node("n1"), "n3", toPG)

	if variant == "after_switch" {
		// What the line leaves when it is stopped right after its
		// switch-over: n1 is a copy on the older PostgreSQL and waits.
		at := time.Now()
		sw := dockerT(t, 8*time.Minute, "exec", r.node("n1").container(), "coyote", "switch", "--to", "n2")
		t.Logf("switch by hand: %s", strings.TrimSpace(sw))
		r.waitHealthy(r.node("n2"), "n2", []string{"n3"}, 5*time.Minute)
		var msg string
		waitFor(t, "n1 waiting for its update", 2*time.Minute, func() error {
			s, err := r.status(r.node("n2"))
			if err != nil {
				return err
			}
			for _, m := range s.Nodes {
				if m.Name == "n1" && m.Report != nil {
					if st, live := s.state("n1"); live || st != "waiting" {
						return fmt.Errorf("n1 is %q (streaming %v)", st, live)
					}
					msg = m.Report.Message
					return nil
				}
			}
			return fmt.Errorf("no report from n1")
		})
		t.Logf("n1 waits %s after the switch: %q", time.Since(at).Round(100*time.Millisecond), msg)
		moreWrites("after the switch", 100)
	}
	out = line(to, "n1")
	if variant == "line" && !strings.Contains(out, "First the main computer switches over to") {
		t.Errorf("n1: no switch-over said")
	}
	if !reDone.MatchString(out) {
		t.Errorf("after n1 the line does not say done")
	}
	newMain := r.healthyNow(5 * time.Minute)
	p, pat := longestPause(wr, start, time.Now())
	t.Logf("whole update %s → %s (PostgreSQL %s → %s): %s; longest pause of the writer %s (at %s); main computer now %s",
		tagOf(from), tagOf(to), fromPG, toPG, time.Since(start).Round(time.Second), p.Round(10*time.Millisecond), pat.Format("15:04:05.000"), newMain)
	r.allOn(to)
	r.noAside()

	if variant == "line" || variant == "go_back" {
		r.goBack(from, to, fromPG != toPG, newMain, moreWrites, line)
		newMain = r.healthyNow(5 * time.Minute)
	}

	waitFor(t, "no warnings on any data computer", 3*time.Minute, func() error {
		for _, n := range r.data() {
			s, err := r.status(n)
			if err != nil {
				return err
			}
			if len(s.Warnings) > 0 {
				return fmt.Errorf("%s: %q", n.name, s.Warnings)
			}
		}
		return nil
	})
	for _, n := range r.data() {
		recorded(r.node(newMain), n.name, toPG)
		if v := r.serverVersion(n); v != toPG {
			t.Errorf("%s runs PostgreSQL %s after the update, want %s", n.name, v, toPG)
		}
	}
	wr.halt()
	writerStopped = true
	r.checkRows(wr, r.node(newMain))
	pr.halt()
	probesStopped = true
	pr.verdict()
}

// goBack tries what a person might do to go back after the update, on a
// copy (never the main computer): the older image's line, then the
// by-hand steps with the older tag. Then the newer line brings it back.
func (r *rig) goBack(from, to string, newerPG bool, main string, moreWrites func(string, int), line func(string, string, ...string) string) {
	t := r.t
	var cp node
	for _, n := range r.data() {
		if n.name != main {
			cp = n
			break
		}
	}
	// 1. The older image's line: refused, nothing changed.
	before := r.containerState(cp)
	out, code := r.updateLine(from, cp, nil)
	switch {
	case !imageHasUpdate(t, from):
		// A release before 0.3.3 has no update line at all.
		if code == 0 || !strings.Contains(out, `Unknown command "update"`) {
			t.Errorf("%s: %s (no update line): exit %d, want it to say it does not know the command", cp.name, from, code)
		}
	case code != 1 || !strings.Contains(out, "Going back to an older version is never done"):
		t.Errorf("%s: the older image's line: exit %d, want 1 and the never-go-back words", cp.name, code)
	}
	if after := r.containerState(cp); after != before {
		t.Errorf("%s: the refused line changed the container: %+v → %+v", cp.name, before, after)
	}

	// 2. By hand with the older tag (docker/README.md "By hand", step 1,
	// with the old version's tag): the copy must not copy the newer main
	// computer.
	at := time.Now()
	dockerT(t, 3*time.Minute, "stop", cp.container())
	dockerT(t, time.Minute, "rm", cp.container())
	r.startWith(from, cp, "join", "")
	if !newerPG {
		r.goBackSamePG(from, to, cp, main, at, moreWrites, line)
		return
	}
	var msg string
	waitFor(t, cp.name+" (older PostgreSQL) waiting, not copying", 3*time.Minute, func() error {
		s, err := r.status(r.node(main))
		if err != nil {
			return err
		}
		for _, m := range s.Nodes {
			if m.Name == cp.name && m.Report != nil && m.Reachable {
				st, live := s.state(cp.name)
				if live || st == "standby" || st == "primary" {
					t.Fatalf("%s on the older release is %q (streaming %v): it must not copy the newer main computer", cp.name, st, live)
				}
				// It first waits to reach the others, then for its update.
				if st != "waiting" || !strings.Contains(m.Report.Message, "PostgreSQL") {
					return fmt.Errorf("%s is %q: %q", cp.name, st, m.Report.Message)
				}
				msg = m.Report.Message
				return nil
			}
		}
		return fmt.Errorf("no report from %s", cp.name)
	})
	t.Logf("%s started by hand on %s: waits after %s: %q", cp.name, from, time.Since(at).Round(100*time.Millisecond), msg)
	if !strings.Contains(msg, "until it is updated") {
		t.Errorf("%s does not say to update it: %q", cp.name, msg)
	}
	// It must stay that way: never following, the main computer the same.
	moreWrites("while "+cp.name+" runs the older version", 300)
	s, err := r.status(r.node(main))
	if err != nil {
		t.Fatal(err)
	}
	if st, live := s.state(cp.name); live || st == "primary" || s.Cluster.PrimaryName != main {
		t.Errorf("after the writes: %s is %q streaming %v, main %q (want %s)", cp.name, st, live, s.Cluster.PrimaryName, main)
	}
	if v, err := r.admin(cp, "SELECT 1"); err == nil {
		t.Errorf("%s's older PostgreSQL answers (%q); it should be stopped while it waits", cp.name, v)
	}

	// 3. Forward again: the newer line on it.
	out = line(to, cp.name)
	if !reDone.MatchString(out) {
		t.Errorf("%s: the newer line after going back does not say done", cp.name)
	}
	r.allOn(to)
	r.noAside()
}

// goBackSamePG: the copy cp was started by hand on the older release,
// which carries the same PostgreSQL. What it does is logged (it may
// follow, wait or stop); what must hold: it never becomes the main
// computer, the main computer stays, no acknowledged write is lost (the
// caller's row check), and the newer line brings it forward again.
func (r *rig) goBackSamePG(from, to string, cp node, main string, at time.Time, moreWrites func(string, int), line func(string, string, ...string) string) {
	t := r.t
	var what string
	waitFor(t, cp.name+" on the older release settled (following, waiting or stopped)", 3*time.Minute, func() error {
		st := strings.TrimSpace(dockerT(t, time.Minute, "inspect", "--format", "{{.State.Status}} {{.State.ExitCode}} {{.RestartCount}}", cp.container()))
		if !strings.HasPrefix(st, "running") {
			what = "container " + st
			return nil
		}
		s, err := r.status(r.node(main))
		if err != nil {
			return err
		}
		for _, m := range s.Nodes {
			if m.Name != cp.name || m.Report == nil || !m.Reachable {
				continue
			}
			state, live := s.state(cp.name)
			if state == "primary" {
				t.Fatalf("%s on the older release became the main computer", cp.name)
			}
			if (state == "standby" && live) || (state == "waiting" && !strings.HasPrefix(m.Report.Message, "Waiting to reach")) || state == "needs-attention" {
				what = fmt.Sprintf("%s (streaming %v): %q", state, live, m.Report.Message)
				return nil
			}
			return fmt.Errorf("%s: %q", state, m.Report.Message)
		}
		return fmt.Errorf("no report from %s", cp.name)
	})
	t.Logf("%s started by hand on %s (same PostgreSQL), %s later: %s", cp.name, from, time.Since(at).Round(100*time.Millisecond), what)
	if logs, err := docker(context.Background(), "logs", "--tail", "15", cp.container()); err == nil {
		t.Logf("%s log tail:\n%s", cp.name, indent(logs))
	}
	moreWrites("while "+cp.name+" runs the older version", 300)
	if s, err := r.status(r.node(main)); err != nil || s.Cluster.PrimaryName != main {
		t.Errorf("main computer after going back: %q %v, want %s", s.Cluster.PrimaryName, err, main)
	}
	out := line(to, cp.name)
	if !reDone.MatchString(out) {
		t.Errorf("%s: the newer line after going back does not say done", cp.name)
	}
	r.allOn(to)
	r.noAside()
}
