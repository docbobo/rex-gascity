package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// serverRecordFile is the ownership marker a city supervisor leaves in the
// city state dir when it starts a Rex server for the city. Its presence is the
// only thing that lets ServerStop signal a server: without it the provider
// refuses, so the user's shared server is never stopped.
const serverRecordFile = "rex-server.json"

// ErrNoServerRecord is returned by ServerStop when the city state dir carries
// no ownership record. Callers classify with errors.Is; the RPP wire result
// lives in cmd/gc-runtime-rex/opwire.go.
var ErrNoServerRecord = errors.New("provider: no Rex server ownership record")

// serverRecord is the marker's JSON shape: the state dir the recorded server
// runs on, an id that names this server instance, its pid, and the endpoint the
// server answers on. Endpoint is optional: a record written before endpoints
// were recorded has none, and the migration then leaves the city's live-label
// step pending instead of probing another server.
type serverRecord struct {
	StateDir   string `json:"state_dir"`
	InstanceID string `json:"instance_id"`
	PID        int    `json:"pid"`
	Endpoint   string `json:"endpoint,omitempty"`
}

// ServerAddress is what a city's ownership record says about the Rex server the
// city runs on.
type ServerAddress struct {
	// Endpoint is the address a client passes to rex -S.
	Endpoint string
	// Recorded reports whether the city state dir carries an ownership record.
	Recorded bool
	// Known reports whether the address is settled. It is false with Recorded
	// true when the record exists but does not say which server: no endpoint
	// field, or a record that cannot be read. A caller must then leave Rex work
	// pending rather than substitute another server.
	Known bool
}

// ServerAddressIn reports what the ownership record in the city state dir dir
// says about the city's Rex server. A missing record means the city has no
// city-owned server of its own: Recorded is false and the caller keeps its
// shared-server default. This is the read side the per-city migration uses to
// address each city's own server.
func ServerAddressIn(dir string) ServerAddress {
	rec, err := readServerRecord(dir)
	if errors.Is(err, ErrNoServerRecord) {
		return ServerAddress{}
	}
	if err != nil {
		return ServerAddress{Recorded: true}
	}
	// A record that names another state dir is stale or foreign, the same
	// condition ServerStop refuses; its endpoint is not this city's to read.
	if filepath.Clean(rec.StateDir) != filepath.Clean(dir) {
		return ServerAddress{Recorded: true}
	}
	return ServerAddress{Endpoint: rec.Endpoint, Recorded: true, Known: rec.Endpoint != ""}
}

// CityServerAddress reports the Rex server address the city's live state is on.
// It reads the city's own state dir first. When that dir carries no ownership
// record, it inspects the fallback source dirs whose binding records name only
// this city: the supervisor writes the record beside the state dir it started
// with, so a legacy dir can still hold this city's record after the migration
// adopted the city's pinned dir. A source that records an address settles it; a
// source whose record does not settle the address, or two sources that
// disagree, leave Known false so the live-label step stays pending instead of
// probing the shared server. A source whose binding records cannot be read is
// not evidence that the city has no record, so when that source also carries an
// ownership entry the address is unknown too: the entry it hides may be the
// city's only one. A source with no ownership entry hides nothing that could
// settle the address, so it is skipped and the shared-server default stands.
func CityServerAddress(dir, city string) ServerAddress {
	if addr := ServerAddressIn(dir); addr.Recorded {
		return addr
	}
	base := filepath.Dir(dir)
	entries, err := os.ReadDir(base)
	if err != nil {
		return ServerAddress{}
	}
	var endpoint string
	recorded := false
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		src := filepath.Join(base, entry.Name())
		if filepath.Clean(src) == filepath.Clean(dir) {
			continue
		}
		// Only a source that names this city and nothing else is this city's
		// fallback: a mixed or unnamed source stays its own entry, so its
		// record is not this city's to read. An unreadable source names no
		// city we can check, so it may be this one: if it carries an ownership
		// entry, that entry may be the city's only one and the address stays
		// unknown. A source with no ownership entry settles nothing either way.
		names, unnamed, err := stateDirCityNames(src)
		if err != nil {
			if ServerAddressIn(src).Recorded {
				return ServerAddress{Recorded: true}
			}
			continue
		}
		if unnamed > 0 || len(names) != 1 || !names[city] {
			continue
		}
		addr := ServerAddressIn(src)
		if !addr.Recorded {
			continue
		}
		recorded = true
		if !addr.Known {
			return ServerAddress{Recorded: true}
		}
		if endpoint != "" && endpoint != addr.Endpoint {
			return ServerAddress{Recorded: true}
		}
		endpoint = addr.Endpoint
	}
	if !recorded {
		return ServerAddress{}
	}
	return ServerAddress{Endpoint: endpoint, Recorded: true, Known: true}
}

// ServerStop stops the Rex server this city owns, and only that one. The
// ownership record in the city state dir names the server's pid; the process
// is sent SIGTERM, which makes Rex save its sessions before it exits (the same
// clean stop as `rex server stop`). A missing record is ErrNoServerRecord; a
// record that is malformed, names another state dir, or names a pid the host
// no longer has is a failure, never a signal to a pid that may have been
// recycled.
func (p *Provider) ServerStop(ctx context.Context) error {
	dir := p.ns.CanonicalDir()
	if dir == "" {
		var err error
		if dir, err = StateDir(p.city); err != nil {
			return fmt.Errorf("server-stop: state dir: %w", err)
		}
	}
	rec, err := readServerRecord(dir)
	if err != nil {
		return err
	}
	if filepath.Clean(rec.StateDir) != filepath.Clean(dir) {
		return fmt.Errorf("server-stop: ownership record names state dir %q, not %q", rec.StateDir, dir)
	}

	table, err := p.processHost.Table(ctx, false)
	if err != nil {
		return fmt.Errorf("server-stop: read process table: %w", err)
	}
	row, ok := table[rec.PID]
	if !ok || row.Zombie {
		return fmt.Errorf("server-stop: recorded server pid %d is gone", rec.PID)
	}
	if err := p.processHost.Signal(rec.PID, syscall.SIGTERM); err != nil {
		if errors.Is(err, syscall.ESRCH) || errors.Is(err, os.ErrProcessDone) {
			return fmt.Errorf("server-stop: recorded server pid %d is gone", rec.PID)
		}
		return fmt.Errorf("server-stop: signal pid %d: %w", rec.PID, err)
	}
	return nil
}

// writeServerRecordFile writes rec as the ownership marker in dir, atomically.
// It is not the supervisor's start path: it exists so the state migration can
// carry an existing record into the dir the state moved to, without ever
// inventing a server or an endpoint.
func writeServerRecordFile(dir string, rec serverRecord) error {
	body, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("server-stop: marshal ownership record: %w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, serverRecordFile+".*")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(append(body, '\n'))
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(tmp.Name(), 0o600)
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), filepath.Join(dir, serverRecordFile))
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
	}
	return werr
}

// readServerRecord reads and validates the ownership marker in dir.
func readServerRecord(dir string) (serverRecord, error) {
	path := filepath.Join(dir, serverRecordFile)
	// Lstat before anything that follows the link: os.Stat on a dangling
	// symlink reports the missing target, and reading that as "no record"
	// would let the migration pick the shared server for a city whose record
	// entry exists but cannot be read. Only a genuinely absent entry is
	// ErrNoServerRecord.
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return serverRecord{}, ErrNoServerRecord
	} else if err != nil {
		return serverRecord{}, fmt.Errorf("stat ownership record entry %s: %w", path, err)
	}
	// Stat before reading: opening a FIFO with no writer blocks forever, which
	// would hang the migration walk before it could report the city. A
	// non-regular record, or an entry whose link does not resolve, is recorded
	// but settles nothing.
	info, err := os.Stat(path)
	if err != nil {
		return serverRecord{}, fmt.Errorf("read ownership record %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return serverRecord{}, fmt.Errorf("ownership record %s is not a regular file", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return serverRecord{}, fmt.Errorf("read ownership record: %w", err)
	}
	var rec serverRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return serverRecord{}, fmt.Errorf("parse ownership record %s: %w", path, err)
	}
	if rec.InstanceID == "" {
		return serverRecord{}, fmt.Errorf("ownership record %s has no instance id", path)
	}
	if rec.PID <= 0 {
		return serverRecord{}, fmt.Errorf("ownership record %s has no pid", path)
	}
	return rec, nil
}
