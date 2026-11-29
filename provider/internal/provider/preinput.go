package provider

import (
	"context"
	"fmt"
)

// The pre-input check sequence (#239). One table lists the checks the
// delivery ladder runs before a pane receives input, and one function builds
// the run for a point. Both entry points into the ladder — the resend loop
// (deliverPaneText) and deliverPaneTextOnce — take their order from here, so
// it is written once. preinput_check_order_test.go pins the order, so moving
// a check (as a6f7d5b, 8f5c9b0, 11af6ce and 94d387e each did silently) is a
// test failure.
//
// The order is unchanged from the inline version it replaces: text, pool
// claim, the Wait-mode busy gate, the secret guard, the draft gate (and the
// post-settle secret re-check, which runs only when the gate waited); after
// the first write, only the secret guard runs again before the key.

// inputPoint names where in the ladder a check sequence runs. Pre-write feeds
// deliverPaneTextOnce; pre-resend is the resend loop's check before the clear
// key (late-turn read, then secret, then dialog). There is no point between
// the write and the submit key: #239 keeps that step's behavior, and a table
// entry for it would be a second source of policy rather than a refactor.
type inputPoint int

const (
	// inputPreWrite is before the text is typed into the pane.
	inputPreWrite inputPoint = iota + 1
	// inputPreResend is before the clear key of a resend.
	inputPreResend
)

// String names the point for a test name or an error.
func (p inputPoint) String() string {
	switch p {
	case inputPreWrite:
		return "pre-write"
	case inputPreResend:
		return "pre-resend"
	default:
		return fmt.Sprintf("inputPoint(%d)", int(p))
	}
}

// Check names, in the order they run. Tests pin these.
const (
	checkText      = "text"
	checkPoolClaim = "pool-claim"
	checkBusyGate  = "busy-gate"
	checkSecret    = "secret"
	checkDraftGate = "draft-gate"
	checkDialog    = "dialog"
)

// inputCheck is one step of the sequence: a name the tests pin and the
// function that performs it. The run is bound in preInputChecks, which closes
// over the caller's arguments, so this file stays a description of order and
// each check keeps its existing body and error wrap. A run that returns a
// non-nil error stops the sequence.
type inputCheck struct {
	name string
	run  func(context.Context) error
}

// preInputContext carries the arguments a check needs, plus the facts that
// decide which checks a point runs. Its zero value is the ordinary, ungated,
// non-Wait nudge.
type preInputContext struct {
	// point is the ladder position the sequence runs at.
	point inputPoint
	// text is the text to type; name is the pane name for error messages.
	text string
	name string
	// binding is the pane the checks read (the secret guard).
	binding Binding
	// readCtx is the context the checks' reads use (the hard-stopped ctx on a
	// first attempt after a dialog sighting, ctx otherwise).
	readCtx context.Context
	// waitMode runs the Wait-mode busy gate (working/blocked).
	waitMode bool
	// guardDraft runs the attached-only composer-draft gate. Its outcome
	// decides whether the check after it re-runs the secret guard (REQ-011).
	guardDraft bool
	// poolClaim gates the text check: a claim nudge is refused before it is
	// typed.
	poolClaim bool
	// gate runs the caller's startup dialog check; typed says a seed may
	// already be on screen, so a match may be its echo. On a resend, a stop
	// outranks a parent cancel.
	gate  inputGate
	typed bool
}

// preInputChecks builds the checks for c.point in order, binding each name to
// its run.
func (p *Provider) preInputChecks(c preInputContext) []inputCheck {
	secret := func(ctx context.Context) error {
		if !p.readingSecret(c.readCtx, c.binding) {
			return nil
		}
		return fmt.Errorf("%w: %s (input_mode canonical, echo off)", ErrSecretRead, c.name)
	}
	// The draft gate runs inside the sequence, after the first secret check,
	// and keeps its outcome so the check after it knows whether the gate
	// waited a settle window. Both closures share the one outcome, so the
	// screen is sampled once (REQ-002, REQ-011).
	var draft draftGateOutcome
	draftGate := func(context.Context) error {
		draft = p.guardComposerDraft(c.readCtx, c.binding)
		if draft.Reason != "" {
			p.recordDraftGate(c.binding, draft.Reason)
		}
		if draft.Refused {
			return draftRefusalError{}
		}
		return nil
	}
	// A gate that waited a settle window re-runs the secret guard, so a
	// password prompt that appeared during the pause still withholds the text
	// (REQ-011). A gate that answered at once keeps its single check.
	postSettleSecret := func(ctx context.Context) error {
		if !draft.Waited {
			return nil
		}
		return secret(ctx)
	}
	switch c.point {
	case inputPreWrite:
		// The UTF-8 check runs for every caller: startup delivery enters
		// without a NudgeReport, so no caller can type corrupted text.
		checks := []inputCheck{{
			name: checkText,
			run:  func(context.Context) error { return checkNudgeText(c.text) },
		}}
		if c.poolClaim {
			checks = append(checks, inputCheck{name: checkPoolClaim})
		}
		if c.waitMode {
			// The caller runs the busy gate itself (a blocked pane reports its
			// kind before the run), so this step carries the name and order.
			checks = append(checks, inputCheck{name: checkBusyGate})
		}
		checks = append(checks, inputCheck{name: checkSecret, run: secret})
		if c.guardDraft {
			checks = append(checks, inputCheck{name: checkDraftGate, run: draftGate})
			checks = append(checks, inputCheck{name: checkSecret, run: postSettleSecret})
		}
		return checks
	case inputPreResend:
		// The existing order is the secret guard and then the dialog check
		// before the clear key (#48, REQ-001); the late-turn read ran before.
		checks := []inputCheck{{name: checkSecret, run: secret}}
		if c.gate != nil {
			checks = append(checks, inputCheck{name: checkDialog, run: func(ctx context.Context) error {
				if stop := c.gate.check(ctx, gatePreResend, c.typed); stop != nil {
					return stop
				}
				return nil
			}})
		}
		return checks
	default:
		return nil
	}
}

// runInputChecks runs the sequence and returns the first stop. The checks
// share one ctx per run, so a caller passes the context its point uses.
func (p *Provider) runInputChecks(ctx context.Context, checks []inputCheck) error {
	for _, c := range checks {
		if c.run == nil {
			continue
		}
		if err := c.run(ctx); err != nil {
			return err
		}
	}
	return nil
}
