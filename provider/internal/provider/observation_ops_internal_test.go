package provider

import (
	"bytes"
	"context"
	"errors"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/docbobo/rex-gascity/internal/listenerstate"
	"github.com/docbobo/rex-gascity/internal/rex"
)

// documentClients projects a live client list into the document's shape.
func documentClients(clients []rex.ClientInfo) *[]listenerstate.Client {
	if clients == nil {
		return nil
	}
	out := make([]listenerstate.Client, 0, len(clients))
	for _, c := range clients {
		out = append(out, listenerstate.Client{ID: c.ID, Kind: c.Kind})
	}
	return &out
}

// documentProgramStatus projects live records into the document's shape, with a
// zero UpdatedAt becoming a null field.
func documentProgramStatus(records []rex.ProgramStatusRecord, readAt time.Time) *listenerstate.ProgramStatusEntry {
	out := make([]listenerstate.ProgramStatusRecord, 0, len(records))
	for _, r := range records {
		record := listenerstate.ProgramStatusRecord{ID: r.ID, State: r.State, Kind: r.Kind}
		if !r.UpdatedAt.IsZero() {
			at := r.UpdatedAt
			record.UpdatedAt = &at
		}
		out = append(out, record)
	}
	return &listenerstate.ProgramStatusEntry{ReadAt: readAt, Records: out}
}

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

	session.Clients = documentClients(client.Clients)
	st.Sessions[string(bd.SessionID)] = session
	// The block is settled (R12): read at least listenerProcessSettle before the
	// publish, so the accepted document may answer the read ops without a live
	// process read. Its program status carries one working record, so
	// get-last-activity answers from the document too.
	published := time.Now().UTC()
	st.PublishedAt = published
	st.Blocks[string(bd.BlockID)] = listenerstate.Block{
		ReadAt: published.Add(-listenerProcessSettle),
		Process: listenerstate.Process{
			Foreground: &listenerstate.ProcInfo{PID: 4100, Name: "claude", Argv0: "claude", Path: "/bin/claude"},
			// A required array: nil would encode as JSON null, which R2 rejects.
			Ancestors: []listenerstate.ProcInfo{},
		},
		ProgramStatus: documentProgramStatus([]rex.ProgramStatusRecord{
			{ID: "r-1", State: "working", UpdatedAt: published},
		}, published),
	}
	writeListenerAccepted(t, dir, st)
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
	wantOpReads(t, "is-attached", client.counts(bd.SessionID), opReadCounts{})

	if _, err := p.GetLastActivity(ctx, string(observationName)); err != nil {
		t.Fatalf("GetLastActivity: %v", err)
	}
	wantOpReads(t, "get-last-activity", client.counts(bd.SessionID), opReadCounts{})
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

// observationAnswer is the three read ops' answers, compared as one value.
type observationAnswer struct {
	running  bool
	attached bool
	activity LastActivity
}

// observationAnswers runs the three read ops in the order the plan lists them.
func observationAnswers(t *testing.T, p *Provider, name string) observationAnswer {
	t.Helper()
	ctx := context.Background()
	running, err := p.IsRunning(ctx, name)
	if err != nil {
		t.Fatalf("IsRunning: %v", err)
	}
	attached, err := p.IsAttached(ctx, name)
	if err != nil {
		t.Fatalf("IsAttached: %v", err)
	}
	activity, err := p.GetLastActivity(ctx, name)
	if err != nil {
		t.Fatalf("GetLastActivity: %v", err)
	}
	return observationAnswer{running: running, attached: attached, activity: activity}
}

// TestObservationAnswerEquivalence is AC-2: for every acceptance class the three
// read ops answer exactly what the live path answers. The rejection classes are
// the ones TestListenerStateRejectsEachClass enumerates, and each must fall back
// without changing an answer. The fresh case is stricter: a live session.view
// read is made to fail, so the answers can only come from the document, and the
// comment there records the one honesty bound — the cache may be up to the
// freshness bound (contract R3) behind a racing live read.
func TestObservationAnswerEquivalence(t *testing.T) {
	// Program status is the one activity source the document does not hold, so
	// pinning an idle record keeps GetLastActivity deterministic and free of the
	// format-poll write path.
	statusAt := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name string
		// fresh writes an accepted document built from the live view.
		fresh bool
		// prepare writes the offending state and returns the max-age override.
		prepare func(t *testing.T, dir string) string
	}{
		{name: "fresh document", fresh: true},
		{name: "missing", prepare: func(t *testing.T, dir string) string { return "" }},
		{
			name: "unreadable",
			prepare: func(t *testing.T, dir string) string {
				if err := os.MkdirAll(listenerstate.Path(dir), 0o755); err != nil {
					t.Fatalf("mkdir over the document: %v", err)
				}
				return ""
			},
		},
		{
			name: "torn",
			prepare: func(t *testing.T, dir string) string {
				writeListenerRaw(t, dir, []byte(`{"schema": "rex.listener.state.v1",`))
				return ""
			},
		},
		{
			name: "unknown key",
			prepare: func(t *testing.T, dir string) string {
				doc := listenerFixtureAtNow(t)
				doc["extra"] = 1
				writeListenerJSON(t, dir, doc)
				return ""
			},
		},
		{
			name: "another schema",
			prepare: func(t *testing.T, dir string) string {
				doc := listenerFixtureAtNow(t)
				doc["schema"] = "rex.listener.state.v3"
				writeListenerJSON(t, dir, doc)
				return ""
			},
		},
		{
			name: "empty build id",
			prepare: func(t *testing.T, dir string) string {
				doc := listenerFixtureAtNow(t)
				doc["build_id"] = ""
				writeListenerJSON(t, dir, doc)
				return ""
			},
		},
		{
			name: "another build",
			prepare: func(t *testing.T, dir string) string {
				doc := listenerFixtureAtNow(t)
				doc["build_id"] = "2026.12.02+deadbee"
				writeListenerJSON(t, dir, doc)
				return ""
			},
		},
		{
			name: "stale",
			prepare: func(t *testing.T, dir string) string {
				doc := listenerFixtureDoc(t)
				doc["published_at"] = time.Now().Add(-10 * time.Second).UTC().Format("2006-01-02T15:04:05.000Z07:00")
				writeListenerJSON(t, dir, doc)
				return ""
			},
		},
		{
			name: "cache disabled",
			prepare: func(t *testing.T, dir string) string {
				writeListenerJSON(t, dir, listenerFixtureAtNow(t))
				return "0"
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resetListenerLog()
			ctx := context.Background()
			dir := t.TempDir()
			client := newObservationClient()
			ns := NewNamespaceForDirs(dir)

			// One live provider seeds the binding; a second, later provider over
			// the same dir without an identity is the live path the answers are
			// compared against.
			var liveLog, snapLog bytes.Buffer
			live := New("acme", client, WithNamespace(ns), WithWarnings(&liveLog))
			if err := live.StartNew(ctx, observationName, Config{Argv: []string{"claude"}}); err != nil {
				t.Fatalf("Start: %v", err)
			}
			bd, ok := mustBinding(t)(live.Binding(observationName))
			if !ok {
				t.Fatal("no binding after Start")
			}
			observationAttachApp(t, client.Fake, bd)
			client.ProgramStatuses = map[rex.BlockID]rex.ProgramStatus{
				bd.BlockID: {Records: []rex.ProgramStatusRecord{{State: "idle", UpdatedAt: statusAt}}},
			}

			maxAge := ""
			if tt.fresh {
				view, err := client.SessionView(ctx, bd.SessionID)
				if err != nil {
					t.Fatalf("SessionView: %v", err)
				}
				st := listenerStateFromViews(map[rex.SessionID]rex.SessionView{bd.SessionID: view})
				// The fake's view carries no revision, and the reader rejects a
				// session without a positive one.
				session := st.Sessions[string(bd.SessionID)]
				session.Revision = 1
				session.Clients = documentClients(client.Clients)
				st.Sessions[string(bd.SessionID)] = session
				// Settle the block (R12) so the document, not the settle rule,
				// is what keeps this fixture's read live-free: read_at is a
				// full listenerProcessSettle before published_at.
				published := time.Now().UTC()
				st.PublishedAt = published
				st.Blocks[string(bd.BlockID)] = listenerstate.Block{
					ReadAt: published.Add(-listenerProcessSettle),
					Process: listenerstate.Process{
						Foreground: &listenerstate.ProcInfo{PID: 4100, Name: "claude", Argv0: "claude", Path: "/bin/claude"},
						// A required array: nil would encode as JSON null, which R2 rejects.
						Ancestors: []listenerstate.ProcInfo{},
					},
					ProgramStatus: documentProgramStatus(client.ProgramStatuses[bd.BlockID].Records, published),
				}
				writeListenerAccepted(t, dir, st)
			} else if tt.prepare != nil {
				maxAge = tt.prepare(t, dir)
			}
			t.Setenv("GC_REX_LISTENER_MAX_AGE", maxAge)

			snap := New("acme", client,
				WithNamespace(ns),
				WithWarnings(&snapLog),
				WithListenerBuildID(testListenerBuildID),
			)

			if tt.fresh {
				// Only the document can answer now: a live session.view read
				// would error, so a live answer would fail this subtest.
				client.viewErr[bd.SessionID] = errors.New("live session.view read for a fresh document")
			}
			client.reset()
			got := observationAnswers(t, snap, observationName)
			if tt.fresh {
				// The document says this pane is running, attached to its app
				// client, with the session structure the fake's view held when
				// the document was written. The cache may be up to the
				// freshness bound (contract R3) behind a racing live read; the
				// document here was written from that same view, so the answers
				// must match it exactly.
				if !got.running || !got.attached {
					t.Fatalf("fresh document answers running=%v attached=%v, want true/true", got.running, got.attached)
				}
				if got.activity.Source != ActivityProgramStatus || !got.activity.At.Equal(statusAt) {
					t.Fatalf("fresh document activity = %+v, want the program_status record at %s", got.activity, statusAt)
				}
				delete(client.viewErr, bd.SessionID)
			}
			client.reset()
			want := observationAnswers(t, live, observationName)

			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s answers = %+v, live = %+v", tt.name, got, want)
			}
			if tt.fresh && snapLog.Len() != 0 {
				t.Errorf("snapshot log = %q, want no rejection line", snapLog.String())
			}
		})
	}
}
