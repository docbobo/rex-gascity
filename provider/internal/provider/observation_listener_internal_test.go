package provider

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/docbobo/rex-gascity/internal/listenerstate"
	"github.com/docbobo/rex-gascity/internal/rex"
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
// that says running answers the report with no launch at all.
func TestLiveOnlyUsesACachedRunningReading(t *testing.T) {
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
		},
	}
	client.reset()

	if ok := resolveLiveWithSnapshot(t, p, client, st); !ok {
		t.Fatal("ResolveLive = false, want true from the snapshot's running reading")
	}
	wantOpReads(t, "is-running cached running", client.counts(bd.SessionID), opReadCounts{})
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
