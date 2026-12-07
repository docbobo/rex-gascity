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
	views := newOpViews(client)
	app := []rex.ClientInfo{{ID: "c1", Kind: "app"}}
	views.seed("session:acme",
		rex.ReadResult{View: rex.SessionView{SessionID: "session:acme"}},
		rex.ReadResult{Clients: app})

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
	views := newOpViews(client)
	views.seed("session:acme",
		rex.ReadResult{Err: fmt.Errorf("%w: view: scripted", rex.ErrBatchRead)},
		rex.ReadResult{Clients: []rex.ClientInfo{{ID: "c1", Kind: "app"}}})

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
	views := newOpViews(client)
	if _, err := views.SessionView(ctx, "session:acme"); err != nil {
		t.Fatalf("SessionView: %v", err)
	}
	views.seed("session:acme", rex.ReadResult{View: rex.SessionView{Label: "seeded"}}, rex.ReadResult{})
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
	views := newOpViews(client)
	if _, err := views.SessionView(ctx, "session:acme"); err != nil {
		t.Fatalf("SessionView: %v", err)
	}

	views.seed("session:acme",
		rex.ReadResult{View: rex.SessionView{Label: "batched"}},
		rex.ReadResult{Clients: []rex.ClientInfo{{ID: "c1", Kind: "app"}}})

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
