package provider

import (
	"context"
	"slices"
	"testing"

	"github.com/docbobo/rex-gascity/internal/rex"
	"github.com/docbobo/rex-gascity/internal/rex/faketest"
)

// TestStartDoesNotComputeLegacyTabs pins that a start joins only the canonical
// tab. A window carrying the pre-tag "Rig: <rig>" label is a different tab, so
// a fresh start opens "[rig] <rig>" instead of splitting the old window.
func TestStartDoesNotComputeLegacyTabs(t *testing.T) {
	pinCity(t, "")
	fake := faketest.New()
	fake.Sessions = []rex.Session{{ID: "session:acme", Label: "[city] acme"}}
	fake.View = rex.SessionView{Label: "[city] acme", Windows: []rex.Window{{
		ID:     "window:old",
		Label:  "Rig: rex-gascity",
		Blocks: []rex.Block{{ID: "block:old", Label: "rex-gascity--lead"}},
	}}}
	p := New("acme", fake)

	if err := p.Start(context.Background(), "rex-gascity--mayor", Config{Argv: []string{"pi"}}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if len(fake.CreatedSplits) != 0 {
		t.Fatalf("start split the pre-tag window: %+v", fake.CreatedSplits)
	}
	if len(fake.CreatedWindows) != 1 {
		t.Fatalf("created windows = %d, want 1", len(fake.CreatedWindows))
	}
	if got := fake.CreatedWindows[0].Label; got != "[rig] rex-gascity" {
		t.Errorf("tab label = %q, want %q", got, "[rig] rex-gascity")
	}
}

// TestResolveLabelsOmitsLegacyTabs pins the candidate set to record and
// canonical derived labels: neither a start env nor a recordless scan adds the
// pre-tag town, bare-rig or "Rig: <rig>" labels.
func TestResolveLabelsOmitsLegacyTabs(t *testing.T) {
	b, _, _ := newTestBinder(t)

	start := b.resolveLabels("rex-gascity--mayor", scanPolicy{startEnv: map[string]string{"GC_RIG": "rex-gascity"}})
	if want := []string{"[rig] rex-gascity"}; !slices.Equal(start.tabs, want) {
		t.Errorf("start env tabs = %v, want %v", start.tabs, want)
	}

	recordless := b.resolveLabels("mayor", scanPolicy{})
	if want := []string{"[city] Acme"}; !slices.Equal(recordless.tabs, want) {
		t.Errorf("recordless town tabs = %v, want %v", recordless.tabs, want)
	}

	rig := b.resolveLabels("rex-gascity--mayor", scanPolicy{})
	if want := []string{"[rig] rex-gascity"}; !slices.Equal(rig.tabs, want) {
		t.Errorf("recordless rig tabs = %v, want %v", rig.tabs, want)
	}
}

// TestAcceptsTabLabelRejectsLegacyTab pins that only the canonical tab label
// settles a binding: the pre-tag spellings are different tabs.
func TestAcceptsTabLabelRejectsLegacyTab(t *testing.T) {
	bd := Binding{Name: "rex-gascity--mayor"}
	for _, label := range []string{"Rig: rex-gascity", "__town", "rex-gascity"} {
		if bd.acceptsTabLabel(label, "") {
			t.Errorf("acceptsTabLabel(%q) = true, want false", label)
		}
	}
	if !bd.acceptsTabLabel("[rig] rex-gascity", "") {
		t.Error("acceptsTabLabel([rig] rex-gascity) = false, want true")
	}
}

// TestResolveLabelsRejectsUntaggedPane pins that a start derives only the
// tagged pane label: the pre-tag "<agent> (<session>)" form is not a candidate.
func TestResolveLabelsRejectsUntaggedPane(t *testing.T) {
	b, _, _ := newTestBinder(t)
	env := map[string]string{
		"GC_RIG":          "Indigo",
		"GC_ALIAS":        "worker",
		"GC_SESSION_NAME": "Indigo--worker",
		"GC_SESSION_ID":   "mc-1",
	}
	lbl := b.resolveLabels("Indigo--worker", scanPolicy{startEnv: env})
	if want := "[worker] (Indigo--worker) #mc-1"; lbl.pane != want {
		t.Errorf("pane label = %q, want %q", lbl.pane, want)
	}
	if identityMatch("Indigo--worker", "worker (Indigo--worker)") {
		t.Error("untagged pane label still names the session")
	}
	if !identityMatch("Indigo--worker", "[worker] (Indigo--worker)") {
		t.Error("tagged long pane label does not name the session")
	}
}

// TestBindingRejectsLegacyPaneLabel pins the scan: a pane labelled
// "mayor (Indigo)" with no [agent] tag is not the Indigo seat, while the
// tagged form is.
func TestBindingRejectsLegacyPaneLabel(t *testing.T) {
	preTag, _, _ := newTestBinder(t, rex.Window{
		ID: "window:Indigo", Label: "[rig] Indigo",
		Blocks: []rex.Block{{ID: "block:old", Label: "mayor (Indigo)"}},
	})
	if got, ok, err := preTag.Resolve(context.Background(), ResolveRequest{Name: "Indigo", Mode: ResolveFresh}); err != nil || ok {
		t.Fatalf("Resolve = %+v, %v, %v; want the untagged pane rejected", got, ok, err)
	}

	tagged, _, _ := newTestBinder(t, rex.Window{
		ID: "window:Indigo", Label: "[rig] Indigo",
		Blocks: []rex.Block{{ID: "block:agent", Label: "[mayor] (Indigo)"}},
	})
	got, ok, err := tagged.Resolve(context.Background(), ResolveRequest{Name: "Indigo", Mode: ResolveFresh})
	if err != nil || !ok || got.BlockID != "block:agent" {
		t.Fatalf("Resolve = %+v, %v, %v; want the tagged pane found", got, ok, err)
	}
}

// TestStaleLegacyRecordDoesNotMatchCurrentTab pins the record path: a binding
// storing the pre-tag session or tab label is not revived against the live
// window. Resolution either drops it or rebuilds a current-format binding, and
// never returns the pre-tag record.
func TestStaleLegacyRecordDoesNotMatchCurrentTab(t *testing.T) {
	b, store, _ := newTestBinder(t, rex.Window{
		ID: "window:Indigo", Label: "[rig] Indigo",
		Blocks: []rex.Block{{ID: "block:dog-1", Label: "dog-1"}},
	})
	store.Save(Binding{
		Name: "Indigo--dog-1", SessionID: "session:acme", SessionLabel: "gc:acme",
		WindowID: "window:Indigo", BlockID: "block:dog-1",
		TabLabel: "Rig: Indigo", PaneLabel: "dog-1",
	})

	got, ok, err := b.Resolve(context.Background(), ResolveRequest{Name: "Indigo--dog-1", Mode: ResolveFresh})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !ok {
		return
	}
	if got.SessionLabel != testLabel || got.TabLabel != "[rig] Indigo" {
		t.Fatalf("resolved the pre-tag record: %+v", got)
	}
}
