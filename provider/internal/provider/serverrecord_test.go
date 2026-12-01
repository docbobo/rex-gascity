package provider

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/docbobo/rex-gascity/internal/prochost"
)

// writeServerRecordJSON marshals the record instead of interpolating paths into
// a JSON string, so a TMPDIR containing a quote cannot invalidate the fixture.
func writeServerRecordJSON(t *testing.T, dir string, rec serverRecord) {
	t.Helper()
	body, err := json.Marshal(rec)
	if err != nil {
		t.Fatalf("marshal ownership record: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, serverRecordFile), body, 0o600); err != nil {
		t.Fatalf("write ownership record: %v", err)
	}
}

// writeServerRecord writes the ownership marker a city supervisor leaves in the
// city state dir before it starts a server it owns.
func writeServerRecord(t *testing.T, dir, stateDir string, pid int) {
	t.Helper()
	writeServerRecordJSON(t, dir, serverRecord{StateDir: stateDir, InstanceID: "inst-1", PID: pid})
}

// TestServerAddressInReadsTheCityRecord proves the migration resolves a city's
// Rex endpoint from that city's same ownership record: a recorded endpoint is
// known, an absent record leaves the shared-server default, and a record that
// does not settle the address stays unknown instead of naming another server.
func TestServerAddressInReadsTheCityRecord(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		endpoint string
		recorded bool
		known    bool
	}{
		{name: "no record"},
		{
			name:     "recorded endpoint",
			body:     `{"state_dir":"DIR","instance_id":"inst-1","pid":4321,"endpoint":"unix:///run/gc/acme/rex.sock"}`,
			endpoint: "unix:///run/gc/acme/rex.sock",
			recorded: true,
			known:    true,
		},
		{
			name:     "record from before endpoints",
			body:     `{"state_dir":"DIR","instance_id":"inst-1","pid":4321}`,
			recorded: true,
		},
		{
			name:     "malformed record",
			body:     `{`,
			recorded: true,
		},
		{
			name:     "record names another state dir",
			body:     `{"state_dir":"/somewhere/else","instance_id":"inst-1","pid":4321,"endpoint":"unix:///run/gc/other/rex.sock"}`,
			recorded: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.body != "" {
				body := strings.ReplaceAll(tc.body, "DIR", dir)
				if err := os.WriteFile(filepath.Join(dir, serverRecordFile), []byte(body), 0o600); err != nil {
					t.Fatalf("write ownership record: %v", err)
				}
			}
			got := ServerAddressIn(dir)
			if got.Endpoint != tc.endpoint || got.Recorded != tc.recorded || got.Known != tc.known {
				t.Errorf("ServerAddressIn = %+v, want endpoint %q recorded=%v known=%v",
					got, tc.endpoint, tc.recorded, tc.known)
			}
		})
	}
}

// TestServerAddressInTreatsNonRegularRecordAsUnknown proves a FIFO (or other
// non-regular file) at the ownership path is classified as recorded but
// unknown. Reading it directly would block with no writer and stall the
// migration walk before it could report the city.
func TestServerAddressInTreatsNonRegularRecordAsUnknown(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, serverRecordFile), 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan ServerAddress, 1)
	go func() { done <- ServerAddressIn(dir) }()
	select {
	case got := <-done:
		if !got.Recorded || got.Known || got.Endpoint != "" {
			t.Errorf("ServerAddressIn = %+v, want recorded but unknown", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ServerAddressIn blocked on a non-regular ownership record")
	}
}

// TestServerAddressInTreatsDanglingRecordLinkAsUnknown proves a dangling
// symlink at the ownership path is recorded but unknown, not absent. os.Stat
// follows the link and reports the missing target, so treating that as
// ErrNoServerRecord would let the migration substitute the shared server for a
// city whose record entry exists but cannot be read.
func TestServerAddressInTreatsDanglingRecordLinkAsUnknown(t *testing.T) {
	dir := t.TempDir()
	if err := os.Symlink(filepath.Join(dir, "gone.json"), filepath.Join(dir, serverRecordFile)); err != nil {
		t.Fatalf("symlink ownership record: %v", err)
	}
	got := ServerAddressIn(dir)
	if !got.Recorded || got.Known || got.Endpoint != "" {
		t.Errorf("ServerAddressIn = %+v, want recorded but unknown", got)
	}
}

// TestServerStopRefusesDanglingRecordLink proves the ownership guard does not
// read a dangling record link as a missing record: the entry exists, so the
// stop refuses with a failure rather than the no-record refusal that a caller
// reads as "this city owns no server".
func TestServerStopRefusesDanglingRecordLink(t *testing.T) {
	dir := t.TempDir()
	host := &prochost.Fake{}
	p := newServerStopProvider(t, dir, host)
	if err := os.Symlink(filepath.Join(dir, "gone.json"), filepath.Join(dir, serverRecordFile)); err != nil {
		t.Fatalf("symlink ownership record: %v", err)
	}

	err := p.ServerStop(context.Background())
	if err == nil {
		t.Fatal("ServerStop = nil, want a dangling-record failure")
	}
	if errors.Is(err, ErrNoServerRecord) {
		t.Fatalf("ServerStop = %v, want a failure, not the no-record refusal", err)
	}
	if len(host.Signals) != 0 {
		t.Errorf("signals = %v, want none", host.Signals)
	}
}

// writeServerRecordEndpoint writes an ownership marker that names the endpoint
// the recorded server answers on.
func writeServerRecordEndpoint(t *testing.T, dir, stateDir, endpoint string, pid int) {
	t.Helper()
	writeServerRecordJSON(t, dir, serverRecord{StateDir: stateDir, InstanceID: "inst-1", PID: pid, Endpoint: endpoint})
}

// TestCityServerAddressReadsFallbackSourceRecord proves the migration's address
// resolution follows the city's record into a legacy fallback dir: the pinned
// dir has no record yet, but a source that names only this city still carries
// the record the supervisor wrote. A source record that does not settle the
// address leaves it unknown instead of falling back to the shared server.
func TestCityServerAddressReadsFallbackSourceRecord(t *testing.T) {
	const sock = "unix:///run/gc/acme/rex.sock"
	tests := []struct {
		name     string
		setup    func(t *testing.T, canonical, legacy string)
		endpoint string
		recorded bool
		known    bool
	}{
		{
			name: "source records the endpoint",
			setup: func(t *testing.T, _, legacy string) {
				writeServerRecordEndpoint(t, legacy, legacy, sock, 4321)
			},
			endpoint: sock,
			recorded: true,
			known:    true,
		},
		{
			name: "source record has no endpoint",
			setup: func(t *testing.T, _, legacy string) {
				writeServerRecord(t, legacy, legacy, 4321)
			},
			recorded: true,
		},
		{
			name: "source record names the pinned dir",
			setup: func(t *testing.T, canonical, legacy string) {
				writeServerRecordEndpoint(t, legacy, canonical, sock, 4321)
			},
			recorded: true,
		},
		{
			name: "source is mixed",
			setup: func(t *testing.T, _, legacy string) {
				for _, city := range []string{"acme", "beta"} {
					rec := migrateRecord(city)
					if err := NewFileStore(filepath.Join(legacy, "bindings")).Write(rec.Name, rec); err != nil {
						t.Fatalf("seed %s: %v", city, err)
					}
				}
				writeServerRecordEndpoint(t, legacy, legacy, sock, 4321)
			},
		},
		{
			name:  "no record anywhere",
			setup: func(t *testing.T, _, _ string) {},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			canonical := filepath.Join(base, "acme")
			legacy := filepath.Join(base, "default")
			if err := os.MkdirAll(canonical, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := NewFileStore(filepath.Join(legacy, "bindings")).Write(migrateRecord("acme").Name, migrateRecord("acme")); err != nil {
				t.Fatalf("seed source: %v", err)
			}
			tc.setup(t, canonical, legacy)

			got := CityServerAddress(canonical, "acme")
			if got.Endpoint != tc.endpoint || got.Recorded != tc.recorded || got.Known != tc.known {
				t.Errorf("CityServerAddress = %+v, want endpoint %q recorded=%v known=%v",
					got, tc.endpoint, tc.recorded, tc.known)
			}
		})
	}
}

// TestCityServerAddressPrefersThePinnedRecord proves the pinned dir's own
// record wins over a stale fallback source copy.
func TestCityServerAddressPrefersThePinnedRecord(t *testing.T) {
	base := t.TempDir()
	canonical := filepath.Join(base, "acme")
	legacy := filepath.Join(base, "default")
	if err := os.MkdirAll(canonical, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := NewFileStore(filepath.Join(legacy, "bindings")).Write(migrateRecord("acme").Name, migrateRecord("acme")); err != nil {
		t.Fatalf("seed source: %v", err)
	}
	const pinnedSock = "unix:///run/gc/acme/rex.sock"
	writeServerRecordEndpoint(t, canonical, canonical, pinnedSock, 1)
	writeServerRecordEndpoint(t, legacy, legacy, "unix:///run/gc/stale/rex.sock", 2)

	got := CityServerAddress(canonical, "acme")
	if got.Endpoint != pinnedSock || !got.Recorded || !got.Known {
		t.Errorf("CityServerAddress = %+v, want the pinned endpoint %q", got, pinnedSock)
	}
}

// TestCityServerAddressDefersOnConflictingFallbackRecords proves two fallback
// sources that disagree do not let the migration pick one of them: the address
// stays unknown and the live-label step waits for a person.
func TestCityServerAddressDefersOnConflictingFallbackRecords(t *testing.T) {
	base := t.TempDir()
	canonical := filepath.Join(base, "acme")
	for _, src := range []string{"default", "legacy"} {
		dir := filepath.Join(base, src)
		if err := NewFileStore(filepath.Join(dir, "bindings")).Write(migrateRecord("acme").Name, migrateRecord("acme")); err != nil {
			t.Fatalf("seed %s: %v", src, err)
		}
		writeServerRecordEndpoint(t, dir, dir, "unix:///run/gc/"+src+"/rex.sock", 1)
	}

	got := CityServerAddress(canonical, "acme")
	if !got.Recorded || got.Known || got.Endpoint != "" {
		t.Errorf("CityServerAddress = %+v, want recorded but unknown", got)
	}
}

// TestCityServerAddressDefersOnAnUnreadableSiblingRecord proves an unreadable
// sibling directory is not evidence that the city has no ownership record. When
// that sibling also carries an ownership entry, the address stays unknown so
// the live-label step waits instead of probing the shared server. A sibling
// with no ownership entry hides nothing, so it is skipped and a recordless city
// keeps the shared-server default.
func TestCityServerAddressDefersOnAnUnreadableSiblingRecord(t *testing.T) {
	tests := []struct {
		name     string
		record   bool
		recorded bool
		known    bool
	}{
		{name: "unreadable sibling holds an ownership entry", record: true, recorded: true},
		{name: "unreadable sibling holds no ownership entry"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			canonical := filepath.Join(base, "acme")
			if err := os.MkdirAll(canonical, 0o755); err != nil {
				t.Fatal(err)
			}
			legacy := filepath.Join(base, "default")
			if err := os.MkdirAll(legacy, 0o755); err != nil {
				t.Fatal(err)
			}
			// A bindings *file* cannot be read as a record store, so the dir's
			// ownership cannot be checked: only its ownership entry is readable.
			if err := os.WriteFile(filepath.Join(legacy, "bindings"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			if tc.record {
				writeServerRecordEndpoint(t, legacy, legacy, "unix:///run/gc/acme/rex.sock", 4321)
			}

			got := CityServerAddress(canonical, "acme")
			if got.Endpoint != "" || got.Recorded != tc.recorded || got.Known != tc.known {
				t.Errorf("CityServerAddress = %+v, want endpoint \"\" recorded=%v known=%v", got, tc.recorded, tc.known)
			}
		})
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
