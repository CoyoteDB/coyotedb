package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"

	"coyotedb.com/coyote/internal/agent"
	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/mcp"
	"coyotedb.com/coyote/internal/netdetect"
)

// `coyote conninfo` in a Docker or Podman container (D87). The person runs
// it with `docker exec`, and almost always wants the string for an app
// outside the container: on the computer that runs it, or another one. The
// cluster's own string names the computers as they reach each other (in
// the one-box try-it compose file: node1, node2, node3, names only the
// containers know) and a certificate path inside the container. So the
// default here is the outside form: the addresses apps outside can use,
// the one line that copies the certificate out, and a string that points
// at that copy. --inside prints the cluster's own string, for an app in
// the same Docker network (another container, a compose service).

// appHostsEnv is agent.AppHostsEnv (D87, D89).
const appHostsEnv = agent.AppHostsEnv

// outsideCAFile is where the copy line puts the certificate, and what the
// outside string's sslrootcert names: the folder the app runs from.
const outsideCAFile = "./coyote-ca.crt"

// insideNote is what conninfo --inside adds below the string: who it is
// for, and that the other container needs the certificate file too.
func insideNote(caFile string) string {
	return fmt.Sprintf("This string is for an app in the same Docker network (another container, a compose service). For one outside: %s conninfo (without --inside).\n"+
		"That container needs the certificate %s too: mount the same volume, or copy the file in, and point sslrootcert at it.\n", brand.Command, caFile)
}

// containerCAFile is the certificate inside the image's data folder.
const containerCAFile = "/data/coyote/ca.crt"

// conninfoInContainer prints the outside form when this runs in a Docker
// or Podman container; done is false elsewhere (and in other kinds of
// container), where the cluster's own string is printed as before.
func conninfoInContainer(ctx context.Context, stdout, stderr io.Writer, ci agent.ConnInfo, witness bool) (code int, done bool) {
	kind, ok := netdetect.Container()
	rt := mcp.ContainerRuntime(kind)
	if !ok || rt == "" || len(ci.Hosts) == 0 {
		return 0, false
	}
	o, err := agent.OutsideHere(ctx, ci.Hosts)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return 1, true
	}
	return outsideConninfo(stdout, stderr, ci, rt, netdetect.ContainerID(), o.Hosts, o.Dropped, o.FromEnv, witness), true
}

// waitingForSetupText is `coyote status` on a computer whose setup page
// waits. In Docker or Podman the person runs status with `docker exec`,
// so the command for a sign-in link is the docker exec form, with this
// container's ID (D74 words, as the setup page's own log line).
func waitingForSetupText(kind, id string) string {
	rt := mcp.ContainerRuntime(kind)
	if rt == "" {
		return fmt.Sprintf("Waiting for setup: this computer is not set up yet. Finish the setup page (`%s dashboard` prints a sign-in link).\n", brand.Command)
	}
	ref, note := agent.ContainerRef(id)
	return fmt.Sprintf("Waiting for setup: this container is not set up yet. Finish the setup page in a browser on the computer that runs it.\n"+
		"For a sign-in link, run there:  %s exec %s %s dashboard\n"+
		"(%s; `%s logs %s` shows the first link, which works for 2 minutes.)\n", rt, ref, brand.Command, note, rt, ref)
}

// outsideConninfo is what `coyote conninfo` prints in a Docker or Podman
// container: the URL on stdout, the words on stderr. runtime is "docker"
// or "podman", id this container's ID ("" if unknown).
func outsideConninfo(stdout, stderr io.Writer, ci agent.ConnInfo, runtime, id string, hosts, dropped []string, fromEnv, witness bool) int {
	ref, refNote := agent.ContainerRef(id)
	cpLine := fmt.Sprintf("%s cp %s:%s %s", runtime, ref, containerCAFile, outsideCAFile)
	inside := fmt.Sprintf("%s exec %s %s conninfo --inside", runtime, ref, brand.Command)
	if len(hosts) == 0 {
		// Nothing outside is known: say so, and give what is known. The
		// string comes first and the words after, as in every other case:
		// docker exec does not keep the order of stdout and stderr.
		// Seen on Linux (2026-12-05): computers that advertise
		// host.docker.internal, which there is the docker0 bridge's
		// address, a container-only one; an app outside cannot use it.
		cw := containerWord(runtime)
		pairs := strings.TrimSuffix(strings.Repeat("HOST:PORT,", max(len(dropped), 1)), ",")
		fmt.Fprintln(stdout, ci.URL)
		fmt.Fprintf(stderr, "\nThe computers of this database reach each other by names or addresses that only containers can use (%s), so the address an app outside %s must use is not known here.\n",
			hostNames(dropped), cw)
		fmt.Fprintf(stderr, "The string above works only for an app in another container that can reach them (a compose service on the same %s network, for example); %s prints the same.\n", cw, inside)
		fmt.Fprintf(stderr, "For an app outside %s, on the computer that runs the containers:\n", cw)
		fmt.Fprintf(stderr, "  1. Find that computer's address and, for each computer of the database, the port published for 5432 (%s ps shows it: 127.0.0.1:5433->5432 means 127.0.0.1:5433).\n", runtime)
		fmt.Fprintf(stderr, "  2. Run this, with those addresses in place of %s:\n       %s exec -e %s=%s %s %s conninfo\n     It prints the string for an app outside %s.\n",
			pairs, runtime, appHostsEnv, pairs, ref, brand.Command, cw)
		fmt.Fprintf(stderr, "     To get it every time, and on the control panel: put -e %s=%s in the %s run line, before the image name, when you make the container (in a compose file, under environment:).\n",
			appHostsEnv, pairs, runtime)
		fmt.Fprintf(stderr, "  3. Copy the certificate out:  %s\n     (%s)\n", cpLine, refNote)
		fmt.Fprintf(stderr, "User %s, database %s, TLS required.\n", ci.User, ci.Database)
		return 0
	}
	u, err := agent.WithHostsAndCA(ci.URL, hosts, outsideCAFile)
	if err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, u)
	fmt.Fprintf(stderr, "\nThis is for an app outside %s (on this computer or another one). User %s, database %s, TLS required.\n", containerWord(runtime), ci.User, ci.Database)
	fmt.Fprintf(stderr, "First copy the certificate out of the container, in the folder your app runs from, on the computer that runs the container:\n  %s\n  (%s)\n", cpLine, refNote)
	fmt.Fprintf(stderr, "The string looks for %s in the folder your app runs from; if it runs from another folder, put the file's full path after sslrootcert= instead.\n", strings.TrimPrefix(outsideCAFile, "./"))
	if len(hosts) > 1 {
		fmt.Fprintln(stderr, "Any of the computers in it works: each one passes the connection to the main computer, also after a switch-over.")
	}
	if witness {
		fmt.Fprintln(stderr, "This computer holds no data (a witness): the string points at the data computers.")
	}
	fmt.Fprintln(stderr, "If the main computer stops, a new connection waits for the next one instead of failing; keep connect_timeout and tcp_user_timeout as they are.")
	if !fromEnv {
		// The container cannot see which host port 5432 is published on.
		fmt.Fprintf(stderr, "The ports are the database's port inside the container; if it is published under another number (%s ps shows it, for example 0.0.0.0:6000->5432), use that number, or set %s.\n", runtime, appHostsEnv)
	}
	if len(dropped) > 0 {
		fmt.Fprintf(stderr, "Left out: %s (only containers can use %s).\n", strings.Join(dropped, ", "), map[bool]string{true: "this address", false: "these addresses"}[len(dropped) == 1])
	}
	fmt.Fprintf(stderr, "For an app in the same %s network (another container, a compose service): %s\n", containerWord(runtime), inside)
	return 0
}

func containerWord(runtime string) string {
	if runtime == "podman" {
		return "Podman"
	}
	return "Docker"
}

// hostNames is "node1, node2 and node3" from host:port entries, each
// name once (host.docker.internal:5432,host.docker.internal:5433 is one).
func hostNames(hps []string) string {
	var names []string
	for _, hp := range hps {
		h, _, err := net.SplitHostPort(hp)
		if err != nil {
			h = hp
		}
		if !slices.Contains(names, h) {
			names = append(names, h)
		}
	}
	switch len(names) {
	case 0:
		return "no address"
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}
