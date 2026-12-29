package provider

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/docbobo/rex-gascity/internal/rex"
	"github.com/docbobo/rex-gascity/internal/rex/faketest"
)

// TestStartTabRuleStoresBinding proves a city rule chooses a new start's tab,
// the binding stores that label, and a later op uses the stored tab after the
// rule file changes.
func TestStartTabRuleStoresBinding(t *testing.T) {
	clearCityPin(t)
	ctx := context.Background()
	city := writeCityTabRules(t, "[[tab_rule]]\nmatch.env.GC_TEMPLATE = '/crew$'\ntab = 'crew'\n")
	fake := faketest.New()
	p := New("acme", fake)
	const name = "my-project--crew-1"
	env := map[string]string{
		"GC_RIG":       "my-project",
		"GC_TEMPLATE":  "my-project/crew",
		"GC_CITY_PATH": city,
	}

	if err := p.StartNew(ctx, name, Config{Argv: []string{"pi"}, Env: env}); err != nil {
		t.Fatalf("StartNew: %v", err)
	}
	if len(fake.CreatedWindows) != 1 {
		t.Fatalf("created windows = %d, want 1", len(fake.CreatedWindows))
	}
	if got := fake.CreatedWindows[0].Label; got != "crew" {
		t.Errorf("created tab = %q, want %q", got, "crew")
	}
	b, ok := mustBinding(t)(p.Binding(name))
	if !ok {
		t.Fatalf("Binding(%q) = false after start", name)
	}
	if b.TabLabel != "crew" {
		t.Errorf("binding TabLabel = %q, want %q", b.TabLabel, "crew")
	}

	// A later op must use the stored tab, not re-read the edited rules.
	if err := os.WriteFile(filepath.Join(city, tabRulesFileName), []byte("[[tab_rule]]\nmatch.name = '.*'\ntab = 'moved'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := p.Stop(ctx, name); err != nil {
		t.Fatalf("Stop after rule edit: %v", err)
	}
	if len(fake.ClosedBlocks) != 1 {
		t.Errorf("closed blocks = %v, want the pane in the stored crew tab closed", fake.ClosedBlocks)
	}
}

// TestStartBadTabRulesFallsBack proves a bad rex.toml is ignored as a whole:
// the start uses the embedded defaults and writes one warning line through
// WithWarnings, while a missing file writes nothing.
func TestStartBadTabRulesFallsBack(t *testing.T) {
	clearCityPin(t)
	ctx := context.Background()

	t.Run("bad file warns once and uses defaults", func(t *testing.T) {
		city := writeCityTabRules(t, "bogus = 1\n")
		fake := faketest.New()
		var warnings bytes.Buffer
		p := New("acme", fake, WithWarnings(&warnings))
		const name = "my-project--crew-1"
		env := map[string]string{
			"GC_RIG":       "my-project",
			"GC_TEMPLATE":  "my-project/crew",
			"GC_CITY_PATH": city,
		}
		if err := p.StartNew(ctx, name, Config{Argv: []string{"pi"}, Env: env}); err != nil {
			t.Fatalf("StartNew: %v", err)
		}
		if len(fake.CreatedWindows) != 1 {
			t.Fatalf("created windows = %d, want 1", len(fake.CreatedWindows))
		}
		if got := fake.CreatedWindows[0].Label; got != "[rig] my-project" {
			t.Errorf("created tab = %q, want default %q", got, "[rig] my-project")
		}
		b, ok := mustBinding(t)(p.Binding(name))
		if !ok || b.TabLabel != "[rig] my-project" {
			t.Errorf("binding = %+v, %v; want default TabLabel %q", b, ok, "[rig] my-project")
		}
		got := warnings.String()
		if n := strings.Count(got, "rex.toml:"); n != 1 {
			t.Errorf("warnings = %q, want one rex.toml warning line", got)
		}
		want := fmt.Sprintf("start %s: rex.toml: unknown key %q; using embedded tab rules", name, "bogus")
		if !strings.Contains(got, want) {
			t.Errorf("warnings = %q, want %q", got, want)
		}
	})

	t.Run("missing file writes nothing", func(t *testing.T) {
		fake := faketest.New()
		var warnings bytes.Buffer
		p := New("acme", fake, WithWarnings(&warnings))
		env := map[string]string{
			"GC_RIG":       "my-project",
			"GC_CITY_PATH": t.TempDir(),
		}
		if err := p.StartNew(ctx, "my-project--dog-1", Config{Argv: []string{"pi"}, Env: env}); err != nil {
			t.Fatalf("StartNew: %v", err)
		}
		if warnings.Len() != 0 {
			t.Errorf("warnings = %q, want none for a missing rex.toml", warnings.String())
		}
	})
}

// TestStartFindsPaneInEarlierRuleTab proves a start with no stored binding
// searches every tab for the pane identity, reuses the pane an earlier rule
// put in another tab, and adopts that window's label as the stored tab.
func TestStartFindsPaneInEarlierRuleTab(t *testing.T) {
	clearCityPin(t)
	ctx := context.Background()
	city := writeCityTabRules(t, "[[tab_rule]]\nmatch.env.GC_TEMPLATE = '/crew$'\ntab = 'old-tab'\n")
	fake := faketest.New()
	store := NewMemoryStore()
	p := New("acme", fake, WithBindingStore(store))
	const name = "my-project--crew-1"
	env := map[string]string{
		"GC_RIG":          "my-project",
		"GC_TEMPLATE":     "my-project/crew",
		"GC_SESSION_NAME": name,
		"GC_ALIAS":        "my-project/crew",
		"GC_CITY_PATH":    city,
	}

	if err := p.StartNew(ctx, name, Config{Argv: []string{"pi"}, Env: env}); err != nil {
		t.Fatalf("first StartNew: %v", err)
	}
	first, ok := mustBinding(t)(p.Binding(name))
	if !ok {
		t.Fatalf("Binding(%q) = false after first start", name)
	}
	if first.TabLabel != "old-tab" {
		t.Fatalf("first binding TabLabel = %q, want %q", first.TabLabel, "old-tab")
	}
	if err := store.Drop(SessionName(name)); err != nil {
		t.Fatalf("Drop binding: %v", err)
	}
	if err := os.WriteFile(filepath.Join(city, tabRulesFileName), []byte("[[tab_rule]]\nmatch.env.GC_TEMPLATE = '/crew$'\ntab = 'new-tab'\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// StartNew's liveness gate scans without a start env, so drive the start
	// step directly as it runs after that gate, with no binding in the store.
	lockCtx := withLockOperation(ctx)
	if err := p.withNameLock(lockCtx, SessionName(name), func() error {
		_, err := p.start(lockCtx, name, Config{Argv: []string{"pi"}, Env: env}, weldedStart, nil)
		return err
	}); err != nil {
		t.Fatalf("start with no binding: %v", err)
	}
	if len(fake.CreatedWindows) != 1 || len(fake.CreatedSplits) != 0 {
		t.Errorf("launches = %d windows, %d splits; want the existing pane reused", len(fake.CreatedWindows), len(fake.CreatedSplits))
	}
	got, ok := mustBinding(t)(p.Binding(name))
	if !ok {
		t.Fatalf("Binding(%q) = false after reuse", name)
	}
	if got.BlockID != first.BlockID {
		t.Errorf("binding BlockID = %q, want %q", got.BlockID, first.BlockID)
	}
	if got.TabLabel != "old-tab" {
		t.Errorf("binding TabLabel = %q, want adopted window label %q", got.TabLabel, "old-tab")
	}
}

// TestStartTownCatchAllPlacedFirst proves a city catch-all renames the town
// tab and still gets first placement when created.
func TestStartTownCatchAllPlacedFirst(t *testing.T) {
	clearCityPin(t)
	ctx := context.Background()
	city := writeCityTabRules(t, "[[tab_rule]]\ntab = '[city] HQ'\n")
	fake := faketest.New()
	fake.Sessions = []rex.Session{{ID: "session:[city] acme", Label: "[city] acme"}}
	fake.View.Label = "[city] acme"
	fake.View.Windows = []rex.Window{{
		ID:     "window:[rig] rig-a",
		Label:  "[rig] rig-a",
		Blocks: []rex.Block{{ID: "block:polecat", Label: "polecat"}},
	}}
	p := New("acme", fake)

	if err := p.StartNew(ctx, "mayor", Config{Argv: []string{"pi"}, Env: map[string]string{"GC_CITY_PATH": city}}); err != nil {
		t.Fatalf("StartNew town: %v", err)
	}
	if got, want := tabOrder(fake), []string{"[city] HQ", "[rig] rig-a"}; !slices.Equal(got, want) {
		t.Errorf("tab order = %q, want %q", got, want)
	}
	wantMoves := []faketest.MoveWindowCall{{
		SessionID: "session:[city] acme",
		WindowID:  rex.WindowID("window:[city] HQ"),
		Before:    "window:[rig] rig-a",
	}}
	if !slices.Equal(fake.MoveWindowCalls, wantMoves) {
		t.Errorf("MoveWindowCalls = %+v, want %+v", fake.MoveWindowCalls, wantMoves)
	}
	b, ok := mustBinding(t)(p.Binding("mayor"))
	if !ok || b.TabLabel != "[city] HQ" {
		t.Errorf("binding = %+v, %v; want TabLabel %q", b, ok, "[city] HQ")
	}
}

// TestStartWarmRelaunchEvaluatesRestoredEpoch proves a warm launch evaluates
// the tab rules on the final env: a GC_RUNTIME_EPOCH restored from metadata
// after the projected env is known still matches a rule.
func TestStartWarmRelaunchEvaluatesRestoredEpoch(t *testing.T) {
	clearCityPin(t)
	ctx := context.Background()
	city := writeCityTabRules(t, "[[tab_rule]]\nmatch.env.GC_RUNTIME_EPOCH = '^7$'\ntab = 'epoch-7'\n")
	fake := faketest.New()
	p := New("acme", fake)
	const name = "my-project--worker-1"
	cfg := Config{Argv: []string{"sleep", "300"}, WorkDir: t.TempDir(), Env: map[string]string{
		"GC_RIG":           "my-project",
		"GC_RUNTIME_EPOCH": "7",
		"GC_CITY_PATH":     city,
	}}
	if err := p.Provision(ctx, name, cfg); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if err := p.Launch(ctx, name, cfg); err != nil {
		t.Fatalf("first Launch: %v", err)
	}
	if len(fake.CreatedWindows) != 1 || fake.CreatedWindows[0].Label != "epoch-7" {
		t.Fatalf("first launch windows = %+v, want tab %q", fake.CreatedWindows, "epoch-7")
	}
	// The warm launch omits GC_RUNTIME_EPOCH; the provider restores it
	// from metadata before launch, so the rule must still match it.
	warm := Config{Argv: []string{"sleep", "300"}, WorkDir: cfg.WorkDir, Env: map[string]string{
		"GC_RIG":       "my-project",
		"GC_CITY_PATH": city,
	}}
	if err := p.Launch(ctx, name, warm); err != nil {
		t.Fatalf("warm Launch: %v", err)
	}
	got, ok := mustBinding(t)(p.Binding(name))
	if !ok || got.TabLabel != "epoch-7" {
		t.Errorf("binding TabLabel after warm launch = %q, want %q from the restored GC_RUNTIME_EPOCH", got.TabLabel, "epoch-7")
	}
}

// TestStartConfiguredTabDoesNotJoinLegacyWindow proves a city rule's tab
// wins over joining a live pre-bracket legacy window: the start opens the
// configured tab and records it.
func TestStartConfiguredTabDoesNotJoinLegacyWindow(t *testing.T) {
	clearCityPin(t)
	ctx := context.Background()
	fake := faketest.New()
	store := NewMemoryStore()
	p := New("acme", fake, WithBindingStore(store))
	const name = "my-project--crew-1"
	cfg := Config{Argv: []string{"pi"}, Env: map[string]string{"GC_RIG": "my-project", "GC_CITY_PATH": t.TempDir()}}
	if err := p.StartNew(ctx, name, cfg); err != nil {
		t.Fatalf("first StartNew: %v", err)
	}
	first, ok := mustBinding(t)(p.Binding(name))
	if !ok {
		t.Fatalf("Binding(%q) = false after first start", name)
	}
	v := fake.View
	if len(v.Windows) == 0 {
		t.Fatalf("first start left no live window for %s", first.SessionID)
	}
	// An older build labelled the live window with the pre-bracket rig label.
	v.Windows[0].Label = "Rig: my-project"
	fake.View = v
	if err := store.Drop(SessionName(name)); err != nil {
		t.Fatalf("Drop binding: %v", err)
	}
	city := writeCityTabRules(t, "[[tab_rule]]\nmatch.env.GC_TEMPLATE = '/crew$'\ntab = 'crew'\n")
	env := map[string]string{
		"GC_RIG":       "my-project",
		"GC_TEMPLATE":  "my-project/crew",
		"GC_CITY_PATH": city,
	}
	lockCtx := withLockOperation(ctx)
	if err := p.withNameLock(lockCtx, SessionName(name), func() error {
		_, err := p.start(lockCtx, name, Config{Argv: []string{"pi"}, Env: env}, weldedStart, nil)
		return err
	}); err != nil {
		t.Fatalf("start with configured tab: %v", err)
	}
	if len(fake.CreatedWindows) != 2 || len(fake.CreatedSplits) != 0 {
		t.Errorf("launches = %d windows, %d splits; want a new tab, not a split into the legacy window", len(fake.CreatedWindows), len(fake.CreatedSplits))
	}
	got, ok := mustBinding(t)(p.Binding(name))
	if !ok || got.TabLabel != "crew" {
		t.Errorf("binding TabLabel = %q, want %q", got.TabLabel, "crew")
	}
}
