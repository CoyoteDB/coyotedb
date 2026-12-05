package netdetect

import (
	"errors"
	"io/fs"
	"net/netip"
	"testing"
)

func TestContainerFrom(t *testing.T) {
	none := func(string) ([]byte, error) { return nil, fs.ErrNotExist }
	files := func(m map[string]string) func(string) ([]byte, error) {
		return func(p string) ([]byte, error) {
			if v, ok := m[p]; ok {
				return []byte(v), nil
			}
			return nil, errors.New("no")
		}
	}
	exists := func(set ...string) func(string) bool {
		return func(p string) bool {
			for _, s := range set {
				if s == p {
					return true
				}
			}
			return false
		}
	}
	env := func(v string) func(string) string { return func(string) string { return v } }
	cases := []struct {
		name   string
		exists func(string) bool
		read   func(string) ([]byte, error)
		env    func(string) string
		kind   string
	}{
		{"dockerenv", exists("/.dockerenv"), none, env(""), "docker"},
		{"podman", exists("/run/.containerenv"), none, env(""), "podman"},
		{"nspawn env", exists(), none, env("systemd-nspawn"), "systemd-nspawn"},
		{"cgroup v1 docker", exists(), files(map[string]string{"/proc/1/cgroup": "12:pids:/docker/3f2a\n"}), env(""), "docker"},
		{"kubernetes", exists(), files(map[string]string{"/proc/1/cgroup": "0::/kubepods/besteffort/pod1\n"}), env(""), "kubernetes"},
		{"cgroup v2 + mountinfo", exists(), files(map[string]string{"/proc/1/cgroup": "0::/\n", "/proc/self/mountinfo": "1 2 0:1 /var/lib/docker/containers/abc/hostname /etc/hostname rw\n"}), env(""), "docker"},
		{"plain machine", exists(), files(map[string]string{"/proc/1/cgroup": "0::/init.scope\n", "/proc/self/mountinfo": "22 1 8:1 / / rw\n"}), env(""), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			kind, ok := containerFrom(c.exists, c.read, c.env)
			if kind != c.kind || ok != (c.kind != "") {
				t.Fatalf("got %q %v, want %q", kind, ok, c.kind)
			}
		})
	}
}

func TestContainerIDFrom(t *testing.T) {
	const id = "3f2a1b9c8d7e6f5a4b3c2d1e0f9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d3e2f1a"
	cases := []struct {
		name, mountinfo, hostname, want string
	}{
		// Docker (Docker Desktop's VM too): /etc/hostname comes from the
		// container's folder, whatever --hostname says.
		{"docker", "22 1 8:1 / / rw\n1200 1100 254:1 /docker/containers/" + id + "/hostname /etc/hostname rw,relatime - ext4 /dev/vda1 rw\n", "node1", "3f2a1b9c8d7e"},
		{"podman", "900 800 0:50 /containers/storage/overlay-containers/" + id + "/userdata/hostname /etc/hostname rw - tmpfs tmpfs rw\n", "mac", "3f2a1b9c8d7e"},
		{"default hostname only", "22 1 8:1 / / rw\n", "3f2a1b9c8d7e", "3f2a1b9c8d7e"},
		{"not an id in the folder", "1 2 0:1 /docker/containers/abc/hostname /etc/hostname rw\n", "my-mac", ""},
		{"plain machine", "22 1 8:1 / / rw\n", "my-laptop", ""},
		{"capitals are not an id", "", "3F2A1B9C8D7E", ""},
	}
	for _, c := range cases {
		if got := containerIDFrom(c.mountinfo, c.hostname); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestContainerPrivate(t *testing.T) {
	for s, want := range map[string]bool{
		"172.17.0.5": true, "172.31.255.1": true, "10.88.0.2": true, "10.0.2.100": true,
		"192.168.1.20": false, "10.1.2.3": false, "100.64.0.43": false, "172.32.0.1": false, "::ffff:172.17.0.2": true,
	} {
		if got := ContainerPrivate(netip.MustParseAddr(s)); got != want {
			t.Errorf("%s: %v, want %v", s, got, want)
		}
	}
}

func TestContainerTestHook(t *testing.T) {
	t.Setenv(TestContainerEnv, "docker")
	if k, ok := Container(); !ok || k != "docker" {
		t.Fatalf("hook: %q %v", k, ok)
	}
}
