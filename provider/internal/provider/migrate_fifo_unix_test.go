//go:build unix

package provider

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/docbobo/rex-gascity/internal/rex"
)

// TestMigrateMergeFIFOSourceMarkerObstruction proves a source marker that is
// not a regular file is rejected before it is read. A FIFO with no writer
// blocks the read, so the run could neither report the obstruction nor reach
// the cities after it.
func TestMigrateMergeFIFOSourceMarkerObstruction(t *testing.T) {
	base := migrateBase(t)
	canonical := filepath.Join(base, "acme")
	if err := writeCityVersion(canonical, 0); err != nil {
		t.Fatalf("mark canonical: %v", err)
	}
	legacy := seedMigrateCity(t, base, "legacy", migrateRecord("acme"))
	marker := cityVersionPath(legacy)
	if err := syscall.Mkfifo(marker, 0o600); err != nil {
		t.Fatalf("seed fifo marker: %v", err)
	}
	// omega sorts after legacy, so reaching it proves the run continued past
	// the marker it could not read.
	omega := seedMigrateCity(t, base, "omega", migrateRecord("omega"))
	if err := writeCityVersion(omega, 0); err != nil {
		t.Fatalf("mark omega: %v", err)
	}

	clients := func(city, _ string) (rex.Client, bool) { return migrateFake(city), true }
	type result struct {
		rep MigrationReport
		err error
	}
	done := make(chan result, 1)
	go func() {
		rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
		done <- result{rep, err}
	}()
	var got result
	select {
	case got = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("migrate blocked reading a FIFO source marker instead of reporting it")
	}
	if got.err != nil {
		t.Fatalf("migrate: %v", got.err)
	}

	acme := cityReport(t, got.rep, "acme")
	if acme.To != 0 || acme.Err != "" {
		t.Fatalf("acme = %+v, want it held at the marked version with the FIFO reported", acme)
	}
	if len(acme.Manual) != 1 || !strings.Contains(acme.Manual[0], "not a regular file") {
		t.Fatalf("acme manual = %v, want one report about the non-regular source marker", acme.Manual)
	}
	if info, err := os.Lstat(marker); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Errorf("the FIFO marker was replaced or removed: %v, %v", info, err)
	}
	if _, ok := NewFileStore(filepath.Join(legacy, "bindings")).Load(migrateRecord("acme").Name); !ok {
		t.Errorf("the binding record left the source behind a non-regular marker")
	}
	if last := cityReport(t, got.rep, "omega"); last.To != StateVersion || last.Err != "" {
		t.Errorf("omega = %+v, want the run to continue past the unreadable marker", last)
	}
}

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
