package provider

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/docbobo/rex-gascity/internal/rex"
	"github.com/docbobo/rex-gascity/internal/rex/faketest"
)

// This file proves the two bundles of slices 2 and 3: is-running pairs the
// candidate's session view with its block process, and get-last-activity pairs
// the view with its program status, each in one Rex invocation on the common
// path. The fallback path is proven too: without the capability, or when the
// invocation or the batched view fails, the op makes today's single reads and
// returns today's answers and error classes.

// TestIsRunningBatchesViewAndProcess is slice 2's common path: one batch, the
// same answer, and no single read behind it.
func TestIsRunningBatchesViewAndProcess(t *testing.T) {
	ctx := context.Background()
	client, p, bd := observationLive(t)

	running, err := p.IsRunning(ctx, observationName)
	if err != nil || !running {
		t.Fatalf("IsRunning = %v, %v; want true, nil", running, err)
	}
	wantCalls(t, "is-running", client.calls(), batchLabel(bd.SessionID, "process "+string(bd.SessionID)))
	wantOpReads(t, "is-running", client.counts(bd.SessionID), opReadCounts{batches: 1})
}

// TestIsRunningExitedPaneStillReadsFalse: the batched process answer decides
// liveness exactly as the single read did, so a pane with a last exit is not
// running.
func TestIsRunningExitedPaneStillReadsFalse(t *testing.T) {
	ctx := context.Background()
	client, p, bd := observationLive(t)
	client.Processes = map[rex.BlockID]rex.ProcessInfo{
		bd.BlockID: {LastExit: &rex.ExitStatus{ExitCode: 0}},
	}

	running, err := p.IsRunning(ctx, observationName)
	if err != nil || running {
		t.Fatalf("IsRunning = %v, %v; want false, nil for an exited program", running, err)
	}
	wantOpReads(t, "is-running", client.counts(bd.SessionID), opReadCounts{batches: 1})
}

// TestIsRunningWithoutBatchReaderReadsTwice is slice 2's fallback: with the
// capability hidden, is-running makes today's two reads, same answer.
func TestIsRunningWithoutBatchReaderReadsTwice(t *testing.T) {
	ctx := context.Background()
	client := newObservationClient()
	p := New("acme", faketest.WithoutBatch(client))
	if err := p.StartNew(ctx, observationName, Config{Argv: []string{"claude"}}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	bd, ok := mustBinding(t)(p.Binding(observationName))
	if !ok {
		t.Fatal("no binding after Start")
	}
	client.reset()

	running, err := p.IsRunning(ctx, observationName)
	if err != nil || !running {
		t.Fatalf("IsRunning = %v, %v; want true, nil", running, err)
	}
	wantCalls(t, "is-running without batch", client.calls(), "view "+string(bd.SessionID), "process")
}

// TestIsRunningStalePinnedViewIsNotAnsweredFromTheBatch pins slice 2's binding
// rule: the process answer rides on the view from the same batch, so a view
// that no longer holds the pane's block answers not-running, without a live
// liveness read.
func TestIsRunningStalePinnedViewIsNotAnsweredFromTheBatch(t *testing.T) {
	ctx := context.Background()
	client, p, bd := observationLive(t)
	client.View.Windows = nil // the batch view no longer shows the block
	client.reset()

	running, err := p.IsRunning(ctx, observationName)
	if err != nil || running {
		t.Fatalf("IsRunning = %v, %v; want false, nil: the view does not hold the pane", running, err)
	}
	if got := client.counts(bd.SessionID); got.blockProcess != 0 {
		t.Errorf("process reads = %d, want 0: a process answer never outlives its view", got.blockProcess)
	}
}

// TestIsRunningBatchedViewFailureKeepsTheErrorClass: a failed batched view is
// read again as a single call, whose error class is today's. The batch sentinel
// never reaches the caller.
func TestIsRunningBatchedViewFailureKeepsTheErrorClass(t *testing.T) {
	for _, tc := range []struct {
		name        string
		fault       error
		unavailable bool
	}{
		{"unavailable", rex.ErrUnavailable, true},
		{"generic", errors.New("rex: scripted failure"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			client, p, bd := observationLive(t)
			client.viewErr[bd.SessionID] = tc.fault
			client.reset()

			running, err := p.IsRunning(ctx, observationName)
			if running || !errors.Is(err, tc.fault) {
				t.Fatalf("IsRunning = %v, %v; want false and %v", running, err, tc.fault)
			}
			if errors.Is(err, rex.ErrBatchRead) {
				t.Errorf("err = %v leaks the batch sentinel", err)
			}
			if got := errors.Is(err, rex.ErrUnavailable); got != tc.unavailable {
				t.Errorf("errors.Is(ErrUnavailable) = %v, want %v", got, tc.unavailable)
			}
			wantCalls(t, "is-running", client.calls(), batchLabel(bd.SessionID, "process "+string(bd.SessionID)), "view "+string(bd.SessionID))
		})
	}
}

// TestGetLastActivityBatchesViewAndStatus is slice 3's common path: one batch
// decides the program-status source, with no single status read behind it.
func TestGetLastActivityBatchesViewAndStatus(t *testing.T) {
	ctx := context.Background()
	client, p, bd := observationLive(t)
	client.ProgramStatuses = map[rex.BlockID]rex.ProgramStatus{
		bd.BlockID: {Records: []rex.ProgramStatusRecord{{State: "idle", UpdatedAt: time.Now().UTC().Add(-time.Minute)}}},
	}
	client.reset()

	act, err := p.GetLastActivity(ctx, observationName)
	if err != nil {
		t.Fatalf("GetLastActivity: %v", err)
	}
	if act.Source != ActivityProgramStatus {
		t.Fatalf("source = %q, want the program_status record", act.Source)
	}
	wantCalls(t, "get-last-activity", client.calls(), batchLabel(bd.SessionID, "program-status "+string(bd.SessionID)))
	wantOpReads(t, "get-last-activity", client.counts(bd.SessionID), opReadCounts{batches: 1})
}

// TestGetLastActivityNoRecordStillFallsBackToFormat: the batched absence of a
// record keeps today's decision, the format poll, and only the format read is a
// single call.
func TestGetLastActivityNoRecordStillFallsBackToFormat(t *testing.T) {
	ctx := context.Background()
	client, p, bd := observationLive(t)

	act, err := p.GetLastActivity(ctx, observationName)
	if err != nil {
		t.Fatalf("GetLastActivity: %v", err)
	}
	if act.Source != ActivityFormatPoll {
		t.Fatalf("source = %q, want the format poll", act.Source)
	}
	wantCalls(t, "get-last-activity", client.calls(), batchLabel(bd.SessionID, "program-status "+string(bd.SessionID)))
}

// TestGetLastActivityWithoutBatchReaderReadsTwice is slice 3's fallback: with
// the capability hidden, the resolve and the status read are today's two calls.
func TestGetLastActivityWithoutBatchReaderReadsTwice(t *testing.T) {
	ctx := context.Background()
	client := newObservationClient()
	p := New("acme", faketest.WithoutBatch(client))
	if err := p.StartNew(ctx, observationName, Config{Argv: []string{"claude"}}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	bd, ok := mustBinding(t)(p.Binding(observationName))
	if !ok {
		t.Fatal("no binding after Start")
	}
	client.ProgramStatuses = map[rex.BlockID]rex.ProgramStatus{
		bd.BlockID: {Records: []rex.ProgramStatusRecord{{State: "working", UpdatedAt: time.Now().UTC()}}},
	}
	client.reset()

	act, err := p.GetLastActivity(ctx, observationName)
	if err != nil {
		t.Fatalf("GetLastActivity: %v", err)
	}
	if act.Source != ActivityProgramStatus {
		t.Fatalf("source = %q, want the program_status record", act.Source)
	}
	wantCalls(t, "get-last-activity without batch", client.calls(), "view "+string(bd.SessionID), "program-status")
}

// TestGetLastActivityBatchedStatusFailureKeepsTheErrorClass: a failed batched
// status read is read again as a single call, whose error class is today's.
func TestGetLastActivityBatchedStatusFailureKeepsTheErrorClass(t *testing.T) {
	ctx := context.Background()
	client, p, bd := observationLive(t)
	client.ProgramStatusErr = rex.ErrUnavailable

	_, err := p.GetLastActivity(ctx, observationName)
	if !errors.Is(err, rex.ErrUnavailable) {
		t.Fatalf("GetLastActivity err = %v, want ErrUnavailable", err)
	}
	if errors.Is(err, rex.ErrBatchRead) {
		t.Errorf("err = %v leaks the batch sentinel", err)
	}
	wantCalls(t, "get-last-activity", client.calls(),
		batchLabel(bd.SessionID, "program-status "+string(bd.SessionID)), "program-status")
}
