package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/docbobo/rex-gascity/internal/listenerstate"
	"github.com/docbobo/rex-gascity/internal/rex"
	"github.com/docbobo/rex-gascity/internal/rex/cli"
	"github.com/docbobo/rex-gascity/internal/rex/faketest"
)

// TestListenerBuildID pins the one identity the published document must carry to
// be trusted: <version>+<7-char revision>. A devel build, a dirty tree or an
// unknown revision yields no identity at all, so that build always reads live
// (R4).
func TestListenerBuildID(t *testing.T) {
	tests := []struct {
		name string
		rep  buildReport
		want string
	}{
		{
			name: "release",
			rep:  buildReport{Version: "2026.12.02", Revision: "669e4ae2f3b1d4c5"},
			want: "2026.12.02+669e4ae",
		},
		{
			name: "already seven",
			rep:  buildReport{Version: "2026.12.02", Revision: "669e4ae"},
			want: "2026.12.02+669e4ae",
		},
		{
			name: "short revision",
			rep:  buildReport{Version: "2026.12.02", Revision: "669e"},
			want: "2026.12.02+669e",
		},
		{
			name: "devel",
			rep:  buildReport{Revision: "669e4ae2f3b1d4c5"},
			want: "",
		},
		{
			name: "dirty",
			rep:  buildReport{Version: "2026.12.02", Revision: "669e4ae2f3b1d4c5", Modified: true},
			want: "",
		},
		{
			name: "no revision",
			rep:  buildReport{Version: "2026.12.02"},
			want: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := listenerBuildID(tt.rep); got != tt.want {
				t.Errorf("listenerBuildID(%+v) = %q, want %q", tt.rep, got, tt.want)
			}
		})
	}
}

// listenerStateFromViews builds a document holding exactly the sessions a test
// wants the snapshot to answer, in the contract's own shape.
func listenerStateFromViews(views map[rex.SessionID]rex.SessionView) listenerstate.State {
	st := listenerstate.State{
		Schema:   listenerstate.SchemaV1,
		BuildID:  "2026.12.02+669e4ae",
		Sessions: map[string]listenerstate.Session{},
		Blocks:   map[string]listenerstate.Block{},
	}
	for sid, v := range views {
		session := listenerstate.Session{
			Label:          v.Label,
			Revision:       v.Revision,
			ReadAt:         time.Unix(0, 0).UTC(),
			ActiveWindowID: string(v.ActiveWindowID),
		}
		// Required arrays stay non-nil: encoding/json writes a nil slice as
		// null, and the reader rejects null where the schema requires an array
		// (R2). A session with no window is `"windows": []`, a window with no
		// block is `"blocks": []`.
		session.Windows = []listenerstate.Window{}
		for _, w := range v.Windows {
			win := listenerstate.Window{
				WindowID:       string(w.ID),
				Label:          w.Label,
				FocusedBlockID: string(w.FocusedBlockID),
			}
			layer := listenerstate.Layer{Blocks: []listenerstate.BlockRef{}}
			for _, b := range w.Blocks {
				layer.Blocks = append(layer.Blocks, listenerstate.BlockRef{
					BlockID: string(b.ID),
					Flavor:  "terminal",
					Label:   b.Label,
					Owner:   b.Owner,
				})
			}
			win.Layers = []listenerstate.Layer{layer}
			session.Windows = append(session.Windows, win)
		}
		st.Sessions[string(sid)] = session
	}
	return st
}

// TestListenerSnapshotViewMatchesLiveView proves the conversion is the same
// answer a live session.view gives: every field the three observations read
// survives, and nothing the fake reports is dropped on the way in.
func TestListenerSnapshotViewMatchesLiveView(t *testing.T) {
	const sid = rex.SessionID("session:acme")
	fake := faketest.New()
	fake.Views = map[rex.SessionID]rex.SessionView{
		sid: {
			Label:          "[city] Acme",
			ActiveWindowID: "rex-w-0002",
			Revision:       7,
			Windows: []rex.Window{
				{
					ID:             "rex-w-0001",
					Label:          "[rig] one",
					FocusedBlockID: "rex-b-0001",
					Blocks: []rex.Block{
						{ID: "rex-b-0001", Label: "agent", Owner: "c1"},
					},
				},
				{
					ID:             "rex-w-0002",
					Label:          "[rig] two",
					FocusedBlockID: "rex-b-0002",
					Blocks: []rex.Block{
						{ID: "rex-b-0002", Label: "shell"},
					},
				},
			},
		},
	}
	live, err := fake.SessionView(context.Background(), sid)
	if err != nil {
		t.Fatalf("SessionView: %v", err)
	}
	snap := &listenerSnapshot{st: listenerStateFromViews(fake.Views)}
	got, err := snap.view(sid)
	if err != nil {
		t.Fatalf("snapshot view: %v", err)
	}
	if !reflect.DeepEqual(got, live) {
		t.Errorf("snapshot view = %+v, want %+v", got, live)
	}
}

// TestListenerSnapshotUnknownSessionIsNotFound pins the answer for a session the
// document does not hold: rex.ErrNotFound, the same answer a live read gives for
// a session Rex no longer knows, so the resolve classifies it identically.
func TestListenerSnapshotUnknownSessionIsNotFound(t *testing.T) {
	snap := &listenerSnapshot{st: listenerStateFromViews(nil)}
	if _, err := snap.view("session:gone"); !errors.Is(err, rex.ErrNotFound) {
		t.Fatalf("view of an unknown session = %v, want rex.ErrNotFound", err)
	}
}

// TestListenerSnapshotRunningLife pins the report/decision split (plan D1) and
// the settle rule (R12): only a running snapshot at least listenerProcessSettle
// older than the document's published_at is answered, and everything else falls
// through to the caller's live read.
func TestListenerSnapshotRunningLife(t *testing.T) {
	const (
		sid   = rex.SessionID("session:acme")
		block = rex.BlockID("rex-b-0001")
	)
	// Both stamps are the writer's: a whole-second publish with the block read
	// before it. The table varies only the delta between them.
	published := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	settled := published.Add(-listenerProcessSettle)
	running := listenerstate.Process{
		Foreground: &listenerstate.ProcInfo{PID: 4100, Name: "pi", Argv0: "pi", Path: "/home/shady/.local/bin/pi"},
		Ancestors: []listenerstate.ProcInfo{
			{PID: 4000, Name: "bash", Argv0: "bash", Path: "/bin/bash"},
		},
	}
	exited := running
	exited.LastExit = &listenerstate.ExitInfo{ExitCode: 137, Error: "signal: killed"}
	empty := listenerstate.Process{}

	tests := []struct {
		name     string
		readAt   time.Time
		process  listenerstate.Process
		wantOK   bool
		wantStat paneLifeState
	}{
		{name: "settled exactly at the bound", readAt: settled, process: running, wantOK: true, wantStat: paneRunning},
		{name: "settled with margin", readAt: settled.Add(-time.Second), process: running, wantOK: true, wantStat: paneRunning},
		{name: "fresh one nanosecond short", readAt: settled.Add(time.Nanosecond), process: running, wantOK: false},
		{name: "fresh same instant", readAt: published, process: running, wantOK: false},
		{name: "settled last exit", readAt: settled, process: exited, wantOK: false},
		{name: "settled empty process", readAt: settled, process: empty, wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := listenerstate.State{
				Schema:      listenerstate.SchemaV1,
				PublishedAt: published,
				Blocks: map[string]listenerstate.Block{
					string(block): {ReadAt: tt.readAt, Process: tt.process},
				},
			}
			life, ok := (&listenerSnapshot{st: st}).runningLife(sid, block)
			if ok != tt.wantOK {
				t.Fatalf("runningLife ok = %v, want %v", ok, tt.wantOK)
			}
			if !ok {
				if life.state != paneUnknown {
					t.Errorf("unanswered life state = %v, want the zero value", life.state)
				}
				return
			}
			if life.state != tt.wantStat {
				t.Errorf("life state = %v, want %v", life.state, tt.wantStat)
			}
			if life.info.Foreground == nil || life.info.Foreground.PID != 4100 {
				t.Errorf("foreground = %+v, want pid 4100", life.info.Foreground)
			}
			if len(life.info.Ancestors) != 1 || life.info.Ancestors[0].PID != 4000 {
				t.Errorf("ancestors = %+v, want one pid 4000", life.info.Ancestors)
			}
		})
	}

	t.Run("absent block", func(t *testing.T) {
		st := listenerstate.State{Schema: listenerstate.SchemaV1, PublishedAt: published}
		if _, ok := (&listenerSnapshot{st: st}).runningLife(sid, block); ok {
			t.Fatal("runningLife answered for a block the document does not hold")
		}
	})
}

// listenerFixtureDoc loads the committed contract fixture, so every rejection
// case starts from a document the parser accepts.
func listenerFixtureDoc(t *testing.T) map[string]any {
	t.Helper()
	raw, err := os.ReadFile("../../../testdata/listener-state/state.v1.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	return doc
}

// listenerFixtureAtNow is the fixture with a published_at that is fresh now.
func listenerFixtureAtNow(t *testing.T) map[string]any {
	t.Helper()
	doc := listenerFixtureDoc(t)
	doc["published_at"] = time.Now().UTC().Format("2006-01-02T15:04:05.000Z07:00")
	return doc
}

func writeListenerJSON(t *testing.T, dir string, doc any) {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("encode document: %v", err)
	}
	path := listenerstate.Path(dir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir listener dir: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write document: %v", err)
	}
}

// writeListenerAccepted writes a document the reader must accept, and fails at
// the write site when Parse rejects it. The read ops silently fall back to live
// reads on a rejected document, so an invalid fixture would otherwise surface
// as a confusing live-read count in an unrelated assertion. Only a document a
// test deliberately breaks goes through writeListenerJSON or writeListenerRaw.
func writeListenerAccepted(t *testing.T, dir string, doc any) {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("encode document: %v", err)
	}
	if _, err := listenerstate.Parse(raw); err != nil {
		t.Fatalf("document is not accepted: %v\n%s", err, raw)
	}
	path := listenerstate.Path(dir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir listener dir: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write document: %v", err)
	}
}

const testListenerBuildID = "2026.12.02+669e4ae"

// listenerTestProvider is a provider over one city state dir whose own build id
// matches the fixture's.
func listenerTestProvider(t *testing.T, dir string) (*observationClient, *Provider, *bytes.Buffer) {
	t.Helper()
	client := newObservationClient()
	var log bytes.Buffer
	opts := []Option{
		WithListenerBuildID(testListenerBuildID),
		WithWarnings(&log),
	}
	if dir != "" {
		opts = append(opts, WithNamespace(NewNamespaceForDirs(dir)))
	}
	return client, New("acme", client, opts...), &log
}

// resetListenerLog clears the process-wide once-per-reason log so each test
// observes its own lines.
func resetListenerLog() {
	listenerLogged.Range(func(k, _ any) bool {
		listenerLogged.Delete(k)
		return true
	})
}

// TestListenerStateAcceptsAFreshMatchingDocument is REQ-003's happy path: a
// fresh document with this binary's build id answers the observation without a
// live session read.
func TestListenerStateAcceptsAFreshMatchingDocument(t *testing.T) {
	resetListenerLog()
	dir := t.TempDir()
	writeListenerAccepted(t, dir, listenerFixtureAtNow(t))
	client, p, log := listenerTestProvider(t, dir)

	const sid = rex.SessionID("rex-s-0001")
	view, err := p.readObservationViews().SessionView(context.Background(), sid)
	if err != nil {
		t.Fatalf("SessionView: %v", err)
	}
	if view.Label != "[city] Shady Sands" {
		t.Errorf("label = %q, want the document's", view.Label)
	}
	wantOpReads(t, "fresh document", client.counts(sid), opReadCounts{})
	if log.Len() != 0 {
		t.Errorf("log = %q, want no rejection line", log.String())
	}
}

// TestListenerStateRejectsEachClass is REQ-003/REQ-004/REQ-008: every rejection
// class reads live and logs nothing but a distinct reason (REQ-007).
func TestListenerStateRejectsEachClass(t *testing.T) {
	const sid = rex.SessionID("rex-s-0001")

	tests := []struct {
		name string
		// logs is true for a rejection that carries a reason; a document that
		// is merely missing or stale is silence, not a finding (R5, R10).
		logs bool
		// prepare writes the offending state and returns the max-age override.
		prepare func(t *testing.T, dir string) string
	}{
		{
			name:    "missing",
			prepare: func(t *testing.T, dir string) string { return "" },
		},
		{
			name: "unreadable",
			logs: true,
			prepare: func(t *testing.T, dir string) string {
				path := listenerstate.Path(dir)
				if err := os.MkdirAll(path, 0o755); err != nil {
					t.Fatalf("mkdir over the document: %v", err)
				}
				return ""
			},
		},
		{
			name: "torn",
			logs: true,
			prepare: func(t *testing.T, dir string) string {
				writeListenerRaw(t, dir, []byte(`{"schema": "rex.listener.state.v1",`))
				return ""
			},
		},
		{
			name: "unknown key",
			logs: true,
			prepare: func(t *testing.T, dir string) string {
				doc := listenerFixtureAtNow(t)
				doc["extra"] = 1
				writeListenerJSON(t, dir, doc)
				return ""
			},
		},
		{
			name: "another schema",
			logs: true,
			prepare: func(t *testing.T, dir string) string {
				doc := listenerFixtureAtNow(t)
				doc["schema"] = "rex.listener.state.v2"
				writeListenerJSON(t, dir, doc)
				return ""
			},
		},
		{
			name: "empty build id",
			logs: true,
			prepare: func(t *testing.T, dir string) string {
				doc := listenerFixtureAtNow(t)
				doc["build_id"] = ""
				writeListenerJSON(t, dir, doc)
				return ""
			},
		},
		{
			name: "another build",
			logs: true,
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
			dir := t.TempDir()
			t.Setenv("GC_REX_LISTENER_MAX_AGE", tt.prepare(t, dir))
			client, p, log := listenerTestProvider(t, dir)

			if _, err := p.readObservationViews().SessionView(context.Background(), sid); err != nil {
				t.Fatalf("SessionView: %v", err)
			}
			wantOpReads(t, tt.name, client.counts(sid), opReadCounts{views: 1})
			if tt.logs != (log.Len() > 0) {
				t.Errorf("log = %q, want a line = %v for a rejected document", log.String(), tt.logs)
			}
		})
	}
}

func writeListenerRaw(t *testing.T, dir string, raw []byte) {
	t.Helper()
	path := listenerstate.Path(dir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir listener dir: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("write document: %v", err)
	}
}

// TestListenerStateMalformedMaxAgeReadsLiveAndLogsOnce is REQ-004/REQ-007: a
// garbage bound reads live, and the reason is logged once per process, not once
// per read.
func TestListenerStateMalformedMaxAgeReadsLiveAndLogsOnce(t *testing.T) {
	resetListenerLog()
	dir := t.TempDir()
	writeListenerJSON(t, dir, listenerFixtureAtNow(t))
	t.Setenv("GC_REX_LISTENER_MAX_AGE", "not-a-duration")
	client, p, log := listenerTestProvider(t, dir)

	const sid = rex.SessionID("rex-s-0001")
	for i := 0; i < 3; i++ {
		if _, err := p.readObservationViews().SessionView(context.Background(), sid); err != nil {
			t.Fatalf("SessionView: %v", err)
		}
	}
	wantOpReads(t, "malformed max age", client.counts(sid), opReadCounts{views: 3})
	if got := strings.Count(log.String(), "listener:"); got != 1 {
		t.Errorf("log lines = %d (%q), want exactly one per process", got, log.String())
	}
}

// TestListenerStateWithoutNamespaceDirsReadsLive is REQ-011: no state dirs
// means no document path to read, so the observation reads live.
func TestListenerStateWithoutNamespaceDirsReadsLive(t *testing.T) {
	resetListenerLog()
	client, p, _ := listenerTestProvider(t, "")
	const sid = rex.SessionID("rex-s-0001")
	if _, err := p.readObservationViews().SessionView(context.Background(), sid); err != nil {
		t.Fatalf("SessionView: %v", err)
	}
	wantOpReads(t, "no namespace dirs", client.counts(sid), opReadCounts{views: 1})
}

// TestListenerSnapshotMergesRepeatedBlockIDs pins the live adapter's rule
// (provider/internal/rex/cli/cli.go:282-296): a block listed in more than one
// layer is one block, and the first nonempty label and owner win. Retaining both
// entries would let blockOwner read an empty owner and answer "not attached"
// for a box the app displays.
func TestListenerSnapshotMergesRepeatedBlockIDs(t *testing.T) {
	const sid = rex.SessionID("session:acme")
	st := listenerstate.State{
		Schema: listenerstate.SchemaV1,
		Sessions: map[string]listenerstate.Session{
			string(sid): {
				Label: "[city] Acme",
				Windows: []listenerstate.Window{{
					WindowID: "rex-w-0001",
					Layers: []listenerstate.Layer{
						{Blocks: []listenerstate.BlockRef{{BlockID: "rex-b-0001"}}},
						{Blocks: []listenerstate.BlockRef{{BlockID: "rex-b-0001", Label: "agent", Owner: "app1"}}},
						{Blocks: []listenerstate.BlockRef{{BlockID: "rex-b-0001", Label: "other", Owner: "app2"}}},
					},
				}},
			},
		},
	}
	view, err := (&listenerSnapshot{st: st}).view(sid)
	if err != nil {
		t.Fatalf("snapshot view: %v", err)
	}
	if len(view.Windows) != 1 || len(view.Windows[0].Blocks) != 1 {
		t.Fatalf("blocks = %+v, want the repeated id merged into one", view.Windows)
	}
	got := view.Windows[0].Blocks[0]
	if got.Label != "agent" || got.Owner != "app1" {
		t.Errorf("merged block = %+v, want first nonempty label and owner", got)
	}
	if owner := blockOwner(view, "rex-b-0001"); owner != "app1" {
		t.Errorf("blockOwner = %q, want app1", owner)
	}
}

// TestListenerKillSwitchNeverOpensTheDocument pins R3's disabled path
// (docs/listener-state.md:237): with GC_REX_LISTENER_MAX_AGE=0 every read goes
// live and the file is never opened. A malformed document must therefore not be
// parsed and must not log a rejection.
func TestListenerKillSwitchNeverOpensTheDocument(t *testing.T) {
	resetListenerLog()
	dir := t.TempDir()
	writeListenerRaw(t, dir, []byte(`{"schema": "rex.listener.state.v1",`))
	t.Setenv("GC_REX_LISTENER_MAX_AGE", "0")
	client, p, log := listenerTestProvider(t, dir)

	const sid = rex.SessionID("rex-s-0001")
	if _, err := p.readObservationViews().SessionView(context.Background(), sid); err != nil {
		t.Fatalf("SessionView: %v", err)
	}
	wantOpReads(t, "kill switch", client.counts(sid), opReadCounts{views: 1})
	if log.Len() != 0 {
		t.Errorf("log = %q, want nothing: the disabled path must not open the document", log.String())
	}
}

// TestListenerSnapshotMatchesLiveReply proves the two view readers agree for
// the same layer contents: the document view (built from the listener's
// document, which carries listed blocks and no layout) answers the same block
// ids, labels and owners as the live reply, in the same order. Rect is excluded
// because the document cannot carry it, and a layout-only block is excluded
// because no layer lists it.
//
// The live reply is served by a scripted fake rex executable rather than the
// in-repo fakerex, because fakerex's session.view always emits one layer per
// window and this case needs a block repeated across two layers.
func TestListenerSnapshotMatchesLiveReply(t *testing.T) {
	const sid = rex.SessionID("session:acme")
	dir := t.TempDir()
	reply := filepath.Join(dir, "session.view.json")
	const replyJSON = `{
		"session_id":"session:acme","label":"[city] Acme","active_window_id":"window:1","revision":9,
		"windows":[{"window_id":"window:1","label":"[rig] shared","focused_block_id":"block:1",
			"layers":[
				{"blocks":[{"block_id":"block:1","label":"","owner":""},{"block_id":"block:2","label":"two","owner":""}],
				 "layout":{"rect":[0,0,1,1],"split":{"direction":"horizontal","ratio":0.5,
					"before":{"rect":[0,0,0.5,1],"block_id":"block:1"},
					"after":{"rect":[0.5,0,0.5,1],"split":{"direction":"vertical","ratio":0.5,
						"before":{"rect":[0.5,0,0.5,0.5],"block_id":"block:2"},
						"after":{"rect":[0.5,0.5,0.5,0.5],"block_id":"block:9"}}}}}},
				{"blocks":[{"block_id":"block:1","label":"agent","owner":"client:7"},{"block_id":"block:3","label":"three","owner":"client:8"}]}
			]}]
	}`
	if err := os.WriteFile(reply, []byte(replyJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "rex")
	script := "#!/bin/sh\ncat '" + reply + "'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	live, err := (&cli.Client{Bin: bin}).SessionView(context.Background(), sid)
	if err != nil {
		t.Fatalf("SessionView: %v", err)
	}

	// The listener documents only the blocks a layer lists, in layer order.
	st := listenerstate.State{
		Schema: listenerstate.SchemaV1,
		Sessions: map[string]listenerstate.Session{
			string(sid): {
				Label:          "[city] Acme",
				Revision:       9,
				ActiveWindowID: "window:1",
				Windows: []listenerstate.Window{{
					WindowID:       "window:1",
					Label:          "[rig] shared",
					FocusedBlockID: "block:1",
					Layers: []listenerstate.Layer{
						{Blocks: []listenerstate.BlockRef{
							{BlockID: "block:1"},
							{BlockID: "block:2", Label: "two"},
						}},
						{Blocks: []listenerstate.BlockRef{
							{BlockID: "block:1", Label: "agent", Owner: "client:7"},
							{BlockID: "block:3", Label: "three", Owner: "client:8"},
						}},
					},
				}},
			},
		},
	}
	doc, err := (&listenerSnapshot{st: st}).view(sid)
	if err != nil {
		t.Fatalf("snapshot view: %v", err)
	}

	if doc.SessionID != live.SessionID || doc.Label != live.Label ||
		doc.ActiveWindowID != live.ActiveWindowID || doc.Revision != live.Revision {
		t.Errorf("session metadata differs: document %+v, live %+v", doc, live)
	}
	if len(doc.Windows) != 1 || len(live.Windows) != 1 {
		t.Fatalf("windows: document %d, live %d, want 1 each", len(doc.Windows), len(live.Windows))
	}
	dw, lw := doc.Windows[0], live.Windows[0]
	if dw.ID != lw.ID || dw.Label != lw.Label || dw.FocusedBlockID != lw.FocusedBlockID {
		t.Errorf("window metadata differs: document %+v, live %+v", dw, lw)
	}

	// Drop the live-only layout block; every block the document carries must
	// match the live block with the same id, in order.
	var liveDocumented []rex.Block
	for _, b := range lw.Blocks {
		if b.ID != "block:9" {
			liveDocumented = append(liveDocumented, b)
		}
	}
	if got, want := blockKeys(liveDocumented), blockKeys(dw.Blocks); !reflect.DeepEqual(got, want) {
		t.Errorf("blocks differ: live %v, document %v", got, want)
	}
	if len(dw.Blocks) != 3 {
		t.Errorf("document blocks = %d, want 3 (the two layers' repeated id merged)", len(dw.Blocks))
	}

	// The layout-only block is live-only: it appears with no label or owner,
	// and a layer-1 layout-only block still precedes a layer-2 listed block.
	index := map[rex.BlockID]int{}
	for i, b := range lw.Blocks {
		index[b.ID] = i
	}
	if _, ok := index["block:9"]; !ok {
		t.Fatalf("live blocks = %v, want the layout-only block:9", blockKeys(lw.Blocks))
	}
	if i, ok := index["block:3"]; !ok || index["block:9"] > i {
		t.Errorf("block:9 at %d, block:3 at %d; want the layer-1 layout block first", index["block:9"], i)
	}
	if b := lw.Blocks[index["block:9"]]; b.Label != "" || b.Owner != "" {
		t.Errorf("layout-only block = %+v, want empty label and owner", b)
	}
}

// blockKeys is the rect-free identity of a block list, the fields the listener
// document can carry.
type blockKey struct {
	ID    rex.BlockID
	Label string
	Owner string
}

func blockKeys(blocks []rex.Block) []blockKey {
	out := make([]blockKey, 0, len(blocks))
	for _, b := range blocks {
		out = append(out, blockKey{ID: b.ID, Label: b.Label, Owner: b.Owner})
	}
	return out
}
