package agent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"sync/atomic"
	"time"

	"coyotedb.com/coyote/internal/cluster"
	"coyotedb.com/coyote/internal/pg"
	"coyotedb.com/coyote/internal/proxy"
)

// DefaultClientPort is where clients connect (the proxy, safety rule 10).
const DefaultClientPort = 5432

// Witnesses do not run the proxy. A witness has no Postgres, it is often a
// small machine whose only job is to vote, and it is not in any connection
// string (those list the data nodes); carrying client traffic through its
// tunnel would add a hop and a failure point for no gain.

// clusterRouter is the proxy's view of the cluster: epoch and primary from
// the replicated state (refreshed on every change), last quorum contact
// from Raft (cheap: no I/O).
type clusterRouter struct {
	cn    *cluster.Node
	cur   atomic.Pointer[routeView]
	ch    chan struct{}
	lease time.Duration
}

type routeView struct {
	epoch   uint64
	primary string
	lease   time.Duration
}

func newClusterRouter(cn *cluster.Node) *clusterRouter {
	r := &clusterRouter{cn: cn, ch: make(chan struct{}, 1)}
	r.update(cn.State())
	return r
}

func (r *clusterRouter) update(st cluster.State) {
	lease := st.Settings.LeaseDuration
	if st.Lease.Duration > 0 {
		lease = st.Lease.Duration
	}
	nv := &routeView{epoch: st.Epoch, primary: st.PrimaryID, lease: lease}
	if old := r.cur.Load(); old != nil && *old == *nv {
		return
	}
	r.cur.Store(nv)
	select {
	case r.ch <- struct{}{}:
	default:
	}
}

// run follows state changes until ctx ends.
func (r *clusterRouter) run(ctx context.Context) {
	sub := r.cn.Subscribe()
	defer sub.Close()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sub.C:
			r.update(r.cn.State())
		}
	}
}

// View implements proxy.Router. LastContact is conservative (see
// cluster.Node.QuorumContact): it is never later than the true moment the
// leader last held a quorum.
func (r *clusterRouter) View() proxy.View {
	v := r.cur.Load()
	return proxy.View{Epoch: v.epoch, Primary: v.primary, LastContact: r.cn.QuorumContact(), Lease: v.lease}
}

// Changed implements proxy.Router.
func (r *clusterRouter) Changed() <-chan struct{} { return r.ch }

// healthVerifier is proxy.PGVerifier with the health role's password taken
// from the cluster state at each check (it exists only once the first
// primary has published the secrets).
type healthVerifier struct{ cn *cluster.Node }

func (h healthVerifier) InRecovery(ctx context.Context, conn net.Conn) (bool, error) {
	s := h.cn.State().PGSecrets
	if s == nil {
		return false, errors.New("there are no database passwords yet")
	}
	v := proxy.PGVerifier{User: pg.HealthUser, Password: pg.HealthPassword(s.Superuser)}
	return v.InRecovery(ctx, conn)
}

// dialPG opens a byte stream to node id's Postgres: the local port for this
// node, the mTLS tunnel otherwise.
func (a *Agent) dialPG(ctx context.Context, id string) (net.Conn, error) {
	if id == a.cn.ID() {
		addr := a.localPGAddr()
		if addr == "" {
			return nil, errors.New("PostgreSQL is not running on this computer")
		}
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}
	return a.cn.PGDialer()(ctx, id)
}

// proxyListen is the proxy's listen address: the cluster listener's host
// with the client port.
func (a *Agent) proxyListen() string {
	host, _, err := net.SplitHostPort(a.listen)
	if err != nil {
		host = ""
	}
	return net.JoinHostPort(host, strconv.Itoa(a.clientPort))
}

// startProxy starts the client port's proxy. It runs after the tunnel
// exists and is shut down before Postgres stops (see Run). The port itself
// opens once this computer has a trustworthy view of the cluster (D93):
// until then a client is refused and a multi-host client tries the next
// computer.
func (a *Agent) startProxy(ctx context.Context) error {
	r := newClusterRouter(a.cn)
	go r.run(ctx)
	p, err := proxy.New(proxy.Config{
		ListenAddrs:     []string{a.proxyListen()},
		OpenWhenTrusted: true,
		Router:          r,
		Dial:            a.dialPG,
		Verifier:        healthVerifier{a.cn},
		Logger:          a.log.With("component", "proxy"),
		RequireTLS:      true,
	})
	if err != nil {
		if addrInUse(err) {
			return &ExitError{Code: 1, Msg: portInUseMessage(a.clientPort, a.ownPorts()...)}
		}
		return fmt.Errorf("open the client port: %w", err)
	}
	a.proxy.Store(p)
	return nil
}

// stopProxy closes the client port: waiting clients are released, piped
// ones get a short grace to finish, then everything is closed.
func (a *Agent) stopProxy() {
	p := a.proxy.Swap(nil)
	if p == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := p.Shutdown(ctx); err != nil && !errors.Is(err, proxy.ErrClosed) {
		a.log.Info("proxy shutdown cut connections", "err", err)
	}
}

// portInUseMessage explains a busy client port and offers the next free
// one (one form with the other port messages, portMsg). skip: ports this
// node itself is about to use (its PostgreSQL, control and cluster ports),
// never offered.
func portInUseMessage(port int, skip ...int) string {
	msg := fmt.Sprintf("Port %d, where apps connect, is already in use by another program on this computer (often another PostgreSQL). Nothing was changed.", port)
	if next := nextFreePort(port+1, 50, skip); next > 0 {
		return msg + fmt.Sprintf(" Start again with --client-port %d (a free port), or stop the other program.", next)
	}
	return msg + " Stop the other program, or start again with --client-port N and a free port."
}

// ownPorts are the other ports this node binds (never offered as free).
func (a *Agent) ownPorts() []int {
	ports := []int{a.pgPort, a.ctlPort}
	if a.st != nil {
		ports = append(ports, a.st.get().TunnelPort)
	}
	if _, p, err := net.SplitHostPort(a.listen); err == nil {
		if n, err := strconv.Atoi(p); err == nil {
			ports = append(ports, n)
		}
	}
	return ports
}

// nextFreePort is the first port from `from` that is free both on
// 127.0.0.1 and on every address (audit B2: on macOS a wildcard bind
// succeeds while another program holds 127.0.0.1:N, which is where
// PostgreSQL listens by default), and not in skip.
func nextFreePort(from, tries int, skip []int) int {
	for p := from; p < from+tries && p <= 65535; p++ {
		if slices.Contains(skip, p) {
			continue
		}
		if portFree(net.JoinHostPort("127.0.0.1", strconv.Itoa(p))) && portFree(net.JoinHostPort("", strconv.Itoa(p))) {
			return p
		}
	}
	return 0
}

func portFree(addr string) bool {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return false
	}
	ln.Close()
	return true
}
