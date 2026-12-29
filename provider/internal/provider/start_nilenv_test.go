package provider

import (
	"context"
	"testing"

	"github.com/docbobo/rex-gascity/internal/rex/faketest"
)

// TestStartWithoutEnvResolvesStaleRecordToLivePane pins the nil-env start path.
// A start config may omit env (the exec-session-provider contract calls it
// optional and omitted when empty), and launch.Project keeps a nil map nil.
// StartNew must still resolve a fresh start against the labels the name
// implies: when it resolves without a start env, it rescans under the stale
// record's labels instead, misses a live pane whose labels differ, and launches
// a duplicate. With the empty env normalized, the second start's fresh resolve
// finds the live pane and adopts it.
func TestStartWithoutEnvResolvesStaleRecordToLivePane(t *testing.T) {
	pinCity(t, "")
	fake := faketest.New()
	store := NewMemoryStore()
	p := New("acme", fake, WithBindingStore(store))
	ctx := context.Background()
	const name = "Indigo--dog-1"

	if err := p.StartNew(ctx, name, Config{Argv: []string{"claude"}}); err != nil {
		t.Fatalf("first StartNew: %v", err)
	}
	launched, ok := mustBinding(t)(p.Binding(name))
	if !ok {
		t.Fatalf("Binding(%q) = false after start", name)
	}
	if len(fake.CreatedWindows) != 1 || len(fake.CreatedSplits) != 0 {
		t.Fatalf("launches after first start = %d windows, %d splits; want 1 and 0",
			len(fake.CreatedWindows), len(fake.CreatedSplits))
	}

	// A stale record whose address is gone and whose labels differ from the
	// live pane. Without a start env, ResolveFresh rescans under these labels.
	stale := launched
	stale.WindowID = "window:gone"
	stale.BlockID = "block:gone"
	stale.TabLabel = "Rig: Wrong"
	store.Save(stale)

	// The liveness gate cannot see the live pane through the stale address, so
	// the start resolves fresh under the labels the name implies and adopts it
	// instead of launching a duplicate.
	if err := p.StartNew(ctx, name, Config{Argv: []string{"claude"}}); err != nil {
		t.Fatalf("second StartNew: %v", err)
	}
	if len(fake.CreatedWindows) != 1 || len(fake.CreatedSplits) != 0 {
		t.Fatalf("launches after second start = %d windows, %d splits; want 1 and 0 (no duplicate)",
			len(fake.CreatedWindows), len(fake.CreatedSplits))
	}
	got, ok := mustBinding(t)(p.Binding(name))
	if !ok || got.BlockID != launched.BlockID || got.TabLabel != launched.TabLabel {
		t.Fatalf("Binding after second start = %+v, %v; want the live pane %+v", got, ok, launched)
	}
}

// TestStartWithoutEnvUnderNameLockResolvesStaleRecordToLivePane keeps the
// regression coverage the deleted idempotent Start gave the nil-env
// normalization. StartNew's IsRunning gate drops the stale record before
// p.start runs, so only a call under the name lock (the way the old Start
// reached p.start) still exercises the stale-hint branch in resolveFresh. With
// the empty env normalized to a non-nil map, the fresh resolve scans under the
// labels the name and start env imply and adopts the live pane. Without the
// normalization, it rescans under the stale record's differing tab label,
// misses the live pane, and launches a duplicate.
func TestStartWithoutEnvUnderNameLockResolvesStaleRecordToLivePane(t *testing.T) {
	pinCity(t, "")
	fake := faketest.New()
	store := NewMemoryStore()
	p := New("acme", fake, WithBindingStore(store))
	ctx := context.Background()
	const name = "Indigo--dog-1"

	if err := p.StartNew(ctx, name, Config{Argv: []string{"claude"}}); err != nil {
		t.Fatalf("first StartNew: %v", err)
	}
	launched, ok := mustBinding(t)(p.Binding(name))
	if !ok {
		t.Fatalf("Binding(%q) = false after start", name)
	}

	// A stale record with the live pane's name but a dead address and a
	// different tab label, kept in the store so p.start resolves it directly.
	stale := launched
	stale.WindowID = "window:gone"
	stale.BlockID = "block:gone"
	stale.TabLabel = "Rig: Wrong"
	store.Save(stale)

	lockCtx := withLockOperation(ctx)
	err := p.withNameLock(lockCtx, SessionName(name), func() error {
		_, err := p.start(lockCtx, name, Config{Argv: []string{"claude"}}, weldedStart, nil)
		return err
	})
	if err != nil {
		t.Fatalf("start under name lock: %v", err)
	}
	if len(fake.CreatedWindows) != 1 || len(fake.CreatedSplits) != 0 {
		t.Fatalf("launches after start under name lock = %d windows, %d splits; want 1 and 0 (no duplicate)",
			len(fake.CreatedWindows), len(fake.CreatedSplits))
	}
	got, ok := mustBinding(t)(p.Binding(name))
	if !ok || got.BlockID != launched.BlockID || got.TabLabel != launched.TabLabel {
		t.Fatalf("Binding after start under name lock = %+v, %v; want the live pane %+v", got, ok, launched)
	}
}
