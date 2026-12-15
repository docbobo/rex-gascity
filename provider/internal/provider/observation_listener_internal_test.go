package provider

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/docbobo/rex-gascity/internal/listenerstate"
	"github.com/docbobo/rex-gascity/internal/rex"
	"github.com/docbobo/rex-gascity/internal/rex/faketest"
)

// listenerDocumentFor turns one live session view into a document, so a test
// can then vary only the part it is about.
func listenerDocumentFor(view rex.SessionView) listenerstate.State {
	return listenerStateFromViews(map[rex.SessionID]rex.SessionView{view.SessionID: view})
}

// resolveLiveWithSnapshot is one observation's ResolveLive call against a
// document, which is the call IsRunning makes once the ops read the file.
func resolveLiveWithSnapshot(t *testing.T, p *Provider, client *observationClient, st listenerstate.State) bool {
	t.Helper()
	_, ok, err := p.binder.ResolveObserved(context.Background(),
		ResolveRequest{Name: observationName, Mode: ResolveLive},
		newSnapshotViews(client, st))
	if err != nil {
		t.Fatalf("ResolveLive: %v", err)
	}
	return ok
}

// TestLiveOnlyIgnoresACachedDeadReading is REQ-006: the document's report never
// drives the liveness decision. A snapshot that carries a last exit must not
// answer "dead" — liveOnly reads live, sees the running pane, and answers alive.
func TestLiveOnlyIgnoresACachedDeadReading(t *testing.T) {
	ctx := context.Background()
	client, p, bd := observationLive(t)
	view, err := client.SessionView(ctx, bd.SessionID)
	if err != nil {
		t.Fatalf("SessionView: %v", err)
	}
	st := listenerDocumentFor(view)
	st.Blocks[string(bd.BlockID)] = listenerstate.Block{
		Process: listenerstate.Process{
			Foreground: &listenerstate.ProcInfo{PID: 4100, Name: "pi", Argv0: "pi", Path: "/bin/pi"},
			LastExit:   &listenerstate.ExitInfo{ExitCode: 137, Error: "signal: killed"},
		},
	}
	client.reset()

	if ok := resolveLiveWithSnapshot(t, p, client, st); !ok {
		t.Fatal("ResolveLive = false, want true: a cached dead reading must fall through to the live read")
	}
	wantOpReads(t, "is-running cached dead", client.counts(bd.SessionID), opReadCounts{blockProcess: 1})
}

// TestLiveOnlyUsesACachedRunningReading is the other half of REQ-006: a snapshot
// that says running answers the report with no launch at all. The entry is
// stamped with a settled delta (R12), so the document really may answer it.
func TestLiveOnlyUsesACachedRunningReading(t *testing.T) {
	ctx := context.Background()
	client, p, bd := observationLive(t)
	view, err := client.SessionView(ctx, bd.SessionID)
	if err != nil {
		t.Fatalf("SessionView: %v", err)
	}
	published := time.Now().UTC()
	st := listenerDocumentFor(view)
	st.PublishedAt = published
	st.Blocks[string(bd.BlockID)] = listenerstate.Block{
		ReadAt: published.Add(-listenerProcessSettle),
		Process: listenerstate.Process{
			Foreground: &listenerstate.ProcInfo{PID: 4100, Name: "pi", Argv0: "pi", Path: "/bin/pi"},
		},
	}
	client.reset()

	if ok := resolveLiveWithSnapshot(t, p, client, st); !ok {
		t.Fatal("ResolveLive = false, want true from the snapshot's running reading")
	}
	wantOpReads(t, "is-running cached running", client.counts(bd.SessionID), opReadCounts{})
}

// runningSnapshotAt builds the document a settle test reads: the live view's
// structure with one running block whose read_at and the document's
// published_at are explicit, so the settle rule (R12) sees exactly the delta
// the test means. Both stamps are the writer's; no provider clock participates.
func runningSnapshotAt(view rex.SessionView, block rex.BlockID, published, readAt time.Time) listenerstate.State {
	st := listenerDocumentFor(view)
	st.PublishedAt = published
	st.Blocks[string(block)] = listenerstate.Block{
		ReadAt: readAt,
		Process: listenerstate.Process{
			Foreground: &listenerstate.ProcInfo{PID: 4100, Name: "claude", Argv0: "claude", Path: "/bin/claude"},
		},
	}
	return st
}

// TestIsRunningSettledSnapshotMatchesLive is AC-2's settled half: a running
// block read at least listenerProcessSettle before published_at answers from
// the document with no live process read, and the answer equals the live one.
func TestIsRunningSettledSnapshotMatchesLive(t *testing.T) {
	ctx := context.Background()
	client, p, bd := observationLive(t)
	view, err := client.SessionView(ctx, bd.SessionID)
	if err != nil {
		t.Fatalf("SessionView: %v", err)
	}
	published := time.Now().UTC()
	st := runningSnapshotAt(view, bd.BlockID, published, published.Add(-listenerProcessSettle))
	client.reset()

	if ok := resolveLiveWithSnapshot(t, p, client, st); !ok {
		t.Fatal("ResolveLive = false, want true: a settled running block is answered from the document")
	}
	wantOpReads(t, "is-running settled snapshot", client.counts(bd.SessionID), opReadCounts{})

	// The live read of the same pane is the same answer: running.
	client.reset()
	live, err := p.IsRunning(ctx, observationName)
	if err != nil {
		t.Fatalf("IsRunning live: %v", err)
	}
	if !live {
		t.Fatal("IsRunning = false live, want true: the document's settled answer must match the live one")
	}
	wantOpReads(t, "is-running live", client.counts(bd.SessionID), opReadCounts{views: 1, blockProcess: 1})
}

// exitPaneInLiveView models the live state after the pane's child exited and
// the pane closed, as Rex reports it: the block is gone from the session view.
// The document still lists it because it was published before the exit, which
// is exactly the stale running entry the settle rule must refuse.
func exitPaneInLiveView(fake *faketest.Fake, block rex.BlockID) {
	for i := range fake.View.Windows {
		kept := fake.View.Windows[i].Blocks[:0]
		for _, b := range fake.View.Windows[i].Blocks {
			if b.ID != block {
				kept = append(kept, b)
			}
		}
		fake.View.Windows[i].Blocks = kept
	}
}

// TestIsRunningFreshSnapshotReadsLive is AC-2's fresh half: a block read at the
// same instant as published_at answers nothing, so IsRunning makes exactly one
// live BlockProcess call and uses its answer even when the live read now
// reports a last exit the document has not seen. The live view no longer lists
// the pane (the child exited and the pane closed), so that one process read is
// also the last read of the resolve.
func TestIsRunningFreshSnapshotReadsLive(t *testing.T) {
	ctx := context.Background()
	client, p, bd := observationLive(t)
	view, err := client.SessionView(ctx, bd.SessionID)
	if err != nil {
		t.Fatalf("SessionView: %v", err)
	}
	published := time.Now().UTC()
	st := runningSnapshotAt(view, bd.BlockID, published, published)
	client.Processes = map[rex.BlockID]rex.ProcessInfo{
		bd.BlockID: {LastExit: &rex.ExitStatus{ExitCode: 137, Error: "signal: killed"}},
	}
	exitPaneInLiveView(client.Fake, bd.BlockID)
	client.reset()

	if ok := resolveLiveWithSnapshot(t, p, client, st); ok {
		t.Fatal("ResolveLive = true, want false: the live read's last exit must win over a fresh running entry")
	}
	// The one process read is the live one; only the live view read that
	// rechecks the binding after the refusal is added.
	wantOpReads(t, "is-running fresh snapshot", client.counts(bd.SessionID), opReadCounts{views: 1, blockProcess: 1})
}

// TestIsRunningFreshSnapshotUsesLiveExit pins the edge one nanosecond inside the
// bound: still fresh, so the one live read runs and its last exit answers
// instead of the document's running entry.
func TestIsRunningFreshSnapshotUsesLiveExit(t *testing.T) {
	ctx := context.Background()
	client, p, bd := observationLive(t)
	view, err := client.SessionView(ctx, bd.SessionID)
	if err != nil {
		t.Fatalf("SessionView: %v", err)
	}
	published := time.Now().UTC()
	st := runningSnapshotAt(view, bd.BlockID, published,
		published.Add(-listenerProcessSettle+time.Nanosecond))
	client.Processes = map[rex.BlockID]rex.ProcessInfo{
		bd.BlockID: {LastExit: &rex.ExitStatus{ExitCode: 137, Error: "signal: killed"}},
	}
	exitPaneInLiveView(client.Fake, bd.BlockID)
	client.reset()

	if ok := resolveLiveWithSnapshot(t, p, client, st); ok {
		t.Fatal("ResolveLive = true, want false: one nanosecond inside the bound is fresh")
	}
	wantOpReads(t, "is-running fresh edge snapshot", client.counts(bd.SessionID), opReadCounts{views: 1, blockProcess: 1})
}

// snapshotPredating builds a document from view with one part removed, so a
// test can express a document the listener published before a pane existed: the
// pane's session, its window, or its block may be missing (plan R3/ADR-0043).
func snapshotPredating(view rex.SessionView, drop string) listenerstate.State {
	if drop == "session" {
		return listenerStateFromViews(nil)
	}
	st := listenerDocumentFor(view)
	session := st.Sessions[string(view.SessionID)]
	switch drop {
	case "window":
		session.Windows = nil
	case "block":
		for i := range session.Windows {
			session.Windows[i].Layers = nil
		}
	}
	st.Sessions[string(view.SessionID)] = session
	return st
}

// TestResolveLiveFallsBackWhenSnapshotPredatesThePane is the data-integrity
// bug: a document published before a pane existed must not answer a read-only
// observation "not running", and it must not drop the stored binding. The
// resolve repeats live before it decides absence.
func TestResolveLiveFallsBackWhenSnapshotPredatesThePane(t *testing.T) {
	ctx := context.Background()
	for _, drop := range []string{"session", "window", "block"} {
		t.Run(drop, func(t *testing.T) {
			client, p, bd := observationLive(t)
			view, err := client.SessionView(ctx, bd.SessionID)
			if err != nil {
				t.Fatalf("SessionView: %v", err)
			}
			client.reset()
			if ok := resolveLiveWithSnapshot(t, p, client, snapshotPredating(view, drop)); !ok {
				t.Fatal("ResolveLive = false, want true: a snapshot miss must fall back to a live read")
			}
			if _, kept, err := p.Binding(observationName); err != nil || !kept {
				t.Fatalf("binding kept = %v, err = %v; want kept: a snapshot miss must not drop it", kept, err)
			}
			wantOpReads(t, "is-running snapshot miss", client.counts(bd.SessionID), opReadCounts{views: 1, blockProcess: 1})
		})
	}
}

// TestResolveLiveWithoutABindingFallsBackWhenSnapshotPredatesThePane covers the
// scan a read-only observation makes when it has no stored binding: the miss
// comes from findLive itself, not from revalidating a record. A document that
// predates the pane must not answer that scan absent either.
func TestResolveLiveWithoutABindingFallsBackWhenSnapshotPredatesThePane(t *testing.T) {
	ctx := context.Background()
	for _, drop := range []string{"session", "window", "block"} {
		t.Run(drop, func(t *testing.T) {
			client, p, bd := observationLive(t)
			view, err := client.SessionView(ctx, bd.SessionID)
			if err != nil {
				t.Fatalf("SessionView: %v", err)
			}
			if err := p.binder.store.Drop(observationName); err != nil {
				t.Fatalf("drop the stored binding: %v", err)
			}
			client.reset()

			if ok := resolveLiveWithSnapshot(t, p, client, snapshotPredating(view, drop)); !ok {
				t.Fatal("ResolveLive = false, want true: a snapshot miss must fall back to a live scan with no stored binding")
			}
			wantOpReads(t, "is-running snapshot miss, no binding", client.counts(bd.SessionID), opReadCounts{views: 1, blockProcess: 1})
		})
	}
}

// TestResolveFreshFallsBackWhenSnapshotPredatesThePane is the same bug on the
// ResolveFresh callers (is-attached, get-last-activity): a document missing the
// pane's session must not delete the binding it cannot see.
func TestResolveFreshFallsBackWhenSnapshotPredatesThePane(t *testing.T) {
	ctx := context.Background()
	client, p, bd := observationLive(t)
	view, err := client.SessionView(ctx, bd.SessionID)
	if err != nil {
		t.Fatalf("SessionView: %v", err)
	}
	client.reset()
	got, ok, err := p.binder.ResolveObserved(ctx,
		ResolveRequest{Name: observationName, Mode: ResolveFresh},
		newSnapshotViews(client, snapshotPredating(view, "session")))
	if err != nil {
		t.Fatalf("ResolveFresh: %v", err)
	}
	if !ok || got.BlockID != bd.BlockID {
		t.Fatalf("ResolveFresh = %+v, %v; want the live binding %+v", got, ok, bd)
	}
	if _, kept, err := p.Binding(observationName); err != nil || !kept {
		t.Fatalf("binding kept = %v, err = %v; want kept: a snapshot miss must not drop it", kept, err)
	}
	wantOpReads(t, "is-attached snapshot miss", client.counts(bd.SessionID), opReadCounts{views: 1})
}

// TestIsAttachedReadsTheLiveViewWhenTheSnapshotPredatesThePane is the CodeRabbit
// follow-up on docbobo/rex-gascity#370: the resolve falls back to a live read
// when the accepted document predates the pane, so IsAttached's own view read
// must be live too. Replaying the document's rex.ErrNotFound answered an error
// even though the live app owns the pane.
func TestIsAttachedReadsTheLiveViewWhenTheSnapshotPredatesThePane(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	client, p, _ := listenerTestProvider(t, dir)
	if err := p.StartNew(ctx, observationName, Config{Argv: []string{"claude"}}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	bd, ok := mustBinding(t)(p.Binding(observationName))
	if !ok {
		t.Fatal("no binding after Start")
	}
	observationAttachApp(t, client.Fake, bd)

	// The listener has not ticked since the pane started: the document holds no
	// session at all.
	st := listenerStateFromViews(nil)
	st.PublishedAt = time.Now().UTC()
	writeListenerJSON(t, dir, st)
	client.reset()

	attached, err := p.IsAttached(ctx, string(observationName))
	if err != nil {
		t.Fatalf("IsAttached: %v", err)
	}
	if !attached {
		t.Fatal("IsAttached = false, want true: the live app owns the block in the active window")
	}
}

// restartBetweenDocumentAndObservation builds the state a restart leaves
// between the document's publication and the observation: the committed record
// and the live view name the new pane, while the document published before the
// restart still lists the retired pane under the same tab and pane label. The
// retired block is gone from Rex, as it is after its pane closed.
func restartBetweenDocumentAndObservation(t *testing.T) (*observationClient, *Binder, *MemoryStore, Binding, listenerstate.State) {
	t.Helper()
	client := newObservationClient()
	client.Sessions = []rex.Session{{ID: "session:acme", Label: testLabel}}
	client.View = rex.SessionView{
		SessionID: "session:acme",
		Label:     testLabel,
		Windows: []rex.Window{{
			ID:     "window:Indigo",
			Label:  "Rig: Indigo",
			Blocks: []rex.Block{{ID: "block:dog-2", Label: "dog-1"}},
		}},
	}
	client.VanishedBlocks = map[rex.BlockID]bool{"block:dog-1": true}
	store := NewMemoryStore()
	committed := indigoBinding()
	committed.BlockID = "block:dog-2"
	committed.CreatedAt = time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	store.Save(committed)
	binder := NewBinder(client, newBindingTable(store, NewMemoryMetaStore()), testLabel, testTown)
	published := rex.SessionView{
		SessionID: "session:acme",
		Label:     testLabel,
		Windows: []rex.Window{{
			ID:     "window:Indigo",
			Label:  "Rig: Indigo",
			Blocks: []rex.Block{{ID: "block:dog-1", Label: "dog-1"}},
		}},
	}
	return client, binder, store, committed, listenerDocumentFor(published)
}

// TestSnapshotPassDoesNotSaveAnAdoptedBindingOverTheCommittedOne is the restart
// case, not the document-miss case: the document still holds the retired pane
// B1 while the committed record names the restarted pane B2. A snapshot resolve
// may answer from B1, but it must not save the adopted binding over B2: the save
// clears CreatedAt and sets Adopted, and the live retry's scan back to B2 would
// preserve that loss, so Observe could no longer report B2's identity.
func TestSnapshotPassDoesNotSaveAnAdoptedBindingOverTheCommittedOne(t *testing.T) {
	ctx := context.Background()
	for _, mode := range []struct {
		name string
		mode ResolveMode
	}{{"ResolveLive", ResolveLive}, {"ResolveFresh", ResolveFresh}} {
		t.Run(mode.name, func(t *testing.T) {
			client, binder, store, committed, document := restartBetweenDocumentAndObservation(t)
			got, ok, err := binder.ResolveObserved(ctx,
				ResolveRequest{Name: committed.Name, Mode: mode.mode},
				newSnapshotViews(client, document))
			if err != nil || !ok {
				t.Fatalf("%s = %+v, %v; want the committed pane", mode.name, ok, err)
			}
			if !reflect.DeepEqual(got, committed) {
				t.Errorf("%s returned %+v, want the committed binding %+v", mode.name, got, committed)
			}
			saved, present := store.Load(committed.Name)
			if !present || !reflect.DeepEqual(saved, committed) {
				t.Errorf("stored binding after %s = %+v, want the committed record %+v",
					mode.name, saved, committed)
			}
		})
	}
}

// TestSnapshotPassWritesNothingWhenTheLiveRetryFails pins the write itself: the
// document's stale pane is the only pane the first pass can find, and the live
// retry cannot answer. The committed record must survive untouched, not be
// replaced by the adoption the snapshot pass would otherwise save.
func TestSnapshotPassWritesNothingWhenTheLiveRetryFails(t *testing.T) {
	ctx := context.Background()
	client, binder, store, committed, document := restartBetweenDocumentAndObservation(t)
	client.viewErr["session:acme"] = rex.ErrUnavailable
	_, _, err := binder.ResolveObserved(ctx,
		ResolveRequest{Name: committed.Name, Mode: ResolveLive},
		newSnapshotViews(client, document))
	if err == nil {
		t.Fatal("ResolveLive error = nil, want the live read's failure")
	}
	if saved, present := store.Load(committed.Name); !present || !reflect.DeepEqual(saved, committed) {
		t.Errorf("stored binding = %+v, want the committed record %+v untouched", saved, committed)
	}
}

// TestScanPolicySnapshotIsDerivedFromTheReader is REQ-002: findLive derives
// snapshot-ness from the reader it traverses, so one identical policy value
// cannot make a document traversal behave live. The restart fixture's document
// still lists the retired block:dog-1 while the live view names block:dog-2.
func TestScanPolicySnapshotIsDerivedFromTheReader(t *testing.T) {
	ctx := context.Background()

	t.Run("snapshot reader", func(t *testing.T) {
		client, binder, store, committed, document := restartBetweenDocumentAndObservation(t)
		got, ok, err := binder.findLive(ctx, newSnapshotViews(client, document), committed.Name,
			scanPolicy{record: committed, save: true})
		if err != nil {
			t.Fatalf("findLive: %v", err)
		}
		if ok {
			t.Fatalf("findLive = %+v, true; want false: a document traversal must not settle the retired pane", got)
		}
		if saved, present := store.Load(committed.Name); !present || !reflect.DeepEqual(saved, committed) {
			t.Errorf("stored binding = %+v, want the committed record %+v untouched", saved, committed)
		}
	})

	t.Run("live reader", func(t *testing.T) {
		client, binder, store, committed, _ := restartBetweenDocumentAndObservation(t)
		// Start with the document's retired pane stored, not the committed
		// block:dog-2 record: if findLive adopts block:dog-2 without saving it,
		// the store still holds block:dog-1, which differs from the reply.
		stale := committed
		stale.BlockID = "block:dog-1"
		store.Save(stale)
		got, ok, err := binder.findLive(ctx, newOpViews(client), stale.Name,
			scanPolicy{record: stale, save: true})
		if err != nil {
			t.Fatalf("findLive: %v", err)
		}
		if !ok || got.BlockID != "block:dog-2" {
			t.Fatalf("findLive = %+v, %v; want the live pane block:dog-2", got, ok)
		}
		saved, present := store.Load(stale.Name)
		if !present || !reflect.DeepEqual(saved, got) {
			t.Errorf("stored binding = %+v, want the returned binding %+v", saved, got)
		}
	})
}

// TestResolvePassSnapshotComesFromTheReader is REQ-001: a pass derives
// snapshot-ness from the reader it is handed, so a document pass never drops a
// stale record while a live pass still does. The live view has lost the pane,
// while the document published before it vanished still lists block:dog-1.
func TestResolvePassSnapshotComesFromTheReader(t *testing.T) {
	ctx := context.Background()

	fixture := func(t *testing.T) (*observationClient, *Binder, *MemoryStore, Binding, listenerstate.State) {
		t.Helper()
		client := newObservationClient()
		client.Sessions = []rex.Session{{ID: "session:acme", Label: testLabel}}
		client.View = rex.SessionView{
			SessionID: "session:acme",
			Label:     testLabel,
			Windows:   []rex.Window{{ID: "window:Indigo", Label: "Rig: Indigo"}},
		}
		client.VanishedBlocks = map[rex.BlockID]bool{"block:dog-1": true}
		record := indigoBinding()
		store := NewMemoryStore()
		store.Save(record)
		binder := NewBinder(client, newBindingTable(store, NewMemoryMetaStore()), testLabel, testTown)
		published := rex.SessionView{
			SessionID: "session:acme",
			Label:     testLabel,
			Windows: []rex.Window{{
				ID:     "window:Indigo",
				Label:  "Rig: Indigo",
				Blocks: []rex.Block{{ID: "block:dog-1", Label: "dog-1"}},
			}},
		}
		return client, binder, store, record, listenerDocumentFor(published)
	}

	t.Run("snapshot reader", func(t *testing.T) {
		client, binder, store, record, document := fixture(t)
		got, ok, err := binder.resolveLivePass(ctx, newSnapshotViews(client, document), record.Name)
		if err != nil {
			t.Fatalf("resolveLivePass: %v", err)
		}
		if ok {
			t.Fatalf("resolveLivePass = %+v, true; want false from the document's stale pane", got)
		}
		if saved, present := store.Load(record.Name); !present || !reflect.DeepEqual(saved, record) {
			t.Errorf("stored binding = %+v, present = %v; want the record %+v untouched", saved, present, record)
		}
	})

	t.Run("live reader", func(t *testing.T) {
		client, binder, store, record, _ := fixture(t)
		got, ok, err := binder.resolveLivePass(ctx, newOpViews(client), record.Name)
		if err != nil {
			t.Fatalf("resolveLivePass: %v", err)
		}
		if ok {
			t.Fatalf("resolveLivePass = %+v, true; want false: the live view lost the pane", got)
		}
		if saved, present := store.Load(record.Name); present {
			t.Errorf("stored binding = %+v after a live pass; want the stale record dropped", saved)
		}
	})
}
