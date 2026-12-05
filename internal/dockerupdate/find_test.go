package dockerupdate

import (
	"slices"
	"testing"
)

// The containers the update line lists without --name: CoyoteDB computers
// only, never a one-shot job on the same data volume (snag 11 of the
// 2026-12-05 walk-through: the try-it's exited invites helper was listed).
func TestIsComputer(t *testing.T) {
	image := []string{"/usr/bin/tini", "--", "/usr/local/bin/coyote"}
	shell := []string{"/usr/bin/tini", "--", "/bin/sh", "-c"}
	cases := []struct {
		name    string
		ep, cmd []string
		running bool
		want    bool
	}{
		{"setup, the image default", image, []string{"setup"}, true, true},
		{"setup, stopped", image, []string{"setup"}, false, true},
		{"up", image, []string{"up", "--name", "node1", "--advertise", "node1:7481"}, false, true},
		{"join in a shell line", shell, []string{"exec coyote join --invite-file /invites/node2 --name node2 --advertise node2:7481"}, false, true},
		{"witness in a shell line", shell, []string{"exec coyote witness --invite-file /invites/witness --name witness"}, true, true},
		{"try-it invites helper, exited", []string{"/bin/sh", "-c"}, []string{"set -e\nfor n in node2 node3 witness; do\n  until coyote invite --ttl 24h --code-only $role > /invites/$n.tmp && [ -s /invites/$n.tmp ]; do sleep 2; done\ndone"}, false, false},
		{"invite run by hand", image, []string{"invite", "--code-only"}, true, false},
		{"status one-shot", image, []string{"status"}, false, false},
		{"own wrapper, running", []string{"/start.sh"}, nil, true, true},
		{"own wrapper, stopped", []string{"/start.sh"}, nil, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := &Inspect{}
			in.Config.Entrypoint, in.Config.Cmd, in.State.Running = c.ep, c.cmd, c.running
			if got := isComputer(in); got != c.want {
				t.Fatalf("isComputer = %v, want %v", got, c.want)
			}
		})
	}
}

// An update that stopped halfway (TestDockerSelfUpdateFaults F3b): the
// new container NAME exited at once and runs an image whose command is
// not coyote's, the old one waits as NAME-before-update. The pickup must
// see both, with and without --name; a one-shot helper still never counts.
func TestGroupContainersHalfDoneUpdate(t *testing.T) {
	mk := func(name string, ep, cmd []string, running bool) *Inspect {
		in := &Inspect{Name: name}
		in.Config.Entrypoint, in.Config.Cmd, in.State.Running = ep, cmd, running
		return in
	}
	image := []string{"/usr/bin/tini", "--", "/usr/local/bin/coyote"}
	data := []*Inspect{
		mk("upd-n3", []string{"/bin/false"}, []string{"setup"}, false),                   // the new one, exited
		mk("upd-n3"+asideSuffix, image, []string{"join", "--name", "n3"}, false),         // the old one, kept aside
		mk("upd-n1", image, []string{"up", "--name", "n1"}, true),                        // another computer
		mk("try-invites-1", []string{"/bin/sh", "-c"}, []string{"coyote invite"}, false), // a finished helper
		mk("lone", []string{"/start.sh"}, nil, false),                                    // stopped, command unknown
	}
	for _, name := range []string{"", "upd-n3", "upd-n3" + asideSuffix} {
		g := groupContainers(data, name)
		n3 := g["upd-n3"]
		if n3 == nil || n3.cur == nil || n3.aside == nil || n3.cur.Name != "upd-n3" || n3.aside.Name != "upd-n3"+asideSuffix {
			t.Fatalf("--name %q: the half-done update is not found as a pair: %+v", name, n3)
		}
		if g["upd-n1"] == nil || g["try-invites-1"] != nil || g["lone"] != nil {
			t.Fatalf("--name %q: groups %v", name, keys(g))
		}
	}
	// Named with --name, a stopped container of unknown command is the
	// person's choice.
	if g := groupContainers(data, "lone"); g["lone"] == nil || g["lone"].cur == nil {
		t.Fatal("--name lone: not found")
	}
}

func keys(m map[string]*group) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func TestExampleName(t *testing.T) {
	mk := func(running bool, project string) *group {
		in := &Inspect{}
		in.State.Running = running
		if project != "" {
			in.Config.Labels = map[string]string{"com.docker.compose.project": project}
		}
		return &group{cur: in}
	}
	cases := []struct {
		name   string
		groups map[string]*group
		want   string
	}{
		{"a running one this line can update, over a Compose one first in order",
			map[string]*group{"app-node1-1": mk(true, "app"), "coyote": mk(true, ""), "old": mk(false, "")}, "coyote"},
		{"only Compose ones running", map[string]*group{"a-node1-1": mk(false, "a"), "b-node1-1": mk(true, "b")}, "b-node1-1"},
		{"none running", map[string]*group{"x": mk(false, ""), "y": mk(false, "")}, "x"},
		{"aside only", map[string]*group{"a": mk(false, ""), "b": {aside: mk(true, "").cur}}, "b"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var names []string
			for n := range c.groups {
				names = append(names, n)
			}
			slices.Sort(names)
			if got := exampleName(names, c.groups); got != c.want {
				t.Fatalf("example = %q, want %q", got, c.want)
			}
		})
	}
}
