package main

import "coyotedb.com/coyote/internal/netdetect"

// dockerSocket is the Docker Engine's socket as the update line mounts it
// into the container (Docker Engine on Linux, Docker Desktop on macOS and
// Windows alike: their engine runs Linux). Only inside a container; when
// it is not mounted, the update says so and how.
func dockerSocket() (string, bool) {
	if _, ok := netdetect.Container(); !ok {
		return "", false
	}
	return "/var/run/docker.sock", true
}
