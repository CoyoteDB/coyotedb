package agent

import (
	"slices"
	"testing"
	"time"

	"coyotedb.com/coyote/internal/cluster"
	"coyotedb.com/coyote/internal/controller"
)

// world5 builds a DashStatus of five data computers: node-a (main) and
// node-b..node-e (copies, all in the sync set). self is the computer the
// status is read on; down names the computers that do not answer it.
func world5(self string, down ...string) DashStatus {
	s := DashStatus{Self: "id-" + self}
	s.Cluster.PrimaryID, s.Cluster.PrimaryName, s.Cluster.LeaderID = "id-node-a", "node-a", "id-node-c"
	s.Cluster.StandbyEligible = true
	s.Cluster.SyncK = 1
	for _, name := range []string{"node-a", "node-b", "node-c", "node-d", "node-e"} {
		m := MemberView{ID: "id-" + name, Name: name, Role: string(cluster.RoleData), Suffrage: string(cluster.Voter),
			This: name == self, Reachable: !slices.Contains(down, name)}
		if name == "node-a" {
			m.Primary, m.Report = true, &NodeReport{State: "primary"}
		} else {
			m.InSyncSet, m.Replication, m.Report = true, "streaming (sync)", &NodeReport{State: "standby"}
			if !m.Reachable {
				m.Replication, m.Report = "not connected", nil
			}
		}
		s.Nodes = append(s.Nodes, DashMember{MemberView: m})
	}
	return s
}

// noCopySafe: the main computer and the given copies are gone, and the
// controller reports the copies rule 2 waits for.
func noCopySafe(waiting []string, down ...string) DashStatus {
	s := world5("node-c", append([]string{"node-a"}, down...)...)
	s.Health.FailoverCode = "no_eligible_copy"
	s.Health.FailoverWaitingFor = waiting
	return s
}

// Findings P2 and P3 of the many-computers test report: the
// exact words `coyote status` prints.
func TestManyComputersVerdicts(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	after := "; the database starts again by itself, with every saved write."
	cases := []struct {
		name           string
		s              DashStatus
		tone           string
		sentence, next string
	}{
		{"P2: main and one copy off", noCopySafe([]string{"node-b"}, "node-b"), ToneDown,
			"node-a, the main computer, is not responding, and node-b, a copy that may have the newest saved writes, is not responding either.",
			"Start node-a or node-b again (or check their network)" + after},
		{"P2: main and two copies off", noCopySafe([]string{"node-b", "node-d"}, "node-b", "node-d"), ToneDown,
			"node-a, the main computer, is not responding, and node-b and node-d, copies that may have the newest saved writes, are not responding either.",
			"Start node-a again, or both node-b and node-d (or check their network)" + after},
		{"P2: main and three copies off", noCopySafe([]string{"node-b", "node-d", "node-e"}, "node-b", "node-d", "node-e"), ToneDown,
			"node-a, the main computer, is not responding, and node-b, node-d and node-e, copies that may have the newest saved writes, are not responding either.",
			"Start node-a again, or all of node-b, node-d and node-e (or check their network)" + after},
		{"P2: the copy answers but is not running as a copy", noCopySafe([]string{"node-b"}), ToneDown,
			"node-a, the main computer, is not responding, and node-b, a copy that may have the newest saved writes, is not ready to take over either.",
			"Start node-a again, or get node-b running as a copy again (the problems below say what is wrong)" + after},
		{"no_eligible_copy, running on one copy", func() DashStatus {
			s := noCopySafe(nil)
			s.Cluster.StandbyEligible = false
			return s
		}(), ToneDown,
			"node-a, the main computer, is not responding, and no copy is safe to take over.",
			"Start node-a again: the copies may be missing writes saved while it ran on one copy, so none is made the main computer (that could lose data)."},
		{"no_eligible_copy, another reason (or an older leader)", noCopySafe(nil), ToneDown,
			"node-a, the main computer, is not responding, and no copy can take over safely right now.",
			"Start node-a again, or check its network. The problems below say why no copy takes over."},
		{"P3: one copy off", world5("node-a", "node-c"), ToneAttention,
			"node-c is not responding. Your data is still on 4 computers.",
			"Start node-c again (coyote up on that computer), or check its network."},
		{"P3: two copies off", world5("node-a", "node-c", "node-e"), ToneAttention,
			"node-c and node-e are not responding. Your data is still on 3 computers.",
			"Start node-c and node-e again (coyote up on those computers), or check their network."},
		{"P3: three copies off", world5("node-a", "node-b", "node-c", "node-e"), ToneAttention,
			"node-b, node-c and node-e are not responding. Your data is still on 2 computers.",
			"Start node-b, node-c and node-e again (coyote up on those computers), or check their network."},
	}
	for _, c := range cases {
		v := StatusVerdict(c.s, now)
		if v.Tone != c.tone || v.Sentence != c.sentence || v.Next != c.next {
			t.Errorf("%s:\n got  %s | %q | %q\n want %s | %q | %q", c.name, v.Tone, v.Sentence, v.Next, c.tone, c.sentence, c.next)
		}
		t.Logf("%s:\n  %s: %s\n  Next: %s", c.name, v.Label, v.Sentence, v.Next)
	}
	// In Docker the others are started with docker start (D89); this
	// computer cannot see their names.
	for _, c := range []struct {
		s    DashStatus
		next string
	}{
		{world5("node-a", "node-c"), "Start node-c's container again (docker start coyote on its computer, or the name docker ps -a shows there), or check its network."},
		{world5("node-a", "node-c", "node-e"), "Start the containers of node-c and node-e again (docker start coyote on each computer, or the names docker ps -a shows there), or check their network."},
	} {
		if v := StatusVerdictIn(c.s, now, "docker"); v.Next != c.next {
			t.Errorf("docker:\n got  %q\n want %q", v.Next, c.next)
		}
	}
}

// failover_waiting_for comes from the leader's controller, only for
// no_eligible_copy, and never names the main computer.
func TestFailoverWaitingFor(t *testing.T) {
	st := cluster.State{ClusterID: "c", PrimaryID: "id-node-a", Members: map[string]cluster.Member{}}
	for _, n := range []string{"node-a", "node-b", "node-c"} {
		st.Members["id-"+n] = cluster.Member{ID: "id-" + n, Name: n, Role: cluster.RoleData}
	}
	s := Status{Cluster: ClusterView{LeaderID: "id-node-c", PrimaryName: "node-a"}}
	s.Controller = &controller.Report{Leader: true, View: controller.View{
		FailoverBlocked:    "rule 2",
		FailoverWaitingFor: []string{"node-a", "node-b"},
	}}
	h := extendHealth(st, s, nil, time.Now())
	if h.FailoverCode != "no_eligible_copy" || !slices.Equal(h.FailoverWaitingFor, []string{"node-b"}) {
		t.Fatalf("code %q, waiting for %v", h.FailoverCode, h.FailoverWaitingFor)
	}
	s.Controller.View.FailoverBlocked = ""
	if h := extendHealth(st, s, nil, time.Now()); len(h.FailoverWaitingFor) != 0 {
		t.Fatalf("waiting for %v without a blocked failover", h.FailoverWaitingFor)
	}
}

// D83: the joiner's words when the database already has the most data
// computers it supports, and the invite refusal.
func TestDataFullWords(t *testing.T) {
	err := &cluster.Error{Code: cluster.ErrDataFull.Code, Msg: cluster.DataFullText(9, 9)}
	want := "This database already has 9 computers with data, the most it supports; a witness can still be added. " +
		"Nothing was changed, and the invite code still works for a witness (it holds no data; it only helps the others agree): run `coyote witness` with it."
	if got := friendlyJoinError(err); got != want {
		t.Fatalf("join:\n got  %q\n want %q", got, want)
	}
	st := cluster.State{Members: map[string]cluster.Member{}}
	add := func(n int, role cluster.Role) {
		for i := range n {
			id := string(role) + string(rune('a'+i))
			st.Members[id] = cluster.Member{ID: id, Name: id, Role: role}
		}
	}
	add(8, cluster.RoleData)
	add(2, cluster.RoleWitness)
	if msg := dataInviteRefusal(st); msg != "" {
		t.Fatalf("8 data computers: %q", msg)
	}
	add(9, cluster.RoleData)
	want = "This database already has 9 computers with data, the most it supports; a witness can still be added (it holds no data; it only helps the others agree)."
	if msg := dataInviteRefusal(st); msg != want {
		t.Fatalf("invite:\n got  %q\n want %q", msg, want)
	}
}
