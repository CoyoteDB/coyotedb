package agent

import (
	"fmt"

	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/cluster"
)

// One paste on the new computer (easy add, 2026-11-29).
//
// An invite code must never be a program's argument (D50: other users of
// a computer can read every command line). It may still be in the line
// the person pastes, as long as the shell hands it over through a pipe:
// `echo CODE | coyote witness`. echo is built into every shell people
// use (bash, zsh, fish, sh, PowerShell, where it is Write-Output, and
// cmd.exe), so no process is started with the code in its arguments; the
// code is read from standard input. What remains is the shell's own
// history file, which only that user (and root) can read, the same user
// that will hold the computer's keys.

// Paste is what POST /v1/invites (`paste`) and `coyote invite` offer for
// the new computer: one line each, the code in it, that does everything.
type Paste struct {
	// Service: Linux. Installs the background service (it starts
	// with the computer, also after a restart) and hands it the code.
	// Needs administrator rights (sudo).
	Service string `json:"service"`
	// (No Windows service line: `coyote service install` on Windows has
	// never been run for real, so it is not offered; round 3b. The panel
	// is served by the agent it talks to, so no panel reads a field this
	// agent lacks.)
	//
	// Window: no administrator rights needed; runs in that terminal
	// window only (Terminal, PowerShell or cmd: run on a Mac, and on
	// Windows in PowerShell 5.1 and cmd), so it stops when the window
	// closes.
	Window string `json:"window"`
	// Docker: Linux with Docker (a server, a small always-on computer, a rented
	// server). Starts the image with a restart policy and the host's
	// network (no address or port to type), then hands the code to it
	// through `docker exec -i`, so the code is not in `docker inspect`.
	Docker string `json:"docker"`
	// DockerDesktop: Docker Desktop on a Mac or Windows, where
	// --network host does not reach the computer's own network. Publishes
	// the cluster port with the same number on both sides (D46); the
	// container has no usable address of its own, so the database finds
	// the address it sees this computer at (cluster/join_reach.go).
	DockerDesktop string `json:"docker_desktop"`
	// DockerName is the container the Docker lines make.
	DockerName string `json:"docker_name"`
}

// pasteFor builds the lines for role ("data" or "witness") and code.
func pasteFor(role, code string) Paste {
	cmd := "join"
	if role == string(cluster.RoleWitness) {
		cmd = "witness"
	}
	c := brand.Command
	pipe := "echo " + code + " | "
	return Paste{
		Service:       fmt.Sprintf("sudo %s service install && %ssudo %s %s", c, pipe, c, cmd),
		Window:        pipe + c + " " + cmd,
		Docker:        dockerPaste(role, code),
		DockerDesktop: dockerDesktopPaste(role, code),
		DockerName:    dockerPasteName(role),
	}
}

// PasteFor is pasteFor for the command line.
func PasteFor(role, code string) Paste { return pasteFor(role, code) }

func dockerPasteName(role string) string {
	if role == string(cluster.RoleWitness) {
		return brand.Command + "-witness"
	}
	return brand.Command
}

// dockerPaste is the Docker line. --network host: the container uses the
// host's addresses and ports, so the address is found as on any computer
// and no port has to be published (D51 does not refuse it: the addresses
// it sees are the host's). The control panel is then on the host's
// 127.0.0.1:7480 directly (COYOTE_DASHBOARD_LISTEN is ignored, D68).
// `setup` waits for the code, and survives `docker restart` and a reboot
// (D68). The second half hands the code to it; `coyote join`/`witness`
// waits for the container's own program to be ready (handover).
func dockerPaste(role, code string) string {
	name := dockerPasteName(role)
	vol, shm, cmd := name+"-data", " --shm-size 256m", "join"
	if role == string(cluster.RoleWitness) {
		vol, shm, cmd = name, "", "witness"
	}
	return fmt.Sprintf("docker run -d --name %s --restart unless-stopped --stop-timeout 120%s --network host -v %s:/data %s setup; echo %s | docker exec -i %s %s %s",
		name, shm, vol, brand.DockerImage, code, name, brand.Command, cmd)
}

// dockerDesktopPaste is the Docker Desktop line: the same container, its
// ports published instead of the host's network. A data computer also
// publishes the app port and the control panel (this computer only).
//
// --hostname "$(hostname)" gives the container the computer's own name,
// so the member is named after the computer (sanitized as for a native
// join, pg.SanitizeName) instead of after a random container id. The
// shell fills it in: zsh and bash on a Mac, and PowerShell on Windows,
// where "$(...)" in double quotes is a subexpression. cmd.exe does not, so
// the line is offered for PowerShell, not cmd. A name another member has
// is refused at join (ErrDuplicateName), never taken silently.
func dockerDesktopPaste(role, code string) string {
	name := dockerPasteName(role)
	vol, opts, cmd := name+"-data", " --shm-size 256m -p 7481:7481 -p 5432:5432 -p 127.0.0.1:7480:7480", "join"
	if role == string(cluster.RoleWitness) {
		vol, opts, cmd = name, " -p 7481:7481", "witness"
	}
	return fmt.Sprintf("docker run -d --name %s --hostname \"$(hostname)\" --restart unless-stopped --stop-timeout 120%s -v %s:/data %s setup; echo %s | docker exec -i %s %s %s",
		name, opts, vol, brand.DockerImage, code, name, brand.Command, cmd)
}
