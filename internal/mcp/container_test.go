package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"coyotedb.com/coyote/internal/agent"
)

// In a container the answers give the docker exec form and the CA's
// contents; outside one they stay as they were.
func TestContainerWords(t *testing.T) {
	ca := filepath.Join(t.TempDir(), "ca.crt")
	pem := "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"
	if err := os.WriteFile(ca, []byte(pem), 0o644); err != nil {
		t.Fatal(err)
	}
	ci := agent.ConnInfo{CAFile: ca}
	u := "postgresql://app:pw@h1:5432,h2:5432/app?sslmode=verify-full&sslrootcert=" + ca

	host := &server{}
	dk := &server{container: "docker"}

	if got := ExecCommand("docker", "--allow-writes"); got != "docker exec -i coyote coyote mcp --allow-writes" {
		t.Errorf("ExecCommand: %q", got)
	}
	for _, k := range []string{"kubernetes", "lxc", ""} {
		if ContainerRuntime(k) != "" {
			t.Errorf("ContainerRuntime(%q) should be empty", k)
		}
	}
	if !strings.Contains(host.writesOffMsg("create_database"), "agent-setup --allow-writes") {
		t.Errorf("host: %s", host.writesOffMsg("create_database"))
	}
	for name, text := range map[string]string{"writes off": dk.writesOffMsg("create_database"), "instructions": dk.instructions()} {
		if strings.Contains(text, "agent-setup") ||
			!strings.Contains(text, "claude mcp add coyotedb -- docker exec -i coyote coyote mcp --allow-writes") {
			t.Errorf("container %s: %s", name, text)
		}
	}
	if got := dk.plain(&NotMainError{Main: "n1"}); !strings.Contains(got, "n1") || !strings.Contains(got, "docker exec -i coyote coyote mcp --allow-writes") {
		t.Errorf("container not main: %s", got)
	}
	if got := dk.plain(ErrNoLocalDB); !strings.Contains(got, "docker exec coyote coyote status") {
		t.Errorf("container witness: %s", got)
	}

	h := host.connectionOut(u, "app", "app", "DATABASE_URL", ci)
	if h.CACertificate != "" || !strings.Contains(h.OtherComputers, "works as is") {
		t.Errorf("host answer changed: %+v", h)
	}
	d := dk.connectionOut(u, "app", "app", "DATABASE_URL", ci)
	if d.CACertificate != pem {
		t.Errorf("container ca_certificate %q", d.CACertificate)
	}
	if !strings.Contains(d.CANote, "docker cp coyote:"+ca+" ./coyote-ca.crt") || strings.Contains(d.OtherComputers, "works as is") {
		t.Errorf("container answer: %+v", d)
	}
	if d.URL != u {
		t.Errorf("the connection string must stay as the agent gave it: %s", d.URL)
	}
}
