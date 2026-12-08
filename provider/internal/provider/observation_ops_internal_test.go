package provider

import (
	"context"
	"testing"
	"time"

	"github.com/docbobo/rex-gascity/internal/listenerstate"
	"github.com/docbobo/rex-gascity/internal/rex"
)

// observationSnapshotProvider is a provider over one state dir whose stored
// binding is covered by a document built from the fake's own live view, so the
// three read ops have an accepted snapshot to answer from.
func observationSnapshotProvider(t *testing.T) (*observationClient, *Provider, Binding, string) {
	t.Helper()
	dir := t.TempDir()
	client, p, _ := listenerTestProvider(t, dir)
	ctx := context.Background()
	if err := p.StartNew(ctx, observationName, Config{Argv: []string{"claude"}}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	bd, ok := mustBinding(t)(p.Binding(observationName))
	if !ok {
		t.Fatal("no binding after Start")
	}
	observationAttachApp(t, client.Fake, bd)
	view, err := client.SessionView(ctx, bd.SessionID)
	if err != nil {
		t.Fatalf("SessionView: %v", err)
	}
	client.reset()

	st := listenerStateFromViews(map[rex.SessionID]rex.SessionView{bd.SessionID: view})
	// The fake's view carries no revision, and the reader rejects a session
	// without a positive one.
	session := st.Sessions[string(bd.SessionID)]
	session.Revision = 1

	st.Sessions[string(bd.SessionID)] = session
	st.Blocks[string(bd.BlockID)] = listenerstate.Block{
		ReadAt: time.Now().UTC(),
		Process: listenerstate.Process{
			Foreground: &listenerstate.ProcInfo{PID: 4100, Name: "claude", Argv0: "claude", Path: "/bin/claude"},
		},
	}
	st.PublishedAt = time.Now().UTC()
	writeListenerJSON(t, dir, st)
	return client, p, bd, dir
}

// TestReadOpsUseTheSnapshot is REQ-007: is-running, is-attached and
// get-last-activity are the three read ops, and each answers from an accepted
// snapshot with no session view read and no launch.
func TestReadOpsUseTheSnapshot(t *testing.T) {
	ctx := context.Background()
	client, p, bd, _ := observationSnapshotProvider(t)

	if _, err := p.IsRunning(ctx, string(observationName)); err != nil {
		t.Fatalf("IsRunning: %v", err)
	}
	wantOpReads(t, "is-running", client.counts(bd.SessionID), opReadCounts{})

	if _, err := p.IsAttached(ctx, string(observationName)); err != nil {
		t.Fatalf("IsAttached: %v", err)
	}
	wantOpReads(t, "is-attached", client.counts(bd.SessionID), opReadCounts{listClients: 1})

	if _, err := p.GetLastActivity(ctx, string(observationName)); err != nil {
		t.Fatalf("GetLastActivity: %v", err)
	}
	wantOpReads(t, "get-last-activity", client.counts(bd.SessionID), opReadCounts{listClients: 1, programStatus: 1})
}

// TestMutatingOpsNeverReadTheListenerFile is REQ-007's other half: the mutating
// ops keep their fresh, fail-closed reads. The document on disk is malformed,
// and none of them may even open it — the once-per-process rejection line stays
// empty because the read never happens.
func TestMutatingOpsNeverReadTheListenerFile(t *testing.T) {
	ctx := context.Background()
	resetListenerLog()
	dir := t.TempDir()
	writeListenerRaw(t, dir, []byte("{not json"))
	client, p, log := listenerTestProvider(t, dir)
	if err := p.StartNew(ctx, observationName, Config{Argv: []string{"claude"}}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	bd, ok := mustBinding(t)(p.Binding(observationName))
	if !ok {
		t.Fatal("no binding after Start")
	}
	client.reset()

	if _, err := p.NudgeReport(ctx, string(observationName), "continue", NudgeModeImmediate); err != nil {
		t.Fatalf("NudgeReport: %v", err)
	}
	if _, err := p.KillObject(ctx, string(observationName), KillObjectRequest{
		Object: observeObjectFor(bd), Mode: "corpse",
	}); err != nil {
		t.Fatalf("KillObject: %v", err)
	}
	if err := p.Stop(ctx, string(observationName)); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	if log.Len() != 0 {
		t.Errorf("log = %q, want no listener rejection line", log.String())
	}
}
