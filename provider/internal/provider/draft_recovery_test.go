package provider

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/docbobo/rex-gascity/internal/rex"
	"github.com/docbobo/rex-gascity/internal/rex/faketest"
)

// attachForDraftTest makes the fake report a human watching b's pane, which is
// what the attached-only draft gate reads.
func attachForDraftTest(fake *faketest.Fake, b rex.BlockID) {
	fake.Clients = []rex.ClientInfo{{ID: "c1", Kind: "app", Name: "Rex"}}
	for i := range fake.View.Windows {
		for j := range fake.View.Windows[i].Blocks {
			if fake.View.Windows[i].Blocks[j].ID == b {
				fake.View.Windows[i].Blocks[j].Owner = "c1"
			}
		}
	}
	if len(fake.View.Windows) > 0 {
		fake.View.ActiveWindowID = fake.View.Windows[0].ID
	}
}

// TestEnterOnlyRecoveryIgnoresComposerDraftRefusal pins the other half of the
// pre-write guard's scope: a composer-draft refusal must not stop an
// Enter-only recovery, because the draft the gate reports is the seed the
// first write already left in the pane and the recovery Enter is what submits
// it. A secret read, by contrast, stops every attempt (see
// TestStartupRecoveryStopsWhenPreWriteSeesSecretRead).
func TestEnterOnlyRecoveryIgnoresComposerDraftRefusal(t *testing.T) {
	ctx := context.Background()
	fake := faketest.New()
	drafted := false
	fake.FormatFunc = func(rex.BlockID) string {
		if drafted {
			return "> hello agent"
		}
		return "> "
	}
	fake.ProgramStatusFunc = func(rex.BlockID) rex.ProgramStatus {
		return rex.ProgramStatus{Records: []rex.ProgramStatusRecord{{State: "idle"}}}
	}
	fake.WriteFunc = func(rex.SessionID, rex.BlockID, string) { drafted = true }
	p := New("acme", fake,
		WithNamespace(NewNamespaceForDirs(t.TempDir())),
		WithNudgeConfirmation(20*time.Millisecond, time.Millisecond),
		WithDraftSettleWindow(10*time.Millisecond),
	)
	// New already applies defaultNudgeConfig() before the options, and it also
	// wires claimProbe to the live-claim probe. Never reassign p.nudge here: the
	// reset would discard the short timings above and nil the probe that
	// pane_delivery.go consults.
	if got := p.nudge.draftSettleWindow; got != 10*time.Millisecond {
		t.Errorf("draft settle window = %v, want the 10ms option to stay in effect", got)
	}
	if got := p.nudge.nudgeConfirmWindow; got != 20*time.Millisecond {
		t.Errorf("nudge confirm window = %v, want the 20ms option to stay in effect", got)
	}
	if p.nudge.claimProbe == nil {
		t.Error("claimProbe = nil, want the probe New wires to probeLiveClaim")
	}
	if err := p.StartNew(ctx, "Indigo--dog-1", Config{Argv: []string{"claude"}}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	bd, ok, err := p.Binding("Indigo--dog-1")
	if err != nil || !ok {
		t.Fatalf("binding after Start: ok=%v err=%v", ok, err)
	}
	attachForDraftTest(fake, bd.BlockID)

	res := p.deliverPaneText(ctx, paneTextRequest{
		Binding:       bd,
		Text:          "hello agent",
		Mode:          NudgeModeImmediate,
		Backoffs:      []time.Duration{time.Millisecond},
		MaxRecoveries: 1,
		Gates:         []inputGate{composerDraftGate{p: p, b: bd}},
	})
	if res.Err != nil {
		t.Fatalf("deliver: %v, want the recovery to complete", res.Err)
	}
	enters := 0
	for _, sent := range fake.SentKeys {
		if slices.Equal(sent.Keys, []string{"enter"}) {
			enters++
		}
	}
	if enters != 2 {
		t.Errorf("enter presses = %d, want 2 (the first submit and the recovery)", enters)
	}
}
