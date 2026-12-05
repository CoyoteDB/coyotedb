package agent

import (
	"strings"
	"testing"
	"time"

	"coyotedb.com/coyote/internal/cluster"
	"coyotedb.com/coyote/internal/controller"
)

// takeoverWorld is the end-to-end test's moment (A_takeover.txt): node-a,
// the main computer, has just stopped; this is node-b, a copy; the
// witness answers.
func takeoverWorld() (cluster.State, Status) {
	st := testState()
	s := Status{Self: "b", Cluster: ClusterView{PrimaryID: "a", PrimaryName: "node-a", LeaderID: "a", LeaderName: "node-a", StandbyEligible: true}}
	s.Nodes = []MemberView{
		{ID: "a", Name: "node-a", Role: "data", Suffrage: string(cluster.Voter), Primary: true},
		{ID: "b", Name: "node-b", Role: "data", Suffrage: string(cluster.Voter), This: true, Reachable: true, InSyncSet: true},
		{ID: "w", Name: "wit", Role: "witness", Suffrage: string(cluster.Voter), Reachable: true},
	}
	return st, s
}

// Right after the main computer stops, before the leader's controller
// says waiting_lease, status said "Down: node-a ... Start node-a again"
// while the others were choosing a new main computer (finding
// 2026-12-03). Now it says a takeover is coming, only while that is
// plausible, and never longer than a takeover takes (D87).
func TestPendingTakeover(t *testing.T) {
	now := time.Now()
	seen := now.Add(-2 * time.Second)
	limit := controller.LeaseLimit(testState(), controller.DefaultMargin)

	// 1. Raft election: this computer still names the old leader, whose
	// controller does not answer.
	st, s := takeoverWorld()
	sw := pendingTakeover(st, s, seen, now)
	if sw == nil || sw.Kind != "automatic" || sw.Step != "waiting_lease" || sw.From != "node-a" || sw.TakeoverInMS != nil {
		t.Fatalf("election: %+v", sw)
	}
	// 2. During the election there is no leader at all, but a majority
	// of the voters answer this computer.
	s.Cluster.LeaderID = ""
	if sw = pendingTakeover(st, s, seen, now); sw == nil {
		t.Fatal("no leader, majority answering: no takeover view")
	}
	// ... and when they do not, nothing is claimed.
	s.Nodes[2].Reachable = false
	if sw = pendingTakeover(st, s, seen, now); sw != nil {
		t.Fatalf("no majority: %+v", sw)
	}
	s.Nodes[2].Reachable = true

	// 3. A new leader: its controller counts the lease from its election.
	s.Cluster.LeaderID = "b"
	s.Controller = &controller.Report{Leader: true, View: controller.View{LeaseHealthy: true, LeaseAge: 500 * time.Millisecond}}
	if sw = pendingTakeover(st, s, seen, now); sw == nil || sw.TakeoverInMS != nil {
		t.Fatalf("new leader, first moments: %+v", sw)
	}
	// 4. Three renew intervals without a renewal: the controller's own
	// countdown.
	s.Controller.View.LeaseAge = 5 * time.Second
	if sw = pendingTakeover(st, s, seen, now); sw == nil || sw.TakeoverInMS == nil || *sw.TakeoverInMS != (limit-5*time.Second).Milliseconds() {
		t.Fatalf("countdown: %+v", sw)
	}

	// Never claimed:
	never := map[string]func(*cluster.State, *Status, *time.Time){
		"the main computer answers": func(_ *cluster.State, s *Status, _ *time.Time) { s.Nodes[0].Reachable = true },
		"this is the main computer": func(_ *cluster.State, s *Status, _ *time.Time) {
			s.Nodes[0].This, s.Nodes[1].This = true, false
		},
		"last seen longer ago than a takeover takes": func(_ *cluster.State, _ *Status, seen *time.Time) {
			*seen = now.Add(-limit - recordEvery - time.Second)
		},
		"never seen since this program started": func(_ *cluster.State, _ *Status, seen *time.Time) { *seen = time.Time{} },
		"two computers, no witness":             func(st *cluster.State, _ *Status, _ *time.Time) { delete(st.Members, "w") },
		"running on one copy":                   func(st *cluster.State, _ *Status, _ *time.Time) { st.StandbyEligible = false },
		"the controller says no copy can take over": func(_ *cluster.State, s *Status, _ *time.Time) {
			s.Controller.View.FailoverBlocked = "no copy is safe"
		},
		"no main computer": func(st *cluster.State, _ *Status, _ *time.Time) { st.PrimaryID = "" },
	}
	for name, change := range never {
		st, s := takeoverWorld()
		s.Cluster.LeaderID = "b"
		s.Controller = &controller.Report{Leader: true, View: controller.View{LeaseHealthy: true, LeaseAge: 5 * time.Second}}
		seen := seen
		change(&st, &s, &seen)
		if sw := pendingTakeover(st, s, seen, now); sw != nil {
			t.Errorf("%s: %+v", name, sw)
		}
	}
}

// Through extendStatus and the verdict, as `coyote status` prints it.
func TestStatusDuringTakeoverSaysChoosing(t *testing.T) {
	now := time.Now()
	st, s := takeoverWorld()
	ds := extendStatus(st, s, map[string]time.Time{"a": now.Add(-3 * time.Second)}, "test", nil, now)
	v := StatusVerdict(ds, now)
	if v.Tone != ToneSwitching || v.Down() || !strings.Contains(v.Sentence, "node-a, the main computer, stopped responding") ||
		!strings.Contains(v.Sentence, "choosing a new main computer") || strings.Contains(v.Next, "Start node-a again") {
		t.Fatalf("%+v", v)
	}
	// The last moment of the countdown reads plainly.
	zero := int64(200)
	ds.Health.Switching.TakeoverInMS = &zero
	if v = StatusVerdict(ds, now); !strings.Contains(v.Sentence, "takes over by itself shortly.") {
		t.Fatalf("countdown end: %q", v.Sentence)
	}
	// Long after, with no takeover: the old, plain Down again.
	ds = extendStatus(st, s, map[string]time.Time{"a": now.Add(-time.Minute)}, "test", nil, now)
	if v = StatusVerdict(ds, now); v.Tone != ToneDown || !strings.Contains(v.Next, "Start node-a again") {
		t.Fatalf("a minute later: %+v", v)
	}
}
