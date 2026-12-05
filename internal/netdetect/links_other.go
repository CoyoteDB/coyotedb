//go:build !linux

package netdetect

// Links is empty outside Linux: containers (Docker Desktop and the like)
// run Linux, so this program is never inside one there.
func Links() ContainerLinks { return ContainerLinks{} }
