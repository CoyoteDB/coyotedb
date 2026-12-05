package netdetect

import (
	"net/netip"
	"slices"
	"testing"
)

func TestLinksFrom(t *testing.T) {
	ip := func(ss ...string) []netip.Addr {
		var out []netip.Addr
		for _, s := range ss {
			out = append(out, netip.MustParseAddr(s))
		}
		return out
	}
	lo := link{loop: true, addrs: ip("127.0.0.1", "::1")}
	placeholders := []link{{driver: ""}, {driver: "ipip"}, {driver: "sit"}} // tunl0, sit0, ...: no address
	cases := []struct {
		name string
		ls   []link
		own  bool
		veth []netip.Addr
	}{
		{"default bridge", append([]link{lo, {driver: "veth", addrs: ip("172.17.0.3", "fe80::1")}}, placeholders...), true, ip("172.17.0.3")},
		{"user network 192.168", []link{lo, {driver: "veth", addrs: ip("192.168.250.2")}}, true, ip("192.168.250.2")},
		{"two networks", []link{lo, {driver: "veth", addrs: ip("10.250.1.2")}, {driver: "veth", addrs: ip("192.168.251.2", "fd00::2")}}, true, ip("10.250.1.2", "192.168.251.2", "fd00::2")},
		{"macvlan", []link{lo, {driver: "macvlan", addrs: ip("192.168.1.50")}}, false, nil},
		{"ipvlan", []link{lo, {driver: "ipvlan", addrs: ip("192.168.1.51")}}, false, nil},
		{"host network", append([]link{lo,
			{driver: "virtio_net", addrs: ip("192.168.1.10")},
			{driver: "bridge", addrs: ip("172.17.0.1")},
			{driver: "veth", addrs: ip("fe80::5")},
			{driver: "veth", addrs: ip("192.168.65.3")},
		}, placeholders...), false, ip("192.168.65.3")},
		{"pasta tap", []link{lo, {driver: "tun", addrs: ip("192.168.1.10")}}, false, nil},
		{"driver unknown", []link{lo, {driver: "", addrs: ip("192.168.250.2")}}, false, nil},
		{"loopback only", []link{lo}, false, nil},
		{"nothing", nil, false, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := linksFrom(c.ls)
			if got.OwnNetwork != c.own || !slices.Equal(got.VethAddrs, c.veth) {
				t.Fatalf("got %+v, want own=%v veth=%v", got, c.own, c.veth)
			}
			for _, a := range c.veth {
				if !got.Veth(a) {
					t.Errorf("Veth(%s) = false", a)
				}
			}
			if got.Veth(netip.MustParseAddr("192.0.2.1")) {
				t.Error("Veth of an address not listed")
			}
		})
	}
}
