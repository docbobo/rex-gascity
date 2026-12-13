package provider

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// procIdent answers questions about one recorded listener pid: whether it
// exists, which incarnation it is, what it runs and how to signal it. It exists
// so the identity rule and the signals it gates are testable without the host,
// and so retirement, the pid write and the listener doctor share one
// implementation (ADR-0048). This file is the only non-test place under
// provider/internal/provider that reads /proc for a listener or signals one.
type procIdent interface {
	// Alive reports whether pid exists. A refused signal (EPERM) means the
	// process exists: the provider may not signal it, but it is not gone.
	Alive(pid int) bool
	// StartTicks returns the process start time in clock ticks, which together
	// with the pid identifies one process incarnation. It reports false when
	// the host cannot report the start time.
	StartTicks(pid int) (uint64, bool)
	// Cmdline returns the process command line with NUL bytes replaced by
	// spaces. It reports false when the host cannot report the command line.
	Cmdline(pid int) (string, bool)
	// Signal sends sig to pid and returns the host's error.
	Signal(pid int, sig syscall.Signal) error
}

// procFS is the production procIdent adapter: /proc reads and kill(2).
type procFS struct{}

// defaultProcIdent is the adapter behind every default-argument wrapper and
// every caller that did not inject a procIdent.
var defaultProcIdent procIdent = procFS{}

func (procFS) Alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	return aliveFromKill(syscall.Kill(pid, 0))
}

// aliveFromKill is the liveness policy for a recorded listener pid: a probe
// that returned no error or a refused signal (EPERM) means the process exists;
// every other error means it does not.
func aliveFromKill(err error) bool {
	return err == nil || errors.Is(err, syscall.EPERM)
}

// StartTicks reads field 22 of /proc/<pid>/stat: the start time in clock ticks,
// which together with the pid identifies one process incarnation.
func (procFS) StartTicks(pid int) (uint64, bool) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, false
	}
	// comm may contain spaces and parentheses; everything after the last ')'
	// is space-separated from field 3 (state) on.
	text := string(data)
	end := strings.LastIndex(text, ")")
	if end < 0 || end+2 >= len(text) {
		return 0, false
	}
	fields := strings.Fields(text[end+2:])
	// fields[0] is field 3, so field 22 is fields[19].
	if len(fields) < 20 {
		return 0, false
	}
	ticks, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return 0, false
	}
	return ticks, true
}

func (procFS) Cmdline(pid int) (string, bool) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return "", false
	}
	return strings.ReplaceAll(string(data), "\x00", " "), true
}

func (procFS) Signal(pid int, sig syscall.Signal) error {
	return syscall.Kill(pid, sig)
}
