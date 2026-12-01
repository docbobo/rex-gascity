package provider

import (
	"context"
	"testing"
)

// The gate seam (gate.go). These tests pin what the ladder reads off a gate's
// spec instead of off which gate kind it holds: the points a gate runs at, the
// settle-window flag that adds the post-settle secret re-check, the first-
// attempt cap, and that one gate runs once per point (#239, REQ-002, REQ-011).

// recordGate stands in for a gate and records every call the ladder makes.
type recordGate struct {
	name   string
	points []inputPoint
	waits  bool
	caps   bool

	calls   []gateCall
	capped  int
	outcome gateOutcome
}

func (g *recordGate) spec() gateSpec {
	return gateSpec{name: g.name, points: g.points, waits: g.waits, caps: g.caps}
}

func (g *recordGate) capFirstAttempt(parent context.Context) (context.Context, context.CancelFunc, bool) {
	g.capped++
	ctx, cancel := context.WithCancel(parent)
	return ctx, cancel, true
}

func (g *recordGate) check(_ context.Context, call gateCall) gateOutcome {
	g.calls = append(g.calls, call)
	return g.outcome
}

// TestGateSpecsPublishTheirContract pins each production gate's spec: which
// checks it runs at, whether the ladder re-runs the secret guard after it
// waits, and whether it caps the first attempt's reads.
func TestGateSpecsPublishTheirContract(t *testing.T) {
	draft := composerDraftGate{}.spec()
	if draft.name != checkDraftGate {
		t.Errorf("draft gate name = %q, want %q", draft.name, checkDraftGate)
	}
	if len(draft.points) != 1 || draft.points[0] != inputPreWrite {
		t.Errorf("draft gate points = %v, want [pre-write]", draft.points)
	}
	if !draft.waits {
		t.Error("draft gate must wait a settle window (REQ-011)")
	}
	if draft.caps {
		t.Error("draft gate has no hard stop to cap with")
	}

	dialog := startupDialogGate{}.spec()
	if dialog.name != checkDialog {
		t.Errorf("dialog gate name = %q, want %q", dialog.name, checkDialog)
	}
	want := []inputPoint{inputPreWrite, inputPreResend, inputPreSubmit}
	if len(dialog.points) != len(want) {
		t.Fatalf("dialog gate points = %v, want %v", dialog.points, want)
	}
	for i := range want {
		if dialog.points[i] != want[i] {
			t.Fatalf("dialog gate points = %v, want %v", dialog.points, want)
		}
	}
	if dialog.waits {
		t.Error("dialog gate reads a snapshot, it does not wait (REQ-001)")
	}
	if !dialog.caps {
		t.Error("dialog gate's first attempt runs under its hard stop (REQ-002)")
	}
}

// TestPreInputCheckPreSubmitRunsOnlyTheDialog pins the last point: between the
// write and the submit key only the gate that applies there runs, and no
// secret guard re-runs, because the text is already in the pane and the key
// must still be attempted.
func TestPreInputCheckPreSubmitRunsOnlyTheDialog(t *testing.T) {
	p := &Provider{}
	equalNames(t, names(p, preInputContext{
		point: inputPreSubmit,
		gates: []inputGate{composerDraftGate{}, startupDialogGate{}},
	}), []string{checkDialog})
}

// TestPreInputCheckResendGatePoint pins that a resend's table runs its gate
// rows at the pre-resend point, where seed text may already be on screen: the
// dialog gate runs there and the draft gate, whose spec applies to the first
// write only, does not.
func TestPreInputCheckResendGatePoint(t *testing.T) {
	p := &Provider{}
	draft := &recordGate{name: checkDraftGate, points: []inputPoint{inputPreWrite}, waits: true}
	dialog := &recordGate{name: checkDialog, points: []inputPoint{inputPreWrite, inputPreResend, inputPreSubmit}}
	checks := p.preInputChecks(preInputContext{
		point:     inputPreWrite,
		gatePoint: inputPreResend,
		typed:     true,
		gates:     []inputGate{draft, dialog},
	})
	var got []string
	for _, check := range checks {
		got = append(got, check.name)
	}
	equalNames(t, got, []string{checkText, checkSecret, checkDialog})
	// Run only the gate row: the secret rows read the pane, and this test has
	// no pane.
	for _, check := range checks {
		if check.name == checkDialog {
			if err := check.run(context.Background()); err != nil {
				t.Fatalf("dialog run = %v, want no stop", err)
			}
		}
	}
	if len(draft.calls) != 0 {
		t.Errorf("draft gate ran %d times on a resend, want none", len(draft.calls))
	}
	if len(dialog.calls) != 1 || dialog.calls[0].point != inputPreResend {
		t.Fatalf("dialog calls = %+v, want one at the pre-resend point", dialog.calls)
	}
	if !dialog.calls[0].typed {
		t.Error("a resend's gate call must report typed: the seed may already be on screen")
	}
}

// TestPreInputChecksRunEachGateOnce pins that the table calls a gate at most
// once for one point, however many rows it contributes (the post-settle secret
// re-check shares the gate's outcome).
func TestPreInputChecksRunEachGateOnce(t *testing.T) {
	p := &Provider{}
	first := &recordGate{name: "first", points: []inputPoint{inputPreWrite}, waits: true}
	second := &recordGate{name: "second", points: []inputPoint{inputPreWrite}}
	checks := p.preInputChecks(preInputContext{
		point: inputPreWrite,
		gates: []inputGate{first, second},
	})
	// Run the gate rows only: the secret rows read the pane.
	for _, check := range checks {
		if check.name != "first" && check.name != "second" {
			continue
		}
		if err := check.run(context.Background()); err != nil {
			t.Fatalf("run = %v, want no stop", err)
		}
	}
	if len(first.calls) != 1 || len(second.calls) != 1 {
		t.Fatalf("gate calls = %d and %d, want one each for one point", len(first.calls), len(second.calls))
	}
}

// TestPreInputChecksStopAtTheFirstGate pins that a stopping gate ends the
// sequence: a later gate at the same point does not run.
func TestPreInputChecksStopAtTheFirstGate(t *testing.T) {
	p := &Provider{}
	stop := &recordGate{name: "stop", points: []inputPoint{inputPreWrite}, outcome: gateOutcome{Stop: true}}
	after := &recordGate{name: "after", points: []inputPoint{inputPreWrite}}
	var stopErr error
	for _, check := range p.preInputChecks(preInputContext{point: inputPreWrite, gates: []inputGate{stop, after}}) {
		if check.name != "stop" && check.name != "after" {
			continue
		}
		if err := check.run(context.Background()); err != nil {
			stopErr = err
			break
		}
	}
	if stopErr == nil {
		t.Fatal("a stopping gate returned no error")
	}
	if len(after.calls) != 0 {
		t.Errorf("the gate after the stop ran %d times, want none", len(after.calls))
	}
}

// TestCapFirstAttemptOnlyCapsTheFirstAttemptOfACappingGate pins the hard stop
// (REQ-002): only a gate whose spec caps contributes it, and only on the first
// attempt, so a resend never reads under the expired context.
func TestCapFirstAttemptOnlyCapsTheFirstAttemptOfACappingGate(t *testing.T) {
	parent := context.Background()

	plain := &recordGate{name: "plain", points: []inputPoint{inputPreWrite}}
	ctx, release := capFirstAttempt(parent, []inputGate{plain}, 1)
	release()
	if ctx != parent {
		t.Error("a gate whose spec does not cap changed the attempt's context")
	}
	if plain.capped != 0 {
		t.Errorf("non-capping gate consulted %d times, want none", plain.capped)
	}

	capping := &recordGate{name: "capping", points: []inputPoint{inputPreWrite}, caps: true}
	ctx, release = capFirstAttempt(parent, []inputGate{plain, capping}, 1)
	if capping.capped != 1 {
		t.Errorf("capping gate consulted %d times on the first attempt, want 1", capping.capped)
	}
	if ctx == parent {
		t.Error("the first attempt did not run under the capping gate's context")
	}
	release()

	capping.capped = 0
	ctx, release = capFirstAttempt(parent, []inputGate{capping}, 2)
	release()
	if capping.capped != 0 {
		t.Errorf("capping gate consulted %d times on a resend, want none", capping.capped)
	}
	if ctx != parent {
		t.Error("a resend changed the attempt's context")
	}
}
