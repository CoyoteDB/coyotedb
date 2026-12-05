package mcp

import (
	"strings"

	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/netdetect"
)

// Inside a Docker or Podman container (D46, D68) the coding tool runs on
// the host and starts this server with `docker exec -i coyote coyote mcp`
// (the control panel's Coding agents page). Then the commands the person
// runs go through `docker exec`, `coyote agent-setup` cannot write the
// project's files, and the CA file the connection string names is a path
// inside the container, which an app outside cannot open. These helpers
// give the words for both cases.

// ContainerName is the container name of our Docker guide
// (docker/README.md) and the control panel's Docker commands.
const ContainerName = brand.Command

// ExecCommand is how a coding tool on the host starts this server in the
// container: `docker exec -i coyote coyote mcp`, then extra. runtime is
// "docker" or "podman".
func ExecCommand(runtime string, extra ...string) string {
	return strings.Join(append([]string{runtime, "exec", "-i", ContainerName, brand.Command, "mcp"}, extra...), " ")
}

// ContainerRuntime is the command for a container kind netdetect.Container
// reports, or "" where the coding tool would not start us with
// `<runtime> exec` (not a container, Kubernetes, LXC, ...).
func ContainerRuntime(kind string) string { return netdetect.Runtime(kind) }

// cmd is a coyote command as the person types it: `coyote X` on a
// computer, `docker exec coyote coyote X` for a container.
func (s *server) cmd(args string) string {
	if s.container != "" {
		return s.container + " exec " + ContainerName + " " + brand.Command + " " + args
	}
	return brand.Command + " " + args
}

// turnOnWrites says how the person lets the AI make changes, ending with
// restarting the coding tool.
func (s *server) turnOnWrites() string {
	if s.container == "" {
		return "run `" + brand.Command + " agent-setup --allow-writes` in the project folder and restart the coding tool"
	}
	return "add --allow-writes at the end of the command the coding tool starts, `" + ExecCommand(s.container, "--allow-writes") +
		"` (for Claude Code: `claude mcp remove " + ServerName + "`, then `claude mcp add " + ServerName + " -- " + ExecCommand(s.container, "--allow-writes") +
		"`), and restart the coding tool"
}

// caFromContainer: the words for a CA file that lives in the container.
func (s *server) caFromContainer(caFile string) string {
	return brand.Product + " runs in a " + s.containerWord() + " container here, so ca_file (" + caFile + ") is a path inside the container that an app outside it cannot open. " +
		"Save ca_certificate as a file in the project (for example coyote-ca.crt; it is not a secret), or copy it out with `" +
		s.container + " cp " + ContainerName + ":" + caFile + " ./coyote-ca.crt`, and set sslrootcert in the connection string to that file's full path."
}

func (s *server) containerWord() string {
	if s.container == "podman" {
		return "Podman"
	}
	return "Docker"
}
