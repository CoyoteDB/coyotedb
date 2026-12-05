//go:build !linux

package main

// dockerSocket: the update runs only inside the Linux image (D90).
func dockerSocket() (string, bool) { return "", false }
