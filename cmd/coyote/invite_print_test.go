package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"coyotedb.com/coyote/internal/agent"
)

func TestPrintInvite(t *testing.T) {
	const code = "coyote-0123456789abcdefghijklmnopqrstuvwxyz"
	r := agent.DashInviteResponse{Code: code, Expires: time.Now().Add(time.Hour)}
	for _, tc := range []struct {
		role, cmd   string
		inContainer bool
		want        []string
	}{
		{"witness", "witness", false, []string{"Invite code for a witness.", "On the witness computer, paste the line", "Where it can run: coyote help witness"}},
		{"data", "join", false, []string{"Invite code for a data computer.", "On the new computer, paste the line", "yours run Linux on Intel/AMD 64-bit", "For a witness instead: coyote invite --witness"}},
		{"data", "join", true, []string{"\nWithout Docker, on a computer that has the coyote program itself:\n", "The code alone, for the setup page (Join with an invite code):", "For a witness instead: the same command with --witness at the end."}},
	} {
		p := agent.PasteFor(tc.role, code)
		r.Paste, r.Platform = &p, &agent.PlatformView{OS: "linux", Arch: "amd64"}
		var b bytes.Buffer
		printInvite(&b, r, tc.role, tc.inContainer)
		out := b.String()
		for _, w := range append(tc.want, "  "+p.Service+"\n", "  "+p.Docker+"\n", "Docker Desktop (in the Mac Terminal, or PowerShell on Windows; not cmd):\n  "+p.DockerDesktop+"\n",
			"\nLinux:\n  "+p.Service+"\n  (On a Mac or Windows: use the Docker Desktop line, or the window-only line below.)\n",
			"\nMac, Windows or Linux, in that window only (Terminal, PowerShell or cmd; no administrator rights needed):\n  "+p.Window+"\n  It stops when the window closes. On a Mac or Windows, the Docker Desktop line is the way to have it start again by itself.\n",
			"Linux with Docker (a server, a small always-on computer, a rented server):\n", "  "+code+"\n") {
			if !strings.Contains(out, w) {
				t.Errorf("%s (container %v): no %q in\n%s", tc.role, tc.inContainer, w, out)
			}
		}
		if strings.Contains(out, "Raspberry") || strings.Contains(out, "Linux or Mac") || strings.Contains(out, "service install;") || strings.Contains(out, "as administrator") {
			t.Errorf("%s: names a model or a place not tested:\n%s", tc.role, out)
		}
		docker, unix := strings.Index(out, "Linux with Docker"), strings.Index(out, "\nLinux:\n")
		if (docker < unix) != tc.inContainer {
			t.Errorf("%s (container %v): Docker line order wrong:\n%s", tc.role, tc.inContainer, out)
		}
		// Run from a container, both Docker lines come before the lines
		// that need the coyote program itself.
		if desktop := strings.Index(out, "Docker Desktop (in the Mac"); tc.inContainer && desktop > unix {
			t.Errorf("%s (container): Docker Desktop line after the Linux service line:\n%s", tc.role, out)
		}
		if !tc.inContainer && (strings.Contains(out, "Without Docker") || strings.Contains(out, "the same command with --witness")) {
			t.Errorf("%s (not in a container): container wording:\n%s", tc.role, out)
		}
	}
}

// --code-only (for scripts) and --json do not mix; the help names
// --code-only and says where the code goes (D50: never a command's
// argument). Its output, the code and a newline that joins, is checked
// against a real agent in test/integration (TestEasyAddPathOnePaste) and
// by docker/docker-compose.yml (TestDockerCompose).
func TestInviteCodeOnlyFlag(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"invite", "--code-only", "--json"}, &out, &errb); code != 2 || !strings.Contains(errb.String(), "Use --code-only or --json, not both.") || out.Len() != 0 {
		t.Fatalf("--code-only --json: exit %d, out %q, err %q", code, out.String(), errb.String())
	}
	out.Reset()
	if code := run([]string{"help", "invite"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "--code-only") || !strings.Contains(out.String(), "never as a command's argument") {
		t.Fatalf("help invite does not explain --code-only:\n%s", out.String())
	}
}
