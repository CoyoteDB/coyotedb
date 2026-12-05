//go:build docker

package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"coyotedb.com/coyote/test/testports"
)

// The update line (D90): `docker run --rm -u 0 -v
// /var/run/docker.sock:/var/run/docker.sock IMAGE update`, run on each
// computer in the order it prints. Real images, real containers, real
// PostgreSQL; a writer the whole time (every acknowledged row must be on
// every data computer afterwards) and the commit probe (never two main
// computers). Everything is named upd-* and removed at the end.
//
//	COYOTE_UPD_NEW     the new image (default upd-test/coyote:0.3.3-upd),
//	                   built from the working tree unless COYOTE_DOCKER_BUILD=0
//	COYOTE_UPD_NEWER   a second build of the same tree with a higher version
//	                   (default upd-test/coyote:0.3.4-upd), for updates
//	                   between two versions that report versions
//	COYOTE_UPD_FROM    comma-separated releases TestDockerSelfUpdate starts
//	                   from (default the published 0.3.2, 0.3.1, 0.3.0, 0.2.0,
//	                   then NEW → NEWER)

const updPrefix = "upd-"

// updImages builds (or finds) the two test builds: NEW and NEWER.
func updImages(t *testing.T) (newImg, newerImg string) {
	t.Helper()
	newImg = env("COYOTE_UPD_NEW", "upd-test/coyote:0.3.3-upd")
	newerImg = env("COYOTE_UPD_NEWER", "upd-test/coyote:0.3.4-upd")
	buildImage(t, newImg, "COYOTE_VERSION="+tagOf(newImg), "COYOTE_IMAGE="+newImg)
	buildImage(t, newerImg, "COYOTE_VERSION="+tagOf(newerImg), "COYOTE_IMAGE="+newerImg)
	return newImg, newerImg
}

func tagOf(img string) string { return img[strings.LastIndexByte(img, ':')+1:] }

// pulled makes sure a published release is here.
func pulled(t *testing.T, img string) string {
	t.Helper()
	if _, err := docker(context.Background(), "image", "inspect", img); err != nil {
		dockerT(t, 20*time.Minute, "pull", img)
	}
	return img
}

// newUpdRig is a rig of the named computers ("w*" are witnesses), named
// upd-*. Leftovers of an interrupted run are removed first, everything at
// the end.
func newUpdRig(t *testing.T, img string, names ...string) *rig {
	t.Helper()
	r := &rig{t: t, img: img, bind: bindAddr(t)}
	for _, nm := range names {
		n := node{name: nm, witness: strings.HasPrefix(nm, "w"), pfx: updPrefix}
		var err error
		if n.clusterPort, err = testports.Free(); err != nil {
			t.Fatal(err)
		}
		if !n.witness {
			if n.clientPort, err = testports.Free(); err != nil {
				t.Fatal(err)
			}
		}
		r.nodes = append(r.nodes, n)
	}
	updCleanup(t, false)
	t.Cleanup(func() {
		if t.Failed() {
			r.dumpLogs()
		}
		if os.Getenv("COYOTE_DOCKER_KEEP") == "1" {
			return
		}
		updCleanup(t, true)
	})
	return r
}

// updAnon is, per test, the anonymous volumes of the upd-* containers it
// removed: an image's VOLUME given no -v (the app image's /data, a detached update
// helper's /data) gets a volume with no name, which docker rm without -v
// leaves behind and no name filter finds.
var (
	updAnonMu sync.Mutex
	updAnon   = map[*testing.T][]string{}
)

// rmUpd removes containers with their anonymous volumes (docker rm -f -v)
// and remembers those volumes, so updCleanup can check they are gone.
func rmUpd(ctx context.Context, t *testing.T, names ...string) {
	for _, n := range names {
		out, _ := docker(ctx, "inspect", "--format", `{{range .Mounts}}{{if eq .Type "volume"}}{{.Name}} {{end}}{{end}}`, n)
		for _, v := range strings.Fields(out) {
			if anonVolume(v) {
				updAnonMu.Lock()
				updAnon[t] = append(updAnon[t], v)
				updAnonMu.Unlock()
			}
		}
		_, _ = docker(ctx, "rm", "-f", "-v", n)
	}
}

// anonVolume: Docker names a volume made for an image's VOLUME with 64
// hex digits (and labels it com.docker.volume.anonymous).
func anonVolume(name string) bool {
	if len(name) != 64 {
		return false
	}
	for _, c := range name {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// updCleanup removes every upd-* container (with its anonymous volumes),
// volume and network (only this file's tests make them). With check, it
// also checks that none is left, the anonymous volumes included.
func updCleanup(t *testing.T, check bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	c, _ := docker(ctx, "ps", "-a", "--filter", "name=^"+updPrefix, "--format", "{{.Names}}")
	rmUpd(ctx, t, strings.Fields(c)...)
	updAnonMu.Lock()
	anon := updAnon[t]
	delete(updAnon, t)
	updAnonMu.Unlock()
	var anonLeft []string
	for _, a := range anon {
		if _, err := docker(ctx, "volume", "inspect", a); err == nil {
			anonLeft = append(anonLeft, a)
			_, _ = docker(ctx, "volume", "rm", "-f", a)
		}
	}
	v, _ := docker(ctx, "volume", "ls", "--filter", "name=^"+updPrefix, "--format", "{{.Name}}")
	for _, n := range strings.Fields(v) {
		_, _ = docker(ctx, "volume", "rm", "-f", n)
	}
	nw, _ := docker(ctx, "network", "ls", "--filter", "name=^"+updPrefix, "--format", "{{.Name}}")
	for _, n := range strings.Fields(nw) {
		_, _ = docker(ctx, "network", "rm", n)
	}
	if !check {
		return
	}
	c, _ = docker(ctx, "ps", "-a", "--filter", "name=^"+updPrefix, "--format", "{{.Names}}")
	v, _ = docker(ctx, "volume", "ls", "--filter", "name=^"+updPrefix, "--format", "{{.Name}}")
	nw, _ = docker(ctx, "network", "ls", "--filter", "name=^"+updPrefix, "--format", "{{.Name}}")
	if s := strings.TrimSpace(c + v + nw); s != "" || len(anonLeft) > 0 {
		t.Errorf("left behind after cleanup:\n%s\nanonymous volumes of this test's containers (removed now): %v", s, anonLeft)
	} else {
		t.Logf("cleanup: no %s* containers, volumes or networks left, and none of the %d anonymous volumes of this test's containers", updPrefix, len(anon))
	}
}

// formUpd makes the database: the first data computer up, then each other
// one joins with its own invite (data computers first).
func (r *rig) formUpd() {
	t := r.t
	t.Helper()
	first := r.nodes[0]
	r.start(first, "up", "")
	r.waitHealthy(first, first.name, nil, 5*time.Minute)
	var copies []string
	for _, n := range r.nodes[1:] {
		if n.witness {
			continue
		}
		r.start(n, "join", r.invite(first))
		copies = append(copies, n.name)
		r.waitHealthy(first, first.name, copies, 10*time.Minute)
	}
	for _, n := range r.nodes[1:] {
		if !n.witness {
			continue
		}
		r.start(n, "witness", r.invite(first))
		waitFor(t, n.name+" in the database", 5*time.Minute, func() error {
			s, err := r.status(first)
			if err != nil {
				return err
			}
			if st, _ := s.state(n.name); st != "witness" {
				return fmt.Errorf("%s is %q", n.name, st)
			}
			return nil
		})
	}
	r.waitHealthy(first, first.name, copies, 5*time.Minute)
	// The app database is made a moment after the main computer starts;
	// with only one computer, waitHealthy can return before it exists.
	waitFor(t, "the app database", 2*time.Minute, func() error {
		_, err := r.admin(first, "SELECT 1") // admin connects to the app database
		return err
	})
	t.Logf("formed: %d computers on %s", len(r.nodes), r.img)
}

// updateLine runs the update line on computer n: exactly the line people
// paste, plus --name (this engine has other CoyoteDB containers) and any
// extra arguments. The helper container is named upd-helper-NAME.
func (r *rig) updateLine(img string, n node, env []string, extra ...string) (string, int) {
	r.t.Helper()
	args := []string{"run", "--rm", "--name", updPrefix + "helper-" + n.name, "-u", "0", "-v", "/var/run/docker.sock:/var/run/docker.sock"}
	for _, e := range env {
		args = append(args, "-e", e)
	}
	args = append(args, img, "update", "--name", n.container())
	args = append(args, extra...)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Minute)
	defer cancel()
	start := time.Now()
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		r.t.Fatalf("docker run %s update: %v\n%s", img, err, out)
	}
	r.t.Logf("update line on %s (%s%s) → exit %d after %s:\n%s", n.name, img, strings.Join(append([]string{""}, extra...), " "), code, time.Since(start).Round(100*time.Millisecond), indent(string(out)))
	return string(out), code
}

func indent(s string) string {
	return "    | " + strings.ReplaceAll(strings.TrimRight(s, "\n"), "\n", "\n    | ")
}

var (
	reNext = regexp.MustCompile(`(?m)^Next: run the same line on (\S+):`)
	reLast = regexp.MustCompile(`(?m)^Last, the main computer (\S+)\.`)
	reDone = regexp.MustCompile(`(?m)^Every computer is on (\S+)\. Done\.$`)
)

// nextOf reads which computer the line says is next ("" when done), and
// whether it says to add --yes there.
func nextOf(t *testing.T, out string) (name string, yes bool) {
	t.Helper()
	if m := reNext.FindStringSubmatch(out); m != nil {
		return m[1], false
	}
	if m := reLast.FindStringSubmatch(out); m != nil {
		return m[1], strings.Contains(out, " update --yes") || strings.Contains(out, "--yes\n")
	}
	if reDone.MatchString(out) {
		return "", false
	}
	t.Fatalf("the update line did not say what is next:\n%s", out)
	return "", false
}

// containerState is what must not change when the line refuses.
type containerState struct{ ID, Image, Started string }

func (r *rig) containerState(n node) containerState {
	out := strings.Fields(dockerT(r.t, time.Minute, "inspect", "--format", "{{.Id}} {{.Config.Image}} {{.State.StartedAt}}", n.container()))
	if len(out) != 3 {
		r.t.Fatalf("%s: inspect %v", n.name, out)
	}
	return containerState{out[0], out[1], out[2]}
}

// noAside checks no old container is left aside and no helper lingers.
func (r *rig) noAside() {
	r.t.Helper()
	out := strings.TrimSpace(dockerT(r.t, time.Minute, "ps", "-a", "--filter", "name=-before-update", "--filter", "name=^"+updPrefix, "--format", "{{.Names}}"))
	var mine []string
	for _, n := range strings.Fields(out) {
		if strings.HasPrefix(n, updPrefix) && strings.HasSuffix(n, "-before-update") {
			mine = append(mine, n)
		}
	}
	if len(mine) > 0 {
		r.t.Errorf("old containers left aside: %v", mine)
	}
}

// allOn checks every computer's container runs img and reports version v.
func (r *rig) allOn(img string) {
	r.t.Helper()
	want := tagOf(img)
	for _, n := range r.nodes {
		got := strings.TrimSpace(dockerT(r.t, time.Minute, "inspect", "--format", "{{.Config.Image}}", n.container()))
		v := strings.TrimSpace(dockerT(r.t, time.Minute, "exec", n.container(), "coyote", "version"))
		if got != img || !strings.Contains(v, " "+want+" ") {
			r.t.Errorf("%s runs %s (%q), want %s", n.name, got, v, img)
		}
	}
}

// longestPause is the longest time between two acknowledged writes (by
// when they were sent) within [from, to].
func longestPause(wr *writer, from, to time.Time) (time.Duration, time.Time) {
	wr.mu.Lock()
	var ts []time.Time
	for _, at := range wr.ok {
		if !at.Before(from) && !at.After(to) {
			ts = append(ts, at)
		}
	}
	wr.mu.Unlock()
	sort.Slice(ts, func(i, j int) bool { return ts[i].Before(ts[j]) })
	var best time.Duration
	var at time.Time
	for i := 1; i < len(ts); i++ {
		if d := ts[i].Sub(ts[i-1]); d > best {
			best, at = d, ts[i-1]
		}
	}
	return best, at
}

// mainOf is the main computer as n sees it.
func (r *rig) mainOf(n node) string {
	s, err := r.status(n)
	if err != nil {
		r.t.Fatalf("%s: status: %v", n.name, err)
	}
	return s.Cluster.PrimaryName
}

// healthyNow waits until the database is healthy seen from any running
// data computer: a main computer, every other data computer a following
// copy in the sync set, every computer reachable. It returns the main.
func (r *rig) healthyNow(d time.Duration) string {
	r.t.Helper()
	var main string
	waitFor(r.t, "the database healthy", d, func() error {
		s, err := r.status(r.data()[0])
		if err != nil {
			return err
		}
		main = s.Cluster.PrimaryName
		if main == "" {
			return fmt.Errorf("no main computer")
		}
		for _, m := range s.Nodes {
			if !m.Reachable {
				return fmt.Errorf("%s not reachable", m.Name)
			}
			if m.Role == "data" && m.Name != main {
				if st, live := s.state(m.Name); st != "standby" || !live || !slices.Contains(s.Cluster.SyncSet, m.Name) {
					return fmt.Errorf("%s is %q live=%v sync=%v", m.Name, st, live, s.Cluster.SyncSet)
				}
			}
		}
		return nil
	})
	return main
}

// rollAll runs the line on every computer in the order it prints, starting
// with first, until it says every computer is on img. On a main computer
// it first runs the plain line; when that asks for --yes (an earlier
// version cannot see the others'), it checks nothing changed and runs it
// with --yes. It returns how many times the line ran.
func (r *rig) rollAll(img, first string) int {
	t := r.t
	t.Helper()
	next, runs := first, 0
	for next != "" {
		n := r.node(next)
		if runs++; runs > 2*len(r.nodes)+2 {
			t.Fatalf("the line ran %d times and is not done", runs)
		}
		before := r.containerState(n)
		out, code := r.updateLine(img, n, nil)
		if code == 2 && strings.Contains(out, "--yes") {
			if after := r.containerState(n); after != before {
				t.Errorf("%s: the line asked for --yes but changed the container: %+v → %+v", n.name, before, after)
			}
			if !strings.Contains(out, "Nothing was changed") {
				t.Errorf("%s: asked for --yes without saying nothing was changed", n.name)
			}
			out, code = r.updateLine(img, n, nil, "--yes")
		}
		if code != 0 {
			t.Fatalf("%s: the update line failed (exit %d)", n.name, code)
		}
		var yes bool
		next, yes = nextOf(t, out)
		_ = yes
	}
	return runs
}

// ---- A: three data computers, from each published release ----

func TestDockerSelfUpdate(t *testing.T) {
	newImg, newerImg := updImages(t)
	type pair struct{ from, to string }
	var pairs []pair
	for _, f := range strings.Split(env("COYOTE_UPD_FROM", "coyotedb/coyote:0.3.2,coyotedb/coyote:0.3.1,coyotedb/coyote:0.3.0,coyotedb/coyote:0.2.0,NEW"), ",") {
		if f == "NEW" {
			pairs = append(pairs, pair{newImg, newerImg})
		} else {
			pairs = append(pairs, pair{pulled(t, f), newImg})
		}
	}
	for _, p := range pairs {
		t.Run(tagOf(p.from)+"_to_"+tagOf(p.to), func(t *testing.T) {
			r := newUpdRig(t, p.from, "n1", "n2", "n3")
			r.formUpd()
			r.selfUpdateRoll(p.from, p.to, []string{"n2", "n3", "n1"})
		})
	}
}

// selfUpdateRoll updates a formed database with writes and probes running,
// checking each line's words; order is the computers in the order the
// lines say, starting with a copy.
func (r *rig) selfUpdateRoll(from, to string, order []string) {
	t := r.t
	cfg := r.appConfig()
	pr := startProbes(t, r, r.data())
	probesStopped := false
	defer func() {
		if !probesStopped {
			pr.halt()
		}
	}()
	wr := startWriter(t, cfg)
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
	moreWrites("before the update", 200)
	oldCanSee := imageHasUpdate(t, from)
	start := time.Now()
	main := order[len(order)-1]
	for i, name := range order {
		n := r.node(name)
		at := time.Now()
		before := r.containerState(n)
		out, code := r.updateLine(to, n, nil)
		if name == main && !oldCanSee {
			// The main computer on a release before 0.3.3 cannot see the
			// others' versions: it asks, changes nothing, then --yes.
			if code != 2 || !strings.Contains(out, "cannot see which version the other computers run") || !strings.Contains(out, "Nothing was changed") {
				t.Fatalf("%s: plain line on the old main computer: exit %d, want 2 and the --yes question", name, code)
			}
			if after := r.containerState(n); after != before {
				t.Errorf("%s: changed while asking: %+v → %+v", name, before, after)
			}
			out, code = r.updateLine(to, n, nil, "--yes")
		}
		if code != 0 {
			t.Fatalf("%s: the update line failed (exit %d)", name, code)
		}
		if name == main {
			if !strings.Contains(out, "First the main computer switches over to") {
				t.Errorf("%s: no switch-over said", name)
			}
		}
		nx, yes := nextOf(t, out)
		switch {
		case i+1 < len(order):
			if nx != order[i+1] {
				t.Errorf("after %s the line says next %q, want %q", name, nx, order[i+1])
			}
			if wantYes := order[i+1] == main && !oldCanSee; yes != wantYes {
				t.Errorf("after %s: --yes for the main computer said %v, want %v", name, yes, wantYes)
			}
		case nx != "":
			t.Errorf("after the last computer the line says next %q, want done", nx)
		}
		took := time.Since(at)
		moreWrites("after "+name, 50) // so the window ends after writes went on again
		p, pat := longestPause(wr, at, time.Now())
		t.Logf("%s updated in %s; longest pause of the writer meanwhile %s (at %s)", name, took.Round(100*time.Millisecond), p.Round(10*time.Millisecond), pat.Format("15:04:05.000"))
	}
	p, pat := longestPause(wr, start, time.Now())
	t.Logf("whole update %s → %s: %s; longest pause of the writer %s (at %s)", tagOf(from), tagOf(to), time.Since(start).Round(time.Second), p.Round(10*time.Millisecond), pat.Format("15:04:05.000"))
	newMain := r.healthyNow(5 * time.Minute)
	r.allOn(to)
	r.noAside()
	wr.halt()
	writerStopped = true
	r.checkRows(wr, r.node(newMain))
	pr.halt()
	probesStopped = true
	pr.verdict()
}

// imageHasUpdate: the image's coyote reports versions (has `update`).
func imageHasUpdate(t *testing.T, img string) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	out, _ := docker(ctx, "run", "--rm", "--entrypoint", "coyote", img, "update", "--help")
	return strings.HasPrefix(out, "coyote update:")
}

// ---- B: two data computers and a witness ----

func TestDockerSelfUpdateWitness(t *testing.T) {
	newImg, _ := updImages(t)
	from := pulled(t, env("COYOTE_UPD_FROM_B", "coyotedb/coyote:0.3.2"))
	r := newUpdRig(t, from, "n1", "n2", "w")
	r.formUpd()
	r.selfUpdateRoll(from, newImg, []string{"n2", "w", "n1"})
}

// TestDockerSelfUpdateThreeWitness: three data computers and a witness,
// the shape most people run with a witness: copies, the witness, then the
// main computer.
func TestDockerSelfUpdateThreeWitness(t *testing.T) {
	newImg, _ := updImages(t)
	from := pulled(t, env("COYOTE_UPD_FROM_B", "coyotedb/coyote:0.3.2"))
	r := newUpdRig(t, from, "n1", "n2", "n3", "w")
	r.formUpd()
	r.selfUpdateRoll(from, newImg, []string{"n2", "n3", "w", "n1"})
}

// ---- C: one computer ----

func TestDockerSelfUpdateOne(t *testing.T) {
	newImg, _ := updImages(t)
	from := pulled(t, env("COYOTE_UPD_FROM_C", "coyotedb/coyote:0.3.2"))
	r := newUpdRig(t, from, "n1")
	r.formUpd()
	r.selfUpdateRollOne(newImg)
}

func (r *rig) selfUpdateRollOne(to string) {
	t := r.t
	n1 := r.node("n1")
	cfg := r.appConfig()
	wr := startWriter(t, cfg)
	stopped := false
	defer func() {
		if !stopped {
			wr.halt()
		}
	}()
	waitFor(t, "100 writes", 3*time.Minute, func() error {
		if n := wr.okCount(); n < 100 {
			return fmt.Errorf("%d", n)
		}
		return nil
	})
	before := r.containerState(n1)
	out, code := r.updateLine(to, n1, nil)
	if code != 2 || !strings.Contains(out, "the database is down while it restarts") || !strings.Contains(out, "update --name "+n1.container()+" --yes") {
		t.Fatalf("one computer, plain line: exit %d, want 2 with the --yes line", code)
	}
	if after := r.containerState(n1); after != before {
		t.Errorf("changed while asking: %+v → %+v", before, after)
	}
	at := time.Now()
	out, code = r.updateLine(to, n1, nil, "--yes")
	if code != 0 || !reDone.MatchString(out) {
		t.Fatalf("one computer with --yes: exit %d", code)
	}
	at2 := time.Now()
	after := wr.okCount()
	waitFor(t, "100 writes after the line", 3*time.Minute, func() error {
		if n := wr.okCount() - after; n < 100 {
			return fmt.Errorf("%d", n)
		}
		return nil
	})
	p, pat := longestPause(wr, at.Add(-time.Second), time.Now())
	t.Logf("one computer updated in %s; the database was down (longest pause of the writer) %s at %s", at2.Sub(at).Round(100*time.Millisecond), p.Round(10*time.Millisecond), pat.Format("15:04:05.000"))
	r.allOn(to)
	r.noAside()
	wr.halt()
	stopped = true
	r.checkRows(wr, n1)
}

// ---- D, E: refusals; and NEW → NEWER with a witness ----

func TestDockerSelfUpdateRefuses(t *testing.T) {
	newImg, newerImg := updImages(t)
	r := newUpdRig(t, newImg, "n1", "n2", "n3", "w")
	r.formUpd()
	n1, n2, n3 := r.node("n1"), r.node("n2"), r.node("n3")
	cfg := r.appConfig()
	wr := startWriter(t, cfg)
	stopped := false
	defer func() {
		if !stopped {
			wr.halt()
		}
	}()
	waitFor(t, "200 writes", 3*time.Minute, func() error {
		if n := wr.okCount(); n < 200 {
			return fmt.Errorf("%d", n)
		}
		return nil
	})

	// Without --name: only CoyoteDB computers are listed, never a one-shot
	// job on a computer's data volume (the try-it's invites helper, here
	// an exited `coyote invite`), and the example names one listed.
	r.noNameLine(newerImg, n1)

	// D. The line on the main computer first: refused, nothing stopped.
	before := r.containerState(n1)
	at := time.Now()
	out, code := r.updateLine(newerImg, n1, nil)
	if code != 1 || !strings.Contains(out, "Update the other computers first: run this same line on n2, n3, w") || !strings.Contains(out, "Nothing was changed") {
		t.Errorf("main computer first: exit %d, want 1 and \"update the other computers first\"", code)
	}
	if after := r.containerState(n1); after != before {
		t.Errorf("main computer changed while refusing: %+v → %+v", before, after)
	}
	time.Sleep(2 * time.Second) // let the writer go on past the refusal: the window measured below
	p, _ := longestPause(wr, at.Add(-2*time.Second), time.Now())
	pBefore, _ := longestPause(wr, at.Add(-60*time.Second), at.Add(-2*time.Second))
	t.Logf("D: longest pause of the writer around the refusal %s (in the minute before: %s)", p.Round(time.Millisecond), pBefore.Round(time.Millisecond))
	if p > time.Second && p > 3*pBefore {
		t.Errorf("the writer paused %s around a refused line (normal: %s)", p, pBefore)
	}
	if m := r.mainOf(n2); m != "n1" {
		t.Errorf("main computer is %s after the refusal, want n1", m)
	}

	// Already on this version: nothing to do.
	out, code = r.updateLine(newImg, n2, nil)
	if code != 0 || !strings.Contains(out, "already runs "+tagOf(newImg)+". Nothing to do here.") {
		t.Errorf("same version: exit %d", code)
	}

	// E. A copy stopped: refused on another copy, naming it.
	dockerT(t, 3*time.Minute, "stop", n3.container())
	before = r.containerState(n2)
	out, code = r.updateLine(newerImg, n2, nil)
	if code != 1 || !strings.Contains(out, "n3 is not answering") || !strings.Contains(out, "Nothing was changed") {
		t.Errorf("a copy stopped: exit %d, want 1 naming n3", code)
	}
	if after := r.containerState(n2); after != before {
		t.Errorf("n2 changed while refusing: %+v → %+v", before, after)
	}
	dockerT(t, time.Minute, "start", n3.container())
	r.healthyNow(5 * time.Minute)

	// NEW → NEWER with a witness, in the order the lines say; then a
	// downgrade is refused.
	runs := r.rollAll(newerImg, "n2")
	t.Logf("NEW → NEWER (main computer sees versions): %d lines", runs)
	out, code = r.updateLine(newImg, n2, nil)
	if code != 1 || !strings.Contains(out, "Going back to an older version is never done") {
		t.Errorf("downgrade: exit %d, want 1", code)
	}
	main := r.healthyNow(5 * time.Minute)
	r.allOn(newerImg)
	r.noAside()
	wr.halt()
	stopped = true
	r.checkRows(wr, r.node(main))
}

// noNameLine runs a one-shot `coyote invite` on n's data volume (it exits),
// then the update line without --name, and checks what it lists. Other
// CoyoteDB containers on this engine may be listed too; the ones of this
// test must be, the helper must not, and the example must be a listed,
// running one.
func (r *rig) noNameLine(img string, n node) {
	t := r.t
	t.Helper()
	helper := updPrefix + "invites-1"
	dockerT(t, 2*time.Minute, "run", "--name", helper, "--network", "container:"+n.container(), "-v", n.volume()+":/data",
		"--entrypoint", "/bin/sh", r.img, "-c", "coyote invite --ttl 1h --code-only > /dev/null")
	if st := strings.TrimSpace(dockerT(t, time.Minute, "inspect", "--format", "{{.State.Status}}", helper)); st != "exited" {
		t.Fatalf("the one-shot helper is %s, want exited", st)
	}
	args := []string{"run", "--rm", "--name", updPrefix + "helper-noname", "-u", "0", "-v", "/var/run/docker.sock:/var/run/docker.sock", img, "update"}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	b, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	out := string(b)
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 2 {
		t.Fatalf("update line without --name: %v, want exit 2:\n%s", err, indent(out))
	}
	t.Logf("update line without --name → exit 2:\n%s", indent(out))
	listed := map[string]string{} // name → state
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) >= 3 && strings.HasPrefix(line, "  ") && strings.HasPrefix(f[1], "(") {
			listed[f[0]] = strings.TrimSuffix(f[len(f)-1], ")")
		}
	}
	for _, m := range r.nodes {
		if listed[m.container()] == "" {
			t.Errorf("%s is not listed", m.container())
		}
	}
	if _, ok := listed[helper]; ok {
		t.Errorf("the exited one-shot helper %s is listed", helper)
	}
	i := strings.LastIndex(out, "--name ")
	if i < 0 {
		t.Fatalf("no example line")
	}
	ex := strings.Fields(out[i+len("--name "):])[0]
	if listed[ex] != "running" {
		t.Errorf("the example names %q (%q), want a listed, running container", ex, listed[ex])
	}
	dockerT(t, time.Minute, "rm", "-v", helper)
}

// ---- F: failures ----

// runDetached starts the update line on n in the background (not --rm, so
// its output can be read after it ends).
func (r *rig) runDetached(img string, n node, env []string, extra ...string) string {
	r.t.Helper()
	name := updPrefix + "helper-" + n.name
	rmUpd(context.Background(), r.t, name)
	args := []string{"run", "-d", "--name", name, "-u", "0", "-v", "/var/run/docker.sock:/var/run/docker.sock"}
	for _, e := range env {
		args = append(args, "-e", e)
	}
	args = append(args, img, "update", "--name", n.container())
	args = append(args, extra...)
	dockerT(r.t, time.Minute, args...)
	return name
}

func (r *rig) waitLog(container, text string, d time.Duration) {
	r.t.Helper()
	waitFor(r.t, fmt.Sprintf("%q in %s's output", text, container), d, func() error {
		out, _ := docker(context.Background(), "logs", container)
		if strings.Contains(out, text) {
			return nil
		}
		// A helper that ended without it never will: fail now, with its output.
		if st, _ := docker(context.Background(), "inspect", "--format", "{{.State.Status}} {{.State.ExitCode}}", container); strings.HasPrefix(st, "exited") {
			r.t.Fatalf("%s ended (%s) without %q:\n%s", container, strings.TrimSpace(st), text, indent(out))
		}
		return fmt.Errorf("not yet")
	})
}

func (r *rig) killHelper(name string) string {
	r.t.Helper()
	out, _ := docker(context.Background(), "logs", name)
	dockerT(r.t, time.Minute, "kill", name)
	rmUpd(context.Background(), r.t, name)
	r.t.Logf("killed %s; its output:\n%s", name, indent(out))
	return out
}

func TestDockerSelfUpdateFaults(t *testing.T) {
	newImg, newerImg := updImages(t)
	from := pulled(t, env("COYOTE_UPD_FROM_F", "coyotedb/coyote:0.3.2"))
	r := newUpdRig(t, from, "n1", "n2", "n3", "w")
	r.formUpd()
	n1, n2, n3, w := r.node("n1"), r.node("n2"), r.node("n3"), r.node("w")
	cfg := r.appConfig()
	pr := startProbes(t, r, r.data())
	probesStopped := false
	defer func() {
		if !probesStopped {
			pr.halt()
		}
	}()
	wr := startWriter(t, cfg)
	writerStopped := false
	defer func() {
		if !writerStopped {
			wr.halt()
		}
	}()
	waitFor(t, "200 writes", 3*time.Minute, func() error {
		if n := wr.okCount(); n < 200 {
			return fmt.Errorf("%d", n)
		}
		return nil
	})
	start := time.Now()

	// F2: the line killed after each step, then run again.
	for _, c := range []struct {
		n     node
		stage string
		extra []string
	}{{n2, "renamed", nil}, {n3, "created", nil}, {w, "stopped", nil}, {n1, "started", []string{"--yes"}}} {
		h := r.runDetached(newImg, c.n, []string{"COYOTE_TEST_UPDATE_STOP_AT=" + c.stage}, c.extra...)
		r.waitLog(h, "(test: stopping here, after \""+c.stage+"\")", 15*time.Minute)
		r.killHelper(h)
		ps := dockerT(t, time.Minute, "ps", "-a", "--filter", "name=^"+c.n.container(), "--format", "{{.Names}} {{.Image}} {{.State}}")
		t.Logf("F2 %s killed after %q; containers now:\n%s", c.n.name, c.stage, indent(ps))
		out, code := r.updateLine(newImg, c.n, nil, c.extra...)
		if code != 0 || !strings.Contains(out, "An earlier update of "+c.n.container()+" stopped halfway") {
			t.Fatalf("F2 %s after %q: run again: exit %d", c.n.name, c.stage, code)
		}
		r.noAside()
		if c.n.name != "w" {
			r.healthyNow(5 * time.Minute)
		}
	}
	r.allOn(newImg)
	r.healthyNow(5 * time.Minute)

	// F3: a new image that cannot start: the old container is back.
	broken := "upd-test/coyote:broken"
	buildFrom(t, newerImg, broken, `ENTRYPOINT ["/nonexistent"]`)
	main := r.mainOf(n1)
	victim := n3
	if main == "n3" {
		victim = n2
	}
	before := r.containerState(victim)
	out, code := r.updateLineEntry(broken, victim)
	if code != 1 || !strings.Contains(out, "The new version never started, so nothing ran on the data") || !strings.Contains(out, "is back on the old version as it was") {
		t.Errorf("F3 broken image: exit %d", code)
	}
	after := r.containerState(victim)
	if after.ID != before.ID || after.Image != before.Image {
		t.Errorf("F3: the old container is not back: %+v → %+v", before, after)
	}
	r.noAside()
	r.healthyNow(5 * time.Minute)

	// F3b: a new image that starts and stops at once: never back to the
	// old one; the line of a working image then finishes.
	exits := "upd-test/coyote:exits"
	buildFrom(t, newerImg, exits, `ENTRYPOINT ["/bin/false"]`)
	out, code = r.updateLineEntry(exits, victim)
	if code != 1 || !strings.Contains(out, "Going back to the older version on data a newer one ran on is never done") || !strings.Contains(out, "kept as "+victim.container()+"-before-update") {
		t.Errorf("F3b exits at once: exit %d", code)
	}
	if st := strings.TrimSpace(dockerT(t, time.Minute, "inspect", "--format", "{{.State.Running}}", victim.container()+"-before-update")); st != "false" {
		t.Errorf("F3b: the old container is running again (%s)", st)
	}
	out, code = r.updateLine(newerImg, victim, nil)
	if code != 0 || !strings.Contains(out, "making it again with "+newerImg) {
		t.Errorf("F3b: the working line afterwards: exit %d", code)
	}
	r.noAside()
	r.healthyNow(5 * time.Minute)

	// F1: the main computer killed while a copy is mid-update.
	main = r.mainOf(n1)
	var cp node
	for _, n := range r.data() {
		if n.name != main && n.name != victim.name {
			cp = n
		}
	}
	h := r.runDetached(newerImg, cp, nil)
	r.waitLog(h, "stopped the old container", 10*time.Minute)
	dockerT(t, time.Minute, "kill", r.node(main).container())
	killedAt := time.Now()
	t.Logf("F1: killed the main computer %s while %s is mid-update", main, cp.name)
	var via node // a data computer that runs: the third one
	for _, n := range r.data() {
		if n.name != main && n.name != cp.name {
			via = n
		}
	}
	pr.killed(r.node(main), via)
	code1 := strings.TrimSpace(dockerT(t, 45*time.Minute, "wait", h))
	logs, _ := docker(context.Background(), "logs", h)
	rmUpd(context.Background(), t, h)
	t.Logf("F1: the line on %s ended with %s:\n%s", cp.name, code1, indent(logs))
	if code1 != "0" {
		t.Errorf("F1: the line on %s exited %s", cp.name, code1)
	}
	if ok, found := wr.firstOKAfter(killedAt); found {
		t.Logf("F1: first write acknowledged %s after the main computer was killed", ok.Sub(killedAt).Round(100*time.Millisecond))
	}
	dockerT(t, time.Minute, "start", r.node(main).container())
	newMain := r.healthyNow(10 * time.Minute)
	t.Logf("F1: %s back as a copy; main computer %s", main, newMain)
	// The rest, in the order the line says.
	s, err := r.status(r.node(newMain))
	if err != nil {
		t.Fatal(err)
	}
	firstLeft := ""
	for _, m := range s.Nodes {
		if m.Name != newMain && m.Name != victim.name && m.Name != cp.name && m.Role == "data" {
			firstLeft = m.Name
		}
	}
	if firstLeft == "" {
		firstLeft = "w"
	}
	runs := r.rollAll(newerImg, firstLeft)
	t.Logf("F: the rest took %d lines", runs)
	p, pat := longestPause(wr, start, time.Now())
	t.Logf("F: longest pause of the writer over all of it %s (at %s; includes the takeover after the kill)", p.Round(10*time.Millisecond), pat.Format("15:04:05.000"))
	final := r.healthyNow(5 * time.Minute)
	r.allOn(newerImg)
	r.noAside()
	wr.halt()
	writerStopped = true
	r.checkRows(wr, r.node(final))
	pr.halt()
	probesStopped = true
	pr.verdict()
}

// buildFrom builds a one-line variant of base (a test image only).
func buildFrom(t *testing.T, base, tag, line string) {
	t.Helper()
	cmd := exec.Command("docker", "build", "-q", "-t", tag, "-")
	cmd.Stdin = strings.NewReader("FROM " + base + "\n" + line + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", tag, err, out)
	}
	t.Cleanup(func() { _, _ = docker(context.Background(), "rmi", tag) })
}

// updateLineEntry runs the line from an image whose own entrypoint is
// broken on purpose: the helper is started with coyote as entrypoint.
func (r *rig) updateLineEntry(img string, n node) (string, int) {
	r.t.Helper()
	args := []string{"run", "--rm", "--name", updPrefix + "helper-" + n.name, "-u", "0", "-v", "/var/run/docker.sock:/var/run/docker.sock",
		"--entrypoint", "/usr/local/bin/coyote", img, "update", "--name", n.container(), "--wait", "3m"}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		r.t.Fatal(err)
	}
	r.t.Logf("update line from %s on %s → exit %d:\n%s", img, n.name, code, indent(string(out)))
	return string(out), code
}

// ---- G: every setting kept ----

func TestDockerSelfUpdateFidelity(t *testing.T) {
	newImg, _ := updImages(t)
	from := pulled(t, env("COYOTE_UPD_FROM_G", "coyotedb/coyote:0.3.2"))
	updCleanup(t, false)
	t.Cleanup(func() {
		if os.Getenv("COYOTE_DOCKER_KEEP") != "1" {
			updCleanup(t, true)
		}
	})
	bind := bindAddr(t)
	ports := make([]int, 3)
	for i := range ports {
		var err error
		if ports[i], err = testports.Free(); err != nil {
			t.Fatal(err)
		}
	}
	backup := t.TempDir()
	dockerT(t, time.Minute, "network", "create", "--subnet", "172.30.99.0/24", updPrefix+"g-net")
	dockerT(t, time.Minute, "network", "create", updPrefix+"g-net2")
	name := updPrefix + "g-fancy"
	dockerT(t, 2*time.Minute, "run", "-d", "--name", name, "--hostname", "fancyhost",
		"--network", updPrefix+"g-net", "--ip", "172.30.99.10", "--network-alias", "coyote-db",
		"--restart", "always", "--stop-timeout", "90", "--shm-size", "300m",
		"--ulimit", "nofile=4096:8192", "--log-opt", "max-size=10m",
		"-e", "FOO=bar", "-e", "TZ=Europe/Paris", "--label", "team=db", "--label", "com.example.note=keep me",
		"--add-host", "host.docker.internal:host-gateway",
		"-p", fmt.Sprintf("%s:%d:%d", bind, ports[0], ports[0]), "-p", fmt.Sprintf("%s:%d:%d", bind, ports[1], ports[1]),
		"-p", fmt.Sprintf("127.0.0.1:%d:7480", ports[2]),
		"-v", name+"-data:/data", "-v", backup+":/backup",
		from, "up", "--name", "fancy", "--listen", fmt.Sprintf("0.0.0.0:%d", ports[0]),
		"--advertise", fmt.Sprintf("host.docker.internal:%d", ports[0]), "--client-port", strconv.Itoa(ports[1]))
	dockerT(t, time.Minute, "network", "connect", "--alias", "second-name", updPrefix+"g-net2", name)
	n := node{name: "g-fancy", pfx: updPrefix}
	r := &rig{t: t, img: from, bind: bind, nodes: []node{n}}
	waitFor(t, "fancy is the main computer", 5*time.Minute, func() error {
		s, err := r.status(n)
		if err != nil {
			return err
		}
		if st, _ := s.state("fancy"); st != "primary" {
			return fmt.Errorf("%q", st)
		}
		return nil
	})
	// The app database is made a moment after the main computer starts.
	waitFor(t, "the app database", time.Minute, func() error {
		_, err := r.admin(n, "CREATE TABLE IF NOT EXISTS g(v text); INSERT INTO g SELECT 'kept' WHERE NOT EXISTS (SELECT 1 FROM g)")
		return err
	})
	beforeRaw := dockerT(t, time.Minute, "inspect", name)
	out, code := r.updateLine(newImg, n, nil, "--yes")
	if code != 0 {
		t.Fatalf("update: exit %d\n%s", code, out)
	}
	afterRaw := dockerT(t, time.Minute, "inspect", name)
	compareInspect(t, beforeRaw, afterRaw, from, newImg)
	if v, err := r.admin(n, "SELECT v FROM g"); err != nil || v != "kept" {
		t.Errorf("row after the update: %q %v", v, err)
	}

	// An anonymous data volume (no -v): the new container uses the same.
	anon := updPrefix + "g-anon"
	p2, _ := testports.Free()
	p3, _ := testports.Free()
	dockerT(t, 2*time.Minute, "run", "-d", "--name", anon, "--stop-timeout", "120",
		"--add-host", "host.docker.internal:host-gateway",
		"-p", fmt.Sprintf("%s:%d:%d", bind, p2, p2), "-p", fmt.Sprintf("%s:%d:%d", bind, p3, p3),
		from, "up", "--name", "anon", "--listen", fmt.Sprintf("0.0.0.0:%d", p2),
		"--advertise", fmt.Sprintf("host.docker.internal:%d", p2), "--client-port", strconv.Itoa(p3))
	na := node{name: "g-anon", pfx: updPrefix}
	waitFor(t, "anon is the main computer", 5*time.Minute, func() error {
		s, err := r.status(na)
		if err != nil {
			return err
		}
		if st, _ := s.state("anon"); st != "primary" {
			return fmt.Errorf("%q", st)
		}
		return nil
	})
	// The app database is made a moment after the main computer starts.
	waitFor(t, "the app database", time.Minute, func() error {
		_, err := r.admin(na, "CREATE TABLE IF NOT EXISTS g(v text); INSERT INTO g SELECT 'anon kept' WHERE NOT EXISTS (SELECT 1 FROM g)")
		return err
	})
	vol := strings.TrimSpace(dockerT(t, time.Minute, "inspect", "--format", `{{range .Mounts}}{{if eq .Destination "/data"}}{{.Name}}{{end}}{{end}}`, anon))
	out, code = r.updateLine(newImg, na, nil, "--yes")
	if code != 0 || !strings.Contains(out, "volume without a name") {
		t.Fatalf("anonymous volume: exit %d", code)
	}
	vol2 := strings.TrimSpace(dockerT(t, time.Minute, "inspect", "--format", `{{range .Mounts}}{{if eq .Destination "/data"}}{{.Name}}{{end}}{{end}}`, anon))
	if vol2 != vol {
		t.Errorf("anonymous volume %s… became %s…", vol[:12], vol2[:min(12, len(vol2))])
	}
	if v, err := r.admin(na, "SELECT v FROM g"); err != nil || v != "anon kept" {
		t.Errorf("row after the update (anonymous volume): %q %v", v, err)
	}
	// docker volume rm of an anonymous volume: it has no upd- name.
	_, _ = docker(context.Background(), "rm", "-f", anon)
	_, _ = docker(context.Background(), "volume", "rm", vol)
}

// compareInspect compares two `docker inspect` outputs field by field:
// everything the person set must be equal; only the image, and what the
// image itself sets, may differ.
func compareInspect(t *testing.T, beforeRaw, afterRaw, fromImg, toImg string) {
	t.Helper()
	var b, a []map[string]any
	if err := json.Unmarshal([]byte(beforeRaw), &b); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(afterRaw), &a); err != nil {
		t.Fatal(err)
	}
	before, after := b[0], a[0]
	diffs := map[string]bool{}
	var walk func(p string, x, y any)
	walk = func(p string, x, y any) {
		xm, ok1 := x.(map[string]any)
		ym, ok2 := y.(map[string]any)
		if ok1 && ok2 {
			keys := map[string]bool{}
			for k := range xm {
				keys[k] = true
			}
			for k := range ym {
				keys[k] = true
			}
			for k := range keys {
				walk(p+"."+k, xm[k], ym[k])
			}
			return
		}
		xs, _ := json.Marshal(x)
		ys, _ := json.Marshal(y)
		if string(xs) != string(ys) {
			diffs[p+": "+string(xs)+" → "+string(ys)] = true
		}
	}

	for _, k := range []string{"Name", "Config", "HostConfig", "Mounts"} {
		walk(k, before[k], after[k])
	}
	nb := before["NetworkSettings"].(map[string]any)["Networks"].(map[string]any)
	na := after["NetworkSettings"].(map[string]any)["Networks"].(map[string]any)
	for net, x := range nb {
		y, ok := na[net]
		if !ok {
			diffs["network "+net+" missing"] = true
			continue
		}
		for _, f := range []string{"IPAMConfig", "Aliases", "Links", "DriverOpts"} {
			walk("Networks."+net+"."+f, x.(map[string]any)[f], y.(map[string]any)[f])
		}
	}
	for net := range na {
		if _, ok := nb[net]; !ok {
			diffs["network "+net+" added"] = true
		}
	}
	allowed := map[string]bool{
		fmt.Sprintf("Config.Image: %q → %q", fromImg, toImg):                                                 true,
		fmt.Sprintf("Config.Labels.org.opencontainers.image.version: %q → %q", tagOf(fromImg), tagOf(toImg)): true,
	}
	var bad []string
	for d := range diffs {
		if allowed[d] {
			t.Logf("differs, as it should: %s", d)
			continue
		}
		bad = append(bad, d)
	}
	sort.Strings(bad)
	for _, d := range bad {
		t.Errorf("differs: %s", d)
	}
	if len(bad) == 0 {
		t.Logf("inspect compared field by field (Name, Config, HostConfig, Mounts, and each network's IPAMConfig, Aliases, Links, DriverOpts): identical except the image and its version label")
	}
}
