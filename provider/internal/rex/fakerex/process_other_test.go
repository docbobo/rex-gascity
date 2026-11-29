//go:build !linux

package fakerex_test

import "syscall"

// processGone reports whether pid has stopped. Non-Linux platforms have no
// /proc state to read, so a successful signal 0 means alive.
func processGone(pid int) bool {
	return syscall.Kill(pid, 0) != nil
}

// groupGone reports whether every member of the process group has stopped.
// Non-Linux platforms have no /proc state, so a successful group signal means
// alive.
func groupGone(pgid int) bool {
	return syscall.Kill(-pgid, 0) != nil
}
