package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/docbobo/rex-gascity/internal/prochost"
	"github.com/docbobo/rex-gascity/internal/provider"
)

// cityStateDir returns the state dir the harness city resolves to.
func cityStateDir(t *testing.T) string {
	t.Helper()
	return filepath.Join(os.Getenv("GC_REX_STATE_DIR"), "testcity")
}

// writeOwnershipRecord writes the marker a city supervisor leaves before it
// starts a server it owns.
func writeOwnershipRecord(t *testing.T, dir, stateDir string, pid int) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("make state dir: %v", err)
	}
	body, err := json.Marshal(map[string]any{
		"state_dir":   stateDir,
		"instance_id": "inst-1",
		"pid":         pid,
	})
	if err != nil {
		t.Fatalf("encode ownership record: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rex-server.json"), body, 0o600); err != nil {
		t.Fatalf("write ownership record: %v", err)
	}
}

// TestServerStopWithoutRecordExitsUnknown pins the refusal: no ownership
// record keeps exit 2, so a shared user server is never stopped.
func TestServerStopWithoutRecordExitsUnknown(t *testing.T) {
	h, _ := newHarness(t)
	r := h.run("", "server-stop")
	assertFailure(t, r, exitUnknown)
	if !strings.Contains(r.stderr, "no Rex server ownership record") {
		t.Errorf("stderr = %q, want the missing-record refusal", r.stderr)
	}
}

// TestServerStopStopsRecordedServer pins the op's stop path end to end: the
// marker's pid is looked up on the host seam and sent SIGTERM.
func TestServerStopStopsRecordedServer(t *testing.T) {
	h, _ := newHarness(t)
	host := &prochost.Fake{TableField: prochost.Table{4321: {PID: 4321, Comm: "rex"}}}
	h.options = append(h.options, provider.WithProcessHost(host))
	writeOwnershipRecord(t, cityStateDir(t), cityStateDir(t), 4321)

	h.must("", "server-stop")

	want := prochost.SignalCall{PID: 4321, Sig: syscall.SIGTERM}
	if len(host.Signals) != 1 || host.Signals[0] != want {
		t.Fatalf("signals = %v, want [%v]", host.Signals, want)
	}
}

// TestServerStopReportsGoneServer pins the stale-marker failure through the
// dispatcher: the recorded pid is absent, so the op fails instead of
// signalling a pid the host may have reused.
func TestServerStopReportsGoneServer(t *testing.T) {
	h, _ := newHarness(t)
	host := &prochost.Fake{}
	h.options = append(h.options, provider.WithProcessHost(host))
	writeOwnershipRecord(t, cityStateDir(t), cityStateDir(t), 9876)

	r := h.run("", "server-stop")
	assertFailure(t, r, exitFail)
	if !strings.Contains(r.stderr, strconv.Itoa(9876)) || !strings.Contains(r.stderr, "gone") {
		t.Errorf("stderr = %q, want it to name pid 9876 and say gone", r.stderr)
	}
	if len(host.Signals) != 0 {
		t.Errorf("signals = %v, want none", host.Signals)
	}
}
