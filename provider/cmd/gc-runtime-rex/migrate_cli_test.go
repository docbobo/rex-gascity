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
	"github.com/docbobo/rex-gascity/internal/rex/cli"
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
	return runMigrateCLIClient(t, base, func() rex.Client { return faketest.New() }, args...)
}

// runMigrateCLIClient is runMigrateCLI with a caller-chosen Rex client factory,
// for the cases that need Rex down or a stale live view.
func runMigrateCLIClient(t *testing.T, base string, client func() rex.Client, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	t.Setenv("GC_EXEC_STATE_DIR", base)
	t.Setenv("GC_REX_STATE_DIR", "")
	var out, errOut bytes.Buffer
	d := deps{newClient: client}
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

// TestMigrateCLICompleteMigrationExitsZero proves a run that advances a city
// from 0 to the newest version is clean: the applied steps are what the run did,
// not work left over, so the row exits 0 and agrees with its own verdict line.
// The same plan in a dry run is still a warning because nothing was applied.
func TestMigrateCLICompleteMigrationExitsZero(t *testing.T) {
	base := t.TempDir()
	alpha := writeCityVersion(t, base, "alpha", "0")

	code, stdout, stderr := runMigrateCLI(t, base, "--doctor", "--dry-run")
	if code != exitFail {
		t.Fatalf("dry-run exit = %d, want %d (planned work is a warning); stdout=%q stderr=%q", code, exitFail, stdout, stderr)
	}

	code, stdout, stderr = runMigrateCLI(t, base, "--doctor")
	if code != exitOK {
		t.Fatalf("complete migrate exit = %d, want %d; stdout=%q stderr=%q", code, exitOK, stdout, stderr)
	}
	if !strings.Contains(stdout, "every city state is at version 2") {
		t.Fatalf("migrate stdout = %q, want the current-version verdict", stdout)
	}
	if got := readFileString(t, alpha); got != "2" {
		t.Fatalf("alpha marker = %q after migrate, want 2", got)
	}

	// The bare JSON form maps the same report to the same exit code.
	code, stdout, stderr = runMigrateCLI(t, base)
	if code != exitOK {
		t.Fatalf("second migrate exit = %d, want %d; stdout=%q stderr=%q", code, exitOK, stdout, stderr)
	}
}

// TestMigrateCLIWorkLeftOverStaysAWarning proves a real run that leaves work
// for the operator exits 1 and keeps that work visible: a deferred step (Rex
// unavailable) keeps the marker before it, and manual work holds the marker
// before the step that reported it, so exit 0 never hides either.
func TestMigrateCLIWorkLeftOverStaysAWarning(t *testing.T) {
	rec := provider.Binding{
		Name:         provider.SessionName("alpha--worker"),
		SessionID:    rex.SessionID("session:alpha"),
		SessionLabel: "gc:alpha",
		WindowID:     rex.WindowID("window:alpha"),
		BlockID:      rex.BlockID("block:alpha"),
		TabLabel:     "Rig: alpha",
		PaneLabel:    "worker (alpha--worker)",
	}
	seed := func(t *testing.T) (string, string) {
		t.Helper()
		base := t.TempDir()
		marker := writeCityVersion(t, base, "alpha", "0")
		if err := provider.NewFileStore(filepath.Join(base, "alpha", "bindings")).Write(rec.Name, rec); err != nil {
			t.Fatalf("seed record: %v", err)
		}
		return base, marker
	}

	t.Run("deferred", func(t *testing.T) {
		base, marker := seed(t)
		fake := faketest.New()
		fake.ListSessionsErr = rex.ErrUnavailable
		code, stdout, stderr := runMigrateCLIClient(t, base, func() rex.Client { return fake }, "--doctor")
		if code != exitFail {
			t.Fatalf("deferred exit = %d, want %d; stdout=%q stderr=%q", code, exitFail, stdout, stderr)
		}
		if got := readFileString(t, marker); got != "1" {
			t.Fatalf("marker = %q, want 1 (merge applied, labels deferred)", got)
		}
		if !strings.Contains(stdout, "still need attention") {
			t.Fatalf("stdout = %q, want the attention verdict", stdout)
		}
	})

	t.Run("manual", func(t *testing.T) {
		base, marker := seed(t)
		fake := faketest.New()
		fake.SessionViewErr = rex.ErrNotFound // the record's window is gone
		code, stdout, stderr := runMigrateCLIClient(t, base, func() rex.Client { return fake }, "--doctor")
		if code != exitFail {
			t.Fatalf("manual exit = %d, want %d; stdout=%q stderr=%q", code, exitFail, stdout, stderr)
		}
		if got := readFileString(t, marker); got != "1" {
			t.Fatalf("marker = %q, want 1 (labels held before the manual step)", got)
		}
		if !strings.Contains(stdout, "still need attention") {
			t.Fatalf("stdout = %q, want the attention verdict", stdout)
		}
		if !strings.Contains(stdout, "stops before tagged-labels (manual step)") {
			t.Fatalf("stdout = %q, want the blocked step", stdout)
		}
		if !strings.Contains(stderr, "is stale") {
			t.Fatalf("stderr = %q, want the stale-record step", stderr)
		}
	})
}

// TestMigrateCLIReportsEveryCityWhenOneMarkerIsUnreadable proves one broken
// marker does not hide the other cities: both are named, the bad marker is left
// alone, and the run still exits 2.
func TestMigrateCLIReportsEveryCityWhenOneMarkerIsUnreadable(t *testing.T) {
	base := t.TempDir()
	badPath := writeCityVersion(t, base, "alpha", "bad")
	writeCityVersion(t, base, "beta", "2")

	code, stdout, stderr := runMigrateCLI(t, base, "--doctor")
	if code != exitUnknown {
		t.Fatalf("exit = %d, want %d (unreadable marker); stdout=%q stderr=%q", code, exitUnknown, stdout, stderr)
	}
	if !strings.Contains(stdout, "city alpha:") || !strings.Contains(stdout, "city beta:") {
		t.Fatalf("stdout = %q, want both cities reported", stdout)
	}
	if !strings.Contains(stderr, "city alpha:") {
		t.Fatalf("stderr = %q, want alpha's marker error", stderr)
	}
	if got := readFileString(t, badPath); got != "bad" {
		t.Fatalf("alpha marker = %q after the run, want bad (left alone)", got)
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

// TestMigrateCLIReportsUnreadableCity proves a city state dir whose bindings
// cannot be inspected is an error (exit 2) that names the city, not a silent
// skip that lets an otherwise empty run exit 0. "bindings" being a regular
// file makes ReadDir fail with a non-absence error, the case a permission
// denial also hits.
func TestMigrateCLIReportsUnreadableCity(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "broken-city")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bindings"), []byte("not a dir"), 0o644); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := runMigrateCLI(t, base, "--doctor")
	if code != exitUnknown {
		t.Fatalf("exit = %d, want %d (error); stdout=%q stderr=%q", code, exitUnknown, stdout, stderr)
	}
	if !strings.Contains(stdout, "could not read every city") {
		t.Errorf("stdout = %q, want the unreadable-state verdict", stdout)
	}
	if !strings.Contains(stderr, "broken-city") {
		t.Errorf("stderr = %q, want the affected city named", stderr)
	}
}

// TestMigrateClientUsesEachCityEndpoint proves the per-city factory reads each
// city's own ownership record instead of the single GC_REX_SERVER: a recorded
// endpoint is used, a record without one defers the step, and a city with no
// record keeps the shared default, which only the pinned city replaces with the
// process's own GC_REX_SERVER.
func TestMigrateClientUsesEachCityEndpoint(t *testing.T) {
	base := t.TempDir()
	mk := func(city, record string) string {
		dir := filepath.Join(base, city)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
		if record != "" {
			if err := os.WriteFile(filepath.Join(dir, "rex-server.json"), []byte(record), 0o600); err != nil {
				t.Fatalf("write record %s: %v", dir, err)
			}
		}
		return dir
	}
	const alphaSock = "unix:///run/gc/alpha/rex.sock"
	const gammaSock = "unix:///run/gc/gamma/rex.sock"
	alphaDir := mk("alpha", `{"state_dir":"`+filepath.Join(base, "alpha")+`","instance_id":"a","pid":1,"endpoint":"`+alphaSock+`"}`)
	betaDir := mk("beta", `{"state_dir":"`+filepath.Join(base, "beta")+`","instance_id":"b","pid":1}`)
	gammaDir := mk("gamma", "")
	deltaDir := mk("delta", "")

	t.Setenv("GC_EXEC_CITY_NAME", "")
	t.Setenv("GC_EXEC_CITY_PATH", "")
	t.Setenv("GC_REX_CITY", "gamma")

	d := deps{server: gammaSock}
	client, ok := d.migrateClient("alpha", alphaDir)
	if !ok {
		t.Fatal("alpha owns a recorded endpoint, want it resolved")
	}
	if c, isCLI := client.(*cli.Client); !isCLI || c.Server != alphaSock {
		t.Fatalf("alpha client = %#v, want server %q", client, alphaSock)
	}

	if _, ok := d.migrateClient("beta", betaDir); ok {
		t.Fatal("beta's record has no endpoint, want the step deferred")
	}

	client, ok = d.migrateClient("gamma", gammaDir)
	if !ok {
		t.Fatal("gamma is the pinned city, want its GC_REX_SERVER")
	}
	if c, isCLI := client.(*cli.Client); !isCLI || c.Server != gammaSock {
		t.Fatalf("gamma client = %#v, want server %q", client, gammaSock)
	}

	client, ok = d.migrateClient("delta", deltaDir)
	if !ok {
		t.Fatal("delta has no record, want the shared default")
	}
	if c, isCLI := client.(*cli.Client); !isCLI || c.Server != "" {
		t.Fatalf("delta client = %#v, want the shared-server default, never gamma's %q", client, gammaSock)
	}

	// Without a pin no city may claim GC_REX_SERVER: an unnamed city is on the
	// shared server, so a city-owned server is never read for it.
	t.Setenv("GC_REX_CITY", "")
	client, ok = d.migrateClient("gamma", gammaDir)
	if !ok {
		t.Fatal("gamma has no record, want the shared default when unpinned")
	}
	if c, isCLI := client.(*cli.Client); !isCLI || c.Server != "" {
		t.Fatalf("unpinned gamma client = %#v, want the shared-server default", client)
	}
}

// TestMigrateClientReadsAFallbackSourceRecord proves the per-city client
// follows the city's ownership record into a legacy fallback dir. The pinned
// dir carries no record yet, but the source that names only this city does, so
// the live-label step reads the city's own server instead of the shared one.
func TestMigrateClientReadsAFallbackSourceRecord(t *testing.T) {
	base := t.TempDir()
	deltaDir := filepath.Join(base, "delta")
	if err := os.MkdirAll(deltaDir, 0o755); err != nil {
		t.Fatalf("mkdir delta: %v", err)
	}
	legacy := filepath.Join(base, "default")
	rec := provider.Binding{
		Name:         provider.SessionName("delta--worker"),
		SessionID:    rex.SessionID("session:delta"),
		SessionLabel: "gc:delta",
		WindowID:     rex.WindowID("window:delta"),
		BlockID:      rex.BlockID("block:delta"),
		TabLabel:     "Rig: delta",
		PaneLabel:    "worker (delta--worker)",
	}
	if err := provider.NewFileStore(filepath.Join(legacy, "bindings")).Write(rec.Name, rec); err != nil {
		t.Fatalf("seed source: %v", err)
	}
	const deltaSock = "unix:///run/gc/delta/rex.sock"
	body := `{"state_dir":"` + legacy + `","instance_id":"d","pid":1,"endpoint":"` + deltaSock + `"}`
	if err := os.WriteFile(filepath.Join(legacy, "rex-server.json"), []byte(body), 0o600); err != nil {
		t.Fatalf("write source record: %v", err)
	}

	t.Setenv("GC_EXEC_CITY_NAME", "")
	t.Setenv("GC_EXEC_CITY_PATH", "")
	t.Setenv("GC_REX_CITY", "")
	d := deps{server: "unix:///run/gc/shared/rex.sock"}
	client, ok := d.migrateClient("delta", deltaDir)
	if !ok {
		t.Fatal("delta's source records an endpoint, want it resolved")
	}
	if c, isCLI := client.(*cli.Client); !isCLI || c.Server != deltaSock {
		t.Fatalf("delta client = %#v, want server %q, never the shared default", client, deltaSock)
	}
}

// TestMigrateCLIPassesEachCityToItsClient proves the migrate op hands the
// per-city factory both the city and its state dir, so the resolved endpoint
// belongs to the city being migrated.
func TestMigrateCLIPassesEachCityToItsClient(t *testing.T) {
	base := t.TempDir()
	writeCityVersion(t, base, "alpha", "1")
	writeCityVersion(t, base, "beta", "1")
	t.Setenv("GC_EXEC_STATE_DIR", base)
	t.Setenv("GC_REX_STATE_DIR", "")

	seen := map[string]string{}
	d := deps{newCityClient: func(city, dir string) (rex.Client, bool) {
		seen[city] = dir
		return faketest.New(), true
	}}
	var out, errOut bytes.Buffer
	// The steps run to completion, so the report exits 0; this test asserts the
	// per-city wiring, not the verdict.
	if code := runMigrate(context.Background(), nil, &out, &errOut, d); code != exitOK {
		t.Fatalf("migrate exit = %d, want %d; stdout=%q stderr=%q", code, exitOK, out.String(), errOut.String())
	}
	for _, city := range []string{"alpha", "beta"} {
		if got, want := seen[city], filepath.Join(base, city); got != want {
			t.Errorf("client for %q built with dir %q, want %q", city, got, want)
		}
	}
}

// TestMigrateCLIWarnsAboutUnreadableSibling proves the doctor row holds back
// only the entry whose records cannot be read: the healthy city reaches the
// newest version, the unreadable sibling keeps the exit code at 2, and the
// skipped dir is named as a warning on the city rather than as manual work.
func TestMigrateCLIWarnsAboutUnreadableSibling(t *testing.T) {
	base := t.TempDir()
	alphaDir := filepath.Join(base, "alpha")
	store := provider.NewFileStore(filepath.Join(alphaDir, "bindings"))
	if err := store.Write("alpha--worker", provider.Binding{
		Name:         provider.SessionName("alpha--worker"),
		SessionID:    rex.SessionID("session:alpha"),
		SessionLabel: "gc:alpha",
		WindowID:     rex.WindowID("window:alpha"),
		BlockID:      rex.BlockID("block:alpha"),
		TabLabel:     "Rig: alpha",
		PaneLabel:    "worker (alpha--worker)",
	}); err != nil {
		t.Fatalf("seed alpha: %v", err)
	}
	betaDir := filepath.Join(base, "beta")
	if err := os.MkdirAll(betaDir, 0o755); err != nil {
		t.Fatalf("mkdir beta: %v", err)
	}
	if err := os.WriteFile(filepath.Join(betaDir, "bindings"), nil, 0o644); err != nil {
		t.Fatalf("write beta bindings file: %v", err)
	}

	fake := faketest.New()
	fake.Sessions = []rex.Session{{ID: "session:alpha", Label: "gc:alpha"}}
	fake.Views = map[rex.SessionID]rex.SessionView{
		"session:alpha": {
			SessionID: "session:alpha",
			Label:     "gc:alpha",
			Windows: []rex.Window{{
				ID:    "window:alpha",
				Label: "Rig: alpha",
				Blocks: []rex.Block{{
					ID:    "block:alpha",
					Label: "worker (alpha--worker)",
				}},
			}},
		},
	}

	code, stdout, stderr := runMigrateCLIClient(t, base, func() rex.Client { return fake }, "--doctor")
	if code != exitUnknown {
		t.Fatalf("exit = %d, want %d while a city's bindings cannot be read; stdout=%q stderr=%q", code, exitUnknown, stdout, stderr)
	}
	if got := readFileString(t, filepath.Join(alphaDir, "format-version")); got != "2" {
		t.Fatalf("alpha marker = %q, want 2: the unreadable sibling must not hold it back", got)
	}
	if !strings.Contains(stdout, "city alpha: version 0 -> 2") {
		t.Fatalf("stdout = %q, want alpha reported at version 2", stdout)
	}
	if !strings.Contains(stderr, "city alpha: warning:") || !strings.Contains(stderr, betaDir) {
		t.Fatalf("stderr = %q, want a warning on alpha naming %s", stderr, betaDir)
	}
	if !strings.Contains(stderr, "city beta:") {
		t.Fatalf("stderr = %q, want beta's read failure on its own entry", stderr)
	}
}
