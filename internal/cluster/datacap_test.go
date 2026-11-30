package cluster

import (
	"errors"
	"strings"
	"testing"
	"time"

	"coyotedb.com/coyote/internal/invite"
)

// D83: the leader refuses a data joiner beyond Config.MaxDataMembers before
// anything is written; the invite stays unused (a witness joins with it),
// and a bad invite still gets its own refusal.
func TestJoinRefusedBeyondDataCap(t *testing.T) {
	h := newClusterHarness(t)
	clk := &clock{}
	capped := func(name string, role Role) Config {
		c := h.cfg(name, role, macPlat)
		c.MaxDataMembers = 2
		return c
	}
	acfg := capped("a", RoleData)
	acfg.Now = clk.Now
	a := h.bootstrap(acfg)
	h.join(a, capped("b", RoleData))
	ctx := ctxT(t)

	code := h.invite(a)
	before := a.State()
	ccfg := capped("c", RoleData)
	_, err := Join(ctx, ccfg, code)
	if !errors.Is(err, ErrDataFull) {
		t.Fatalf("third data join: %v, want ErrDataFull", err)
	}
	want := "This database already has 2 computers with data, the most it supports; a witness can still be added"
	if err.Error() != want {
		t.Fatalf("message %q, want %q", err.Error(), want)
	}
	if !definitive(err) {
		t.Fatal("ErrDataFull must not be retried")
	}
	if pending, perr := HasPendingJoin(ccfg.Dir); perr != nil || pending {
		t.Fatalf("pending join after a refusal: %v %v", pending, perr)
	}
	after := a.State()
	if len(after.Members) != len(before.Members) {
		t.Fatalf("the refusal added a member: %d -> %d", len(before.Members), len(after.Members))
	}
	inv, derr := invite.Decode(code)
	if derr != nil {
		t.Fatal(derr)
	}
	if s, ok := after.JoinSecrets[hashSecret(inv.Secret[:])]; !ok || s.Used {
		t.Fatalf("the refused join used up the invite (%v, %+v)", ok, s)
	}

	// Bad invites keep their own words at the cap.
	clk.Advance(2 * time.Minute)
	if _, err := Join(ctx, capped("c", RoleData), code); !errors.Is(err, ErrSecretExpired) {
		t.Fatalf("expired invite at the cap: %v", err)
	}
	clk.Advance(-2 * time.Minute)

	// The same code still works for a witness: witnesses are not limited.
	w := h.track(mustJoin(t, code, capped("c", RoleWitness)))
	if _, err := Join(ctx, capped("d", RoleData), code); !errors.Is(err, ErrSecretUsed) {
		t.Fatalf("used invite at the cap: %v", err)
	}
	h.join(a, capped("w2", RoleWitness))
	st := a.State()
	if n := len(st.DataMembers()); n != 2 {
		t.Fatalf("data members %d, want 2", n)
	}
	if st.Members[w.ID()].Role != RoleWitness {
		t.Fatalf("c joined as %s", st.Members[w.ID()].Role)
	}
}

// Without a cap (library users, older configs) nothing is limited.
func TestJoinNoDataCapByDefault(t *testing.T) {
	h := newClusterHarness(t)
	a := h.bootstrap(h.cfg("a", RoleData, macPlat))
	h.join(a, h.cfg("b", RoleData, macPlat))
	h.join(a, h.cfg("c", RoleData, macPlat))
	st := a.State()
	if n := len(st.DataMembers()); n != 3 {
		t.Fatalf("data members %d, want 3", n)
	}
}

func TestDataFullText(t *testing.T) {
	if got := DataFullText(9, 9); got != "This database already has 9 computers with data, the most it supports; a witness can still be added" {
		t.Fatal(got)
	}
	got := DataFullText(10, 9)
	if !strings.Contains(got, "already has 10 computers with data") || !strings.Contains(got, "at most 9") {
		t.Fatal(got)
	}
}
