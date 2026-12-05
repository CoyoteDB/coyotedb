//go:build docker

package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"coyotedb.com/coyote/test/testports"
)

// TestDockerSelfUpdateCompose: the update line on a container Docker
// Compose runs refuses (remaking it outside Compose would leave the file
// naming the old image) and prints the Compose way with this project's
// real services. The test then runs exactly the commands it printed, in
// its order (step 1, the image in the file, is the file's COYOTE_IMAGE
// variable here), and checks every service ends on the new image with the
// data intact.
func TestDockerSelfUpdateCompose(t *testing.T) {
	newImg, _ := updImages(t)
	from := pulled(t, env("COYOTE_UPD_FROM_COMPOSE", "coyotedb/coyote:0.3.2"))
	src, _ := filepath.Abs(env("COYOTE_DOCKER_SRC", filepath.Join("..", "..")))
	file := filepath.Join(src, "docker", "docker-compose.yml")
	project := updPrefix + "compose"
	var ports []string
	for range 3 {
		p, err := testports.Free()
		if err != nil {
			t.Fatal(err)
		}
		ports = append(ports, strconv.Itoa(p))
	}
	image := from
	runCompose := func(timeout time.Duration, args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, "docker", args...)
		cmd.Env = append(os.Environ(), "COYOTE_IMAGE="+image,
			"COYOTE_PORT_NODE1="+ports[0], "COYOTE_PORT_NODE2="+ports[1], "COYOTE_PORT_NODE3="+ports[2])
		out, err := cmd.CombinedOutput()
		if err != nil {
			return string(out), fmt.Errorf("docker %s: %w\n%s", strings.Join(args, " "), err, tail(string(out), 30))
		}
		return string(out), nil
	}
	base := []string{"compose", "-p", project, "-f", file}
	_, _ = runCompose(3*time.Minute, append(base, "down", "-v", "--remove-orphans")...)
	updCleanup(t, false)
	t.Cleanup(func() {
		if t.Failed() {
			out, _ := runCompose(time.Minute, append(base, "logs", "--tail", "40")...)
			t.Logf("---- compose logs ----\n%s", out)
		}
		if os.Getenv("COYOTE_DOCKER_KEEP") == "1" {
			return
		}
		if _, err := runCompose(3*time.Minute, append(base, "down", "-v", "--remove-orphans")...); err != nil {
			t.Error(err)
		}
		updCleanup(t, true)
	})
	if _, err := runCompose(15*time.Minute, append(base, "up", "-d", "--wait", "--wait-timeout", "600", "node1", "node2", "node3", "witness")...); err != nil {
		t.Fatal(err)
	}
	ctr := func(svc string) string { return project + "-" + svc + "-1" }
	statusOf := func(svc string) (status, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		out, err := docker(ctx, "exec", ctr(svc), "coyote", "status", "--json")
		var s status
		if err != nil {
			return s, err
		}
		return s, json.Unmarshal([]byte(out), &s)
	}
	healthy := func() string {
		var main string
		waitFor(t, "the compose database healthy", 10*time.Minute, func() error {
			s, err := statusOf("node1")
			if err != nil {
				if s, err = statusOf("node2"); err != nil {
					return err
				}
			}
			main = s.Cluster.PrimaryName
			if main == "" {
				return fmt.Errorf("no main computer")
			}
			for _, m := range s.Nodes {
				if !m.Reachable {
					return fmt.Errorf("%s not reachable", m.Name)
				}
				if m.Role == "data" && m.Name != main {
					if st, live := s.state(m.Name); st != "standby" || !live || !slices.Contains(s.Cluster.SyncSet, m.Name) {
						return fmt.Errorf("%s is %q live=%v", m.Name, st, live)
					}
				}
			}
			return nil
		})
		return main
	}
	main := healthy()
	sql := func(svc, q string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		cs, err := docker(ctx, "exec", ctr(svc), "coyote", "conninfo", "--admin")
		if err != nil {
			return "", err
		}
		out, err := docker(ctx, "exec", ctr(svc), "psql", strings.TrimSpace(cs), "-X", "-At", "-v", "ON_ERROR_STOP=1", "-c", q)
		return strings.TrimSpace(out), err
	}
	if _, err := sql(main, "CREATE TABLE ck(v text); INSERT INTO ck VALUES ('compose')"); err != nil {
		t.Fatal(err)
	}

	// The line on a copy's container: refused, the Compose way printed.
	copySvc := "node2"
	if main == "node2" {
		copySvc = "node3"
	}
	r := &rig{t: t, img: from}
	before := strings.TrimSpace(dockerT(t, time.Minute, "inspect", "--format", "{{.Id}} {{.State.StartedAt}}", ctr(copySvc)))
	out, code := r.updateLine(newImg, node{name: "compose-" + copySvc + "-1", pfx: updPrefix}, nil)
	if code != 1 || !strings.Contains(out, "is run by Docker Compose (project "+project) || !strings.Contains(out, "Nothing was changed") {
		t.Fatalf("compose: exit %d, want 1 and the Compose way", code)
	}
	if after := strings.TrimSpace(dockerT(t, time.Minute, "inspect", "--format", "{{.Id}} {{.State.StartedAt}}", ctr(copySvc))); after != before {
		t.Errorf("the compose container changed: %s → %s", before, after)
	}

	// Run what it printed, in its order.
	var cmds [][]string
	for l := range strings.SplitSeq(out, "\n") {
		l = strings.TrimSpace(l)
		if !strings.HasPrefix(l, "docker compose ") {
			continue
		}
		if i := strings.Index(l, "    ("); i > 0 {
			l = l[:i]
		}
		cmds = append(cmds, strings.Fields(l)[1:])
	}
	if len(cmds) != 5 {
		t.Fatalf("printed %d compose commands, want 5 (two copies, the witness, the switch, the main computer)", len(cmds))
	}
	image = newImg // step 1: the image in the file
	for _, c := range cmds {
		at := time.Now()
		o, err := runCompose(10*time.Minute, c...)
		if err != nil {
			t.Fatalf("printed command failed: %v", err)
		}
		m := healthy()
		t.Logf("ran: docker %s (%s); healthy again after %s, main computer %s\n%s", strings.Join(c, " "), "printed by the line", time.Since(at).Round(time.Second), m, indent(tail(o, 3)))
	}
	for _, svc := range []string{"node1", "node2", "node3", "witness"} {
		img := strings.TrimSpace(dockerT(t, time.Minute, "inspect", "--format", "{{.Config.Image}}", ctr(svc)))
		if img != newImg {
			t.Errorf("%s runs %s, want %s", svc, img, newImg)
		}
	}
	main = healthy()
	for _, svc := range []string{"node1", "node2", "node3"} {
		waitFor(t, "the row on "+svc, 2*time.Minute, func() error {
			v, err := sql(svc, "SELECT v FROM ck")
			if err != nil {
				return err
			}
			if v != "compose" {
				return fmt.Errorf("%q", v)
			}
			return nil
		})
	}
	t.Logf("every service on %s, the row on every data computer, main computer %s", newImg, main)
}
