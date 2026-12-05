package netdetect

import (
	"net/netip"
	"os"
	"runtime"
	"strings"
)

// TestContainerEnv forces Container to report a container of that kind
// ("docker", ...), or none with "none". Integration tests only; unset in
// normal use.
const TestContainerEnv = "COYOTE_TEST_CONTAINER"

// Container reports whether this program runs inside a container (Docker,
// Podman, Kubernetes, LXC, systemd-nspawn) and of which kind. Inside one
// with its own network, the addresses this package finds belong to the
// container's private network, which other computers cannot reach.
func Container() (kind string, ok bool) {
	if v := os.Getenv(TestContainerEnv); v != "" {
		return v, v != "none"
	}
	if runtime.GOOS != "linux" {
		return "", false // Docker Desktop and the like run Linux containers
	}
	return containerFrom(func(p string) bool {
		_, err := os.Stat(p)
		return err == nil
	}, os.ReadFile, os.Getenv)
}

// containerFrom is Container's pure part.
func containerFrom(exists func(string) bool, read func(string) ([]byte, error), getenv func(string) string) (string, bool) {
	switch {
	case exists("/.dockerenv"):
		return "docker", true
	case exists("/run/.containerenv"):
		return "podman", true
	}
	// Podman, LXC and systemd-nspawn set "container" for PID 1's tree.
	if v := getenv("container"); v != "" {
		return v, true
	}
	if b, err := read("/proc/1/cgroup"); err == nil {
		s := string(b)
		for _, k := range []string{"kubepods", "docker", "libpod", "containerd", "lxc"} {
			if strings.Contains(s, k) {
				if k == "kubepods" {
					return "kubernetes", true
				}
				return k, true
			}
		}
	}
	// cgroup v2 hides the path ("0::/"); the container's own files show it.
	if b, err := read("/proc/self/mountinfo"); err == nil {
		s := string(b)
		switch {
		case strings.Contains(s, "/docker/containers/"):
			return "docker", true
		case strings.Contains(s, "/containers/storage/"):
			return "podman", true
		}
	}
	return "", false
}

// ContainerID is this container's ID, shortened to the 12 characters
// `docker ps` shows (Docker and Podman accept it wherever a container's
// name goes: `docker cp ID:/path .`, `docker exec ID …`), or "" when it
// cannot be found. The container's name is not visible from inside it;
// its ID is: the engine mounts the container's own hostname file from a
// folder named after the full ID. Outside Linux it is always "".
func ContainerID() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	b, _ := os.ReadFile("/proc/self/mountinfo")
	host, _ := os.Hostname()
	return containerIDFrom(string(b), host)
}

// containerIDFrom is ContainerID's pure part: the ID in the folder the
// engine mounts /etc/hostname (and /etc/hosts, /etc/resolv.conf) from,
// else a hostname that is a short ID (Docker's default when no
// --hostname is given).
func containerIDFrom(mountinfo, hostname string) string {
	for _, line := range strings.Split(mountinfo, "\n") {
		for _, marker := range []string{"/docker/containers/", "/overlay-containers/"} {
			_, rest, ok := strings.Cut(line, marker)
			if !ok {
				continue
			}
			id, _, _ := strings.Cut(rest, "/")
			if len(id) == 64 && isHex(id) {
				return id[:12]
			}
		}
	}
	if len(hostname) == 12 && isHex(hostname) {
		return hostname
	}
	return ""
}

func isHex(s string) bool {
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return s != ""
}

// Runtime is the command that runs containers of a kind Container reports
// ("docker" or "podman"), or "" for other kinds (Kubernetes, LXC, ...) and
// outside a container, where no `docker exec` or `docker cp` line applies.
func Runtime(kind string) string {
	switch kind {
	case "docker", "podman":
		return kind
	}
	return ""
}

// Container networks: Docker's bridges come from 172.16.0.0/12, Podman's
// default network is 10.88.0.0/16, rootless Podman's slirp/pasta uses
// 10.0.2.0/24.
var containerNets = []netip.Prefix{
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("10.88.0.0/16"),
	netip.MustParsePrefix("10.0.2.0/24"),
}

// ContainerPrivate reports an address that, inside a container, almost
// certainly belongs to the container's own network (unreachable from
// other computers).
func ContainerPrivate(a netip.Addr) bool {
	a = a.Unmap()
	for _, p := range containerNets {
		if p.Contains(a) {
			return true
		}
	}
	return false
}
