package agent

import (
	"cmp"
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"time"

	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/netdetect"
)

// In a Docker or Podman container the person and their app are outside it
// (D87, D89). `coyote conninfo` (run with docker exec) and the control
// panel's Connect page (GET /v1/connection "outside") both use OutsideHere
// to pick the addresses an app outside the container can use, so the two
// print the same string.

// AppHostsEnv lists the addresses apps outside the containers use
// (host:port, comma-separated), for when the computers know each other
// only by container names and the app port is published elsewhere: the
// try-it compose file sets it to its published 127.0.0.1 ports. The agent
// (the container's main process) and `docker exec` share the container's
// environment, so both read the same value.
const AppHostsEnv = brand.EnvPrefix + "APP_HOSTS"

// Outside is the addresses an app outside the container uses.
type Outside struct {
	// Hosts are host:port; empty when none is known here.
	Hosts []string
	// Dropped are the cluster's hosts only containers can use.
	Dropped []string
	// FromEnv: Hosts come from COYOTE_APP_HOSTS.
	FromEnv bool
}

// OutsideHere is OutsideHosts with this process's COYOTE_APP_HOSTS and
// the system's resolver.
func OutsideHere(ctx context.Context, hosts []string) (Outside, error) {
	env := os.Getenv(AppHostsEnv)
	lookup := func(ctx context.Context, h string) ([]netip.Addr, error) {
		return net.DefaultResolver.LookupNetIP(ctx, "ip", h)
	}
	out, dropped, err := OutsideHosts(ctx, hosts, env, lookup)
	return Outside{Hosts: out, Dropped: dropped, FromEnv: strings.TrimSpace(env) != ""}, err
}

// OutsideHosts picks the hosts an app outside the container can use.
// env (COYOTE_APP_HOSTS) wins when set. Otherwise each host of the
// cluster's string is kept unless every address it stands for is one only
// containers use (a container name resolving to the Docker network, a
// container-network or loopback address); those are returned as dropped.
// A name that does not resolve here is kept: it is what was given.
func OutsideHosts(ctx context.Context, hosts []string, env string, lookup func(context.Context, string) ([]netip.Addr, error)) (out, dropped []string, err error) {
	if env = strings.TrimSpace(env); env != "" {
		for _, hp := range strings.Split(env, ",") {
			hp = strings.TrimSpace(hp)
			if hp == "" {
				continue
			}
			h, p, err := net.SplitHostPort(hp)
			if err != nil || h == "" || p == "" {
				return nil, nil, fmt.Errorf("%s has %q, which is not HOST:PORT (for example 127.0.0.1:5432)", AppHostsEnv, hp)
			}
			out = append(out, hp)
		}
		if len(out) == 0 {
			return nil, nil, fmt.Errorf("%s is set but lists no address", AppHostsEnv)
		}
		return out, nil, nil
	}
	for _, hp := range hosts {
		h, _, err := net.SplitHostPort(hp)
		if err != nil {
			continue
		}
		var addrs []netip.Addr
		if a, err := netip.ParseAddr(h); err == nil {
			addrs = []netip.Addr{a}
		} else if lookup != nil {
			lctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			addrs, _ = lookup(lctx, h)
			cancel()
		}
		if len(addrs) > 0 && allContainerOnly(addrs) {
			dropped = append(dropped, hp)
			continue
		}
		out = append(out, hp)
	}
	return out, dropped, nil
}

// dockerDesktopVM is Docker Desktop's own virtual-machine network (as
// cluster.dockerDesktopNet): never an address for an app outside.
var dockerDesktopVM = netip.MustParsePrefix("192.168.65.0/24")

// allContainerOnly: every address is one an app outside never uses
// (loopback, link-local, a container network, Docker Desktop's own VM
// network).
func allContainerOnly(addrs []netip.Addr) bool {
	for _, a := range addrs {
		a = a.Unmap()
		if !(a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsUnspecified() || netdetect.ContainerPrivate(a) || dockerDesktopVM.Contains(a)) {
			return false
		}
	}
	return true
}

// ContainerRef names this container in a command run on the computer that
// runs it: its ID (netdetect.ContainerID), else CONTAINER. note says which,
// in one plain sentence without a full stop.
func ContainerRef(id string) (ref, note string) {
	if id != "" {
		return id, fmt.Sprintf("%s is this container's ID; its name works too, docker ps shows both", id)
	}
	return "CONTAINER", fmt.Sprintf("CONTAINER is the container's name, for example %s; docker ps shows it", brand.Command)
}

// containerDashboardCmd is the command, run on the computer that runs
// this container, that prints a new sign-in link.
func containerDashboardCmd(kind, id string) string {
	ref, _ := ContainerRef(id)
	return cmp.Or(netdetect.Runtime(kind), "docker") + " exec " + ref + " " + brand.Command + " dashboard"
}
