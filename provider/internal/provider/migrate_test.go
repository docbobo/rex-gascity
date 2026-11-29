package provider

import (
	"context"
	"errors"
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
	clients := func(string) rex.Client { return fake }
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
	clients := func(string) rex.Client { return fake }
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
	clients := func(string) rex.Client { return fake }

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
	if len(alpha.Steps) != 1 || alpha.Steps[0].Name != "merge-fallback-state" {
		t.Errorf("steps = %+v, want only the applied merge step", alpha.Steps)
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

	rep, err := MigrateCities(context.Background(), func(string) rex.Client { return fake }, MigrateOptions{})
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

	rep, err := MigrateCities(context.Background(), func(string) rex.Client { return fake }, MigrateOptions{})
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
	clients := func(string) rex.Client { return fake }

	rep, err := MigrateCities(context.Background(), clients, MigrateOptions{})
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	alpha := cityReport(t, rep, "acme")
	if alpha.To != 0 || !strings.Contains(alpha.Err, "junk") {
		t.Fatalf("first run = %+v, want the merge refused with the unknown entry", alpha)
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
	if again.To != 0 || !strings.Contains(again.Err, "junk") {
		t.Errorf("second run = %+v, want the same refusal", again)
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
