package provider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/docbobo/rex-gascity/internal/cityscope"
	"github.com/docbobo/rex-gascity/internal/rex"
	"github.com/docbobo/rex-gascity/internal/rex/faketest"
)

// migrateBase clears the city env so stateBase lands in a fresh temp dir.
func migrateBase(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	t.Setenv("GC_EXEC_STATE_DIR", base)
	t.Setenv("GC_REX_STATE_DIR", base)
	t.Setenv("GC_EXEC_CITY_NAME", "")
	t.Setenv("GC_EXEC_CITY_PATH", "")
	t.Setenv("GC_REX_CITY", "")
	t.Setenv("GC_CITY", "")
	t.Setenv("GC_CITY_PATH", "")
	t.Setenv("GC_HOME", t.TempDir())
	return base
}

// migrateRecord is a binding record that still carries every pre-tag spelling
// for city.
func migrateRecord(city string) Binding {
	agent := city + "--worker"
	return Binding{
		Name:         SessionName(agent),
		SessionID:    rex.SessionID("session:" + city),
		SessionLabel: "gc:" + city,
		WindowID:     rex.WindowID("window:" + city),
		BlockID:      rex.BlockID("block:" + city),
		TabLabel:     "Rig: " + city,
		PaneLabel:    "worker (" + agent + ")",
	}
}

// migrateFake is a live Rex view matching migrateRecord.
func migrateFake(city string) *faketest.Fake {
	agent := city + "--worker"
	sid := rex.SessionID("session:" + city)
	f := faketest.New()
	f.Sessions = []rex.Session{{ID: sid, Label: "gc:" + city}}
	f.Views = map[rex.SessionID]rex.SessionView{
		sid: {
			SessionID: sid,
			Label:     "gc:" + city,
			Windows: []rex.Window{{
				ID:    rex.WindowID("window:" + city),
				Label: "Rig: " + city,
				Blocks: []rex.Block{{
					ID:    rex.BlockID("block:" + city),
					Label: "worker (" + agent + ")",
				}},
			}},
		},
	}
	return f
}

func seedMigrateCity(t *testing.T, base, city string, rec Binding) string {
	t.Helper()
	dir := filepath.Join(base, city)
	if err := NewFileStore(filepath.Join(dir, "bindings")).Write(rec.Name, rec); err != nil {
		t.Fatalf("seed %s: %v", city, err)
	}
	return dir
}

func cityReport(t *testing.T, rep MigrationReport, city string) CityMigration {
	t.Helper()
	for _, c := range rep.Cities {
		if c.City == city {
			return c
		}
	}
	t.Fatalf("report has no city %q: %+v", city, rep.Cities)
	return CityMigration{}
}

// migrateCityOnce runs one migration pass against the fake view for city and
// returns that city's report.
func migrateCityOnce(t *testing.T, city string) CityMigration {
	t.Helper()
	fake := migrateFake(city)
	clients := func(string, string) (rex.Client, bool) { return fake, true }
	rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return cityReport(t, rep, city)
}

// TestMigrateCitiesIndependentVersions proves each city advances from its own
// marker: a city at v0 runs both steps while a city already at the newest
// version is untouched. A second run is a no-op.
func TestMigrateCitiesIndependentVersions(t *testing.T) {
	base := migrateBase(t)
	alphaDir := seedMigrateCity(t, base, "alpha", migrateRecord("alpha"))
	betaDir := seedMigrateCity(t, base, "beta", migrateRecord("beta"))
	if err := writeCityVersion(betaDir, StateVersion); err != nil {
		t.Fatalf("mark beta: %v", err)
	}
	alphaFake, betaFake := migrateFake("alpha"), migrateFake("beta")
	betaFake.ListSessionsErr = rex.ErrUnavailable // proves beta is never read

	clients := func(city, _ string) (rex.Client, bool) {
		if city == "beta" {
			return betaFake, true
		}
		return alphaFake, true
	}
	rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}

	alpha := cityReport(t, rep, "alpha")
	if alpha.From != 0 || alpha.To != StateVersion || len(alpha.Steps) != 2 {
		t.Errorf("alpha = %+v, want 0 -> %d with both steps", alpha, StateVersion)
	}
	if alpha.Deferred != "" || alpha.Err != "" || len(alpha.Manual) != 0 {
		t.Errorf("alpha ended with a problem: %+v", alpha)
	}
	beta := cityReport(t, rep, "beta")
	if beta.From != StateVersion || beta.To != StateVersion || len(beta.Steps) != 0 {
		t.Errorf("beta = %+v, want untouched at %d", beta, StateVersion)
	}
	if got, _ := readCityVersion(alphaDir); got != StateVersion {
		t.Errorf("alpha marker = %d, want %d", got, StateVersion)
	}
	if got, _ := readCityVersion(betaDir); got != StateVersion {
		t.Errorf("beta marker = %d, want %d", got, StateVersion)
	}
	rec, ok := NewFileStore(filepath.Join(alphaDir, "bindings")).Load(migrateRecord("alpha").Name)
	if !ok {
		t.Fatalf("read alpha record: not found")
	}
	if rec.SessionLabel != "[city] alpha" || rec.TabLabel != "[rig] alpha" || rec.PaneLabel != "[worker] (alpha--worker)" {
		t.Errorf("alpha record labels = %q/%q/%q, want canonical", rec.SessionLabel, rec.TabLabel, rec.PaneLabel)
	}
	if got, _ := NewFileStore(filepath.Join(betaDir, "bindings")).Load(migrateRecord("beta").Name); got.SessionLabel != "gc:beta" {
		t.Errorf("beta record was rewritten to %q", got.SessionLabel)
	}

	// A second run at the newest version plans and does nothing.
	calls := len(alphaFake.LabelCalls)
	second, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	for _, c := range second.Cities {
		if len(c.Steps) != 0 || c.From != StateVersion || c.To != StateVersion {
			t.Errorf("second run touched %s: %+v", c.City, c)
		}
	}
	if len(alphaFake.LabelCalls) != calls {
		t.Errorf("second run made %d extra label calls", len(alphaFake.LabelCalls)-calls)
	}
}

// TestMigrateCitiesKeepsGoingWhenMarkerUnreadable proves an unreadable
// format-version lands in that city's report entry instead of stopping the run:
// the other cities still advance and the report keeps both entries.
func TestMigrateCitiesKeepsGoingWhenMarkerUnreadable(t *testing.T) {
	base := migrateBase(t)
	alphaDir := seedMigrateCity(t, base, "alpha", migrateRecord("alpha"))
	if err := os.WriteFile(cityVersionPath(alphaDir), []byte("bad\n"), 0o644); err != nil {
		t.Fatalf("write bad marker: %v", err)
	}
	betaDir := seedMigrateCity(t, base, "beta", migrateRecord("beta"))
	alphaFake, betaFake := migrateFake("alpha"), migrateFake("beta")

	rep, err := MigrateCities(context.Background(), func(city, _ string) (rex.Client, bool) {
		if city == "alpha" {
			return alphaFake, true
		}
		return betaFake, true
	}, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate returned the city error instead of reporting it: %v", err)
	}

	alpha := cityReport(t, rep, "alpha")
	if alpha.Err == "" {
		t.Errorf("alpha report has no error: %+v", alpha)
	}
	if alpha.From != 0 || alpha.To != 0 || len(alpha.Steps) != 0 {
		t.Errorf("alpha = %+v, want untouched with an error", alpha)
	}
	if got, _ := os.ReadFile(cityVersionPath(alphaDir)); string(got) != "bad\n" {
		t.Errorf("alpha marker = %q, want the unreadable marker left alone", got)
	}
	if !rep.Failed() {
		t.Error("report Failed() = false, want true while a city has an unreadable marker")
	}

	beta := cityReport(t, rep, "beta")
	if beta.Err != "" || beta.To != StateVersion {
		t.Errorf("beta = %+v, want migrated to %d", beta, StateVersion)
	}
	if got, _ := readCityVersion(betaDir); got != StateVersion {
		t.Errorf("beta marker on disk = %d, want %d", got, StateVersion)
	}
}

// TestMigrateCitiesReportsUnreadableBindingsDespiteMarker proves a marker does
// not short-circuit the binding inspection: a city already at the newest
// version whose bindings path cannot be listed is reported as unreadable
// instead of passing as up to date with no steps to run.
func TestMigrateCitiesReportsUnreadableBindingsDespiteMarker(t *testing.T) {
	base := migrateBase(t)
	dir := filepath.Join(base, "gamma")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(cityVersionPath(dir), []byte(fmt.Sprintf("%d\n", StateVersion)), 0o644); err != nil {
		t.Fatalf("write marker: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bindings"), nil, 0o644); err != nil {
		t.Fatalf("write bindings file: %v", err)
	}

	rep, err := MigrateCities(context.Background(), func(string, string) (rex.Client, bool) {
		return faketest.New(), true
	}, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	gamma := cityReport(t, rep, "gamma")
	if gamma.Err == "" {
		t.Errorf("gamma report has no error: %+v", gamma)
	}
	if gamma.From != 0 || gamma.To != 0 || len(gamma.Steps) != 0 {
		t.Errorf("gamma = %+v, want untouched with an error", gamma)
	}
	if !rep.Failed() {
		t.Error("report Failed() = false, want true while a city's bindings cannot be read")
	}
}

// unreadableSiblingDir seeds a sibling state dir whose bindings path is a
// regular file, so its records cannot be listed. The dir round-trips through
// the state-name encoding, so the walk knows it is a city directory.
func unreadableSiblingDir(t *testing.T, base, city string) string {
	t.Helper()
	dir := filepath.Join(base, city)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", city, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bindings"), nil, 0o644); err != nil {
		t.Fatalf("write %s bindings file: %v", city, err)
	}
	return dir
}

// TestMigrateUnreadableSiblingDoesNotBlockCity proves an unreadable sibling
// state dir is not evidence that it holds this city's records: the merge step
// skips it, the healthy city reaches the newest version, and the sibling is
// reported on its own entry instead of blocking a city it does not name.
func TestMigrateUnreadableSiblingDoesNotBlockCity(t *testing.T) {
	base := migrateBase(t)
	alphaDir := seedMigrateCity(t, base, "alpha", migrateRecord("alpha"))
	unreadableSiblingDir(t, base, "beta")
	alphaFake := migrateFake("alpha")

	rep, err := MigrateCities(context.Background(), func(string, string) (rex.Client, bool) {
		return alphaFake, true
	}, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}

	alpha := cityReport(t, rep, "alpha")
	if alpha.Err != "" || alpha.Blocked != "" || len(alpha.Manual) != 0 {
		t.Errorf("alpha = %+v, want no error, no manual work and no blocked step because of beta", alpha)
	}
	if alpha.To != StateVersion {
		t.Errorf("alpha.To = %d, want %d: an unrelated unreadable dir must not hold the city back", alpha.To, StateVersion)
	}
	if got, _ := readCityVersion(alphaDir); got != StateVersion {
		t.Errorf("alpha marker on disk = %d, want %d", got, StateVersion)
	}
	beta := cityReport(t, rep, "beta")
	if beta.Err == "" {
		t.Errorf("beta = %+v, want the read failure reported on its own entry", beta)
	}
	if !rep.Failed() {
		t.Error("report Failed() = false, want true while a city's bindings cannot be read")
	}
}

// TestMigrateRepairedSiblingIsDrainedAfterSkip proves skipping an unreadable
// sibling loses nothing: once its records can be read and name this city, the
// next run replans the merge and drains them into the city's pinned dir.
func TestMigrateRepairedSiblingIsDrainedAfterSkip(t *testing.T) {
	base := migrateBase(t)
	alphaDir := seedMigrateCity(t, base, "alpha", migrateRecord("alpha"))
	betaDir := unreadableSiblingDir(t, base, "beta")
	alphaFake := migrateFake("alpha")
	clients := func(string, string) (rex.Client, bool) { return alphaFake, true }

	rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("first migrate: %v", err)
	}
	if got := cityReport(t, rep, "alpha").To; got != StateVersion {
		t.Fatalf("alpha.To = %d, want %d before repairing beta", got, StateVersion)
	}

	// Repair the sibling: it now names alpha, so it is a fallback source the
	// pinned dir must drain even though alpha's marker is already newest.
	if err := os.Remove(filepath.Join(betaDir, "bindings")); err != nil {
		t.Fatalf("remove unreadable bindings: %v", err)
	}
	moved := migrateRecord("alpha")
	moved.Name = "alpha--worker2"
	moved.SessionID = "session:alpha2"
	moved.WindowID = "window:alpha2"
	moved.BlockID = "block:alpha2"
	if err := NewFileStore(filepath.Join(betaDir, "bindings")).Write(moved.Name, moved); err != nil {
		t.Fatalf("seed repaired beta: %v", err)
	}

	rep, err = MigrateCities(context.Background(), clients, MigrateOptions{To: 1})
	if err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if got := cityReport(t, rep, "alpha").To; got != 1 {
		t.Fatalf("alpha.To = %d, want 1 after the merge replan", got)
	}
	recs, err := NewFileStore(filepath.Join(alphaDir, "bindings")).List()
	if err != nil {
		t.Fatalf("list alpha bindings: %v", err)
	}
	found := false
	for _, rec := range recs {
		if rec.Name == moved.Name {
			found = true
		}
	}
	if !found {
		t.Errorf("alpha bindings = %+v, want %q drained from the repaired sibling", recs, moved.Name)
	}
	if _, err := os.Stat(betaDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat %s = %v, want the drained source removed", betaDir, err)
	}
}

// TestMigrateMarkedUnreadableSiblingHoldsCityBeforeMerge proves a sibling that
// carries a version marker but cannot be read is not skipped like a stray dir.
// Skipping it would mark the city's merge step done while the sibling stays a
// second marker: once its records become readable and name the city as their
// sole owner, the two-marker rule refuses the merge this run could still have
// done. Holding the city before the merge step leaves the repaired sibling
// drainable.
func TestMigrateMarkedUnreadableSiblingHoldsCityBeforeMerge(t *testing.T) {
	base := migrateBase(t)
	alphaDir := seedMigrateCity(t, base, "alpha", migrateRecord("alpha"))
	betaDir := unreadableSiblingDir(t, base, "beta")
	if err := writeCityVersion(betaDir, 0); err != nil {
		t.Fatalf("mark beta: %v", err)
	}
	alphaFake := migrateFake("alpha")
	clients := func(string, string) (rex.Client, bool) { return alphaFake, true }

	rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("first migrate: %v", err)
	}
	alpha := cityReport(t, rep, "alpha")
	if alpha.To != 0 || len(alpha.Manual) != 1 {
		t.Errorf("alpha = %+v, want it held before the merge step with one manual item", alpha)
	}
	if fileExists(cityVersionPath(alphaDir)) {
		t.Errorf("alpha recorded a version while a marked sibling could not be read")
	}

	// Repair the sibling: its records now name alpha as their sole owner.
	if err := os.Remove(filepath.Join(betaDir, "bindings")); err != nil {
		t.Fatalf("remove unreadable bindings: %v", err)
	}
	moved := migrateRecord("alpha")
	moved.Name = "alpha--worker2"
	moved.SessionID = "session:alpha2"
	moved.WindowID = "window:alpha2"
	moved.BlockID = "block:alpha2"
	if err := NewFileStore(filepath.Join(betaDir, "bindings")).Write(moved.Name, moved); err != nil {
		t.Fatalf("seed repaired beta: %v", err)
	}

	rep, err = MigrateCities(context.Background(), clients, MigrateOptions{To: 1})
	if err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if got := cityReport(t, rep, "alpha"); got.To != 1 || len(got.Manual) != 0 {
		t.Errorf("alpha on retry = %+v, want it to drain the repaired sibling and reach 1", got)
	}
	if _, ok := NewFileStore(filepath.Join(alphaDir, "bindings")).Load(moved.Name); !ok {
		t.Errorf("alpha bindings do not hold %q drained from the repaired sibling", moved.Name)
	}
	if _, err := os.Stat(betaDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat %s = %v, want the drained source removed", betaDir, err)
	}
}

// TestMigrateUnstatableSiblingMarkerHoldsCityBeforeMerge proves a marker whose
// stat fails for a reason other than absence counts as a marker, not as no
// marker. A permission error on a sibling's marker says nothing about whether
// the sibling is a real state dir, so reading it as absence would let the city
// advance past the merge while the sibling stays a second marker: once its
// records are readable and name this city as their sole owner, the two-marker
// rule refuses the merge this run could still have done.
func TestMigrateUnstatableSiblingMarkerHoldsCityBeforeMerge(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory modes; the stat cannot be made to fail")
	}
	base := migrateBase(t)
	alphaDir := seedMigrateCity(t, base, "alpha", migrateRecord("alpha"))
	betaDir := unreadableSiblingDir(t, base, "beta")
	if err := writeCityVersion(betaDir, 0); err != nil {
		t.Fatalf("mark beta: %v", err)
	}
	// A sibling whose own directory cannot be searched makes both the marker
	// stat and the binding listing fail with a permission error, so the marker's
	// presence is unknown rather than absent.
	if err := os.Chmod(betaDir, 0o000); err != nil {
		t.Fatalf("lock beta: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(betaDir, 0o755) })
	alphaFake := migrateFake("alpha")
	clients := func(string, string) (rex.Client, bool) { return alphaFake, true }

	rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("first migrate: %v", err)
	}
	alpha := cityReport(t, rep, "alpha")
	if alpha.To != 0 || len(alpha.Manual) != 1 {
		t.Errorf("alpha = %+v, want it held before the merge step with one manual item", alpha)
	}
	if _, err := os.Lstat(cityVersionPath(alphaDir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("alpha recorded a version while a sibling marker's presence was unknown: %v", err)
	}

	// Repair the sibling: it is searchable again and its records now name alpha
	// as their sole owner.
	if err := os.Chmod(betaDir, 0o755); err != nil {
		t.Fatalf("unlock beta: %v", err)
	}
	if err := os.Remove(filepath.Join(betaDir, "bindings")); err != nil {
		t.Fatalf("remove unreadable bindings: %v", err)
	}
	moved := migrateRecord("alpha")
	moved.Name = "alpha--worker3"
	moved.SessionID = "session:alpha3"
	moved.WindowID = "window:alpha3"
	moved.BlockID = "block:alpha3"
	if err := NewFileStore(filepath.Join(betaDir, "bindings")).Write(moved.Name, moved); err != nil {
		t.Fatalf("seed repaired beta: %v", err)
	}

	rep, err = MigrateCities(context.Background(), clients, MigrateOptions{To: 1})
	if err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if got := cityReport(t, rep, "alpha"); got.To != 1 || len(got.Manual) != 0 {
		t.Errorf("alpha on retry = %+v, want it to drain the repaired sibling and reach 1", got)
	}
	if _, ok := NewFileStore(filepath.Join(alphaDir, "bindings")).Load(moved.Name); !ok {
		t.Errorf("alpha bindings do not hold %q drained from the repaired sibling", moved.Name)
	}
	if _, err := os.Lstat(betaDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("lstat %s = %v, want the drained source removed", betaDir, err)
	}
}

// TestMigrateCitiesStalledRexStopsBeforeLabelStep proves a city whose Rex
// server is unreachable keeps the record-only step applied and stops at the
// marker before the label step, while a healthy city reaches the newest
// version in the same run.
func TestMigrateCitiesStalledRexStopsBeforeLabelStep(t *testing.T) {
	base := migrateBase(t)
	alphaDir := seedMigrateCity(t, base, "alpha", migrateRecord("alpha"))
	betaDir := seedMigrateCity(t, base, "beta", migrateRecord("beta"))
	alphaFake, betaFake := migrateFake("alpha"), migrateFake("beta")
	betaFake.ListSessionsErr = rex.ErrUnavailable

	rep, err := MigrateCities(context.Background(), func(city, _ string) (rex.Client, bool) {
		if city == "beta" {
			return betaFake, true
		}
		return alphaFake, true
	}, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}

	alpha := cityReport(t, rep, "alpha")
	if alpha.To != StateVersion || alpha.Deferred != "" {
		t.Errorf("alpha = %+v, want the newest version", alpha)
	}
	beta := cityReport(t, rep, "beta")
	if beta.To != 1 {
		t.Errorf("beta marker = %d, want 1 (merge applied, labels deferred)", beta.To)
	}
	if beta.Deferred != "tagged-labels" {
		t.Errorf("beta deferred = %q, want tagged-labels", beta.Deferred)
	}
	if len(beta.Steps) != 1 || beta.Steps[0].Name != "merge-fallback-state" {
		t.Errorf("beta steps = %+v, want only merge-fallback-state", beta.Steps)
	}
	if got, _ := readCityVersion(betaDir); got != 1 {
		t.Errorf("beta marker on disk = %d, want 1", got)
	}
	if got, _ := NewFileStore(filepath.Join(betaDir, "bindings")).Load(migrateRecord("beta").Name); got.SessionLabel != "gc:beta" {
		t.Errorf("beta record was rewritten while Rex was down: %q", got.SessionLabel)
	}
	if got, _ := NewFileStore(filepath.Join(alphaDir, "bindings")).Load(migrateRecord("alpha").Name); got.SessionLabel != "[city] alpha" {
		t.Errorf("alpha record = %q, want the healthy city converted", got.SessionLabel)
	}
	if !rep.Pending() || !rep.Behind() {
		t.Errorf("report should still be pending and behind: %+v", rep)
	}
}

// TestMigrateCitiesUnknownEndpointDefersLabelStep proves a city whose Rex
// endpoint cannot be determined applies only the record-only step: the label
// step stays pending instead of reading another city's server.
func TestMigrateCitiesUnknownEndpointDefersLabelStep(t *testing.T) {
	base := migrateBase(t)
	alphaDir := seedMigrateCity(t, base, "alpha", migrateRecord("alpha"))
	betaDir := seedMigrateCity(t, base, "beta", migrateRecord("beta"))
	alphaFake := migrateFake("alpha")

	rep, err := MigrateCities(context.Background(), func(city, _ string) (rex.Client, bool) {
		if city == "beta" {
			return nil, false // the city owns a server whose address is not recorded
		}
		return alphaFake, true
	}, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}

	alpha := cityReport(t, rep, "alpha")
	if alpha.To != StateVersion || alpha.Deferred != "" || alpha.Err != "" {
		t.Errorf("alpha = %+v, want it fully migrated", alpha)
	}
	beta := cityReport(t, rep, "beta")
	if beta.To != 1 || beta.Deferred != "tagged-labels" {
		t.Errorf("beta = %+v, want version 1 with tagged-labels deferred", beta)
	}
	if beta.Err != "" {
		t.Errorf("beta ended with a hard error: %+v", beta)
	}
	if got, _ := NewFileStore(filepath.Join(betaDir, "bindings")).Load(migrateRecord("beta").Name); got.SessionLabel != "gc:beta" {
		t.Errorf("beta record = %q, want it untouched", got.SessionLabel)
	}
	if got, _ := readCityVersion(betaDir); got != 1 {
		t.Errorf("beta marker on disk = %d, want 1", got)
	}
	if got, _ := NewFileStore(filepath.Join(alphaDir, "bindings")).Load(migrateRecord("alpha").Name); got.SessionLabel != "[city] alpha" {
		t.Errorf("alpha record = %q, want the resolvable city converted", got.SessionLabel)
	}
}

// TestMigrateCitiesDryRunWritesNothing proves a dry run names each city's
// version and planned steps without touching a marker, a record or a live
// label.
func TestMigrateCitiesDryRunWritesNothing(t *testing.T) {
	base := migrateBase(t)
	alphaDir := seedMigrateCity(t, base, "alpha", migrateRecord("alpha"))
	fake := migrateFake("alpha")

	rep, err := MigrateCities(context.Background(), func(string, string) (rex.Client, bool) { return fake, true }, MigrateOptions{DryRun: true})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	alpha := cityReport(t, rep, "alpha")
	if alpha.From != 0 || alpha.To != 0 {
		t.Errorf("dry run moved the version: %+v", alpha)
	}
	if len(alpha.Steps) != 2 || alpha.Steps[0].Name != "merge-fallback-state" || alpha.Steps[1].Name != "tagged-labels" {
		t.Errorf("dry run planned %+v, want both steps named", alpha.Steps)
	}
	if fileExists(cityVersionPath(alphaDir)) {
		t.Errorf("dry run wrote the marker %s", cityVersionPath(alphaDir))
	}
	if len(fake.LabelCalls) != 0 {
		t.Errorf("dry run made label calls: %+v", fake.LabelCalls)
	}
	if got, _ := NewFileStore(filepath.Join(alphaDir, "bindings")).Load(migrateRecord("alpha").Name); got.SessionLabel != "gc:alpha" {
		t.Errorf("dry run rewrote the record: %q", got.SessionLabel)
	}
}

// TestMigrateMergesFallbackStateDir proves the fallback dir is merged into the
// city's dir and removed, and the destination keeps its own marker.
func TestMigrateMergesFallbackStateDir(t *testing.T) {
	base := migrateBase(t)
	canonical := filepath.Join(base, "acme")
	legacy := seedMigrateCity(t, base, "legacy", migrateRecord("acme"))
	_ = canonical
	if err := writeCityVersion(legacy, 0); err != nil {
		t.Fatalf("mark legacy: %v", err)
	}
	fake := migrateFake("acme")

	p := New("acme", fake, WithNamespace(NewNamespaceForDirs(canonical)))
	res, err := stepMergeFallbackState(context.Background(), p)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if len(res.Touched) != 1 || filepath.Clean(res.Touched[0]) != filepath.Clean(legacy) {
		t.Errorf("touched = %v, want [%s]", res.Touched, legacy)
	}
	if dirExists(legacy) {
		t.Errorf("fallback dir %s still exists", legacy)
	}
	if _, ok := NewFileStore(filepath.Join(canonical, "bindings")).Load(migrateRecord("acme").Name); !ok {
		t.Errorf("record did not move into %s", canonical)
	}
	if fileExists(cityVersionPath(canonical)) {
		t.Errorf("merge invented a marker for the destination")
	}
}

// TestMigrateMergeSkipsSourceWithUnreadableMarker proves another city's merge
// never consumes a dir whose marker cannot be read: the records stay put, the
// unreadable marker survives, and the source city keeps its error entry.
func TestMigrateMergeSkipsSourceWithUnreadableMarker(t *testing.T) {
	base := migrateBase(t)
	// alpha holds a record naming beta, but its own marker is unreadable. A
	// beta migration must not treat alpha as a fallback source.
	alphaDir := seedMigrateCity(t, base, "alpha", migrateRecord("beta"))
	stale := migrateRecord("beta")
	stale.Name = "beta--stale"
	stale.SessionID = "session:beta-stale"
	if err := NewFileStore(filepath.Join(alphaDir, "bindings")).Write(stale.Name, stale); err != nil {
		t.Fatalf("seed stale beta record: %v", err)
	}
	if err := os.WriteFile(cityVersionPath(alphaDir), []byte("bad\n"), 0o644); err != nil {
		t.Fatalf("write bad marker: %v", err)
	}
	betaDir := seedMigrateCity(t, base, "beta", migrateRecord("beta"))
	alphaFake, betaFake := migrateFake("alpha"), migrateFake("beta")

	rep, err := MigrateCities(context.Background(), func(city, _ string) (rex.Client, bool) {
		if city == "alpha" {
			return alphaFake, true
		}
		return betaFake, true
	}, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}

	for _, c := range rep.Cities {
		if c.City == "alpha" {
			t.Errorf("alpha was walked as its own city despite being beta's fallback source: %+v", c)
		}
	}
	if got, _ := os.ReadFile(cityVersionPath(alphaDir)); string(got) != "bad\n" {
		t.Errorf("alpha marker = %q, want the unreadable marker left alone", got)
	}
	if _, ok := NewFileStore(filepath.Join(alphaDir, "bindings")).Load(stale.Name); !ok {
		t.Errorf("beta's merge consumed alpha's stale record despite the unreadable marker")
	}
	if _, ok := NewFileStore(filepath.Join(betaDir, "bindings")).Load(migrateRecord("beta").Name); !ok {
		t.Errorf("beta lost its own record")
	}
	if got := cityReport(t, rep, "beta"); got.To != 0 {
		t.Errorf("beta = %+v, want it held before the merge while the source stays unrepaired", got)
	}
	beta := cityReport(t, rep, "beta")
	if len(beta.Manual) == 0 {
		t.Errorf("beta report has no manual step: %+v", beta)
	}
	if fileExists(cityVersionPath(betaDir)) {
		t.Errorf("beta recorded a version while its merge is blocked")
	}

	// Once the operator resolves the source, the next run plans the merge
	// again and reaches the newest version.
	if err := os.RemoveAll(alphaDir); err != nil {
		t.Fatalf("remove alpha: %v", err)
	}
	second, err := MigrateCities(context.Background(), func(city, _ string) (rex.Client, bool) {
		if city == "alpha" {
			return alphaFake, true
		}
		return betaFake, true
	}, MigrateOptions{})
	if err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if got := cityReport(t, second, "beta"); got.To != StateVersion || got.Err != "" {
		t.Errorf("beta on retry = %+v, want it to reach %d", got, StateVersion)
	}
}

// TestMigrateCitiesRetriesMarkedDestinationWithUnreadableSource proves the
// unreadable-source check wins over the two-marker conflict rule: a destination
// that already carries a version still stays behind instead of recording the
// merge as complete.
func TestMigrateCitiesRetriesMarkedDestinationWithUnreadableSource(t *testing.T) {
	base := migrateBase(t)
	alphaDir := seedMigrateCity(t, base, "alpha", migrateRecord("alpha"))
	if err := writeCityVersion(alphaDir, 0); err != nil {
		t.Fatalf("mark alpha: %v", err)
	}
	legacyDir := seedMigrateCity(t, base, "legacy", migrateRecord("alpha"))
	if err := os.WriteFile(cityVersionPath(legacyDir), []byte("bad\n"), 0o644); err != nil {
		t.Fatalf("write bad marker: %v", err)
	}

	rep, err := MigrateCities(context.Background(), func(string, string) (rex.Client, bool) {
		return migrateFake("alpha"), true
	}, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}

	alpha := cityReport(t, rep, "alpha")
	if alpha.To != 0 {
		t.Errorf("alpha = %+v, want it held at the marked version 0", alpha)
	}
	if len(alpha.Manual) != 1 {
		t.Errorf("alpha manual = %v, want one report about the unreadable source", alpha.Manual)
	}
	if got, _ := os.ReadFile(cityVersionPath(alphaDir)); string(got) != "0\n" {
		t.Errorf("alpha marker = %q, want it unchanged", got)
	}
	if _, ok := NewFileStore(filepath.Join(legacyDir, "bindings")).Load(migrateRecord("alpha").Name); !ok {
		t.Errorf("alpha's merge consumed the unreadable source anyway")
	}
	for _, c := range rep.Cities {
		if c.City == "legacy" {
			t.Errorf("legacy was walked as its own city despite being alpha's fallback source: %+v", c)
		}
	}
}

// TestMigrateMergeReportsTwoMarkers proves the merge refuses to guess when
// both dirs carry a version: it reports a manual step and moves nothing.
func TestMigrateMergeReportsTwoMarkers(t *testing.T) {
	base := migrateBase(t)
	canonical := filepath.Join(base, "acme")
	legacy := seedMigrateCity(t, base, "legacy", migrateRecord("acme"))
	if err := writeCityVersion(canonical, 1); err != nil {
		t.Fatalf("mark canonical: %v", err)
	}
	if err := writeCityVersion(legacy, 1); err != nil {
		t.Fatalf("mark legacy: %v", err)
	}

	p := New("acme", migrateFake("acme"), WithNamespace(NewNamespaceForDirs(canonical)))
	res, err := stepMergeFallbackState(context.Background(), p)
	if err == nil {
		t.Fatal("merge: want an error so the city keeps its version")
	}
	if len(res.Manual) != 1 {
		t.Fatalf("manual = %v, want one report", res.Manual)
	}
	if !dirExists(legacy) {
		t.Errorf("merged %s despite both dirs carrying a marker", legacy)
	}
	if _, ok := NewFileStore(filepath.Join(legacy, "bindings")).Load(migrateRecord("acme").Name); !ok {
		t.Errorf("record left its source dir despite the manual report")
	}
}

// TestMigrateVersionedDestinationMergesUnmarkedSource proves a city whose
// marker is already past the merge step still inspects fallback sources: a
// source with no marker is merged before the later steps run.
func TestMigrateVersionedDestinationMergesUnmarkedSource(t *testing.T) {
	base := migrateBase(t)
	canonical := filepath.Join(base, "acme")
	if err := writeCityVersion(canonical, StateVersion); err != nil {
		t.Fatalf("mark canonical: %v", err)
	}
	legacy := seedMigrateCity(t, base, "legacy", migrateRecord("acme"))

	fake := migrateFake("acme")
	rep, err := MigrateCities(context.Background(), func(string, string) (rex.Client, bool) {
		return fake, true
	}, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	acme := cityReport(t, rep, "acme")
	if acme.To != StateVersion || acme.Err != "" {
		t.Fatalf("acme did not finish: %+v", acme)
	}
	if dirExists(legacy) {
		t.Errorf("source dir %s survived while acme was already at the newest version", legacy)
	}
	rec, ok := NewFileStore(filepath.Join(canonical, "bindings")).Load(migrateRecord("acme").Name)
	if !ok {
		t.Fatalf("merged record is not in the destination")
	}
	if rec.SessionLabel != "[city] acme" || rec.TabLabel != "[rig] acme" || rec.PaneLabel != "[worker] (acme--worker)" {
		t.Errorf("merged record labels = %q/%q/%q, want canonical", rec.SessionLabel, rec.TabLabel, rec.PaneLabel)
	}
	sid := rex.SessionID("session:acme")
	if got := fake.Sessions[0].Label; got != "[city] acme" {
		t.Errorf("live session label = %q, want [city] acme", got)
	}
	view := fake.Views[sid]
	if view.Label != "[city] acme" {
		t.Errorf("live view label = %q, want [city] acme", view.Label)
	}
	if len(view.Windows) != 1 || view.Windows[0].Label != "[rig] acme" {
		t.Errorf("live window labels = %+v, want [rig] acme", view.Windows)
	}
	if len(view.Windows) != 1 || len(view.Windows[0].Blocks) != 1 || view.Windows[0].Blocks[0].Label != "[worker] (acme--worker)" {
		t.Errorf("live block labels = %+v, want [worker] (acme--worker)", view.Windows)
	}
}

// TestMigrateVersionedDestinationRetiresCollidingSource proves a resolved
// canonical-copy conflict leaves no source behind: a record filename present in
// both a versioned destination and an unmarked fallback source is retired from
// the source, so a finished migration stays finished instead of replaying the
// merge (and the Rex-backed tag step) on every later run.
func TestMigrateVersionedDestinationRetiresCollidingSource(t *testing.T) {
	base := migrateBase(t)
	rec := migrateRecord("acme")
	canonical := filepath.Join(base, "acme")
	// The destination already holds the canonical copy of the record.
	if err := NewFileStore(filepath.Join(canonical, "bindings")).Write(rec.Name, rec); err != nil {
		t.Fatalf("seed canonical: %v", err)
	}
	if err := writeCityVersion(canonical, StateVersion); err != nil {
		t.Fatalf("mark canonical: %v", err)
	}
	// The unmarked source holds the same binding filename.
	legacy := seedMigrateCity(t, base, "legacy", rec)

	rep, err := MigrateCities(context.Background(), func(string, string) (rex.Client, bool) {
		return migrateFake("acme"), true
	}, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	acme := cityReport(t, rep, "acme")
	if acme.To != StateVersion || acme.Err != "" || len(acme.Manual) != 0 {
		t.Fatalf("acme did not finish over a canonical-copy conflict: %+v", acme)
	}
	if dirExists(legacy) {
		t.Errorf("source dir %s survived a resolved canonical-copy conflict", legacy)
	}
	if _, ok := NewFileStore(filepath.Join(canonical, "bindings")).Load(rec.Name); !ok {
		t.Errorf("the canonical record left the destination")
	}

	// A finished migration stays finished: with no source left to mistake for
	// pending work, a second run plans nothing and needs no Rex.
	fake := migrateFake("acme")
	fake.LabelErr = rex.ErrUnavailable
	retry, err := MigrateCities(context.Background(), func(string, string) (rex.Client, bool) {
		return fake, true
	}, MigrateOptions{})
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	again := cityReport(t, retry, "acme")
	if again.To != StateVersion || again.Deferred != "" || again.Err != "" || len(again.Steps) != 0 {
		t.Errorf("second run = %+v, want no steps and no Rex dependency", again)
	}
}

// TestMigrateVersionedDestinationRetriesTaggedStep proves an outage after the
// merge still leaves the tag conversion discoverable: the marker is lowered
// before the merge consumes the source, so a retry plans tagged-labels even
// with no source left.
func TestMigrateVersionedDestinationRetriesTaggedStep(t *testing.T) {
	base := migrateBase(t)
	canonical := filepath.Join(base, "acme")
	if err := writeCityVersion(canonical, StateVersion); err != nil {
		t.Fatalf("mark canonical: %v", err)
	}
	legacy := seedMigrateCity(t, base, "legacy", migrateRecord("acme"))

	fake := migrateFake("acme")
	fake.LabelErr = rex.ErrUnavailable
	rep, err := MigrateCities(context.Background(), func(string, string) (rex.Client, bool) {
		return fake, true
	}, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	acme := cityReport(t, rep, "acme")
	if acme.Deferred != "tagged-labels" {
		t.Fatalf("acme deferred = %q, want tagged-labels: %+v", acme.Deferred, acme)
	}
	if dirExists(legacy) {
		t.Errorf("source dir %s survived the merge", legacy)
	}
	if got, _ := readCityVersion(canonical); got != migrationSteps[0].Version {
		t.Fatalf("acme marker = %d, want it held below tagged-labels", got)
	}

	// The source is gone, but the lowered marker still plans the tag step.
	retry, err := MigrateCities(context.Background(), func(string, string) (rex.Client, bool) {
		return migrateFake("acme"), true
	}, MigrateOptions{})
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	acme = cityReport(t, retry, "acme")
	if acme.To != StateVersion || acme.Err != "" {
		t.Fatalf("retry did not finish: %+v", acme)
	}
	rec, ok := NewFileStore(filepath.Join(canonical, "bindings")).Load(migrateRecord("acme").Name)
	if !ok {
		t.Fatalf("merged record is not in the destination")
	}
	if rec.SessionLabel != "[city] acme" {
		t.Errorf("stored session label = %q, want [city] acme", rec.SessionLabel)
	}
}

// TestMigrateCheckpointFailureReportsNoSteps proves a city whose lowering
// checkpoint cannot be written reports an error and no steps: the planned steps
// never ran, and Steps is only the applied steps (or the planned ones in a dry
// run).
func TestMigrateCheckpointFailureReportsNoSteps(t *testing.T) {
	base := migrateBase(t)
	canonical := filepath.Join(base, "acme")
	if err := writeCityVersion(canonical, StateVersion); err != nil {
		t.Fatalf("mark canonical: %v", err)
	}
	seedMigrateCity(t, base, "legacy", migrateRecord("acme"))

	// A read-only city dir lets the marker be read but makes the checkpoint
	// write fail. Root ignores the mode, so the check needs an unprivileged run.
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory modes; the write cannot be made to fail")
	}
	if err := os.Chmod(canonical, 0o555); err != nil {
		t.Fatalf("lock canonical: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(canonical, 0o755) })

	rep, err := MigrateCities(context.Background(), func(string, string) (rex.Client, bool) {
		return migrateFake("acme"), true
	}, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	acme := cityReport(t, rep, "acme")
	if acme.Err == "" {
		t.Fatalf("acme = %+v, want a checkpoint write error", acme)
	}
	if len(acme.Steps) != 0 {
		t.Errorf("acme steps = %+v, want none: the planned steps never ran", acme.Steps)
	}
	if acme.To != StateVersion {
		t.Errorf("acme to = %d, want the unchanged marker %d", acme.To, StateVersion)
	}
	if rep.Pending() {
		t.Errorf("a failed checkpoint is not pending or planned work: %+v", rep)
	}
}

// TestMigrateMarkerWriteFailureKeepsStepWarnings proves a step's warnings
// survive a failed marker write: the step already ran and reported what it
// skipped, so the report keeps that warning beside the marker error instead of
// dropping it on the branch that records the version.
func TestMigrateMarkerWriteFailureKeepsStepWarnings(t *testing.T) {
	base := migrateBase(t)
	alphaDir := seedMigrateCity(t, base, "alpha", migrateRecord("alpha"))
	// The unreadable sibling makes the merge step report a warning and succeed.
	unreadableSiblingDir(t, base, "beta")

	// A read-only city dir lets its marker be read but makes the version write
	// fail after the merge step already ran. Root ignores the mode, so the
	// check needs an unprivileged run.
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory modes; the write cannot be made to fail")
	}
	if err := os.Chmod(alphaDir, 0o555); err != nil {
		t.Fatalf("lock alpha: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(alphaDir, 0o755) })

	rep, err := MigrateCities(context.Background(), func(string, string) (rex.Client, bool) {
		return migrateFake("alpha"), true
	}, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	alpha := cityReport(t, rep, "alpha")
	if alpha.Err == "" {
		t.Fatalf("alpha = %+v, want a marker write error", alpha)
	}
	if alpha.To != 0 {
		t.Errorf("alpha to = %d, want the unchanged marker 0", alpha.To)
	}
	kept := false
	for _, warning := range alpha.Warnings {
		if strings.Contains(warning, "beta") {
			kept = true
		}
	}
	if !kept {
		t.Errorf("alpha warnings = %v, want the skipped beta sibling's warning kept despite the marker write failure", alpha.Warnings)
	}
}

// TestMigrateVersionedDestinationReportsTwoMarkers proves resolving a source
// for an already-versioned destination does not hide the two-marker refusal: a
// readable source marker is a manual step, not a reason to skip the merge.
func TestMigrateVersionedDestinationReportsTwoMarkers(t *testing.T) {
	base := migrateBase(t)
	canonical := filepath.Join(base, "acme")
	if err := writeCityVersion(canonical, 1); err != nil {
		t.Fatalf("mark canonical: %v", err)
	}
	legacy := seedMigrateCity(t, base, "legacy", migrateRecord("acme"))
	if err := writeCityVersion(legacy, 0); err != nil {
		t.Fatalf("mark legacy: %v", err)
	}

	rep, err := MigrateCities(context.Background(), func(string, string) (rex.Client, bool) {
		return migrateFake("acme"), true
	}, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	acme := cityReport(t, rep, "acme")
	if len(acme.Manual) != 1 {
		t.Fatalf("manual = %v, want the two-marker refusal", acme.Manual)
	}
	if acme.To != 1 {
		t.Errorf("acme = %+v, want it held at version 1", acme)
	}
	if !dirExists(legacy) {
		t.Errorf("merged %s despite both dirs carrying a marker", legacy)
	}
}

// TestMigrateReportsFallbackOwnershipCycle proves two dirs that name each
// other are reported for a manual split, not silently skipped as sources.
func TestMigrateReportsFallbackOwnershipCycle(t *testing.T) {
	base := migrateBase(t)
	alpha := seedMigrateCity(t, base, "alpha", migrateRecord("beta"))
	beta := seedMigrateCity(t, base, "beta", migrateRecord("alpha"))

	rep, err := MigrateCities(context.Background(), func(string, string) (rex.Client, bool) {
		return migrateFake("alpha"), true
	}, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	for _, name := range []string{"alpha", "beta"} {
		if got := cityReport(t, rep, name); len(got.Manual) == 0 {
			t.Errorf("%s report has no manual split instruction: %+v", name, got)
		}
	}
	for _, dir := range []string{alpha, beta} {
		if fileExists(cityVersionPath(dir)) {
			t.Errorf("cycle dir %s recorded a version marker", dir)
		}
	}
}

// TestMigrateMergeRefusesUnlabeledBinding proves a source whose records do not
// all name the destination city is reported for manual work, not merged: one
// recognized city is not proof that every record belongs to it.
func TestMigrateMergeRefusesUnlabeledBinding(t *testing.T) {
	base := migrateBase(t)
	canonical := filepath.Join(base, "acme")
	legacy := seedMigrateCity(t, base, "legacy", migrateRecord("acme"))
	unlabeled := migrateRecord("stray")
	unlabeled.Name = SessionName("stray--worker")
	unlabeled.SessionLabel = "worker (stray--worker)"
	if err := NewFileStore(filepath.Join(legacy, "bindings")).Write(unlabeled.Name, unlabeled); err != nil {
		t.Fatalf("seed unlabeled binding: %v", err)
	}

	p := New("acme", migrateFake("acme"), WithNamespace(NewNamespaceForDirs(canonical)))
	res, err := stepMergeFallbackState(context.Background(), p)
	if err == nil {
		t.Fatal("merge: want an error so the city keeps its version")
	}
	if len(res.Manual) != 1 {
		t.Fatalf("manual = %v, want one report", res.Manual)
	}
	if len(res.Touched) != 0 {
		t.Errorf("touched = %v, want nothing moved", res.Touched)
	}
	if !dirExists(legacy) {
		t.Errorf("merged %s although one binding named no city", legacy)
	}
	for _, name := range []SessionName{migrateRecord("acme").Name, unlabeled.Name} {
		if _, ok := NewFileStore(filepath.Join(legacy, "bindings")).Load(name); !ok {
			t.Errorf("record %q left its source dir despite the manual report", name)
		}
	}
}

// TestMigrateMergeRefusesMultiCitySource proves a source whose records name
// more than one city is reported for manual work and the step returns an error,
// so the city's version stays where it was until the source is split.
func TestMigrateMergeRefusesMultiCitySource(t *testing.T) {
	base := migrateBase(t)
	canonical := filepath.Join(base, "acme")
	legacy := seedMigrateCity(t, base, "legacy", migrateRecord("acme"))
	other := migrateRecord("other")
	if err := NewFileStore(filepath.Join(legacy, "bindings")).Write(other.Name, other); err != nil {
		t.Fatalf("seed second city: %v", err)
	}

	p := New("acme", migrateFake("acme"), WithNamespace(NewNamespaceForDirs(canonical)))
	res, err := stepMergeFallbackState(context.Background(), p)
	if err == nil {
		t.Fatal("merge: want an error so the city keeps its version")
	}
	if len(res.Manual) != 1 {
		t.Fatalf("manual = %v, want one report", res.Manual)
	}
	if len(res.Touched) != 0 {
		t.Errorf("touched = %v, want nothing moved", res.Touched)
	}
	if !dirExists(legacy) {
		t.Errorf("merged %s although it named more than one city", legacy)
	}
}

// TestMigratePartialMergeDirectoryObstruction proves a directory where a
// destination record file must go counts as an incomplete transfer: the
// binding records stay in the source and the city keeps its version instead of
// recording a merge that left a store behind.
func TestMigratePartialMergeDirectoryObstruction(t *testing.T) {
	base := migrateBase(t)
	rec := migrateRecord("acme")
	legacy := filepath.Join(base, "default")
	if err := NewFileStore(filepath.Join(legacy, "bindings")).Write(rec.Name, rec); err != nil {
		t.Fatalf("seed default: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(legacy, "activity"), 0o755); err != nil {
		t.Fatalf("seed activity: %v", err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "activity", "activity.json"), []byte("{}"), 0o644); err != nil {
		t.Fatalf("seed activity file: %v", err)
	}
	canonical := filepath.Join(base, "acme")
	// A directory at the destination record's path cannot receive the source
	// file; the merge must report it as incomplete, not as a canonical copy.
	if err := os.MkdirAll(filepath.Join(canonical, "activity", "activity.json"), 0o755); err != nil {
		t.Fatal(err)
	}

	fake := migrateFake("acme")
	clients := func(string, string) (rex.Client, bool) { return fake, true }
	rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	got := cityReport(t, rep, "acme")
	if got.To != 0 || got.Err == "" {
		t.Fatalf("directory obstruction advanced the marker or hid the failure: %+v", got)
	}
	if _, ok := NewFileStore(filepath.Join(legacy, "bindings")).Load(rec.Name); !ok {
		t.Fatalf("the binding record left the source before every store moved")
	}

	// Clear the obstruction: the retained binding records still name acme, so
	// this run finishes the merge and removes the source.
	if err := os.RemoveAll(filepath.Join(canonical, "activity")); err != nil {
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
}

// TestMigratePartialMergeKeepsOwnershipForRetry proves a merge that transfers
// one store but cannot move another leaves the binding records in the source,
// so the next run can still derive the destination city from them. Without
// that, the binding records are gone but the version marker never advances,
// and the stranded store sits in a dir nothing can attribute to a city.
func TestMigratePartialMergeKeepsOwnershipForRetry(t *testing.T) {
	base := migrateBase(t)
	rec := migrateRecord("acme")
	legacy := filepath.Join(base, "default")
	if err := NewFileStore(filepath.Join(legacy, "bindings")).Write(rec.Name, rec); err != nil {
		t.Fatalf("seed default: %v", err)
	}
	for _, store := range []string{"meta", "activity"} {
		if err := os.MkdirAll(filepath.Join(legacy, store), 0o755); err != nil {
			t.Fatalf("seed %s: %v", store, err)
		}
		if err := os.WriteFile(filepath.Join(legacy, store, store+".json"), []byte("{}"), 0o644); err != nil {
			t.Fatalf("seed %s file: %v", store, err)
		}
	}
	canonical := filepath.Join(base, "acme")
	// A regular file where the destination's activity dir must go makes that
	// store impossible to move. The merge moves meta before it stops, so this
	// reproduces the reported shape: a store already transferred, a store the
	// merge could not take, and the binding records still in the source.
	if err := os.MkdirAll(canonical, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(canonical, "activity"), []byte("blocked"), 0o644); err != nil {
		t.Fatal(err)
	}

	fake := migrateFake("acme")
	clients := func(string, string) (rex.Client, bool) { return fake, true }
	rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	got := cityReport(t, rep, "acme")
	if got.To != 0 || got.Err == "" {
		t.Fatalf("partial merge advanced the marker or hid the failure: %+v", got)
	}
	if _, ok := NewFileStore(filepath.Join(legacy, "bindings")).Load(rec.Name); !ok {
		t.Fatalf("the binding record left the source before every other store moved")
	}
	if !fileExists(filepath.Join(canonical, "meta", "meta.json")) {
		t.Errorf("meta did not move before the blocked store")
	}

	// Clear the obstruction: the retained binding records still name acme, so
	// this run finishes the merge and removes the source.
	if err := os.Remove(filepath.Join(canonical, "activity")); err != nil {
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
	for _, store := range []string{"bindings", "meta", "activity"} {
		if !dirExists(filepath.Join(canonical, store)) {
			t.Errorf("%s store missing from the destination", store)
		}
	}
}

// TestMigrateCitiesRetriesSourceWithUnnamedBinding proves a source held back
// for an unnamed binding does not mark the merge complete: the destination
// stays at the pre-merge version, and the next run merges once the operator
// splits the source.
func TestMigrateCitiesRetriesSourceWithUnnamedBinding(t *testing.T) {
	base := migrateBase(t)
	canonical := filepath.Join(base, "acme")
	if err := os.MkdirAll(canonical, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeCityVersion(canonical, 0); err != nil {
		t.Fatalf("mark destination: %v", err)
	}
	legacy := seedMigrateCity(t, base, "legacy", migrateRecord("acme"))
	unlabeled := migrateRecord("stray")
	unlabeled.Name = SessionName("stray--worker")
	unlabeled.SessionLabel = "worker (stray--worker)"
	if err := NewFileStore(filepath.Join(legacy, "bindings")).Write(unlabeled.Name, unlabeled); err != nil {
		t.Fatalf("seed unlabeled binding: %v", err)
	}
	fake := migrateFake("acme")

	rep, err := MigrateCities(context.Background(), func(string, string) (rex.Client, bool) { return fake, true }, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	acme := cityReport(t, rep, "acme")
	if acme.To != 0 {
		t.Errorf("acme = %+v, want it held before the merge while the source stays unrepaired", acme)
	}
	if len(acme.Manual) == 0 {
		t.Errorf("acme report has no manual step: %+v", acme)
	}
	if got, _ := os.ReadFile(cityVersionPath(canonical)); string(got) != "0\n" {
		t.Errorf("acme marker = %q, want it held at 0 while its merge is blocked", got)
	}
	for _, name := range []SessionName{migrateRecord("acme").Name, unlabeled.Name} {
		if _, ok := NewFileStore(filepath.Join(legacy, "bindings")).Load(name); !ok {
			t.Errorf("record %q left the source dir despite the manual report", name)
		}
	}
	if fileExists(cityVersionPath(legacy)) {
		t.Errorf("ambiguous source %s recorded its own version marker", legacy)
	}

	// Once the operator splits the source, the next run plans the merge again
	// and reaches the newest version.
	NewFileStore(filepath.Join(legacy, "bindings")).Delete(unlabeled.Name)
	second, err := MigrateCities(context.Background(), func(string, string) (rex.Client, bool) { return fake, true }, MigrateOptions{})
	if err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if got := cityReport(t, second, "acme"); got.To != StateVersion || got.Err != "" {
		t.Errorf("acme on retry = %+v, want it to reach %d", got, StateVersion)
	}
}

// TestMigrateBlockedFallbackSourceDoesNotGetOwnMarker proves a directory that
// is a fallback source for a canonical city is never walked as its own city:
// while the merge is blocked, the source keeps no version marker, so clearing
// the obstruction lets the merge retry instead of seeing two markers.
func TestMigrateBlockedFallbackSourceDoesNotGetOwnMarker(t *testing.T) {
	base := migrateBase(t)
	canonical := filepath.Join(base, "acme")
	if err := os.MkdirAll(canonical, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeCityVersion(canonical, 0); err != nil {
		t.Fatalf("mark acme: %v", err)
	}
	legacy := seedMigrateCity(t, base, "legacy", migrateRecord("acme"))
	if err := os.MkdirAll(filepath.Join(legacy, "activity"), 0o755); err != nil {
		t.Fatalf("seed activity: %v", err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "activity", "activity.json"), []byte("{}"), 0o644); err != nil {
		t.Fatalf("seed activity file: %v", err)
	}
	// A regular file where the destination's activity dir must go blocks the
	// merge, so acme stays at version 0 on the first pass.
	if err := os.WriteFile(filepath.Join(canonical, "activity"), []byte("blocked"), 0o644); err != nil {
		t.Fatal(err)
	}

	fake := migrateFake("acme")
	clients := func(string, string) (rex.Client, bool) { return fake, true }
	rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	acme := cityReport(t, rep, "acme")
	if acme.To != 0 {
		t.Errorf("acme = %+v, want it held at version 0 while the merge is blocked", acme)
	}
	if fileExists(cityVersionPath(legacy)) {
		t.Fatalf("fallback source %s recorded its own version marker", legacy)
	}

	// Clear the obstruction: the source still belongs to acme and carries no
	// marker of its own, so the merge finishes instead of refusing two markers.
	if err := os.Remove(filepath.Join(canonical, "activity")); err != nil {
		t.Fatal(err)
	}
	rep, err = MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate retry: %v", err)
	}
	acme = cityReport(t, rep, "acme")
	if acme.To != StateVersion || acme.Err != "" {
		t.Fatalf("retry did not finish: %+v", acme)
	}
	if dirExists(legacy) {
		t.Errorf("source dir %s survived the finished merge", legacy)
	}
}

// TestMigratePartialMergeDanglingSymlinkObstruction proves a dangling symlink
// at a destination record path cannot count as a transferred record: the merge
// reports it and keeps the city's version so a later run moves the source file.
func TestMigratePartialMergeDanglingSymlinkObstruction(t *testing.T) {
	base := migrateBase(t)
	rec := migrateRecord("acme")
	legacy := filepath.Join(base, "default")
	if err := NewFileStore(filepath.Join(legacy, "bindings")).Write(rec.Name, rec); err != nil {
		t.Fatalf("seed default: %v", err)
	}
	canonical := filepath.Join(base, "acme")
	if err := os.MkdirAll(filepath.Join(canonical, "bindings"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(canonical, "bindings", nameKey(rec.Name)+".json")
	if err := os.Symlink(filepath.Join(canonical, "missing", nameKey(rec.Name)+".json"), link); err != nil {
		t.Fatalf("seed dangling symlink: %v", err)
	}

	fake := migrateFake("acme")
	clients := func(string, string) (rex.Client, bool) { return fake, true }
	rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	got := cityReport(t, rep, "acme")
	if got.To != 0 || got.Err == "" {
		t.Fatalf("dangling symlink advanced the marker or hid the failure: %+v", got)
	}
	if _, ok := NewFileStore(filepath.Join(legacy, "bindings")).Load(rec.Name); !ok {
		t.Fatalf("the binding record left the source for a dangling destination link")
	}
	if fileExists(cityVersionPath(canonical)) {
		t.Errorf("acme recorded a version while its merge was blocked")
	}

	// Remove the obstruction: the retained binding records still name acme, so
	// this run finishes the merge and removes the source.
	if err := os.Remove(link); err != nil {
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
}

func TestMigratePartialMergeLiveSymlinkObstruction(t *testing.T) {
	base := migrateBase(t)
	rec := migrateRecord("acme")
	legacy := filepath.Join(base, "default")
	if err := NewFileStore(filepath.Join(legacy, "bindings")).Write(rec.Name, rec); err != nil {
		t.Fatalf("seed default: %v", err)
	}
	canonical := filepath.Join(base, "acme")
	if err := os.MkdirAll(filepath.Join(canonical, "bindings"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The destination entry is a link to the source record itself, so it must
	// not be treated as a canonical copy: retiring the source would dangle the
	// link and leave the city with no readable record at all.
	sourceFile := filepath.Join(legacy, "bindings", nameKey(rec.Name)+".json")
	link := filepath.Join(canonical, "bindings", nameKey(rec.Name)+".json")
	if err := os.Symlink(sourceFile, link); err != nil {
		t.Fatalf("seed live symlink: %v", err)
	}

	fake := migrateFake("acme")
	clients := func(string, string) (rex.Client, bool) { return fake, true }
	rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	got := cityReport(t, rep, "acme")
	if got.To != 0 || got.Err == "" {
		t.Fatalf("live symlink advanced the marker or hid the failure: %+v", got)
	}
	if _, ok := NewFileStore(filepath.Join(legacy, "bindings")).Load(rec.Name); !ok {
		t.Fatalf("the source record was retired for a destination link that points at it")
	}
	if !fileExists(sourceFile) {
		t.Fatalf("the source record file was removed through the destination link")
	}

	// Remove the obstruction: the retained binding record moves in on retry.
	if err := os.Remove(link); err != nil {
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
	if _, ok := NewFileStore(filepath.Join(canonical, "bindings")).Load(rec.Name); !ok {
		t.Errorf("the record did not land in the destination")
	}
}

// TestMigratePartialMergeLinkedDestinationStoreObstruction proves a
// destination store dir that is a link to the source store is an obstruction,
// not a set of canonical copies. The link's leaf files are regular files
// reached through it, so a leaf check alone reads each source file as its own
// duplicate and retires the shared file.
func TestMigratePartialMergeLinkedDestinationStoreObstruction(t *testing.T) {
	base := migrateBase(t)
	rec := migrateRecord("acme")
	legacy := filepath.Join(base, "default")
	if err := NewFileStore(filepath.Join(legacy, "bindings")).Write(rec.Name, rec); err != nil {
		t.Fatalf("seed default: %v", err)
	}
	sourceActivity := filepath.Join(legacy, "activity")
	if err := os.MkdirAll(sourceActivity, 0o755); err != nil {
		t.Fatalf("seed activity: %v", err)
	}
	sourceFile := filepath.Join(sourceActivity, "activity.json")
	if err := os.WriteFile(sourceFile, []byte("{}"), 0o644); err != nil {
		t.Fatalf("seed activity file: %v", err)
	}
	canonical := filepath.Join(base, "acme")
	if err := os.MkdirAll(canonical, 0o755); err != nil {
		t.Fatal(err)
	}
	// canonical/activity is the source store, so the two paths name one store:
	// the leaf file is shared, not a destination copy that can win.
	link := filepath.Join(canonical, "activity")
	if err := os.Symlink(sourceActivity, link); err != nil {
		t.Fatalf("seed linked store: %v", err)
	}

	fake := migrateFake("acme")
	clients := func(string, string) (rex.Client, bool) { return fake, true }
	rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	got := cityReport(t, rep, "acme")
	if got.To != 0 || got.Err == "" {
		t.Fatalf("linked destination store advanced the marker or hid the failure: %+v", got)
	}
	if !fileExists(sourceFile) {
		t.Fatalf("the shared activity file was retired through the linked destination store")
	}
	if _, ok := NewFileStore(filepath.Join(legacy, "bindings")).Load(rec.Name); !ok {
		t.Fatalf("the binding record left the source for a linked destination store")
	}

	// Replace the link with a real dir: the source store moves in on retry.
	if err := os.Remove(link); err != nil {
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

// TestMigratePartialMergeUnreadableDestinationObstruction proves a destination
// copy that cannot be read is not a canonical copy that wins. Stat reads its
// metadata, but retiring the readable source would leave the migration
// complete with an unreadable destination record.
func TestMigratePartialMergeUnreadableDestinationObstruction(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file modes; the read cannot be made to fail")
	}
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
	if err := os.WriteFile(destFile, []byte(`{"identity":"block:acme"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(destFile, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(destFile, 0o600) })

	fake := migrateFake("acme")
	clients := func(string, string) (rex.Client, bool) { return fake, true }
	rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	got := cityReport(t, rep, "acme")
	if got.To != 0 || got.Err == "" {
		t.Fatalf("unreadable destination advanced the marker or hid the failure: %+v", got)
	}
	if !fileExists(sourceFile) {
		t.Fatalf("the readable source was retired for an unreadable destination copy")
	}

	// Make the destination readable: the source duplicate is retired and the
	// merge finishes.
	if err := os.Chmod(destFile, 0o600); err != nil {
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
}

// TestMigratePartialMergeUndecodableDestinationObstruction proves a
// destination record that opens but does not decode is not a canonical copy.
// Retiring the readable source for it would complete the merge with no usable
// record for that name.
func TestMigratePartialMergeUndecodableDestinationObstruction(t *testing.T) {
	base := migrateBase(t)
	rec := migrateRecord("acme")
	legacy := filepath.Join(base, "default")
	if err := NewFileStore(filepath.Join(legacy, "bindings")).Write(rec.Name, rec); err != nil {
		t.Fatalf("seed default: %v", err)
	}
	sourceFile := filepath.Join(legacy, "bindings", nameKey(rec.Name)+".json")
	canonical := filepath.Join(base, "acme")
	destFile := filepath.Join(canonical, "bindings", nameKey(rec.Name)+".json")
	if err := os.MkdirAll(filepath.Dir(destFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destFile, []byte(`{"name":`), 0o644); err != nil {
		t.Fatalf("seed truncated destination: %v", err)
	}

	fake := migrateFake("acme")
	clients := func(string, string) (rex.Client, bool) { return fake, true }
	rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	got := cityReport(t, rep, "acme")
	if got.To != 0 || got.Err == "" {
		t.Fatalf("undecodable destination advanced the marker or hid the failure: %+v", got)
	}
	if !fileExists(sourceFile) {
		t.Fatalf("the readable source was retired for an undecodable destination record")
	}
	if _, ok := NewFileStore(filepath.Join(legacy, "bindings")).Load(rec.Name); !ok {
		t.Fatalf("the binding record left the source for an undecodable destination record")
	}

	// Drop the unusable destination: the source record moves in on retry.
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
	if _, ok := NewFileStore(filepath.Join(canonical, "bindings")).Load(rec.Name); !ok {
		t.Errorf("the record did not land in the destination")
	}
}

// TestMigratePartialMergeNullDestinationObstruction proves a destination file
// whose JSON is a bare null decodes without error into an empty record, which
// is not a usable copy. Retiring the readable source for it would finish the
// merge with no record for that name.
func TestMigratePartialMergeNullDestinationObstruction(t *testing.T) {
	base := migrateBase(t)
	rec := migrateRecord("acme")
	legacy := filepath.Join(base, "default")
	if err := NewFileStore(filepath.Join(legacy, "bindings")).Write(rec.Name, rec); err != nil {
		t.Fatalf("seed default: %v", err)
	}
	sourceFile := filepath.Join(legacy, "bindings", nameKey(rec.Name)+".json")
	canonical := filepath.Join(base, "acme")
	destFile := filepath.Join(canonical, "bindings", nameKey(rec.Name)+".json")
	if err := os.MkdirAll(filepath.Dir(destFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destFile, []byte("null"), 0o644); err != nil {
		t.Fatalf("seed null destination: %v", err)
	}

	got := migrateCityOnce(t, "acme")
	if got.To != 0 || got.Err == "" {
		t.Fatalf("null destination advanced the marker or hid the failure: %+v", got)
	}
	if !fileExists(sourceFile) {
		t.Fatalf("the readable source was retired for a null destination record")
	}
	if _, ok := NewFileStore(filepath.Join(legacy, "bindings")).Load(rec.Name); !ok {
		t.Fatalf("the binding record left the source for a null destination record")
	}

	// Drop the unusable destination: the source record moves in on retry.
	if err := os.Remove(destFile); err != nil {
		t.Fatal(err)
	}
	got = migrateCityOnce(t, "acme")
	if got.To != StateVersion || got.Err != "" {
		t.Fatalf("retry did not finish: %+v", got)
	}
	if dirExists(legacy) {
		t.Errorf("source dir %s survived the finished merge", legacy)
	}
	if _, ok := NewFileStore(filepath.Join(canonical, "bindings")).Load(rec.Name); !ok {
		t.Errorf("the record did not land in the destination")
	}
}

// TestMigratePartialMergeUnboundDestinationObstruction proves a destination
// binding that names its session but not its bound pane is a provisional start
// record, not a usable copy. It decodes, so retirement must not treat it as
// canonical and drop the source, which still carries the block id.
func TestMigratePartialMergeUnboundDestinationObstruction(t *testing.T) {
	base := migrateBase(t)
	rec := migrateRecord("acme")
	legacy := filepath.Join(base, "default")
	if err := NewFileStore(filepath.Join(legacy, "bindings")).Write(rec.Name, rec); err != nil {
		t.Fatalf("seed default: %v", err)
	}
	sourceFile := filepath.Join(legacy, "bindings", nameKey(rec.Name)+".json")
	dest := NewFileStore(filepath.Join(base, "acme", "bindings"))
	provisional := Binding{Name: rec.Name, SessionID: rec.SessionID}
	if err := dest.Write(rec.Name, provisional); err != nil {
		t.Fatalf("seed provisional destination: %v", err)
	}

	got := migrateCityOnce(t, "acme")
	if got.To != 0 || got.Err == "" {
		t.Fatalf("provisional destination advanced the marker or hid the failure: %+v", got)
	}
	if !fileExists(sourceFile) {
		t.Fatalf("the source was retired for a provisional destination record")
	}
	keep, ok := dest.Load(rec.Name)
	if !ok || keep.BlockID != "" {
		t.Fatalf("the provisional destination was replaced: %+v", keep)
	}

	// Bind the destination: the source record is now a duplicate, not the
	// only copy, and the merge may retire it.
	if err := dest.Write(rec.Name, rec); err != nil {
		t.Fatal(err)
	}
	got = migrateCityOnce(t, "acme")
	if got.To != StateVersion || got.Err != "" {
		t.Fatalf("retry did not finish: %+v", got)
	}
	if dirExists(legacy) {
		t.Errorf("source dir %s survived the finished merge", legacy)
	}
	if got, _ := dest.Load(rec.Name); got.BlockID != rec.BlockID {
		t.Errorf("destination record changed: %+v", got)
	}
}

// TestMigratePartialMergeWindowlessDestinationObstruction proves a destination
// binding with a session and pane but no window identity is still incomplete:
// the binding match and label migration compare WindowID, so retiring the
// source would drop the only window the name can match.
func TestMigratePartialMergeWindowlessDestinationObstruction(t *testing.T) {
	base := migrateBase(t)
	rec := migrateRecord("acme")
	legacy := filepath.Join(base, "default")
	if err := NewFileStore(filepath.Join(legacy, "bindings")).Write(rec.Name, rec); err != nil {
		t.Fatalf("seed default: %v", err)
	}
	sourceFile := filepath.Join(legacy, "bindings", nameKey(rec.Name)+".json")
	dest := NewFileStore(filepath.Join(base, "acme", "bindings"))
	windowless := Binding{Name: rec.Name, SessionID: rec.SessionID, BlockID: rec.BlockID}
	if err := dest.Write(rec.Name, windowless); err != nil {
		t.Fatalf("seed windowless destination: %v", err)
	}

	got := migrateCityOnce(t, "acme")
	if got.To != 0 || got.Err == "" {
		t.Fatalf("windowless destination advanced the marker or hid the failure: %+v", got)
	}
	if !fileExists(sourceFile) {
		t.Fatalf("the source was retired for a windowless destination record")
	}
}

// TestMigratePartialMergeDifferentBindingDestinationObstruction proves a
// complete destination binding that names a different session, tab or bound
// pane is not a copy of the source record that shares its name. The merge
// retires the source only when both copies describe the same binding; retiring
// the live source for a stale canonical record would leave the name resolving
// to a pane that no longer exists.
func TestMigratePartialMergeDifferentBindingDestinationObstruction(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Binding)
	}{
		{"session", func(b *Binding) { b.SessionID = "session:old" }},
		{"tab", func(b *Binding) { b.WindowID = "window:old" }},
		{"pane", func(b *Binding) { b.BlockID = "block:old" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := migrateBase(t)
			rec := migrateRecord("acme")
			legacy := filepath.Join(base, "default")
			if err := NewFileStore(filepath.Join(legacy, "bindings")).Write(rec.Name, rec); err != nil {
				t.Fatalf("seed default: %v", err)
			}
			sourceFile := filepath.Join(legacy, "bindings", nameKey(rec.Name)+".json")
			dest := NewFileStore(filepath.Join(base, "acme", "bindings"))
			stale := rec
			tc.mutate(&stale)
			if err := dest.Write(rec.Name, stale); err != nil {
				t.Fatalf("seed stale destination: %v", err)
			}

			got := migrateCityOnce(t, "acme")
			if got.To != 0 || got.Err == "" {
				t.Fatalf("destination naming a different %s advanced the marker or hid the failure: %+v", tc.name, got)
			}
			if !fileExists(sourceFile) {
				t.Fatalf("the source was retired for a destination naming a different %s", tc.name)
			}
			if keep, ok := dest.Load(rec.Name); !ok || keep.SessionID != stale.SessionID || keep.WindowID != stale.WindowID || keep.BlockID != stale.BlockID {
				t.Fatalf("the destination record changed while the mismatch was unreported: %+v", keep)
			}

			// Resolving the mismatch by hand (here: making the destination hold
			// the live record) lets the merge finish and retire the source.
			if err := dest.Write(rec.Name, rec); err != nil {
				t.Fatal(err)
			}
			got = migrateCityOnce(t, "acme")
			if got.To != StateVersion || got.Err != "" {
				t.Fatalf("retry did not finish: %+v", got)
			}
			if dirExists(legacy) {
				t.Errorf("source dir %s survived the finished merge", legacy)
			}
		})
	}
}

// TestMigratePartialMergeRetiresLabelOnlyDifference proves the identity check
// does not read a label difference as a different binding: the labels are what
// the tag step rewrites, and the bound session, tab and pane decide the record.
func TestMigratePartialMergeRetiresLabelOnlyDifference(t *testing.T) {
	base := migrateBase(t)
	rec := migrateRecord("acme")
	legacy := filepath.Join(base, "default")
	if err := NewFileStore(filepath.Join(legacy, "bindings")).Write(rec.Name, rec); err != nil {
		t.Fatalf("seed default: %v", err)
	}
	dest := NewFileStore(filepath.Join(base, "acme", "bindings"))
	tagged := rec
	tagged.SessionLabel = "[city] acme"
	tagged.TabLabel = "[rig] acme"
	if err := dest.Write(rec.Name, tagged); err != nil {
		t.Fatalf("seed tagged destination: %v", err)
	}

	got := migrateCityOnce(t, "acme")
	if got.To != StateVersion || got.Err != "" {
		t.Fatalf("a label-only difference blocked the merge: %+v", got)
	}
	if dirExists(legacy) {
		t.Errorf("source dir %s survived the finished merge", legacy)
	}
	if keep, ok := dest.Load(rec.Name); !ok || keep.SessionID != rec.SessionID || keep.WindowID != rec.WindowID || keep.BlockID != rec.BlockID {
		t.Errorf("destination record changed: %+v", keep)
	}
}

// TestDestinationDecodesBindingIdentity proves a destination binding counts as
// a copy only when it carries every identity field the Binder needs. A record
// missing one is a manual obstruction, not a canonical copy.
func TestDestinationDecodesBindingIdentity(t *testing.T) {
	base := migrateRecord("acme")
	cases := []struct {
		name string
		drop func(*Binding)
	}{
		{"name", func(b *Binding) { b.Name = "" }},
		{"session", func(b *Binding) { b.SessionID = "" }},
		{"window", func(b *Binding) { b.WindowID = "" }},
		{"pane", func(b *Binding) { b.BlockID = "" }},
		{"session label", func(b *Binding) { b.SessionLabel = "" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			rec := base
			tc.drop(&rec)
			if err := NewFileStore(dir).Write(base.Name, rec); err != nil {
				t.Fatalf("seed: %v", err)
			}
			path := filepath.Join(dir, nameKey(base.Name)+".json")
			if err := destinationDecodes("bindings", path); err == nil {
				t.Fatalf("accepted a binding without %s", tc.name)
			}
		})
	}
	t.Run("complete", func(t *testing.T) {
		dir := t.TempDir()
		if err := NewFileStore(dir).Write(base.Name, base); err != nil {
			t.Fatalf("seed: %v", err)
		}
		path := filepath.Join(dir, nameKey(base.Name)+".json")
		if err := destinationDecodes("bindings", path); err != nil {
			t.Fatalf("rejected a complete binding: %v", err)
		}
	})
}

func TestMigrateEffectiveCityFromDefault(t *testing.T) {
	base := migrateBase(t)
	dir := filepath.Join(base, "default")
	rec := migrateRecord("Shady_Sands")
	rec.SessionLabel = "[city] Shady_Sands"
	if err := NewFileStore(filepath.Join(dir, "bindings")).Write(rec.Name, rec); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if got := effectiveCity(dir, "default"); got != "Shady_Sands" {
		t.Errorf("effectiveCity = %q, want Shady_Sands", got)
	}
}

// TestMigrateTaggedLabelsReportsForeignPane proves a live pane whose label
// names another session is reported, not retagged into the record: copying the
// live label would turn a mismatch the Binder rejects into an exact match.
func TestMigrateTaggedLabelsReportsForeignPane(t *testing.T) {
	base := migrateBase(t)
	rec := migrateRecord("acme")
	dir := seedMigrateCity(t, base, "acme", rec)
	fake := migrateFake("acme")
	fake.Views[rec.SessionID].Windows[0].Blocks[0].Label = "helper (acme--helper)"

	p := New("acme", fake, WithNamespace(NewNamespaceForDirs(dir)))
	res, err := stepTaggedLabels(context.Background(), p)
	if err != nil {
		t.Fatalf("tagged labels: %v", err)
	}
	if len(res.Manual) != 1 {
		t.Fatalf("manual = %v, want one report for the foreign pane", res.Manual)
	}
	if !strings.Contains(res.Manual[0], string(rec.Name)) {
		t.Errorf("manual report %q does not name the record", res.Manual[0])
	}
	for _, call := range fake.LabelCalls {
		if call.Kind == "block" {
			t.Errorf("relabelled pane %s to %q despite the mismatch", call.BlockID, call.Label)
		}
	}
	got, ok := NewFileStore(filepath.Join(dir, "bindings")).Load(rec.Name)
	if !ok {
		t.Fatalf("read record: not found")
	}
	if got.PaneLabel != rec.PaneLabel {
		t.Errorf("record pane label = %q, want the stored %q", got.PaneLabel, rec.PaneLabel)
	}
}

// TestMigrateTaggedLabelsReportsPaneOutsideItsWindow proves a block id that
// lives in another window of the session is not claimed for the record: the
// record names its tab, so a pane elsewhere is a mismatch to report.
func TestMigrateTaggedLabelsReportsPaneOutsideItsWindow(t *testing.T) {
	base := migrateBase(t)
	rec := migrateRecord("acme")
	dir := seedMigrateCity(t, base, "acme", rec)
	fake := migrateFake("acme")
	view := fake.Views[rec.SessionID]
	blk := view.Windows[0].Blocks[0]
	view.Windows = []rex.Window{
		{ID: rec.WindowID, Label: "Rig: acme"},
		{ID: "window:other", Label: "[rig] other", Blocks: []rex.Block{blk}},
	}
	fake.Views[rec.SessionID] = view

	p := New("acme", fake, WithNamespace(NewNamespaceForDirs(dir)))
	res, err := stepTaggedLabels(context.Background(), p)
	if err != nil {
		t.Fatalf("tagged labels: %v", err)
	}
	if len(res.Manual) != 1 {
		t.Fatalf("manual = %v, want one report for the moved pane", res.Manual)
	}
	if !strings.Contains(res.Manual[0], string(rec.BlockID)) {
		t.Errorf("manual report %q does not name the pane", res.Manual[0])
	}
	for _, call := range fake.LabelCalls {
		if call.Kind == "block" {
			t.Errorf("relabelled pane %s to %q in another window", call.BlockID, call.Label)
		}
	}
	got, ok := NewFileStore(filepath.Join(dir, "bindings")).Load(rec.Name)
	if !ok {
		t.Fatalf("read record: not found")
	}
	if got.PaneLabel != rec.PaneLabel {
		t.Errorf("record pane label = %q, want the stored %q", got.PaneLabel, rec.PaneLabel)
	}
}

// TestMigrateCitiesManualStepDoesNotAdvanceMarker proves a step that reports
// manual work holds the city before its marker. A foreign live pane leaves the
// record unconverted and the city at the merge step; a retry reports the same
// manual work instead of skipping the label step; once the operator repairs
// the pane the retry converts the record and advances.
func TestMigrateCitiesManualStepDoesNotAdvanceMarker(t *testing.T) {
	base := migrateBase(t)
	rec := migrateRecord("alpha")
	dir := seedMigrateCity(t, base, "alpha", rec)
	fake := migrateFake("alpha")
	setPane := func(label string) {
		view := fake.Views[rec.SessionID]
		view.Windows[0].Blocks[0].Label = label
		fake.Views[rec.SessionID] = view
	}
	setPane("helper (alpha--helper)")
	clients := func(string, string) (rex.Client, bool) { return fake, true }

	rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	alpha := cityReport(t, rep, "alpha")
	if alpha.To != 1 || alpha.Blocked != "tagged-labels" {
		t.Fatalf("first run = %+v, want blocked before tagged-labels at version 1", alpha)
	}
	if len(alpha.Manual) != 1 || !strings.Contains(alpha.Manual[0], "helper (alpha--helper)") {
		t.Errorf("manual = %v, want the foreign pane report", alpha.Manual)
	}
	if len(alpha.Steps) != 2 || alpha.Steps[0].Name != "merge-fallback-state" || alpha.Steps[1].Name != "tagged-labels" {
		t.Errorf("steps = %+v, want the applied merge and the attempted label step", alpha.Steps)
	}
	if len(alpha.Steps) == 2 && len(alpha.Steps[1].Touched) != 2 {
		t.Errorf("label step touched = %v, want the session and tab it renamed", alpha.Steps[1].Touched)
	}
	if got, _ := readCityVersion(dir); got != 1 {
		t.Fatalf("marker on disk = %d, want 1 (before tagged-labels)", got)
	}
	if !rep.Pending() || !rep.Behind() {
		t.Errorf("report should stay pending and behind: %+v", rep)
	}
	if got, _ := NewFileStore(filepath.Join(dir, "bindings")).Load(rec.Name); got.PaneLabel != rec.PaneLabel {
		t.Errorf("record pane label = %q, want the stored %q", got.PaneLabel, rec.PaneLabel)
	}

	// A second run retries the label step and reports the same manual work
	// instead of reporting the city clean.
	second, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	again := cityReport(t, second, "alpha")
	if again.From != 1 || again.To != 1 || again.Blocked != "tagged-labels" || len(again.Manual) != 1 {
		t.Errorf("second run = %+v, want it blocked at 1 again", again)
	}

	// The operator relabels the pane; the retry converts the record and
	// advances the marker.
	setPane("worker (alpha--worker)")
	fixed, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("repair migrate: %v", err)
	}
	done := cityReport(t, fixed, "alpha")
	if done.To != StateVersion || done.Blocked != "" || len(done.Manual) != 0 {
		t.Errorf("after repair = %+v, want the newest version", done)
	}
	if got, _ := readCityVersion(dir); got != StateVersion {
		t.Errorf("marker after repair = %d, want %d", got, StateVersion)
	}
	if got, _ := NewFileStore(filepath.Join(dir, "bindings")).Load(rec.Name); got.PaneLabel != "[worker] (alpha--worker)" {
		t.Errorf("record pane label after repair = %q, want canonical", got.PaneLabel)
	}
}

// TestMigrateCitiesStaleTaggedRecordAdvances proves the manual-step hold does
// not over-block: a record already in the tag grammar whose session Rex no
// longer has needs no rewrite, so it is skipped and the city advances instead
// of reporting manual work forever.
func TestMigrateCitiesStaleTaggedRecordAdvances(t *testing.T) {
	base := migrateBase(t)
	rec := migrateRecord("alpha")
	rec.SessionLabel = "[city] alpha"
	rec.TabLabel = "[rig] alpha"
	rec.PaneLabel = "[worker] (alpha--worker)"
	dir := seedMigrateCity(t, base, "alpha", rec)
	fake := migrateFake("alpha")
	fake.Sessions = nil
	fake.Views = nil
	fake.NotFoundSessions = map[rex.SessionID]bool{rec.SessionID: true}

	rep, err := MigrateCities(context.Background(), func(string, string) (rex.Client, bool) { return fake, true }, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	alpha := cityReport(t, rep, "alpha")
	if alpha.To != StateVersion || alpha.Blocked != "" || len(alpha.Manual) != 0 {
		t.Errorf("alpha = %+v, want the newest version with no manual work", alpha)
	}
	if got, _ := readCityVersion(dir); got != StateVersion {
		t.Errorf("marker = %d, want %d", got, StateVersion)
	}
}

// TestMigrateCitiesUnexpectedViewErrorStillBlocks proves the stale-record
// exemption covers only a session Rex reports as absent: an unexpected
// SessionView failure stays visible instead of being skipped as if the record
// needed no rewrite.
func TestMigrateCitiesUnexpectedViewErrorStillBlocks(t *testing.T) {
	base := migrateBase(t)
	rec := migrateRecord("alpha")
	rec.SessionLabel = "[city] alpha"
	rec.TabLabel = "[rig] alpha"
	rec.PaneLabel = "[worker] (alpha--worker)"
	dir := seedMigrateCity(t, base, "alpha", rec)
	fake := migrateFake("alpha")
	fake.Sessions = []rex.Session{{ID: rec.SessionID, Label: rec.SessionLabel}}
	fake.SessionViewErr = errors.New("view exploded")

	rep, err := MigrateCities(context.Background(), func(string, string) (rex.Client, bool) { return fake, true }, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	alpha := cityReport(t, rep, "alpha")
	if alpha.To != 1 || alpha.Blocked != "tagged-labels" {
		t.Fatalf("alpha = %+v, want blocked at 1 with the inspection error visible", alpha)
	}
	if len(alpha.Manual) != 1 || !strings.Contains(alpha.Manual[0], "view exploded") {
		t.Errorf("manual = %v, want the inspection error", alpha.Manual)
	}
	if got, _ := readCityVersion(dir); got != 1 {
		t.Errorf("marker = %d, want 1", got)
	}
}

// TestMigrateCitiesUnknownEntryKeepsMergeManual proves the merge leaves the
// source attributable while an entry it cannot move remains: nothing moves, so
// every retry reports the entry again, and the merge completes once the
// operator removes it.
func TestMigrateCitiesUnknownEntryKeepsMergeManual(t *testing.T) {
	base := migrateBase(t)
	rec := migrateRecord("acme")
	legacy := filepath.Join(base, "default")
	if err := NewFileStore(filepath.Join(legacy, "bindings")).Write(rec.Name, rec); err != nil {
		t.Fatalf("seed default: %v", err)
	}
	junk := filepath.Join(legacy, "junk")
	if err := os.WriteFile(junk, []byte("x"), 0o644); err != nil {
		t.Fatalf("seed unknown entry: %v", err)
	}
	fake := migrateFake("acme")
	clients := func(string, string) (rex.Client, bool) { return fake, true }

	rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	alpha := cityReport(t, rep, "acme")
	if alpha.To != 0 || alpha.Blocked != "merge-fallback-state" || alpha.Err != "" {
		t.Fatalf("first run = %+v, want the merge blocked as manual work", alpha)
	}
	if len(alpha.Manual) == 0 || !strings.Contains(strings.Join(alpha.Manual, "; "), "junk") {
		t.Errorf("manual = %v, want the unknown entry", alpha.Manual)
	}
	if _, ok := NewFileStore(filepath.Join(legacy, "bindings")).Load(rec.Name); !ok {
		t.Errorf("bindings left the source while an unknown entry remains")
	}

	// A retry reports the same entry instead of quietly advancing.
	second, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	again := cityReport(t, second, "acme")
	if again.To != 0 || again.Blocked != "merge-fallback-state" || again.Err != "" {
		t.Errorf("second run = %+v, want the same manual blocker", again)
	}
	if len(again.Manual) == 0 || !strings.Contains(strings.Join(again.Manual, "; "), "junk") {
		t.Errorf("second manual = %v, want the same entry", again.Manual)
	}

	// Removing the entry lets the merge finish.
	if err := os.Remove(junk); err != nil {
		t.Fatalf("remove unknown entry: %v", err)
	}
	done, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("repair migrate: %v", err)
	}
	fixed := cityReport(t, done, "acme")
	if fixed.To != StateVersion || fixed.Err != "" || len(fixed.Manual) != 0 {
		t.Errorf("after repair = %+v, want the newest version", fixed)
	}
}

// TestMigrateCitiesDefaultDirMergesIntoPinnedCity proves the legacy "default"
// dir is a source for the city its records name, not a canonical dir: the
// records move into the pinned spelling, "default" is removed, and the one
// surviving marker is the pinned city's.
func TestMigrateCitiesDefaultDirMergesIntoPinnedCity(t *testing.T) {
	base := migrateBase(t)
	rec := migrateRecord("Shady_Sands")
	if err := NewFileStore(filepath.Join(base, "default", "bindings")).Write(rec.Name, rec); err != nil {
		t.Fatalf("seed default: %v", err)
	}
	canonical := cityscope.StateDir(base, "Shady_Sands")
	fake := migrateFake("Shady_Sands")

	rep, err := MigrateCities(context.Background(), func(string, string) (rex.Client, bool) { return fake, true }, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if len(rep.Cities) != 1 {
		t.Fatalf("cities = %+v, want one", rep.Cities)
	}
	got := rep.Cities[0]
	if got.City != "Shady_Sands" || got.Dir != canonical {
		t.Errorf("city = %q dir = %q, want Shady_Sands at %s", got.City, got.Dir, canonical)
	}
	if got.To != StateVersion || got.Deferred != "" || got.Err != "" {
		t.Errorf("migration did not finish: %+v", got)
	}
	if dirExists(filepath.Join(base, "default")) {
		t.Errorf("the default source dir survived the merge")
	}
	if got, _ := readCityVersion(canonical); got != StateVersion {
		t.Errorf("pinned marker = %d, want %d", got, StateVersion)
	}
	if _, ok := NewFileStore(filepath.Join(canonical, "bindings")).Load(rec.Name); !ok {
		t.Errorf("the record did not move into %s", canonical)
	}
}

// TestMigrateCitiesLeavesEmptyStrayDirsAlone proves an empty leftover dir (a
// fake test city) gets no marker and is not removed: only dirs that already
// hold state are walked.
func TestMigrateCitiesLeavesEmptyStrayDirsAlone(t *testing.T) {
	base := migrateBase(t)
	stray := filepath.Join(base, "gc-rpp-check-city-123")
	if err := os.MkdirAll(filepath.Join(stray, "bindings"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(stray, "meta"), 0o755); err != nil {
		t.Fatal(err)
	}

	rep, err := MigrateCities(context.Background(), func(string, string) (rex.Client, bool) { return nil, true }, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if len(rep.Cities) != 0 {
		t.Errorf("cities = %+v, want none", rep.Cities)
	}
	if fileExists(cityVersionPath(stray)) {
		t.Errorf("a marker was written into the empty stray dir")
	}
	if !dirExists(stray) {
		t.Errorf("the stray dir was removed")
	}
}

// TestMigrateCitiesReportsUnreadableCityDir proves a city whose bindings
// cannot be read is reported as a failed city instead of silently vanishing
// from the report. A "bindings" that is a regular file makes ReadDir fail with
// a non-absence error, the case a permission denial also hits.
func TestMigrateCitiesReportsUnreadableCityDir(t *testing.T) {
	base := migrateBase(t)
	dir := cityscope.StateDir(base, "Broken_City")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bindings"), []byte("not a dir"), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := MigrateCities(context.Background(), func(string, string) (rex.Client, bool) { return nil, true }, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if len(rep.Cities) != 1 {
		t.Fatalf("cities = %+v, want the unreadable city reported", rep.Cities)
	}
	got := rep.Cities[0]
	if got.City != "Broken_City" || got.Dir != dir {
		t.Errorf("city = %q dir = %q, want Broken_City at %s", got.City, got.Dir, dir)
	}
	if got.Err == "" {
		t.Errorf("city %+v carries no read error", got)
	}
	if !rep.Failed() {
		t.Errorf("report does not report the unreadable city as failed: %+v", rep)
	}
	if fileExists(cityVersionPath(dir)) {
		t.Errorf("a marker was written into an unreadable city dir")
	}
}

// TestMigrateCitiesMissingBindingsIsAbsent proves a city dir with no bindings
// directory at all is still treated as empty state, not as a read error: the
// os.ErrNotExist case means absence.
func TestMigrateCitiesMissingBindingsIsAbsent(t *testing.T) {
	base := migrateBase(t)
	dir := cityscope.StateDir(base, "Empty_City")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	rep, err := MigrateCities(context.Background(), func(string, string) (rex.Client, bool) { return nil, true }, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if len(rep.Cities) != 0 {
		t.Errorf("cities = %+v, want none", rep.Cities)
	}
	if rep.Failed() {
		t.Errorf("a missing bindings dir was reported as a failure: %+v", rep)
	}
}

// TestMigrateCitiesUnreadableFallbackReportsOwner proves an unreadable canonical
// dir that a fallback source resolves to is reported under the owner's city,
// not the source dir's name. Otherwise the operator sees a failure attributed
// to a city that is not the one whose state could not be read.
func TestMigrateCitiesUnreadableFallbackReportsOwner(t *testing.T) {
	base := migrateBase(t)
	// old-city's record names actual-city, so the walk resolves that owner as
	// the canonical dir.
	seedMigrateCity(t, base, "old-city", migrateRecord("actual-city"))
	ownerDir := cityscope.StateDir(base, "actual-city")
	if err := os.MkdirAll(ownerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ownerDir, "bindings"), []byte("not a dir"), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := MigrateCities(context.Background(), func(string, string) (rex.Client, bool) { return nil, true }, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if len(rep.Cities) != 1 {
		t.Fatalf("cities = %+v, want exactly the one unreadable owner", rep.Cities)
	}
	for _, got := range rep.Cities {
		if got.City != "actual-city" || got.Dir != ownerDir {
			t.Errorf("unreadable entry = %+v, want actual-city at %s", got, ownerDir)
		}
		if got.Err == "" {
			t.Errorf("unreadable entry carries no read error: %+v", got)
		}
	}
	if !rep.Failed() {
		t.Errorf("report does not report the unreadable city as failed: %+v", rep)
	}
}

// TestMigrateMergeCarriesOwnershipRecord proves the city's ownership record
// follows the state it names: the merge moves it into the destination and
// rewrites the one field the move invalidates, so the city keeps resolving its
// own Rex server after the source is gone.
func TestMigrateMergeCarriesOwnershipRecord(t *testing.T) {
	base := migrateBase(t)
	canonical := filepath.Join(base, "acme")
	const sock = "unix:///run/gc/acme/rex.sock"
	legacy := seedMigrateCity(t, base, "legacy", migrateRecord("acme"))
	writeServerRecordEndpoint(t, legacy, legacy, sock, 4321)

	p := New("acme", migrateFake("acme"), WithNamespace(NewNamespaceForDirs(canonical)))
	res, err := stepMergeFallbackState(context.Background(), p)
	if err != nil || res.Retry || len(res.Manual) != 0 {
		t.Fatalf("merge = %+v, %v; want the source merged without manual work", res, err)
	}
	if dirExists(legacy) {
		t.Errorf("fallback dir %s still exists after the merge", legacy)
	}
	rec, err := readServerRecord(canonical)
	if err != nil {
		t.Fatalf("the ownership record did not reach %s: %v", canonical, err)
	}
	if rec.StateDir != canonical || rec.Endpoint != sock || rec.PID != 4321 {
		t.Errorf("carried record = %+v, want state_dir %q endpoint %q pid 4321", rec, canonical, sock)
	}
	if addr := CityServerAddress(canonical, "acme"); !addr.Recorded || !addr.Known || addr.Endpoint != sock {
		t.Errorf("CityServerAddress = %+v, want the carried endpoint %q", addr, sock)
	}
}

// TestMigrateBlockedMergeKeepsOwnershipRecord proves a merge that stops on
// manual work still leaves the city's endpoint settled at the destination: the
// record is carried before the obstruction can block the merge, so repairing
// the source (or deleting its record, as the manual step used to invite) is not
// the step that loses the server.
func TestMigrateBlockedMergeKeepsOwnershipRecord(t *testing.T) {
	base := migrateBase(t)
	canonical := filepath.Join(base, "acme")
	const sock = "unix:///run/gc/acme/rex.sock"
	legacy := seedMigrateCity(t, base, "legacy", migrateRecord("acme"))
	writeServerRecordEndpoint(t, legacy, legacy, sock, 4321)
	junk := filepath.Join(legacy, "junk")
	if err := os.WriteFile(junk, []byte("x"), 0o644); err != nil {
		t.Fatalf("seed unknown entry: %v", err)
	}
	fake := migrateFake("acme")
	clients := func(string, string) (rex.Client, bool) { return fake, true }

	rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	cm := cityReport(t, rep, "acme")
	if cm.To != 0 || cm.Blocked != "merge-fallback-state" {
		t.Fatalf("first run = %+v, want the merge blocked on the unknown entry", cm)
	}
	if addr := CityServerAddress(canonical, "acme"); !addr.Recorded || !addr.Known || addr.Endpoint != sock {
		t.Fatalf("CityServerAddress while blocked = %+v, want the carried endpoint %q", addr, sock)
	}

	// Repair: remove the entry the step named, and the source record the old
	// manual step told the operator to move by hand. The destination keeps the
	// endpoint, so the retry finishes the merge without losing the server.
	if err := os.Remove(junk); err != nil {
		t.Fatalf("remove unknown entry: %v", err)
	}
	if err := os.Remove(filepath.Join(legacy, serverRecordFile)); err != nil {
		t.Fatalf("remove source record: %v", err)
	}
	second, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("retry migrate: %v", err)
	}
	again := cityReport(t, second, "acme")
	if again.To != StateVersion || again.Err != "" || len(again.Manual) != 0 {
		t.Fatalf("retry run = %+v, want the newest version", again)
	}
	if addr := CityServerAddress(canonical, "acme"); !addr.Recorded || !addr.Known || addr.Endpoint != sock {
		t.Errorf("CityServerAddress after the retry = %+v, want the carried endpoint %q", addr, sock)
	}
}

// TestMigrateMergeReportsUnreadableOwnershipRecord proves a record the merge
// cannot carry is a reported manual step: the source stays attributable and its
// record is left where the operator can repair it, never silently dropped.
func TestMigrateMergeReportsUnreadableOwnershipRecord(t *testing.T) {
	base := migrateBase(t)
	canonical := filepath.Join(base, "acme")
	legacy := seedMigrateCity(t, base, "legacy", migrateRecord("acme"))
	bad := filepath.Join(legacy, serverRecordFile)
	if err := os.WriteFile(bad, []byte("{not json"), 0o600); err != nil {
		t.Fatalf("write bad record: %v", err)
	}

	p := New("acme", migrateFake("acme"), WithNamespace(NewNamespaceForDirs(canonical)))
	res, err := stepMergeFallbackState(context.Background(), p)
	if err != nil || !res.Retry {
		t.Fatalf("merge = %+v, %v; want the record left as manual, retryable work", res, err)
	}
	if !strings.Contains(strings.Join(res.Manual, "; "), "ownership record") {
		t.Errorf("manual = %v, want the unreadable ownership record", res.Manual)
	}
	if _, err := os.Stat(bad); err != nil {
		t.Errorf("the unreadable source record was removed: %v", err)
	}
	if _, ok := NewFileStore(filepath.Join(legacy, "bindings")).Load(migrateRecord("acme").Name); !ok {
		t.Errorf("bindings left the source before the record was carried")
	}
	if fileExists(filepath.Join(canonical, serverRecordFile)) {
		t.Errorf("an unreadable record was carried into %s", canonical)
	}
}

// TestMigrateMergeReportsForeignDestinationOwnershipRecord proves a destination
// record that decodes but names another state dir is not a usable record to
// retire the source for. ServerAddressIn rejects such a record, so carrying the
// source's valid record away and dropping it would leave the merged city with
// no server it can resolve. The merge reports the mismatch and keeps the source
// record where the operator can repair it.
func TestMigrateMergeReportsForeignDestinationOwnershipRecord(t *testing.T) {
	base := migrateBase(t)
	canonical := filepath.Join(base, "acme")
	const sock = "unix:///run/gc/acme/rex.sock"
	legacy := seedMigrateCity(t, base, "legacy", migrateRecord("acme"))
	writeServerRecordEndpoint(t, legacy, legacy, sock, 4321)
	if err := os.MkdirAll(canonical, 0o755); err != nil {
		t.Fatalf("seed destination dir: %v", err)
	}
	// The destination record decodes, but it names the source dir, so it is not
	// this destination's server and ServerAddressIn(canonical) cannot read it.
	writeServerRecordEndpoint(t, canonical, legacy, sock, 9999)

	fake := migrateFake("acme")
	clients := func(string, string) (rex.Client, bool) { return fake, true }
	rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	got := cityReport(t, rep, "acme")
	if got.To != 0 || got.Blocked != "merge-fallback-state" {
		t.Fatalf("merge = %+v, want it blocked on the foreign destination record", got)
	}
	if !strings.Contains(strings.Join(got.Manual, "; "), "names state dir") {
		t.Errorf("manual = %v, want the foreign destination record reported", got.Manual)
	}
	if _, err := os.Stat(filepath.Join(legacy, serverRecordFile)); err != nil {
		t.Errorf("the valid source record was retired for a foreign destination record: %v", err)
	}
	if _, ok := NewFileStore(filepath.Join(legacy, "bindings")).Load(migrateRecord("acme").Name); !ok {
		t.Errorf("bindings left the source for a foreign destination record")
	}
	if keep, err := readServerRecord(canonical); err != nil || keep.StateDir != legacy || keep.PID != 9999 {
		t.Errorf("the destination record changed: %+v, %v", keep, err)
	}

	// Repairing the mismatch by hand (here: dropping the foreign destination
	// record) lets the merge carry the source record in and finish.
	if err := os.Remove(filepath.Join(canonical, serverRecordFile)); err != nil {
		t.Fatalf("remove foreign destination record: %v", err)
	}
	rep, err = MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate retry: %v", err)
	}
	got = cityReport(t, rep, "acme")
	if got.To != StateVersion || got.Err != "" || got.Blocked != "" {
		t.Fatalf("retry did not finish: %+v", got)
	}
	if dirExists(legacy) {
		t.Errorf("source dir %s survived the finished merge", legacy)
	}
	rec, err := readServerRecord(canonical)
	if err != nil || rec.StateDir != canonical || rec.PID != 4321 {
		t.Errorf("carried record = %+v, %v; want state_dir %q pid 4321", rec, err, canonical)
	}
}

// TestMigrateMergeReportsForeignSourceOwnershipRecord proves a source record
// that names another state dir is a manual step even when the destination
// already holds a usable record. The destination record is canonical for its
// own city, but the source record is the only pointer to the third dir's
// server, so retiring it silently would lose that address. The merge reports
// the mismatch, blocks, and leaves the source record and its bindings where the
// operator can resolve them.
func TestMigrateMergeReportsForeignSourceOwnershipRecord(t *testing.T) {
	base := migrateBase(t)
	canonical := filepath.Join(base, "acme")
	third := filepath.Join(base, "elsewhere")
	const sock = "unix:///run/gc/acme/rex.sock"
	legacy := seedMigrateCity(t, base, "legacy", migrateRecord("acme"))
	// The destination holds a valid record for this city, so it is a usable
	// canonical record.
	if err := os.MkdirAll(canonical, 0o755); err != nil {
		t.Fatalf("seed destination dir: %v", err)
	}
	writeServerRecordEndpoint(t, canonical, canonical, sock, 9999)
	// The source record decodes but names a third state dir, so it is not this
	// source's record: only a person can say which server it belongs to.
	writeServerRecordEndpoint(t, legacy, third, sock, 4321)

	fake := migrateFake("acme")
	clients := func(string, string) (rex.Client, bool) { return fake, true }
	rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	got := cityReport(t, rep, "acme")
	if got.To != 0 || got.Blocked != "merge-fallback-state" {
		t.Fatalf("merge = %+v, want it blocked on the foreign source record", got)
	}
	if !strings.Contains(strings.Join(got.Manual, "; "), "names state dir") {
		t.Errorf("manual = %v, want the foreign source record reported", got.Manual)
	}
	if keep, err := readServerRecord(legacy); err != nil || keep.StateDir != third || keep.PID != 4321 {
		t.Errorf("the foreign source record was dropped or rewritten: %+v, %v", keep, err)
	}
	if _, ok := NewFileStore(filepath.Join(legacy, "bindings")).Load(migrateRecord("acme").Name); !ok {
		t.Errorf("bindings left the source for a foreign source record")
	}
	if keep, err := readServerRecord(canonical); err != nil || keep.StateDir != canonical || keep.PID != 9999 {
		t.Errorf("the destination record changed: %+v, %v", keep, err)
	}

	// Repairing the mismatch by hand (here: dropping the source's foreign
	// record) lets the merge finish against the canonical destination record.
	if err := os.Remove(filepath.Join(legacy, serverRecordFile)); err != nil {
		t.Fatalf("remove foreign source record: %v", err)
	}
	rep, err = MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate retry: %v", err)
	}
	got = cityReport(t, rep, "acme")
	if got.To != StateVersion || got.Err != "" || got.Blocked != "" {
		t.Fatalf("retry did not finish: %+v", got)
	}
	if dirExists(legacy) {
		t.Errorf("source dir %s survived the finished merge", legacy)
	}
	if keep, err := readServerRecord(canonical); err != nil || keep.StateDir != canonical || keep.PID != 9999 {
		t.Errorf("destination record after the retry = %+v, %v; want it untouched", keep, err)
	}
}

// TestMigrateMergeReportsUnreadableSourceRecordWithUsableDestination proves a
// usable destination record does not excuse a source record the merge cannot
// read. The merge retires the source record once it finishes, so an unreadable
// source record would be dropped with no manual step: read and validate the
// source before the destination-success return, report it, and keep the source
// and its bindings in place for a retry.
func TestMigrateMergeReportsUnreadableSourceRecordWithUsableDestination(t *testing.T) {
	base := migrateBase(t)
	canonical := filepath.Join(base, "acme")
	const sock = "unix:///run/gc/acme/rex.sock"
	legacy := seedMigrateCity(t, base, "legacy", migrateRecord("acme"))
	if err := os.WriteFile(filepath.Join(legacy, serverRecordFile), []byte("{not json"), 0o600); err != nil {
		t.Fatalf("write bad source record: %v", err)
	}
	if err := os.MkdirAll(canonical, 0o755); err != nil {
		t.Fatalf("seed destination dir: %v", err)
	}
	writeServerRecordEndpoint(t, canonical, canonical, sock, 4321)

	fake := migrateFake("acme")
	clients := func(string, string) (rex.Client, bool) { return fake, true }
	rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	got := cityReport(t, rep, "acme")
	if got.To != 0 || got.Blocked != "merge-fallback-state" {
		t.Fatalf("merge = %+v, want it blocked on the source record", got)
	}
	if !strings.Contains(strings.Join(got.Manual, "; "), "parse ownership record") {
		t.Errorf("manual = %v, want the unreadable source record reported", got.Manual)
	}
	if _, err := os.Stat(filepath.Join(legacy, serverRecordFile)); err != nil {
		t.Errorf("the source record was retired without being read: %v", err)
	}
	if _, ok := NewFileStore(filepath.Join(legacy, "bindings")).Load(migrateRecord("acme").Name); !ok {
		t.Errorf("bindings left the source before its record was read")
	}
	if keep, err := readServerRecord(canonical); err != nil || keep.PID != 4321 {
		t.Errorf("the destination record changed: %+v, %v", keep, err)
	}
}

// TestMigrateMergeReportsDirectoryOwnershipMarker proves a source marker that
// is an entry but not a regular file is manual work, not absence. A presence
// test that treats a directory named rex-server.json as no record lets the
// merge move the bindings and leave the marker entry behind: the source then
// stops identifying the city, so CityServerAddress reads the city as having no
// owned server instead of unresolved ownership, and the live-label step probes
// the shared server.
func TestMigrateMergeReportsDirectoryOwnershipMarker(t *testing.T) {
	base := migrateBase(t)
	canonical := filepath.Join(base, "acme")
	legacy := seedMigrateCity(t, base, "legacy", migrateRecord("acme"))
	marker := filepath.Join(legacy, serverRecordFile)
	if err := os.Mkdir(marker, 0o755); err != nil {
		t.Fatalf("seed directory marker: %v", err)
	}

	p := New("acme", migrateFake("acme"), WithNamespace(NewNamespaceForDirs(canonical)))
	res, err := stepMergeFallbackState(context.Background(), p)
	if err != nil || !res.Retry {
		t.Fatalf("merge = %+v, %v; want the directory marker left as manual, retryable work", res, err)
	}
	if !strings.Contains(strings.Join(res.Manual, "; "), "not a regular file") {
		t.Errorf("manual = %v, want the non-regular ownership marker reported", res.Manual)
	}
	if info, err := os.Lstat(marker); err != nil || !info.IsDir() {
		t.Errorf("the directory marker was replaced or removed: %v, %v", info, err)
	}
	if _, ok := NewFileStore(filepath.Join(legacy, "bindings")).Load(migrateRecord("acme").Name); !ok {
		t.Errorf("bindings left the source behind a non-regular ownership marker")
	}
	if fileExists(filepath.Join(canonical, serverRecordFile)) {
		t.Errorf("a directory marker was carried into %s", canonical)
	}
	// The source still identifies the city, so its marker entry is recorded but
	// settles nothing: the address stays unknown rather than absent.
	if addr := CityServerAddress(canonical, "acme"); !addr.Recorded || addr.Known {
		t.Errorf("CityServerAddress = %+v, want recorded but unknown ownership", addr)
	}
}

// TestMigrateMergeCarriesRecordPastAbsentSourceMarker proves the fix keeps
// merges whose source carries no ownership marker at all: absence is still the
// one ErrNoServerRecord case, so the bindings move and the city finishes.
func TestMigrateMergeCarriesRecordPastAbsentSourceMarker(t *testing.T) {
	base := migrateBase(t)
	canonical := filepath.Join(base, "acme")
	legacy := seedMigrateCity(t, base, "legacy", migrateRecord("acme"))

	p := New("acme", migrateFake("acme"), WithNamespace(NewNamespaceForDirs(canonical)))
	res, err := stepMergeFallbackState(context.Background(), p)
	if err != nil || res.Retry || len(res.Manual) != 0 {
		t.Fatalf("merge = %+v, %v; want a source with no marker merged without manual work", res, err)
	}
	if dirExists(legacy) {
		t.Errorf("fallback dir %s still exists after the merge", legacy)
	}
	if _, err := readServerRecord(canonical); !errors.Is(err, ErrNoServerRecord) {
		t.Errorf("readServerRecord = %v, want the merge to invent no record", err)
	}
}

// TestMigrateMergeRejectsSymlinkedDestinationOwnershipRecord proves the merge
// does not accept a symbolic link at the destination marker path as the
// canonical ownership record. fileExists and readServerRecord both follow the
// link, so a link to the source record — or to any record that names the
// destination — passes validation. Retiring the source would then leave a
// dangling link instead of a record. The link is manual work, and the source
// record stays where the operator can reach it.
func TestMigrateMergeRejectsSymlinkedDestinationOwnershipRecord(t *testing.T) {
	const sock = "unix:///run/gc/acme/rex.sock"
	tests := []struct {
		name string
		// target returns the file the destination marker links to.
		target func(t *testing.T, base, legacy, canonical string) string
	}{
		{
			name: "link to the source record",
			target: func(t *testing.T, base, legacy, canonical string) string {
				return filepath.Join(legacy, serverRecordFile)
			},
		},
		{
			name: "link to a record naming the destination",
			target: func(t *testing.T, base, legacy, canonical string) string {
				dir := filepath.Join(base, "elsewhere")
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatalf("create elsewhere dir: %v", err)
				}
				writeServerRecordEndpoint(t, dir, canonical, sock, 4321)
				return filepath.Join(dir, serverRecordFile)
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			base := migrateBase(t)
			canonical := filepath.Join(base, "acme")
			legacy := seedMigrateCity(t, base, "legacy", migrateRecord("acme"))
			writeServerRecordEndpoint(t, legacy, legacy, sock, 4321)
			if err := os.MkdirAll(canonical, 0o755); err != nil {
				t.Fatalf("create destination dir: %v", err)
			}
			if err := os.Symlink(tc.target(t, base, legacy, canonical), filepath.Join(canonical, serverRecordFile)); err != nil {
				t.Fatalf("seed destination link: %v", err)
			}

			p := New("acme", migrateFake("acme"), WithNamespace(NewNamespaceForDirs(canonical)))
			res, err := stepMergeFallbackState(context.Background(), p)
			if err != nil || !res.Retry {
				t.Fatalf("merge = %+v, %v; want the linked destination record left as manual, retryable work", res, err)
			}
			if !strings.Contains(strings.Join(res.Manual, "; "), "symbolic link") {
				t.Errorf("manual = %v, want the symlinked destination record", res.Manual)
			}
			if info, err := os.Lstat(filepath.Join(canonical, serverRecordFile)); err != nil || info.Mode()&os.ModeSymlink == 0 {
				t.Errorf("destination record = %v, %v; want the link left for the operator", info, err)
			}
			if _, err := os.Lstat(filepath.Join(legacy, serverRecordFile)); err != nil {
				t.Errorf("the source ownership record was retired: %v", err)
			}
			if _, ok := NewFileStore(filepath.Join(legacy, "bindings")).Load(migrateRecord("acme").Name); !ok {
				t.Errorf("bindings left the source before the linked destination record was settled")
			}
		})
	}
}

// writeMigrateRexToml writes a city root holding rex.toml and returns it so
// the test can give that root to the provider (withTabRulesRoot).
func writeMigrateRexToml(t *testing.T, body string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, tabRulesFileName), []byte(body), 0o644); err != nil {
		t.Fatalf("write rex.toml: %v", err)
	}
	return root
}

// TestMigrateTaggedLabelsKeepsRuleProducedTab proves the tagged-labels
// migration leaves a tab label alone when any city rule or embedded default
// can produce it, on both the binding record and the live window, while still
// canonicalizing the record's session and pane labels (REQ-009).
func TestMigrateTaggedLabelsKeepsRuleProducedTab(t *testing.T) {
	cases := []struct {
		name string
		toml string
		tab  string
	}{
		{
			name: "city rule",
			toml: "[[tab_rule]]\nmatch.env.GC_TEMPLATE = '^crew$'\ntab = \"crew\"\n",
			tab:  "crew",
		},
		{
			name: "city catch-all",
			toml: "[[tab_rule]]\ntab = \"HQ {city}\"\n",
			tab:  "HQ acme",
		},
		{
			name: "embedded default",
			toml: "[[tab_rule]]\nmatch.env.GC_TEMPLATE = '^crew$'\ntab = \"crew\"\n",
			tab:  "[rig] acme",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := migrateBase(t)
			rec := migrateRecord("acme")
			rec.TabLabel = tc.tab
			dir := seedMigrateCity(t, base, "acme", rec)
			fake := migrateFake("acme")
			fake.Views[rec.SessionID].Windows[0].Label = tc.tab
			root := writeMigrateRexToml(t, tc.toml)

			p := New("acme", fake, WithNamespace(NewNamespaceForDirs(dir)), withTabRulesRoot(root))
			res, err := stepTaggedLabels(context.Background(), p)
			if err != nil {
				t.Fatalf("tagged labels: %v", err)
			}
			if len(res.Manual) != 0 {
				t.Errorf("manual = %v, want none", res.Manual)
			}
			if got := fake.Views[rec.SessionID].Windows[0].Label; got != tc.tab {
				t.Errorf("window label = %q, want rule-produced %q kept", got, tc.tab)
			}
			for _, call := range fake.LabelCalls {
				if call.Kind == "window" {
					t.Errorf("renamed window %s to %q, want rule-produced tab kept", call.WindowID, call.Label)
				}
			}
			got, ok := NewFileStore(filepath.Join(dir, "bindings")).Load(rec.Name)
			if !ok {
				t.Fatalf("read record: not found")
			}
			if got.TabLabel != tc.tab {
				t.Errorf("record tab = %q, want rule-produced %q kept", got.TabLabel, tc.tab)
			}
			if got.SessionLabel != "[city] acme" || got.PaneLabel != "[worker] (acme--worker)" {
				t.Errorf("record labels = %q/%q, want session and pane canonicalized", got.SessionLabel, got.PaneLabel)
			}
		})
	}
}

// TestMigrateTaggedLabelsReportsRuleProducedTabMismatch proves a record that
// needs no rewrite still reports a stored rule-produced tab that disagrees
// with the live window's rule-produced label.
func TestMigrateTaggedLabelsReportsRuleProducedTabMismatch(t *testing.T) {
	base := migrateBase(t)
	rec := migrateRecord("acme")
	rec.SessionLabel = "[city] acme"
	rec.TabLabel = "crew"
	rec.PaneLabel = "[worker] (acme--worker)"
	dir := seedMigrateCity(t, base, "acme", rec)
	fake := migrateFake("acme")
	fake.Sessions[0].Label = "[city] acme"
	fake.Views[rec.SessionID] = rex.SessionView{
		SessionID: rec.SessionID,
		Label:     "[city] acme",
		Windows: []rex.Window{{
			ID:    rec.WindowID,
			Label: "ops",
			Blocks: []rex.Block{{
				ID:    rec.BlockID,
				Label: "[worker] (acme--worker)",
			}},
		}},
	}
	root := writeMigrateRexToml(t, "[[tab_rule]]\nmatch.env.GC_TEMPLATE = '^crew$'\ntab = \"crew\"\n[[tab_rule]]\nmatch.env.GC_TEMPLATE = '^ops$'\ntab = \"ops\"\n")
	p := New("acme", fake, WithNamespace(NewNamespaceForDirs(dir)), withTabRulesRoot(root))
	res, err := stepTaggedLabels(context.Background(), p)
	if err != nil {
		t.Fatalf("tagged labels: %v", err)
	}
	if len(res.Manual) == 0 {
		t.Errorf("manual = none, want the stored/live rule-produced tab mismatch reported")
	}
	for _, call := range fake.LabelCalls {
		if call.Kind == "window" {
			t.Errorf("renamed window %s to %q, want neither label touched", call.WindowID, call.Label)
		}
	}
}

// TestMigrateTaggedLabelsConvertsPreTagLabelsNoRuleCanProduce proves the
// exemption does not stop the migration converting pre-tag labels no city rule
// or embedded default can produce (REQ-009).
func TestMigrateTaggedLabelsConvertsPreTagLabelsNoRuleCanProduce(t *testing.T) {
	cases := []struct {
		name   string
		stored string
		want   string
		town   bool
	}{
		{name: "rig prefix", stored: "Rig: acme", want: "[rig] acme"},
		{name: "bare rig", stored: "acme", want: "[rig] acme"},
		{name: "town sentinel", stored: "__town", want: "[city] Gas City", town: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := migrateBase(t)
			rec := migrateRecord("acme")
			fake := migrateFake("acme")
			if tc.town {
				rec.Name = "acme"
				rec.PaneLabel = "acme"
				fake.Views[rec.SessionID].Windows[0].Blocks[0].Label = "acme"
			}
			rec.TabLabel = tc.stored
			fake.Views[rec.SessionID].Windows[0].Label = tc.stored
			dir := seedMigrateCity(t, base, "acme", rec)
			root := writeMigrateRexToml(t, "[[tab_rule]]\nmatch.env.GC_TEMPLATE = '^crew$'\ntab = \"crew\"\n")

			p := New("acme", fake, WithNamespace(NewNamespaceForDirs(dir)), withTabRulesRoot(root))
			res, err := stepTaggedLabels(context.Background(), p)
			if err != nil {
				t.Fatalf("tagged labels: %v", err)
			}
			if len(res.Manual) != 0 {
				t.Errorf("manual = %v, want none", res.Manual)
			}
			if got := fake.Views[rec.SessionID].Windows[0].Label; got != tc.want {
				t.Errorf("window label = %q, want converted %q", got, tc.want)
			}
			got, ok := NewFileStore(filepath.Join(dir, "bindings")).Load(rec.Name)
			if !ok {
				t.Fatalf("read record: not found")
			}
			if got.TabLabel != tc.want {
				t.Errorf("record tab = %q, want converted %q", got.TabLabel, tc.want)
			}
		})
	}
}

// TestMigrateTaggedLabelsLoaderErrorFallsBackToDefaults proves a rex.toml load
// error does not stop the tagged-labels step: the step warns, uses the
// embedded defaults, and converts pre-tag labels as usual (REQ-007, REQ-009).
func TestMigrateTaggedLabelsLoaderErrorFallsBackToDefaults(t *testing.T) {
	base := migrateBase(t)
	rec := migrateRecord("acme")
	dir := seedMigrateCity(t, base, "acme", rec)
	fake := migrateFake("acme")
	root := writeMigrateRexToml(t, "[[tab_rule]]\nmatch.env.GC_INSTANCE_TOKEN = 'secret'\ntab = \"crew\"\n")

	p := New("acme", fake, WithNamespace(NewNamespaceForDirs(dir)), withTabRulesRoot(root))
	res, err := stepTaggedLabels(context.Background(), p)
	if err != nil {
		t.Fatalf("tagged labels: %v", err)
	}
	if len(res.Warnings) != 1 {
		t.Fatalf("warnings = %v, want one rex.toml loader warning", res.Warnings)
	}
	if warn := res.Warnings[0]; !strings.Contains(warn, "rex.toml") || !strings.Contains(warn, "GC_INSTANCE_TOKEN") {
		t.Errorf("warning = %q, want the rex.toml loader error included", warn)
	}
	if len(res.Manual) != 0 {
		t.Errorf("manual = %v, want none", res.Manual)
	}
	got, ok := NewFileStore(filepath.Join(dir, "bindings")).Load(rec.Name)
	if !ok {
		t.Fatalf("read record: not found")
	}
	if got.TabLabel != "[rig] acme" {
		t.Errorf("record tab = %q, want embedded-default conversion [rig] acme", got.TabLabel)
	}
	if got.SessionLabel != "[city] acme" || got.PaneLabel != "[worker] (acme--worker)" {
		t.Errorf("record labels = %q/%q, want session and pane canonicalized", got.SessionLabel, got.PaneLabel)
	}
	if got := fake.Views[rec.SessionID].Windows[0].Label; got != "[rig] acme" {
		t.Errorf("window label = %q, want embedded-default conversion [rig] acme", got)
	}
}

// TestMigrateCitiesLoadsTabRulesFromEachCityRoot proves the tagged-labels step
// reads a city's rex.toml from that city's own root, resolved per city, not
// from one process-wide city path. The two cities declare distinct catch-all
// tabs; if either city used the other city's rules its stored label would be
// rewritten to a pre-tag form instead of kept.
func TestMigrateCitiesLoadsTabRulesFromEachCityRoot(t *testing.T) {
	base := migrateBase(t)
	gcHome := t.TempDir()
	t.Setenv("GC_HOME", gcHome)

	type cityCase struct {
		city string
		tab  string
		root string
		fake *faketest.Fake
		rec  Binding
	}
	cases := []cityCase{
		{city: "acme", tab: "crew-acme"},
		{city: "beta", tab: "crew-beta"},
	}
	var registry strings.Builder
	for i := range cases {
		c := &cases[i]
		c.root = t.TempDir()
		body := fmt.Sprintf("[[tab_rule]]\ntab = %q\n", c.tab)
		if err := os.WriteFile(filepath.Join(c.root, tabRulesFileName), []byte(body), 0o644); err != nil {
			t.Fatalf("write %s rex.toml: %v", c.city, err)
		}
		fmt.Fprintf(&registry, "[[cities]]\npath = %q\nname = %q\n\n", c.root, c.city)
		c.rec = migrateRecord(c.city)
		c.rec.TabLabel = c.tab
		c.fake = migrateFake(c.city)
		c.fake.Views[c.rec.SessionID].Windows[0].Label = c.tab
		seedMigrateCity(t, base, c.city, c.rec)
	}
	if err := os.WriteFile(filepath.Join(gcHome, "cities.toml"), []byte(registry.String()), 0o644); err != nil {
		t.Fatalf("write cities.toml: %v", err)
	}

	clients := func(city, _ string) (rex.Client, bool) {
		for i := range cases {
			if cases[i].city == city {
				return cases[i].fake, true
			}
		}
		t.Fatalf("unexpected city %q", city)
		return nil, false
	}
	rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	for i := range cases {
		c := cases[i]
		cm := cityReport(t, rep, c.city)
		if cm.To != StateVersion {
			t.Errorf("%s: To = %d, want %d (manual %v, err %q)", c.city, cm.To, StateVersion, cm.Manual, cm.Err)
		}
		if len(cm.Manual) != 0 || cm.Err != "" {
			t.Errorf("%s: manual = %v, err = %q, want none", c.city, cm.Manual, cm.Err)
		}
		if got := c.fake.Views[c.rec.SessionID].Windows[0].Label; got != c.tab {
			t.Errorf("%s: window label = %q, want rule-produced %q kept", c.city, got, c.tab)
		}
		dir := filepath.Join(base, c.city)
		got, ok := NewFileStore(filepath.Join(dir, "bindings")).Load(c.rec.Name)
		if !ok {
			t.Fatalf("%s: read record: not found", c.city)
		}
		if got.TabLabel != c.tab {
			t.Errorf("%s: record tab = %q, want rule-produced %q kept", c.city, got.TabLabel, c.tab)
		}
		if got.SessionLabel != "[city] "+c.city {
			t.Errorf("%s: session label = %q, want canonical", c.city, got.SessionLabel)
		}
	}
}
