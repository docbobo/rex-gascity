package provider

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/docbobo/rex-gascity/internal/rex"
)

// TestOpViewsReplaysASeededClientList pins REQ-006 / AC 8: a seeded client
// list is the first answer for its key, replayed with zero client calls.
func TestOpViewsReplaysASeededClientList(t *testing.T) {
	ctx := context.Background()
	client := newObservationClient()
	views := bundleViews(client, bundleClients)
	app := []rex.ClientInfo{{ID: "c1", Kind: "app"}}
	views.seed("session:acme", "", []rex.ReadResult{
		{View: rex.SessionView{SessionID: "session:acme"}},
		{Clients: app},
	})

	for i := 0; i < 2; i++ {
		got, err := views.ListClients(ctx, "session:acme")
		if err != nil || !reflect.DeepEqual(got, app) {
			t.Fatalf("ListClients #%d = %+v, %v; want the seeded list", i+1, got, err)
		}
	}
	if _, err := views.SessionView(ctx, "session:acme"); err != nil {
		t.Fatalf("SessionView: %v", err)
	}
	if got := client.counts("session:acme"); got != (opReadCounts{}) {
		t.Errorf("reads = %+v, want none: view and client list were seeded", got)
	}
}

// TestOpViewsReplaysAClientListError pins the read-through half of AC 8: the
// first error is replayed, not retried, as ADR-0042 does for views.
func TestOpViewsReplaysAClientListError(t *testing.T) {
	ctx := context.Background()
	client := newObservationClient()
	client.ListClientsErr = rex.ErrUnavailable
	views := newOpViews(client)

	for i := 0; i < 2; i++ {
		if _, err := views.ListClients(ctx, "session:acme"); !errors.Is(err, rex.ErrUnavailable) {
			t.Fatalf("ListClients #%d err = %v, want ErrUnavailable", i+1, err)
		}
	}
	if got := client.counts("session:acme").listClients; got != 1 {
		t.Errorf("client calls = %d, want 1", got)
	}
}

// TestOpViewsSeedsNoClientListWithoutItsView pins REQ-005 pairing (AC 17,
// reader half): a client list is never seeded when its paired view failed, so
// neither answer comes from the batch and each read reaches the client once.
// The order of those live reads is Task 5's is-attached assertion.
func TestOpViewsSeedsNoClientListWithoutItsView(t *testing.T) {
	ctx := context.Background()
	client := newObservationClient()
	views := bundleViews(client, bundleClients)
	views.seed("session:acme", "", []rex.ReadResult{
		{Err: fmt.Errorf("%w: view: scripted", rex.ErrBatchRead)},
		{Clients: []rex.ClientInfo{{ID: "c1", Kind: "app"}}},
	})

	got, err := views.ListClients(ctx, "session:acme")
	if err != nil || len(got) != 0 {
		t.Errorf("ListClients = %+v, %v; want the live (empty) list, not the unpaired batched one", got, err)
	}
	if _, err := views.SessionView(ctx, "session:acme"); err != nil {
		t.Fatalf("SessionView: %v", err)
	}
	if got := client.counts("session:acme"); got.views != 1 || got.listClients != 1 {
		t.Errorf("reads = %+v, want one live view and one live client list", got)
	}
}

// TestOpViewsSeedKeepsAnExistingAnswer: seeding never overwrites a first
// answer.
func TestOpViewsSeedKeepsAnExistingAnswer(t *testing.T) {
	ctx := context.Background()
	client := newObservationClient()
	client.View = rex.SessionView{Label: "live"}
	views := bundleViews(client, bundleClients)
	if _, err := views.SessionView(ctx, "session:acme"); err != nil {
		t.Fatalf("SessionView: %v", err)
	}
	views.seed("session:acme", "", []rex.ReadResult{{View: rex.SessionView{Label: "seeded"}}, {}})
	got, err := views.SessionView(ctx, "session:acme")
	if err != nil || got.Label != "live" {
		t.Errorf("SessionView = %+v, %v; want the first (live) answer", got, err)
	}
}

// TestOpViewsSeedDoesNotPairAClientListWithAnEarlierView pins REQ-005's
// same-batch pairing when the view key already holds an answer: the earlier
// view keeps it, so this call admits no view and therefore no client list. The
// op then reads the client list live, as it does today.
func TestOpViewsSeedDoesNotPairAClientListWithAnEarlierView(t *testing.T) {
	ctx := context.Background()
	client := newObservationClient()
	client.View = rex.SessionView{SessionID: "session:acme", Label: "live"}
	views := bundleViews(client, bundleClients)
	if _, err := views.SessionView(ctx, "session:acme"); err != nil {
		t.Fatalf("SessionView: %v", err)
	}

	views.seed("session:acme", "", []rex.ReadResult{
		{View: rex.SessionView{Label: "batched"}},
		{Clients: []rex.ClientInfo{{ID: "c1", Kind: "app"}}},
	})

	if got, err := views.SessionView(ctx, "session:acme"); err != nil || got.Label != "live" {
		t.Errorf("SessionView = %+v, %v; want the earlier live view", got, err)
	}
	got, err := views.ListClients(ctx, "session:acme")
	if err != nil || len(got) != 0 {
		t.Errorf("ListClients = %+v, %v; want the live (empty) list, not the unpaired batched one", got, err)
	}
	if c := client.counts("session:acme"); c.listClients != 1 {
		t.Errorf("client reads = %d, want 1 live read", c.listClients)
	}
}

// bundleViews is an observation reader configured with one prefetch bundle, so
// a unit test can seed what that bundle's batch answers.
func bundleViews(c attachReader, kind bundleKind) *opViews {
	v := newOpViews(c)
	v.bundle = kind
	return v
}

// TestOpViewsReplaysSeededPaneReads pins the pane reads' replay (slices 2 and
// 3): a process or program-status answer batched with its view is the first
// answer for that pane, replayed with zero single reads.
func TestOpViewsReplaysSeededPaneReads(t *testing.T) {
	ctx := context.Background()
	info := rex.ProcessInfo{LastExit: &rex.ExitStatus{ExitCode: 2}, Foreground: &rex.Process{PID: 7}}
	status := rex.ProgramStatus{Records: []rex.ProgramStatusRecord{{ID: "r1", State: "working"}}}
	for _, tc := range []struct {
		name  string
		kind  bundleKind
		seed  rex.ReadResult
		check func(*testing.T, *opViews)
	}{
		{"process", bundleProcess, rex.ReadResult{Process: info}, func(t *testing.T, v *opViews) {
			for i := 0; i < 2; i++ {
				got, err := v.BlockProcess(ctx, "session:acme", "block:1")
				if err != nil || !reflect.DeepEqual(got, info) {
					t.Fatalf("BlockProcess #%d = %+v, %v; want the batched answer", i+1, got, err)
				}
			}
		}},
		{"program status", bundleStatus, rex.ReadResult{Status: status}, func(t *testing.T, v *opViews) {
			for i := 0; i < 2; i++ {
				got, err := v.BlockProgramStatus(ctx, "session:acme", "block:1")
				if err != nil || !reflect.DeepEqual(got, status) {
					t.Fatalf("BlockProgramStatus #%d = %+v, %v; want the batched answer", i+1, got, err)
				}
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newObservationClient()
			views := bundleViews(client, tc.kind)
			views.seed("session:acme", "block:1", []rex.ReadResult{
				{View: rex.SessionView{SessionID: "session:acme"}},
				tc.seed,
			})
			tc.check(t, views)
			if got := client.counts("session:acme"); got != (opReadCounts{}) {
				t.Errorf("reads = %+v, want none: the pane read was seeded with its view", got)
			}
		})
	}
}

// TestOpViewsSeedsNoPaneReadForAnotherPane pins the pane key: a batch answers
// the pane it addressed, never a sibling pane of the same session.
func TestOpViewsSeedsNoPaneReadForAnotherPane(t *testing.T) {
	ctx := context.Background()
	client := newObservationClient()
	client.Processes = map[rex.BlockID]rex.ProcessInfo{"block:2": {}}
	views := bundleViews(client, bundleProcess)
	views.seed("session:acme", "block:1", []rex.ReadResult{
		{View: rex.SessionView{SessionID: "session:acme"}},
		{Process: rex.ProcessInfo{Foreground: &rex.Process{PID: 7}}},
	})
	got, err := views.BlockProcess(ctx, "session:acme", "block:2")
	if err != nil || got.Foreground != nil {
		t.Errorf("BlockProcess(block:2) = %+v, %v; want the live (empty) answer", got, err)
	}
	if c := client.counts("session:acme"); c.blockProcess != 1 {
		t.Errorf("process reads = %d, want 1 live read for the unpinned pane", c.blockProcess)
	}
}

// TestOpViewsSeedsNoPaneReadWithoutItsView pins the pairing for the pane reads:
// a failed batched view admits no process or status answer either, so the op
// reads the pane live and sees today's error class.
func TestOpViewsSeedsNoPaneReadWithoutItsView(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []bundleKind{bundleProcess, bundleStatus} {
		client := newObservationClient()
		views := bundleViews(client, kind)
		views.seed("session:acme", "block:1", []rex.ReadResult{
			{Err: fmt.Errorf("%w: view: scripted", rex.ErrBatchRead)},
			{Process: rex.ProcessInfo{Foreground: &rex.Process{PID: 7}}},
		})
		if _, err := views.BlockProcess(ctx, "session:acme", "block:1"); err != nil {
			t.Fatalf("kind %v: BlockProcess: %v", kind, err)
		}
		if got := client.counts("session:acme"); got.blockProcess != 1 {
			t.Errorf("kind %v: process reads = %d, want one live read", kind, got.blockProcess)
		}
	}
}
