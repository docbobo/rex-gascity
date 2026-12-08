package provider

import (
	"context"

	"github.com/docbobo/rex-gascity/internal/screen"
)

// IdleState is one point-in-time idle reading of a session, the provider's
// answer to a gc runtime's IdleSnapshotProvider (SnapshotIdle). It is the
// provider half of GCREX-63. It mirrors the
// tri-state contract gc documents for its idle snapshots:
//
//   - IdleStateIdle: the session is at an idle interactive boundary right now
//     (a ready prompt, and no active turn). gc's snapshotHoldFor may then trust
//     the activity clock's quiet verdict.
//   - IdleStateBusy: the agent is working or blocked on an interaction, so the
//     session is not quiet even when its output has aged past the grace window.
//   - IdleStateIndeterminate: the observation was made but matched neither, so
//     it is evidence of neither. gc falls back to the signal it would use
//     without a snapshot (gc runtime.ErrIdleIndeterminate).
//
// A reading that could not be made is an error, never an IdleState; callers must
// not read an error as idle (gc runtime.IdleSnapshotProvider: a session that
// has gone away is reported as an error, not as idle).
type IdleState string

const (
	IdleStateIdle          IdleState = "idle"
	IdleStateBusy          IdleState = "busy"
	IdleStateIndeterminate IdleState = "indeterminate"
)

// IdleSnapshot reports, in a single non-blocking observation, whether a session
// is at an idle interactive boundary now. It prefers the newest program_status
// record the pane program reports (the same data get-last-activity and nudge
// gating read): idle is IdleStateIdle, working and blocked are IdleStateBusy,
// and any other state (done, error) is IdleStateIndeterminate because it is not
// a safe idle boundary. With no record it classifies the rendered pane: a
// busy-indicator line is IdleStateBusy, a startup dialog is
// IdleStateIndeterminate, a ready glyph at the composer row is IdleStateIdle,
// and anything else is IdleStateIndeterminate. A ready glyph with draft text
// after it is still IdleStateIdle: this asks whether the pane is at an idle
// boundary, not whether the composer is empty (the attached-draft gate is
// screen.PhaseComposer). That acceptance is not unconditional, because the
// pane classifier checks the busy indicators before the ready glyph: text that
// reads as a busy marker wins, so a footer reading "esc to interrupt" is
// IdleStateBusy rather than IdleStateIdle.
//
// A session that is not there is ErrSessionNotFound, and a failed program-status
// or pane read is returned as-is: a failed read is never reported as idle.
func (p *Provider) IdleSnapshot(ctx context.Context, name string) (IdleState, error) {
	binding, ok, err := p.binder.Resolve(ctx, ResolveRequest{Name: SessionName(name), Mode: ResolveFresh})
	if err != nil {
		return "", err
	}
	if !ok {
		return "", ErrSessionNotFound
	}

	snap, err := p.programStatusSnapshot(ctx, p.client, binding)
	if err != nil {
		return "", err
	}
	verdict, err := idleVerdict(p.observePane(ctx, binding, snap))
	if err != nil {
		return "", err
	}
	switch verdict {
	case screen.Ready:
		return IdleStateIdle, nil
	case screen.Busy:
		return IdleStateBusy, nil
	default:
		return IdleStateIndeterminate, nil
	}
}
