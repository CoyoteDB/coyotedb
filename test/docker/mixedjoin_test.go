//go:build docker

package docker

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"coyotedb.com/coyote/test/testports"
)

// TestDockerMixedJoin: new computers join a database whose members run
// two releases, as happens during an update (D69: one computer at a time).
// The join request gained fields in 0.3.0 (D81: addr_proof, listen_port,
// seen_from; the refusal gained seen_as) and the leader a data-computer
// cap (D83); none of them is a Raft field. The cap itself is not reached
// here (that needs 10 data computers; TestManyCeiling covers it on one
// release). This checks, with the real
// previous release and the new image, that a join either works or is
// refused in plain words, that nothing hangs, and that no member stops.
//
//	COYOTE_DOCKER_FROM        the release before the D81 join fields (default
//	                          coyotedb/coyote:0.2.0, pulled). It stays 0.2.0 when
//	                          newer releases come out: with a leader that already
//	                          finds addresses (0.3.0 on) the no-address join in
//	                          part 1 is not refused and the test does not apply.
//	COYOTE_DOCKER_TO          the new image (default coyote-test/coyote:next,
//	                          built from the tree unless COYOTE_DOCKER_BUILD=0)
//	COYOTE_DOCKER_TO_VERSION  the version it is built with (0.3.2-test)
//
// 1. A database started on the old release (its Raft leader old):
//   - a new-release data computer and a new-release witness join the
//     classic way (`join`/`witness` with --advertise, as docker/README.md
//     "The same with every choice written out");
//   - a new-release computer in the Docker Desktop shape (`setup`, port
//     published, no address, then `echo CODE | docker exec -i … coyote
//     join`): the old leader cannot find its address and refuses; the
//     joiner says so; nothing is added, the code still works, and with
//     --advertise it joins;
//   - mid-update: a code made on a new-release member (its CLI prints the
//     one-paste lines, naming the new image) lets an old-release computer
//     join through the old leader.
//
// 2. A database started on the new release (its leader new):
//   - an old-release data computer and witness join (D81: an older joiner
//     cannot prove its address and is checked with a plain connect);
//   - mid-update: with a code made on the old-release member, a
//     new-release computer joins the classic way, and one in the Docker
//     Desktop shape is refused plainly and then joins with --advertise.
//
// At the end of each part every member is running, reachable and in its
// role, and no container's log says its state machine halted.
func TestDockerMixedJoin(t *testing.T) {
	from := env("COYOTE_DOCKER_FROM", "coyotedb/coyote:0.2.0")
	if _, err := docker(context.Background(), "image", "inspect", from); err != nil {
		dockerT(t, 20*time.Minute, "pull", from)
	}
	to := env("COYOTE_DOCKER_TO", "coyote-test/coyote:next")
	toVersion := env("COYOTE_DOCKER_TO_VERSION", "0.3.2-test")
	buildImage(t, to, "COYOTE_VERSION="+toVersion, "COYOTE_IMAGE="+to)
	fromV, toV := imageVersion(t, from), imageVersion(t, to)
	t.Logf("old release %s (%s), new release %s (%s)", from, fromV, to, toV)
	if fromV == toV {
		t.Fatalf("both images report %q; the test needs two different versions", fromV)
	}

	r := newRig(t, from)
	r.nodes = nil // this test names its own computers
	add := func(name string, witness bool) node {
		t.Helper()
		n := node{name: name, witness: witness}
		var err error
		if n.clusterPort, err = testports.Free(); err != nil {
			t.Fatal(err)
		}
		if !witness {
			if n.clientPort, err = testports.Free(); err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_, _ = docker(ctx, "rm", "-f", "-v", n.container()) // leftovers of an interrupted run
		_, _ = docker(ctx, "volume", "rm", "-f", n.volume())
		r.nodes = append(r.nodes, n)
		return n
	}
	firstLines := func(n node, k int) string {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		out, _ := docker(ctx, "logs", n.container())
		l := strings.Split(strings.TrimSpace(out), "\n")
		if len(l) > k {
			l = l[:k]
		}
		return redactText(strings.Join(l, "\n"))
	}
	waitState := func(from node, name, want string, d time.Duration) time.Duration {
		t.Helper()
		return waitFor(t, fmt.Sprintf("%s is %s (seen from %s)", name, want, from.name), d, func() error {
			s, err := r.status(from)
			if err != nil {
				return err
			}
			st, live := s.state(name)
			if st != want || (want == "standby" && !live) {
				return fmt.Errorf("%s is %q, streaming=%v", name, st, live)
			}
			return nil
		})
	}
	members := func(from node) int {
		t.Helper()
		s, err := r.status(from)
		if err != nil {
			t.Fatalf("status from %s: %v", from.name, err)
		}
		return len(s.Nodes)
	}
	// desktop starts a computer in the Docker Desktop line's shape:
	// `setup`, its cluster port published with the same number on both
	// sides, no address given. Its ports are this test's own.
	desktop := func(img string, n node) {
		t.Helper()
		dockerT(t, 2*time.Minute, "run", "-d", "--name", n.container(), "--hostname", n.name,
			"--restart", "unless-stopped", "--stop-timeout", "120", "--shm-size", "256m",
			"--add-host", "host.docker.internal:host-gateway",
			"-p", fmt.Sprintf("%s:%d:%d", r.bind, n.clusterPort, n.clusterPort),
			"-p", fmt.Sprintf("%s:%d:%d", r.bind, n.clientPort, n.clientPort),
			"-v", n.volume()+":/data", img, "setup",
			"--listen", fmt.Sprintf("0.0.0.0:%d", n.clusterPort), "--client-port", strconv.Itoa(n.clientPort))
	}
	// pipeJoin is the second half of the one-paste line: the code on
	// standard input of `docker exec -i NAME coyote join` (plus extra).
	pipeJoin := func(n node, code string, extra ...string) (string, time.Duration, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "docker", append([]string{"exec", "-i", n.container(), "coyote", "join", "--name", n.name}, extra...)...)
		cmd.Stdin = strings.NewReader(code + "\n")
		start := time.Now()
		b, err := cmd.CombinedOutput()
		if ctx.Err() != nil {
			t.Fatalf("%s: docker exec … coyote join did not end within 5 minutes (hangs):\n%s", n.name, redactText(string(b)))
		}
		return redactText(string(b)), time.Since(start), err
	}
	// noHalt: every container runs, every member is reachable and in its
	// role as seen from `from`, and no log says the state machine halted.
	noHalt := func(from node, want map[string]string) {
		t.Helper()
		waitFor(t, "every member running, reachable and in its role", 3*time.Minute, func() error {
			s, err := r.status(from)
			if err != nil {
				return err
			}
			if len(s.Nodes) != len(want) {
				return fmt.Errorf("%d members, want %d", len(s.Nodes), len(want))
			}
			for _, m := range s.Nodes {
				if !m.Reachable {
					return fmt.Errorf("%s not reachable", m.Name)
				}
				st, live := s.state(m.Name)
				if st != want[m.Name] || (st == "standby" && !live) {
					return fmt.Errorf("%s is %q (streaming=%v), want %q", m.Name, st, live, want[m.Name])
				}
			}
			return nil
		})
		for name := range want {
			n := r.node(name)
			if run := strings.TrimSpace(dockerT(t, time.Minute, "inspect", "-f", "{{.State.Running}} {{.RestartCount}}", n.container())); run != "true 0" {
				t.Errorf("%s: container running/restarts = %q, want \"true 0\"", name, run)
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			logs, _ := docker(ctx, "logs", n.container())
			flog, _ := docker(ctx, "exec", n.container(), "sh", "-c", "cat /data/coyote/logs/coyote.log 2>/dev/null")
			cancel()
			for _, bad := range []string{"halted", "unknown_command", "unknown command type"} {
				if strings.Contains(logs+flog, bad) {
					t.Errorf("%s: its log says %q", name, bad)
				}
			}
		}
		t.Logf("seen from %s: %v; every container running, none restarted, no halt in any log", from.name, want)
	}

	// ---- 1. The leader on the old release ----
	o1, o2 := add("o1", false), add("o2", false)
	r.startWith(from, o1, "up", "")
	r.waitHealthy(o1, "o1", nil, 5*time.Minute)
	r.startWith(from, o2, "join", r.invite(o1))
	r.waitHealthy(o1, "o1", []string{"o2"}, 10*time.Minute)
	t.Logf("old-release database: o1 (main, Raft leader) and o2, on %s", fromV)

	// A new-release data computer and witness, the classic way.
	a1, aw := add("a1", false), add("aw", true)
	r.startWith(to, a1, "join", r.invite(o1))
	d := waitState(o1, "a1", "standby", 10*time.Minute)
	t.Logf("a1 (%s, data, classic join) joined the old leader and follows live after %s. It printed:\n%s", toV, d.Round(time.Second), firstLines(a1, 6))
	r.startWith(to, aw, "witness", r.invite(o1))
	d = waitState(o1, "aw", "witness", 5*time.Minute)
	t.Logf("aw (%s, witness, classic) joined the old leader after %s. It printed:\n%s", toV, d.Round(time.Second), firstLines(aw, 6))

	// The Docker Desktop shape: no address; the old leader cannot find it.
	a3 := add("a3", false)
	desktop(to, a3)
	code := r.invite(o1)
	before := members(o1)
	out, took, err := pipeJoin(a3, code)
	t.Logf("a3 (%s, Docker Desktop shape, no address) → old leader: exit %v after %s:\n%s", toV, err, took.Round(100*time.Millisecond), out)
	if err == nil || !strings.Contains(out, "Your database runs an older version of CoyoteDB that cannot find this computer's address.") || !strings.Contains(out, "--advertise") {
		t.Errorf("a3: want a refusal saying the database runs an older version and to give --advertise")
	}
	if after := members(o1); after != before {
		t.Errorf("a3 refused, yet the database went from %d to %d members", before, after)
	}
	out, took, err = pipeJoin(a3, code, "--advertise", fmt.Sprintf("host.docker.internal:%d", a3.clusterPort))
	if err != nil || !strings.Contains(out, "Done: this computer is a data computer of your database") {
		t.Fatalf("a3 with --advertise and the same code: %v\n%s", err, out)
	}
	d = waitState(o1, "a3", "standby", 10*time.Minute)
	t.Logf("a3: the same code with --advertise joined (%s), follows live %s later:\n%s", took.Round(100*time.Millisecond), d.Round(time.Second), out)

	// Mid-update: a code made on a new-release member (old leader), for an
	// old-release computer.
	text := dockerT(t, time.Minute, "exec", a1.container(), "coyote", "invite")
	if !strings.Contains(text, to+" setup; echo ") {
		t.Errorf("invite on new-release a1 (old leader): the one-paste Docker line does not name %s:\n%s", to, redactText(text))
	} else {
		t.Logf("invite printed on new-release a1 while the leader runs %s: the one-paste lines, naming %s", fromV, to)
	}
	c1 := add("c1", false)
	r.startWith(from, c1, "join", strings.TrimSpace(dockerT(t, time.Minute, "exec", a1.container(), "coyote", "invite", "--code-only")))
	d = waitState(o1, "c1", "standby", 10*time.Minute)
	t.Logf("c1 (%s, data) joined with a code made on a1 (%s) through the old leader, follows live after %s", fromV, toV, d.Round(time.Second))

	noHalt(o1, map[string]string{"o1": "primary", "o2": "standby", "a1": "standby", "aw": "witness", "a3": "standby", "c1": "standby"})

	// ---- 2. The leader on the new release ----
	m1 := add("m1", false)
	r.startWith(to, m1, "up", "")
	r.waitHealthy(m1, "m1", nil, 5*time.Minute)
	t.Logf("new-release database: m1 (main, Raft leader) on %s", toV)

	b1, bw := add("b1", false), add("bw", true)
	r.startWith(from, b1, "join", r.invite(m1))
	d = waitState(m1, "b1", "standby", 10*time.Minute)
	t.Logf("b1 (%s, data, classic join) joined the new leader and follows live after %s. It printed:\n%s", fromV, d.Round(time.Second), firstLines(b1, 6))
	r.startWith(from, bw, "witness", r.invite(m1))
	d = waitState(m1, "bw", "witness", 5*time.Minute)
	t.Logf("bw (%s, witness, classic) joined the new leader after %s. It printed:\n%s", fromV, d.Round(time.Second), firstLines(bw, 6))

	// Mid-update: codes made on the old-release member b1.
	b2 := add("b2", false)
	r.startWith(to, b2, "join", r.invite(b1))
	d = waitState(m1, "b2", "standby", 10*time.Minute)
	t.Logf("b2 (%s, data, classic) joined with a code made on b1 (%s), follows live after %s", toV, fromV, d.Round(time.Second))

	b3 := add("b3", false)
	desktop(to, b3)
	code = r.invite(b1)
	before = members(m1)
	out, took, err = pipeJoin(b3, code)
	t.Logf("b3 (%s, Docker Desktop shape, no address) with a code made on b1 (%s), new leader: exit %v after %s:\n%s", toV, fromV, err, took.Round(100*time.Millisecond), out)
	// Which way the request went: straight to m1 (it proves no address and
	// says joiner_unreachable), or forwarded by the old-release b1, which
	// does not pass the new request fields on, so m1 sees an older joiner
	// with no address and refuses it as invalid. The joiner's own log says
	// which; both refusals tell the person to give --advertise.
	if lines, _ := docker(context.Background(), "exec", b3.container(), "sh", "-c", "grep -h 'join failed' /data/coyote/logs/coyote.log | tail -1"); lines != "" {
		t.Logf("b3's log: %s", strings.TrimSpace(lines))
	}
	if err == nil {
		// Joined: the database found its address. Fine, if it follows.
		d = waitState(m1, "b3", "standby", 10*time.Minute)
		t.Logf("b3 joined without an address and follows live %s later", d.Round(time.Second))
	} else {
		// On one computer under Docker Desktop the database sees it only
		// at Docker's own network, which is never offered (D81): a plain
		// refusal that names --advertise, nothing added, the code unused.
		if !strings.Contains(out, "--advertise") {
			t.Errorf("b3: the refusal does not say what to do (--advertise)")
		}
		if after := members(m1); after != before {
			t.Errorf("b3 refused, yet the database went from %d to %d members", before, after)
		}
		out, took, err = pipeJoin(b3, code, "--advertise", fmt.Sprintf("host.docker.internal:%d", b3.clusterPort))
		if err != nil || !strings.Contains(out, "Done: this computer is a data computer of your database") {
			t.Fatalf("b3 with --advertise and the same code: %v\n%s", err, out)
		}
		d = waitState(m1, "b3", "standby", 10*time.Minute)
		t.Logf("b3: the same code with --advertise joined (%s), follows live %s later", took.Round(100*time.Millisecond), d.Round(time.Second))
	}

	noHalt(m1, map[string]string{"m1": "primary", "b1": "standby", "bw": "witness", "b2": "standby", "b3": "standby"})
}
