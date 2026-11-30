//go:build chaos && many && unix

package chaos

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	coyoteagent "coyotedb.com/coyote/internal/agent"
	"coyotedb.com/coyote/internal/pg"
)

// More than three computers. What 4, 5 and 7 data
// computers (and 4 + witness, 5 + 2 witnesses) really do: forming, the
// main computer dying (repeatedly), failures one after another down to the
// last majority, two or three at the same instant, a cut-off minority,
// planned switch / remove / leave / rolling restart, and the load cost.
// Every scenario runs the usual workload and ends with the usual Check (no
// acknowledged write lost, no failed write present, identical copies,
// linearizable registers, never two main nodes). Lines that start with
// "MANY-" are the measurements the report quotes.
//
// Heavy (up to seven data nodes per run), so they have their own tag:
//
//	go test -tags=chaos,many -count=1 -timeout 600m -v -run TestScenarios ./test/chaos/ \
//	  with CHAOS_ONLY='^many-'
//	go test -tags=chaos,many -count=1 -v -run 'TestMany(Load|Ceiling)' ./test/chaos/
var (
	Four           = Topology{Data: []string{"a", "b", "c", "d"}}
	FourWitness    = Topology{Data: []string{"a", "b", "c", "d"}, Witnesses: []string{"w"}}
	Seven          = Topology{Data: []string{"a", "b", "c", "d", "e", "f", "g"}}
	FiveTwoWitness = Topology{Data: []string{"a", "b", "c", "d", "e"}, Witnesses: []string{"w", "x"}}
)

func init() {
	scenarios = append(scenarios,
		// 1. Forming.
		Scenario{Name: "many-form-five", Topo: Five, Body: formCheck},
		Scenario{Name: "many-form-seven", Topo: Seven, Body: formCheck},
		// 2. The main computer dies, ten times in a row, each time after the
		// cluster is whole again.
		Scenario{Name: "many-kill-main-repeat-three", Topo: Three, Body: func(r *Run) { killMainRepeatedly(r, 10) }},
		Scenario{Name: "many-kill-main-repeat-five", Topo: Five, Body: func(r *Run) { killMainRepeatedly(r, 10) }},
		Scenario{Name: "many-kill-main-repeat-seven", Topo: Seven, Body: func(r *Run) { killMainRepeatedly(r, 10) }},
		// 3. One after another, down to the last majority, then back in a
		// random order.
		Scenario{Name: "many-five-lose-in-sequence", Topo: Five, Body: func(r *Run) { loseInSequence(r, 2) }},
		Scenario{Name: "many-seven-lose-in-sequence", Topo: Seven, Body: func(r *Run) { loseInSequence(r, 3) }},
		Scenario{Name: "many-four-lose-in-sequence", Topo: Four, Body: func(r *Run) { loseInSequence(r, 1) }},
		Scenario{Name: "many-four-witness-lose-in-sequence", Topo: FourWitness, Body: func(r *Run) { loseInSequence(r, 2) }},
		Scenario{Name: "many-five-two-witness-lose-in-sequence", Topo: FiveTwoWitness, Body: func(r *Run) { loseInSequence(r, 3) }},
		// 4. At the same instant.
		Scenario{Name: "many-five-main-and-copy-at-once-copy-back", Topo: Five, Body: func(r *Run) { mainAndCopiesAtOnce(r, 1, "copies") }},
		Scenario{Name: "many-five-main-and-copy-at-once-main-back", Topo: Five, Body: func(r *Run) { mainAndCopiesAtOnce(r, 1, "main") }},
		Scenario{Name: "many-five-main-and-two-copies-at-once", Topo: Five, Body: func(r *Run) { mainAndCopiesAtOnce(r, 2, "copies") }},
		Scenario{Name: "many-five-two-copies-at-once", Topo: Five, Body: func(r *Run) { copiesAtOnce(r, 2, false) }},
		Scenario{Name: "many-seven-main-and-copy-at-once-copy-back", Topo: Seven, Body: func(r *Run) { mainAndCopiesAtOnce(r, 1, "copies") }},
		Scenario{Name: "many-seven-main-and-copy-at-once-main-back", Topo: Seven, Body: func(r *Run) { mainAndCopiesAtOnce(r, 1, "main") }},
		Scenario{Name: "many-seven-main-and-two-copies-at-once", Topo: Seven, Body: func(r *Run) { mainAndCopiesAtOnce(r, 2, "copies") }},
		Scenario{Name: "many-seven-two-copies-at-once-then-main", Topo: Seven, Body: func(r *Run) { copiesAtOnce(r, 2, true) }},
		Scenario{Name: "many-seven-three-copies-at-once", Topo: Seven, Body: func(r *Run) { copiesAtOnce(r, 3, false) }},
		// 5. A cut-off minority in five.
		Scenario{Name: "many-five-split-main-with-one-copy", Topo: Five, Body: func(r *Run) { splitMainSide(r, 1, nil, false) }},
		Scenario{Name: "many-five-split-main-alone", Topo: Five, Body: func(r *Run) { splitMainSide(r, 0, nil, true) }},
		// 6. Four data computers, with and without a witness, split 2|2.
		Scenario{Name: "many-four-split-two-two", Topo: Four, Body: func(r *Run) { splitMainSide(r, 1, nil, false) }},
		Scenario{Name: "many-four-witness-split-main-with-witness", Topo: FourWitness, Body: func(r *Run) { splitMainSide(r, 1, []string{"w"}, false) }},
		Scenario{Name: "many-four-witness-split-main-without-witness", Topo: FourWitness, Body: func(r *Run) { splitMainSide(r, 1, nil, false) }},
		// 7. Planned switch, remove, leave, rolling restart in five.
		Scenario{Name: "many-five-switch-remove-leave-rolling", Topo: Five, Body: fiveOps},
	)
}

// ---- helpers ----

func (r *Run) logf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	r.C.Log.Event("%s", msg)
	r.t.Logf("%s", msg)
}

// scenarioName is the scenario part of the test name.
func (r *Run) scenarioName() string {
	_, s, _ := strings.Cut(r.t.Name(), "/")
	return s
}

// latest is the status with the highest epoch among the running members.
func (r *Run) latest() (st statusLike, ok bool) {
	for _, m := range r.C.Members() {
		if !m.Running() {
			continue
		}
		if s, good := m.Status(); good && (!ok || s.Cluster.Epoch > st.Epoch || (s.Cluster.Epoch == st.Epoch && s.Cluster.LeaderID != "" && st.Leader == "")) {
			st = statusLike{Epoch: s.Cluster.Epoch, Primary: s.Cluster.PrimaryName, Leader: s.Cluster.LeaderID, Sync: s.Cluster.SyncSet, K: s.Cluster.SyncK}
			for _, n := range s.Nodes {
				st.Members = append(st.Members, n.Name)
				if n.Suffrage == "voter" {
					st.Voters = append(st.Voters, n.Name)
				}
			}
			ok = true
		}
	}
	return st, ok
}

// copiesInR: the sync set without the main node (R may name the main
// node itself: a promotion keeps it, decide.go strips it).
func copiesInR(st statusLike) []string {
	return slices.DeleteFunc(slices.Clone(st.Sync), func(n string) bool { return n == st.Primary })
}

type statusLike struct {
	Epoch   uint64
	Primary string
	Leader  string
	Sync    []string
	K       int
	Members []string
	Voters  []string
}

// deadData: data members whose agent is not running.
func (r *Run) deadData() []*Node {
	var out []*Node
	for _, n := range r.C.Data() {
		if !n.Running() {
			out = append(out, n)
		}
	}
	return out
}

func names(ns []*Node) string {
	var s []string
	for _, n := range ns {
		s = append(s, n.Name)
	}
	return strings.Join(s, ",")
}

// waitOutOfR waits until the sync set R names none of ns; it returns how
// long that took from t0.
func (r *Run) waitOutOfR(ns []*Node, t0 time.Time, within time.Duration) time.Duration {
	err := poll(within, func() bool {
		st, ok := r.latest()
		if !ok {
			return false
		}
		for _, n := range ns {
			if slices.Contains(st.Sync, "node-"+n.Name) {
				return false
			}
		}
		return true
	})
	if err != nil {
		st, _ := r.latest()
		r.C.Fail("%s still in the sync set %v %s after the fault", names(ns), st.Sync, within)
	}
	return time.Since(t0)
}

// expectBlocked watches for d: no node other than old is named the main
// node or runs Postgres read-write, and no write that started later than
// t0+grace is acknowledged (the database waits).
func (r *Run) expectBlocked(old *Node, t0 time.Time, grace, d time.Duration) {
	r.C.Log.Event("expect no takeover and no acknowledged write for %s (%s)", d, r.C.Net.Describe())
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if name := r.C.PrimaryByCluster(); name != "" && name != old.Name {
			r.C.Fail("%s was made the main node although it must not have been", name)
		}
		for _, n := range r.C.Data() {
			if n == old || !n.Running() {
				continue
			}
			if rep, ok := n.Report(); ok && rep.PG != nil && rep.PG.Role == "primary" {
				r.C.Fail("%s runs Postgres as a primary although no takeover may happen", n.Name)
			}
		}
		time.Sleep(time.Second) // observation window, not a wait for a condition
	}
	for _, op := range r.W.H.snapshotAppends() {
		if op.Outcome == OK && op.Start.After(t0.Add(grace)) {
			r.C.Fail("write %d (started %s after the fault) was acknowledged by %s while the database must wait",
				op.ID, op.Start.Sub(t0).Round(time.Millisecond), op.Node)
		}
	}
}

// expectProblem: n's status lists a problem with this code.
func (r *Run) expectProblem(n *Node, code string) {
	var last []string
	err := poll(45*time.Second, func() bool {
		s, ok := n.Status()
		if !ok {
			return false
		}
		last = last[:0]
		for _, p := range s.Problems {
			last = append(last, p.Code)
			if p.Code == code {
				return true
			}
		}
		return false
	})
	if err != nil {
		r.C.Fail("status on %s does not list problem %q (it lists %v)", n.Name, code, last)
	}
}

// logStatus records what a person sees: the first lines of `status`.
func (r *Run) logStatus(n *Node, when string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, _ := n.CLI(ctx, "status")
	r.logf("MANY-STATUS %s, %s, on %s:\n%s", r.scenarioName(), when, n.Name, firstLines(out, 8))
}

func firstLines(s string, k int) string {
	ls := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(ls) > k {
		ls = ls[:k]
	}
	return "    " + strings.Join(ls, "\n    ")
}

func durs(ds []time.Duration) string {
	if len(ds) == 0 {
		return "none"
	}
	s := slices.Clone(ds)
	slices.Sort(s)
	return fmt.Sprintf("n=%d min=%s p50=%s max=%s all=%v", len(s), s[0].Round(10*time.Millisecond),
		s[len(s)/2].Round(10*time.Millisecond), s[len(s)-1].Round(10*time.Millisecond), roundAll(ds))
}

func roundAll(ds []time.Duration) []string {
	var out []string
	for _, d := range ds {
		out = append(out, strconv.FormatFloat(d.Seconds(), 'f', 1, 64))
	}
	return out
}

// longestGap is the longest stretch inside [from, to] with no write
// acknowledged (by End time).
func longestGap(h *History, from, to time.Time) time.Duration {
	var ends []time.Time
	for _, op := range h.snapshotAppends() {
		if op.Outcome == OK && op.End.After(from) && op.End.Before(to) {
			ends = append(ends, op.End)
		}
	}
	slices.SortFunc(ends, func(a, b time.Time) int { return a.Compare(b) })
	prev, gap := from, time.Duration(0)
	for _, e := range ends {
		gap = max(gap, e.Sub(prev))
		prev = e
	}
	return max(gap, to.Sub(prev))
}

func (r *Run) pickN(ns []*Node, k int) []*Node {
	c := slices.Clone(ns)
	r.Rng.Shuffle(len(c), func(i, j int) { c[i], c[j] = c[j], c[i] })
	return c[:k]
}

// ---- 1. forming ----

// formCheck: the cluster formed by invites; check what it is made of.
func formCheck(r *Run) {
	n := len(r.C.Data())
	w := len(r.C.Members()) - n
	r.logf("MANY-FORM %s: %d data + %d witness formed in %s (first node up, %d joins, all copies sync and in the sync set)",
		r.scenarioName(), n, w, r.Formed.Round(10*time.Millisecond), n+w-1)
	p := r.Primary()
	st, ok := r.latest()
	if !ok {
		r.C.Fail("no status")
	}
	if len(st.Members) != n+w || len(st.Voters) != n+w {
		r.C.Fail("members %v, voters %v: want %d of each", st.Members, st.Voters, n+w)
	}
	if len(copiesInR(st)) != n-1 || st.K != 1 {
		r.C.Fail("sync set %v k=%d: want the %d copies, k=1", st.Sync, st.K, n-1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	conn, err := r.C.Connect(ctx, p)
	if err != nil {
		r.C.Fail("connect to %s: %v", p.Name, err)
	}
	defer conn.Close(context.Background())
	var slots, activeSlots, senders, quorum int
	var ssn, maxSenders, maxSlots string
	if err := conn.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE active) FROM pg_replication_slots WHERE slot_name LIKE 'coyote\_%'`).Scan(&slots, &activeSlots); err != nil {
		r.C.Fail("slots: %v", err)
	}
	if err := conn.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE sync_state = 'quorum') FROM pg_stat_replication WHERE state = 'streaming'`).Scan(&senders, &quorum); err != nil {
		r.C.Fail("pg_stat_replication: %v", err)
	}
	if err := conn.QueryRow(ctx, `SELECT current_setting('synchronous_standby_names'), current_setting('max_wal_senders'), current_setting('max_replication_slots')`).Scan(&ssn, &maxSenders, &maxSlots); err != nil {
		r.C.Fail("settings: %v", err)
	}
	r.logf("MANY-FORM %s: main %s: %d slots (%d active), %d streaming senders (%d quorum), synchronous_standby_names=%q, max_wal_senders=%s, max_replication_slots=%s",
		r.scenarioName(), p.Name, slots, activeSlots, senders, quorum, ssn, maxSenders, maxSlots)
	if slots != n-1 || activeSlots != n-1 || senders != n-1 || quorum != n-1 || !strings.HasPrefix(ssn, "ANY 1 (") {
		r.C.Fail("the main node does not stream to every copy with one slot each under ANY 1")
	}
	// A row written now is on every copy.
	var lsn string
	if _, err := conn.Exec(ctx, `CREATE TABLE many_form (x int)`); err != nil {
		r.C.Fail("create: %v", err)
	}
	if err := conn.QueryRow(ctx, `INSERT INTO many_form VALUES (1) RETURNING pg_current_wal_insert_lsn()::text`).Scan(&lsn); err != nil {
		r.C.Fail("insert: %v", err)
	}
	want, _ := pg.ParseLSN(lsn)
	t0 := time.Now()
	for _, s := range r.Standbys(p) {
		err := poll(30*time.Second, func() bool {
			cn, err := r.C.Connect(ctx, s)
			if err != nil {
				return false
			}
			defer cn.Close(context.Background())
			var got *string
			if cn.QueryRow(ctx, "SELECT pg_last_wal_replay_lsn()::text").Scan(&got) != nil || got == nil {
				return false
			}
			l, _ := pg.ParseLSN(*got)
			return l >= want
		})
		if err != nil {
			r.C.Fail("%s did not replay a fresh write within 30 s", s.Name)
		}
	}
	r.logf("MANY-FORM %s: a fresh write was replayed on all %d copies within %s", r.scenarioName(), n-1, time.Since(t0).Round(time.Millisecond))
	r.logStatus(p, "formed")
	r.Let(10 * time.Second)
}

// ---- 2. the main computer dies, repeatedly ----

func killMainRepeatedly(r *Run, times int) {
	var newMain, writesBack, backInSync []time.Duration
	for i := range times {
		p := r.Primary()
		t0 := r.HardKill(p)
		n := r.WaitNewPrimary(p, t0, time.Minute)
		newMain = append(newMain, time.Since(t0))
		r.waitResume(t0, ResumeBudget)
		writesBack = append(writesBack, ResumeAfter(r.W.H, t0))
		r.WaitServed(n, time.Minute)
		t1 := r.C.Log.Mark(fmt.Sprintf("kill %d: restart old main node %s", i+1, p.Name))
		p.Restart()
		r.waitBack(p, n, t1, 3*time.Minute)
		backInSync = append(backInSync, time.Since(t1))
		r.C.WaitHealthy(3 * time.Minute)
	}
	r.logf("MANY-KILLS %s: new main recorded after: %s", r.scenarioName(), durs(newMain))
	r.logf("MANY-KILLS %s: writes acknowledged again after: %s", r.scenarioName(), durs(writesBack))
	r.logf("MANY-KILLS %s: old main back in the sync set after its restart: %s", r.scenarioName(), durs(backInSync))
}

// ---- 3. one after another ----

// loseInSequence: the main computer dies, the next takes over by itself;
// `takeovers` times. Then the main dies once more, which leaves less than a
// majority of voters: nothing may take over and no write may be
// acknowledged. Then every stopped computer comes back, in a random order
// with random gaps; the cluster must become whole by itself.
func loseInSequence(r *Run, takeovers int) {
	for i := range takeovers {
		p := r.Primary()
		t0 := r.HardKill(p)
		n := r.WaitNewPrimary(p, t0, time.Minute)
		took := time.Since(t0)
		r.waitResume(t0, ResumeBudget)
		back := ResumeAfter(r.W.H, t0)
		r.WaitServed(n, time.Minute)
		served := time.Since(t0)
		dead := r.deadData()
		ready := r.waitOutOfR(dead, t0, 2*time.Minute)
		st, _ := r.latest()
		r.logf("MANY-SEQ %s: loss %d (%s): new main %s after %s, writes back after %s, served after %s, dead (%s) out of the sync set after %s; sync set %v, voters %d",
			r.scenarioName(), i+1, p.Name, n.Name, took.Round(10*time.Millisecond), back.Round(10*time.Millisecond),
			served.Round(10*time.Millisecond), names(dead), ready.Round(10*time.Millisecond), st.Sync, len(st.Voters))
	}
	p := r.Primary()
	t0 := r.C.Log.Mark("lose the majority: kill the main node " + p.Name)
	p.Kill9()
	survivor := r.Standbys(p)[0]
	for _, s := range r.Standbys(p) {
		if s.Running() {
			survivor = s
			break
		}
	}
	r.expectBlocked(p, t0, 2*time.Second, 40*time.Second)
	r.expectProblem(survivor, "no_leader")
	r.logStatus(survivor, "majority lost")
	var down []*Node
	for _, n := range r.C.Members() {
		if !n.Running() {
			down = append(down, n)
		}
	}
	r.Rng.Shuffle(len(down), func(i, j int) { down[i], down[j] = down[j], down[i] })
	first := r.C.Log.Mark("bring back in order " + names(down))
	for i, n := range down {
		if i > 0 {
			r.Let(time.Duration(1+r.Rng.IntN(6)) * time.Second)
		}
		r.C.Log.Event("start again: %s", n.Name)
		n.Launch("up", "")
	}
	r.waitResume(first, 3*time.Minute)
	r.C.WaitHealthy(4 * time.Minute)
	st, _ := r.latest()
	r.logf("MANY-SEQ %s: back in order %s: writes again %s after the first start, whole %s after it; sync set %v, voters %d",
		r.scenarioName(), names(down), ResumeAfter(r.W.H, first).Round(10*time.Millisecond), time.Since(first).Round(10*time.Millisecond), st.Sync, len(st.Voters))
}

// ---- 4. at the same instant ----

// mainAndCopiesAtOnce: the main computer and k copies lose power at the
// same instant. Each copy that is down may be the only one holding the
// newest acknowledged writes, so nothing may take over (rule 2) until every
// one of them is back ("copies"), or until the main computer itself is back
// ("main").
func mainAndCopiesAtOnce(r *Run, k int, back string) {
	p := r.Primary()
	ss := r.pickN(r.Standbys(p), k)
	t0 := r.C.Log.Mark(fmt.Sprintf("power cut at once: main %s and copies %s", p.Name, names(ss)))
	r.C.PowerCut(append([]*Node{p}, ss...)...)
	var survivor *Node
	for _, s := range r.Standbys(p) {
		if s.Running() {
			survivor = s
			break
		}
	}
	r.expectBlocked(p, t0, 2*time.Second, 30*time.Second)
	if alive := len(r.C.Members()) - len(r.deadData()); 2*alive <= len(r.C.Members()) {
		r.expectProblem(survivor, "no_leader")
	} else {
		r.expectProblem(survivor, "no_eligible_copy")
		r.expectStatus(survivor, "safety rule 2")
	}
	r.logStatus(survivor, "main and "+strconv.Itoa(k)+" copies down")
	switch back {
	case "copies":
		for i, s := range ss {
			ti := r.C.Log.Mark("start again: copy " + s.Name)
			s.Restart()
			if i < len(ss)-1 {
				r.expectBlocked(p, ti, 2*time.Second, 25*time.Second)
				r.logStatus(survivor, fmt.Sprintf("%d of %d copies back", i+1, len(ss)))
				continue
			}
			n := r.WaitNewPrimary(p, ti, 2*time.Minute)
			r.waitResume(ti, time.Minute)
			r.logf("MANY-ATONCE %s: after the last copy (%s) was back: new main %s, writes again after %s",
				r.scenarioName(), s.Name, n.Name, ResumeAfter(r.W.H, ti).Round(10*time.Millisecond))
		}
	case "main":
		ti := r.C.Log.Mark("start again: main " + p.Name + " (its copy " + names(ss) + " stays down)")
		p.Launch("up", "")
		got := time.Duration(-1)
		_ = poll(2*time.Minute, func() bool { got = ResumeAfter(r.W.H, ti); return got >= 0 })
		if got < 0 {
			r.logStatus(survivor, "main back, copy still down")
			r.Problem("the main computer %s came back (it holds every acknowledged write) but no write was acknowledged within 2 minutes while copy %s stayed down",
				p.Name, names(ss))
		} else {
			r.logf("MANY-ATONCE %s: main %s back: writes again after %s; main node now %s",
				r.scenarioName(), p.Name, got.Round(10*time.Millisecond), r.C.PrimaryByCluster())
		}
		for _, s := range ss {
			s.Restart()
		}
	}
}

// copiesAtOnce: k copies lose power at the same instant while the main
// computer keeps running: writes must go on (the others still confirm
// them), the lost copies leave the sync set, and with thenMain the main
// computer dies afterwards and a copy takes over by itself.
func copiesAtOnce(r *Run, k int, thenMain bool) {
	p := r.Primary()
	ss := r.pickN(r.Standbys(p), k)
	t0 := r.C.Log.Mark(fmt.Sprintf("power cut at once: copies %s (main %s keeps running)", names(ss), p.Name))
	r.C.PowerCut(ss...)
	out := r.waitOutOfR(ss, t0, 2*time.Minute)
	r.Let(5 * time.Second)
	gap := longestGap(r.W.H, t0, time.Now())
	r.logf("MANY-ATONCE %s: copies %s down: longest stretch with no acknowledged write %s; out of the sync set after %s",
		r.scenarioName(), names(ss), gap.Round(10*time.Millisecond), out.Round(10*time.Millisecond))
	if gap > 5*time.Second {
		r.C.Fail("writes stopped for %s after losing %d of %d copies", gap.Round(10*time.Millisecond), k, len(r.Standbys(p)))
	}
	if r.C.PrimaryByCluster() != p.Name {
		r.C.Fail("the main node changed although it kept running")
	}
	r.logStatus(p, strconv.Itoa(k)+" copies down")
	if thenMain {
		t1 := r.HardKill(p)
		n := r.WaitNewPrimary(p, t1, time.Minute)
		r.waitResume(t1, ResumeBudget)
		r.logf("MANY-ATONCE %s: then main %s died: new main %s, writes again after %s",
			r.scenarioName(), p.Name, n.Name, ResumeAfter(r.W.H, t1).Round(10*time.Millisecond))
	}
}

// ---- 5 and 6. splits ----

// splitMainSide cuts the cluster in two: the main computer, `copies` of
// its copies and the named witnesses on one side, everyone else on the
// other. Expected outcome from the voters and rule 2:
//   - the main side holds a majority of voters: it carries on, writes go on;
//   - otherwise the main side fences itself; the other side takes over only
//     if no copy is on the main side (takeover), else nobody may (rule 2).
//
// Then the split heals and the cluster is whole by itself.
func splitMainSide(r *Run, copies int, witnesses []string, takeover bool) {
	p := r.Primary()
	side := append([]string{p.Name}, witnesses...)
	for _, s := range r.pickN(r.Standbys(p), copies) {
		side = append(side, s.Name)
	}
	var other []string
	for _, n := range r.C.Members() {
		if !slices.Contains(side, n.Name) {
			other = append(other, n.Name)
		}
	}
	voters := len(r.C.Members())
	mainMajority := 2*len(side) > voters
	t0 := r.C.Log.Mark(fmt.Sprintf("split %v | %v", side, other))
	r.C.Net.Partition([][]string{side, other}, Blackhole)
	switch {
	case mainMajority:
		r.Let(30 * time.Second)
		gap := longestGap(r.W.H, t0, time.Now())
		r.logf("MANY-SPLIT %s: main side %v has %d of %d voters: same main %s, longest stretch with no acknowledged write %s",
			r.scenarioName(), side, len(side), voters, r.C.PrimaryByCluster(), gap.Round(10*time.Millisecond))
		if r.C.PrimaryByCluster() != p.Name {
			r.C.Fail("the main node changed although its side holds a majority")
		}
		if gap > 5*time.Second {
			r.C.Fail("writes stopped for %s although the main side holds a majority and a copy", gap.Round(10*time.Millisecond))
		}
		r.logStatus(p, "split, main side")
	case takeover:
		n := r.WaitNewPrimary(p, t0, time.Minute)
		r.waitResume(t0, ResumeBudget)
		r.logf("MANY-SPLIT %s: main %s cut off alone: %s took over, writes again after %s",
			r.scenarioName(), p.Name, n.Name, ResumeAfter(r.W.H, t0).Round(10*time.Millisecond))
		r.Let(10 * time.Second)
	default:
		// The cut-off main may finish writes its own side's copy confirms
		// until its lease runs out (fast stop at 60 %, watchdog at 85 %).
		lease := 10 * time.Second
		r.expectBlocked(p, t0, lease+time.Second, 40*time.Second)
		last := time.Duration(-1)
		for _, op := range r.W.H.snapshotAppends() {
			if op.Outcome == OK && op.End.After(t0) {
				last = max(last, op.End.Sub(t0))
			}
		}
		r.logf("MANY-SPLIT %s: split %v | %v: no takeover for 40 s; last write acknowledged %s after the split (by the cut-off side)",
			r.scenarioName(), side, other, last.Round(10*time.Millisecond))
		var o *Node
		for _, n := range r.C.Members() {
			if n.Name == other[0] {
				o = n
			}
		}
		if 2*len(other) > voters {
			r.expectProblem(o, "no_eligible_copy")
			r.expectStatus(o, "safety rule 2")
		} else {
			r.expectProblem(o, "no_leader")
		}
		r.logStatus(o, "split, other side")
	}
	th := r.C.Log.Mark("heal the split")
	r.C.Net.Heal()
	r.waitResume(th, time.Minute)
	r.logf("MANY-SPLIT %s: healed: writes again %s after the heal; main node %s",
		r.scenarioName(), ResumeAfter(r.W.H, th).Round(10*time.Millisecond), r.C.PrimaryByCluster())
}

// ---- 7. planned switch, remove, leave, rolling restart ----

func fiveOps(r *Run) {
	cli := func(n *Node, args ...string) string {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		out, err := n.CLI(ctx, args...)
		if err != nil {
			r.C.Fail("%s on %s: %v\n%s", strings.Join(args, " "), n.Name, err, out)
		}
		return out
	}
	expectShape := func(what string, data int) {
		err := poll(time.Minute, func() bool {
			st, ok := r.latest()
			return ok && len(st.Members) == data && len(st.Voters) == data && len(copiesInR(st)) == data-1 && st.K == 1
		})
		st, _ := r.latest()
		if err != nil {
			r.C.Fail("%s: members %v voters %v sync set %v (main %s) k=%d; want %d members, all voters, the %d copies in the sync set, k=1",
				what, st.Members, st.Voters, st.Sync, st.Primary, st.K, data, data-1)
		}
		p := r.Primary()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var slots int
		if conn, err := r.C.Connect(ctx, p); err == nil {
			_ = conn.QueryRow(ctx, `SELECT count(*) FROM pg_replication_slots WHERE slot_name LIKE 'coyote\_%'`).Scan(&slots)
			conn.Close(context.Background())
		}
		r.logf("MANY-OPS %s: %s: main %s, members %d, voters %d, sync set %v, slots on the main %d",
			r.scenarioName(), what, p.Name, len(st.Members), len(st.Voters), st.Sync, slots)
		if err := poll(30*time.Second, func() bool {
			cn, err := r.C.Connect(ctx, p)
			if err != nil {
				return false
			}
			defer cn.Close(context.Background())
			return cn.QueryRow(ctx, `SELECT count(*) FROM pg_replication_slots WHERE slot_name LIKE 'coyote\_%'`).Scan(&slots) == nil && slots == data-1
		}); err != nil {
			r.C.Fail("%s: %d slots on the main node, want %d", what, slots, data-1)
		}
	}
	gone := func(n *Node, within time.Duration) {
		if err := poll(within, func() bool { return !n.Running() }); err != nil {
			r.C.Fail("%s kept running after it was removed or left", n.Name)
		}
		n.mu.Lock()
		n.joined = false // no longer part of the cluster: not restarted, not checked
		n.mu.Unlock()
	}
	expectShape("formed", 5)

	p := r.Primary()
	to := r.pickN(r.Standbys(p), 1)[0]
	t0 := r.C.Log.Mark("planned switch to " + to.Name)
	cli(p, "switch", "--to", "node-"+to.Name)
	if got := r.WaitNewPrimary(p, t0, time.Minute); got != to {
		r.C.Fail("%s is the main node after the switch, want %s", got.Name, to.Name)
	}
	r.C.WaitHealthy(3 * time.Minute)
	r.logf("MANY-OPS %s: switch %s -> %s: longest stretch with no acknowledged write %s", r.scenarioName(), p.Name, to.Name,
		longestGap(r.W.H, t0, time.Now()).Round(10*time.Millisecond))
	expectShape("after the switch", 5)

	x := r.pickN(r.Standbys(to), 1)[0]
	t1 := r.C.Log.Mark("remove " + x.Name)
	if out := cli(to, "remove", "node-"+x.Name, "--yes"); !strings.Contains(out, "Removed node-"+x.Name) {
		r.C.Fail("remove: %s", out)
	}
	gone(x, time.Minute)
	expectShape("after removing "+x.Name, 4)
	r.logf("MANY-OPS %s: remove %s: longest stretch with no acknowledged write %s", r.scenarioName(), x.Name,
		longestGap(r.W.H, t1, time.Now()).Round(10*time.Millisecond))

	y := r.pickN(r.Standbys(to), 1)[0]
	t2 := r.C.Log.Mark("leave " + y.Name)
	if out := cli(y, "leave", "--yes"); !strings.Contains(out, "This computer left the database") {
		r.C.Fail("leave: %s", out)
	}
	gone(y, time.Minute)
	expectShape("after "+y.Name+" left", 3)
	r.logf("MANY-OPS %s: leave %s: longest stretch with no acknowledged write %s", r.scenarioName(), y.Name,
		longestGap(r.W.H, t2, time.Now()).Round(10*time.Millisecond))

	t3 := r.C.Log.Mark("rolling restart")
	for _, n := range r.C.Members() {
		n.Interrupt()
		n.Restart()
		r.C.WaitHealthy(3 * time.Minute)
	}
	expectShape("after a rolling restart", 3)
	r.logf("MANY-OPS %s: rolling restart of 3 took %s; longest stretch with no acknowledged write %s", r.scenarioName(),
		time.Since(t3).Round(time.Second), longestGap(r.W.H, t3, time.Now()).Round(10*time.Millisecond))
}

// ---- 8 and the ceiling: tests outside the scenario runner ----

// bareCluster makes a cluster for a test that is not a fault story (no
// workload, no Check); it is shut down and checked for strays at the end.
func bareCluster(t *testing.T, name string, topo Topology, viaProxy bool) *Cluster {
	dir := filepath.Join(artifactRoot, fmt.Sprintf("%s-%s", time.Now().Format("20060102-150405"), name))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	log := NewRunLog(dir)
	c := NewCluster(t, dir, topo, log)
	c.ViaProxy = viaProxy
	t.Cleanup(func() {
		if strays := c.Shutdown(); len(strays) > 0 {
			t.Errorf("STRAY PROCESSES after shutdown:\n%s", strings.Join(strays, "\n"))
		}
		log.Close()
		if t.Failed() {
			t.Logf("artifacts kept in %s", dir)
			return
		}
		if os.Getenv("CHAOS_KEEP") == "" {
			os.RemoveAll(dir)
		}
	})
	return c
}

func letters(n int) []string {
	var out []string
	for i := range n {
		out = append(out, string(rune('a'+i)))
	}
	return out
}

// TestManyCeiling forms a cluster of MANY_CEILING_N data nodes (default
// pg.MaxDataNodes, the most a database takes, D83) one invite at a time
// and checks that every copy streams. At the cap it then proves that one
// more data computer is refused cleanly (finding P1): `invite` makes no
// data code and says why; a data join (with a code made for a witness;
// codes are not tied to a role) is refused by the leader at once, the
// joiner prints the plain message and exits instead of retrying, and
// nothing is added; the same code then adds a witness, which is not
// limited.
func TestManyCeiling(t *testing.T) {
	n := pg.MaxDataNodes
	if s := os.Getenv("MANY_CEILING_N"); s != "" {
		v, err := strconv.Atoi(s)
		if err != nil || v < 2 || v > pg.MaxDataNodes {
			t.Fatalf("MANY_CEILING_N=%q: want 2..%d", s, pg.MaxDataNodes)
		}
		n = v
	}
	c := bareCluster(t, fmt.Sprintf("many-ceiling-%d", n), Topology{Data: letters(n), Late: []string{"x", "w"}}, false)
	c.Node("w").Witness = true
	t0 := time.Now()
	c.Form()
	t.Logf("MANY-CEILING %d data nodes formed in %s", n, time.Since(t0).Round(time.Second))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	conn, p, err := c.FindPrimary(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	var slots, senders int
	if err := conn.QueryRow(ctx, `SELECT (SELECT count(*) FROM pg_replication_slots), (SELECT count(*) FROM pg_stat_replication WHERE state = 'streaming')`).Scan(&slots, &senders); err != nil {
		t.Fatal(err)
	}
	t.Logf("MANY-CEILING main %s: %d slots, %d streaming", p.Name, slots, senders)
	if slots != n-1 || senders != n-1 {
		t.Fatalf("want %d slots and %d streaming copies", n-1, n-1)
	}
	if n < pg.MaxDataNodes {
		return
	}
	full := fmt.Sprintf("This database already has %d computers with data, the most it supports", n)

	// `invite` for a data computer: refused up front, with the way on.
	out, err := p.CLI(ctx, "invite")
	t.Logf("MANY-CEILING invite at the cap (err %v):\n%s", err, out)
	if err == nil || !strings.Contains(out, full) || !strings.Contains(out, "invite --witness") {
		t.Fatalf("invite at the cap: err %v, output:\n%s", err, out)
	}

	// A data join anyway: refused by the leader, said plainly, not retried.
	out, err = p.CLI(ctx, "invite", "--witness", "--json")
	var inv coyoteagent.InviteResponse
	if err != nil || json.Unmarshal([]byte(out), &inv) != nil || inv.Code == "" {
		t.Fatalf("witness invite at the cap: %v\n%s", err, out)
	}
	x := c.Node("x")
	t1 := time.Now()
	x.Launch("join", inv.Code)
	if err := poll(2*time.Minute, func() bool { return !x.Running() }); err != nil {
		t.Fatalf("the refused join is still running after 2 min (retrying?); its output:\n%s", lastLines(x.Output(), 30))
	}
	xout := x.Output()
	t.Logf("MANY-CEILING data join beyond the cap ended in %s:\n%s", time.Since(t1).Round(10*time.Millisecond), lastLines(xout, 12))
	for _, want := range []string{full, "a witness can still be added", "the invite code still works for a witness", "coyote witness"} {
		if !strings.Contains(xout, want) {
			t.Fatalf("the refused join's output lacks %q:\n%s", want, xout)
		}
	}
	for _, bad := range []string{"Problem (will retry)", "Copying the data", "Joined."} {
		if strings.Contains(xout, bad) {
			t.Fatalf("the refused join's output has %q:\n%s", bad, xout)
		}
	}
	x.mu.Lock()
	x.joined = false // not a member: Healthy and Check must not wait for it
	x.mu.Unlock()
	countData := func(s coyoteagent.Status) (data int, names []string) {
		for _, m := range s.Nodes {
			names = append(names, m.Name)
			if m.Role == "data" {
				data++
			}
		}
		return data, names
	}
	if s, ok := p.Status(); !ok {
		t.Fatal("no status from the main computer")
	} else if d, names := countData(s); d != n || slices.Contains(names, "node-x") {
		t.Fatalf("after the refusal: %d data members %v, want %d without node-x", d, names, n)
	}

	// The same code adds a witness: witnesses are not limited.
	w := c.Node("w")
	w.launchReady("witness", inv.Code, "Keep this window open: closing it (or Ctrl-C) stops", 5*time.Minute)
	if err := poll(2*time.Minute, func() bool {
		s, ok := p.Status()
		if !ok {
			return false
		}
		for _, m := range s.Nodes {
			if m.Name == "node-w" && m.Role == "witness" && m.Reachable && m.Suffrage == "voter" {
				d, _ := countData(s)
				return d == n
			}
		}
		return false
	}); err != nil {
		t.Fatalf("the witness did not become a voting member next to %d data computers", n)
	}
	c.WaitHealthy(3 * time.Minute)
	t.Logf("MANY-CEILING at %d: data join refused cleanly, witness joined", n)
}

// TestManyLoad: commit throughput and latency through the client port
// with 3, 5 and 7 data nodes (MANY_LOAD_SIZES), all on one machine, so the
// numbers are indicative only. Every acknowledged row must be there.
func TestManyLoad(t *testing.T) {
	sizes := []int{3, 5, 7}
	if s := os.Getenv("MANY_LOAD_SIZES"); s != "" {
		sizes = nil
		for _, f := range strings.Split(s, ",") {
			v, err := strconv.Atoi(strings.TrimSpace(f))
			if err != nil || v < 1 {
				t.Fatalf("MANY_LOAD_SIZES=%q", s)
			}
			sizes = append(sizes, v)
		}
	}
	for _, n := range sizes {
		t.Run(fmt.Sprintf("data-%d", n), func(t *testing.T) { manyLoad(t, n) })
	}
}

func manyLoad(t *testing.T, n int) {
	c := bareCluster(t, fmt.Sprintf("many-load-%d", n), Topology{Data: letters(n)}, true)
	c.Form()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	setup, err := c.appSchema(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := setup.Exec(ctx, `CREATE TABLE many_load (id bigint PRIMARY KEY, c int NOT NULL, pad text NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	setup.Close(context.Background())
	var acked int64
	run := func(clients int, warm, d time.Duration, base int64) (int, []time.Duration) {
		type res struct {
			lat   []time.Duration
			acked int64
			err   error
		}
		ch := make(chan res, clients)
		start := time.Now()
		for i := range clients {
			go func() {
				var out res
				conn, _, err := c.AppConnect(ctx, i)
				if err != nil {
					ch <- res{err: err}
					return
				}
				defer conn.Close(context.Background())
				for k := int64(0); time.Since(start) < warm+d; k++ {
					t0 := time.Now()
					_, err := conn.Exec(ctx, `INSERT INTO many_load (id, c, pad) VALUES ($1, $2, repeat('x', 100))`, base+int64(i)*1_000_000_000+k, i)
					if err != nil {
						out.err = err
						break
					}
					out.acked++
					if t0.After(start.Add(warm)) {
						out.lat = append(out.lat, time.Since(t0))
					}
				}
				ch <- out
			}()
		}
		var all []time.Duration
		for range clients {
			r := <-ch
			if r.err != nil {
				t.Fatalf("a load client failed: %v", r.err)
			}
			all = append(all, r.lat...)
			acked += r.acked
		}
		slices.Sort(all)
		return len(all), all
	}
	pct := func(s []time.Duration, p float64) time.Duration {
		return s[min(len(s)-1, int(p*float64(len(s))))].Round(10 * time.Microsecond)
	}
	for _, cl := range []int{1, 8} {
		d := 30 * time.Second
		k, lat := run(cl, 5*time.Second, d, int64(cl)*100_000_000_000)
		if k == 0 {
			t.Fatalf("no commit with %d clients", cl)
		}
		t.Logf("MANY-LOAD data=%d clients=%d commits/s=%.0f p50=%s p95=%s p99=%s max=%s",
			n, cl, float64(k)/d.Seconds(), pct(lat, 0.5), pct(lat, 0.95), pct(lat, 0.99), lat[len(lat)-1].Round(10*time.Microsecond))
	}
	// Every acknowledged row is on the main node and on every copy.
	conn, p, err := c.FindPrimary(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	var rows int64
	var lsn string
	if err := conn.QueryRow(ctx, `SELECT count(*), pg_current_wal_flush_lsn()::text FROM many_load`).Scan(&rows, &lsn); err != nil {
		t.Fatal(err)
	}
	if rows != acked {
		t.Fatalf("%d rows on the main node, %d inserts acknowledged", rows, acked)
	}
	want, _ := pg.ParseLSN(lsn)
	for _, s := range c.Data() {
		if s == p {
			continue
		}
		if err := poll(time.Minute, func() bool {
			cn, err := c.Connect(ctx, s)
			if err != nil {
				return false
			}
			defer cn.Close(context.Background())
			var got *string
			var k int64
			if cn.QueryRow(ctx, "SELECT pg_last_wal_replay_lsn()::text").Scan(&got) != nil || got == nil {
				return false
			}
			l, _ := pg.ParseLSN(*got)
			return l >= want && cn.QueryRow(ctx, "SELECT count(*) FROM many_load").Scan(&k) == nil && k == rows
		}); err != nil {
			t.Fatalf("%s does not hold the %d rows", s.Name, rows)
		}
	}
	t.Logf("MANY-LOAD data=%d: %d rows on the main node and every copy", n, rows)
}
