package provider

import (
	"context"
)

// The gate seam. A gate is a check the delivery ladder runs before one input
// call: the ladder knows a gate by its static contract (gateSpec), tells it
// where the input call sits (gateCall), and acts on one answer (gateOutcome).
// Two production gates cross it: the attached-only composer draft gate
// (composerDraftGate) and the startup dialog gate (startupDialogGate).
//
// The seam exists because the two gate kinds drifted apart: the draft gate was
// a bool field consumed as a positional argument, the dialog gate an interface
// value checked ad hoc in the ladder. Everything the ladder used to infer from
// which one it held — which points a gate runs at, which gate waits a settle
// window, which gate caps the first attempt's reads — is now on the spec, where
// the pre-input order table reads it (#239).
//
// Deliberately not exposed: which dependency a gate reads (screen tail,
// attachment, composer), the settle-window duration, and the dialog watch's
// sighting state. The caller supplies gates and nothing else.

// gateSpec is a gate's static contract: the check name the order table
// publishes, the ladder points it runs at, and the two facts the ladder needs
// before it runs the gate.
type gateSpec struct {
	// name is the check name preInputChecks publishes for this gate.
	name string
	// points are the ladder points the gate runs at.
	points []inputPoint

	// waits marks a gate that pauses for a settle window. After it returns
	// Waited, the table runs the secret guard again (REQ-011).
	waits bool
	// caps marks a gate whose first-attempt reads run under its hard stop
	// (REQ-002).
	caps bool
}

// appliesAt reports whether the gate runs at point.
func (s gateSpec) appliesAt(point inputPoint) bool {
	return containsPoint(s.points, point)
}

func containsPoint(points []inputPoint, point inputPoint) bool {
	for _, p := range points {
		if p == point {
			return true
		}
	}
	return false
}

// gateCall is what a gate is told before one input call.
type gateCall struct {
	// point is the ladder position the gate is running at.
	point inputPoint
	// typed reports that seed text may already be on screen, so a match may be
	// the seed's echo.
	typed bool
	// binding is the pane the gate reads.
	binding Binding
}

// gateOutcome is one gate's answer.
type gateOutcome struct {
	// Stop refuses this input call.
	Stop bool
	// Waited reports that the gate paused for its settle window.
	Waited bool
	// Reason is a diagnostic to record (empty when there is nothing to record).
	Reason string
	// Dialog is the startup dialog's stop, mapped to startup readiness.
	Dialog *startupGateStop
}

// stopError is the ladder's error for a stopping gate. The dialog gate reports
// its typed startup stop; the draft gate reports the busy-word refusal.
func (o gateOutcome) stopError() error {
	if o.Dialog != nil {
		return o.Dialog
	}
	return draftRefusalError{}
}

// inputGate is what the ladder knows about a gate. A gate never types; a failed
// read fails open except for the dialog gate after a sighting; a stop is
// reported, not returned as a bare error; check is called at most once for one
// point of one attempt.
type inputGate interface {
	spec() gateSpec
	capFirstAttempt(parent context.Context) (context.Context, context.CancelFunc, bool)
	check(ctx context.Context, call gateCall) gateOutcome
}

// composerDraftGate is the production adapter for the attached-only composer
// draft gate. It wraps guardComposerDraft unchanged: a draft on an attached
// pane stops a typed attempt with the busy-word refusal, a settle window
// catches a person who starts typing as delivery begins, and an empty or
// unrecognized composer proceeds (ADR-0022, ADR-0025, ADR-0039).
type composerDraftGate struct {
	p *Provider
	b Binding
}

func (g composerDraftGate) spec() gateSpec {
	return gateSpec{
		name:   checkDraftGate,
		points: []inputPoint{inputPreWrite},
		waits:  true,
	}
}

// capFirstAttempt never caps: the draft gate has no hard stop. It answers
// false so the ladder keeps the caller's context.
func (g composerDraftGate) capFirstAttempt(parent context.Context) (context.Context, context.CancelFunc, bool) {
	return parent, func() {}, false
}

func (g composerDraftGate) check(ctx context.Context, call gateCall) gateOutcome {
	out := g.p.guardComposerDraft(ctx, call.binding)
	if out.Reason != "" {
		g.p.recordDraftGate(call.binding, out.Reason)
	}
	return out
}
