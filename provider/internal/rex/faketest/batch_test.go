package faketest_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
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

// TestReadBatchFuncLockTakingCallFailsLoudly: a ReadBatchFunc that calls a
// single-read method would deadlock on the fake's own lock. The restriction is
// documented, but a hung test reports a timeout, not its cause, so the fake
// names it: the call fails with a panic that says the callback took the lock.
func TestReadBatchFuncLockTakingCallFailsLoudly(t *testing.T) {
	f := faketest.New()
	f.ReadBatchFunc = func(reads []rex.Read) ([]rex.ReadResult, error) {
		// A lock-taking single read: the hazard the callback contract names.
		_, _ = f.ListClients(context.Background(), "session:a")
		return make([]rex.ReadResult, len(reads)), nil
	}
	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("a lock-taking ReadBatchFunc did not fail; it would hang the test")
		}
		if msg := fmt.Sprint(r); !strings.Contains(msg, "ReadBatchFunc") || !strings.Contains(msg, "lock") {
			t.Fatalf("panic = %v, want it to name ReadBatchFunc and the lock", r)
		}
	}()
	_, _ = f.ReadBatch(context.Background(), viewAndClients("session:a"))
}
