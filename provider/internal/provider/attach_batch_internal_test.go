package provider

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/docbobo/rex-gascity/internal/rex"
	"github.com/docbobo/rex-gascity/internal/rex/faketest"
)

// TestIsAttachedWithoutBatchReaderReadsTwice is AC 2 / E11: with the
// capability hidden, is-attached makes today's two reads, same answer.
func TestIsAttachedWithoutBatchReaderReadsTwice(t *testing.T) {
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
	observationAttachApp(t, client.Fake, bd)
	client.reset()

	attached, err := p.IsAttached(ctx, observationName)
	if err != nil || !attached {
		t.Fatalf("IsAttached = %v, %v; want true, nil", attached, err)
	}
	sid := string(bd.SessionID)
	wantCalls(t, "is-attached without batch", client.calls(), "view "+sid, "clients "+sid)
}

// TestIsAttachedBatchedClientsFailureKeepsTheErrorClass is AC 3 / E3 / E4: a
// failed batched client list is read again as a single call, whose error class
// is today's.
func TestIsAttachedBatchedClientsFailureKeepsTheErrorClass(t *testing.T) {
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
			observationAttachApp(t, client.Fake, bd)
			client.ListClientsErr = tc.fault
			client.reset()

			attached, err := p.IsAttached(ctx, observationName)
			if attached || !errors.Is(err, tc.fault) {
				t.Fatalf("IsAttached = %v, %v; want false and %v", attached, err, tc.fault)
			}
			if errors.Is(err, rex.ErrBatchRead) {
				t.Errorf("err = %v leaks the batch sentinel", err)
			}
			if got := errors.Is(err, rex.ErrUnavailable); got != tc.unavailable {
				t.Errorf("errors.Is(ErrUnavailable) = %v, want %v", got, tc.unavailable)
			}
			if errors.Is(err, rex.ErrNotFound) {
				t.Errorf("err = %v matches ErrNotFound", err)
			}
			wantCalls(t, "is-attached", client.calls(), batchLabel(bd.SessionID), "clients "+string(bd.SessionID))
		})
	}
}

// TestIsAttachedWholeBatchFailureFallsBack is AC 4 / E5: a failed invocation
// seeds nothing; the single view read fails the same way and is returned.
func TestIsAttachedWholeBatchFailureFallsBack(t *testing.T) {
	ctx := context.Background()
	client, p, bd := observationLive(t)
	observationAttachApp(t, client.Fake, bd)
	client.ReadBatchErr = rex.ErrUnavailable
	client.SessionViewErr = rex.ErrUnavailable
	client.reset()

	attached, err := p.IsAttached(ctx, observationName)
	if attached || !errors.Is(err, rex.ErrUnavailable) {
		t.Fatalf("IsAttached = %v, %v; want false, ErrUnavailable", attached, err)
	}
	wantCalls(t, "is-attached", client.calls(), batchLabel(bd.SessionID), "view "+string(bd.SessionID))
}

// TestIsAttachedStaleSameSession is AC 5 / E8, fixture stale-same-session
// (REQ-009): the seeded view feeds revalidate and the rescan, the seeded client
// list feeds attached. Today: view, list-sessions, clients = 3. After: 2.
func TestIsAttachedStaleSameSession(t *testing.T) {
	ctx := context.Background()
	client, p, live := observationLive(t)
	observationAttachApp(t, client.Fake, live)
	stale := live
	stale.BlockID = "block:stale"
	if err := p.binder.Record(stale); err != nil {
		t.Fatalf("record the stale binding: %v", err)
	}
	client.reset()

	attached, err := p.IsAttached(ctx, observationName)
	if err != nil || !attached {
		t.Fatalf("IsAttached = %v, %v; want true, nil: the rescan rediscovers the app-owned pane", attached, err)
	}
	wantCalls(t, "stale-same-session", client.calls(), batchLabel(live.SessionID), "list-sessions")
}

// TestIsAttachedStaleCrossSession is AC 5 / E7, fixture stale-cross-session
// (REQ-009): the record points at the canonical session S1 with a gone block;
// the pane lives in the legacy session S2. Today: view S1, list-sessions, view
// S2, clients S2 = 4. After: batch(S1), list-sessions, view S2, clients S2 = 4,
// with no second view of S1.
func TestIsAttachedStaleCrossSession(t *testing.T) {
	ctx := context.Background()
	const canonical, legacy = rex.SessionID("session:acme"), rex.SessionID("session:old")
	client := newObservationClient()
	client.Sessions = []rex.Session{{ID: legacy, Label: "gc:old"}}
	p := New("acme", client, WithNamespace(Namespace{labels: []string{"gc:acme", "gc:old"}}))
	if err := p.StartNew(ctx, observationName, Config{Argv: []string{"claude"}}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	live, ok := mustBinding(t)(p.Binding(observationName))
	if !ok || live.SessionID != legacy {
		t.Fatalf("binding = %+v, %v; want the pane in the legacy session %s", live, ok, legacy)
	}
	observationAttachApp(t, client.Fake, live)

	// The canonical session appears, empty. The stored record points there
	// with a block that is gone; the pane lives on in the legacy session.
	client.Sessions = append([]rex.Session{{ID: canonical, Label: "gc:acme"}}, client.Sessions...)
	client.Views = map[rex.SessionID]rex.SessionView{canonical: {Label: "gc:acme"}}
	stale := live
	stale.SessionID, stale.SessionLabel, stale.BlockID = canonical, "gc:acme", "block:stale"
	if err := p.binder.Record(stale); err != nil {
		t.Fatalf("record the stale binding: %v", err)
	}
	client.reset()

	attached, err := p.IsAttached(ctx, observationName)
	if err != nil || !attached {
		t.Fatalf("IsAttached = %v, %v; want true, nil", attached, err)
	}
	wantCalls(t, "stale-cross-session", client.calls(),
		batchLabel(canonical), "list-sessions", "view "+string(legacy), "clients "+string(legacy))
}

// TestIsAttachedAliasBatchesThePrimarySession is AC 6 / E9: an alias lookup
// prefetches for the session of the record lookup returns first.
func TestIsAttachedAliasBatchesThePrimarySession(t *testing.T) {
	ctx := context.Background()
	client, p, bd := observationLive(t)
	observationAttachApp(t, client.Fake, bd)
	const alias = SessionName("Rig--dog-1")
	withAlias := bd
	withAlias.Aliases = append(slices.Clone(bd.Aliases), alias)
	if err := p.binder.Record(withAlias); err != nil {
		t.Fatalf("record the alias: %v", err)
	}
	client.reset()

	attached, err := p.IsAttached(ctx, string(alias))
	if err != nil || !attached {
		t.Fatalf("IsAttached(alias) = %v, %v; want true, nil", attached, err)
	}
	wantCalls(t, "alias", client.calls(), batchLabel(bd.SessionID))
}

// TestIsAttachedUnpairedBatchedClientsAreNotUsed is AC 17 / E17: a failed
// batched view drops the batched client list too; the answer follows the live
// list read after the live view.
func TestIsAttachedUnpairedBatchedClientsAreNotUsed(t *testing.T) {
	ctx := context.Background()
	client, p, bd := observationLive(t)
	observationAttachApp(t, client.Fake, bd)
	client.Clients = nil // the live list has no app client
	client.ReadBatchFunc = func([]rex.Read) ([]rex.ReadResult, error) {
		return []rex.ReadResult{
			{Err: fmt.Errorf("%w: view: scripted", rex.ErrBatchRead)},
			{Clients: []rex.ClientInfo{{ID: "c1", Kind: "app"}}},
		}, nil
	}
	client.reset()

	attached, err := p.IsAttached(ctx, observationName)
	if err != nil || attached {
		t.Fatalf("IsAttached = %v, %v; want false, nil from the live client list", attached, err)
	}
	sid := string(bd.SessionID)
	wantCalls(t, "unpaired", client.calls(), batchLabel(bd.SessionID), "view "+sid, "clients "+sid)
}

// lookupCounter counts BindingTable.Lookup calls and can fail them.
type lookupCounter struct {
	BindingTable
	lookups int
	err     error
}

func (l *lookupCounter) Lookup(name SessionName) ([]Binding, error) {
	l.lookups++
	if l.err != nil {
		return nil, l.err
	}
	return l.BindingTable.Lookup(name)
}

// TestIsAttachedLooksUpOnce is AC 18 (first half): the prefetch reuses the
// resolve's one lookup.
func TestIsAttachedLooksUpOnce(t *testing.T) {
	ctx := context.Background()
	client, p, bd := observationLive(t)
	observationAttachApp(t, client.Fake, bd)
	counter := &lookupCounter{BindingTable: p.binder.store}
	p.binder.store = counter
	client.reset()

	if _, err := p.IsAttached(ctx, observationName); err != nil {
		t.Fatalf("IsAttached: %v", err)
	}
	if counter.lookups != 1 {
		t.Errorf("Lookup calls = %d, want 1", counter.lookups)
	}
	wantCalls(t, "is-attached", client.calls(), batchLabel(bd.SessionID))
}

// TestIsAttachedLookupErrorIssuesNoBatch is AC 18 (second half) / E19: a store
// error is returned as is and never read as "no candidate".
func TestIsAttachedLookupErrorIssuesNoBatch(t *testing.T) {
	ctx := context.Background()
	client, p, _ := observationLive(t)
	storeErr := errors.New("binding store unreadable")
	p.binder.store = &lookupCounter{BindingTable: p.binder.store, err: storeErr}
	client.reset()

	attached, err := p.IsAttached(ctx, observationName)
	if attached || !errors.Is(err, storeErr) {
		t.Fatalf("IsAttached = %v, %v; want false and the store error", attached, err)
	}
	wantCalls(t, "lookup error", client.calls())
}

// TestIsAttachedNoTrustedCandidateIssuesNoBatch is E10: with no stored record
// there is nothing to speculate on, and the op runs as today. The live pane is
// still found live, so this is a real resolve, not a missing pane.
func TestIsAttachedNoTrustedCandidateIssuesNoBatch(t *testing.T) {
	ctx := context.Background()
	const legacy = rex.SessionID("session:old")
	client := newObservationClient()
	client.Sessions = []rex.Session{{ID: legacy, Label: "gc:old"}}
	p := New("acme", client, WithNamespace(Namespace{labels: []string{"gc:acme", "gc:old"}}))
	if err := p.StartNew(ctx, observationName, Config{Argv: []string{"claude"}}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	bd, ok := mustBinding(t)(p.Binding(observationName))
	if !ok || bd.SessionID != legacy {
		t.Fatalf("binding = %+v, %v; want the pane in the legacy session %s", bd, ok, legacy)
	}
	observationAttachApp(t, client.Fake, bd)
	if err := p.binder.store.Drop(observationName); err != nil {
		t.Fatalf("drop the stored record: %v", err)
	}
	client.reset()

	// With no record, the rescan knows only the name: the town tab for the
	// session-label fallback. The namespace keeps the legacy session accepted,
	// and it is the only one that answers.
	attached, err := p.IsAttached(ctx, observationName)
	if err != nil || !attached {
		t.Fatalf("IsAttached = %v, %v; want true, nil: the live pane is found without a record", attached, err)
	}
	for _, c := range client.calls() {
		if len(c) >= 5 && c[:5] == "batch" {
			t.Errorf("Rex calls = %q, want no batch without a stored candidate", client.calls())
		}
	}
}
