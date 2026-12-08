package provider

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/docbobo/rex-gascity/internal/listenerstate"
	"github.com/docbobo/rex-gascity/internal/rex"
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
		for _, w := range v.Windows {
			win := listenerstate.Window{
				WindowID:       string(w.ID),
				Label:          w.Label,
				FocusedBlockID: string(w.FocusedBlockID),
			}
			layer := listenerstate.Layer{}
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

// TestListenerSnapshotRunningLife pins the report/decision split (plan D1): only
// a snapshot that says the program is running is answered, and everything else
// falls through to the caller's live read.
func TestListenerSnapshotRunningLife(t *testing.T) {
	const (
		sid   = rex.SessionID("session:acme")
		block = rex.BlockID("rex-b-0001")
	)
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
		process  listenerstate.Process
		wantOK   bool
		wantStat paneLifeState
	}{
		{name: "running", process: running, wantOK: true, wantStat: paneRunning},
		{name: "exited", process: exited, wantOK: false},
		{name: "empty snapshot", process: empty, wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := listenerstate.State{
				Schema:  listenerstate.SchemaV1,
				Blocks: map[string]listenerstate.Block{
					string(block): {Process: tt.process},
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
		if _, ok := (&listenerSnapshot{st: listenerstate.State{}}).runningLife(sid, block); ok {
			t.Fatal("runningLife answered for a block the document does not hold")
		}
	})
}
