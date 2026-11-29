package provider

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/docbobo/rex-gascity/internal/rex"
	"github.com/docbobo/rex-gascity/internal/rex/faketest"
)

// pretagFixture is a city that still carries every pre-tag form: the "gc:"m
// session label, the "Rig: " tab label, an untagged pane label, and a binding
// record that stores all three.
func pretagFixture(t *testing.T) (base, canonical string) {
	t.Helper()
	base = t.TempDir()
	t.Setenv("GC_REX_STATE_DIR", base)
	t.Setenv("GC_EXEC_CITY_NAME", "acme")
	t.Setenv("GC_CITY", "legacy")
	canonical = filepath.Join(base, "acme")
	return base, canonical
}

func pretagRecord() Binding {
	return Binding{
		Name:         "acme--worker",
		SessionID:    "session:x",
		SessionLabel: "gc:acme",
		WindowID:     "window:acme",
		BlockID:      "block:1",
		TabLabel:     "Rig: acme",
		PaneLabel:    "worker (acme--worker)",
	}
}

func pretagFake() *faketest.Fake {
	f := faketest.New()
	f.Sessions = []rex.Session{{ID: "session:x", Label: "gc:acme"}}
	f.Views = map[rex.SessionID]rex.SessionView{
		"session:x": {
			SessionID: "session:x",
			Label:     "gc:acme",
			Windows: []rex.Window{{
				ID:    "window:acme",
				Label: "Rig: acme",
				Blocks: []rex.Block{{
					ID:    "block:1",
					Label: "worker (acme--worker)",
				}},
			}},
		},
	}
	return f
}

func pretagProvider(t *testing.T, fake rex.Client) (*Provider, string) {
	t.Helper()
	ns, err := NewNamespace([]string{"acme"})
	if err != nil {
		t.Fatalf("namespace: %v", err)
	}
	return New("acme", fake, WithNamespace(ns)), ns.CanonicalDir()
}

// TestPretagMigrateConvertsOnce proves the migration rewrites every pre-tag
// form once and is a no-op afterwards. It is the red test for
// PretagMigrate: without the fix the second report is not empty and the
// records still carry "gc:", "Rig: " and an untagged pane label.
func TestPretagMigrateConvertsOnce(t *testing.T) {
	_, canonical := pretagFixture(t)
	rec := pretagRecord()
	store := NewFileStore(filepath.Join(canonical, "bindings"))
	if err := store.Write(rec.Name, rec); err != nil {
		t.Fatalf("seed record: %v", err)
	}
	fake := pretagFake()
	p, _ := pretagProvider(t, fake)

	rep, err := p.PretagMigrate(context.Background(), false)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if !rep.Pending() {
		t.Fatalf("report %+v names nothing to convert", rep)
	}
	if len(rep.Sessions) != 1 || rep.Sessions[0] != "session:x" {
		t.Errorf("sessions = %v, want [session:x]", rep.Sessions)
	}
	if len(rep.Windows) != 1 || rep.Windows[0] != "window:acme" {
		t.Errorf("windows = %v, want [window:acme]", rep.Windows)
	}
	if len(rep.Blocks) != 1 || rep.Blocks[0] != "block:1" {
		t.Errorf("blocks = %v, want [block:1]", rep.Blocks)
	}
	if len(rep.Records) != 1 || rep.Records[0] != string(rec.Name) {
		t.Errorf("records = %v, want [%s]", rep.Records, rec.Name)
	}
	if len(fake.LabelCalls) != 3 {
		t.Fatalf("label calls = %+v, want a session, a window and a block rename", fake.LabelCalls)
	}
	if fake.LabelCalls[0].Label != "[city] acme" {
		t.Errorf("session label = %q, want [city] acme", fake.LabelCalls[0].Label)
	}
	if fake.LabelCalls[1].Label != "[rig] acme" {
		t.Errorf("window label = %q, want [rig] acme", fake.LabelCalls[1].Label)
	}
	if fake.LabelCalls[2].Label != "[worker] (acme--worker)" {
		t.Errorf("block label = %q, want [worker] (acme--worker)", fake.LabelCalls[2].Label)
	}

	got, ok, err := store.Read(rec.Name)
	if err != nil || !ok {
		t.Fatalf("read record: ok=%v err=%v", ok, err)
	}
	if got.SessionLabel != "[city] acme" || got.TabLabel != "[rig] acme" || got.PaneLabel != "[worker] (acme--worker)" {
		t.Errorf("record labels = %q/%q/%q, want canonical", got.SessionLabel, got.TabLabel, got.PaneLabel)
	}

	second, err := p.PretagMigrate(context.Background(), false)
	if err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if second.Pending() {
		t.Errorf("second report %+v still names work; the migration is not idempotent", second)
	}
	if len(fake.LabelCalls) != 3 {
		t.Errorf("second run made %d extra label calls", len(fake.LabelCalls)-3)
	}
}

// TestPretagMigrateCheckChangesNothing proves the doctor check's dry run only
// reports: no label call, no record rewrite.
func TestPretagMigrateCheckChangesNothing(t *testing.T) {
	_, canonical := pretagFixture(t)
	rec := pretagRecord()
	store := NewFileStore(filepath.Join(canonical, "bindings"))
	if err := store.Write(rec.Name, rec); err != nil {
		t.Fatalf("seed record: %v", err)
	}
	fake := pretagFake()
	p, _ := pretagProvider(t, fake)

	rep, err := p.PretagMigrate(context.Background(), true)
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if rep.Mode != "check" || !rep.Pending() {
		t.Errorf("report = %+v, want a pending check report", rep)
	}
	if len(fake.LabelCalls) != 0 {
		t.Errorf("check made label calls: %+v", fake.LabelCalls)
	}
	got, _, _ := store.Read(rec.Name)
	if got.SessionLabel != "gc:acme" {
		t.Errorf("check rewrote the record: %q", got.SessionLabel)
	}
}

// TestPretagMigrateRexUnavailableLeavesRecords proves the all-or-nothing rule:
// with no Rex server the live labels cannot be read or renamed, so the record
// stays as it was and the report names the manual step.
func TestPretagMigrateRexUnavailableLeavesRecords(t *testing.T) {
	_, canonical := pretagFixture(t)
	rec := pretagRecord()
	store := NewFileStore(filepath.Join(canonical, "bindings"))
	if err := store.Write(rec.Name, rec); err != nil {
		t.Fatalf("seed record: %v", err)
	}
	fake := pretagFake()
	fake.ListSessionsErr = rex.ErrUnavailable
	p, _ := pretagProvider(t, fake)

	rep, err := p.PretagMigrate(context.Background(), false)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if rep.Rex != "unavailable" {
		t.Errorf("rex = %q, want unavailable", rep.Rex)
	}
	if len(rep.Records) != 1 {
		t.Errorf("records = %v, want the pending record", rep.Records)
	}
	if len(rep.Manual) == 0 {
		t.Error("report names no manual step")
	}
	if len(fake.LabelCalls) != 0 {
		t.Errorf("renamed a label with no live view: %+v", fake.LabelCalls)
	}
	got, _, _ := store.Read(rec.Name)
	if got.SessionLabel != "gc:acme" {
		t.Errorf("rewrote a record without renaming its live labels: %q", got.SessionLabel)
	}
}

// TestPretagMigrateMergesFallbackStateDir proves the fallback spelling of the
// city dir is merged into the pinned dir once and removed, so a second run has
// nothing to do.
func TestPretagMigrateMergesFallbackStateDir(t *testing.T) {
	base, canonical := pretagFixture(t)
	legacy := filepath.Join(base, "legacy")
	rec := pretagRecord()
	if err := NewFileStore(filepath.Join(legacy, "bindings")).Write(rec.Name, rec); err != nil {
		t.Fatalf("seed fallback record: %v", err)
	}
	fake := pretagFake()
	fake.ListSessionsErr = rex.ErrUnavailable
	p, _ := pretagProvider(t, fake)

	rep, err := p.PretagMigrate(context.Background(), false)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if len(rep.Dirs) != 1 || rep.Dirs[0] != legacy {
		t.Fatalf("dirs = %v, want [%s]", rep.Dirs, legacy)
	}
	if dirExists(legacy) {
		t.Errorf("fallback dir %s still exists", legacy)
	}
	if _, ok, err := NewFileStore(filepath.Join(canonical, "bindings")).Read(rec.Name); !ok || err != nil {
		t.Errorf("record did not move into %s (ok=%v err=%v)", canonical, ok, err)
	}

	second, err := p.PretagMigrate(context.Background(), false)
	if err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if len(second.Dirs) != 0 {
		t.Errorf("second run still reports dirs: %v", second.Dirs)
	}
}

func TestPretagTabLabel(t *testing.T) {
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
		{"mayor", "__town", "acme", "[city] acme"},
		{"mayor", "", "", "[city] Gas City"},
	}
	for _, tc := range cases {
		if got := pretagTabLabel(tc.name, tc.stored, tc.town); got != tc.want {
			t.Errorf("pretagTabLabel(%q, %q, %q) = %q, want %q", tc.name, tc.stored, tc.town, got, tc.want)
		}
	}
}

func TestPretagPaneLabel(t *testing.T) {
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

// TestPretagMigrateReportsStaleRecord proves a record whose live window is
// gone is reported, not silently rewritten, so the operator gets a precise
// manual step.
func TestPretagMigrateReportsStaleRecord(t *testing.T) {
	_, canonical := pretagFixture(t)
	rec := pretagRecord()
	rec.WindowID = "window:gone"
	if err := NewFileStore(filepath.Join(canonical, "bindings")).Write(rec.Name, rec); err != nil {
		t.Fatalf("seed record: %v", err)
	}
	fake := pretagFake()
	p, _ := pretagProvider(t, fake)

	rep, err := p.PretagMigrate(context.Background(), true)
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if len(rep.Records) != 1 {
		t.Errorf("records = %v, want the stale record reported", rep.Records)
	}
	if len(rep.Manual) != 1 {
		t.Errorf("manual = %v, want one precise step", rep.Manual)
	}
	if len(fake.LabelCalls) != 0 {
		t.Errorf("dry run made label calls: %+v", fake.LabelCalls)
	}
}
