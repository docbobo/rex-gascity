package provider_test

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/docbobo/rex-gascity/internal/provider"
	"github.com/docbobo/rex-gascity/internal/rex"
	"github.com/docbobo/rex-gascity/internal/rex/faketest"
)

// secretReadWithheld is the startup marker a secret read leaves (#48 REQ-007,
// REQ-008). It is never "delivery failed".
const secretReadWithheld = "withheld: the pane is reading a secret"

// startupBlock is the pane startupProvider's Start launches for
// "Indigo--dog-1".
const startupBlock = rex.BlockID("block:dog-1")

// idleStatus reports an idle program, so the readiness wait ends at once and
// a delivered nudge stays unconfirmed (no turn start is ever observed).
func idleStatus(rex.BlockID) rex.ProgramStatus {
	return rex.ProgramStatus{Records: []rex.ProgramStatusRecord{{State: "idle"}}}
}

// clearKeyPresses counts ctrl+u presses: the resend's draft-line clear.
func clearKeyPresses(fake *faketest.Fake) int {
	n := 0
	for _, k := range fake.SentKeys {
		if slices.Equal(k.Keys, []string{"ctrl+u"}) {
			n++
		}
	}
	return n
}

// TestStartWithholdsStartupNudgeDuringSecretRead covers REQ-007 (E14): a
// secret read at the first attempt types nothing, records the withhold
// marker, and Start still succeeds.
func TestStartWithholdsStartupNudgeDuringSecretRead(t *testing.T) {
	const name = "Indigo--dog-1"
	ctx := context.Background()
	fake := faketest.New()
	fake.ProgramStatusFunc = idleStatus
	fake.InputModes = map[rex.BlockID]rex.InputMode{startupBlock: secretReadMode}
	p := startupProvider(fake)

	if err := p.StartNew(ctx, name, provider.Config{Argv: []string{"pi"}, Nudge: "hello agent"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if wroteText(fake) || len(fake.SentKeys) != 0 {
		t.Errorf("ops = %v, keys = %+v; want nothing typed into a secret read", ops(fake), fake.SentKeys)
	}
	if got, _ := p.GetMeta(ctx, name, provider.StartupDeliveryUnconfirmedMetaKey); got != secretReadWithheld {
		t.Errorf("%s = %q, want %q", provider.StartupDeliveryUnconfirmedMetaKey, got, secretReadWithheld)
	}
}

// TestStartupRecoveryStopsDuringSecretRead covers REQ-008 (E15): when a secret
// read appears before a recovery, no key is pressed (Enter into a password
// prompt would submit it), the withhold is recorded and resending stops.
func TestStartupRecoveryStopsDuringSecretRead(t *testing.T) {
	const name = "Indigo--dog-1"
	ctx := context.Background()
	fake := faketest.New()
	fake.ProgramStatusFunc = idleStatus
	writes := 0
	// The first attempt types into a normal pane; right after it, the program
	// starts a password prompt. WriteFunc runs under the fake's lock, so it
	// sets the field directly.
	fake.WriteFunc = func(rex.SessionID, rex.BlockID, string) {
		writes++
		fake.InputModes = map[rex.BlockID]rex.InputMode{startupBlock: secretReadMode}
	}
	p := startupProvider(fake, provider.WithStartupNudgeRetries([]time.Duration{time.Millisecond, time.Millisecond}))

	if err := p.StartNew(ctx, name, provider.Config{Argv: []string{"pi"}, Nudge: "hello agent"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if n := clearKeyPresses(fake); n != 0 {
		t.Errorf("ctrl+u pressed %d time(s) into a secret read, want 0", n)
	}
	if n := keyCount(fake, "enter"); n != 1 {
		t.Errorf("enter pressed %d time(s), want 1: no recovery key follows a secret read", n)
	}
	if writes != 1 {
		t.Errorf("writes = %d, want only the first attempt", writes)
	}
	if got := len(fake.InputModeReads); got != 2 {
		t.Errorf("input_mode reads = %d, want 2 (first attempt, one pre-recovery read, then stop)", got)
	}
	if got, _ := p.GetMeta(ctx, name, provider.StartupDeliveryUnconfirmedMetaKey); got != secretReadWithheld {
		t.Errorf("%s = %q, want %q", provider.StartupDeliveryUnconfirmedMetaKey, got, secretReadWithheld)
	}
}

// scriptedInputModeFake answers input_mode read n with modes[n-1]; later reads
// repeat the last mode.
type scriptedInputModeFake struct {
	*faketest.Fake
	mu    sync.Mutex
	modes []rex.InputMode
	reads int
}

func (f *scriptedInputModeFake) BlockInputMode(context.Context, rex.SessionID, rex.BlockID) (rex.InputMode, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	return f.modes[min(f.reads, len(f.modes))-1], nil
}

// TestStartupRecoveryWithholdsWhenNudgeProbeSeesSecretRead covers REQ-008 (E16):
// the first read passes, the recovery's own read then sees a secret read.
// Nothing more is typed, the marker is the withhold (not "delivery failed"),
// and the recovery stops.
func TestStartupRecoveryWithholdsWhenNudgeProbeSeesSecretRead(t *testing.T) {
	const name = "Indigo--dog-1"
	ctx := context.Background()
	fake := &scriptedInputModeFake{
		Fake: faketest.New(),
		// first attempt, then the recovery's own read
		modes: []rex.InputMode{faketest.DefaultInputMode, secretReadMode},
	}
	fake.ProgramStatusFunc = idleStatus
	writes := 0
	fake.WriteFunc = func(rex.SessionID, rex.BlockID, string) { writes++ }
	p := startupProvider(fake, provider.WithStartupNudgeRetries([]time.Duration{time.Millisecond, time.Millisecond}))

	if err := p.StartNew(ctx, name, provider.Config{Argv: []string{"pi"}, Nudge: "hello agent"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if writes != 1 {
		t.Errorf("writes = %d, want only the first attempt", writes)
	}
	if n := clearKeyPresses(fake.Fake); n != 0 {
		t.Errorf("ctrl+u presses = %d, want 0 (recovery never clears)", n)
	}
	if n := keyCount(fake.Fake, "enter"); n != 1 {
		t.Errorf("enter presses = %d, want 1: no recovery key follows a secret read", n)
	}
	if fake.reads != 2 {
		t.Errorf("input_mode reads = %d, want 2 (the recovery's own read is the second)", fake.reads)
	}
	if got, _ := p.GetMeta(ctx, name, provider.StartupDeliveryUnconfirmedMetaKey); got != secretReadWithheld {
		t.Errorf("%s = %q, want %q", provider.StartupDeliveryUnconfirmedMetaKey, got, secretReadWithheld)
	}
}

// TestStartupRecoveryStopsWhenPreWriteSeesSecretRead covers the gap #335
// raised: a secret read seen by the recovery attempt's own pre-write check must
// stop the Enter-only recovery. The guard used to run only for a typed attempt,
// so the recovery Enter submitted the retained seed into a password prompt
// (#48). The two reads before it are the first attempt's pre-write check and
// the recovery's pre-resend check, both on a normal prompt.
func TestStartupRecoveryStopsWhenPreWriteSeesSecretRead(t *testing.T) {
	const name = "Indigo--dog-1"
	ctx := context.Background()
	fake := &scriptedInputModeFake{
		Fake: faketest.New(),
		modes: []rex.InputMode{
			faketest.DefaultInputMode, // first attempt's pre-write check
			faketest.DefaultInputMode, // recovery's pre-resend check
			secretReadMode,            // recovery's own pre-write check
		},
	}
	fake.ProgramStatusFunc = idleStatus
	writes := 0
	fake.WriteFunc = func(rex.SessionID, rex.BlockID, string) { writes++ }
	p := startupProvider(fake, provider.WithStartupNudgeRetries([]time.Duration{time.Millisecond, time.Millisecond}))

	if err := p.StartNew(ctx, name, provider.Config{Argv: []string{"pi"}, Nudge: "hello agent"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if writes != 1 {
		t.Errorf("writes = %d, want only the first attempt", writes)
	}
	if n := keyCount(fake.Fake, "enter"); n != 1 {
		t.Errorf("enter presses = %d, want 1: no recovery Enter follows a secret read", n)
	}
	if n := clearKeyPresses(fake.Fake); n != 0 {
		t.Errorf("ctrl+u presses = %d, want 0 (recovery never clears)", n)
	}
	if fake.reads != 3 {
		t.Errorf("input_mode reads = %d, want 3 (first pre-write, recovery pre-resend, recovery pre-write)", fake.reads)
	}
	if got, _ := p.GetMeta(ctx, name, provider.StartupDeliveryUnconfirmedMetaKey); got != secretReadWithheld {
		t.Errorf("%s = %q, want %q", provider.StartupDeliveryUnconfirmedMetaKey, got, secretReadWithheld)
	}
}
