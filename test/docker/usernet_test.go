//go:build docker

package docker

import (
	"context"
	"fmt"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"coyotedb.com/coyote/test/testports"
)

// TestDockerPanelUserNetwork (D93): a container on a Docker network whose
// subnet looks like a LAN (192.168.x, 10.x: user-defined networks, Compose
// once Docker's 172.16/12 pool is used up) still has its own network. The
// image's COYOTE_DASHBOARD_LISTEN is used, so the setup page published as
// -p 127.0.0.1:PORT:PORT opens from the host with the link in docker logs.
// Before D93 the program judged the network by its address, listened on
// 127.0.0.1 inside the container and said a browser reaches it directly;
// the published port reached nothing.
//
// The other side of the rule, on the same engine: --network host and a
// macvlan network (the container's own address on a network) still keep
// the page on 127.0.0.1 inside the container.
func TestDockerPanelUserNetwork(t *testing.T) {
	img := image(t)
	r := newRig(t, img)
	for _, c := range []struct{ name, subnet string }{
		{"net192", "192.168.250.0/24"},
		{"net10", "10.251.77.0/24"},
	} {
		t.Run(c.name, func(t *testing.T) {
			net := prefix + "un-" + c.name
			mkNetwork(t, net, "--subnet", c.subnet)
			n := node{name: "un-" + c.name}
			ctl, err := testports.Free()
			if err != nil {
				t.Fatal(err)
			}
			rmNode(t, n)
			dockerT(t, 2*time.Minute, "run", "-d", "--name", n.container(), "--network", net,
				"--shm-size", "256m", "-p", fmt.Sprintf("127.0.0.1:%d:%d", ctl, ctl),
				"-v", n.volume()+":/data", img, "setup", "--control-port", strconv.Itoa(ctl))
			ip := strings.TrimSpace(dockerT(t, time.Minute, "inspect", "--format", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", n.container()))
			pfx := strings.SplitN(c.subnet, ".", 3)
			if !strings.HasPrefix(ip, pfx[0]+"."+pfx[1]+".") {
				t.Fatalf("container address %q is not on %s", ip, c.subnet)
			}
			tok := r.linkFromLogs(n, ctl)
			logs := allLogs(t, n.container())
			if strings.Contains(logs, "stays on 127.0.0.1") || strings.Contains(logs, "reaches it directly") {
				t.Fatalf("the program thinks it shares the host's network:\n%s", logs)
			}
			base := fmt.Sprintf("http://127.0.0.1:%d", ctl)
			anon := &http.Client{Timeout: 30 * time.Second}
			files := checkRealPanel(t, anon, base, "/login")
			p := signIn(t, ctl, tok)
			if code, b := p.do("GET", "/v1/setup", nil, nil); code != 200 || !strings.Contains(b, `"fresh"`) {
				t.Fatalf("setup view: %d %s", code, b)
			}
			// The guard is unchanged (D52, D89): a Host other than a
			// loopback name on this port is refused.
			if code, b := p.doHdr("GET", "/v1/setup", nil, nil, map[string]string{"Host": fmt.Sprintf("%s:%d", ip, ctl)}); code != 403 {
				t.Fatalf("Host %s: %d %s", ip, code, b)
			}
			if code, b := p.doHdr("GET", "/v1/setup", nil, nil, map[string]string{"Host": fmt.Sprintf("127.0.0.1:%d", ctl+1)}); code != 403 {
				t.Fatalf("Host on another port: %d %s", code, b)
			}
			// The address step: the container's own address is not offered
			// and is refused as the address for other computers.
			p.checkAddressStep()
			if code, b := p.do("POST", "/v1/setup/create", map[string]string{"name": "n1", "advertise": ip}, nil); code != 422 || !strings.Contains(b, "container_address") {
				t.Fatalf("own address %s as the address for others: %d %s", ip, code, b)
			}
			t.Logf("container at %s on %s: the sign-in link from docker logs opened the panel from the host (%d files); Host checks 403; own address not offered, refused with 422", ip, c.subnet, files)
		})
	}

	// Not a container network: the page stays on 127.0.0.1 inside, as
	// before D93.
	for _, c := range []struct{ name, net string }{
		{"host", "host"},
		{"macvlan", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			net := c.net
			if net == "" {
				net = prefix + "un-mv"
				// No parent: Docker makes a dummy link for it.
				mkNetwork(t, net, "-d", "macvlan", "--subnet", "10.252.77.0/24")
			}
			n := node{name: "un-" + c.name}
			ctl, err := testports.Free()
			if err != nil {
				t.Fatal(err)
			}
			rmNode(t, n)
			dockerT(t, 2*time.Minute, "run", "-d", "--name", n.container(), "--network", net,
				"--shm-size", "256m", "-v", n.volume()+":/data", img, "setup", "--control-port", strconv.Itoa(ctl))
			waitFor(t, "the control panel's listen note in docker logs "+n.name, 3*time.Minute, func() error {
				logs := allLogs(t, n.container())
				if !strings.Contains(logs, fmt.Sprintf("stays on 127.0.0.1:%d inside it", ctl)) {
					return fmt.Errorf("no note yet:\n%s", tail(logs, 10))
				}
				return nil
			})
			t.Logf("--network %s: the page stays on 127.0.0.1:%d inside the container", c.name, ctl)
		})
	}
}

// allLogs is docker logs with the container's stderr too (where the
// program prints why the control panel stays on 127.0.0.1).
func allLogs(t *testing.T, container string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "logs", container).CombinedOutput()
	if err != nil {
		t.Fatalf("docker logs %s: %v: %s", container, err, out)
	}
	return string(out)
}

// mkNetwork creates a Docker network for the test and removes it after.
func mkNetwork(t *testing.T, name string, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	_, _ = docker(ctx, "network", "rm", name)
	cancel()
	dockerT(t, 2*time.Minute, append(append([]string{"network", "create"}, args...), name)...)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if out, err := docker(ctx, "network", "rm", name); err != nil {
			t.Errorf("remove network %s: %v %s", name, err, out)
		}
	})
}

// rmNode removes n's container and volume now and when the test ends
// (before its network goes: cleanups run last in, first out).
func rmNode(t *testing.T, n node) {
	t.Helper()
	rm := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_, _ = docker(ctx, "rm", "-f", "-v", n.container())
		_, _ = docker(ctx, "volume", "rm", "-f", n.volume())
	}
	rm()
	t.Cleanup(func() {
		if t.Failed() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			out, _ := docker(ctx, "logs", "--tail", "60", n.container())
			cancel()
			t.Logf("docker logs %s:\n%s", n.container(), out)
		}
		rm()
	})
}
