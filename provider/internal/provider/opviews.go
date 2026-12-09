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
	c    viewReader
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
func newOpViews(c viewReader) *opViews {
	return &opViews{c: c, m: make(map[rex.SessionID]viewAnswer)}
}

// newSnapshotViews returns the memo for one observation whose structure answers
// come from one accepted listener document. The client stays for the reads the
// document cannot answer (see cachedRunningLife).
func newSnapshotViews(c viewReader, st listenerstate.State) *opViews {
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
