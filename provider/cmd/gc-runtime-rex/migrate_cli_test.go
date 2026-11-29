package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/docbobo/rex-gascity/internal/provider"
	"github.com/docbobo/rex-gascity/internal/rex"
	"github.com/docbobo/rex-gascity/internal/rex/faketest"
)

// writeCityVersion puts a version marker at <base>/<city>/format-version.
func writeCityVersion(t *testing.T, base, city, version string) string {
	t.Helper()
	dir := filepath.Join(base, city)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	path := filepath.Join(dir, "format-version")
	if err := os.WriteFile(path, []byte(version+"\n"), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

func readFileString(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return strings.TrimSpace(string(b))
}

// runMigrateCLI drives the migrate op the pack row calls, with a fake Rex
// client so the label step never needs a live server.
func runMigrateCLI(t *testing.T, base string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	t.Setenv("GC_EXEC_STATE_DIR", base)
	t.Setenv("GC_REX_STATE_DIR", "")
	var out, errOut bytes.Buffer
	d := deps{newClient: func() rex.Client { return faketest.New() }}
	code = runMigrate(context.Background(), args, &out, &errOut, d)
	return code, out.String(), errOut.String()
}

// TestMigrateCLIDryRunWritesNothingAndMapsExit proves the pack-facing contract:
// a city behind the current version is a warning (exit 1), a dry run names the
// planned migration and writes no marker, and an all-current state exits 0.
func TestMigrateCLIDryRunWritesNothingAndMapsExit(t *testing.T) {
	base := t.TempDir()
	alpha := writeCityVersion(t, base, "alpha", "2")
	beta := writeCityVersion(t, base, "beta", "1")

	code, stdout, stderr := runMigrateCLI(t, base, "--doctor", "--dry-run")
	if code != exitFail {
		t.Fatalf("dry-run exit = %d, want %d (warning); stdout=%q stderr=%q", code, exitFail, stdout, stderr)
	}
	if !strings.Contains(stdout, "need migration") {
		t.Fatalf("dry-run stdout = %q, want it to name the planned migration", stdout)
	}
	if got := readFileString(t, alpha); got != "2" {
		t.Fatalf("alpha marker = %q after dry run, want 2", got)
	}
	if got := readFileString(t, beta); got != "1" {
		t.Fatalf("beta marker = %q after dry run, want 1 (dry run must not advance)", got)
	}

	writeCityVersion(t, base, "beta", "2")
	code, stdout, stderr = runMigrateCLI(t, base, "--doctor", "--dry-run")
	if code != exitOK {
		t.Fatalf("clean exit = %d, want %d; stdout=%q stderr=%q", code, exitOK, stdout, stderr)
	}
}

// TestMigrateCLIRejectsBadRange proves the usage errors keep exit 2 so the
// pack row does not report a broken state as a plain warning.
func TestMigrateCLIRejectsBadRange(t *testing.T) {
	base := t.TempDir()
	for _, args := range [][]string{
		{"--to", "9"},
		{"--from"},
		{"--bogus"},
	} {
		code, stdout, stderr := runMigrateCLI(t, base, args...)
		if code != exitUnknown {
			t.Fatalf("%v exit = %d, want %d (error); stdout=%q stderr=%q", args, code, exitUnknown, stdout, stderr)
		}
	}
}

// TestMigrateCLIManualStepStopsBeforeMarker proves a city whose label step
// reports manual work stays behind: the marker does not advance, the doctor
// line names the blocked step, the manual detail reaches stderr, and the row
// exits 1 so the next fix retries the step instead of reporting the city clean.
func TestMigrateCLIManualStepStopsBeforeMarker(t *testing.T) {
	base := t.TempDir()
	marker := writeCityVersion(t, base, "alpha", "1")
	// A record whose live window the fake server no longer has is a manual
	// step, so the label step must not advance the marker.
	provider.NewFileStore(filepath.Join(base, "alpha", "bindings")).Save(provider.Binding{
		Name:         "alpha--worker",
		SessionID:    rex.SessionID("session:alpha"),
		SessionLabel: "gc:alpha",
		WindowID:     rex.WindowID("window:alpha"),
		BlockID:      rex.BlockID("block:alpha"),
		TabLabel:     "Rig: alpha",
		PaneLabel:    "worker (alpha--worker)",
	})

	code, stdout, stderr := runMigrateCLI(t, base, "--doctor")
	if code != exitFail {
		t.Fatalf("exit = %d, want %d (still behind); stdout=%q stderr=%q", code, exitFail, stdout, stderr)
	}
	if got := readFileString(t, marker); got != "1" {
		t.Fatalf("alpha marker = %q after a manual step, want 1 (not advanced)", got)
	}
	if !strings.Contains(stdout, "stops before tagged-labels (manual step)") {
		t.Errorf("stdout = %q, want it to name the blocked step", stdout)
	}
	if !strings.Contains(stderr, "stale") {
		t.Errorf("stderr = %q, want the manual detail", stderr)
	}
}
