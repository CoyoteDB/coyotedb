package main

import (
	"bytes"
	"os"

	"coyotedb.com/coyote/internal/brand"
	"coyotedb.com/coyote/internal/netdetect"
)

// execHelper: this command runs inside a container whose main program is
// coyote (the image's tini starts it), and it is not that program: it was
// started with `docker exec`. Such a command never runs a second agent on
// the container's data folder; it talks to the main one (handover.go).
func execHelper() bool {
	if _, ok := netdetect.Container(); !ok || os.Getpid() == 1 || os.Getppid() == 1 {
		return false
	}
	b, err := os.ReadFile("/proc/1/cmdline")
	if err != nil {
		return false
	}
	for _, arg := range bytes.Split(b, []byte{0}) {
		if bytes.HasSuffix(arg, []byte("/"+brand.Command)) || string(arg) == brand.Command {
			return true
		}
	}
	return false
}
