//go:build !linux

package main

import "syscall"

// groupAlive reports whether any member of the process group is still running.
// Without /proc there is no way to tell a zombie from a live member, so a
// successful group signal means alive.
func groupAlive(pgid int) bool {
	return syscall.Kill(-pgid, 0) == nil
}
