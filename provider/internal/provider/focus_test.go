package provider

import (
	"context"
	"errors"
	"testing"

	"github.com/docbobo/rex-gascity/internal/rex"
	"github.com/docbobo/rex-gascity/internal/rex/faketest"
)

// TestStartFocusesOnlyOnCreate pins the focus rule for a launch: a brand-new
// session's tab becomes the active window so the operator lands in it, while a
// resume of a live pane and a relaunch of a dead one leave the current tab
// alone. gc's start contract has no explicit create-vs-reattach signal, so the
// rule keys off whether the name already answered to a binding.
func TestStartFocusesOnlyOnCreate(t *testing.T) {
	ctx := context.Background()
	fake := faketest.New()
	p := New("acme", fake)
	cfg := Config{Argv: []string{"pi"}, Env: map[string]string{"GC_RIG": "rex-gascity"}}

	if err := p.StartNew(ctx, "agent-1", cfg); err != nil {
		t.Fatalf("StartNew: %v", err)
	}
	if len(fake.CreatedWindows) != 1 {
		t.Fatalf("created windows = %d, want 1", len(fake.CreatedWindows))
	}
	if !fake.CreatedWindows[0].Spec.Focus {
		t.Error("new session launched with focus=false, want true")
	}

	// StartNew refuses a live pane and so cannot move focus.
	if err := p.StartNew(ctx, "agent-1", cfg); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("StartNew (alive) error = %v, want ErrAlreadyRunning", err)
	}
	if n := len(fake.CreatedWindows); n != 1 {
		t.Fatalf("live-pane start launched again: windows = %d, want 1", n)
	}
	if !fake.CreatedWindows[0].Spec.Focus {
		t.Error("refused live-pane start changed the first window's focus")
	}

	// The pane's program exits: the next start relaunches an existing session,
	// which must not steal focus.
	b, ok := mustBinding(t)(p.Binding("agent-1"))
	if !ok {
		t.Fatal("Binding(agent-1) = false after StartNew")
	}
	fake.Processes = map[rex.BlockID]rex.ProcessInfo{
		b.BlockID: {LastExit: &rex.ExitStatus{ExitCode: 0}},
	}
	if err := p.StartNew(ctx, "agent-1", cfg); err != nil {
		t.Fatalf("StartNew (dead pane): %v", err)
	}
	if len(fake.CreatedWindows) != 2 {
		t.Fatalf("dead-pane restart created %d windows, want 2", len(fake.CreatedWindows))
	}
	if fake.CreatedWindows[1].Spec.Focus {
		t.Error("relaunch of an existing session launched with focus=true, want false")
	}
}
