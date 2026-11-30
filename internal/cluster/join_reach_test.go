package cluster

import (
	"crypto/ecdsa"
	"errors"
	"net"
	"slices"
	"strconv"
	"testing"

	"coyotedb.com/coyote/internal/invite"
	"coyotedb.com/coyote/internal/pki"
)

// closedAddr is a 127.0.0.1 address nothing listens on.
func closedAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a := ln.Addr().String()
	ln.Close()
	return a
}

// A joiner that announces an address no member can reach is refused before
// anything is written: it does not become a member, the invite stays
// unused, and the same code then works once the address is right.
func TestJoinRefusedWhenJoinerUnreachable(t *testing.T) {
	h := newClusterHarness(t)
	a := h.bootstrap(h.cfg("a", RoleData, macPlat))
	code := h.invite(a)

	bad := h.cfg("w", RoleWitness, Platform{})
	bad.AdvertiseAddrs = []string{closedAddr(t)}
	if _, err := Join(ctxT(t), bad, code); !errors.Is(err, ErrJoinerUnreachable) {
		t.Fatalf("join with an unreachable address: got %v, want %v", err, ErrJoinerUnreachable)
	}
	st := a.State()
	if len(st.Members) != 1 {
		t.Fatalf("the unreachable joiner was admitted: %d members", len(st.Members))
	}
	for _, s := range st.JoinSecrets {
		if s.Used {
			t.Fatal("the invite was used up by a refused join")
		}
	}

	good := h.cfg("w", RoleWitness, Platform{})
	good.Dir = bad.Dir + "-2"
	n, err := Join(ctxT(t), good, code)
	if err != nil {
		t.Fatalf("join with the same code and a reachable address: %v", err)
	}
	h.track(n)
	waitUntil(t, "w is a member", func() bool { _, ok := a.State().Members[n.ID()]; return ok })
}

// An address where something else answers (here: the first computer's own
// cluster port) is not the joiner's: the address proof fails and the join
// is refused, where a plain TCP connect would have let it in.
func TestJoinRefusedWhenSomethingElseAnswers(t *testing.T) {
	h := newClusterHarness(t)
	a := h.bootstrap(h.cfg("a", RoleData, macPlat))
	code := h.invite(a)
	bad := h.cfg("w", RoleWitness, Platform{})
	bad.AdvertiseAddrs = slices.Clone(a.AdvertiseAddrs())
	_, err := Join(ctxT(t), bad, code)
	var ce *Error
	if !errors.Is(err, ErrJoinerUnreachable) || !errors.As(err, &ce) || ce.SeenAs != "" {
		t.Fatalf("join announcing another computer's address: got %v, want %v without a seen address", err, ErrJoinerUnreachable)
	}
	if n := len(a.State().Members); n != 1 {
		t.Fatalf("admitted at an address that is not it: %d members", n)
	}
}

// The address the database sees: a joiner that announces no address (or
// one nobody reaches) and proves itself at its source address on its
// listening port is refused with that address in SeenAs, which crosses
// the wire. Someone else's key there, or an older joiner without the
// proof, gets no SeenAs. The source address here is a documentation
// address routed to the joiner's real listener by the leader's dial hook
// (the chaos tests' DialRedirect); a loopback source is never offered.
func TestJoinerSeenAddress(t *testing.T) {
	h := newClusterHarness(t)
	ln, err := Listen(FastTiming(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := listenPort(ln)
	seen := net.JoinHostPort("192.0.2.7", strconv.Itoa(port))
	cfgA := h.cfg("a", RoleData, macPlat)
	cfgA.DialRedirect = func(addr string) string {
		if addr == seen {
			return ln.Addr().String()
		}
		return addr
	}
	a := h.bootstrap(cfgA)
	inv, err := invite.Decode(h.invite(a))
	if err != nil {
		t.Fatal(err)
	}
	key, err := pki.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	p, ok := startAddrProof(ln, key)
	if !ok {
		t.Fatal("no address proof on a TCP listener")
	}
	defer p.stop()
	csrFor := func(k *ecdsa.PrivateKey) []byte {
		c, err := pki.NewCSR(k, inv.ClusterID, "0123456789abcdef")
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	req := joinRequest{
		ClusterID: inv.ClusterID, Secret: inv.Secret[:], CSR: csrFor(key),
		Member:    Member{ID: "0123456789abcdef", Name: "w", Role: RoleWitness},
		AddrProof: true, ListenPort: port, SeenFrom: "192.0.2.7",
	}
	ctx := ctxT(t)

	err = a.checkJoinerReachable(ctx, req)
	var ce *Error
	if !errors.As(err, &ce) || ce.Code != ErrJoinerUnreachable.Code || ce.SeenAs != seen {
		t.Fatalf("no address given: got %v (seen %q), want %s with seen %s", err, seenOf(err), ErrJoinerUnreachable.Code, seen)
	}
	if back := fromWire(toWire(err)); seenOf(back) != seen || !errors.Is(back, ErrJoinerUnreachable) {
		t.Fatalf("SeenAs lost on the wire: %v", back)
	}
	req.Member.Addresses = []string{closedAddr(t)}
	if err := a.checkJoinerReachable(ctx, req); seenOf(err) != seen {
		t.Fatalf("an address nobody reaches: got %v, want seen %s", err, seen)
	}
	req.Member.Addresses = []string{seen}
	if err := a.checkJoinerReachable(ctx, req); err != nil {
		t.Fatalf("announcing the seen address: %v", err)
	}

	other, err := pki.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	wrong := req
	wrong.CSR, wrong.Member.Addresses = csrFor(other), nil
	if err := a.checkJoinerReachable(ctx, wrong); !errors.Is(err, ErrJoinerUnreachable) || seenOf(err) != "" {
		t.Fatalf("another key answers there: got %v (seen %q), want a refusal without a seen address", err, seenOf(err))
	}
	old := req
	old.AddrProof, old.Member.Addresses = false, []string{closedAddr(t)}
	if err := a.checkJoinerReachable(ctx, old); !errors.Is(err, ErrJoinerUnreachable) || seenOf(err) != "" {
		t.Fatalf("an older joiner: got %v (seen %q), want a plain refusal", err, seenOf(err))
	}
	if n := len(a.State().Members); n != 1 {
		t.Fatalf("checks admitted someone: %d members", n)
	}
}

func seenOf(err error) string {
	var ce *Error
	if errors.As(err, &ce) {
		return ce.SeenAs
	}
	return ""
}

func TestSeenAddrOnlyUsableAddresses(t *testing.T) {
	for from, want := range map[string]string{
		"192.168.1.20":        "192.168.1.20:7481",
		"100.64.0.5":          "100.64.0.5:7481",
		"::ffff:192.168.1.20": "192.168.1.20:7481",
		"127.0.0.1":           "",
		"169.254.10.1":        "",
		"172.17.0.3":          "",
		"10.88.0.4":           "",
		"192.168.65.1":        "",
		"2001:db8::1":         "",
		"fe80::1":             "",
		"0.0.0.0":             "",
		"not an address":      "",
		"":                    "",
	} {
		if got := seenAddr(from, 7481); got != want {
			t.Errorf("seenAddr(%q) = %q, want %q", from, got, want)
		}
	}
	if got := seenAddr("192.168.1.20", 0); got != "" {
		t.Errorf("no port: %q", got)
	}
}
