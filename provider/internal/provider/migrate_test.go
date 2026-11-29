package provider

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	t.Setenv("GC_REX_CITY", "")
	t.Setenv("GC_CITY", "")
	t.Setenv("GC_CITY_PATH", "")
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

	clients := func(city string) rex.Client {
		if city == "beta" {
			return betaFake
		}
		return alphaFake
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

	rep, err := MigrateCities(context.Background(), func(city string) rex.Client {
		if city == "beta" {
			return betaFake
		}
		return alphaFake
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

// TestMigrateCitiesDryRunWritesNothing proves a dry run names each city's
// version and planned steps without touching a marker, a record or a live
// label.
func TestMigrateCitiesDryRunWritesNothing(t *testing.T) {
	base := migrateBase(t)
	alphaDir := seedMigrateCity(t, base, "alpha", migrateRecord("alpha"))
	fake := migrateFake("alpha")

	rep, err := MigrateCities(context.Background(), func(string) rex.Client { return fake }, MigrateOptions{DryRun: true})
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
	if err != nil {
		t.Fatalf("merge: %v", err)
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

func TestMigrateTabLabel(t *testing.T) {
	cases := []struct {
		name   SessionName
		stored string
		town   string
		want   string
	}{
		{"acme--worker", "", "acme", "[rig] acme"},
		{"acme--worker", "[rig] acme", "acme", "[rig] acme"},
		{"acme--worker", "Rig: acme", "acme", "[rig] acme"},
		{"acme--worker", "acme", "acme", "[rig] acme"},
		{"mayor", "acme", "acme", "[city] acme"},
		{"mayor", "Shady_Sands", "default", "[city] Shady_Sands"},
		{"mayor", "__town", "acme", "[city] acme"},
		{"mayor", "", "", "[city] Gas City"},
	}
	for _, tc := range cases {
		if got := pretagTabLabel(tc.name, tc.stored, tc.town); got != tc.want {
			t.Errorf("pretagTabLabel(%q, %q, %q) = %q, want %q", tc.name, tc.stored, tc.town, got, tc.want)
		}
	}
}

func TestMigratePaneLabel(t *testing.T) {
	cases := []struct {
		stored string
		want   string
	}{
		{"worker (acme--worker)", "[worker] (acme--worker)"},
		{"worker (#mc-wisp-kvqib) #01a1", "[worker] (#mc-wisp-kvqib) #01a1"},
		{"[worker] (acme--worker)", ""},
		{"worker", ""},
		{"", ""},
	}
	for _, tc := range cases {
		got, ok := pretagPaneLabel(tc.stored)
		if got != tc.want || ok != (tc.want != "") {
			t.Errorf("pretagPaneLabel(%q) = %q,%v, want %q", tc.stored, got, ok, tc.want)
		}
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
	canonical := filepath.Join(base, safeName("Shady_Sands"))
	fake := migrateFake("Shady_Sands")

	rep, err := MigrateCities(context.Background(), func(string) rex.Client { return fake }, MigrateOptions{})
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

	rep, err := MigrateCities(context.Background(), func(string) rex.Client { return nil }, MigrateOptions{})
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

// TestMigrateCitiesManualStepDoesNotAdvanceMarker proves a step that leaves
// work to the operator stops the city before its marker. A label-step collision
// (another session already holds the canonical label) must keep the city at the
// previous version, so the next doctor run retries the step instead of
// reporting a clean city whose old label still collides. It also proves the
// city stays pending on a second run.
func TestMigrateCitiesManualStepDoesNotAdvanceMarker(t *testing.T) {
	base := migrateBase(t)
	alphaDir := seedMigrateCity(t, base, "alpha", migrateRecord("alpha"))
	fake := migrateFake("alpha")
	fake.Sessions = append(fake.Sessions, rex.Session{
		ID:    rex.SessionID("session:dup"),
		Label: "[city] alpha",
	})

	clients := func(string) rex.Client { return fake }
	rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	alpha := cityReport(t, rep, "alpha")
	if alpha.To != 1 {
		t.Errorf("alpha marker advanced to %d, want it to stay at 1 (before tagged-labels)", alpha.To)
	}
	if alpha.Blocked != "tagged-labels" {
		t.Errorf("alpha blocked = %q, want tagged-labels", alpha.Blocked)
	}
	if len(alpha.Manual) != 1 || !strings.Contains(alpha.Manual[0], "session:dup") {
		t.Errorf("alpha manual = %v, want the collision named", alpha.Manual)
	}
	if len(alpha.Steps) != 1 || alpha.Steps[0].Name != "merge-fallback-state" {
		t.Errorf("alpha steps = %+v, want only the applied merge step", alpha.Steps)
	}
	if got, _ := readCityVersion(alphaDir); got != 1 {
		t.Errorf("alpha marker on disk = %d, want 1", got)
	}
	if got, _ := NewFileStore(filepath.Join(alphaDir, "bindings")).Load(migrateRecord("alpha").Name); got.SessionLabel != "gc:alpha" {
		t.Errorf("alpha record was rewritten despite the collision: %q", got.SessionLabel)
	}
	if !rep.Pending() || !rep.Behind() {
		t.Errorf("report should stay pending and behind: %+v", rep)
	}

	// A second run must retry the blocked step, not skip it with a clean report.
	second, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	again := cityReport(t, second, "alpha")
	if again.From != 1 || again.To != 1 || again.Blocked != "tagged-labels" {
		t.Errorf("second run = %+v, want it blocked at 1 again", again)
	}
}

// TestMigrateCityManualMergeStopsBeforeMarker proves a merge step that reports
// manual work (both dirs carry a version) leaves the city at version 0 with no
// marker written, so the next run retries the merge.
func TestMigrateCityManualMergeStopsBeforeMarker(t *testing.T) {
	base := migrateBase(t)
	canonical := seedMigrateCity(t, base, "acme", migrateRecord("acme"))
	legacy := seedMigrateCity(t, base, "legacy", migrateRecord("acme"))
	if err := writeCityVersion(canonical, 0); err != nil {
		t.Fatalf("mark canonical: %v", err)
	}
	if err := writeCityVersion(legacy, 1); err != nil {
		t.Fatalf("mark legacy: %v", err)
	}

	cm, err := migrateCity(context.Background(), func(string) rex.Client { return migrateFake("acme") },
		canonical, MigrateOptions{To: StateVersion})
	if err != nil {
		t.Fatalf("migrate city: %v", err)
	}
	if cm.To != 0 {
		t.Errorf("city marker = %d, want 0 (before merge-fallback-state)", cm.To)
	}
	if cm.Blocked != "merge-fallback-state" {
		t.Errorf("blocked = %q, want merge-fallback-state", cm.Blocked)
	}
	if len(cm.Manual) == 0 {
		t.Errorf("city manual is empty, want the two-marker report")
	}
	if got, _ := readCityVersion(canonical); got != 0 {
		t.Errorf("marker on disk = %d, want 0", got)
	}
	if _, ok := NewFileStore(filepath.Join(legacy, "bindings")).Load(migrateRecord("acme").Name); !ok {
		t.Errorf("legacy record left its source dir despite the manual report")
	}
}

// TestMigrateMergeConflictKeepsFallbackVisible proves a merge that finds a
// colliding file changes nothing, so the fallback still names the city and a
// later run reports the same manual step. A half-merged source (its binding
// records moved, the conflict left behind) is no longer identified by
// stateDirCityNames, so the next run would advance the marker and leave the
// conflict unreported.
func TestMigrateMergeConflictKeepsFallbackVisible(t *testing.T) {
	base := migrateBase(t)
	canonical := filepath.Join(base, "acme")
	legacy := seedMigrateCity(t, base, "legacy", migrateRecord("acme"))
	for dir, body := range map[string]string{
		filepath.Join(canonical, "activity"): "canonical\n",
		filepath.Join(legacy, "activity"):    "fallback\n",
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", dir, err)
		}
	}

	run := func() CityMigration {
		t.Helper()
		cm, err := migrateCity(context.Background(), func(string) rex.Client { return migrateFake("acme") },
			canonical, MigrateOptions{To: StateVersion})
		if err != nil {
			t.Fatalf("migrate city: %v", err)
		}
		return cm
	}

	first := run()
	if first.To != 0 || first.Blocked != "merge-fallback-state" {
		t.Fatalf("first run = %+v, want it blocked before the merge marker", first)
	}
	if names, err := stateDirCityNames(legacy); err != nil || !names["acme"] {
		t.Fatalf("fallback names = %v, err %v; want the source still identified as acme", names, err)
	}
	// The conflict survives the blocked run intact: neither copy moves.
	for dir, want := range map[string]string{canonical: "canonical\n", legacy: "fallback\n"} {
		got, err := os.ReadFile(filepath.Join(dir, "activity", "events.jsonl"))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q, err %v; want %q", filepath.Join(dir, "activity", "events.jsonl"), got, err, want)
		}
	}

	second := run()
	if second.From != 0 || second.To != 0 || second.Blocked != "merge-fallback-state" {
		t.Errorf("second run = %+v, want it blocked before the merge marker again", second)
	}
	if len(second.Manual) == 0 || !strings.Contains(second.Manual[0], "exists in both") {
		t.Errorf("second run manual = %v, want the same conflict reported", second.Manual)
	}
	if got, err := readCityVersion(canonical); err != nil || got != 0 {
		t.Errorf("marker = %d, err %v; want 0 (not advanced)", got, err)
	}
}

// canonicalRecord is migrateRecord rewritten into the tagged grammar, so
// pretagRecordNeeds reports nothing to convert for it.
func canonicalRecord(t *testing.T, city string) Binding {
	t.Helper()
	_, tab, pane, _ := New(city, migrateFake(city)).pretagRecordNeeds(migrateRecord(city))
	rec := migrateRecord(city)
	rec.SessionLabel = rexSessionLabel(city)
	rec.TabLabel = tab
	rec.PaneLabel = pane
	return rec
}

// TestMigrateCitiesStaleCanonicalRecordAdvances proves a record that already
// carries the tagged labels is not manual work merely because Rex no longer has
// its session. There is nothing to convert, so the city must reach the newest
// version instead of being held before the label step on every run.
func TestMigrateCitiesStaleCanonicalRecordAdvances(t *testing.T) {
	base := migrateBase(t)
	alphaDir := seedMigrateCity(t, base, "alpha", canonicalRecord(t, "alpha"))
	if err := writeCityVersion(alphaDir, 1); err != nil {
		t.Fatalf("mark alpha: %v", err)
	}

	// Rex no longer has the session the record names.
	gone := faketest.New()
	gone.NotFoundSessions = map[rex.SessionID]bool{rex.SessionID("session:alpha"): true}
	clients := func(string) rex.Client { return gone }
	rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	alpha := cityReport(t, rep, "alpha")
	if alpha.To != StateVersion {
		t.Errorf("alpha stopped at %d (blocked %q), want %d: an already-tagged record is not manual work",
			alpha.To, alpha.Blocked, StateVersion)
	}
	if alpha.Blocked != "" || len(alpha.Manual) != 0 {
		t.Errorf("alpha = %+v, want no manual work for an already-tagged record", alpha)
	}
	if got, err := readCityVersion(alphaDir); err != nil || got != StateVersion {
		t.Errorf("alpha marker on disk = %d, err %v; want %d", got, err, StateVersion)
	}
}

// TestMigrateCitiesStalePreTagRecordBlocks proves the manual barrier still
// holds for a stale record that does need conversion: the city stays before the
// label step and the operator sees the stale session.
func TestMigrateCitiesStalePreTagRecordBlocks(t *testing.T) {
	base := migrateBase(t)
	alphaDir := seedMigrateCity(t, base, "alpha", migrateRecord("alpha"))
	if err := writeCityVersion(alphaDir, 1); err != nil {
		t.Fatalf("mark alpha: %v", err)
	}

	gone := faketest.New()
	gone.NotFoundSessions = map[rex.SessionID]bool{rex.SessionID("session:alpha"): true}
	clients := func(string) rex.Client { return gone }
	rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	alpha := cityReport(t, rep, "alpha")
	if alpha.To != 1 || alpha.Blocked != "tagged-labels" {
		t.Fatalf("alpha = %+v, want it blocked before tagged-labels", alpha)
	}
	if len(alpha.Manual) == 0 || !strings.Contains(alpha.Manual[0], "stale") {
		t.Errorf("alpha manual = %v, want the stale session named", alpha.Manual)
	}
	if got, err := readCityVersion(alphaDir); err != nil || got != 1 {
		t.Errorf("alpha marker on disk = %d, err %v; want 1 (not advanced)", got, err)
	}
}
