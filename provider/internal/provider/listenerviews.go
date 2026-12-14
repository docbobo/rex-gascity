package provider

import (
	"fmt"
	"os"
	"sync"
	"time"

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
		in := rex.WindowInput{
			ID:             rex.WindowID(w.WindowID),
			Label:          w.Label,
			FocusedBlockID: rex.BlockID(w.FocusedBlockID),
		}
		for _, layer := range w.Layers {
			blocks := make([]rex.BlockInput, 0, len(layer.Blocks))
			for _, b := range layer.Blocks {
				blocks = append(blocks, rex.BlockInput{
					ID:    rex.BlockID(b.BlockID),
					Label: b.Label,
					Owner: b.Owner,
				})
			}
			in.Layers = append(in.Layers, rex.LayerInput{Blocks: blocks})
		}
		view.Windows = append(view.Windows, rex.BuildWindow(in))
	}
	return view, nil
}

// clients answers the session's client list as session.list_clients would.
// ok is false when the document holds no such session or its clients field is
// null (a failed or not-yet-run read), so the caller reads live. A non-nil
// empty slice is a definite "no clients", which answers without a live call.
func (s *listenerSnapshot) clients(sid rex.SessionID) ([]rex.ClientInfo, bool) {
	session, ok := s.st.Sessions[string(sid)]
	if !ok || session.Clients == nil {
		return nil, false
	}
	clients := make([]rex.ClientInfo, 0, len(*session.Clients))
	for _, c := range *session.Clients {
		clients = append(clients, rex.ClientInfo{ID: c.ID, Kind: c.Kind})
	}
	return clients, true
}

// programStatus answers the block's program-status records as
// block.method program_status would, with a null updated_at mapped to the zero
// time reduceProgramStatus already handles. ok is false for a missing block
// entry or a null program_status field, so the caller reads live; an empty
// non-nil slice is a successful read that found no records.
func (s *listenerSnapshot) programStatus(block rex.BlockID) ([]rex.ProgramStatusRecord, bool) {
	entry, ok := s.st.Blocks[string(block)]
	if !ok || entry.ProgramStatus == nil {
		return nil, false
	}
	records := make([]rex.ProgramStatusRecord, 0, len(entry.ProgramStatus.Records))
	for _, r := range entry.ProgramStatus.Records {
		record := rex.ProgramStatusRecord{ID: r.ID, State: r.State, Kind: r.Kind}
		if r.UpdatedAt != nil {
			record.UpdatedAt = *r.UpdatedAt
		}
		records = append(records, record)
	}
	return records, true
}

// listenerProcessSettle is how old a running process snapshot must be,
// relative to the document's published_at, before a read-only observation may
// answer from it. The writer re-reads a dirty block and publishes in the same
// batch, so a block read in the last coalescer window is the block that just
// changed. The writer's timestamps have whole-second precision, so a fresh
// read that crosses a second boundary shows a one-second delta; the bound is
// above one second plus the 50 ms coalescer/read/publish margin. The
// requirements proposed 250 ms; whole-second stamps make that unsound, because
// a read only milliseconds old can show a one-second delta.
//
// Both timestamps are the writer's, so no provider clock participates. The
// limit is timestamp-only: a forward clock step between a read and a publish
// can widen trust to the batch that just ran. Ordering a snapshot against the
// event stream would need a generation the document intentionally lacks
// (ADR-0043), so a slow enough or clock-stepped batch can still be trusted. A
// backwards step makes the delta negative, below the bound, and the read goes
// live: the failure direction is a live read, never a trusted future snapshot.
const listenerProcessSettle = 1500 * time.Millisecond

// runningLife answers the pane's process state, and only when the document says
// the program is still running (plan decision D1). No block, a last exit, or
// an empty process snapshot answers false, so the caller reads live; a cached
// "not running" is never used to drive a liveness decision. The settle gate
// (R12) is the same direction: a block the writer re-read inside the settle
// bound is one that just changed, so it answers nothing and the caller reads
// live. The boundary is >=: a delta exactly equal to the bound is settled.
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
	if s.st.PublishedAt.Sub(entry.ReadAt) < listenerProcessSettle {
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

// listenerMaxAgeEnv is the one switch over the freshness bound (contract R3):
// a Go duration, a bare number of seconds, or 0 to disable the cache. A value
// that does not parse is a rejection, not a silent default.
const listenerMaxAgeEnv = "GC_REX_LISTENER_MAX_AGE"

// listenerLogged keeps the one line a process writes per distinct rejection
// reason (contract R5). It is package-wide because every provider in one
// process reads the same file; a per-provider map would log once per provider.
var listenerLogged sync.Map

// logListenerOnce writes one line for reason, and nothing for a reason this
// process already logged. A rejection is never an op error and never changes an
// exit status: the read falls back live and only the log records why.
func (p *Provider) logListenerOnce(reason string, err error) {
	if _, seen := listenerLogged.LoadOrStore(reason, struct{}{}); seen {
		return
	}
	if p.warn == nil {
		return
	}
	fmt.Fprintf(p.warn, "listener: %s: %v\n", reason, err)
}

// readObservationViews is the one constructor a read-only observation calls.
// It returns the published document's memo when the document is fresh and this
// binary published it, and the live client memo otherwise. A mutating path
// never calls it.
func (p *Provider) readObservationViews() *opViews {
	// Every read-only observation says the provider is still reading this
	// city (REQ-004), whether the document is fresh, stale, missing or
	// rejected. The touch is best effort and never gates the answer.
	p.touchListenerHeartbeat()
	if st, ok := p.listenerState(); ok {
		return newSnapshotViews(p.client, st)
	}
	return newOpViews(p.client)
}

// listenerStateDir is the canonical city state dir. The document lives in that
// dir's listener/ subtree (contract R10); there is no second path rule and the
// path is never read from the environment (REQ-011).
func (p *Provider) listenerStateDir() (string, bool) {
	if len(p.ns.dirs) == 0 {
		return "", false
	}
	return p.ns.dirs[0], true
}

// listenerState returns the one document this process may answer reads from, or
// false to read live. It never parses JSON itself: the reader package is the
// only acceptance point (REQ-001).
func (p *Provider) listenerState() (listenerstate.State, bool) {
	if p.listenerBuildID == "" {
		// A devel or unidentified build never matches a published identity.
		return listenerstate.State{}, false
	}
	dir, ok := p.listenerStateDir()
	if !ok {
		return listenerstate.State{}, false
	}
	// Resolve the switch before opening the file: zero disables the cache
	// entirely, so the disabled path must not parse a document or log a
	// rejection (R3, docs/listener-state.md:237).
	maxAge, err := listenerstate.ResolveMaxAge(os.Getenv(listenerMaxAgeEnv))
	if err != nil {
		p.logListenerOnce("max age", err)
		return listenerstate.State{}, false
	}
	if maxAge <= 0 {
		return listenerstate.State{}, false
	}
	st, ok, err := listenerstate.ReadFile(dir)
	switch {
	case err != nil:
		// Absent is not an error; a present document that was rejected is.
		p.logListenerOnce("document rejected", err)
		return listenerstate.State{}, false
	case !ok:
		return listenerstate.State{}, false
	}
	v := st.Verdict(time.Now(), p.listenerBuildID,
		listenerstate.AgePolicy{Bound: maxAge})
	if !v.Accepted {
		// Only a build-id mismatch is worth a line: a stale or future-dated
		// document reads live silently, as it always has (BR-10).
		if v.Reason == listenerstate.ReasonBuildID {
			p.logListenerOnce("build id mismatch",
				fmt.Errorf("document build %q, binary %q", st.BuildID, p.listenerBuildID))
		}
		return listenerstate.State{}, false
	}
	return st, true
}
