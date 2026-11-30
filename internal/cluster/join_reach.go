package cluster

import (
	"context"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"coyotedb.com/coyote/internal/cluster/transport"
	"coyotedb.com/coyote/internal/netdetect"
	"coyotedb.com/coyote/internal/pki"
)

// Can the database reach the joiner, and where (easy add, 2026-11-29)?
//
// Before admitting a joiner, the leader connects to the addresses it
// announces. A computer no member can reach would otherwise be admitted,
// count as a member, and never take part: the database is weaker than
// before, and the joiner waits for ever.
//
// A joiner of this version proves each address is really it: while its
// join request is out it answers TLS 1.3 on its cluster listener with a
// throw-away certificate for the key of its certificate request
// (addrProofALPN), so the leader's handshake succeeds only if the
// process holding that key is behind the address. Something else that
// answers there (a router's port forward, another program, another
// CoyoteDB) fails the check. An older joiner (no AddrProof) is checked
// with a plain TCP connect, as before.
//
// If none of its addresses (or no address at all: inside a container
// whose own addresses are private, D51) proves, the leader also tries the
// joiner's source address as the first member saw it, on the joiner's
// listening port: "the address the database sees". If the joiner proves
// itself there, the refusal carries that address (Error.SeenAs) and the
// joiner tries once more announcing it. Nothing is written for a refused
// joiner and the invite code stays unused. No Raft command or state field
// changes: this is the leader's own decision before it proposes AddMember.

// addrProofALPN names the address proof on the joiner's listener.
const addrProofALPN = "coyote-addr-proof/1"

// joinerDialTimeout bounds the leader's dial-back to a joiner.
const joinerDialTimeout = 5 * time.Second

// checkJoinerReachable runs on the leader before a joiner is admitted.
//
// Only a joiner that presents a valid, unused, unexpired secret is
// dialled, so the check cannot be used to make the leader connect
// anywhere: the announced addresses are the joiner's to choose, the seen
// address is its own source address. A retry of a join that already
// committed (same node and key) is not checked again: it is a member.
func (n *Node) checkJoinerReachable(ctx context.Context, req joinRequest) error {
	st := n.fsm.State()
	s, ok := st.JoinSecrets[hashSecret(req.Secret)]
	if !ok || req.ClusterID != st.ClusterID {
		return nil // admit refuses it with the right words
	}
	// A used secret is either a retry of a committed join (a member
	// already) or refused by admit; an expired one is refused by admit.
	if s.Used || !n.now().Before(s.ExpiresAt) {
		return nil
	}
	addrs := req.Member.Addresses
	if !req.AddrProof && len(addrs) == 0 {
		return nil // an older joiner without addresses: admit refuses it
	}
	timeout := min(n.timing.DialTimeout, joinerDialTimeout)
	if timeout <= 0 {
		timeout = joinerDialTimeout
	}
	reach := func(as []string) bool { return reachAny(ctx, as, timeout, n.cfg.DialRedirect) }
	if req.AddrProof {
		keyHash, err := pki.CSRKeyHash(req.CSR)
		if err != nil {
			return nil // admit refuses the request itself
		}
		reach = func(as []string) bool { return proveAny(ctx, as, keyHash, timeout, n.cfg.DialRedirect) }
	}
	if len(addrs) > 0 && reach(addrs) {
		return nil
	}
	if req.AddrProof {
		if seen := seenAddr(req.SeenFrom, req.ListenPort); seen != "" && !slices.Contains(addrs, seen) && reach([]string{seen}) {
			n.log.Info("join refused: the joiner answers at the address it is seen at, not at the ones it announced",
				"name", req.Member.Name, "addresses", addrs, "seen_as", seen)
			msg := ErrJoinerUnreachable.Msg + ": it tried " + strings.Join(addrs, ", ")
			if len(addrs) == 0 {
				msg = ErrJoinerUnreachable.Msg + ": it gave no address"
			}
			return &Error{Code: ErrJoinerUnreachable.Code, Msg: msg + "; it answers at " + seen, SeenAs: seen}
		}
	}
	n.log.Warn("join refused: the joiner's addresses do not answer", "name", req.Member.Name, "addresses", addrs, "seen_from", req.SeenFrom)
	if len(addrs) == 0 {
		return errorf(ErrJoinerUnreachable, "it gave no address")
	}
	return errorf(ErrJoinerUnreachable, "it tried %s", strings.Join(addrs, ", "))
}

// seenAddr is the joiner's source address on its listening port, or ""
// when that address cannot be one other computers use: loopback (another
// container or program on the leader's own computer), link-local,
// a container network's (D51: only that computer reaches it), Docker
// Desktop's own network (dockerDesktopNet), and IPv6
// (temporary "privacy" addresses change within a day; a lasting address
// is the person's to give). Only IPv4 is offered.
func seenAddr(from string, port int) string {
	if port <= 0 || port > 65535 {
		return ""
	}
	a, err := netip.ParseAddr(from)
	if err != nil {
		return ""
	}
	a = a.Unmap()
	if !a.Is4() || a.IsLoopback() || a.IsUnspecified() || a.IsLinkLocalUnicast() || a.IsMulticast() || netdetect.ContainerPrivate(a) || dockerDesktopNet.Contains(a) {
		return ""
	}
	return net.JoinHostPort(a.String(), strconv.Itoa(port))
}

// dockerDesktopNet is Docker Desktop's own virtual-machine network (its
// default). A member in a Docker Desktop container sees every connection
// that comes through a published port from this address (the gateway),
// and a joiner in another container on the same computer is reachable
// there only from that computer: never an address for the others.
var dockerDesktopNet = netip.MustParsePrefix("192.168.65.0/24")

// joinSource is the joiner's source address, as the member it connected
// to sees it; "" on a member's stream (a forwarded join keeps the value
// the first member set).
func joinSource(s *transport.Stream, member bool) string {
	if member || s == nil || s.Conn == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(s.RemoteAddr().String())
	if err != nil {
		return ""
	}
	return host
}

// reachAny reports whether a TCP connection opens to any of addrs within
// timeout. redirect, if set, rewrites each address first (chaos tests).
func reachAny(ctx context.Context, addrs []string, timeout time.Duration, redirect func(string) string) bool {
	return anyOf(ctx, addrs, timeout, redirect, func(ctx context.Context, c net.Conn) error { return nil })
}

// proveAny reports whether, at any of addrs, the process holding the key
// with keyHash (pki.CSRKeyHash) completes a TLS 1.3 handshake. TLS 1.3
// makes the server sign the handshake, which includes this side's fresh
// random, so a recorded answer cannot be replayed.
func proveAny(ctx context.Context, addrs []string, keyHash string, timeout time.Duration, redirect func(string) string) bool {
	cfg := &tls.Config{
		MinVersion:         tls.VersionTLS13,
		NextProtos:         []string{addrProofALPN},
		InsecureSkipVerify: true, // the check is the key hash below, not a chain
		ServerName:         "joiner.invalid",
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 {
				return errors.New("no certificate")
			}
			leaf, err := x509.ParseCertificate(raw[0])
			if err != nil {
				return err
			}
			if h, err := publicKeyHash(leaf.PublicKey); err != nil || h != keyHash {
				return errors.New("not the joiner's key")
			}
			return nil
		},
	}
	return anyOf(ctx, addrs, timeout, redirect, func(ctx context.Context, c net.Conn) error {
		tc := tls.Client(c, cfg)
		if err := tc.HandshakeContext(ctx); err != nil {
			return err
		}
		if tc.ConnectionState().NegotiatedProtocol != addrProofALPN {
			return errors.New("no address proof")
		}
		return nil
	})
}

// anyOf dials addrs in parallel and reports whether check passed on any.
func anyOf(ctx context.Context, addrs []string, timeout time.Duration, redirect func(string) string, check func(context.Context, net.Conn) error) bool {
	if len(addrs) == 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ok := make(chan bool, len(addrs))
	for _, a := range addrs {
		go func() {
			if redirect != nil {
				a = redirect(a)
			}
			var d net.Dialer
			c, err := d.DialContext(ctx, "tcp", a)
			if err != nil {
				ok <- false
				return
			}
			defer c.Close()
			if dl, has := ctx.Deadline(); has {
				_ = c.SetDeadline(dl)
			}
			ok <- check(ctx, c) == nil
		}()
	}
	for range addrs {
		if <-ok {
			return true
		}
	}
	return false
}

// publicKeyHash is pki.CSRKeyHash's hash of a public key.
func publicKeyHash(pub any) (string, error) {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(der)
	return hex.EncodeToString(h[:]), nil
}

// addrProver answers the leader's address proof on the joiner's cluster
// listener while its join request is out. stop hands the listener back
// unchanged (open() then serves the cluster on it).
type addrProver struct {
	ln   *net.TCPListener
	cfg  *tls.Config
	quit chan struct{}
	done chan struct{}
	wg   sync.WaitGroup
}

// startAddrProof starts the prover; ok false when ln is not a TCP
// listener (then the join announces no proof and is checked by TCP).
func startAddrProof(ln net.Listener, key *ecdsa.PrivateKey) (*addrProver, bool) {
	tl, isTCP := ln.(*net.TCPListener)
	if !isTCP || key == nil {
		return nil, false
	}
	cert, err := proofCert(key)
	if err != nil {
		return nil, false
	}
	p := &addrProver{
		ln:   tl,
		cfg:  &tls.Config{MinVersion: tls.VersionTLS13, NextProtos: []string{addrProofALPN}, Certificates: []tls.Certificate{cert}},
		quit: make(chan struct{}),
		done: make(chan struct{}),
	}
	go p.loop()
	return p, true
}

func (p *addrProver) loop() {
	defer close(p.done)
	for {
		c, err := p.ln.Accept()
		if err != nil {
			select {
			case <-p.quit:
				return
			default:
			}
			time.Sleep(20 * time.Millisecond) // a passing error (too many files)
			continue
		}
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(joinerDialTimeout))
			_ = tls.Server(c, p.cfg).Handshake()
		}()
	}
}

// stop ends the prover and leaves the listener as it was.
func (p *addrProver) stop() {
	if p == nil {
		return
	}
	close(p.quit)
	_ = p.ln.SetDeadline(time.Now()) // wakes Accept
	<-p.done
	p.wg.Wait()
	_ = p.ln.SetDeadline(time.Time{})
}

// proofCert is a short-lived self-signed certificate for key: it only
// carries the public key the leader compares.
func proofCert(key *ecdsa.PrivateKey) (tls.Certificate, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "coyote joiner"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("address proof certificate: %w", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

// joinListen is listen() for a joiner: with no address given and a
// listener on all interfaces (inside a container whose own addresses
// nobody else can reach, D51) it announces none, and the leader finds
// the address it sees this computer at (seenAddr).
func joinListen(cfg *Config) (net.Listener, []string, error) {
	if len(cfg.AdvertiseAddrs) > 0 {
		return listen(cfg)
	}
	ln := cfg.Listener
	cfg.Listener = nil // used once
	if ln == nil {
		var err error
		if ln, err = Listen(cfg.Timing, cfg.ListenAddr); err != nil {
			return nil, nil, err
		}
	}
	a, ok := ln.Addr().(*net.TCPAddr)
	if ok && a.IP.IsUnspecified() {
		return ln, nil, nil
	}
	cfg.Listener = ln
	return listen(cfg)
}

// listenPort is ln's port, 0 if unknown.
func listenPort(ln net.Listener) int {
	if a, ok := ln.Addr().(*net.TCPAddr); ok {
		return a.Port
	}
	return 0
}
