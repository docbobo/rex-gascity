//go:build linux

package main

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// procState returns the state letter of /proc/<pid>/stat, or 0.
func procState(pid int) byte {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0
	}
	i := len(b) - 1
	for i >= 0 && b[i] != ')' {
		i--
	}
	if i < 0 || i+2 >= len(b) || b[i+1] != ' ' {
		return 0
	}
	return b[i+2]
}

// TestGroupAliveIgnoresZombies proves a group whose only member is a zombie is
// gone: kill(-pgid, 0) still succeeds for an unreaped process.
func TestGroupAliveIgnoresZombies(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", "exit 0")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = cmd.Wait() }()
	pgid := cmd.Process.Pid

	deadline := time.Now().Add(5 * time.Second)
	for procState(pgid) != 'Z' {
		if time.Now().After(deadline) {
			t.Fatalf("pid %d did not become a zombie", pgid)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := syscall.Kill(-pgid, 0); err != nil {
		t.Fatalf("kill(-%d, 0) = %v, want a zombie group that still answers signal 0", pgid, err)
	}
	if groupAlive(pgid) {
		t.Errorf("groupAlive(%d) = true for a group of one zombie", pgid)
	}
}
