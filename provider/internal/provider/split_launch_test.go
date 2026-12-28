package provider

import (
	"context"
	"errors"
	"testing"

	"github.com/docbobo/rex-gascity/internal/rex/faketest"
)

// staleLaunchFixture starts a split-launched pane and replaces its stored
// record with a dead address and a conflicting tab label. Fresh resolution must
// still rediscover the live pane from the config-derived labels.
func staleLaunchFixture(t *testing.T, freshOnly bool) (*Provider, *faketest.Fake, *MemoryStore, Binding, Config, string) {
	t.Helper()
	pinCity(t, "")
	fake := faketest.New()
	store := NewMemoryStore()
	p := New("acme", fake, WithBindingStore(store))
	ctx := context.Background()
	const name = "Indigo--dog-1"
	cfg := Config{Argv: []string{"sleep", "300"}, WorkDir: t.TempDir(), FreshOnly: freshOnly}

	if err := p.Provision(ctx, name, cfg); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if err := p.Launch(ctx, name, cfg); err != nil {
		t.Fatalf("first Launch: %v", err)
	}
	launched, ok := mustBinding(t)(p.Binding(name))
	if !ok {
		t.Fatalf("Binding(%q) = false after first Launch", name)
	}
	stale := launched
	stale.WindowID = "window:gone"
	stale.BlockID = "block:gone"
	stale.TabLabel = "Rig: Wrong"
	store.Save(stale)
	return p, fake, store, launched, cfg, name
}

func TestLaunchResolvesStaleBindingToLivePaneAndReplacesIt(t *testing.T) {
	p, fake, _, launched, cfg, name := staleLaunchFixture(t, false)
	ctx := context.Background()
	before := len(fake.CreatedWindows) + len(fake.CreatedSplits)

	if err := p.Launch(ctx, name, cfg); err != nil {
		t.Fatalf("second Launch: %v", err)
	}
	after := len(fake.CreatedWindows) + len(fake.CreatedSplits)
	if after != before+1 {
		t.Fatalf("warm launch created %d panes, want 1 replacement", after-before)
	}
	got, ok := mustBinding(t)(p.Binding(name))
	if !ok || got.Attempt == launched.Attempt {
		t.Fatalf("Binding after warm launch = %+v, %v; want a new launch attempt from %q", got, ok, launched.Attempt)
	}
}

func TestLaunchFreshOnlyRefusesStaleBindingPointingAtLivePane(t *testing.T) {
	p, fake, _, launched, cfg, name := staleLaunchFixture(t, true)
	ctx := context.Background()
	before := len(fake.CreatedWindows) + len(fake.CreatedSplits)

	err := p.Launch(ctx, name, cfg)
	if !errors.Is(err, ErrFreshCollision) {
		t.Fatalf("fresh_only launch with stale binding = %v, want ErrFreshCollision", err)
	}
	if after := len(fake.CreatedWindows) + len(fake.CreatedSplits); after != before {
		t.Fatalf("refused fresh_only launch created %d panes, want 0", after-before)
	}
	got, ok := mustBinding(t)(p.Binding(name))
	if !ok || got.BlockID != launched.BlockID {
		t.Fatalf("Binding after refused launch = %+v, %v; want old pane %q", got, ok, launched.BlockID)
	}
}
