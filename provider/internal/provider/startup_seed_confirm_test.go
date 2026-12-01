package provider_test

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/docbobo/rex-gascity/internal/provider"
	"github.com/docbobo/rex-gascity/internal/rex"
	"github.com/docbobo/rex-gascity/internal/rex/faketest"
)

// A startup seed typed before the agent's own startup has finished can be
// kept in the composer by the agent: the write changes the screen, but no
// turn starts. Confirming the submit from that change alone strands the seed
// (gcrex-45eos8h, gcrex-7xmm42r). These tests model the two screens.

// seedDraftScreen is a pane whose composer still holds the typed seed. The
// agent renders a long paste as a placeholder, so the draft is not the seed
// text itself.
const seedDraftScreen = "pi v1\n❯ [Pasted text #1 +118 lines]"

// seedSubmittedScreen is a pane whose turn started: the composer is empty and
// the agent shows its busy marker.
const seedSubmittedScreen = "pi v1\n❯ \n  esc to interrupt"

// startupLateTurnDetail prefixes GC_STARTUP_DELIVERY_UNCONFIRMED when the
// ladder stopped on a program_status record that reports a turn, with no
// evidence that the record's turn is the seed's submit.
const startupLateTurnDetail = "late-turn: "

// startupScreenProvider is a provider whose fake serves editorScreen until a
// write lands, then writtenScreen. The fake reports no program_status, as a
// Claude pane does.
func startupScreenProvider(t *testing.T, fake *faketest.Fake, wrote *atomic.Bool, writtenScreen string) *provider.Provider {
	t.Helper()
	fake.FormatFunc = func(rex.BlockID) string {
		if wrote.Load() {
			return writtenScreen
		}
		return plainEditor
	}
	return clearProvider(fake, t.TempDir(), provider.WithStartupNudgeRetries([]time.Duration{time.Millisecond}))
}

func TestStartupSeedNotConfirmedByItsOwnEcho(t *testing.T) {
	const seed = "prime prompt"
	ctx := context.Background()
	fake := faketest.New()
	var wrote atomic.Bool
	fake.WriteFunc = func(rex.SessionID, rex.BlockID, string) { wrote.Store(true) }
	p := startupScreenProvider(t, fake, &wrote, seedDraftScreen)

	if err := p.StartNew(ctx, dogName, provider.Config{Argv: []string{"claude"}, Nudge: seed}); err != nil {
		t.Fatalf("Start: %v", err)
	}

	if got := writeCount(fake); got != 1 {
		t.Errorf("writes = %d, want 1: an unconfirmed submit is never retyped", got)
	}
	if got := keyCount(fake, "ctrl+u"); got != 0 {
		t.Errorf("ctrl+u presses = %d, want 0: the draft is never cleared", got)
	}
	if got := keyCount(fake, "enter"); got != 2 {
		t.Errorf("enter presses = %d, want 2 (the seed and one recovery)", got)
	}
	if got := startupMarker(t, p, dogName); got == "" {
		t.Errorf("GC_STARTUP_DELIVERY_UNCONFIRMED is empty, want it set: the seed never submitted")
	}
}

// TestStartupSeedConfirmedWhenTurnStartsDuringBackoff guards the resend
// ladder's baseline: the turn starts after the last confirmation poll saw the
// stranded draft and before the backoff ends. The late check must compare
// against that poll's screen, not a fresh sample that already holds the
// running turn, or it would read the quiet backoff as "no turn" and resend a
// seed the agent already submitted.
// phaseScreens serves the stranded draft to every post-write screen read up to
// draftReads and the started turn to the reads after it. The startup dialog
// gate's pre-submit read and the confirmation poll are the first two; the
// late-turn check after the backoff is the next. It records what each read
// served so a test can prove both phases ran, not just that the delivery ended
// with one write.
type phaseScreens struct {
	mu     sync.Mutex
	served []string
}

func (s *phaseScreens) format(wrote *atomic.Bool, draftReads int, draft, running string) func(rex.BlockID) string {
	return func(rex.BlockID) string {
		if !wrote.Load() {
			return plainEditor
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		screen := running
		if len(s.served) < draftReads {
			screen = draft
		}
		s.served = append(s.served, screen)
		return screen
	}
}

// assertDraftThenRunning checks that the confirmation read and the late-turn
// read each saw their own screen: the first two post-write reads are the
// pre-submit gate and the confirmation poll, the third is the late check.
func (s *phaseScreens) assertDraftThenRunning(t *testing.T, draft, running string) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.served) < 3 {
		t.Fatalf("post-write screen reads = %d, want at least 3: the late-turn check did not run", len(s.served))
	}
	if s.served[1] != draft {
		t.Errorf("confirmation read served the running screen, want the draft: the late-turn path was not covered")
	}
	if s.served[2] != running {
		t.Errorf("late-turn read served %q, want the running screen", s.served[2])
	}
}

func TestStartupSeedConfirmedWhenTurnStartsDuringBackoff(t *testing.T) {
	const seed = "prime prompt"
	ctx := context.Background()
	fake := faketest.New()
	var wrote atomic.Bool
	screens := &phaseScreens{}
	fake.WriteFunc = func(rex.SessionID, rex.BlockID, string) { wrote.Store(true) }
	fake.FormatFunc = screens.format(&wrote, 2, seedDraftScreen, seedSubmittedScreen)
	p := clearProvider(fake, t.TempDir(),
		provider.WithNudgeConfirmation(time.Nanosecond, time.Millisecond),
		provider.WithStartupNudgeRetries([]time.Duration{60 * time.Millisecond}))

	if err := p.StartNew(ctx, dogName, provider.Config{Argv: []string{"claude"}, Nudge: seed}); err != nil {
		t.Fatalf("Start: %v", err)
	}

	if got := writeCount(fake); got != 1 {
		t.Errorf("writes = %d, want 1: a turn that started during the backoff must not be resent", got)
	}
	if got := startupMarker(t, p, dogName); got != "" {
		t.Errorf("GC_STARTUP_DELIVERY_UNCONFIRMED = %q, want empty", got)
	}
	screens.assertDraftThenRunning(t, seedDraftScreen, seedSubmittedScreen)
}

// TestStartupSeedMarkerInDraftThenTurnStarts guards the settled sample's own
// draft: a seed whose text contains a busy marker (here "esc to interrupt")
// shows that marker in the stranded draft. When the turn then starts and the
// composer clears, the marker becomes live activity; the draft-owned copy in
// the settled sample must not make it look old, or the seed is retyped into a
// running agent.
func TestStartupSeedMarkerInDraftThenTurnStarts(t *testing.T) {
	const seed = "explain esc to interrupt"
	ctx := context.Background()
	fake := faketest.New()
	var wrote atomic.Bool
	screens := &phaseScreens{}
	fake.WriteFunc = func(rex.SessionID, rex.BlockID, string) { wrote.Store(true) }
	fake.FormatFunc = screens.format(&wrote, 2, "pi v1\n❯ "+seed, seedSubmittedScreen)
	p := clearProvider(fake, t.TempDir(),
		provider.WithNudgeConfirmation(time.Nanosecond, time.Millisecond),
		provider.WithStartupNudgeRetries([]time.Duration{60 * time.Millisecond}))

	if err := p.StartNew(ctx, dogName, provider.Config{Argv: []string{"claude"}, Nudge: seed}); err != nil {
		t.Fatalf("Start: %v", err)
	}

	if got := writeCount(fake); got != 1 {
		t.Errorf("writes = %d, want 1: the started turn must not be resent", got)
	}
	if got := startupMarker(t, p, dogName); got != "" {
		t.Errorf("GC_STARTUP_DELIVERY_UNCONFIRMED = %q, want empty", got)
	}
	screens.assertDraftThenRunning(t, "pi v1\n❯ "+seed, seedSubmittedScreen)
}

func TestStartupSeedConfirmedWhenTurnStarts(t *testing.T) {
	const seed = "prime prompt"
	ctx := context.Background()
	fake := faketest.New()
	var wrote atomic.Bool
	fake.WriteFunc = func(rex.SessionID, rex.BlockID, string) { wrote.Store(true) }
	p := startupScreenProvider(t, fake, &wrote, seedSubmittedScreen)

	if err := p.StartNew(ctx, dogName, provider.Config{Argv: []string{"claude"}, Nudge: seed}); err != nil {
		t.Fatalf("Start: %v", err)
	}

	if got := writeCount(fake); got != 1 {
		t.Errorf("writes = %d, want 1: a started turn must not be resent", got)
	}
	if got := startupMarker(t, p, dogName); got != "" {
		t.Errorf("GC_STARTUP_DELIVERY_UNCONFIRMED = %q, want empty", got)
	}
}

// TestStartupLargeSeedConfirmsPastBaseWindow reproduces gcrex-2diucls: a large
// startup seed takes longer to reach a turn than the base confirmation window,
// so the window expired, the ladder decided the submit was lost and retyped the
// whole seed, and the pane submitted both copies (the mayor received the
// 10542-byte prompt twice per start). The window must grow with the typed text:
// the seed's own paste is still queued when the base window ends.
func TestStartupLargeSeedConfirmsPastBaseWindow(t *testing.T) {
	seed := strings.Repeat("a", 4*1024) // 4 KiB: four per-KiB allowances
	const baseWindow = 200 * time.Millisecond
	const flipAfter = 300 * time.Millisecond // between base and base+4*100ms
	ctx := context.Background()
	fake := faketest.New()
	var wrote atomic.Bool
	var writeAt time.Time
	fake.WriteFunc = func(rex.SessionID, rex.BlockID, string) {
		wrote.Store(true)
		writeAt = time.Now()
	}
	fake.FormatFunc = func(rex.BlockID) string {
		if !wrote.Load() {
			return plainEditor
		}
		if time.Since(writeAt) < flipAfter {
			return seedDraftScreen
		}
		return seedSubmittedScreen
	}
	p := clearProvider(fake, t.TempDir(),
		provider.WithNudgeConfirmation(baseWindow, 50*time.Millisecond),
		provider.WithNudgeConfirmPastePerKiB(100*time.Millisecond),
		provider.WithStartupNudgeRetries([]time.Duration{time.Millisecond}))

	if err := p.StartNew(ctx, dogName, provider.Config{Argv: []string{"claude"}, Nudge: seed}); err != nil {
		t.Fatalf("Start: %v", err)
	}

	if got := writeCount(fake); got != 1 {
		t.Errorf("writes = %d, want 1: a 4 KiB seed whose turn starts after the base window must not be retyped", got)
	}
	if got := keyCount(fake, "ctrl+u"); got != 0 {
		t.Errorf("ctrl+u presses = %d, want 0: no resend may run", got)
	}
	if got := startupMarker(t, p, dogName); got != "" {
		t.Errorf("GC_STARTUP_DELIVERY_UNCONFIRMED = %q, want empty", got)
	}
}

// TestStartupSeedRetypesOnlyWhenThePaneLostIt pins the one retype the ladder
// still allows: no program_status record and a recognized, empty composer is
// positive evidence the pane dropped the text, so a second write is safe.
func TestStartupSeedRetypesOnlyWhenThePaneLostIt(t *testing.T) {
	const seed = "prime prompt"
	ctx := context.Background()
	fake := faketest.New()
	var wrote atomic.Bool
	fake.WriteFunc = func(rex.SessionID, rex.BlockID, string) { wrote.Store(true) }
	// The pane renders an empty composer after the write: the text is gone and
	// no turn started, so the ladder may retype it.
	fake.FormatFunc = func(rex.BlockID) string { return plainEditor }
	p := clearProvider(fake, t.TempDir(),
		provider.WithNudgeConfirmation(20*time.Millisecond, 5*time.Millisecond),
		provider.WithStartupNudgeRetries([]time.Duration{time.Millisecond}))

	if err := p.StartNew(ctx, dogName, provider.Config{Argv: []string{"claude"}, Nudge: seed}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if got := writeCount(fake); got != 2 {
		t.Errorf("writes = %d, want 2: an empty composer is evidence the text was lost", got)
	}
	if got := keyCount(fake, "ctrl+u"); got != 0 {
		t.Errorf("ctrl+u presses = %d, want 0: a lost seed is retyped, never cleared", got)
	}
	if got := startupMarker(t, p, dogName); got == "" {
		t.Error("GC_STARTUP_DELIVERY_UNCONFIRMED is empty, want it set: the pane never started a turn")
	}
}

// TestStartupRecoveryStopsAfterTwoEnters pins the recovery ceiling: a pane that
// never starts a turn gets the seed and two Enter recoveries, then the ladder
// stops instead of pressing a third Enter into a turn it may have started.
func TestStartupRecoveryStopsAfterTwoEnters(t *testing.T) {
	const seed = "prime prompt"
	ctx := context.Background()
	fake := faketest.New()
	var wrote atomic.Bool
	fake.WriteFunc = func(rex.SessionID, rex.BlockID, string) { wrote.Store(true) }
	fake.FormatFunc = func(rex.BlockID) string {
		if !wrote.Load() {
			return plainEditor
		}
		return seedDraftScreen
	}
	p := clearProvider(fake, t.TempDir(),
		provider.WithNudgeConfirmation(20*time.Millisecond, 5*time.Millisecond),
		provider.WithStartupNudgeRetries([]time.Duration{
			time.Millisecond, time.Millisecond, time.Millisecond, time.Millisecond,
		}))

	if err := p.StartNew(ctx, dogName, provider.Config{Argv: []string{"claude"}, Nudge: seed}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if got := writeCount(fake); got != 1 {
		t.Errorf("writes = %d, want 1: the stranded draft is never retyped", got)
	}
	if got := keyCount(fake, "enter"); got != 3 {
		t.Errorf("enter presses = %d, want 3 (the seed and two recoveries)", got)
	}
	if got := startupMarker(t, p, dogName); got == "" {
		t.Error("GC_STARTUP_DELIVERY_UNCONFIRMED is empty, want it set after exhaustion")
	}
}

// TestStartupRecoveryDoesNotRetypeAfterTheTurnStarts guards the recovery
// retype's own baseline read. The pre-recovery evidence (no program_status
// record, a recognized empty composer) can be stale by the time the recovery
// attempt reads its baseline: a turn can start in between. Startup delivery
// runs NudgeModeImmediate, so the ladder's busy refusal, which covers only
// NudgeModeWait, does not stop this read, and the seed is typed a second time
// into a pane already running the first one (docbobo/rex-gascity#335).
func TestStartupRecoveryDoesNotRetypeAfterTheTurnStarts(t *testing.T) {
	const seed = "prime prompt"
	ctx := context.Background()
	fake := faketest.New()
	var wrote atomic.Bool
	fake.WriteFunc = func(rex.SessionID, rex.BlockID, string) { wrote.Store(true) }
	// The pane keeps an empty, recognized composer after the write, so the
	// ladder's pre-recovery evidence says the seed was lost.
	fake.FormatFunc = func(rex.BlockID) string { return plainEditor }
	// Its status reads stay empty until one reports that a turn has started.
	// Any of the later reads is enough: the guard must stop the recovery
	// whichever read first sees the turn, and an earlier one only makes the
	// ladder stop sooner.
	var statusReads int32
	fake.ProgramStatusFunc = func(rex.BlockID) rex.ProgramStatus {
		if !wrote.Load() || atomic.AddInt32(&statusReads, 1) < 3 {
			return rex.ProgramStatus{}
		}
		return rex.ProgramStatus{Records: []rex.ProgramStatusRecord{{State: "working"}}}
	}
	// A flat, zero confirmation window makes the first attempt's poll read
	// once, so the ladder's post-write status reads stay in a fixed order: the
	// first attempt's poll, the pre-recovery snapshot, then the recovery
	// attempt's own baseline. A status read before the write (the first
	// attempt's baseline) does not count against that order.
	p := clearProvider(fake, t.TempDir(),
		provider.WithNudgeConfirmation(0, time.Millisecond),
		provider.WithNudgeConfirmPastePerKiB(0),
		provider.WithStartupNudgeRetries([]time.Duration{time.Millisecond}))

	if err := p.StartNew(ctx, dogName, provider.Config{Argv: []string{"claude"}, Nudge: seed}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if got := writeCount(fake); got != 1 {
		t.Errorf("writes = %d, want 1: a turn that started before the recovery retype must not get the seed again", got)
	}
	if got := keyCount(fake, "enter"); got != 1 {
		t.Errorf("enter presses = %d, want 1: the recovery stops before its Enter", got)
	}
	// A working record only says a turn is running. It cannot say whose turn:
	// a person attached to the pane or a concurrent nudge starts one too, so the
	// marker keeps the uncertainty instead of claiming the seed landed.
	got := startupMarker(t, p, dogName)
	if got == "" {
		t.Error("GC_STARTUP_DELIVERY_UNCONFIRMED is empty, want it set: a bare working record does not prove the seed's submit started that turn")
	}
	if !strings.HasPrefix(got, startupLateTurnDetail) || !strings.Contains(got, "may not be in that turn") {
		t.Errorf("GC_STARTUP_DELIVERY_UNCONFIRMED = %q, want a %q detail naming the uncertain turn", got, startupLateTurnDetail)
	}
}

// TestStartupStatusOnlyLateTurnLeavesTheMarker guards the ladder's own late
// turn: a program_status record that reports a turn after the confirmation
// window is the same evidence as the recovery retype's baseline. It stops the
// resend (the turn may be the seed, and a second copy would duplicate it) but
// it does not prove the seed's submit started that turn, so the marker stays.
func TestStartupStatusOnlyLateTurnLeavesTheMarker(t *testing.T) {
	const seed = "prime prompt"
	ctx := context.Background()
	fake := faketest.New()
	var wrote atomic.Bool
	fake.WriteFunc = func(rex.SessionID, rex.BlockID, string) { wrote.Store(true) }
	// The pane reports a record, so its screen never decides. Every record is
	// idle until the late check: the confirmation poll reads once (the window
	// is flat and zero) and the late check then sees a turn that started
	// during the backoff. The late record carries a kind so the marker can
	// name the state and the interaction the turn stopped on.
	at := time.Now()
	var postWriteReads int32
	fake.ProgramStatusFunc = func(rex.BlockID) rex.ProgramStatus {
		if wrote.Load() && atomic.AddInt32(&postWriteReads, 1) >= 2 {
			return rex.ProgramStatus{Records: []rex.ProgramStatusRecord{{State: "blocked", Kind: "permission", UpdatedAt: at.Add(time.Second)}}}
		}
		return rex.ProgramStatus{Records: []rex.ProgramStatusRecord{{State: "idle", UpdatedAt: at}}}
	}
	p := clearProvider(fake, t.TempDir(),
		provider.WithNudgeConfirmation(0, time.Millisecond),
		provider.WithStartupNudgeRetries([]time.Duration{time.Millisecond}))

	if err := p.StartNew(ctx, dogName, provider.Config{Argv: []string{"claude"}, Nudge: seed}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if got := writeCount(fake); got != 1 {
		t.Errorf("writes = %d, want 1: a turn that started during the backoff must not be resent", got)
	}
	if got := keyCount(fake, "enter"); got != 1 {
		t.Errorf("enter presses = %d, want 1: the late turn stops the ladder before a resend", got)
	}
	got := startupMarker(t, p, dogName)
	if !strings.HasPrefix(got, startupLateTurnDetail) {
		t.Errorf("GC_STARTUP_DELIVERY_UNCONFIRMED = %q, want a %q detail: a bare working record does not prove the seed landed", got, startupLateTurnDetail)
	}
	// The marker must describe the turn the ladder stopped on, not the idle
	// record the confirmation poll left in the report. Otherwise it says
	// (state=idle) and drops the kind.
	if want := "(state=blocked, kind=permission)"; !strings.Contains(got, want) {
		t.Errorf("GC_STARTUP_DELIVERY_UNCONFIRMED = %q, want it to contain %q: the marker carries the late record's state and kind", got, want)
	}
	if strings.Contains(got, "state=idle") {
		t.Errorf("GC_STARTUP_DELIVERY_UNCONFIRMED = %q, want no stale idle state from the confirmation poll", got)
	}
}
