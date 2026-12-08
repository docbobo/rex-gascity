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

// paneReader is a pane's process read, is-running's only liveness source.
type paneReader interface {
	BlockProcess(context.Context, rex.SessionID, rex.BlockID) (rex.ProcessInfo, error)
}

// statusReader is a pane's program-status read, get-last-activity's preferred
// source.
type statusReader interface {
	BlockProgramStatus(context.Context, rex.SessionID, rex.BlockID) (rex.ProgramStatus, error)
}

// bundleKind is the second read a prefetch pairs with the candidate's session
// view. The view is always first, so a batch never admits a second answer for a
// pane the view in that same batch did not show.
type bundleKind int

const (
	// bundleViewOnly is no prefetch: every read goes through on its own.
	bundleViewOnly bundleKind = iota
	// bundleClients is is-attached's view plus client list.
	bundleClients
	// bundleProcess is is-running's view plus block process.
	bundleProcess
	// bundleStatus is get-last-activity's view plus program status.
	bundleStatus
)

// paneKey addresses one pane's non-view answer.
type paneKey struct {
	sid   rex.SessionID
	block rex.BlockID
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
	pr      paneReader
	sr      statusReader
	m       map[rex.SessionID]viewAnswer
	clients map[rex.SessionID]clientsAnswer
	process map[paneKey]processAnswer
	status  map[paneKey]statusAnswer
	// bundle is set only for an op that enabled the prefetch (is-attached,
	// is-running, get-last-activity) and whose client has the capability.
	bundle bundleKind
	batch  rex.BatchReader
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

// processAnswer is one pane's first process answer.
type processAnswer struct {
	info rex.ProcessInfo
	err  error
}

// statusAnswer is one pane's first program-status answer.
type statusAnswer struct {
	status rex.ProgramStatus
	err    error
}

// newOpViews returns the reader for one observation.
func newOpViews(c attachReader) *opViews {
	v := &opViews{
		c:       c,
		bundle:  bundleViewOnly,
		m:       make(map[rex.SessionID]viewAnswer),
		clients: make(map[rex.SessionID]clientsAnswer),
		process: make(map[paneKey]processAnswer),
		status:  make(map[paneKey]statusAnswer),
	}
	v.pr, _ = c.(paneReader)
	v.sr, _ = c.(statusReader)
	return v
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

// BlockProcess answers a pane from the first process answer this op has for it,
// otherwise from one read. A replayed error keeps the read count honest and
// stops a failing read from being retried inside one observation.
func (v *opViews) BlockProcess(ctx context.Context, sid rex.SessionID, block rex.BlockID) (rex.ProcessInfo, error) {
	k := paneKey{sid, block}
	if a, ok := v.process[k]; ok {
		return a.info, a.err
	}
	info, err := v.pr.BlockProcess(ctx, sid, block)
	v.process[k] = processAnswer{info: info, err: err}
	return info, err
}

// BlockProgramStatus answers a pane from the first program-status answer this
// op has for it, otherwise from one read, error included.
func (v *opViews) BlockProgramStatus(ctx context.Context, sid rex.SessionID, block rex.BlockID) (rex.ProgramStatus, error) {
	k := paneKey{sid, block}
	if a, ok := v.status[k]; ok {
		return a.status, a.err
	}
	status, err := v.sr.BlockProgramStatus(ctx, sid, block)
	v.status[k] = statusAnswer{status: status, err: err}
	return status, err
}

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

// newPrefetchingOpViews is newOpViews with a prefetch bundle enabled: when c
// is a rex.BatchReader, the resolve's candidate view and the bundle's second
// read are read in one Rex invocation (ADR-0043). IsAttached asks for
// bundleClients, IsRunning for bundleProcess, GetLastActivity for bundleStatus.
func newPrefetchingOpViews(c rex.Client, kind bundleKind) *opViews {
	v := newOpViews(c)
	v.bundle = kind
	v.batch, _ = c.(rex.BatchReader)
	return v
}

// prefetch reads cand's session view and the bundle's second read in one
// batch, view first, and seeds what seed admits. Without the capability, or
// when the invocation fails, it seeds nothing: the op then makes today's single
// reads, and their errors are classified as today (design D2). The invocation
// error is not returned because the single read that follows reports the same
// failure in today's terms.
func (v *opViews) prefetch(ctx context.Context, cand Binding) {
	if v.batch == nil {
		return
	}
	sid := cand.SessionID
	reads := []rex.Read{rex.ReadSessionView(sid)}
	switch v.bundle {
	case bundleClients:
		reads = append(reads, rex.ReadClients(sid))
	case bundleProcess:
		reads = append(reads, rex.ReadBlockProcess(sid, cand.BlockID))
	case bundleStatus:
		reads = append(reads, rex.ReadProgramStatus(sid, cand.BlockID))
	default:
		return
	}
	results, err := v.batch.ReadBatch(ctx, reads)
	if err != nil || len(results) != len(reads) {
		return
	}
	v.seed(sid, cand.BlockID, results)
}

// seed records one batch's answers for sid as first answers: the view, then
// whatever the bundle's second read was. It admits successes only, and a second
// answer only when this call admitted its view from the same batch: when the
// batched view failed, or an earlier answer already holds this view, the second
// key stays as it was and the op reads it live (REQ-005 pairing). A key that
// already has an answer keeps it. The pane reads are keyed by pane, so a batch
// answering one pane never answers another.
func (v *opViews) seed(sid rex.SessionID, block rex.BlockID, results []rex.ReadResult) {
	view := results[0]
	if view.Err != nil {
		return
	}
	if _, ok := v.m[sid]; ok {
		// This call admitted no view, so it admits no second answer either.
		return
	}
	v.m[sid] = viewAnswer{view: view.View}
	for _, r := range results[1:] {
		if r.Err != nil {
			continue
		}
		switch v.bundle {
		case bundleClients:
			if _, ok := v.clients[sid]; !ok {
				v.clients[sid] = clientsAnswer{clients: r.Clients}
			}
		case bundleProcess:
			k := paneKey{sid, block}
			if _, ok := v.process[k]; !ok {
				v.process[k] = processAnswer{info: r.Process}
			}
		case bundleStatus:
			k := paneKey{sid, block}
			if _, ok := v.status[k]; !ok {
				v.status[k] = statusAnswer{status: r.Status}
			}
		}
	}
}
