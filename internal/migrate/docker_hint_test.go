package migrate

import (
	"context"
	"net"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"coyotedb.com/coyote/internal/netdetect"
)

// closedPort is a loopback port nothing listens on: a real connection to
// it is refused.
func closedPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	return port
}

// A real refused connection to localhost, from inside a Docker container,
// carries the host.docker.internal hint, on the command line's error and
// in the control panel's check message (D87). Outside a container, or for
// a host that is not loopback, nothing is added.
func TestDockerLoopbackHint(t *testing.T) {
	port := strconv.Itoa(closedPort(t))
	src := "postgresql://u:secret@localhost:" + port + "/shop?connect_timeout=5"
	p, err := parseConnString(src)
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv(netdetect.TestContainerEnv, "docker")
	_, err = connectSource(context.Background(), p)
	if err == nil {
		t.Fatal("connected to a closed port")
	}
	if !strings.Contains(err.Error(), "host.docker.internal") || !strings.Contains(err.Error(), "localhost is the container itself") {
		t.Fatalf("no hint in the command line's error: %v", err)
	}
	pr := sourceProblem(p, err)
	if pr.Code != "source_unreachable" || !strings.HasSuffix(pr.Message, DockerLoopbackHint) || strings.Count(pr.Message, "host.docker.internal") != 1 {
		t.Fatalf("check message: %+v", pr)
	}
	if strings.Contains(pr.Message, "secret") {
		t.Fatalf("password in the message: %s", pr.Message)
	}

	t.Setenv(netdetect.TestContainerEnv, "none")
	_, err = connectSource(context.Background(), p)
	if err == nil || strings.Contains(err.Error(), "host.docker.internal") {
		t.Fatalf("outside a container: %v", err)
	}
	if pr := sourceProblem(p, err); strings.Contains(pr.Message, "host.docker.internal") {
		t.Fatalf("outside a container: %s", pr.Message)
	}

	// Podman has another name for the host, never run here: no hint.
	t.Setenv(netdetect.TestContainerEnv, "podman")
	if _, err = connectSource(context.Background(), p); err == nil || strings.Contains(err.Error(), "host.docker.internal") {
		t.Fatalf("podman: %v", err)
	}
}

func TestLoopbackSource(t *testing.T) {
	for h, want := range map[string]bool{
		"localhost": true, "LOCALHOST": true, "127.0.0.1": true, "127.1.2.3": true, "::1": true, "[::1]": true,
		"db.example.com,localhost": true, "app.localhost": true,
		"": false, "/var/run/postgresql": false, "host.docker.internal": false, "192.168.1.20": false, "db.example.com": false,
	} {
		if got := loopbackSource(h); got != want {
			t.Errorf("loopbackSource(%q) = %v, want %v", h, got, want)
		}
	}
	p := connParams{keys: []string{"host"}, vals: map[string]string{"host": "localhost"}}
	// Only failures to reach the source get it, not a wrong password.
	auth := &pgconn.PgError{Code: "28P01", Message: "password authentication failed"}
	if got := withLoopbackHint(auth, p, "docker"); got != error(auth) {
		t.Fatalf("hint on a wrong password: %v", got)
	}
	// Never twice.
	once := &hinted{err: &net.OpError{Op: "dial", Err: net.UnknownNetworkError("x")}, hint: "h"}
	if got := withLoopbackHint(once, p, "docker"); got != error(once) {
		t.Fatalf("hint added twice: %v", got)
	}
}
