package faketest

import (
	"context"
	"fmt"
	"slices"

	"github.com/docbobo/rex-gascity/internal/rex"
)

var _ rex.BatchReader = (*Fake)(nil)

// ReadBatch runs each read through the fake's own single method, so state,
// scripted faults (SessionViewErr, NotFoundSessions, ListClientsErr) and call
// counts (SessionViewCalls) are shared with the single calls. A failed read is
// returned as its result's Err wrapping rex.ErrBatchRead, as cli.Client does,
// so a scripted ErrUnavailable or ErrNotFound never leaks its class through a
// batch. ReadBatchErr and ReadBatchFunc override this default. A ReadBatchFunc
// runs without the fake's lock held, so a callback may read state or even call
// the fake's own methods.
//
// Embedding hazard: Go has no virtual dispatch. A test type that embeds *Fake
// and overrides SessionView or ListClients still inherits this ReadBatch,
// which calls Fake's own reads, not the override. A wrapper that reaches a
// batching op must define its own ReadBatch, or be passed through WithoutBatch.
func (f *Fake) ReadBatch(ctx context.Context, reads []rex.Read) ([]rex.ReadResult, error) {
	if len(reads) == 0 {
		return nil, nil
	}
	for i, r := range reads {
		if !r.Kind().Valid() {
			return nil, fmt.Errorf("faketest: read %d: invalid kind %v", i, r.Kind())
		}
	}
	// Snapshot what the call needs, then release the lock before calling any
	// user hook: ReadBatchFunc is a plain function a test can point at the
	// fake's own methods, and calling it under the lock would deadlock rather
	// than report the mistake.
	f.lock()
	f.ReadBatchCalls = append(f.ReadBatchCalls, slices.Clone(reads))
	batchErr, fn := f.ReadBatchErr, f.ReadBatchFunc
	f.mu.Unlock()
	if batchErr != nil {
		return nil, batchErr
	}
	if fn != nil {
		return fn(reads)
	}

	out := make([]rex.ReadResult, len(reads))
	for i, r := range reads {
		switch r.Kind() {
		case rex.ReadKindSessionView:
			view, err := f.SessionView(ctx, r.SessionID())
			out[i] = batchResult(rex.ReadResult{View: view}, r, err)
		case rex.ReadKindClients:
			clients, err := f.ListClients(ctx, r.SessionID())
			out[i] = batchResult(rex.ReadResult{Clients: clients}, r, err)
		case rex.ReadKindBlockProcess:
			info, err := f.BlockProcess(ctx, r.SessionID(), r.BlockID())
			out[i] = batchResult(rex.ReadResult{Process: info}, r, err)
		case rex.ReadKindProgramStatus:
			status, err := f.BlockProgramStatus(ctx, r.SessionID(), r.BlockID())
			out[i] = batchResult(rex.ReadResult{Status: status}, r, err)
		}
	}
	return out, nil
}

// batchResult keeps ok when err is nil; otherwise it is an opaque per-read
// failure. %v, not %w: the single read's class must not leak.
func batchResult(ok rex.ReadResult, r rex.Read, err error) rex.ReadResult {
	if err != nil {
		return rex.ReadResult{Err: fmt.Errorf("%w: %v %s: %v", rex.ErrBatchRead, r.Kind(), r.SessionID(), err)}
	}
	return ok
}

// WithoutBatch returns c with only rex.Client's method set, hiding any
// rex.BatchReader capability, so a test can exercise the single-read path.
// *Fake always has ReadBatch, so no option on the fake can remove it. The
// wrapper delegates through the interface, so overrides in c still apply.
func WithoutBatch(c rex.Client) rex.Client { return noBatch{c} }

// noBatch embeds the interface, not a concrete type, so its method set is
// exactly rex.Client's.
type noBatch struct{ rex.Client }
