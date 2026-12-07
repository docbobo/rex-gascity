package faketest_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/docbobo/rex-gascity/internal/rex"
	"github.com/docbobo/rex-gascity/internal/rex/faketest"
)

func viewAndClients(sid rex.SessionID) []rex.Read {
	return []rex.Read{rex.ReadSessionView(sid), rex.ReadClients(sid)}
}

// TestReadBatchSharesSingleReadState: a batched read is the fake's own single
// read, so state and call counts are shared.
func TestReadBatchSharesSingleReadState(t *testing.T) {
	f := faketest.New()
	f.View = rex.SessionView{Label: "gc:acme", ActiveWindowID: "window:a"}
	f.Clients = []rex.ClientInfo{{ID: "c1", Kind: "app"}}

	res, err := f.ReadBatch(context.Background(), viewAndClients("session:a"))
	if err != nil {
		t.Fatalf("ReadBatch: %v", err)
	}
	if len(res) != 2 {
		t.Fatalf("results = %d, want 2", len(res))
	}
	if res[0].Err != nil || res[0].View.SessionID != "session:a" || res[0].View.ActiveWindowID != "window:a" {
		t.Errorf("view result = %+v", res[0])
	}
	if res[1].Err != nil || !reflect.DeepEqual(res[1].Clients, f.Clients) {
		t.Errorf("clients result = %+v, want %+v", res[1], f.Clients)
	}
	if f.SessionViewCalls != 1 {
		t.Errorf("SessionViewCalls = %d, want 1: a batched view counts like a single one", f.SessionViewCalls)
	}
	if len(f.ReadBatchCalls) != 1 || len(f.ReadBatchCalls[0]) != 2 {
		t.Errorf("ReadBatchCalls = %v, want one invocation with two reads", f.ReadBatchCalls)
	}
}

// TestReadBatchPerReadFaultIsOpaque: a scripted fault never leaks its class
// through the batch, as with cli.Client (REQ-005, REQ-012).
func TestReadBatchPerReadFaultIsOpaque(t *testing.T) {
	for _, fault := range []error{rex.ErrUnavailable, rex.ErrNotFound, errors.New("boom")} {
		t.Run(fault.Error(), func(t *testing.T) {
			f := faketest.New()
			f.ListClientsErr = fault
			res, err := f.ReadBatch(context.Background(), viewAndClients("session:a"))
			if err != nil {
				t.Fatalf("ReadBatch: %v; a per-read fault is not an invocation error", err)
			}
			if res[0].Err != nil {
				t.Errorf("view Err = %v, want nil", res[0].Err)
			}
			e := res[1].Err
			if !errors.Is(e, rex.ErrBatchRead) || errors.Is(e, rex.ErrUnavailable) || errors.Is(e, rex.ErrNotFound) {
				t.Errorf("clients Err = %v, want ErrBatchRead and no classified error", e)
			}
			if res[1].Clients != nil {
				t.Errorf("clients = %v, want none with an Err", res[1].Clients)
			}
		})
	}
}

// TestReadBatchErrIsTheInvocationError: the ReadBatchErr seam fails the whole
// invocation and runs no read.
func TestReadBatchErrIsTheInvocationError(t *testing.T) {
	f := faketest.New()
	f.ReadBatchErr = rex.ErrUnavailable
	res, err := f.ReadBatch(context.Background(), viewAndClients("session:a"))
	if !errors.Is(err, rex.ErrUnavailable) || res != nil {
		t.Fatalf("ReadBatch = %v, %v; want nil, ErrUnavailable", res, err)
	}
	if f.SessionViewCalls != 0 {
		t.Errorf("SessionViewCalls = %d, want 0", f.SessionViewCalls)
	}
	if len(f.ReadBatchCalls) != 1 {
		t.Errorf("ReadBatchCalls = %d, want the failed invocation recorded", len(f.ReadBatchCalls))
	}
}

// TestReadBatchFuncReturnsCannedResults: the ReadBatchFunc seam lets a batched
// answer differ from the live single read that follows it.
func TestReadBatchFuncReturnsCannedResults(t *testing.T) {
	f := faketest.New()
	want := []rex.ReadResult{
		{Err: fmt.Errorf("%w: scripted", rex.ErrBatchRead)},
		{Clients: []rex.ClientInfo{{ID: "c1", Kind: "app"}}},
	}
	f.ReadBatchFunc = func([]rex.Read) ([]rex.ReadResult, error) { return want, nil }
	got, err := f.ReadBatch(context.Background(), viewAndClients("session:a"))
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("ReadBatch = %+v, %v; want %+v", got, err, want)
	}
	if f.SessionViewCalls != 0 {
		t.Errorf("SessionViewCalls = %d, want 0: canned results run no read", f.SessionViewCalls)
	}
}

// TestReadBatchRejectsZeroReadAndSkipsEmpty mirrors cli.Client: a zero Read is
// an invocation error, an empty batch is a no-op.
func TestReadBatchRejectsZeroReadAndSkipsEmpty(t *testing.T) {
	f := faketest.New()
	if _, err := f.ReadBatch(context.Background(), []rex.Read{rex.ReadSessionView("session:a"), {}}); err == nil {
		t.Error("ReadBatch accepted a zero Read")
	}
	if res, err := f.ReadBatch(context.Background(), nil); err != nil || res != nil {
		t.Errorf("ReadBatch(nil) = %v, %v; want nil, nil", res, err)
	}
	if len(f.ReadBatchCalls) != 0 || f.SessionViewCalls != 0 {
		t.Errorf("calls = %v / %d views, want none", f.ReadBatchCalls, f.SessionViewCalls)
	}
}

// TestWithoutBatchHidesTheCapability: the wrapper keeps rex.Client's methods
// and drops ReadBatch.
func TestWithoutBatchHidesTheCapability(t *testing.T) {
	f := faketest.New()
	if _, ok := any(f).(rex.BatchReader); !ok {
		t.Fatal("*faketest.Fake is not a rex.BatchReader")
	}
	c := faketest.WithoutBatch(f)
	if _, ok := c.(rex.BatchReader); ok {
		t.Fatal("WithoutBatch kept the BatchReader capability")
	}
	if _, err := c.SessionView(context.Background(), "session:a"); err != nil {
		t.Fatalf("SessionView through the wrapper: %v", err)
	}
	if f.SessionViewCalls != 1 {
		t.Errorf("SessionViewCalls = %d, want 1: the wrapper delegates", f.SessionViewCalls)
	}
}

// TestReadBatchFuncMayCallFakeMethods: ReadBatchFunc runs without the fake's
// lock held, so a callback that builds its answer from the fake's own reads
// returns instead of deadlocking on a lock the callback would take twice.
func TestReadBatchFuncMayCallFakeMethods(t *testing.T) {
	f := faketest.New()
	f.Clients = []rex.ClientInfo{{ID: "c1", Kind: "app"}}
	f.ReadBatchFunc = func(reads []rex.Read) ([]rex.ReadResult, error) {
		clients, err := f.ListClients(context.Background(), "session:a")
		if err != nil {
			return nil, err
		}
		return []rex.ReadResult{{Clients: clients}}, nil
	}
	got, err := f.ReadBatch(context.Background(), viewAndClients("session:a"))
	if err != nil {
		t.Fatalf("ReadBatch: %v", err)
	}
	if len(got) != 1 || !reflect.DeepEqual(got[0].Clients, f.Clients) {
		t.Fatalf("ReadBatch = %+v, want the callback's client list", got)
	}
}

// TestReadBatchFuncDoesNotBlockOtherCallers: a ReadBatchFunc in flight holds
// no lock, so an independent goroutine's read still completes. Fake promises
// its methods are safe for concurrent use.
func TestReadBatchFuncDoesNotBlockOtherCallers(t *testing.T) {
	f := faketest.New()
	entered := make(chan struct{})
	release := make(chan struct{})
	f.ReadBatchFunc = func([]rex.Read) ([]rex.ReadResult, error) {
		close(entered)
		<-release
		return nil, nil
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, err := f.ReadBatch(context.Background(), viewAndClients("session:a")); err != nil {
			t.Errorf("ReadBatch: %v", err)
		}
	}()
	<-entered
	// While the callback is parked, another goroutine reads the fake.
	if _, err := f.ListSessions(context.Background()); err != nil {
		t.Errorf("ListSessions during ReadBatchFunc: %v", err)
	}
	if f.ListSessionsCalls != 1 {
		t.Errorf("ListSessionsCalls = %d, want 1", f.ListSessionsCalls)
	}
	close(release)
	<-done
}

// TestReadBatchPaneReadsShareSingleReadState: the batched process and status
// reads are the fake's own single reads (slices 2 and 3), so a test that sets
// Processes/ProgramStatuses and faults sees the same answers batched, and the
// block-method recording names the session that held the pane.
func TestReadBatchPaneReadsShareSingleReadState(t *testing.T) {
	f := faketest.New()
	info := rex.ProcessInfo{
		LastExit:   &rex.ExitStatus{ExitCode: 3},
		Foreground: &rex.Process{PID: 42, Name: "pi"},
		Ancestors:  []rex.Process{{PID: 1, Name: "init"}},
	}
	f.Processes = map[rex.BlockID]rex.ProcessInfo{"block:a": info}
	f.ProgramStatuses = map[rex.BlockID]rex.ProgramStatus{"block:a": {Records: []rex.ProgramStatusRecord{{ID: "r1", State: "working"}}}}

	reads := []rex.Read{rex.ReadBlockProcess("session:a", "block:a"), rex.ReadProgramStatus("session:a", "block:a")}
	res, err := f.ReadBatch(context.Background(), reads)
	if err != nil {
		t.Fatalf("ReadBatch: %v", err)
	}
	if len(res) != 2 {
		t.Fatalf("results = %d, want 2", len(res))
	}
	if res[0].Err != nil || !reflect.DeepEqual(res[0].Process, info) {
		t.Errorf("process result = %+v, want %+v", res[0], info)
	}
	if res[1].Err != nil || !reflect.DeepEqual(res[1].Status, f.ProgramStatuses["block:a"]) {
		t.Errorf("status result = %+v, want %+v", res[1], f.ProgramStatuses["block:a"])
	}
	if got := f.BlockCalls; len(got) != 2 || got[0].Op != "process" || got[1].Op != "program_status" ||
		got[0].SessionID != "session:a" || got[1].BlockID != "block:a" {
		t.Errorf("BlockCalls = %+v, want process then program_status on session:a/block:a", got)
	}
}

// TestReadBatchPaneReadFaultsAreOpaque: the pane reads' faults (including a
// vanished pane) reach the batch as an opaque per-read failure.
func TestReadBatchPaneReadFaultsAreOpaque(t *testing.T) {
	f := faketest.New()
	f.VanishedBlocks = map[rex.BlockID]bool{"block:gone": true}
	f.ProgramStatusErr = rex.ErrUnavailable

	reads := []rex.Read{rex.ReadBlockProcess("session:a", "block:gone"), rex.ReadProgramStatus("session:a", "block:a")}
	res, err := f.ReadBatch(context.Background(), reads)
	if err != nil {
		t.Fatalf("ReadBatch: %v; a per-read fault is not an invocation error", err)
	}
	for i, r := range res {
		if !errors.Is(r.Err, rex.ErrBatchRead) || errors.Is(r.Err, rex.ErrNotFound) || errors.Is(r.Err, rex.ErrUnavailable) {
			t.Errorf("result %d Err = %v, want only ErrBatchRead", i, r.Err)
		}
	}
	if res[0].Process.Foreground != nil || res[1].Status.Records != nil {
		t.Errorf("results = %+v, want no value with an Err", res)
	}
}
