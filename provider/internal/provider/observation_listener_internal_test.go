package provider

import (
	"context"
	"testing"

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
