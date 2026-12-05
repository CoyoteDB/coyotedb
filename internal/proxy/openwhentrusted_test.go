package proxy

import (
	"errors"
	"net"
	"runtime"
	"syscall"
	"testing"
	"time"
)

// freeAddr is a 127.0.0.1 address with a port that was free when checked.
func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

// D93: a computer that is still starting (never in contact with the others
// yet) does not listen on its client port at all, so a client is refused
// by the operating system, which libpq moves past to the next host. Once
// the view is trustworthy the port opens and clients are served.
func TestOpenWhenTrustedRefusesUntilTrusted(t *testing.T) {
	a := newBackend(t, "A")
	r := newRouter(1, "A")
	r.v.LastContact = time.Time{}
	addr := freeAddr(t)
	h := start(t, r, newNet(a), newVerifier(), func(c *Config) {
		c.ListenAddrs = []string{addr}
		c.OpenWhenTrusted = true
	})
	for range 3 {
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err == nil {
			c.Close()
			t.Fatal("the client port accepted a connection before the view was trustworthy")
		}
		// Windows retries a refused connect until the timeout.
		if runtime.GOOS != "windows" && !errors.Is(err, syscall.ECONNREFUSED) {
			t.Fatalf("dial before trust: %v, want connection refused", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if n := len(h.p.Addrs()); n != 0 {
		t.Fatalf("%d listeners before trust", n)
	}
	if st := h.p.Stats(); st.Total != 0 || st.RefusedNoView != 0 {
		t.Fatalf("stats before trust: %+v", st)
	}

	r.set(func(v *View) { v.LastContact = time.Now() })
	r.keepContact(t, 50*time.Millisecond)
	eventually(t, 2*time.Second, "the client port open", func() bool { return len(h.p.Addrs()) == 1 })
	if got := h.addr(); got != addr {
		t.Fatalf("listening on %s, want %s", got, addr)
	}
	h.mustConnect("A")
}

// A port taken by another program when the view becomes trustworthy: the
// proxy keeps trying and opens it once it is free; New never fails on it.
func TestOpenWhenTrustedRetriesBusyPort(t *testing.T) {
	a := newBackend(t, "A")
	r := newRouter(1, "A")
	r.keepContact(t, 50*time.Millisecond)
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := busy.Addr().String()
	h := start(t, r, newNet(a), newVerifier(), func(c *Config) {
		c.ListenAddrs = []string{addr}
		c.OpenWhenTrusted = true
	})
	time.Sleep(100 * time.Millisecond)
	if n := len(h.p.Addrs()); n != 0 {
		t.Fatalf("%d listeners while the port is taken", n)
	}
	busy.Close()
	eventually(t, 2*time.Second, "the client port open", func() bool { return len(h.p.Addrs()) == 1 })
	h.mustConnect("A")
}

func TestOpenWhenTrustedNotWithListeners(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, err = New(Config{Listeners: []net.Listener{ln}, OpenWhenTrusted: true, Router: newRouter(1, "A"), Dial: newNet().dial, Verifier: newVerifier()})
	if err == nil {
		t.Fatal("OpenWhenTrusted with Listeners was accepted")
	}
}
