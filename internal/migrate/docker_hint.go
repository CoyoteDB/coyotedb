package migrate

import (
	"errors"
	"net/netip"
	"strings"

	"coyotedb.com/coyote/internal/netdetect"
)

// In a Docker container, localhost is the container itself, not the
// computer that runs it: a database the person runs on their computer (or
// in another container with a published port) refuses a move that names
// localhost (end-to-end test, 2026-12-03). Docker Desktop's name for the
// computer, host.docker.internal, worked there. The hint is added to the
// error the command line prints and to the control panel's check (the
// panel shows the Go message as it is).

// DockerLoopbackHint is the sentence added to a failed connection to a
// source on localhost inside a Docker container.
const DockerLoopbackHint = "CoyoteDB runs in a Docker container here, so localhost is the container itself, not your computer. " +
	"On Docker Desktop (Mac, Windows), use host.docker.internal instead of localhost. " +
	"On Linux, use the computer's own network address."

// hinted is an error with a sentence that says what to do.
type hinted struct {
	err  error
	hint string
}

// Error puts the hint on its own line: pgx's error lists every address
// it tried, one per line, and a hint at the end of the last one was easy
// to miss (seen 2026-12-04).
func (h *hinted) Error() string { return h.err.Error() + "\n" + h.hint }
func (h *hinted) Unwrap() error { return h.err }

// withLoopbackHint adds DockerLoopbackHint to err when this runs in a
// Docker container (kind, from netdetect.Container), the error is one of
// reaching the source, and a host of the source is loopback.
func withLoopbackHint(err error, p connParams, kind string) error {
	if err == nil || kind != "docker" || sourceCode(err) != "source_unreachable" || !loopbackSource(p.get("host")) {
		return err
	}
	var h *hinted
	if errors.As(err, &h) {
		return err
	}
	return &hinted{err: err, hint: DockerLoopbackHint}
}

// loopbackSource: one of the hosts ("h1,h2") is localhost or a loopback
// address. An empty host or a socket folder ("/var/run/postgresql") is
// not: that is a local socket, which a container does not have either,
// but which nobody types into a container by mistake.
func loopbackSource(hosts string) bool {
	for _, h := range strings.Split(hosts, ",") {
		h = strings.Trim(strings.TrimSpace(h), "[]")
		if strings.EqualFold(h, "localhost") || strings.HasSuffix(strings.ToLower(h), ".localhost") {
			return true
		}
		if a, err := netip.ParseAddr(h); err == nil && a.Unmap().IsLoopback() {
			return true
		}
	}
	return false
}

// containerKind is netdetect.Container's kind ("" outside a container).
func containerKind() string {
	kind, ok := netdetect.Container()
	if !ok {
		return ""
	}
	return kind
}
