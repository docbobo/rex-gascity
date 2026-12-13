package provider

import (
	"context"
	"testing"
	"time"

	"github.com/docbobo/rex-gascity/internal/listenerstate"
	"github.com/docbobo/rex-gascity/internal/rex"
)

// documentObservation starts one live agent whose fake view an app client owns,
// then writes the accepted v2 document a test needs. The default document holds
// that app client and one working program-status record, so every read op can
// answer without a launch; prepare overrides only the part a test is about.
func documentObservation(t *testing.T, prepare func(st *listenerstate.State, bd Binding, client *observationClient)) (*observationClient, *Provider, Binding) {
	t.Helper()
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
	view, err := client.SessionView(ctx, bd.SessionID)
	if err != nil {
		t.Fatalf("SessionView: %v", err)
	}
	st := listenerStateFromViews(map[rex.SessionID]rex.SessionView{bd.SessionID: view})
	session := st.Sessions[string(bd.SessionID)]
	session.Revision = 1
	session.Clients = documentClients(client.Clients)
	st.Sessions[string(bd.SessionID)] = session

	published := time.Now().UTC()
	st.PublishedAt = published
	st.Blocks[string(bd.BlockID)] = listenerstate.Block{
		ReadAt: published.Add(-listenerProcessSettle),
		Process: listenerstate.Process{
			Foreground: &listenerstate.ProcInfo{PID: 4100, Name: "claude", Argv0: "claude", Path: "/bin/claude"},
			Ancestors:  []listenerstate.ProcInfo{},
		},
		ProgramStatus: documentProgramStatus([]rex.ProgramStatusRecord{
			{ID: "r-1", State: "working", UpdatedAt: published},
		}, published),
	}
	if prepare != nil {
		prepare(&st, bd, client)
	}
	writeListenerAccepted(t, dir, st)
	client.reset()
	return client, p, bd
}

// TestIsAttachedEmptyClientsAnswerWithoutALiveCall is REQ-008: [] is a
// definite "no clients", so attachment answers false with no Rex call.
func TestIsAttachedEmptyClientsAnswerWithoutALiveCall(t *testing.T) {
	ctx := context.Background()
	client, p, bd := documentObservation(t, func(st *listenerstate.State, bd Binding, _ *observationClient) {
		session := st.Sessions[string(bd.SessionID)]
		empty := []listenerstate.Client{}
		session.Clients = &empty
		st.Sessions[string(bd.SessionID)] = session
	})
	attached, err := p.IsAttached(ctx, observationName)
	if err != nil {
		t.Fatalf("IsAttached: %v", err)
	}
	if attached {
		t.Fatal("IsAttached = true, want false for an empty client list")
	}
	wantOpReads(t, "is-attached with empty clients", client.counts(bd.SessionID), opReadCounts{})
}

// TestIsAttachedNullClientsGoLive is REQ-008: null means unknown, so the memo
// promotes and the op reads ListClients and the view live.
func TestIsAttachedNullClientsGoLive(t *testing.T) {
	ctx := context.Background()
	client, p, bd := documentObservation(t, func(st *listenerstate.State, bd Binding, _ *observationClient) {
		session := st.Sessions[string(bd.SessionID)]
		session.Clients = nil
		st.Sessions[string(bd.SessionID)] = session
	})
	attached, err := p.IsAttached(ctx, observationName)
	if err != nil {
		t.Fatalf("IsAttached: %v", err)
	}
	if !attached {
		t.Fatal("IsAttached = false, want true from the live app client")
	}
	wantOpReads(t, "is-attached with null clients", client.counts(bd.SessionID), opReadCounts{views: 1, listClients: 1})
}

// TestIsAttachedUnknownClientKindFailsOpenFromTheDocument is REQ-008: a kind gc
// cannot classify answers true, and the document answered it.
func TestIsAttachedUnknownClientKindFailsOpenFromTheDocument(t *testing.T) {
	ctx := context.Background()
	client, p, bd := documentObservation(t, func(st *listenerstate.State, bd Binding, _ *observationClient) {
		session := st.Sessions[string(bd.SessionID)]
		unknown := []listenerstate.Client{{ID: "c1", Kind: "mystery"}}
		session.Clients = &unknown
		st.Sessions[string(bd.SessionID)] = session
	})
	attached, err := p.IsAttached(ctx, observationName)
	if err != nil {
		t.Fatalf("IsAttached: %v", err)
	}
	if !attached {
		t.Fatal("IsAttached = false, want true (fail-open) for an unknown client kind")
	}
	wantOpReads(t, "is-attached with an unknown kind", client.counts(bd.SessionID), opReadCounts{})
}

// TestIsAttachedSnapshotMissReadsLive is REQ-008/REQ-010: a document that
// predates the pane must not answer for it, so the resolve and the attachment
// source both read live.
func TestIsAttachedSnapshotMissReadsLive(t *testing.T) {
	ctx := context.Background()
	client, p, bd := documentObservation(t, func(st *listenerstate.State, bd Binding, _ *observationClient) {
		st.Sessions = map[string]listenerstate.Session{}
	})
	attached, err := p.IsAttached(ctx, observationName)
	if err != nil {
		t.Fatalf("IsAttached: %v", err)
	}
	if !attached {
		t.Fatal("IsAttached = false, want true from the live app client")
	}
	wantOpReads(t, "is-attached with a snapshot miss", client.counts(bd.SessionID), opReadCounts{views: 1, listClients: 1})
}

// TestGetLastActivityProgramRecordsFromTheDocument is REQ-009: the document's
// records reduce with the existing rule — working means now, idle uses the
// newest record time — and the pack-input floor still applies.
func TestGetLastActivityProgramRecordsFromTheDocument(t *testing.T) {
	ctx := context.Background()

	t.Run("working means now", func(t *testing.T) {
		recordsAt := time.Now().UTC().Add(-time.Hour)
		client, p, bd := documentObservation(t, func(st *listenerstate.State, bd Binding, _ *observationClient) {
			block := st.Blocks[string(bd.BlockID)]
			block.ProgramStatus = documentProgramStatus([]rex.ProgramStatusRecord{
				{ID: "r-1", State: "working", UpdatedAt: recordsAt},
			}, st.PublishedAt)
			st.Blocks[string(bd.BlockID)] = block
		})
		before := time.Now().UTC()
		activity, err := p.GetLastActivity(ctx, observationName)
		if err != nil {
			t.Fatalf("GetLastActivity: %v", err)
		}
		if activity.Source != ActivityProgramStatus {
			t.Fatalf("source = %q, want program_status", activity.Source)
		}
		if activity.At.Before(before) {
			t.Errorf("activity = %s, want now (at or after %s)", activity.At, before)
		}
		wantOpReads(t, "get-last-activity working from document", client.counts(bd.SessionID), opReadCounts{})
	})

	t.Run("idle uses the newest record time", func(t *testing.T) {
		idleAt := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
		client, p, bd := documentObservation(t, func(st *listenerstate.State, bd Binding, _ *observationClient) {
			block := st.Blocks[string(bd.BlockID)]
			block.ProgramStatus = documentProgramStatus([]rex.ProgramStatusRecord{
				{ID: "r-1", State: "idle", UpdatedAt: idleAt},
			}, st.PublishedAt)
			st.Blocks[string(bd.BlockID)] = block
		})
		activity, err := p.GetLastActivity(ctx, observationName)
		if err != nil {
			t.Fatalf("GetLastActivity: %v", err)
		}
		if activity.Source != ActivityProgramStatus || !activity.At.Equal(idleAt) {
			t.Errorf("activity = %+v, want the idle record at %s", activity, idleAt)
		}
		wantOpReads(t, "get-last-activity idle from document", client.counts(bd.SessionID), opReadCounts{})
	})

	t.Run("the pack-input floor still applies", func(t *testing.T) {
		idleAt := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
		client, p, bd := documentObservation(t, func(st *listenerstate.State, bd Binding, _ *observationClient) {
			block := st.Blocks[string(bd.BlockID)]
			block.ProgramStatus = documentProgramStatus([]rex.ProgramStatusRecord{
				{ID: "r-1", State: "idle", UpdatedAt: idleAt},
			}, st.PublishedAt)
			st.Blocks[string(bd.BlockID)] = block
		})
		p.noteInput(bd)
		activity, err := p.GetLastActivity(ctx, observationName)
		if err != nil {
			t.Fatalf("GetLastActivity: %v", err)
		}
		if !activity.At.After(idleAt) {
			t.Errorf("activity = %s, want the input floor after the idle record %s", activity.At, idleAt)
		}
		wantOpReads(t, "get-last-activity floored from document", client.counts(bd.SessionID), opReadCounts{})
	})
}

// TestGetLastActivityEmptyRecordsUseFormat is REQ-009: records: [] is a
// successful empty read, so activity takes the block.format fallback exactly as
// today.
func TestGetLastActivityEmptyRecordsUseFormat(t *testing.T) {
	ctx := context.Background()
	client, p, bd := documentObservation(t, func(st *listenerstate.State, bd Binding, _ *observationClient) {
		block := st.Blocks[string(bd.BlockID)]
		block.ProgramStatus = documentProgramStatus(nil, st.PublishedAt)
		st.Blocks[string(bd.BlockID)] = block
	})
	client.Formats = map[rex.BlockID]string{bd.BlockID: "❯ "}
	activity, err := p.GetLastActivity(ctx, observationName)
	if err != nil {
		t.Fatalf("GetLastActivity: %v", err)
	}
	if activity.Source != ActivityFormatPoll {
		t.Errorf("source = %q, want the format-poll fallback", activity.Source)
	}
	wantOpReads(t, "get-last-activity empty records", client.counts(bd.SessionID), opReadCounts{})
}

// TestGetLastActivityNullRecordsGoLive is REQ-009/REQ-010: a null
// program_status reads BlockProgramStatus live once and keeps today's answer.
func TestGetLastActivityNullRecordsGoLive(t *testing.T) {
	ctx := context.Background()
	statusAt := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	client, p, bd := documentObservation(t, func(st *listenerstate.State, bd Binding, _ *observationClient) {
		block := st.Blocks[string(bd.BlockID)]
		block.ProgramStatus = nil
		st.Blocks[string(bd.BlockID)] = block
	})
	client.ProgramStatuses = map[rex.BlockID]rex.ProgramStatus{
		bd.BlockID: {Records: []rex.ProgramStatusRecord{{State: "idle", UpdatedAt: statusAt}}},
	}
	activity, err := p.GetLastActivity(ctx, observationName)
	if err != nil {
		t.Fatalf("GetLastActivity: %v", err)
	}
	if activity.Source != ActivityProgramStatus || !activity.At.Equal(statusAt) {
		t.Errorf("activity = %+v, want the live idle record at %s", activity, statusAt)
	}
	wantOpReads(t, "get-last-activity null records", client.counts(bd.SessionID), opReadCounts{programStatus: 1})
}

// TestObservationV2DocumentRows extends the exact-call floor to a fresh v2
// document: both routed ops answer with no live secondary read, while stale,
// missing, v1 and wrong-build documents keep today's live counts.
func TestObservationV2DocumentRows(t *testing.T) {
	ctx := context.Background()

	t.Run("is-attached fresh v2", func(t *testing.T) {
		client, p, bd := documentObservation(t, nil)
		attached, err := p.IsAttached(ctx, observationName)
		if err != nil {
			t.Fatalf("IsAttached: %v", err)
		}
		if !attached {
			t.Fatal("IsAttached = false, want true from the document's app client")
		}
		wantOpReads(t, "is-attached fresh v2", client.counts(bd.SessionID), opReadCounts{views: 0, listClients: 0})
	})

	t.Run("get-last-activity fresh v2", func(t *testing.T) {
		client, p, bd := documentObservation(t, nil)
		activity, err := p.GetLastActivity(ctx, observationName)
		if err != nil {
			t.Fatalf("GetLastActivity: %v", err)
		}
		if activity.Source != ActivityProgramStatus {
			t.Fatalf("source = %q, want program_status", activity.Source)
		}
		wantOpReads(t, "get-last-activity fresh v2", client.counts(bd.SessionID), opReadCounts{views: 0, programStatus: 0})
	})

	for _, tt := range []struct {
		name    string
		prepare func(t *testing.T, dir string)
	}{
		{name: "missing", prepare: func(t *testing.T, dir string) {}},
		{name: "v1", prepare: func(t *testing.T, dir string) {
			raw := []byte(`{"schema": "rex.listener.state.v1"}`)
			writeListenerRaw(t, dir, raw)
		}},
		{name: "wrong build", prepare: func(t *testing.T, dir string) {
			doc := listenerFixtureAtNow(t)
			doc["build_id"] = "2026.12.02+deadbee"
			writeListenerJSON(t, dir, doc)
		}},
		{name: "stale", prepare: func(t *testing.T, dir string) {
			doc := listenerFixtureDoc(t)
			doc["published_at"] = time.Now().Add(-10 * time.Second).UTC().Format("2006-01-02T15:04:05.000Z07:00")
			writeListenerJSON(t, dir, doc)
		}},
	} {
		t.Run(tt.name+" keeps live counts", func(t *testing.T) {
			resetListenerLog()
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
			client.ProgramStatuses = map[rex.BlockID]rex.ProgramStatus{
				bd.BlockID: {Records: []rex.ProgramStatusRecord{{State: "idle", UpdatedAt: time.Now().UTC()}}},
			}
			tt.prepare(t, dir)
			t.Setenv("GC_REX_LISTENER_MAX_AGE", "")

			client.reset()
			if _, err := p.IsAttached(ctx, observationName); err != nil {
				t.Fatalf("IsAttached: %v", err)
			}
			wantOpReads(t, tt.name+" is-attached", client.counts(bd.SessionID), opReadCounts{views: 1, listClients: 1})

			client.reset()
			if _, err := p.GetLastActivity(ctx, observationName); err != nil {
				t.Fatalf("GetLastActivity: %v", err)
			}
			wantOpReads(t, tt.name+" get-last-activity", client.counts(bd.SessionID), opReadCounts{views: 1, programStatus: 1})
		})
	}
}
