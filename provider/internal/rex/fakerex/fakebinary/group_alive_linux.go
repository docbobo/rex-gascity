//go:build linux

package main

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

// groupAlive reports whether any member of the process group is still running.
// kill(-pgid, 0) also succeeds for an unreaped zombie, so read the process
// table and ignore a group that holds only dead members.
func groupAlive(pgid int) bool {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return syscall.Kill(-pgid, 0) == nil
	}
	for _, e := range entries {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		b, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		state, group, ok := procStatGroup(b)
		if !ok || group != pgid {
			continue
		}
		if state != 'Z' && state != 'X' {
			return true
		}
	}
	return false
}

// procStatGroup returns the state letter and process-group id of a
// /proc/<pid>/stat line. The comm field is parenthesized and may itself
// contain spaces and parentheses, so find the last ')'.
func procStatGroup(b []byte) (state byte, pgid int, ok bool) {
	i := strings.LastIndexByte(string(b), ')')
	if i < 0 || i+2 >= len(b) || b[i+1] != ' ' {
		return 0, 0, false
	}
	rest := strings.Fields(string(b[i+2:]))
	if len(rest) < 3 {
		return 0, 0, false
	}
	g, err := strconv.Atoi(rest[2])
	if err != nil {
		return 0, 0, false
	}
	return rest[0][0], g, true
}
