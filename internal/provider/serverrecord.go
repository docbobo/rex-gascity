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
// no ownership record. The dispatcher maps it to exit 2, the unknown-op
// answer the provider gave before server-stop was registered.
var ErrNoServerRecord = errors.New("provider: no Rex server ownership record")

// serverRecord is the marker's JSON shape: the state dir the recorded server
// runs on, an id that names this server instance, and its pid.
type serverRecord struct {
	StateDir   string `json:"state_dir"`
	InstanceID string `json:"instance_id"`
	PID        int    `json:"pid"`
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

// readServerRecord reads and validates the ownership marker in dir.
func readServerRecord(dir string) (serverRecord, error) {
	path := filepath.Join(dir, serverRecordFile)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return serverRecord{}, ErrNoServerRecord
	}
	if err != nil {
		return serverRecord{}, fmt.Errorf("server-stop: read ownership record: %w", err)
	}
	var rec serverRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return serverRecord{}, fmt.Errorf("server-stop: parse ownership record %s: %w", path, err)
	}
	if rec.InstanceID == "" {
		return serverRecord{}, fmt.Errorf("server-stop: ownership record %s has no instance id", path)
	}
	if rec.PID <= 0 {
		return serverRecord{}, fmt.Errorf("server-stop: ownership record %s has no pid", path)
	}
	return rec, nil
}
