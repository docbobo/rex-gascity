package provider

import (
	"errors"
	"syscall"
	"testing"
)

// TestProcAliveFromKillError pins the liveness policy: a successful probe and
// a refused signal (EPERM) mean the process exists; every other error means it
// does not. It needs no /proc and no child process.
func TestProcAliveFromKillError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"no error", nil, true},
		{"permission denied", syscall.EPERM, true},
		{"wrapped permission denied", errors.Join(errors.New("probe"), syscall.EPERM), true},
		{"no such process", syscall.ESRCH, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := aliveFromKill(tt.err); got != tt.want {
				t.Errorf("aliveFromKill(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

// fakeSignal is one recorded Signal call, in call order.
type fakeSignal struct {
	Pid int
	Sig syscall.Signal
}

// fakeProc is one pid in the fake's process table.
type fakeProc struct {
	alive     bool
	ticks     uint64
	cmdline   string
	dieOnTerm bool // false models a process that ignores SIGTERM
}

// fakeProcIdent is a deterministic procIdent: no /proc, no child process.
// Signals are recorded in call order; SIGTERM clears alive only when dieOnTerm
// is true, and SIGKILL always clears it.
type fakeProcIdent struct {
	procs     map[int]*fakeProc
	signals   []fakeSignal
	signalErr error
}

func newFakeProcIdent() *fakeProcIdent {
	return &fakeProcIdent{procs: make(map[int]*fakeProc)}
}

// add records one pid and returns the fake for chaining.
func (f *fakeProcIdent) add(pid int, proc fakeProc) *fakeProcIdent {
	f.procs[pid] = &proc
	return f
}

func (f *fakeProcIdent) Alive(pid int) bool {
	proc, ok := f.procs[pid]
	return ok && proc.alive
}

func (f *fakeProcIdent) StartTicks(pid int) (uint64, bool) {
	proc, ok := f.procs[pid]
	if !ok {
		return 0, false
	}
	return proc.ticks, true
}

func (f *fakeProcIdent) Cmdline(pid int) (string, bool) {
	proc, ok := f.procs[pid]
	if !ok {
		return "", false
	}
	return proc.cmdline, true
}

func (f *fakeProcIdent) Signal(pid int, sig syscall.Signal) error {
	f.signals = append(f.signals, fakeSignal{Pid: pid, Sig: sig})
	if proc, ok := f.procs[pid]; ok {
		switch sig {
		case syscall.SIGTERM:
			if proc.dieOnTerm {
				proc.alive = false
			}
		case syscall.SIGKILL:
			proc.alive = false
		}
	}
	return f.signalErr
}

// TestListenerIdentityCases pins every branch of the identity rule against the
// fake: a dead pid, a reused pid, a foreign command line, positive identity,
// and a record without start ticks.
func TestListenerIdentityCases(t *testing.T) {
	tests := []struct {
		name string
		proc fakeProc
		rec  listenerPidRecord
		want bool
	}{
		{
			name: "dead pid",
			proc: fakeProc{alive: false, ticks: 100, cmdline: "/pack/listener/listener.lua"},
			rec:  listenerPidRecord{Pid: 42, StartTicks: 100},
			want: false,
		},
		{
			name: "start ticks mismatch",
			proc: fakeProc{alive: true, ticks: 100, cmdline: "/pack/listener/listener.lua"},
			rec:  listenerPidRecord{Pid: 42, StartTicks: 99},
			want: false,
		},
		{
			name: "command line without a listener",
			proc: fakeProc{alive: true, ticks: 100, cmdline: "bash -c sleep 30"},
			rec:  listenerPidRecord{Pid: 42, StartTicks: 100},
			want: false,
		},
		{
			name: "positive identity",
			proc: fakeProc{alive: true, ticks: 100, cmdline: "/usr/bin/rex do -s session:x /pack/listener/listener.lua"},
			rec:  listenerPidRecord{Pid: 42, StartTicks: 100},
			want: true,
		},
		{
			name: "recorded zero start ticks skips the comparison",
			proc: fakeProc{alive: true, ticks: 777, cmdline: "/pack/listener/listener.lua"},
			rec:  listenerPidRecord{Pid: 42, StartTicks: 0},
			want: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := newFakeProcIdent().add(42, tt.proc)
			if got := listenerIdentityWith(fake, tt.rec); got != tt.want {
				t.Errorf("listenerIdentityWith(%+v) = %v, want %v", tt.rec, got, tt.want)
			}
		})
	}
}
