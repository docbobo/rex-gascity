package provider

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/docbobo/rex-gascity/internal/prochost"
)

// writeServerRecord writes the ownership marker a city supervisor leaves in the
// city state dir before it starts a server it owns.
func writeServerRecord(t *testing.T, dir, stateDir string, pid int) {
	t.Helper()
	body := `{"state_dir":"` + stateDir + `","instance_id":"inst-1","pid":` + strconv.Itoa(pid) + `}`
	if err := os.WriteFile(filepath.Join(dir, serverRecordFile), []byte(body), 0o600); err != nil {
		t.Fatalf("write ownership record: %v", err)
	}
}

func newServerStopProvider(t *testing.T, dir string, host *prochost.Fake) *Provider {
	t.Helper()
	return New("testcity", nil,
		WithNamespace(NewNamespaceForDirs(dir)),
		WithProcessHost(host),
	)
}

// TestServerStopRefusesWithoutRecord is the ownership guard: with no marker the
// provider refuses, so the shared user server is never signalled.
func TestServerStopRefusesWithoutRecord(t *testing.T) {
	dir := t.TempDir()
	host := &prochost.Fake{}
	p := newServerStopProvider(t, dir, host)

	err := p.ServerStop(context.Background())
	if !errors.Is(err, ErrNoServerRecord) {
		t.Fatalf("ServerStop = %v, want ErrNoServerRecord", err)
	}
	if len(host.Signals) != 0 {
		t.Errorf("signals = %v, want none", host.Signals)
	}
}

// TestServerStopTermsRecordedServer proves the stop path: the recorded pid gets
// one SIGTERM, which makes Rex save its sessions before it exits.
func TestServerStopTermsRecordedServer(t *testing.T) {
	dir := t.TempDir()
	host := &prochost.Fake{TableField: prochost.Table{4321: {PID: 4321, Comm: "rex"}}}
	p := newServerStopProvider(t, dir, host)
	writeServerRecord(t, dir, dir, 4321)

	if err := p.ServerStop(context.Background()); err != nil {
		t.Fatalf("ServerStop: %v", err)
	}
	want := []prochost.SignalCall{{PID: 4321, Sig: syscall.SIGTERM}}
	if len(host.Signals) != 1 || host.Signals[0] != want[0] {
		t.Fatalf("signals = %v, want %v", host.Signals, want)
	}
}

// TestServerStopReportsGoneServer pins the stale-record failure: the marker
// names a pid the host no longer has, so the stop reports failure instead of
// signalling a pid that may have been recycled.
func TestServerStopReportsGoneServer(t *testing.T) {
	dir := t.TempDir()
	host := &prochost.Fake{TableField: prochost.Table{}}
	p := newServerStopProvider(t, dir, host)
	writeServerRecord(t, dir, dir, 9999)

	err := p.ServerStop(context.Background())
	if err == nil {
		t.Fatal("ServerStop = nil, want a gone-server failure")
	}
	if errors.Is(err, ErrNoServerRecord) {
		t.Fatalf("ServerStop = %v, want a failure, not the no-record refusal", err)
	}
	if !strings.Contains(err.Error(), "9999") || !strings.Contains(err.Error(), "gone") {
		t.Errorf("ServerStop error = %q, want it to name pid 9999 and say gone", err)
	}
	if len(host.Signals) != 0 {
		t.Errorf("signals = %v, want none", host.Signals)
	}
}

// TestServerStopRejectsRecordForAnotherStateDir stops a marker copied into the
// wrong city: the state-dir field must name the directory the marker lives in.
func TestServerStopRejectsRecordForAnotherStateDir(t *testing.T) {
	dir := t.TempDir()
	host := &prochost.Fake{TableField: prochost.Table{4321: {PID: 4321}}}
	p := newServerStopProvider(t, dir, host)
	writeServerRecord(t, dir, filepath.Join(dir, "other-city"), 4321)

	err := p.ServerStop(context.Background())
	if err == nil {
		t.Fatal("ServerStop = nil, want a state-dir mismatch failure")
	}
	if len(host.Signals) != 0 {
		t.Errorf("signals = %v, want none", host.Signals)
	}
}
