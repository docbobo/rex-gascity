package provider

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/docbobo/rex-gascity/internal/listenerstate"
	"github.com/docbobo/rex-gascity/internal/prochost"
	"github.com/docbobo/rex-gascity/internal/rex"
	"github.com/docbobo/rex-gascity/internal/rex/faketest"
)

func TestProcessAlive(t *testing.T) {
	exited := &rex.ExitStatus{}
	shell := &rex.Process{Name: "zsh", Path: "/bin/zsh", Argv0: "-zsh"}
	agent := rex.Process{Name: "node", Path: "/usr/bin/node", Argv0: "/opt/bin/claude"}

	tests := []struct {
		name  string
		info  rex.ProcessInfo
		names []string
		want  Liveness
	}{
		{"last exit beats a matching foreground", rex.ProcessInfo{LastExit: exited, Foreground: &agent}, []string{"claude"}, LivenessDead},
		{"last exit with no names", rex.ProcessInfo{LastExit: exited}, nil, LivenessDead},
		{"last exit beats a matching ancestor", rex.ProcessInfo{LastExit: exited, Ancestors: []rex.Process{agent}}, []string{"claude"}, LivenessDead},
		{"empty names and no exit is alive", rex.ProcessInfo{Foreground: shell}, nil, LivenessAlive},
		{"foreground matches by argv0 basename", rex.ProcessInfo{Foreground: &agent}, []string{"claude"}, LivenessAlive},
		{"foreground matches by name", rex.ProcessInfo{Foreground: &agent}, []string{"node"}, LivenessAlive},
		{"ancestor matches", rex.ProcessInfo{Foreground: shell, Ancestors: []rex.Process{agent}}, []string{"claude"}, LivenessAlive},
		// Rex reports the script an interpreter runs, so node /path/to/claude
		// matches the agent name that gc configures.
		{"foreground matches an interpreter script", rex.ProcessInfo{Foreground: &rex.Process{Name: "node", Path: "/usr/bin/node", Script: "/path/to/claude"}}, []string{"claude"}, LivenessAlive},
		{"ancestor matches an interpreter script", rex.ProcessInfo{Foreground: shell, Ancestors: []rex.Process{{Name: "bun", Script: "/opt/bin/claude"}}}, []string{"claude"}, LivenessAlive},
		// The pack matches a script argument with or without its extension.
		{"script matches without its extension", rex.ProcessInfo{Foreground: &rex.Process{Name: "deno", Script: "/work/agent.js"}}, []string{"agent"}, LivenessAlive},
		{"script matches with its extension", rex.ProcessInfo{Foreground: &rex.Process{Name: "npx", Script: "/work/agent.js"}}, []string{"agent.js"}, LivenessAlive},
		{"readable script with no match is dead", rex.ProcessInfo{Foreground: &rex.Process{Name: "node", Script: "/path/to/other"}}, []string{"claude"}, LivenessDead},
		// A fully readable table with no match is a definite dead.
		{"shell only, agent missing", rex.ProcessInfo{Foreground: shell, Ancestors: []rex.Process{*shell}}, []string{"claude"}, LivenessDead},
		// An empty table (the launcher is not at the agent yet) cannot be
		// resolved into dead: gc reads the empty answer as alive.
		{"empty table is unknown", rex.ProcessInfo{}, []string{"claude"}, LivenessUnknown},
		// An opaque process with no readable identity could be the agent.
		{"opaque process is unknown", rex.ProcessInfo{Foreground: &rex.Process{PID: 7}}, []string{"claude"}, LivenessUnknown},
		// Readable non-match plus an opaque process is still unknown.
		{"opaque ancestor with a readable foreground is unknown", rex.ProcessInfo{Foreground: shell, Ancestors: []rex.Process{{PID: 7}}}, []string{"claude"}, LivenessUnknown},
		// Empty names never match a readable non-matching process: dead, not
		// unknown, because the table was readable.
		{"empty names never match", rex.ProcessInfo{Foreground: shell}, []string{""}, LivenessDead},
		// The one name rule is exact equality: no suffix match.
		{"sh does not match bash", rex.ProcessInfo{Foreground: &rex.Process{Name: "bash", Argv0: "bash"}}, []string{"sh"}, LivenessDead},
		{"a suffix does not match", rex.ProcessInfo{Foreground: &rex.Process{Name: "claude-code", Argv0: "claude-code"}}, []string{"claude"}, LivenessDead},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := processAlive(tt.info, tt.names); got != tt.want {
				t.Errorf("processAlive = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestWrapperNameParity is AC-4: the foreground name is a wrapper (`coreutils`
// on the author's Nix host) while argv0 and path name the agent. The document
// mapping preserves exactly the four fields prochost.Candidates reads, so the
// cached and live candidate lists are identical and processAlive answers
// exactly what that one candidate rule offers. No field is substituted and no
// second matching rule is introduced.
func TestWrapperNameParity(t *testing.T) {
	foreground := rex.Process{
		PID:   4100,
		Name:  "coreutils",
		Argv0: "claude",
		Path:  "/nix/store/00000000000000000000000000000000-claude/bin/claude",
	}
	live := &rex.ProcessInfo{Foreground: &foreground}

	// The document path maps the same four fields the live path passes.
	doc := listenerstate.Process{Foreground: &listenerstate.ProcInfo{
		PID: 4100, Name: "coreutils", Argv0: "claude", Path: foreground.Path,
	}}
	cached := processInfoFrom(doc)
	if cached.Foreground == nil {
		t.Fatal("processInfoFrom dropped the foreground")
	}
	if cached.Foreground.PID != foreground.PID ||
		cached.Foreground.Name != foreground.Name ||
		cached.Foreground.Argv0 != foreground.Argv0 ||
		cached.Foreground.Path != foreground.Path {
		t.Errorf("processInfoFrom foreground = %+v, want PID/Name/Argv0/Path of %+v",
			*cached.Foreground, foreground)
	}

	// Pin the one candidate list both sides pass, so a change to either the
	// mapping or the matching rule fails here.
	liveCandidates := prochost.Candidates(foreground.Name, foreground.Argv0, foreground.Path, foreground.Script)
	cachedCandidates := prochost.Candidates(cached.Foreground.Name, cached.Foreground.Argv0,
		cached.Foreground.Path, cached.Foreground.Script)
	if !reflect.DeepEqual(cachedCandidates, liveCandidates) {
		t.Fatalf("cached candidates = %q, live = %q; want identical lists", cachedCandidates, liveCandidates)
	}
	// argv0 names the agent and the path's base is the agent's binary, so the
	// wrapper name never hides the real command.
	if !prochost.Match(liveCandidates, []string{"claude"}) {
		t.Fatalf("candidates %q do not offer claude", liveCandidates)
	}

	for _, name := range []string{"claude", "coreutils", "sleep"} {
		want := LivenessDead
		if prochost.Match(liveCandidates, []string{name}) {
			want = LivenessAlive
		}
		if got := processAlive(*live, []string{name}); got != want {
			t.Errorf("processAlive(%q) = %v, want %v from the pinned candidates %q",
				name, got, want, liveCandidates)
		}
	}
}

// TestProcessAliveStaysLive is AC-4's routing half (Q3): name matching never
// goes through the document, which carries no Script. ProcessAlive resolves
// live and its answer equals processAlive over the same ProcessInfo.
func TestProcessAliveStaysLive(t *testing.T) {
	ctx := context.Background()
	client, p, bd := observationLive(t)

	wrapper := rex.ProcessInfo{Foreground: &rex.Process{
		PID: 4100, Name: "coreutils", Argv0: "claude", Path: "/nix/store/x/bin/claude",
	}}
	// A live process whose agent name is only in Script: the document drops
	// that field, so an Alive answer proves the live read answered.
	scripted := rex.ProcessInfo{Foreground: &rex.Process{
		PID: 4100, Name: "coreutils", Script: "/opt/bin/claude",
	}}

	for _, tt := range []struct {
		name string
		info rex.ProcessInfo
	}{{"wrapper argv0", wrapper}, {"script only", scripted}} {
		t.Run(tt.name, func(t *testing.T) {
			client.Processes = map[rex.BlockID]rex.ProcessInfo{bd.BlockID: tt.info}
			client.reset()
			got, err := p.ProcessAlive(ctx, observationName, []string{"claude"})
			if err != nil {
				t.Fatalf("ProcessAlive: %v", err)
			}
			if want := processAlive(tt.info, []string{"claude"}); got != want {
				t.Errorf("ProcessAlive = %v, want processAlive = %v over the same ProcessInfo", got, want)
			}
			if got != LivenessAlive {
				t.Errorf("ProcessAlive = %v, want alive", got)
			}
			wantOpReads(t, "process-alive", client.counts(bd.SessionID), opReadCounts{views: 1, blockProcess: 1})
		})
	}
}

func TestIsRunningTreatsVanishedPaneAsStopped(t *testing.T) {
	fake := faketest.New()
	fake.Sessions = []rex.Session{{ID: "session:gc:acme", Label: "gc:acme"}}
	fake.View = rex.SessionView{
		Windows: []rex.Window{{
			ID:     "window:Indigo",
			Label:  "Rig: Indigo",
			Blocks: []rex.Block{{ID: "block:dog-1", Label: "dog-1"}},
		}},
	}
	fake.ProcessErr = fmt.Errorf("rex block.method: %w", rex.ErrNotFound)
	p := New("acme", fake)

	running, err := p.IsRunning(context.Background(), "Indigo--dog-1")
	if err != nil || running {
		t.Errorf("IsRunning = %v, %v; want false, nil", running, err)
	}
}
