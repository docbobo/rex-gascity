package provider

import (
	"github.com/docbobo/rex-gascity/internal/listenerstate"
	"github.com/docbobo/rex-gascity/internal/rex"
)

// listenerSnapshot is one accepted listener document, converted once per
// observation. It answers only what the document carries: the session structure
// a session.view reply would, and the process state of a pane the document last
// saw running.
type listenerSnapshot struct{ st listenerstate.State }

// paneLifeSource is the one-method seam the Binder consults before it launches
// a process read. *opViews is its only implementation: with a snapshot it
// answers the panes the document vouches for, and a live memo answers nothing.
// Holding only this method means a mutating path (which passes the client)
// cannot accidentally route a liveness question through it.
type paneLifeSource interface {
	cachedRunningLife(sid rex.SessionID, block rex.BlockID) (paneLife, bool)
}

// view answers sid as session.view would. A session the document does not hold
// is rex.ErrNotFound, the same answer a live read gives for a session Rex no
// longer knows, so the resolve classifies both identically.
//
// Only the fields the three observations read are mapped: stillBound
// (binding.go) reads the session Label, window ID/Label and block ID/Label;
// blockWindow/blockOwner (attach.go) read window ID and block ID/Owner;
// watchesAgent reads ActiveWindowID. Rex.Block.Rect is not read by any of them
// and stays zero.
func (s *listenerSnapshot) view(sid rex.SessionID) (rex.SessionView, error) {
	session, ok := s.st.Sessions[string(sid)]
	if !ok {
		return rex.SessionView{}, rex.ErrNotFound
	}
	view := rex.SessionView{
		SessionID:      sid,
		Label:          session.Label,
		ActiveWindowID: rex.WindowID(session.ActiveWindowID),
		Revision:       session.Revision,
	}
	for _, w := range session.Windows {
		window := rex.Window{
			ID:             rex.WindowID(w.WindowID),
			Label:          w.Label,
			FocusedBlockID: rex.BlockID(w.FocusedBlockID),
		}
		for _, layer := range w.Layers {
			for _, b := range layer.Blocks {
				window.Blocks = append(window.Blocks, rex.Block{
					ID:    rex.BlockID(b.BlockID),
					Label: b.Label,
					Owner: b.Owner,
				})
			}
		}
		view.Windows = append(view.Windows, window)
	}
	return view, nil
}

// runningLife answers the pane's process state, and only when the document says
// the program is still running (plan decision D1). No block, a last exit, or an
// empty process snapshot answers false, so the caller reads live; a cached
// "not running" is never used to drive a liveness decision.
func (s *listenerSnapshot) runningLife(sid rex.SessionID, block rex.BlockID) (paneLife, bool) {
	entry, ok := s.st.Blocks[string(block)]
	if !ok {
		return paneLife{}, false
	}
	if entry.Process.LastExit != nil {
		return paneLife{}, false
	}
	if entry.Process.Foreground == nil && len(entry.Process.Ancestors) == 0 {
		// The snapshot holds no process at all: it proves nothing.
		return paneLife{}, false
	}
	return paneLife{
		sid:   sid,
		block: block,
		state: paneRunning,
		info:  processInfoFrom(entry.Process),
	}, true
}

// processInfoFrom maps the document's process snapshot onto the Rex type. The
// fields the document does not hold (User, UserID, Cwd, Script) stay zero;
// alive() and reported() read only PID and Name (panelive.go), so no answer
// changes.
func processInfoFrom(p listenerstate.Process) rex.ProcessInfo {
	var info rex.ProcessInfo
	if p.Foreground != nil {
		info.Foreground = processFrom(*p.Foreground)
	}
	for _, a := range p.Ancestors {
		info.Ancestors = append(info.Ancestors, *processFrom(a))
	}
	if p.LastExit != nil {
		info.LastExit = &rex.ExitStatus{ExitCode: int(p.LastExit.ExitCode), Error: p.LastExit.Error}
	}
	return info
}

// processFrom maps one process in the snapshot.
func processFrom(p listenerstate.ProcInfo) *rex.Process {
	return &rex.Process{
		PID:   int(p.PID),
		Name:  p.Name,
		Path:  p.Path,
		Argv0: p.Argv0,
	}
}
