package netdetect

import "net/netip"

// ContainerLinks tells, inside a Docker or Podman container, which of its
// own addresses sit on a veth link: the private end of a container
// network (Docker's default bridge, a user-defined network, a Compose
// network, Podman's networks), whatever address range that network uses.
// Docker itself hands out 192.168.x or 10.x subnets once its 172.16/12
// pool is used up, and people pick their own with --subnet, so the address
// alone cannot tell such a network from a LAN (D93).
//
// OwnNetwork is true when every interface that has an address (other than
// loopback and link-local) is a veth: the container has its own network
// namespace and is reached from its host only through published ports.
// It is false when any addressed interface is something else: a real
// network card, a bridge (docker0 is one), a bond, a tap device, macvlan
// or ipvlan (a container with its own address on the LAN), as with
// --network host, where the container shares the host's interfaces.
// When the interfaces cannot be read, or outside Linux, the result is
// empty (no veth addresses, OwnNetwork false), so callers keep the
// address-range rule alone.
type ContainerLinks struct {
	VethAddrs  []netip.Addr
	OwnNetwork bool
}

// Veth reports whether a is one of the veth addresses.
func (l ContainerLinks) Veth(a netip.Addr) bool {
	a = a.Unmap()
	for _, v := range l.VethAddrs {
		if v == a {
			return true
		}
	}
	return false
}

// link is one interface for linksFrom: its driver as the kernel reports
// it ("veth", "bridge", "virtio_net", "macvlan", ...; "" when unknown),
// whether it is loopback, and its addresses.
type link struct {
	driver string
	loop   bool
	addrs  []netip.Addr
}

// linksFrom is Links' pure part.
func linksFrom(ls []link) ContainerLinks {
	var out ContainerLinks
	addressed, allVeth := 0, true
	for _, l := range ls {
		if l.loop {
			continue
		}
		var usable []netip.Addr
		for _, a := range l.addrs {
			a = a.Unmap()
			if a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsUnspecified() || a.IsMulticast() {
				continue
			}
			usable = append(usable, a)
		}
		if len(usable) == 0 {
			continue // tunnel placeholders (tunl0, sit0, ...), links without an address
		}
		addressed++
		if l.driver != "veth" {
			allVeth = false
			continue
		}
		out.VethAddrs = append(out.VethAddrs, usable...)
	}
	out.OwnNetwork = addressed > 0 && allVeth
	return out
}
