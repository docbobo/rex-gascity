package provider

import (
	"context"

	"github.com/docbobo/rex-gascity/internal/rex"
)

// viewReader is the one SessionView source. *rex.Client and *opViews both
// satisfy it: a mutating path passes the client (a fresh read every time), a
// read-only observation passes its reader.
type viewReader interface {
	SessionView(context.Context, rex.SessionID) (rex.SessionView, error)
}

// attachReader is what attached reads: the session view and the client list.
// rex.Client and *opViews both satisfy it, so KillObject and the draft gate
// pass the raw client (fresh reads, ADR-0039) and is-attached passes its
// observation reader.
type attachReader interface {
	viewReader
	ListClients(context.Context, rex.SessionID) ([]rex.ClientInfo, error)
}

// opViews is the observation reader for one read-only op. It replays the
// first answer per key for the life of the op: views and client lists keyed by
// session id. A first answer is a read-through result (view or error) or a
// seeded batch success. It holds no state outside the op, so there is no
// invalidation model and nothing survives the process: the provider is one
// process per op (provider/cmd/gc-runtime-rex/main.go:1-6), so a longer-lived
// cache could serve no other observation anyway (ADR-0042, ADR-0043).
type opViews struct {
	c       attachReader
	m       map[rex.SessionID]viewAnswer
	clients map[rex.SessionID]clientsAnswer
	// batch is set only for an op that enabled the prefetch (is-attached)
	// and whose client has the capability.
	batch rex.BatchReader
}

// viewAnswer is one session's first answer, kept so a second read of the same
// session id makes the same decision on the same snapshot.
type viewAnswer struct {
	view rex.SessionView
	err  error
}

// clientsAnswer is one session's first client-list answer.
type clientsAnswer struct {
	clients []rex.ClientInfo
	err     error
}

// newOpViews returns the reader for one observation.
func newOpViews(c attachReader) *opViews {
	return &opViews{
		c:       c,
		m:       make(map[rex.SessionID]viewAnswer),
		clients: make(map[rex.SessionID]clientsAnswer),
	}
}

// SessionView answers sid from the first read, if this op has already made one.
// Replaying an error keeps the "one read per addressed id" count honest and
// stops a failing read from being retried inside one observation.
func (v *opViews) SessionView(ctx context.Context, sid rex.SessionID) (rex.SessionView, error) {
	if a, ok := v.m[sid]; ok {
		return a.view, a.err
	}
	view, err := v.c.SessionView(ctx, sid)
	v.m[sid] = viewAnswer{view: view, err: err}
	return view, err
}

// reads reports how many session ids this observation holds a view answer for.
// It is only for the exact-count assertions in observation_calls_internal_test.go.
func (v *opViews) reads() int { return len(v.m) }

// ListClients answers sid from the first answer, if this op has one;
// otherwise it reads through once and keeps the answer, error included. A
// second call for the same sid makes no Rex call.
func (v *opViews) ListClients(ctx context.Context, sid rex.SessionID) ([]rex.ClientInfo, error) {
	if a, ok := v.clients[sid]; ok {
		return a.clients, a.err
	}
	clients, err := v.c.ListClients(ctx, sid)
	v.clients[sid] = clientsAnswer{clients: clients, err: err}
	return clients, err
}

// newPrefetchingOpViews is newOpViews with the attachment prefetch enabled:
// when c is a rex.BatchReader, the resolve's candidate view and client list
// are read in one Rex invocation (ADR-0043). Only IsAttached uses it.
func newPrefetchingOpViews(c rex.Client) *opViews {
	v := newOpViews(c)
	v.batch, _ = c.(rex.BatchReader)
	return v
}

// prefetch reads cand's session view and client list in one batch, view first,
// and seeds what seed admits. Without the capability, or when the invocation
// fails, it seeds nothing: the op then makes today's single reads, and their
// errors are classified as today (design D2). The invocation error is not
// returned because the single read that follows reports the same failure in
// today's terms.
func (v *opViews) prefetch(ctx context.Context, cand Binding) {
	if v.batch == nil {
		return
	}
	sid := cand.SessionID
	results, err := v.batch.ReadBatch(ctx, []rex.Read{rex.ReadSessionView(sid), rex.ReadClients(sid)})
	if err != nil || len(results) != 2 {
		return
	}
	v.seed(sid, results[0], results[1])
}

// seed records one batch's view and client list for sid as first answers. It
// admits successes only, and a client list only when this call admitted its
// view from the same batch: when the batched view failed, or an earlier answer
// already holds this view, both keys stay as they were and the op reads the
// client list live (REQ-005 pairing). A key that already has an answer keeps
// it.
func (v *opViews) seed(sid rex.SessionID, view, clients rex.ReadResult) {
	if view.Err != nil {
		return
	}
	if _, ok := v.m[sid]; ok {
		// This call admitted no view, so it admits no client list: the list
		// would answer for a view read from a different first answer.
		return
	}
	v.m[sid] = viewAnswer{view: view.View}
	if clients.Err != nil {
		return
	}
	if _, ok := v.clients[sid]; !ok {
		v.clients[sid] = clientsAnswer{clients: clients.Clients}
	}
}
