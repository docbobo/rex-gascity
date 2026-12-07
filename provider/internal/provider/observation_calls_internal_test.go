package provider

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/docbobo/rex-gascity/internal/rex"
	"github.com/docbobo/rex-gascity/internal/rex/faketest"
)

// observationClient counts the Rex reads the observation tests assert on. It
// wraps the fake in the shape of retireClient: the fake answers, this records
// the call before it delegates, so a count is exact even when the answer is an
// error.
type observationClient struct {
	*faketest.Fake

	mu            sync.Mutex
	views         map[rex.SessionID]int
	listClients   int
	blockProcess  int
	programStatus int
	// batches counts ReadBatch invocations: a batch is one Rex process.
	batches int
	// log is every Rex invocation in order: "view <sid>", "clients <sid>",
	// "list-sessions", "process", "program-status", or
	// "batch(<kind> <sid>, …)" for a batch and the reads inside it.
	log []string
	// viewErr, when set for a session id, is returned instead of the view and
	// is counted like any other read.
	viewErr map[rex.SessionID]error
}

func newObservationClient() *observationClient {
	return &observationClient{
		Fake:    faketest.New(),
		views:   map[rex.SessionID]int{},
		viewErr: map[rex.SessionID]error{},
	}
}

func (c *observationClient) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.views = map[rex.SessionID]int{}
	c.listClients, c.blockProcess, c.programStatus, c.batches = 0, 0, 0, 0
	c.log = nil
}

func (c *observationClient) counts(sid rex.SessionID) opReadCounts {
	c.mu.Lock()
	defer c.mu.Unlock()
	return opReadCounts{
		views:         c.views[sid],
		listClients:   c.listClients,
		blockProcess:  c.blockProcess,
		programStatus: c.programStatus,
		batches:       c.batches,
	}
}

func (c *observationClient) SessionView(ctx context.Context, sid rex.SessionID) (rex.SessionView, error) {
	c.mu.Lock()
	c.views[sid]++
	c.log = append(c.log, "view "+string(sid))
	err := c.viewErr[sid]
	c.mu.Unlock()
	if err != nil {
		return rex.SessionView{}, err
	}
	return c.Fake.SessionView(ctx, sid)
}

func (c *observationClient) ListClients(ctx context.Context, sid rex.SessionID) ([]rex.ClientInfo, error) {
	c.mu.Lock()
	c.listClients++
	c.log = append(c.log, "clients "+string(sid))
	c.mu.Unlock()
	return c.Fake.ListClients(ctx, sid)
}

func (c *observationClient) BlockProcess(ctx context.Context, sid rex.SessionID, block rex.BlockID) (rex.ProcessInfo, error) {
	c.mu.Lock()
	c.blockProcess++
	c.log = append(c.log, "process")
	c.mu.Unlock()
	return c.Fake.BlockProcess(ctx, sid, block)
}

func (c *observationClient) BlockProgramStatus(ctx context.Context, sid rex.SessionID, block rex.BlockID) (rex.ProgramStatus, error) {
	c.mu.Lock()
	c.programStatus++
	c.log = append(c.log, "program-status")
	c.mu.Unlock()
	return c.Fake.BlockProgramStatus(ctx, sid, block)
}

// ListSessions logs the session listing a rescan makes. It is kept out of
// opReadCounts so the existing per-session expectations stay as they are.
func (c *observationClient) ListSessions(ctx context.Context) ([]rex.Session, error) {
	c.mu.Lock()
	c.log = append(c.log, "list-sessions")
	c.mu.Unlock()
	return c.Fake.ListSessions(ctx)
}

// ReadBatch counts a batch as one Rex invocation and logs the reads inside it.
// It is defined here, not inherited from the embedded Fake: Fake.ReadBatch
// calls Fake's own SessionView and would bypass this type's viewErr (the
// embedding hazard, ADR-0043). viewErr applies to a batched view as a per-read
// Err wrapping ErrBatchRead; everything else, including ReadBatchErr and
// ReadBatchFunc, comes from the embedded Fake.
func (c *observationClient) ReadBatch(ctx context.Context, reads []rex.Read) ([]rex.ReadResult, error) {
	labels := make([]string, len(reads))
	failed := map[int]error{}
	c.mu.Lock()
	c.batches++
	for i, r := range reads {
		labels[i] = fmt.Sprintf("%v %s", r.Kind(), r.SessionID())
		if r.Kind() == rex.ReadKindSessionView {
			if err := c.viewErr[r.SessionID()]; err != nil {
				failed[i] = err
			}
		}
	}
	c.log = append(c.log, "batch("+strings.Join(labels, ", ")+")")
	c.mu.Unlock()
	results, err := c.Fake.ReadBatch(ctx, reads)
	if err != nil {
		return nil, err
	}
	for i, ferr := range failed {
		if i < len(results) {
			results[i] = rex.ReadResult{Err: fmt.Errorf("%w: view %s: %v", rex.ErrBatchRead, reads[i].SessionID(), ferr)}
		}
	}
	return results, nil
}

// calls returns the Rex invocation log since the last reset.
func (c *observationClient) calls() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.log)
}

// batchLabel is the log entry of one observation's batch for sid: the view,
// then the bundle's second read.
func batchLabel(sid rex.SessionID, second ...string) string {
	if len(second) == 0 {
		return fmt.Sprintf("batch(view %s, clients %s)", sid, sid)
	}
	return fmt.Sprintf("batch(view %s, %s)", sid, second[0])
}

// wantCalls asserts the exact, ordered Rex invocation log of one op.
func wantCalls(t *testing.T, op string, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s Rex calls = %q, want %q", op, got, want)
	}
}

// opReadCounts is one observation's Rex read tally, per addressed session.
type opReadCounts struct {
	views         int
	listClients   int
	blockProcess  int
	programStatus int
	batches       int
}

func wantOpReads(t *testing.T, op string, got, want opReadCounts) {
	t.Helper()
	if got != want {
		t.Errorf("%s reads = %+v, want %+v", op, got, want)
	}
}

const observationName = "Indigo--dog-1"

// observationLive starts one live agent on the counting client and returns its
// stored binding with the counter at zero, so a test measures only the op it
// calls.
func observationLive(t *testing.T) (*observationClient, *Provider, Binding) {
	t.Helper()
	client := newObservationClient()
	p := New("acme", client)
	if err := p.StartNew(context.Background(), observationName, Config{Argv: []string{"claude"}}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	bd, ok := mustBinding(t)(p.Binding(observationName))
	if !ok {
		t.Fatal("no binding after Start")
	}
	client.reset()
	return client, p, bd
}

// observationAttachApp makes the fake report one app client that owns bd's
// block, displayed in its window, which is the session's active window. That is
// the branch that reads the view again to find the live block location.
func observationAttachApp(t *testing.T, fake *faketest.Fake, bd Binding) {
	t.Helper()
	fake.Clients = []rex.ClientInfo{{ID: "c1", Kind: "app"}}
	found := false
	for i := range fake.View.Windows {
		for j := range fake.View.Windows[i].Blocks {
			if fake.View.Windows[i].Blocks[j].ID == bd.BlockID {
				fake.View.Windows[i].Blocks[j].Owner = "c1"
				fake.View.ActiveWindowID = fake.View.Windows[i].ID
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("block %s is not in the fake view", bd.BlockID)
	}
}

// TestObservationRexCallCounts proves the per-observation read floor: one
// SessionView per addressed session aside from the rescan case, plus the one
// read that is the only source for that op's answer. Before opViews, the
// is-attached row read the view twice.
func TestObservationRexCallCounts(t *testing.T) {
	ctx := context.Background()

	t.Run("is-running", func(t *testing.T) {
		client, p, bd := observationLive(t)
		running, err := p.IsRunning(ctx, observationName)
		if err != nil {
			t.Fatalf("IsRunning: %v", err)
		}
		if !running {
			t.Fatal("IsRunning = false, want true for a live pane")
		}
		// One Rex invocation: the batch reads the view the live resolve
		// revalidates and the process read that is the only liveness source.
		wantOpReads(t, "is-running", client.counts(bd.SessionID), opReadCounts{batches: 1})
		wantCalls(t, "is-running", client.calls(), batchLabel(bd.SessionID, "process "+string(bd.SessionID)))
	})

	t.Run("is-attached", func(t *testing.T) {
		client, p, bd := observationLive(t)
		observationAttachApp(t, client.Fake, bd)
		client.reset()

		attached, err := p.IsAttached(ctx, observationName)
		if err != nil {
			t.Fatalf("IsAttached: %v", err)
		}
		if !attached {
			t.Fatal("IsAttached = false, want true for an app-owned block in the active window")
		}
		// One Rex invocation: the batch reads the view the fresh resolve
		// revalidates and the client list attached classifies (ADR-0043).
		wantOpReads(t, "is-attached", client.counts(bd.SessionID), opReadCounts{batches: 1})
		wantCalls(t, "is-attached", client.calls(), batchLabel(bd.SessionID))
	})

	t.Run("get-last-activity", func(t *testing.T) {
		client, p, bd := observationLive(t)
		client.ProgramStatuses = map[rex.BlockID]rex.ProgramStatus{
			bd.BlockID: {Records: []rex.ProgramStatusRecord{{State: "working", UpdatedAt: time.Now().UTC()}}},
		}
		client.reset()

		act, err := p.GetLastActivity(ctx, observationName)
		if err != nil {
			t.Fatalf("GetLastActivity: %v", err)
		}
		if act.Source != ActivityProgramStatus {
			t.Fatalf("source = %q, want the program_status record", act.Source)
		}
		// One Rex invocation: the batch reads the view the fresh resolve
		// revalidates and the program-status record that decides the source.
		wantOpReads(t, "get-last-activity", client.counts(bd.SessionID), opReadCounts{batches: 1})
		wantCalls(t, "get-last-activity", client.calls(), batchLabel(bd.SessionID, "program-status "+string(bd.SessionID)))
	})
}

// TestObservationRescanReusesView proves REQ-007 on the stale-record path: the
// view revalidate reads is the view the rescan that follows reads, so the same
// session id is read once in one observation.
func TestObservationRescanReusesView(t *testing.T) {
	ctx := context.Background()
	client, p, live := observationLive(t)

	// A stored record whose block no longer exists fails revalidate and sends
	// the resolve into the label scan, which reads the same session's view.
	stale := live
	stale.BlockID = "block:stale"
	if err := p.binder.Record(stale); err != nil {
		t.Fatalf("record the stale binding: %v", err)
	}
	client.reset()

	running, err := p.IsRunning(ctx, observationName)
	if err != nil {
		t.Fatalf("IsRunning: %v", err)
	}
	if !running {
		t.Fatal("IsRunning = false, want true: the scan must rediscover the live pane")
	}
	// The batch answers the stored (stale) record's pane; the view it held
	// sends the resolve into the scan, whose view is that same memoized view,
	// and the rediscovered pane's liveness is one live read.
	wantOpReads(t, "is-running rescan", client.counts(live.SessionID), opReadCounts{blockProcess: 1, batches: 1})
}

// TestOpViewsMemoizesAndReplaysErrors proves the memo's contract directly: a
// second read of one session id answers from the first, and the first error is
// replayed instead of retried, so one observation makes one decision on one
// snapshot.
func TestOpViewsMemoizesAndReplaysErrors(t *testing.T) {
	ctx := context.Background()
	client := newObservationClient()
	client.View = rex.SessionView{Label: "gc:acme", ActiveWindowID: "window:[rig] Indigo"}
	views := newOpViews(client)

	first, err := views.SessionView(ctx, "session:acme")
	if err != nil {
		t.Fatalf("first read: %v", err)
	}
	second, err := views.SessionView(ctx, "session:acme")
	if err != nil {
		t.Fatalf("second read: %v", err)
	}
	if first.Label != second.Label || first.ActiveWindowID != second.ActiveWindowID {
		t.Errorf("replayed view = %+v, want %+v", second, first)
	}
	if got := client.counts("session:acme").views; got != 1 {
		t.Errorf("underlying reads = %d, want 1", got)
	}
	if got := views.reads(); got != 1 {
		t.Errorf("memo reads = %d, want 1", got)
	}

	wantErr := rex.ErrUnavailable
	client.mu.Lock()
	client.viewErr["session:gone"] = wantErr
	client.mu.Unlock()
	if _, err := views.SessionView(ctx, "session:gone"); !errors.Is(err, wantErr) {
		t.Fatalf("first error = %v, want %v", err, wantErr)
	}
	if _, err := views.SessionView(ctx, "session:gone"); !errors.Is(err, wantErr) {
		t.Fatalf("replayed error = %v, want %v", err, wantErr)
	}
	if got := client.counts("session:gone").views; got != 1 {
		t.Errorf("underlying reads after a replay = %d, want 1", got)
	}
}

// TestMutatingPathsReadFreshViews is REQ-008: the shared attachment helper does
// not memoize, and the mutating paths that use it read fresh even after an
// observation has read the same session's view.
func TestMutatingPathsReadFreshViews(t *testing.T) {
	ctx := context.Background()
	client, p, bd := observationLive(t)
	observationAttachApp(t, client.Fake, bd)

	// Each call is its own read, whatever the caller passed.
	client.reset()
	for i := 0; i < 2; i++ {
		if _, err := p.attached(ctx, bd, p.client); err != nil {
			t.Fatalf("attached call %d: %v", i+1, err)
		}
	}
	wantOpReads(t, "attached twice", client.counts(bd.SessionID), opReadCounts{views: 2, listClients: 2})

	// The draft gate reads attachment twice on purpose (ADR-0039): before and
	// after the settle window. A shared view would collapse that to one read.
	p.nudge.draftSettleWindow = time.Millisecond
	client.Formats = map[rex.BlockID]string{bd.BlockID: "❯ "}
	client.reset()
	p.guardComposerDraft(ctx, bd)
	wantOpReads(t, "guardComposerDraft", client.counts(bd.SessionID), opReadCounts{views: 2, listClients: 2})

	// An observation's memo dies with the op: the kill's attachment check reads
	// the view fresh afterwards.
	if _, err := p.IsAttached(ctx, observationName); err != nil {
		t.Fatalf("IsAttached: %v", err)
	}
	client.reset()
	res, err := p.KillObject(ctx, observationName, KillObjectRequest{
		Object: observeObjectFor(bd),
		Mode:   "zombie",
	})
	if err != nil {
		t.Fatalf("KillObject: %v", err)
	}
	if res != "changed" {
		t.Errorf("KillObject = %q, want changed: an app watches the box", res)
	}
	wantOpReads(t, "kill-object", client.counts(bd.SessionID), opReadCounts{views: 1, listClients: 1, blockProcess: 1})
}
