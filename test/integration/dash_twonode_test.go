//go:build integration

package integration

import (
	"strings"
	"testing"
	"time"

	coyoteagent "coyotedb.com/coyote/internal/agent"
)

// Two data computers, no witness, the main one stopped (audit 2026-11-26
// #1, B1). The stopped main node was also the leader, so the survivor has
// no leader and its failover code is no_quorum, not two_nodes. Its
// dashboard status must still say why no switch-over is offered and what
// brings the database back, and list the problems a person acts on.
func TestDashTwoNodeMainGone(t *testing.T) {
	root := t.TempDir()
	a, b := newCNode(t, root, "node-a"), newCNode(t, root, "node-b")
	a.bootstrap()
	itemsOn(t, a.conn())
	b.join(a)
	syncFull(t, a, b)
	if !a.isPrimary() {
		t.Fatal("node-a is not the main node after bootstrap")
	}

	d := signIn(t, b)
	a.crash()

	var st coyoteagent.DashStatus
	waitFor(t, 90*time.Second, "the survivor's status shows the main node gone with no leader", func() bool {
		st = coyoteagent.DashStatus{}
		d.get("/v1/status", &st)
		main := false
		for _, n := range st.Nodes {
			if n.Name == "node-a" && n.Primary && !n.Reachable {
				main = true
			}
		}
		return main && st.Health.Promote.Reason != "" && hasProblem(st, "main_unreachable") && hasProblem(st, "no_leader")
	})

	for _, n := range st.Nodes {
		if n.This && n.Name != "node-b" {
			t.Fatalf("this node is %q, not node-b", n.Name)
		}
	}
	if st.Health.Promote.Allowed {
		t.Fatalf("a forced promote is offered, but this build has none: %+v", st.Health.Promote)
	}
	if code := st.Health.FailoverCode; code != "no_quorum" && code != "two_nodes" {
		t.Fatalf("failover code %q", code)
	}
	if r := st.Health.Promote.Reason; !strings.Contains(r, "Start node-a again") || !strings.Contains(r, "every saved write") {
		t.Fatalf("promote reason %q", r)
	}
	for _, p := range st.Problems {
		if p.Code == "main_unreachable" && p.Node != "node-a" {
			t.Fatalf("main_unreachable names %q", p.Node)
		}
	}

	// Starting the main computer again brings the database back by itself.
	a.restart()
	waitFor(t, 2*time.Minute, "the survivor's status shows node-a back as the main node", func() bool {
		st = coyoteagent.DashStatus{}
		d.get("/v1/status", &st)
		for _, n := range st.Nodes {
			if n.Name == "node-a" && n.Primary && n.Reachable {
				return st.Health.Promote.Reason == "" && !hasProblem(st, "main_unreachable")
			}
		}
		return false
	})
	stopAll(b, a)
}

func hasProblem(st coyoteagent.DashStatus, code string) bool {
	for _, p := range st.Problems {
		if p.Code == code {
			return true
		}
	}
	return false
}
