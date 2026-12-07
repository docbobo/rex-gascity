// Package faketest provides a fake rex.Client for provider-core tests. It
// stands in for the external Rex server; the real client is exercised
// separately against a fake `rex` binary on PATH.
package faketest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/docbobo/rex-gascity/internal/rex"
	"github.com/docbobo/rex-gascity/internal/rex/fakerex/fakestate"
)

// CreatedWindow records a NewWindow call.
type CreatedWindow struct {
	SessionID rex.SessionID
	Label     string
	Spec      rex.LaunchSpec
}

// CreatedSplit records a NewSplit call.
type CreatedSplit struct {
	SessionID rex.SessionID
	Anchor    rex.BlockID
	Direction string
	Side      string
	Spec      rex.LaunchSpec
}

// SentKeys records a SendKeys call.
type SentKeys struct {
	SessionID rex.SessionID
	BlockID   rex.BlockID
	Keys      []string
}

// MoveWindowCall records a MoveWindow call, whether it succeeded, was a no-op,
// or failed.
type MoveWindowCall struct {
	SessionID rex.SessionID
	WindowID  rex.WindowID
	Before    rex.WindowID
}

// LabelCall records one SetSessionLabel, SetWindowLabel or SetBlockLabel call.
type LabelCall struct {
	Kind      string // "session", "window" or "block"
	SessionID rex.SessionID
	WindowID  rex.WindowID
	BlockID   rex.BlockID
	Label     string
}

// Fake is a recording rex.Client. Its methods are safe for concurrent use.
// Tests set and read its fields directly; do that only while no method call
// is in flight (before starting goroutines, or after they finish).
type Fake struct {
	mu sync.Mutex
	// callbackHeld is set while ReadBatch runs ReadBatchFunc under mu, so a
	// callback that calls a Fake method fails loudly instead of deadlocking on
	// the lock it already holds. It is atomic because the guard runs before
	// the lock is taken.
	callbackHeld atomic.Bool

	Sessions []rex.Session
	View     rex.SessionView
	// Views, when set, supersedes View per session.
	Views map[rex.SessionID]rex.SessionView

	// Processes is the process state BlockProcess reports, keyed by block.
	Processes map[rex.BlockID]rex.ProcessInfo

	// ProcessFunc, when non-nil, supersedes Processes. It is called with the
	// fake's lock held, so it must not call Fake methods; tests use it to model
	// a pane whose program exits between calls.
	ProcessFunc func(rex.BlockID) rex.ProcessInfo

	// VanishedBlocks lists blocks whose BlockProcess returns rex.ErrNotFound,
	// as Rex does for a pane whose program exited and closed its block.
	VanishedBlocks map[rex.BlockID]bool

	// Formats is the rendered output BlockFormat reports, keyed by block.
	Formats map[rex.BlockID]string

	// FormatFunc, when non-nil, supersedes Formats. It is called with the
	// fake's lock held, so it must not call Fake methods; tests use it to
	// model output that changes between calls.
	FormatFunc func(rex.BlockID) string

	// FormatErr, when set, is returned by BlockFormat instead of output.
	FormatErr error

	// FormatCtxFunc, when non-nil, supersedes FormatFunc, Formats and
	// FormatErr. Unlike FormatFunc it receives the call's context and runs
	// without the fake's lock held, so a test can fail one call, stall until
	// the context ends, or delay a read, the way a real Rex read under
	// exec.CommandContext behaves (internal/rex/cli/cli.go:48). The call is
	// recorded in BlockCalls before the hook runs.
	FormatCtxFunc func(ctx context.Context, block rex.BlockID) (string, error)

	// BlockCalls records each block-method call with the session that held the
	// block, so tests can assert the provider scopes the call correctly. The
	// recording stops at MaxBlockCalls; see boundedAppend.
	BlockCalls []BlockCall

	CreatedSessions   []string
	CreatedWindows    []CreatedWindow
	CreatedSplits     []CreatedSplit
	ClosedBlocks      []rex.BlockID
	DestroyedSessions []rex.SessionID
	SentKeys          []SentKeys

	// WriteErr, ProcessErr and SendKeysErr, when set, are returned by those
	// methods.
	WriteErr    error
	ProcessErr  error
	SendKeysErr error
	// SendKeysErrSeq, when non-empty, is consumed one entry per SendKeys call
	// before SendKeysErr applies. A nil entry is a delivered send.
	SendKeysErrSeq []error

	// CloseBlockErr and DestroySessionErr, when set, are returned by those
	// methods before they change anything.
	CloseBlockErr     error
	DestroySessionErr error

	// ListSessionsCalls and SessionViewCalls count calls to those methods.
	ListSessionsCalls int
	SessionViewCalls  int

	// ListSessionsErr and SessionViewErr, when set, are returned by those
	// methods.
	ListSessionsErr error
	SessionViewErr  error

	// NotFoundSessions lists sessions for which SessionView returns
	// rex.ErrNotFound, as Rex does for a session that no longer exists.
	NotFoundSessions map[rex.SessionID]bool

	// Clients is what ListClients reports for every session.
	Clients []rex.ClientInfo

	// ProgramStatuses is the program status BlockProgramStatus reports, keyed by
	// block.
	ProgramStatuses map[rex.BlockID]rex.ProgramStatus

	// ProgramStatusFunc and WriteFunc, when non-nil, supersede the plain
	// maps for those methods. They are called with the fake's lock held, so
	// they must not call Fake methods; tests use them to model a program
	// that reacts to typed input between calls (ProgramStatusFunc) or to
	// observe the order of writes (WriteFunc).
	ProgramStatusFunc func(rex.BlockID) rex.ProgramStatus
	WriteFunc         func(sid rex.SessionID, block rex.BlockID, text string)

	// ListClientsErr and ProgramStatusErr, when set, are returned by those
	// methods.
	ListClientsErr   error
	ProgramStatusErr error

	// ReadBatchErr, when set, is ReadBatch's invocation error: no read runs.
	// It models a `rex do` that exits non-zero.
	ReadBatchErr error
	// ReadBatchFunc, when non-nil, replaces the default ReadBatch and returns
	// canned results, so a batched answer can differ from the live single
	// read that follows it. It is called with the fake's lock held, so like
	// ProgramStatusFunc it must not call Fake methods; such a call panics
	// instead of deadlocking.
	ReadBatchFunc func([]rex.Read) ([]rex.ReadResult, error)
	// ReadBatchCalls records the reads of each ReadBatch invocation with a
	// valid, non-empty read list, before any error check.
	ReadBatchCalls [][]rex.Read

	// InputModes is the terminal input mode BlockInputMode reports, keyed by
	// block. A block with no entry answers DefaultInputMode.
	InputModes map[rex.BlockID]rex.InputMode
	// InputModeErr, when set, is returned by BlockInputMode.
	InputModeErr error
	// InputModeStall makes BlockInputMode block until its own context is done
	// and then return ctx.Err(), modelling a Rex read that never answers. The
	// wait happens without the fake's lock held.
	InputModeStall bool
	// InputModeReads records each BlockInputMode call. It is kept apart from
	// BlockCalls so the op sequences existing tests assert stay unchanged.
	InputModeReads []BlockCall

	// ClearErr, when set, is returned by BlockClear after the call is
	// recorded.
	ClearErr error

	// MoveWindowCalls records every MoveWindow call before any error check, so
	// an empty record proves no call was made at all. Only a call that
	// succeeds changes View.Windows.
	MoveWindowCalls []MoveWindowCall
	// MoveWindowErr, when set, is returned by MoveWindow after the call is
	// recorded.
	MoveWindowErr error

	// LabelCalls records every SetSessionLabel, SetWindowLabel and
	// SetBlockLabel call, before any error check. LabelErr, when set, is
	// returned by those methods after the call is recorded.
	LabelCalls []LabelCall
	LabelErr   error
}

// DefaultInputMode is what BlockInputMode answers for a block with no
// InputModes entry: a raw-ish interactive pane, the fake binary's default too.
var DefaultInputMode = rex.InputMode{Echo: true, Canonical: false, Signals: true}

// BlockCall records one block-method call.
type BlockCall struct {
	SessionID rex.SessionID
	BlockID   rex.BlockID
	Op        string
	// Text is the written text for Op "write"; empty for other ops.
	Text string
}

func New() *Fake { return &Fake{} }

func (f *Fake) CreateSession(_ context.Context, label string) (rex.SessionID, error) {
	f.lock()
	defer f.mu.Unlock()
	f.CreatedSessions = append(f.CreatedSessions, label)
	id := rex.SessionID("session:" + label)
	st := fakestate.NewState()
	for _, s := range f.Sessions {
		st.AddSession(&fakestate.Session{ID: string(s.ID), Label: s.Label})
	}
	st.AddSession(&fakestate.Session{ID: string(id), Label: label})
	f.projectSessionsLocked(st)
	return id, nil
}

func (f *Fake) NewWindow(_ context.Context, sid rex.SessionID, label string, spec rex.LaunchSpec) (rex.WindowID, rex.BlockID, error) {
	f.lock()
	defer f.mu.Unlock()
	f.CreatedWindows = append(f.CreatedWindows, CreatedWindow{SessionID: sid, Label: label, Spec: spec})
	st, err := f.hydrationLocked(sid)
	if err != nil {
		return "", "", err
	}
	ses, err := st.Session(string(sid))
	if err != nil {
		return "", "", rex.ErrNotFound
	}
	wid, block := rex.WindowID("window:"+label), rex.BlockID("block:"+spec.Label)
	// The new window's only block is focused, as the binary fake's newWindow
	// sets it; AddWindow makes the window active when the session has none.
	ses.AddWindow(&fakestate.Window{
		ID:           string(wid),
		Label:        label,
		FocusedBlock: string(block),
		Blocks:       []*fakestate.Block{{ID: string(block), Label: spec.Label}},
	})
	f.projectLocked(st, sid)
	return wid, block, nil
}

func (f *Fake) NewSplit(_ context.Context, sid rex.SessionID, anchor rex.BlockID, direction, side string, spec rex.LaunchSpec) (rex.BlockID, error) {
	f.lock()
	defer f.mu.Unlock()
	f.CreatedSplits = append(f.CreatedSplits, CreatedSplit{SessionID: sid, Anchor: anchor, Direction: direction, Side: side, Spec: spec})
	st, err := f.hydrationLocked(sid)
	if err != nil {
		return "", err
	}
	ses, err := st.Session(string(sid))
	if err != nil {
		return "", rex.ErrNotFound
	}
	w, err := anchorWindowLocked(ses, anchor)
	if err != nil {
		return "", err
	}
	block := rex.BlockID("block:" + spec.Label)
	// The binary fake's newSplit keeps the window's focus where it is.
	w.Blocks = append(w.Blocks, &fakestate.Block{ID: string(block), Label: spec.Label})
	f.projectLocked(st, sid)
	return block, nil
}

func (f *Fake) CloseBlock(_ context.Context, sid rex.SessionID, block rex.BlockID) error {
	f.lock()
	defer f.mu.Unlock()
	f.ClosedBlocks = append(f.ClosedBlocks, block)
	if f.CloseBlockErr != nil {
		return f.CloseBlockErr
	}
	st, err := f.hydrationLocked(sid)
	if err != nil {
		return err
	}
	ses, err := st.Session(string(sid))
	if err != nil {
		return rex.ErrNotFound
	}
	if !ses.Remove(string(block)) {
		return fmt.Errorf("block %s: %w", block, rex.ErrNotFound)
	}
	// A closed pane has no process: drop any recorded liveness so a block ID
	// reused by a relaunched pane starts live, as a fresh Rex block does.
	delete(f.Processes, block)
	f.projectLocked(st, sid)
	return nil
}

// MoveWindow reorders the acting session's windows as Rex's session.move_window
// does: wid moves just before before, or to the end when before is "". The call
// is recorded first; then MoveWindowErr, before == wid, or an unknown id fail
// it without changing the order.
func (f *Fake) MoveWindow(_ context.Context, sid rex.SessionID, wid, before rex.WindowID) error {
	f.lock()
	defer f.mu.Unlock()
	f.MoveWindowCalls = append(f.MoveWindowCalls, MoveWindowCall{SessionID: sid, WindowID: wid, Before: before})
	if f.MoveWindowErr != nil {
		return f.MoveWindowErr
	}
	st, err := f.hydrationLocked(sid)
	if err != nil {
		return err
	}
	ses, err := st.Session(string(sid))
	if err != nil {
		return rex.ErrNotFound
	}
	changed, err := ses.MoveWindow(string(wid), string(before))
	if err != nil {
		if errors.Is(err, fakestate.ErrFail) {
			return fmt.Errorf("move window %s before itself: bad_request", wid)
		}
		return fmt.Errorf("move window %s before %s: %w", wid, before, rex.ErrNotFound)
	}
	if changed {
		f.projectLocked(st, sid)
	}
	return nil
}

// DestroySession removes the session and its view, as Rex does. An unknown
// session answers rex.ErrNotFound.
func (f *Fake) DestroySession(_ context.Context, sid rex.SessionID) error {
	f.lock()
	defer f.mu.Unlock()
	if f.DestroySessionErr != nil {
		return f.DestroySessionErr
	}
	// Session records are the whole list, not one facet view: a label created
	// twice leaves two records under one id, so destroy every match before
	// projecting the state.
	st := fakestate.NewState()
	for _, s := range f.Sessions {
		st.AddSession(&fakestate.Session{ID: string(s.ID), Label: s.Label})
	}
	found := false
	for st.RemoveSession(string(sid)) {
		found = true
	}
	if !found {
		return rex.ErrNotFound
	}
	f.projectSessionsLocked(st)
	delete(f.Views, sid)
	f.DestroyedSessions = append(f.DestroyedSessions, sid)
	return nil
}

func (f *Fake) SessionView(_ context.Context, sid rex.SessionID) (rex.SessionView, error) {
	f.lock()
	defer f.mu.Unlock()
	f.SessionViewCalls++
	if f.NotFoundSessions[sid] {
		return rex.SessionView{}, rex.ErrNotFound
	}
	if f.SessionViewErr != nil {
		return rex.SessionView{}, f.SessionViewErr
	}
	v := f.View
	if sv, ok := f.Views[sid]; ok {
		v = sv
	}
	v.Windows = cloneWindows(v.Windows)
	v.SessionID = sid
	if v.Label == "" {
		for _, s := range f.Sessions {
			if s.ID == sid {
				v.Label = s.Label
			}
		}
	}
	return v, nil
}

func (f *Fake) ListSessions(_ context.Context) ([]rex.Session, error) {
	f.lock()
	defer f.mu.Unlock()
	f.ListSessionsCalls++
	if f.ListSessionsErr != nil {
		return nil, f.ListSessionsErr
	}
	return slices.Clone(f.Sessions), nil
}

// SetSessionLabel renames a session and the view SessionView reports for it.
func (f *Fake) SetSessionLabel(_ context.Context, sid rex.SessionID, label string) error {
	f.lock()
	defer f.mu.Unlock()
	f.LabelCalls = append(f.LabelCalls, LabelCall{Kind: "session", SessionID: sid, Label: label})
	if f.LabelErr != nil {
		return f.LabelErr
	}
	for i := range f.Sessions {
		if f.Sessions[i].ID == sid {
			f.Sessions[i].Label = label
		}
	}
	if f.Views != nil {
		if v, ok := f.Views[sid]; ok {
			v.Label = label
			f.Views[sid] = v
			return nil
		}
	}
	if f.View.SessionID == sid || f.View.Label == "" {
		f.View.Label = label
	}
	return nil
}

// SetWindowLabel renames a window in the view SessionView reports for sid.
func (f *Fake) SetWindowLabel(_ context.Context, sid rex.SessionID, wid rex.WindowID, label string) error {
	f.lock()
	defer f.mu.Unlock()
	f.LabelCalls = append(f.LabelCalls, LabelCall{Kind: "window", SessionID: sid, WindowID: wid, Label: label})
	if f.LabelErr != nil {
		return f.LabelErr
	}
	relabelWindow := func(v *rex.SessionView) {
		for i := range v.Windows {
			if v.Windows[i].ID == wid {
				v.Windows[i].Label = label
			}
		}
	}
	if f.Views != nil {
		if v, ok := f.Views[sid]; ok {
			relabelWindow(&v)
			f.Views[sid] = v
			return nil
		}
	}
	relabelWindow(&f.View)
	return nil
}

// SetBlockLabel renames a pane in the view SessionView reports for sid.
func (f *Fake) SetBlockLabel(_ context.Context, sid rex.SessionID, bid rex.BlockID, label string) error {
	f.lock()
	defer f.mu.Unlock()
	f.LabelCalls = append(f.LabelCalls, LabelCall{Kind: "block", SessionID: sid, BlockID: bid, Label: label})
	if f.LabelErr != nil {
		return f.LabelErr
	}
	relabelBlock := func(v *rex.SessionView) {
		for i := range v.Windows {
			for j := range v.Windows[i].Blocks {
				if v.Windows[i].Blocks[j].ID == bid {
					v.Windows[i].Blocks[j].Label = label
				}
			}
		}
	}
	if f.Views != nil {
		if v, ok := f.Views[sid]; ok {
			relabelBlock(&v)
			f.Views[sid] = v
			return nil
		}
	}
	relabelBlock(&f.View)
	return nil
}

func (f *Fake) BlockProcess(_ context.Context, sid rex.SessionID, block rex.BlockID) (rex.ProcessInfo, error) {
	f.lock()
	defer f.mu.Unlock()
	f.record(sid, block, "process")
	if f.ProcessErr != nil {
		return rex.ProcessInfo{}, f.ProcessErr
	}
	if f.VanishedBlocks[block] {
		return rex.ProcessInfo{}, rex.ErrNotFound
	}
	if f.ProcessFunc != nil {
		return f.ProcessFunc(block), nil
	}
	return f.Processes[block], nil
}

func (f *Fake) BlockFormat(ctx context.Context, sid rex.SessionID, block rex.BlockID) (string, error) {
	hook, formatFunc, format, formatErr := f.blockFormatState(sid, block)
	if hook != nil {
		return hook(ctx, block)
	}
	if formatErr != nil {
		return "", formatErr
	}
	if formatFunc != nil {
		return formatFunc(block), nil
	}
	return format, nil
}

// blockFormatState records the call and snapshots the reply under f.mu. The
// deferred unlock covers a recording-bound panic, so a test that recovers the
// panic can keep using the fake (see MaxBlockCalls).
func (f *Fake) blockFormatState(sid rex.SessionID, block rex.BlockID) (hook func(context.Context, rex.BlockID) (string, error), formatFunc func(rex.BlockID) string, format string, formatErr error) {
	f.lock()
	defer f.mu.Unlock()
	f.record(sid, block, "format")
	return f.FormatCtxFunc, f.FormatFunc, f.Formats[block], f.FormatErr
}

func (f *Fake) BlockWrite(ctx context.Context, sid rex.SessionID, block rex.BlockID, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f.lock()
	defer f.mu.Unlock()
	boundedAppend(&f.BlockCalls, BlockCall{SessionID: sid, BlockID: block, Op: "write", Text: text})
	if f.WriteFunc != nil {
		f.WriteFunc(sid, block, text)
	}
	return f.WriteErr
}

func (f *Fake) SendKeys(_ context.Context, sid rex.SessionID, block rex.BlockID, keys ...string) error {
	f.lock()
	defer f.mu.Unlock()
	f.record(sid, block, "send-key")
	f.SentKeys = append(f.SentKeys, SentKeys{SessionID: sid, BlockID: block, Keys: keys})
	if len(f.SendKeysErrSeq) > 0 {
		err := f.SendKeysErrSeq[0]
		f.SendKeysErrSeq = f.SendKeysErrSeq[1:]
		return err
	}
	return f.SendKeysErr
}

func (f *Fake) ListClients(_ context.Context, _ rex.SessionID) ([]rex.ClientInfo, error) {
	f.lock()
	defer f.mu.Unlock()
	if f.ListClientsErr != nil {
		return nil, f.ListClientsErr
	}
	return slices.Clone(f.Clients), nil
}

func (f *Fake) BlockProgramStatus(_ context.Context, sid rex.SessionID, block rex.BlockID) (rex.ProgramStatus, error) {
	f.lock()
	defer f.mu.Unlock()
	f.record(sid, block, "program_status")
	if f.ProgramStatusErr != nil {
		return rex.ProgramStatus{}, f.ProgramStatusErr
	}
	if f.ProgramStatusFunc != nil {
		return f.ProgramStatusFunc(block), nil
	}
	return f.ProgramStatuses[block], nil
}

func (f *Fake) BlockInputMode(ctx context.Context, sid rex.SessionID, block rex.BlockID) (rex.InputMode, error) {
	stall, mode, ok, err := f.inputModeState(sid, block)
	if stall {
		<-ctx.Done()
		return rex.InputMode{}, ctx.Err()
	}
	if err != nil {
		return rex.InputMode{}, err
	}
	if !ok {
		return DefaultInputMode, nil
	}
	return mode, nil
}

// inputModeState records the read and snapshots the reply under f.mu. The
// caller must not hold the lock while it waits on its context, so the lock is
// released here; the deferred unlock also covers a recording-bound panic (see
// MaxBlockCalls).
func (f *Fake) inputModeState(sid rex.SessionID, block rex.BlockID) (stall bool, mode rex.InputMode, ok bool, err error) {
	f.lock()
	defer f.mu.Unlock()
	boundedAppend(&f.InputModeReads, BlockCall{SessionID: sid, BlockID: block, Op: "input_mode"})
	mode, ok = f.InputModes[block]
	return f.InputModeStall, mode, ok, f.InputModeErr
}

func (f *Fake) BlockEvent(_ context.Context, sid rex.SessionID, block rex.BlockID, _ rex.Event) error {
	f.lock()
	defer f.mu.Unlock()
	f.record(sid, block, "event")
	return nil
}

func (f *Fake) BlockClear(_ context.Context, sid rex.SessionID, block rex.BlockID) error {
	f.lock()
	defer f.mu.Unlock()
	f.record(sid, block, "clear")
	return f.ClearErr
}

// lock acquires f.mu, first failing loudly when a ReadBatchFunc callback
// reaches a Fake method (see guardCallbackLock).
// lock acquires f.mu, first failing loudly when a ReadBatchFunc callback
// reaches a Fake method. The guard runs before the lock: taking a lock the
// callback already holds is what would deadlock.
//
// The other lock-held hooks (ProcessFunc, ProgramStatusFunc, WriteFunc, and
// the Func fields above) carry the same restriction; only ReadBatchFunc guards
// it, because a batched read is the natural place to reach for a single read.
func (f *Fake) lock() {
	if f.callbackHeld.Load() {
		panic("faketest: a ReadBatchFunc called a Fake method: the callback runs with the fake's lock held and must not take it (return canned results instead)")
	}
	f.mu.Lock()
}

// record appends a block-method call to the recording. f.mu must be held.
func (f *Fake) record(sid rex.SessionID, block rex.BlockID, op string) {
	boundedAppend(&f.BlockCalls, BlockCall{SessionID: sid, BlockID: block, Op: op})
}

// MaxBlockCalls bounds each recording of block calls, so a loop that cannot
// stop fails its test instead of growing the recording without end. No
// provider test comes close: the heaviest test in an instrumented run of the
// main suite recorded 205 calls.
//
// The bound is a host guard, not a style rule (gcrex-xmcy5tf). A startup wait
// that spun on a zero-length timer polled Rex through this fake tens of
// millions of times; the recording reached 3.4 GB in seconds and 9.5 GB in the
// suite that found it, on a 16 GB host that had 140 MB free and was within
// 0.5 GB of an OOM taking the supervisor and every agent with it. A runaway
// loop now panics in the test that drives it, naming the cause.
const MaxBlockCalls = 100_000

// boundedAppend records one call, refusing to grow the recording past
// MaxBlockCalls. A test that records more block calls than the bound is not
// collecting evidence: it is driving a loop that cannot stop, and every
// iteration adds a call. It fails loudly there instead. See MaxBlockCalls.
func boundedAppend(dst *[]BlockCall, c BlockCall) {
	if len(*dst) >= MaxBlockCalls {
		panic(fmt.Sprintf("faketest: a recording reached its %d-call bound: a Rex call loop is spinning (gcrex-xmcy5tf)", MaxBlockCalls))
	}
	*dst = append(*dst, c)
}

func (f *Fake) Events(_ context.Context, _ rex.SessionID) (<-chan rex.Event, error) {
	f.lock()
	defer f.mu.Unlock()
	return nil, errors.New("events: not implemented")
}

// cloneWindows copies ws and each window's block slice, so a returned view
// does not alias the fake's state.
func cloneWindows(ws []rex.Window) []rex.Window {
	if ws == nil {
		return nil
	}
	out := make([]rex.Window, len(ws))
	for i, w := range ws {
		w.Blocks = slices.Clone(w.Blocks)
		out[i] = w
	}
	return out
}
