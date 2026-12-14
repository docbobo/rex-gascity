package provider

import (
	"context"
	"slices"

	"github.com/docbobo/rex-gascity/internal/rex"
)

// attachmentSource answers the two facts attachment needs: the session's
// structure and its client list. *rex.Client (a mutating caller) and *opViews
// (a read-only observation) both satisfy it, so the kill and the draft gate
// keep reading live while IsAttached may answer from the document.
type attachmentSource interface {
	SessionView(context.Context, rex.SessionID) (rex.SessionView, error)
	ListClients(context.Context, rex.SessionID) ([]rex.ClientInfo, error)
}

// IsAttached reports whether a human is watching the agent's pane. Attachment
// has the two halves gc's own model implies. The session half is the block's
// claim: its view owner is the client the block is displayed for, and is empty
// when the app never showed the box even though the app is attached to the
// session. The block half is the pane's window being the session's active
// window.
//
// An app client that does not own the block is not watching it. A client kind we
// cannot classify answers true, because gc reads any is-attached error as "not
// attached" (fail-open) and must not close a pane a human may be watching. A
// stale owner no longer in the client list also answers true: ownership is a
// last-requested claim, not a heartbeat, so it errs toward true. A Rex transport
// error is returned as is, so the op exits non-zero rather than answering false.
func (p *Provider) IsAttached(ctx context.Context, name string) (bool, error) {
	views := p.readObservationViews()
	binding, ok, err := p.binder.ResolveObserved(ctx, ResolveRequest{Name: SessionName(name), Mode: ResolveFresh}, views)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, nil
	}
	// The read resolved the session this city holds: if no fresh document
	// answers it, start the listener for exactly that session (D7, REQ-001).
	p.maybeSpawnListener(ctx, binding.SessionID)
	return p.attached(ctx, binding, views)
}

// attached reports whether a human is watching one exact binding's pane. It is
// IsAttached without the resolve, so kill-object can check the object it has
// already identified instead of whichever box a fresh resolve would return.
// src is the attachment source: the observation's memo for IsAttached, the raw
// client for KillObject and the draft gate, whose reads must stay fresh
// (ADR-0039). A memo with a known client list answers without a live call; a
// null list promotes it, so the view read below is live too.
func (p *Provider) attached(ctx context.Context, binding Binding, src attachmentSource) (bool, error) {
	clients, err := src.ListClients(ctx, binding.SessionID)
	if err != nil {
		return false, err
	}
	hasApp := false
	for _, c := range clients {
		switch c.Kind {
		case "app":
			hasApp = true
		case "cli", "peer":
		default:
			// We cannot classify this client, so we cannot tell whether a
			// human is watching. gc reads any is-attached error as "not
			// attached" (fail-open) and then lets config-drift restart,
			// progress-stall recycle and the drain-ack escalation kill
			// proceed, so answer true instead.
			return true, nil
		}
	}
	if !hasApp {
		return false, nil
	}
	view, err := src.SessionView(ctx, binding.SessionID)
	if err != nil {
		return false, err
	}
	// The pane may have moved since the binding recorded its window; attachment
	// is about where the block is shown now, so read the live location.
	window, present := blockWindow(view, binding.BlockID)
	if !present {
		return false, nil
	}
	owner := blockOwner(view, binding.BlockID)
	if owner == "" {
		return false, nil
	}
	kind, found := "", false
	for _, c := range clients {
		if c.ID == owner {
			kind, found = c.Kind, true
			break
		}
	}
	switch {
	case !found:
		return true, nil
	case kind == "app":
	case kind == "cli" || kind == "peer":
		return false, nil
	default:
		return true, nil
	}
	return window == view.ActiveWindowID, nil
}

// blockWindow returns the window currently holding blockID.
func blockWindow(view rex.SessionView, blockID rex.BlockID) (rex.WindowID, bool) {
	for _, w := range view.Windows {
		if slices.ContainsFunc(w.Blocks, func(b rex.Block) bool { return b.ID == blockID }) {
			return w.ID, true
		}
	}
	return "", false
}

// blockOwner returns the client the block is displayed for, empty when the view
// does not hold the block or no client has displayed it.
func blockOwner(view rex.SessionView, blockID rex.BlockID) string {
	for _, w := range view.Windows {
		for _, b := range w.Blocks {
			if b.ID == blockID {
				return b.Owner
			}
		}
	}
	return ""
}

// watchesAgent reports whether the agent's rig tab is the active window and
// still holds the agent's block. Rex has one server-side active window, and a
// rig tab tiles its agents as panes, so a human watching the rig's tab sees
// every pane in it. The focused block of an inactive tab is not attachment:
// that pane is not visible. A window or block gone from view is false.
func watchesAgent(view rex.SessionView, b Binding) bool {
	if view.ActiveWindowID != b.WindowID {
		return false
	}
	for _, w := range view.Windows {
		if w.ID == b.WindowID {
			return slices.ContainsFunc(w.Blocks, func(blk rex.Block) bool { return blk.ID == b.BlockID })
		}
	}
	return false
}
