package provider_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/docbobo/rex-gascity/internal/provider"
	"github.com/docbobo/rex-gascity/internal/rex"
	"github.com/docbobo/rex-gascity/internal/rex/faketest"
)

// Draft-gate tests: an ordinary nudge to an attached pane whose live composer
// holds a draft is refused with the existing busy outcome, and nothing is
// typed. A second sample after the settle window catches a draft that appears
// as delivery begins. Non-attached panes keep today's behavior. The decision
// and its alternatives are recorded in ADR-0022.

const draftRefusalDetail = "refusing to type: attached pane holds a composer draft"

// markAttached makes the fake report a human watching the agent's pane: an app
// client owns the block in the active window, which is what IsAttached
// requires.
func markAttached(fake *faketest.Fake) {
	fake.Clients = []rex.ClientInfo{attachApp}
	for i := range fake.View.Windows {
		for j := range fake.View.Windows[i].Blocks {
			if fake.View.Windows[i].Blocks[j].ID == attachBlock {
				fake.View.Windows[i].Blocks[j].Owner = attachApp.ID
			}
		}
	}
	fake.View.ActiveWindowID = fake.View.Windows[0].ID
}

// draftStarted starts one pane and, when attached, makes a human its viewer.
func draftStarted(t *testing.T, fake *faketest.Fake, attached bool, opts ...provider.Option) *provider.Provider {
	t.Helper()
	p := nudgeStarted(t, fake, opts...)
	if attached {
		markAttached(fake)
	}
	return p
}

// TestNudgeRefusesAttachedComposerDraft proves REQ-004(a): a non-empty draft on
// an attached pane refuses the nudge with the busy word and types nothing.
func TestNudgeRefusesAttachedComposerDraft(t *testing.T) {
	fake := faketest.New()
	fake.Formats = map[rex.BlockID]string{attachBlock: "> half a sentence"}
	p := draftStarted(t, fake, true)

	_, err := p.NudgeReport(context.Background(), activityName, "hello", provider.NudgeModeWait)
	outcome := needOutcome(t, err, "busy")
	if outcome.Detail != draftRefusalDetail {
		t.Errorf("detail = %q, want %q", outcome.Detail, draftRefusalDetail)
	}
	if !errors.Is(err, provider.ErrNudgeBusy) {
		t.Errorf("error = %v, want it to wrap ErrNudgeBusy", err)
	}
	if wroteText(fake) {
		t.Errorf("block ops = %v, want no write onto a live draft", ops(fake))
	}
	if len(fake.SentKeys) != 0 {
		t.Errorf("send-keys calls = %+v, want none", fake.SentKeys)
	}
}

// TestNudgeRefusesDraftInSettleWindow proves REQ-004(b): an empty composer that
// gains text inside the settle window refuses the nudge.
func TestNudgeRefusesDraftInSettleWindow(t *testing.T) {
	fake := faketest.New()
	calls := 0
	fake.FormatFunc = func(rex.BlockID) string {
		calls++
		if calls == 1 {
			return "> "
		}
		return "> a human started typing"
	}
	p := draftStarted(t, fake, true, provider.WithDraftSettleWindow(20*time.Millisecond))

	_, err := p.NudgeReport(context.Background(), activityName, "hello", provider.NudgeModeWait)
	needOutcome(t, err, "busy")
	if wroteText(fake) {
		t.Errorf("block ops = %v, want no write when the draft appeared mid-gate", ops(fake))
	}
	if len(fake.SentKeys) != 0 {
		t.Errorf("send-keys calls = %+v, want none", fake.SentKeys)
	}
}

// TestNudgeDeliversToEmptyStableComposer proves REQ-004(c): an empty composer
// that stays empty through the settle window delivers unchanged.
func TestNudgeDeliversToEmptyStableComposer(t *testing.T) {
	fake := faketest.New()
	fake.Formats = map[rex.BlockID]string{attachBlock: "> "}
	p := draftStarted(t, fake, true, provider.WithDraftSettleWindow(10*time.Millisecond))

	if _, err := p.NudgeReport(context.Background(), activityName, "hello", provider.NudgeModeWait); err != nil {
		t.Fatalf("Nudge: %v", err)
	}
	if !wroteText(fake) {
		t.Errorf("block ops = %v, want the text written", ops(fake))
	}
	if len(fake.SentKeys) == 0 || len(fake.SentKeys[0].Keys) != 1 || fake.SentKeys[0].Keys[0] != "enter" {
		t.Errorf("send-keys calls = %+v, want exactly one enter", fake.SentKeys)
	}
}

// attachedViewFake reports every window's blocks as owned by the app client and
// the first window as active, so IsAttached answers true from launch time. The
// startup seed is delivered before a test can call markAttached, so the
// attachment must be visible while Start runs.
type attachedViewFake struct{ *faketest.Fake }

func (a attachedViewFake) SessionView(ctx context.Context, sid rex.SessionID) (rex.SessionView, error) {
	view, err := a.Fake.SessionView(ctx, sid)
	if err != nil {
		return view, err
	}
	for i := range view.Windows {
		for j := range view.Windows[i].Blocks {
			view.Windows[i].Blocks[j].Owner = attachApp.ID
		}
	}
	if len(view.Windows) > 0 {
		view.ActiveWindowID = view.Windows[0].ID
	}
	return view, nil
}

// TestStartupNudgeIgnoresAttachedDraft pins the startup ladder to its own
// behavior: startup delivery leaves GuardComposerDraft zero, so an attached
// pane holding a draft still receives the seed. The draft gate belongs to an
// ordinary nudge (ADR-0022), and the pre-write table must not run it for a
// delivery that did not ask for it.
func TestStartupNudgeIgnoresAttachedDraft(t *testing.T) {
	fake := faketest.New()
	fake.Clients = []rex.ClientInfo{attachApp}
	fake.Formats = map[rex.BlockID]string{attachBlock: "> half a sentence"}
	p := startupProvider(attachedViewFake{fake})

	if err := p.StartNew(context.Background(), activityName, provider.Config{
		Argv:  []string{"claude"},
		Nudge: "hello agent",
	}); err != nil {
		t.Fatalf("StartNew: %v", err)
	}
	if !wroteText(fake) {
		t.Errorf("block ops = %v, want the startup seed written despite the draft", ops(fake))
	}
}

// TestNudgeNonAttachedPaneIgnoresDraft proves REQ-003: a non-attached pane is
// not gated, so a draft-looking screen does not refuse and no clear key is
// sent.
func TestNudgeNonAttachedPaneIgnoresDraft(t *testing.T) {
	fake := faketest.New()
	fake.Formats = map[rex.BlockID]string{attachBlock: "> half a sentence"}
	p := draftStarted(t, fake, false)

	if _, err := p.NudgeReport(context.Background(), activityName, "hello", provider.NudgeModeWait); err != nil {
		t.Fatalf("Nudge on a non-attached pane: %v", err)
	}
	if !wroteText(fake) {
		t.Errorf("block ops = %v, want the text written", ops(fake))
	}
}

// detachingGateFake makes the app client disappear on the gate's second
// attachment read after the test enables it: a human detached while the gate
// waited out its settle window.
type detachingGateFake struct {
	*faketest.Fake
	enabled bool
	reads   int
}

func (d *detachingGateFake) ListClients(ctx context.Context, sid rex.SessionID) ([]rex.ClientInfo, error) {
	if d.enabled {
		d.reads++
		if d.reads >= 2 {
			d.Clients = nil
		}
	}
	return d.Fake.ListClients(ctx, sid)
}

// TestNudgeRefusesDraftWhenPaneDetachesInSettleWindow pins the detach-with-
// unsent-text case for gc's own delivery path (gcrex-kut71ba). A human types a
// reply into the attached composer, then detaches while the gate waits out its
// settle window. The draft is still in the pane, so the write that would
// follow must not append to it and submit it: the gate keeps the draft it
// observed instead of ending on the detach.
func TestNudgeRefusesDraftWhenPaneDetachesInSettleWindow(t *testing.T) {
	fake := faketest.New()
	gate := &detachingGateFake{Fake: fake}
	calls := 0
	fake.FormatFunc = func(rex.BlockID) string {
		calls++
		if calls == 1 {
			return "> "
		}
		return "> a human typed a reply"
	}
	p := nudgeStarted(t, gate, provider.WithDraftSettleWindow(20*time.Millisecond))
	markAttached(fake)
	gate.enabled = true

	_, err := p.NudgeReport(context.Background(), activityName, "hello", provider.NudgeModeWait)
	outcome := needOutcome(t, err, "busy")
	if outcome.Detail != draftRefusalDetail {
		t.Errorf("detail = %q, want %q", outcome.Detail, draftRefusalDetail)
	}
	if wroteText(fake) {
		t.Errorf("block ops = %v, want no write onto the reply the human left unsent", ops(fake))
	}
	if len(fake.SentKeys) != 0 {
		t.Errorf("send-keys calls = %+v, want none", fake.SentKeys)
	}
}

// TestNudgeUnknownComposerProceeds proves REQ-002/REQ-012: a screen with no
// recognized live prompt is unknown, so delivery proceeds and the reason is
// recorded rather than refusing.
func TestNudgeUnknownComposerProceeds(t *testing.T) {
	stateDir := t.TempDir()
	fake := faketest.New()
	fake.Formats = map[rex.BlockID]string{attachBlock: "plain output with no prompt"}
	p := draftStarted(t, fake, true, provider.WithNamespace(provider.NewNamespaceForDirs(stateDir)))

	if _, err := p.NudgeReport(context.Background(), activityName, "hello", provider.NudgeModeWait); err != nil {
		t.Fatalf("Nudge with an unknown composer: %v", err)
	}
	if !wroteText(fake) {
		t.Errorf("block ops = %v, want delivery to proceed on an unknown reading", ops(fake))
	}
	path := filepath.Join(stateDir, "diagnostics", strings.ReplaceAll(activityName, ":", "_")+"-nudge-draft-gate.json")
	if _, err := os.Stat(path); err != nil {
		t.Errorf("draft-gate diagnostic: %v, want a recorded unknown reason at %s", err, path)
	}
}

// TestNudgeSecretReadAfterSettleWithholds proves REQ-011: a secret read that
// begins during the settle window still withholds the text at the write
// boundary.
func TestNudgeSecretReadAfterSettleWithholds(t *testing.T) {
	fake := &scriptedInputModeFake{
		Fake: faketest.New(),
		// pre-gate secret check, then the post-settle re-check
		modes: []rex.InputMode{faketest.DefaultInputMode, secretReadMode},
	}
	fake.Formats = map[rex.BlockID]string{attachBlock: "> "}
	opts := []provider.Option{
		provider.WithNudgeConfirmation(20*time.Millisecond, time.Millisecond),
		provider.WithDraftSettleWindow(10 * time.Millisecond),
	}
	p := provider.New("acme", fake, opts...)
	if err := p.StartNew(context.Background(), activityName, provider.Config{Argv: []string{"claude"}}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	fake.BlockCalls = nil
	markAttached(fake.Fake)
	// Start may have probed input_mode; count the nudge's own reads from zero.
	fake.mu.Lock()
	fake.reads = 0
	fake.mu.Unlock()

	_, err := p.NudgeReport(context.Background(), activityName, "hello", provider.NudgeModeWait)
	needOutcome(t, err, "pending_interaction")
	if !errors.Is(err, provider.ErrSecretRead) {
		t.Errorf("error = %v, want it to wrap ErrSecretRead", err)
	}
	if wroteText(fake.Fake) {
		t.Errorf("block ops = %v, want no write into a secret read", ops(fake.Fake))
	}
}

// TestNudgeOrdinaryNeverClearsDraft pins REQ-006: an ordinary nudge never sends
// a clear key. It uses the non-attached path so a delivery happens, and asserts
// the only key pressed is the submit key.
func TestNudgeOrdinaryNeverClearsDraft(t *testing.T) {
	fake := faketest.New()
	fake.Formats = map[rex.BlockID]string{attachBlock: "> half a sentence"}
	p := draftStarted(t, fake, false)

	if _, err := p.NudgeReport(context.Background(), activityName, "hello", provider.NudgeModeWait); err != nil {
		t.Fatalf("Nudge: %v", err)
	}
	for _, sent := range fake.SentKeys {
		for _, key := range sent.Keys {
			switch strings.ToLower(key) {
			case "c-u", "ctrl+u", "^u":
				t.Errorf("ordinary nudge sent the clear key %q: %+v", key, fake.SentKeys)
			}
		}
	}
}
