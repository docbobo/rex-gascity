package provider

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/docbobo/rex-gascity/internal/listenerstate"
	"github.com/docbobo/rex-gascity/internal/rex"
	"github.com/docbobo/rex-gascity/internal/rex/faketest"
)

// benchmarkAttachApp gives the fake one app client that owns bd's block in the
// session's active window, the branch attachment needs a view read for.
func benchmarkAttachApp(b *testing.B, fake *faketest.Fake, bd Binding) {
	b.Helper()
	fake.Clients = []rex.ClientInfo{{ID: "c1", Kind: "app"}}
	for i := range fake.View.Windows {
		for j := range fake.View.Windows[i].Blocks {
			if fake.View.Windows[i].Blocks[j].ID == bd.BlockID {
				fake.View.Windows[i].Blocks[j].Owner = "c1"
				fake.View.ActiveWindowID = fake.View.Windows[i].ID
				return
			}
		}
	}
	b.Fatalf("block %s is not in the fake view", bd.BlockID)
}

// benchmarkDocument stages a fresh v2 document over the counting fake and
// returns a provider whose two routed ops answer from it. It is the benchmark
// twin of documentObservation: the measurement is provider method time with no
// live server, so the only reads are the in-memory fake.
func benchmarkDocument(b *testing.B) (*observationClient, *Provider) {
	b.Helper()
	ctx := context.Background()
	dir := b.TempDir()
	client := newObservationClient()
	p := New("acme", client,
		WithNamespace(NewNamespaceForDirs(dir)),
		WithListenerBuildID(testListenerBuildID),
		WithWarnings(io.Discard),
		WithListenerSpawner(func(context.Context, listenerSpawnSpec) error { return nil }),
	)
	if err := p.StartNew(ctx, observationName, Config{Argv: []string{"claude"}}); err != nil {
		b.Fatalf("Start: %v", err)
	}
	bd, ok, bindErr := p.Binding(observationName)
	if bindErr != nil || !ok {
		b.Fatalf("binding: %v, ok=%v", bindErr, ok)
	}
	benchmarkAttachApp(b, client.Fake, bd)
	view, err := client.SessionView(ctx, bd.SessionID)
	if err != nil {
		b.Fatalf("SessionView: %v", err)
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
	raw, err := json.Marshal(st)
	if err != nil {
		b.Fatalf("encode document: %v", err)
	}
	if _, err := listenerstate.Parse(raw); err != nil {
		b.Fatalf("document is not accepted: %v", err)
	}
	path := listenerstate.Path(dir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		b.Fatalf("mkdir listener dir: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		b.Fatalf("write document: %v", err)
	}
	return client, p
}

func BenchmarkIsAttachedFromDocument(b *testing.B) {
	client, p := benchmarkDocument(b)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		client.reset()
		if _, err := p.IsAttached(ctx, observationName); err != nil {
			b.Fatalf("IsAttached: %v", err)
		}
	}
}

func BenchmarkGetLastActivityFromDocument(b *testing.B) {
	client, p := benchmarkDocument(b)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		client.reset()
		if _, err := p.GetLastActivity(ctx, observationName); err != nil {
			b.Fatalf("GetLastActivity: %v", err)
		}
	}
}
