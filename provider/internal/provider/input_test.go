package provider_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/docbobo/rex-gascity/internal/provider"
	"github.com/docbobo/rex-gascity/internal/rex"
	"github.com/docbobo/rex-gascity/internal/rex/faketest"
)

// started returns a provider with one agent pane already started, so the input
// ops have a binding to resolve. It returns the fake for assertions.
func started(t *testing.T) (*faketest.Fake, *provider.Provider) {
	t.Helper()
	fake := faketest.New()
	p := provider.New("acme", fake)
	if err := p.StartNew(context.Background(), "Indigo--dog-1", provider.Config{Argv: []string{"claude"}, Env: map[string]string{"GC_RIG": "Indigo"}}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Start now performs a post-launch liveness read; these tests measure the
	// op under test's own Rex calls, so the setup's are cleared.
	fake.BlockCalls = nil
	return fake, p
}

// ops returns the recorded block-method ops in order.
func ops(fake *faketest.Fake) []string {
	got := make([]string, len(fake.BlockCalls))
	for i, c := range fake.BlockCalls {
		got[i] = c.Op
	}
	return got
}

// hasOpsInOrder reports whether want appears in got as a subsequence.
func hasOpsInOrder(got, want []string) bool {
	i := 0
	for _, op := range got {
		if i < len(want) && op == want[i] {
			i++
		}
	}
	return i == len(want)
}

func TestNudgeWritesTextThenSubmits(t *testing.T) {
	fake := faketest.New()
	p := nudgeStarted(t, fake)

	if _, err := p.NudgeReport(context.Background(), "Indigo--dog-1", "hello agent", provider.NudgeModeWait); err != nil {
		t.Fatalf("Nudge: %v", err)
	}

	// The liveness probe and program-status read run first, then the text,
	// then the submit.
	if got, want := ops(fake), []string{"process", "write", "send-key"}; !hasOpsInOrder(got, want) {
		t.Errorf("block ops = %v, want %v in order", got, want)
	}
	if len(fake.SentKeys) != 1 {
		t.Fatalf("send-keys calls = %d, want 1", len(fake.SentKeys))
	}
	sent := fake.SentKeys[0]
	if sent.SessionID != "session:[city] acme" || sent.BlockID != "block:dog-1" {
		t.Errorf("send-keys scope = %s/%s, want session:[city] acme/block:dog-1", sent.SessionID, sent.BlockID)
	}
	if len(sent.Keys) != 1 || sent.Keys[0] != "enter" {
		t.Errorf("submit keys = %v, want [enter]", sent.Keys)
	}
}

func TestNudgeFailsWhenSubmitIsNotDelivered(t *testing.T) {
	fake := faketest.New()
	p := nudgeStarted(t, fake)
	fake.SendKeysErr = errors.New("pane vanished")

	_, err := p.NudgeReport(context.Background(), "Indigo--dog-1", "hello", provider.NudgeModeWait)
	if err == nil {
		t.Fatal("Nudge = nil, want an error when the submit key is not delivered")
	}
	if !strings.Contains(err.Error(), "submit") {
		t.Errorf("error = %q, want it to name the failed submit", err)
	}
	// The text was typed; only the submit failed.
	if got, want := ops(fake), []string{"process", "write", "send-key"}; !hasOpsInOrder(got, want) {
		t.Errorf("block ops = %v, want %v in order", got, want)
	}
}

func TestNudgeTypingFailureSkipsSubmit(t *testing.T) {
	fake := faketest.New()
	p := nudgeStarted(t, fake)
	fake.WriteErr = errors.New("write failed")

	_, err := p.NudgeReport(context.Background(), "Indigo--dog-1", "hello", provider.NudgeModeWait)
	if err == nil {
		t.Fatal("Nudge = nil, want an error when typing fails")
	}
	// Enter must not be sent when the text never landed: the pane would hold a
	// half-typed line.
	if got := ops(fake); !slices.Contains(got, "write") || slices.Contains(got, "send-key") {
		t.Errorf("block ops = %v, want write and no send-key", got)
	}
}

func TestNudgeProcessErrorPassesThrough(t *testing.T) {
	fake, p := started(t)
	fake.ProcessErr = errors.New("rex unreachable")

	_, err := p.NudgeReport(context.Background(), "Indigo--dog-1", "hello", provider.NudgeModeWait)
	if err == nil {
		t.Fatal("Nudge = nil, want the observation error")
	}
	// A transport or observation error is not a missing session: masking it
	// would tell the caller the agent is gone when Rex is merely unreachable.
	if errors.Is(err, provider.ErrSessionNotFound) {
		t.Errorf("error = %v, want the transport error, not ErrSessionNotFound", err)
	}
	if !strings.Contains(err.Error(), "rex unreachable") {
		t.Errorf("error = %q, want it to carry the transport error", err)
	}
}

func TestNudgeEmptyTextIsANoOp(t *testing.T) {
	fake, p := started(t)

	if _, err := p.NudgeReport(context.Background(), "Indigo--dog-1", "", provider.NudgeModeWait); err != nil {
		t.Fatalf("Nudge: %v", err)
	}
	// Nothing to deliver: no liveness probe, no text, no submit.
	if len(fake.BlockCalls) != 0 {
		t.Errorf("block ops = %v, want none", ops(fake))
	}
}

func TestNudgeExitedPaneFails(t *testing.T) {
	fake, p := started(t)
	fake.Processes = map[rex.BlockID]rex.ProcessInfo{
		"block:dog-1": {LastExit: &rex.ExitStatus{ExitCode: 0}},
	}

	_, err := p.NudgeReport(context.Background(), "Indigo--dog-1", "hello", provider.NudgeModeWait)
	if !errors.Is(err, provider.ErrSessionNotFound) {
		t.Fatalf("Nudge error = %v, want ErrSessionNotFound", err)
	}
	if got, want := ops(fake), []string{"process"}; !slices.Equal(got, want) {
		t.Errorf("block ops = %v, want %v (no input to a dead pane)", got, want)
	}
}

func TestNudgeUnknownSessionFails(t *testing.T) {
	fake := faketest.New()
	p := provider.New("acme", fake)

	_, err := p.NudgeReport(context.Background(), "Indigo--ghost", "hello", provider.NudgeModeWait)
	if !errors.Is(err, provider.ErrSessionNotFound) {
		t.Fatalf("Nudge error = %v, want ErrSessionNotFound", err)
	}
}

func TestNudgeClosedPaneFails(t *testing.T) {
	_, p := started(t)
	if err := p.Stop(context.Background(), "Indigo--dog-1"); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	_, err := p.NudgeReport(context.Background(), "Indigo--dog-1", "hello", provider.NudgeModeWait)
	if !errors.Is(err, provider.ErrSessionNotFound) {
		t.Fatalf("Nudge error = %v, want ErrSessionNotFound after the pane closed", err)
	}
}

func TestSendKeysRecordsInputFloor(t *testing.T) {
	fake := faketest.New()
	store := provider.NewMemoryActivityStore()
	p := provider.New("acme", fake, provider.WithActivityStore(store))
	if err := p.StartNew(context.Background(), activityName, provider.Config{Argv: []string{"claude"}}); err != nil {
		t.Fatalf("Start: %v", err)
	}

	if err := p.SendKeys(context.Background(), activityName, "Enter"); err != nil {
		t.Fatalf("SendKeys: %v", err)
	}
	rec, ok := store.Load(activityName)
	if !ok || rec.InputAt.IsZero() {
		t.Fatalf("activity record = %+v ok=%v, want a non-zero input floor", rec, ok)
	}
}

func TestSendKeysTranslatesKeyNames(t *testing.T) {
	fake, p := started(t)

	if err := p.SendKeys(context.Background(), "Indigo--dog-1", "C-c", "Enter", "Up"); err != nil {
		t.Fatalf("SendKeys: %v", err)
	}
	if len(fake.SentKeys) != 1 {
		t.Fatalf("send-keys calls = %d, want 1", len(fake.SentKeys))
	}
	got := fake.SentKeys[0].Keys
	want := []string{"ctrl+c", "enter", "up"}
	if !slices.Equal(got, want) {
		t.Errorf("keys = %v, want %v", got, want)
	}
}

func TestSendKeysRejectsBadKeyBeforeLookup(t *testing.T) {
	fake, p := started(t)

	err := p.SendKeys(context.Background(), "Indigo--dog-1", "!")
	if !errors.Is(err, provider.ErrKeyRejected) {
		t.Fatalf("SendKeys error = %v, want ErrKeyRejected", err)
	}
	// The rejection precedes the pane lookup and any Rex call.
	if len(fake.BlockCalls) != 0 {
		t.Errorf("block ops = %v, want none for a rejected key", ops(fake))
	}
	if len(fake.SentKeys) != 0 {
		t.Errorf("keys sent = %v, want none", fake.SentKeys)
	}
}

func TestSendKeysSplitsLiteralText(t *testing.T) {
	fake, p := started(t)

	if err := p.SendKeys(context.Background(), "Indigo--dog-1", "ok go"); err != nil {
		t.Fatalf("SendKeys: %v", err)
	}
	if len(fake.SentKeys) != 1 {
		t.Fatalf("send-keys calls = %d, want 1", len(fake.SentKeys))
	}
	got := fake.SentKeys[0].Keys
	want := []string{"o", "k", "space", "g", "o"}
	if !slices.Equal(got, want) {
		t.Errorf("keys = %v, want %v", got, want)
	}
}

func TestSendKeysEmptyIsANoOp(t *testing.T) {
	fake, p := started(t)

	if err := p.SendKeys(context.Background(), "Indigo--dog-1"); err != nil {
		t.Fatalf("SendKeys: %v", err)
	}
	if len(fake.BlockCalls) != 0 {
		t.Errorf("block ops = %v, want none for an empty key list", ops(fake))
	}
}

func TestSendKeysExitedPaneFails(t *testing.T) {
	fake, p := started(t)
	fake.Processes = map[rex.BlockID]rex.ProcessInfo{
		"block:dog-1": {LastExit: &rex.ExitStatus{ExitCode: 1}},
	}

	err := p.SendKeys(context.Background(), "Indigo--dog-1", "Enter")
	if !errors.Is(err, provider.ErrSessionNotFound) {
		t.Fatalf("SendKeys error = %v, want ErrSessionNotFound", err)
	}
	if len(fake.SentKeys) != 0 {
		t.Errorf("send-keys calls = %v, want none", fake.SentKeys)
	}
}

// TestSendKeysMissingPaneIsGone pins the typed outcome for a name no pane
// answers to: the RPP word is gone, not a generic failure.
func TestSendKeysMissingPaneIsGone(t *testing.T) {
	p := provider.New("acme", faketest.New())

	err := p.SendKeys(context.Background(), "Indigo--ghost", "Enter")
	got := outcomeOf(t, err)
	if got.Outcome != "gone" {
		t.Errorf("outcome = %q, want gone (detail %q)", got.Outcome, got.Detail)
	}
	if !errors.Is(err, provider.ErrSessionNotFound) {
		t.Errorf("err = %v, want ErrSessionNotFound", err)
	}
}

// TestSendKeysDeadPaneIsGone covers a pane whose program exited: same gone
// outcome as a missing pane.
func TestSendKeysDeadPaneIsGone(t *testing.T) {
	fake, p := started(t)
	fake.Processes = map[rex.BlockID]rex.ProcessInfo{
		"block:dog-1": {LastExit: &rex.ExitStatus{ExitCode: 0}},
	}

	err := p.SendKeys(context.Background(), "Indigo--dog-1", "Enter")
	if got := outcomeOf(t, err); got.Outcome != "gone" {
		t.Errorf("outcome = %q, want gone (detail %q)", got.Outcome, got.Detail)
	}
	if len(fake.SentKeys) != 0 {
		t.Errorf("send-keys calls = %v, want none", fake.SentKeys)
	}
}

// TestSendKeysUnreachableIsUnavailable models a down Rex server during the
// pane lookup: the send was never sent, and the word is unavailable.
func TestSendKeysUnreachableIsUnavailable(t *testing.T) {
	fake := faketest.New()
	fake.ListSessionsErr = rex.ErrUnavailable
	p := provider.New("acme", fake)

	err := p.SendKeys(context.Background(), "Indigo--ghost", "Enter")
	if got := outcomeOf(t, err); got.Outcome != "unavailable" {
		t.Errorf("outcome = %q, want unavailable (detail %q)", got.Outcome, got.Detail)
	}
	if !errors.Is(err, rex.ErrUnavailable) {
		t.Errorf("err = %v, want rex.ErrUnavailable", err)
	}
}

// TestSendKeysPreSendFailureIsNotSent covers a lookup that fails for a reason
// other than an unreachable server before any key is sent.
func TestSendKeysPreSendFailureIsNotSent(t *testing.T) {
	fake := faketest.New()
	fake.ListSessionsErr = errors.New("rex: protocol error")
	p := provider.New("acme", fake)

	err := p.SendKeys(context.Background(), "Indigo--ghost", "Enter")
	if got := outcomeOf(t, err); got.Outcome != "not_sent" {
		t.Errorf("outcome = %q, want not_sent (detail %q)", got.Outcome, got.Detail)
	}
}

// TestSendKeysSendUnavailableIsUnavailable covers a server that is reachable
// for the lookup but gone before the send: no key reached the pane.
func TestSendKeysSendUnavailableIsUnavailable(t *testing.T) {
	fake, p := started(t)
	fake.SendKeysErr = rex.ErrUnavailable

	err := p.SendKeys(context.Background(), "Indigo--dog-1", "Enter")
	if got := outcomeOf(t, err); got.Outcome != "unavailable" {
		t.Errorf("outcome = %q, want unavailable (detail %q)", got.Outcome, got.Detail)
	}
}

// TestSendKeysSendFailureStaysUnknown keeps a post-write failure an exit-1
// error: the key may already have reached the program, so no typed word claims
// it was not sent.
func TestSendKeysSendFailureStaysUnknown(t *testing.T) {
	fake, p := started(t)
	fake.SendKeysErr = errors.New("rex: connection reset")

	err := p.SendKeys(context.Background(), "Indigo--dog-1", "Enter")
	if err == nil {
		t.Fatal("SendKeys = nil, want an unknown-outcome error")
	}
	var outcome *provider.InputOutcomeError
	if errors.As(err, &outcome) {
		t.Errorf("err = %v, want no InputOutcomeError", err)
	}
}

func TestInterruptSendsCtrlC(t *testing.T) {
	fake, p := started(t)

	if err := p.Interrupt(context.Background(), "Indigo--dog-1"); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}
	if len(fake.SentKeys) != 1 {
		t.Fatalf("send-keys calls = %d, want 1", len(fake.SentKeys))
	}
	sent := fake.SentKeys[0]
	if sent.SessionID != "session:[city] acme" || sent.BlockID != "block:dog-1" {
		t.Errorf("interrupt scope = %s/%s, want session:[city] acme/block:dog-1", sent.SessionID, sent.BlockID)
	}
	if len(sent.Keys) != 1 || sent.Keys[0] != "ctrl+c" {
		t.Errorf("interrupt keys = %v, want [ctrl+c]", sent.Keys)
	}
}

func TestInterruptUnknownSessionFails(t *testing.T) {
	fake := faketest.New()
	p := provider.New("acme", fake)

	err := p.Interrupt(context.Background(), "Indigo--ghost")
	if !errors.Is(err, provider.ErrSessionNotFound) {
		t.Fatalf("Interrupt error = %v, want ErrSessionNotFound", err)
	}
	if len(fake.SentKeys) != 0 {
		t.Errorf("send-keys calls = %v, want none", fake.SentKeys)
	}
}

func TestInterruptExitedPaneFails(t *testing.T) {
	fake, p := started(t)
	fake.Processes = map[rex.BlockID]rex.ProcessInfo{
		"block:dog-1": {LastExit: &rex.ExitStatus{ExitCode: 0}},
	}

	err := p.Interrupt(context.Background(), "Indigo--dog-1")
	if !errors.Is(err, provider.ErrSessionNotFound) {
		t.Fatalf("Interrupt error = %v, want ErrSessionNotFound", err)
	}
}

// TestInterruptMissingPaneIsGone pins the typed outcome for a name no pane
// answers to: the RPP word is gone, not a generic failure.
func TestInterruptMissingPaneIsGone(t *testing.T) {
	p := provider.New("acme", faketest.New())

	err := p.Interrupt(context.Background(), "Indigo--ghost")
	got := outcomeOf(t, err)
	if got.Outcome != "gone" {
		t.Errorf("outcome = %q, want gone (detail %q)", got.Outcome, got.Detail)
	}
	if !errors.Is(err, provider.ErrSessionNotFound) {
		t.Errorf("err = %v, want ErrSessionNotFound", err)
	}
}

// TestInterruptDeadPaneIsGone covers a pane whose program exited: same gone
// outcome as a missing pane.
func TestInterruptDeadPaneIsGone(t *testing.T) {
	fake, p := started(t)
	fake.Processes = map[rex.BlockID]rex.ProcessInfo{
		"block:dog-1": {LastExit: &rex.ExitStatus{ExitCode: 0}},
	}

	err := p.Interrupt(context.Background(), "Indigo--dog-1")
	if got := outcomeOf(t, err); got.Outcome != "gone" {
		t.Errorf("outcome = %q, want gone (detail %q)", got.Outcome, got.Detail)
	}
}

// TestInterruptUnreachableIsUnavailable models a down Rex server during the
// pane lookup: the interrupt was never sent, and the word is unavailable.
func TestInterruptUnreachableIsUnavailable(t *testing.T) {
	fake := faketest.New()
	fake.ListSessionsErr = rex.ErrUnavailable
	p := provider.New("acme", fake)

	err := p.Interrupt(context.Background(), "Indigo--ghost")
	if got := outcomeOf(t, err); got.Outcome != "unavailable" {
		t.Errorf("outcome = %q, want unavailable (detail %q)", got.Outcome, got.Detail)
	}
	if !errors.Is(err, rex.ErrUnavailable) {
		t.Errorf("err = %v, want rex.ErrUnavailable", err)
	}
}

// TestInterruptPreSendFailureIsNotSent covers a lookup that fails for a reason
// other than an unreachable server before any key is sent.
func TestInterruptPreSendFailureIsNotSent(t *testing.T) {
	fake := faketest.New()
	fake.ListSessionsErr = errors.New("rex: protocol error")
	p := provider.New("acme", fake)

	err := p.Interrupt(context.Background(), "Indigo--ghost")
	if got := outcomeOf(t, err); got.Outcome != "not_sent" {
		t.Errorf("outcome = %q, want not_sent (detail %q)", got.Outcome, got.Detail)
	}
}

// TestInterruptSendUnavailableIsUnavailable covers a server that is reachable
// for the lookup but gone before the send: no key reached the pane.
func TestInterruptSendUnavailableIsUnavailable(t *testing.T) {
	fake, p := started(t)
	fake.SendKeysErr = rex.ErrUnavailable

	err := p.Interrupt(context.Background(), "Indigo--dog-1")
	if got := outcomeOf(t, err); got.Outcome != "unavailable" {
		t.Errorf("outcome = %q, want unavailable (detail %q)", got.Outcome, got.Detail)
	}
}

// TestInterruptSendFailureStaysUnknown keeps a post-write failure an exit-1
// error: the key may already have reached the program, so no typed word claims
// it was not sent.
func TestInterruptSendFailureStaysUnknown(t *testing.T) {
	fake, p := started(t)
	fake.SendKeysErr = errors.New("rex: connection reset")

	err := p.Interrupt(context.Background(), "Indigo--dog-1")
	if err == nil {
		t.Fatal("Interrupt = nil, want an unknown-outcome error")
	}
	var outcome *provider.InputOutcomeError
	if errors.As(err, &outcome) {
		t.Errorf("err = %v, want no InputOutcomeError", err)
	}
}

// TestInterruptRetriesAfterStaleBlock pins the fix for gcrex-zhlwxns: Rex
// answers not_found to a send aimed at a block that was live a moment before.
// The pane is still live, so interrupt re-resolves it and sends once more
// instead of exiting 1.
func TestInterruptRetriesAfterStaleBlock(t *testing.T) {
	fake, p := started(t)
	fake.SendKeysErrSeq = []error{rex.ErrNotFound, nil}

	if err := p.Interrupt(context.Background(), "Indigo--dog-1"); err != nil {
		t.Fatalf("Interrupt = %v, want nil after the retry", err)
	}
	if len(fake.SentKeys) != 2 {
		t.Fatalf("send-keys calls = %d, want 2 (stale send, then retry)", len(fake.SentKeys))
	}
}

// TestInterruptStaleBlockRetryFailureStaysUnknown: a second not_found is not
// papered over. The retry is one attempt, and its failure keeps the unknown
// (exit 1) outcome because the key may have been pressed.
func TestInterruptStaleBlockRetryFailureStaysUnknown(t *testing.T) {
	fake, p := started(t)
	fake.SendKeysErrSeq = []error{rex.ErrNotFound, rex.ErrNotFound}

	err := p.Interrupt(context.Background(), "Indigo--dog-1")
	if err == nil || !errors.Is(err, rex.ErrNotFound) {
		t.Fatalf("Interrupt = %v, want the not_found error", err)
	}
	var outcome *provider.InputOutcomeError
	if errors.As(err, &outcome) {
		t.Errorf("err = %v, want no InputOutcomeError", err)
	}
	if len(fake.SentKeys) != 2 {
		t.Errorf("send-keys calls = %d, want exactly 2", len(fake.SentKeys))
	}
}

// outcomeOf fails unless err carries a typed input outcome.
func outcomeOf(t *testing.T, err error) *provider.InputOutcomeError {
	t.Helper()
	var outcome *provider.InputOutcomeError
	if !errors.As(err, &outcome) {
		t.Fatalf("err = %v, want *provider.InputOutcomeError", err)
	}
	return outcome
}

// TestSendKeysBadKeyIsRejectedOutcome (#43 REQ-006, E8): an untypable key is
// a typed "rejected" in the provider, still carries the KeyRejectedError, and
// makes no Rex call at all, not even session discovery.
func TestSendKeysBadKeyIsRejectedOutcome(t *testing.T) {
	fake, p := started(t)
	lists, views := fake.ListSessionsCalls, fake.SessionViewCalls

	err := p.SendKeys(context.Background(), "Indigo--dog-1", "!")

	if got := outcomeOf(t, err); got.Outcome != "rejected" {
		t.Errorf("outcome = %q, want rejected (detail %q)", got.Outcome, got.Detail)
	}
	var rejected *provider.KeyRejectedError
	if !errors.As(err, &rejected) {
		t.Errorf("err = %v, want a *KeyRejectedError in the chain", err)
	}
	if fake.ListSessionsCalls != lists || fake.SessionViewCalls != views {
		t.Errorf("lookups = %d list, %d view; want %d, %d (no lookup)",
			fake.ListSessionsCalls, fake.SessionViewCalls, lists, views)
	}
	if len(fake.BlockCalls) != 0 || len(fake.SentKeys) != 0 {
		t.Errorf("block ops = %v, keys = %+v; want none", ops(fake), fake.SentKeys)
	}
}

// TestNudgeMissingPaneIsGoneOutcome (#43 REQ-005, E4): a nudge to an unknown
// name or to a pane whose program exited is a typed "gone" in the provider,
// and still wraps ErrSessionNotFound.
func TestNudgeMissingPaneIsGoneOutcome(t *testing.T) {
	t.Run("unknown name", func(t *testing.T) {
		p := provider.New("acme", faketest.New())
		_, err := p.NudgeReport(context.Background(), "Indigo--ghost", "hello", provider.NudgeModeWait)
		if got := outcomeOf(t, err); got.Outcome != "gone" {
			t.Errorf("outcome = %q, want gone (detail %q)", got.Outcome, got.Detail)
		}
		if !errors.Is(err, provider.ErrSessionNotFound) {
			t.Errorf("err = %v, want ErrSessionNotFound", err)
		}
	})
	t.Run("dead program", func(t *testing.T) {
		fake, p := started(t)
		fake.Processes = map[rex.BlockID]rex.ProcessInfo{
			"block:dog-1": {LastExit: &rex.ExitStatus{ExitCode: 0}},
		}
		_, err := p.NudgeReport(context.Background(), "Indigo--dog-1", "hello", provider.NudgeModeWait)
		if got := outcomeOf(t, err); got.Outcome != "gone" {
			t.Errorf("outcome = %q, want gone (detail %q)", got.Outcome, got.Detail)
		}
		if !errors.Is(err, provider.ErrSessionNotFound) {
			t.Errorf("err = %v, want ErrSessionNotFound", err)
		}
	})
}

// TestNudgeRejectsInvalidUTF8BeforeRex (#43 REQ-003, E1): the in-process
// nudge entry point rejects non-UTF-8 text with a typed "rejected" before any
// Rex call, in either mode, so no pane receives U+FFFD-corrupted text.
func TestNudgeRejectsInvalidUTF8BeforeRex(t *testing.T) {
	const text = "prompt \xff\xfe bytes"
	calls := map[string]func(*provider.Provider) error{
		"NudgeModeWait": func(p *provider.Provider) error {
			_, err := p.NudgeReport(context.Background(), "Indigo--dog-1", text, provider.NudgeModeWait)
			return err
		},
		"NudgeModeImmediate": func(p *provider.Provider) error {
			_, err := p.NudgeReport(context.Background(), "Indigo--dog-1", text, provider.NudgeModeImmediate)
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			fake, p := started(t)
			lists, views := fake.ListSessionsCalls, fake.SessionViewCalls

			err := call(p)

			got := outcomeOf(t, err)
			if got.Outcome != "rejected" {
				t.Errorf("outcome = %q, want rejected", got.Outcome)
			}
			if want := "the nudge text is not UTF-8; nothing was typed"; got.Detail != want {
				t.Errorf("detail = %q, want %q", got.Detail, want)
			}
			if !errors.Is(err, provider.ErrNudgeNotUTF8) {
				t.Errorf("err = %v, want ErrNudgeNotUTF8", err)
			}
			if fake.ListSessionsCalls != lists || fake.SessionViewCalls != views {
				t.Errorf("lookups = %d list, %d view; want %d, %d (no lookup)",
					fake.ListSessionsCalls, fake.SessionViewCalls, lists, views)
			}
			if len(fake.BlockCalls) != 0 || len(fake.SentKeys) != 0 {
				t.Errorf("block ops = %v, keys = %+v; want none", ops(fake), fake.SentKeys)
			}
		})
	}
}
