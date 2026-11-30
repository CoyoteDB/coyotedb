package agent

import (
	"strings"
	"testing"

	"coyotedb.com/coyote/internal/brand"
)

// The code is only ever what echo writes into a pipe, never a command's
// argument (D50), in every line, for both kinds of computer.
func TestPasteLinesPipeTheCode(t *testing.T) {
	const code = "coyote-0123456789abcdefghijklmnopqrstuvwxyz"
	c := brand.Command
	for role, cmd := range map[string]string{"data": "join", "witness": "witness"} {
		p := pasteFor(role, code)
		want := map[string]string{
			"service": "sudo " + c + " service install && echo " + code + " | sudo " + c + " " + cmd,
			"window":  "echo " + code + " | " + c + " " + cmd,
		}
		got := map[string]string{"service": p.Service, "window": p.Window}
		for k := range want {
			if got[k] != want[k] {
				t.Errorf("%s %s:\n got %q\nwant %q", role, k, got[k], want[k])
			}
		}
		for _, l := range []string{p.Service, p.Window, p.Docker, p.DockerDesktop} {
			if strings.Count(l, code) != 1 || !strings.Contains(l, "echo "+code+" | ") {
				t.Errorf("%s: the code is not exactly once, after echo: %q", role, l)
			}
		}
		dd := p.DockerDesktop
		for _, w := range []string{"docker run -d --name " + p.DockerName + ` --hostname "$(hostname)" `, "--restart unless-stopped", " -p 7481:7481 ",
			brand.DockerImage + " setup; ", "| docker exec -i " + p.DockerName + " " + c + " " + cmd} {
			if !strings.Contains(dd, w) {
				t.Errorf("%s: Docker Desktop line has no %q: %q", role, w, dd)
			}
		}
		if strings.Contains(dd, "--network host") || strings.Contains(dd, "--advertise") || strings.Count(dd, code) != 1 || !strings.Contains(dd, "echo "+code+" | ") {
			t.Errorf("%s: Docker Desktop line: %q", role, dd)
		}
		if (role == "witness") == strings.Contains(dd, "5432") {
			t.Errorf("%s: the app port is for data computers only: %q", role, dd)
		}
		if strings.Contains(p.Docker, "--hostname") {
			t.Errorf("%s: the --network host line already has the computer's own name: %q", role, p.Docker)
		}
		if strings.Contains(p.Docker, "-e ") || strings.Contains(p.Docker, "COYOTE_INVITE") {
			t.Errorf("%s: the Docker line puts the code in the container's settings: %q", role, p.Docker)
		}
		for _, w := range []string{"docker run -d --name " + p.DockerName + " ", "--restart unless-stopped", "--network host",
			brand.DockerImage + " setup; ", "| docker exec -i " + p.DockerName + " " + c + " " + cmd} {
			if !strings.Contains(p.Docker, w) {
				t.Errorf("%s: Docker line has no %q: %q", role, w, p.Docker)
			}
		}
	}
	if w, d := pasteFor("witness", code), pasteFor("data", code); w.DockerName == d.DockerName ||
		strings.Contains(w.Docker, "-p ") || strings.Contains(w.Docker, "--shm-size") || !strings.Contains(d.Docker, "--shm-size 256m") {
		t.Errorf("witness and data Docker lines: %q / %q", w.Docker, d.Docker)
	}
}

func TestJoinerUnreachableText(t *testing.T) {
	s := joinerUnreachableText("192.168.1.20:7481")
	for _, w := range []string{"could not reach this computer at 192.168.1.20:7481", "Nothing was changed and the invite code still works",
		"--advertise ADDRESS:7481", "port 7481", "run the same command again."} {
		if !strings.Contains(s, w) {
			t.Errorf("no %q in %q", w, s)
		}
	}
}
