package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"coyotedb.com/coyote/internal/netdetect"
)

// Inside a Docker container agent-setup writes nothing (the project is on
// the host) and gives the docker exec form instead.
func TestAgentSetupInContainer(t *testing.T) {
	t.Setenv(netdetect.TestContainerEnv, "docker")
	dir := t.TempDir()
	var out, errb bytes.Buffer
	if code := cmdAgentSetup([]string{"--dir", dir, "--allow-writes"}, &out, &errb); code != 1 {
		t.Fatalf("exit %d, want 1\n%s%s", code, out.String(), errb.String())
	}
	msg := errb.String()
	for _, want := range []string{
		"Nothing was written",
		"claude mcp add coyotedb -- docker exec -i coyote coyote mcp\n",
		"codex mcp add coyotedb -- docker exec -i coyote coyote mcp\n",
		"the arguments exec -i coyote coyote mcp\n",
		"docker exec -i coyote coyote mcp --allow-writes",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Errorf("wrote %d files into the folder", len(ents))
	}
	if out.Len() != 0 {
		t.Errorf("stdout: %s", out.String())
	}
}
