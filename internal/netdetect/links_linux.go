package netdetect

import (
	"net"
	"net/netip"
	"strings"

	"golang.org/x/sys/unix"
)

// Links reads ContainerLinks from this network namespace. Each interface's
// driver comes from the ethtool driver query (what `ethtool -i` shows),
// which needs no privileges.
func Links() ContainerLinks {
	nifs, err := net.Interfaces()
	if err != nil {
		return ContainerLinks{}
	}
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return ContainerLinks{}
	}
	defer unix.Close(fd)
	ls := make([]link, 0, len(nifs))
	for _, ni := range nifs {
		l := link{loop: ni.Flags&net.FlagLoopback != 0}
		if info, err := unix.IoctlGetEthtoolDrvinfo(fd, ni.Name); err == nil {
			l.driver = strings.TrimRight(string(info.Driver[:]), "\x00")
		}
		as, err := ni.Addrs()
		if err != nil {
			return ContainerLinks{}
		}
		for _, ia := range as {
			if pn, ok := ia.(*net.IPNet); ok {
				if a, ok := netip.AddrFromSlice(pn.IP); ok {
					l.addrs = append(l.addrs, a.Unmap())
				}
			}
		}
		ls = append(ls, l)
	}
	return linksFrom(ls)
}
