package provider

import (
	"context"

	"github.com/docbobo/rex-gascity/internal/listenerstate"
	"github.com/docbobo/rex-gascity/internal/rex"
)

// viewReader is the one SessionView source. *rex.Client and *opViews both
// satisfy it: a mutating path passes the client (a fresh read every time), a
// read-only observation passes the memo.
type viewReader interface {
	SessionView(context.Context, rex.SessionID) (rex.SessionView, error)
}

// observationReader is the read surface one observation memo delegates to when
// it has no document answer. *rex.Client satisfies it, and so does the test
// counting client. A mutating path passes the client, so its reads stay fresh.
type observationReader interface {
	viewReader
	ListClients(context.Context, rex.SessionID) ([]rex.ClientInfo, error)
	BlockProgramStatus(context.Context, rex.SessionID, rex.BlockID) (rex.ProgramStatus, error)
}

// opViews memoizes SessionView per session id for the life of one observation.
// The first answer — view or error — is replayed. It holds no state outside the
// op, so there is no invalidation model and nothing survives the process: the
// provider is one process per op (provider/cmd/gc-runtime-rex/main.go:1-6), so
// a longer-lived cache could serve no other observation anyway.
//
// With a snapshot attached it also answers the pane liveness a read-only
// observation may reuse (see liveOnly); a live memo carries no snapshot and
// answers nothing, so every mutating path reads live.
type opViews struct {
	c    observationReader
	m    map[rex.SessionID]viewAnswer
	snap *listenerSnapshot
}

// viewAnswer is one session's first answer, kept so a second read of the same
// session id makes the same decision on the same snapshot.
type viewAnswer struct {
	view rex.SessionView
	err  error
}

// newOpViews returns the memo for one observation.
func newOpViews(c observationReader) *opViews {
	return &opViews{c: c, m: make(map[rex.SessionID]viewAnswer)}
}

// newSnapshotViews returns the memo for one observation whose structure answers
// come from one accepted listener document. The client stays for the reads the
// document cannot answer (see cachedRunningLife).
func newSnapshotViews(c observationReader, st listenerstate.State) *opViews {
	return &opViews{c: c, m: make(map[rex.SessionID]viewAnswer), snap: &listenerSnapshot{st: st}}
}

// SessionView answers sid from the first read, if this op has already made one.
// Replaying an error keeps the "one read per addressed id" count honest and
// stops a failing read from being retried inside one observation.
func (v *opViews) SessionView(ctx context.Context, sid rex.SessionID) (rex.SessionView, error) {
	if a, ok := v.m[sid]; ok {
		return a.view, a.err
	}
	var view rex.SessionView
	var err error
	if v.snap != nil {
		view, err = v.snap.view(sid)
	} else {
		view, err = v.c.SessionView(ctx, sid)
	}
	v.m[sid] = viewAnswer{view: view, err: err}
	return view, err
}

// snapshot reports whether this memo answers structure from a listener document,
// which a live retry must replace.
func (v *opViews) snapshot() bool { return v.snap != nil }

// promote drops the listener document and every answer it cached, so the rest of
// the observation reads the live client. A document can predate a pane
// (ADR-0043 R7), so after a snapshot miss the later view read in the same
// observation (IsAttached, attach.go) must not replay that miss.
func (v *opViews) promote() {
	v.snap = nil
	clear(v.m)
}

// ListClients answers from the document when it holds a known client list. A
// live memo delegates without touching its view cache: a mutating caller's
// reads must stay fresh, and a read-only memo with no snapshot must not drop
// the answer a mutating path would make. A null client list promotes the memo
// (drops the document and its cached views) before delegating, so the view the
// following attachment answer reads is live too (REQ-008).
func (v *opViews) ListClients(ctx context.Context, sid rex.SessionID) ([]rex.ClientInfo, error) {
	if v.snap != nil {
		if clients, ok := v.snap.clients(sid); ok {
			return clients, nil
		}
		v.promote()
	}
	return v.c.ListClients(ctx, sid)
}

// programStatusRecords answers a block's program-status records from the
// document when the field is known, and otherwise reads the client. No promote
// here: the activity answer reads the view only for the resolve, and a null
// record list asks for the live status read, not a live re-resolve (REQ-009).
func (v *opViews) programStatusRecords(ctx context.Context, sid rex.SessionID, block rex.BlockID) ([]rex.ProgramStatusRecord, bool, error) {
	if v.snap != nil {
		if records, ok := v.snap.programStatus(block); ok {
			return records, true, nil
		}
	}
	status, err := v.c.BlockProgramStatus(ctx, sid, block)
	if err != nil {
		return nil, false, err
	}
	return status.Records, true, nil
}

// cachedRunningLife answers the pane's process state from the document when it
// vouches for it. A live memo holds no snapshot and answers nothing, so every
// mutating path reads live.
func (v *opViews) cachedRunningLife(sid rex.SessionID, block rex.BlockID) (paneLife, bool) {
	if v.snap == nil {
		return paneLife{}, false
	}
	return v.snap.runningLife(sid, block)
}

// reads reports how many session ids this observation has read. It is only for
// the exact-count assertions in observation_calls_internal_test.go.
func (v *opViews) reads() int { return len(v.m) }
