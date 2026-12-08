package provider

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/docbobo/rex-gascity/internal/screen"
)

// Pane text delivery: type text into a resolved pane, observe whether a turn
// started, and run the caller's resend policy. NudgeReport (nudge.go) and
// startup delivery (nudge_delivery.go) both enter through deliverPaneText.
// They supply only policy (mode, backoffs, clear key) and map the result.
// The screen and verdict reads go through panestate.go, the status read
// through programStatusSnapshot (programstatus.go), and the secret guard
// through readingSecret (inputmode.go).

// paneTextRequest is one delivery of text into a resolved pane: the gates, the
// write and submit under one deadline, the confirmation poll, and the optional
// resend ladder. Nudge and startup delivery both build one, so the ladder's
// call order lives in one place; the caller maps the result to its own marker
// or error.
type paneTextRequest struct {
	Binding Binding
	Text    string
	Mode    NudgeMode
	// Backoffs is the delay before each recovery after a delivered-but-
	// unconfirmed attempt. Empty disables recovery.
	Backoffs []time.Duration
	// MaxRecoveries bounds the recovery attempts, so the ladder is
	// len(Backoffs) delays at most. Zero disables recovery.
	MaxRecoveries int
	// RetypeOnLost allows re-typing the text, but only on positive evidence
	// that the pane lost it: no program_status record, a recognized live
	// prompt, and an empty composer. A pane that may still hold the text is
	// never retyped (gcrex-2diucls).
	RetypeOnLost bool
	// Gates are checked right before input reaches the pane, at every point
	// their spec applies to. Startup delivery passes its dialog gate; an
	// ordinary nudge passes the composer draft gate, so each carries its own
	// behavior (#205, REQ-001, ADR-0022).
	Gates []inputGate
}

// attemptKind says what one ladder attempt does to the pane. attemptType types
// the text and submits it; attemptEnterOnly submits again, because the first
// write already left the text in the pane and retyping would duplicate it.
type attemptKind int

const (
	attemptType attemptKind = iota
	attemptEnterOnly
)

// paneTextAttempt is one attempt in the shared ladder: the backoff that
// preceded it (zero for the first), its report, and the error that ended it.
type paneTextAttempt struct {
	Attempt int
	Backoff time.Duration
	Report  NudgeReport
	Err     error
}

// paneTextResult is the last attempt's report and error, plus the attempts
// that ran. LateTurn and Withheld name the two ladder stops that are not a
// delivery failure: a turn that started after the window, and a pane reading
// a secret.
type paneTextResult struct {
	Report   NudgeReport
	Err      error
	Attempts []paneTextAttempt
	LateTurn bool
	// LateTurnStatusOnly marks a late turn that only a program_status record
	// reports: a turn is running, but the record cannot say which input
	// started it. The ladder still stops (a second write would duplicate the
	// seed), while the startup marker keeps the uncertainty (ADR-0038).
	LateTurnStatusOnly bool
	Withheld           bool
	// GateStop is set when a startup dialog gate stopped the ladder before an
	// input call.
	GateStop *startupGateStop
}

// carryLateStatusIntoReport copies a late status record's state and kind into
// the ladder's report so the startup marker names the turn the ladder stopped
// on instead of the idle record the confirmation poll left behind. It copies
// only for a status-only late turn: a screen-only late turn has no status
// record, so an unconditional copy would clear the report's state.
func carryLateStatusIntoReport(report *NudgeReport, snap programStatusSnapshot, statusOnly bool) {
	if !statusOnly {
		return
	}
	report.State, report.Kind = snap.State, snap.Kind
}

// confirmSample is the screen the last confirmation poll observed, and whether
// it observed one. A pane with a status record may never read the screen, so
// the sample can be absent.
type confirmSample struct {
	screen string
	ok     bool
}

// paneAttempt is one try of the ladder: the caller's request, the attempt
// number and kind, and the observations the attempt fills for the resend
// ladder.
type paneAttempt struct {
	req    paneTextRequest
	n      int
	kind   attemptKind
	sample *confirmSample
	base   *paneObservation
}

// deliverPaneText runs the shared pane-delivery ladder: one gated write,
// submit and confirmation per attempt, with the caller's resend delays. It
// stops on a confirmed delivery, a failure, a secret read, or a late turn, and
// reports every attempt so the caller can record its timing.
func (p *Provider) deliverPaneText(ctx context.Context, req paneTextRequest) paneTextResult {
	var res paneTextResult
	res.Attempts = make([]paneTextAttempt, 0, 1+len(req.Backoffs))
	// settledScreen is the screen the last confirmation poll observed, and
	// whether it observed one. The late-turn check compares against it so a
	// turn that starts between the poll and the backoff is still detected.
	var sample confirmSample
	var settledScreen string
	settledOK := false
	// base is the pre-type observation the confirmation poll compares against.
	// It is read on the first typing attempt and reused by every Enter-only
	// recovery, so a turn that starts from the recovery Enter is still seen as
	// newer than the text the pane already held.
	var base paneObservation
	for attempt := 1; ; attempt++ {
		sample = confirmSample{}
		var backoff time.Duration
		kind := attemptType
		if attempt > 1 {
			if attempt-2 >= len(req.Backoffs) {
				return res
			}
			backoff = req.Backoffs[attempt-2]
			if !p.sleepStartupBackoff(ctx, backoff) {
				return res
			}
			// The turn may have started late: gc checks for a busy pane after
			// the backoff and before resending, so a nudge that landed a moment
			// after the confirmation window is not typed twice.
			snap, err := p.programStatusSnapshot(ctx, p.client, req.Binding)
			if err != nil {
				snap = programStatusSnapshot{}
			}
			if kind, statusOnly := lateTurnVerdict(settledScreen, settledOK, p.observePane(ctx, req.Binding, snap)); kind == screen.LateTurn {
				res.LateTurn = true
				res.LateTurnStatusOnly = statusOnly
				carryLateStatusIntoReport(&res.Report, snap, statusOnly)
				return res
			}
			// The resend checks, in the table's published order (#239): the
			// secret guard, then the startup dialog gate. ctrl+u is VKILL in a
			// cooked read: pressed into a password prompt it would erase what a
			// person is typing, so a secret read stops the ladder (#48), and a
			// failed read fails open. A startup dialog that appears during the
			// backoff must not get the clear key or a second seed: Enter would
			// press its selected option (REQ-001). The first pre-resend check
			// reads the screen tail right before the clear, under ctx: the
			// hard stop bounds the pre-write gate only, so a dialog seen and
			// cleared before the first seed still allows the lost-Enter rescue.
			err = p.runInputChecks(ctx, p.preInputChecks(preInputContext{
				point:   inputPreResend,
				name:    string(req.Binding.Name),
				binding: req.Binding,
				readCtx: ctx,
				gates:   req.Gates,
				typed:   true,
			}))
			if err != nil {
				if errors.Is(err, ErrSecretRead) {
					res.Withheld = true
					return res
				}
				var stop *startupGateStop
				if errors.As(err, &stop) {
					res.GateStop = stop
					return res
				}
				res.Err = err
				return res
			}
			// Recover without retyping: the first write already put the text in
			// the pane, so the only safe recovery is another Enter. Retyping
			// (or clearing first) duplicates the seed on a pane that took it,
			// which is exactly gcrex-2diucls. Re-type only on positive evidence
			// that the text is gone: no status record, a recognized live prompt,
			// and an empty composer.
			kind = attemptEnterOnly
			if req.RetypeOnLost && !snap.Present {
				if draft, ok, err := p.sampleComposer(ctx, req.Binding); err == nil && ok && draft == "" {
					kind = attemptType
				}
			}
		}
		report, err := p.deliverPaneTextOnce(ctx, paneAttempt{
			req:    req,
			n:      attempt,
			kind:   kind,
			sample: &sample,
			base:   &base,
		})
		res.Report, res.Err = report, err
		res.Attempts = append(res.Attempts, paneTextAttempt{Attempt: attempt, Backoff: backoff, Report: report, Err: err})
		// A startup dialog gate stopped the attempt before an input call: no
		// further input follows, and the caller maps the stop (REQ-001).
		var stop *startupGateStop
		if errors.As(err, &stop) {
			res.GateStop = stop
			return res
		}
		if err == nil && report.Confirmed {
			return res
		}
		// The pre-clear read passed, but an attempt's own read then saw a
		// secret read: the guard is a snapshot check, so a ctrl+u already
		// pressed stays pressed. Nothing more is typed and resending stops.
		if errors.Is(err, ErrSecretRead) {
			res.Withheld = true
			return res
		}
		// A recovery retype stopped because its own baseline read found a turn
		// that started after the pre-recovery sample. No further input follows:
		// the earlier submit may have landed, and a second write would duplicate
		// it. A working record alone cannot say which input started that turn (a
		// person attached to the pane or a concurrent nudge starts one too), so
		// the caller keeps the startup marker instead of claiming the seed
		// landed (ADR-0038).
		if errors.Is(err, errRecoveryTurnStarted) {
			res.LateTurn = true
			res.LateTurnStatusOnly = true
			return res
		}
		if err != nil {
			return res
		}
		if attempt > req.MaxRecoveries {
			return res
		}
		settledScreen, settledOK = sample.screen, sample.ok
	}
}

// errBeforeTyping marks a parent cancel after the pre-write gate read and
// before any input. Startup delivery calls that canceled readiness; a cancel
// after the write is not (REQ-002).
var errBeforeTyping = errors.New("before typing")

// errRecoveryTurnStarted marks a recovery retype refused because the attempt's
// own baseline read found a turn that had started since the pre-recovery
// sample. The text may already be in the pane, so the ladder reports a late
// turn instead of typing the seed a second time; the record alone does not
// prove whose turn it is (docbobo/rex-gascity#335, ADR-0038).
var errRecoveryTurnStarted = errors.New("recovery turn started")

// deliverPaneTextOnce is one try of the ladder against an already-resolved
// pane: the UTF-8 check, the pool-claim gate, the busy/blocked gate, the
// secret guard, the baseline read, the write and Enter under one submit
// deadline, and the confirmation poll. It takes a binding, not a name, so
// startup delivery types into the pane it launched, not whatever a name
// lookup resolves to after a concurrent stop and start of the same name.
func (p *Provider) deliverPaneTextOnce(ctx context.Context, a paneAttempt) (NudgeReport, error) {
	binding, text, mode := a.req.Binding, a.req.Text, a.req.Mode
	attempt, kind, sample, base := a.n, a.kind, a.sample, a.base
	name := string(binding.Name)
	// Startup delivery enters here without NudgeReport, so the UTF-8 check
	// runs again: no caller can type corrupted text.
	if err := checkNudgeText(text); err != nil {
		return NudgeReport{}, err
	} // After a startup dialog sighting the first attempt's pool-claim probe and
	// its reads up to and including the pre-write gate run under the hard stop
	// (REQ-002). Every other call keeps ctx.
	readCtx, releaseCap := capFirstAttempt(ctx, a.req.Gates, attempt)
	defer releaseCap()
	// gc's stalled-claim backstop re-arms the fallback pool-claim nudge for a
	// pool slot whose routed trigger bead changes while the seat is still on
	// its first claim. Refuse to type that prompt while a claim is live: the
	// seat is not idle, and the prompt would send it back through
	// `gc hook --claim` to abandon its in-flight work (GCREX-33). An
	// Enter-only recovery types nothing, so the probe is skipped.
	if kind == attemptType && isPoolClaimNudge(text) {
		claim, err := p.nudge.claimProbe(readCtx, binding)
		// A probe that the startup hard stop cut off is a failed probe: it
		// reports no claim, as a failed probe always has (claimProbeTimeout).
		// probeLiveClaim reports a claim whose bead read failed as held, so
		// the cut must be checked here. Nothing is typed either way: the gate
		// read below runs under the expired readCtx and fails (REQ-002). The
		// cut cannot happen without a gate, because readCtx is ctx there.
		hardStopCut := readCtx.Err() != nil && ctx.Err() == nil
		if err == nil && claim != "" && !hardStopCut {
			err := fmt.Errorf("%w: %s holds %s", ErrNudgeClaimHeld, name, claim)
			return NudgeReport{}, classifyInput(inputNudge, stageGate, err)
		}
	}
	baseline, _ := p.programStatusSnapshot(readCtx, p.client, binding)
	if kind == attemptType && mode == NudgeModeWait && baseline.State == "working" {
		return NudgeReport{State: baseline.State, Kind: baseline.Kind},
			classifyInput(inputNudge, stageGate, fmt.Errorf("%w: %s", ErrNudgeBusy, name))
	}
	if kind == attemptType && mode == NudgeModeWait && baseline.State == "blocked" {
		report := NudgeReport{State: baseline.State, Kind: baseline.Kind}
		var err error
		if baseline.Kind != "" {
			err = fmt.Errorf("%w: %s (%s)", ErrNudgeBlocked, name, baseline.Kind)
		} else {
			err = fmt.Errorf("%w: %s", ErrNudgeBlocked, name)
		}
		return report, classifyInput(inputNudge, stageGate, err)
	}
	// A recovery retype is the one path that can put the seed in the pane a
	// second time. The pre-recovery check saw no status record and an empty,
	// recognized composer, but a turn can start between that sample and this
	// fresh baseline read. The busy refusal above covers only NudgeModeWait, and
	// startup delivery runs NudgeModeImmediate, so it cannot stop this: a
	// baseline that reports a running turn ends the recovery without typing,
	// whatever the nudge mode (docbobo/rex-gascity#335). Initial typing and an
	// Enter-only recovery keep their behavior.
	if kind == attemptType && attempt > 1 && baseline.State == "working" {
		return NudgeReport{State: baseline.State, Kind: baseline.Kind}, errRecoveryTurnStarted
	}

	// Without a program_status record, the pane's rendered output is the only
	// available confirmation signal. turnBaseline reads it now, before typing.
	// An Enter-only recovery reuses the baseline read before the first write:
	// the text is already on screen, so a fresh read would absorb it and the
	// turn that the recovery Enter starts would look like the original paste.
	var preType paneObservation
	if kind == attemptEnterOnly && base != nil {
		preType = *base
	} else {
		preType = turnBaseline(p.observePane(readCtx, binding, baseline))
		if base != nil {
			*base = preType
		}
	}

	// The pre-write checks, in the one published order (#239): the secret
	// guard, then the gates that apply at this point in the caller's order (the
	// attached-only composer draft gate with its post-settle secret re-check,
	// then the startup dialog gate). The busy/blocked checks above keep their
	// own returns (a blocked pane reports its kind). A pane reading a secret
	// must not receive the text: it would be submitted as a password attempt
	// (#48); the guard runs right before the write, to keep the check-then-write
	// window short, and a failed read fails open. The draft gate samples the
	// rendered screen even when a program_status record exists (REQ-002); an
	// unknown reading never refuses (REQ-012); a non-attached pane skips it
	// (REQ-003); and after a settle window the secret guard runs again
	// (REQ-011). The dialog gate reads the screen tail right before the write:
	// at the pre-write point on the first attempt, at the pre-resend point on a
	// resend, where seed text may already be on screen (REQ-001).
	// A secret read stops every attempt, including an Enter-only recovery: the
	// recovery types nothing, so its Enter would submit the seed the first
	// write already left on screen, and into a password prompt that is a
	// password attempt (#48). A composer-draft refusal keeps its existing
	// scope: it stops a typed attempt only, because the draft it reports is
	// the very text a recovery Enter submits.
	// A dialog stop on a resend outranks a parent cancel: the first seed was
	// already typed and submitted, so the wire reports the gate's stop and the
	// startup caller keeps the readiness outcome it reached (REQ-001 (c)). On
	// the first write the cancel is checked after the gate read, so a parent
	// cancel during that read never maps to dialog-unresolved (REQ-002), and a
	// cancel is not a send failure: it stays a plain error (exit 1), never
	// classified (#43 REQ-010).
	// A resend's gate rows run at the pre-resend point, before the resend's own
	// input call (REQ-001, REQ-005); the base rows keep their order.
	gatePoint := inputPreWrite
	if attempt > 1 {
		gatePoint = inputPreResend
	}
	gateErr := p.runInputChecks(readCtx, p.preInputChecks(preInputContext{
		point:     inputPreWrite,
		gatePoint: gatePoint,
		name:      name,
		binding:   binding,
		readCtx:   readCtx,
		gates:     a.req.Gates,
		typed:     attempt > 1,
	}))
	// The hard stop bounds only the reads up to and including the gate read.
	releaseCap()
	if gateErr != nil {
		// A dialog stop ends every attempt, including an Enter-only recovery:
		// the recovery types nothing, so its Enter would press the dialog's
		// selected option (REQ-001, REQ-005). The secret read stops it too: its
		// Enter would submit the seed the first write left on screen into a
		// password prompt (#48). A composer-draft refusal stops a typed attempt
		// only, because the draft it reports is the text a recovery Enter
		// submits.
		var stop *startupGateStop
		if errors.As(gateErr, &stop) {
			if attempt > 1 {
				return NudgeReport{State: baseline.State, Kind: baseline.Kind}, stop
			}
			if err := ctx.Err(); err != nil {
				return NudgeReport{State: baseline.State, Kind: baseline.Kind}, fmt.Errorf("nudge %s: %w: %w", name, errBeforeTyping, err)
			}
			return NudgeReport{State: baseline.State, Kind: baseline.Kind}, stop
		}
		if kind == attemptType || errors.Is(gateErr, ErrSecretRead) {
			return NudgeReport{State: baseline.State, Kind: baseline.Kind},
				classifyInput(inputNudge, stageGate, gateErr)
		}
	}
	if err := ctx.Err(); err != nil {
		if attempt > 1 {
			// The ladder already wrote and submitted the first seed, so this
			// is not "before typing": no errBeforeTyping (REQ-001 (c)).
			return NudgeReport{State: baseline.State, Kind: baseline.Kind}, fmt.Errorf("nudge %s: %w", name, err)
		}
		return NudgeReport{State: baseline.State, Kind: baseline.Kind}, fmt.Errorf("nudge %s: %w: %w", name, errBeforeTyping, err)
	}
	// One deadline covers the write and the Enter. It starts once the gate is
	// clear, so the gate read cannot consume the submit budget, and the parent
	// deadline still bounds it (REQ-002). Without it a stalled Rex call or a gc
	// cancel between the two could leave the text typed but unsubmitted, and
	// gc's retry would then duplicate the prompt.
	submitCtx, cancelSubmit := p.nudgeSubmitContext(ctx)
	// This function runs once per attempt, so the defers below release at the
	// end of the attempt, not after the whole resend ladder. They stay because
	// every early return needs them; the successful path releases both
	// contexts right after the Enter instead of holding them through the
	// confirmation poll.
	defer cancelSubmit()
	writeStart := time.Now()
	if kind == attemptType {
		if err := p.client.BlockWrite(submitCtx, binding.SessionID, binding.BlockID, text); err != nil {
			return NudgeReport{State: baseline.State, Kind: baseline.Kind, Write: time.Since(writeStart)},
				classifyInput(inputNudge, stageSend, fmt.Errorf("nudge %s: type text: %w", name, err))
		}
	}
	writeDur := time.Since(writeStart)
	// The text is in the pane now: stamp the input floor so the delivery is
	// visible to idle detection before the program's output renders. An
	// Enter-only recovery types nothing, so it stamps nothing.
	if kind == attemptType && inputPolicies[inputNudge].notesInput {
		p.noteInput(binding)
	}
	// The text is in the pane now, so the Enter must be attempted even if the
	// parent was cancelled. It keeps the same submit deadline, so a cancel or
	// stall cannot make this run forever.
	submitDeadline, _ := submitCtx.Deadline()
	enterCtx, cancelEnter := context.WithDeadline(context.WithoutCancel(ctx), submitDeadline)
	defer cancelEnter()
	// The startup dialog gate's pre-submit read runs under the submit key's own
	// context: a parent cancel after the write neither fails the read nor blocks
	// the key, and the submit deadline bounds both. A read cut off by that
	// deadline is a failed read (REQ-001). No other check runs between the
	// write and the key: #239 keeps that step's order, and asks only the gates
	// that apply there.
	if err := p.runInputChecks(enterCtx, p.preInputChecks(preInputContext{
		point:   inputPreSubmit,
		name:    name,
		binding: binding,
		readCtx: enterCtx,
		gates:   a.req.Gates,
		typed:   true,
	})); err != nil {
		return NudgeReport{State: baseline.State, Kind: baseline.Kind, Write: writeDur}, err
	}
	if err := p.client.SendKeys(enterCtx, binding.SessionID, binding.BlockID, submitKey); err != nil {
		p.recordNudgeSubmitFailure(binding, err)
		return NudgeReport{State: baseline.State, Kind: baseline.Kind, Write: writeDur},
			classifyInput(inputNudge, stageSubmit, fmt.Errorf("nudge %s: text was typed but submit key failed: %w", name, err))
	}
	_ = p.metaDelete(binding.Name, NudgeSubmitFailedMetaKey)
	// The write and the Enter are done; the confirmation poll below reads
	// under the parent ctx. Release both submit contexts now.
	cancelSubmit()
	cancelEnter()

	confirmStart := time.Now()
	report := NudgeReport{Delivered: true, Write: writeDur}
	deadline := time.Now().Add(p.confirmWindowFor(text))
	first := true
	for {
		snapshot, err := p.programStatusSnapshot(ctx, p.client, binding)
		if err != nil {
			snapshot = programStatusSnapshot{}
		}
		if snapshot.Present {
			report.State, report.Kind = snapshot.State, snapshot.Kind
		}
		obs := p.observePane(ctx, binding, snapshot)
		verdict, source := turnVerdict(preType, obs)
		// The last confirmation observation is the resend ladder's baseline:
		// a turn that starts between this poll and the backoff still shows as
		// a busy marker the sample did not have. Record every poll, including
		// a failed read: keeping an earlier poll's screen would let the late
		// check compare against a baseline the last poll did not observe.
		s, ok := obs.screen.sample()
		*sample = confirmSample{screen: s, ok: ok}
		if verdict == screen.Busy {
			report.Source = source
			report.Confirmed = true
			report.Confirm = time.Since(confirmStart)
			return report, nil
		}
		if !first && !time.Now().Before(deadline) {
			break
		}
		first = false
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		wait := p.nudge.nudgePollInterval
		if wait > remaining {
			wait = remaining
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			// The text and submit already reached the pane. Report the
			// delivery instead of an error that would duplicate it.
			report.Confirm = time.Since(confirmStart)
			p.writeNudgeDiagnostic(binding, text, report)
			return report, nil
		case <-timer.C:
		}
	}

	report.Confirm = time.Since(confirmStart)
	p.writeNudgeDiagnostic(binding, text, report)
	return report, nil
}

// confirmWindowFor is the confirmation window for one typed text. The pane
// absorbs a large paste before it can start the turn, so the window grows with
// the text: a seed that takes seconds to render must not be declared
// unconfirmed while its own paste is still queued, or the resend ladder types
// it a second time and the pane submits both (gcrex-2diucls).
func (p *Provider) confirmWindowFor(text string) time.Duration {
	window := p.nudge.nudgeConfirmWindow
	if p.nudge.nudgeConfirmPastePerKiB <= 0 {
		return window
	}
	return window + time.Duration(len(text)/1024)*p.nudge.nudgeConfirmPastePerKiB
}

// nudgeSubmitContext bounds the write and the submit together. It uses the op
// context's deadline when it has one, else a fixed default, so neither call
// can wait forever.
func (p *Provider) nudgeSubmitContext(parent context.Context) (context.Context, context.CancelFunc) {
	budget := p.nudge.nudgeSubmitBudget
	if budget <= 0 {
		budget = defaultNudgeSubmitBudget
	}
	if dl, ok := parent.Deadline(); ok {
		if remaining := time.Until(dl); remaining < budget {
			budget = remaining
		}
	}
	return context.WithTimeout(parent, budget)
}

// sleepStartupBackoff waits out one resend delay. It reports false when the
// start context is done first, so a canceled start does not sleep through the
// ladder only to record the same unconfirmed delivery later.
func (p *Provider) sleepStartupBackoff(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// Attached-only composer-draft gate for an ordinary nudge. When a human is
// attached to the pane and the live composer holds text, the nudge is refused
// with the existing busy outcome and nothing is typed. A second sample after a
// short settle window catches a human who starts typing just as delivery
// begins. Non-attached panes keep today's behavior byte for byte: no draft
// sampling, no clear key, paste and submit (REQ-003, REQ-006).
//
// The gate reads the rendered screen directly rather than through idleVerdict,
// so a program_status record cannot hide a draft (REQ-002). Unknown is not
// empty: a failed capture, a screen with no recognized live prompt, or a failed
// attachment read proceeds with today's delivery and records the reason; none
// of them refuses (REQ-002, REQ-012).

// draftRefusalError is the refusal on an attached pane whose live composer
// holds a draft. It answers the existing busy word (ErrNudgeBusy), and its
// Detail is the fixed sentence from the plan, distinct from the Wait-mode
// "pane is working" detail (REQ-005).
type draftRefusalError struct{}

func (draftRefusalError) Error() string {
	return "refusing to type: attached pane holds a composer draft"
}

func (draftRefusalError) Unwrap() error { return ErrNudgeBusy }

// guardComposerDraft samples the composer of an attached pane and reports
// whether the nudge must be refused. It reads attachment twice (before the
// first sample and after the settle window), so a detach narrows the gate to
// the screen: a draft that appeared while the gate waited is still in the
// pane, and the write would append to it and submit it, so the refusal stands
// (gcrex-kut71ba, ADR-0039).
func (p *Provider) guardComposerDraft(ctx context.Context, b Binding) gateOutcome {
	attached, err := p.attached(ctx, b, p.client)
	if err != nil {
		return gateOutcome{Reason: "attachment read failed: " + err.Error()}
	}
	if !attached {
		return gateOutcome{}
	}
	rest, ok, err := p.sampleComposer(ctx, b)
	switch {
	case err != nil:
		return gateOutcome{Reason: "composer capture failed: " + err.Error()}
	case !ok:
		return gateOutcome{Reason: "no recognized live prompt on screen"}
	case rest != "":
		return gateOutcome{Stop: true}
	}
	if !p.sleepDraftSettle(ctx, p.nudge.draftSettleWindow) {
		// The parent ended during the pause; the write path reports the cancel.
		return gateOutcome{Waited: true}
	}
	attached, err = p.attached(ctx, b, p.client)
	if err != nil {
		return gateOutcome{Waited: true, Reason: "attachment read failed: " + err.Error()}
	}
	// The sample runs whether or not the human is still attached. A detach ends
	// the gate for an empty pane, never for text it already saw appear: the
	// write would append to that reply and submit it (gcrex-kut71ba, ADR-0039).
	// A pane that never showed an app client returned above, so an unattended
	// ordinary nudge still reads no screen here (REQ-003).
	rest, ok, err = p.sampleComposer(ctx, b)
	switch {
	case rest != "":
		return gateOutcome{Waited: true, Stop: true}
	case !attached:
		// The human left and the composer is empty: nothing to protect, and a
		// failed or unknown reading keeps today's silent path.
		return gateOutcome{Waited: true}
	case err != nil:
		return gateOutcome{Waited: true, Reason: "composer capture failed: " + err.Error()}
	case !ok:
		return gateOutcome{Waited: true, Reason: "no recognized live prompt on screen"}
	}
	return gateOutcome{Waited: true}
}

// sampleComposer reads the pane's rendered screen and reports the live
// composer's draft text. ok=false means there is no recognized live prompt, so
// the draft is unknown rather than empty.
func (p *Provider) sampleComposer(ctx context.Context, b Binding) (string, bool, error) {
	text, err := p.paneScreen(ctx, b.SessionID, b.BlockID)
	if err != nil {
		return "", false, err
	}
	verdict := screen.Read(screen.Reading{Phase: screen.PhaseComposer, Screen: text})
	switch verdict.Kind {
	case screen.Draft:
		return verdict.Draft, true, nil
	case screen.Ready:
		return "", true, nil
	default:
		return "", false, nil
	}
}

// sleepDraftSettle waits out the settle window under ctx. It reports false when
// the parent ended first, so a canceled nudge does not sleep through the gate.
func (p *Provider) sleepDraftSettle(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// draftGateDiagnostic is the best-effort record of an unknown draft-gate
// reading. It is written beside the unconfirmed-nudge diagnostic under
// <stateDir>/diagnostics/, so an operator can tell why the gate let a delivery
// through instead of refusing.
type draftGateDiagnostic struct {
	Session string    `json:"session"`
	Reason  string    `json:"reason"`
	At      time.Time `json:"at"`
}

// recordDraftGate leaves <stateDir>/diagnostics/<name>-nudge-draft-gate.json.
// It never changes the delivery result.
func (p *Provider) recordDraftGate(b Binding, reason string) {
	if p.ns.CanonicalDir() == "" || reason == "" {
		return
	}
	name := unsafeNameChars.ReplaceAllString(string(b.Name), "_")
	if name == "" {
		return
	}
	_ = writeJSON(filepath.Join(p.ns.CanonicalDir(), "diagnostics", name+"-nudge-draft-gate.json"), draftGateDiagnostic{
		Session: string(b.Name),
		Reason:  reason,
		At:      time.Now().UTC(),
	})
}

// capFirstAttempt returns the context the first attempt's reads run under: the
// hard stop of a gate whose spec caps, or ctx unchanged. Only the first attempt
// is bounded, and only by the first capping gate (REQ-002).
func capFirstAttempt(ctx context.Context, gates []inputGate, attempt int) (context.Context, context.CancelFunc) {
	if attempt != 1 {
		return ctx, func() {}
	}
	for _, g := range gates {
		if !g.spec().caps {
			continue
		}
		if capped, release, ok := g.capFirstAttempt(ctx); ok {
			return capped, release
		}
	}
	return ctx, func() {}
}
