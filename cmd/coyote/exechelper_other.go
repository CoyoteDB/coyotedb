//go:build !linux

package main

// execHelper: containers are Linux only (D51); elsewhere never.
func execHelper() bool { return false }
