package provider

import (
	"context"
	"errors"
	"testing"
)

// Pre-input check order (#239). The delivery ladder used to write its check
// order twice, inline in deliverPaneText and deliverPaneTextOnce. These tests
// pin the one table that replaces them: which checks a ladder point runs, in
// which order, so a reordering is a test failure rather than a silent
// behavior change (a6f7d5b, 8f5c9b0, 11af6ce, 94d387e each moved them).

// stubGate stands in for the startup dialog gate so the dialog step in the
// pre-write and pre-resend orders is listed.
type stubGate struct{}

func (stubGate) spec() gateSpec {
	return gateSpec{name: checkDialog, points: []inputPoint{inputPreWrite, inputPreResend, inputPreSubmit}, caps: true}
}

func (stubGate) capFirstAttempt(parent context.Context) (context.Context, context.CancelFunc, bool) {
	ctx, cancel := context.WithCancel(parent)
	return ctx, cancel, false
}

func (stubGate) check(context.Context, gateCall) gateOutcome { return gateOutcome{} }

// names returns the checks a context builds, in order.
func names(p *Provider, c preInputContext) []string {
	var out []string
	for _, check := range p.preInputChecks(c) {
		out = append(out, check.name)
	}
	return out
}

func equalNames(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("checks = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("check %d = %q, want %q (full order %v)", i, got[i], want[i], got)
		}
	}
}

// TestPreInputCheckOrder pins the ladder: the checks before a pane receives
// input, per point, in the order they run.
func TestPreInputCheckOrder(t *testing.T) {
	p := &Provider{}
	cases := []struct {
		point inputPoint
		want  []string
	}{
		// The first write runs every pre-input check, with the secret guard
		// once on either side of the draft gate (REQ-011) and the dialog gate
		// reading right before the write (REQ-001).
		{inputPreWrite, []string{
			checkText,
			checkPoolClaim,
			checkBusyGate,
			checkSecret,
			checkDraftGate,
			checkSecret,
			checkDialog,
		}},
		// Before a resend's clear key: the late-turn read has already run, then
		// the secret guard, then the dialog gate (#48, REQ-001).
		{inputPreResend, []string{
			checkSecret,
			checkDialog,
		}},
	}

	for _, c := range cases {
		t.Run(c.point.String(), func(t *testing.T) {
			equalNames(t, names(p, preInputContext{
				point:     c.point,
				waitMode:  true,
				poolClaim: true,
				gates:     []inputGate{composerDraftGate{}, stubGate{}},
			}), c.want)
		})
	}
}

// TestPreInputCheckSecretRunsAfterDraftSettle pins the REQ-011 ordering: on
// the first write the secret guard runs once before the draft gate and again
// after its settle window, so a password prompt that appears during the pause
// still withholds the text.
func TestPreInputCheckSecretRunsAfterDraftSettle(t *testing.T) {
	p := &Provider{}
	var secretAt []int
	draftAt := -1
	for i, check := range p.preInputChecks(preInputContext{
		point: inputPreWrite,
		gates: []inputGate{composerDraftGate{}},
	}) {
		switch check.name {
		case checkSecret:
			secretAt = append(secretAt, i)
		case checkDraftGate:
			draftAt = i
		}
	}
	if len(secretAt) != 2 {
		t.Fatalf("secret guard ran %d times, want twice on the first write (at %v)", len(secretAt), secretAt)
	}
	if draftAt < 0 {
		t.Fatal("draft gate not in the pre-write order")
	}
	if secretAt[0] >= draftAt || draftAt >= secretAt[1] {
		t.Fatalf("secret guard positions %v around draft gate %d: want one before and one after", secretAt, draftAt)
	}
}

// TestPreInputCheckSkipsWhatThePointDoesNotNeed pins that a flag a caller
// does not set removes only its own check, not its neighbours.
func TestPreInputCheckSkipsWhatThePointDoesNotNeed(t *testing.T) {
	p := &Provider{}
	// An ordinary nudge with the draft guard: no claim, no Wait gate, no
	// dialog gate.
	equalNames(t, names(p, preInputContext{point: inputPreWrite, gates: []inputGate{composerDraftGate{}}}),
		[]string{checkText, checkSecret, checkDraftGate, checkSecret})
	// Without the draft guard: text and the secret guard only.
	equalNames(t, names(p, preInputContext{point: inputPreWrite}),
		[]string{checkText, checkSecret})
	// A resend with no startup gate skips the dialog check.
	equalNames(t, names(p, preInputContext{point: inputPreResend}),
		[]string{checkSecret})
}

// TestPreInputCheckTableIsTotal pins that the unconditional path always
// starts with the text check and that every listed run is set.
func TestPreInputCheckTableIsTotal(t *testing.T) {
	p := &Provider{}
	checks := p.preInputChecks(preInputContext{point: inputPreWrite})
	if len(checks) == 0 || checks[0].name != checkText {
		t.Fatalf("first unconditional check = %v, want the text check", checks)
	}
	for _, check := range checks {
		if check.run == nil && check.name != checkBusyGate && check.name != checkDraftGate {
			t.Errorf("check %q has a nil run outside the caller-run busy/draft gates", check.name)
		}
	}
}

// TestRunInputChecksStopsAtFirstError pins that the sequence stops at the
// first failing check and returns its error as typed, so the caller's
// classifyInput mapping runs once on the table's result.
func TestRunInputChecksStopsAtFirstError(t *testing.T) {
	sentinel := errors.New("stop")
	ran := false
	p := &Provider{}
	err := p.runInputChecks(context.Background(), []inputCheck{
		{name: "first", run: func(context.Context) error { return sentinel }},
		{name: "second", run: func(context.Context) error { ran = true; return nil }},
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want the sentinel through", err)
	}
	if ran {
		t.Fatal("a later check ran after the first stopped the sequence")
	}
}
