//go:build unix

package provider

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/docbobo/rex-gascity/internal/rex"
)

// TestMigratePartialMergeFIFODestinationObstruction proves a non-regular
// destination entry is an obstruction, not a canonical copy: opening a FIFO
// with no writer blocks instead of reporting the merge as blocked.
func TestMigratePartialMergeFIFODestinationObstruction(t *testing.T) {
	base := migrateBase(t)
	rec := migrateRecord("acme")
	legacy := filepath.Join(base, "default")
	if err := NewFileStore(filepath.Join(legacy, "bindings")).Write(rec.Name, rec); err != nil {
		t.Fatalf("seed default: %v", err)
	}
	sourceFile := filepath.Join(legacy, "activity", "activity.json")
	if err := os.MkdirAll(filepath.Dir(sourceFile), 0o755); err != nil {
		t.Fatalf("seed activity: %v", err)
	}
	if err := os.WriteFile(sourceFile, []byte("{}"), 0o644); err != nil {
		t.Fatalf("seed activity file: %v", err)
	}
	canonical := filepath.Join(base, "acme")
	destFile := filepath.Join(canonical, "activity", "activity.json")
	if err := os.MkdirAll(filepath.Dir(destFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(destFile, 0o600); err != nil {
		t.Fatalf("seed fifo: %v", err)
	}

	fake := migrateFake("acme")
	clients := func(string, string) (rex.Client, bool) { return fake, true }
	rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	got := cityReport(t, rep, "acme")
	if got.To != 0 || got.Err == "" {
		t.Fatalf("fifo destination advanced the marker or hid the failure: %+v", got)
	}
	if !fileExists(sourceFile) {
		t.Fatalf("the source record was retired for a non-regular destination entry")
	}
	if _, ok := NewFileStore(filepath.Join(legacy, "bindings")).Load(rec.Name); !ok {
		t.Fatalf("the binding record left the source for a non-regular destination entry")
	}

	// Remove the FIFO: the source record moves in on retry.
	if err := os.Remove(destFile); err != nil {
		t.Fatal(err)
	}
	rep, err = MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate retry: %v", err)
	}
	got = cityReport(t, rep, "acme")
	if got.To != StateVersion || got.Err != "" {
		t.Fatalf("retry did not finish: %+v", got)
	}
	if dirExists(legacy) {
		t.Errorf("source dir %s survived the finished merge", legacy)
	}
	if !fileExists(filepath.Join(canonical, "activity", "activity.json")) {
		t.Errorf("the activity store did not land in the destination")
	}
}
