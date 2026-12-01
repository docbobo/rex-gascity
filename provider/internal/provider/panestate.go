package provider

import (
	"context"
	"strings"
	"time"

	"github.com/docbobo/rex-gascity/internal/screen"
)

// The pane-state module used to answer every question the provider asks about
// what a pane shows: is it idle, is it ready for the first turn, and did a
// nudged turn start. The answers now come from internal/screen, one Reading in
// and one Verdict out. This file keeps the two things the module must not own:
//
//   - the observation: one memoized screen read per poll, with the time it
//     returned (the startup clear window's clock, REQ-002), and the newest
//     program_status record the caller read;
//   - the adapters below, which translate the record and the configured mode
//     into a Reading and the Verdict back into the provider's own answers.
//
// The adapters keep the old callers' divergences (D1-D6, issue #44) by where
// they put the record: the idle snapshot lets the record decide alone (D1) and
// trims it (D5); startup reads the record untrimmed and only in status mode
// (D5, D6). The screen rules themselves, and their ordering inside each phase,
// live in internal/screen and nowhere else.

// paneObservation is one observation of a pane: the newest program_status
// record (Present=false when there is none, or the status read failed) and a
// screen read that runs at most once, and only when a rule asks for it.
type paneObservation struct {
	status programStatusSnapshot
	screen *screenRead
}

// screenRead memoizes one screen read. The first get runs read; later gets
// return the same text and error without reading again. at is when that read
// returned, the clock the startup clear window uses (REQ-002): time read after
// the read, not after the classification that follows it.
type screenRead struct {
	read func() (string, error)
	done bool
	text string
	err  error
	at   time.Time
}

// newScreenRead wraps read so that it runs at most once.
func newScreenRead(read func() (string, error)) *screenRead {
	return &screenRead{read: read}
}

// get returns the screen, reading it on the first call only.
func (s *screenRead) get() (string, error) {
	if !s.done {
		s.done = true
		s.text, s.err = s.read()
		s.at = time.Now()
	}
	return s.text, s.err
}

// sample returns the text of a completed successful read and whether there is
// one. A read that never ran, or failed, has no sample.
func (s *screenRead) sample() (string, bool) {
	if !s.done || s.err != nil {
		return "", false
	}
	return s.text, true
}

// observePane builds one observation of a pane: status is the caller's
// program_status snapshot (the zero snapshot when the status read failed), and
// the screen is read through paneScreen only if a rule asks for it.
func (p *Provider) observePane(ctx context.Context, b Binding, status programStatusSnapshot) paneObservation {
	return paneObservation{
		status: status,
		screen: newScreenRead(func() (string, error) { return p.paneScreen(ctx, b.SessionID, b.BlockID) }),
	}
}

// idleVerdict answers IdleSnapshot. A status record decides alone (trimmed,
// D5) and the screen is not read (D1). Without a record the screen decides,
// through the idle phase. A failed screen read is returned as the error and is
// never a verdict.
func idleVerdict(o paneObservation) (screen.Kind, error) {
	if o.status.Present {
		switch strings.TrimSpace(o.status.State) {
		case "idle":
			return screen.Ready, nil
		case "working", "blocked":
			return screen.Busy, nil
		default:
			return screen.Unknown, nil
		}
	}
	text, err := o.screen.get()
	if err != nil {
		return screen.Unknown, err
	}
	return screen.Read(screen.Reading{Phase: screen.PhaseIdle, Screen: text}).Kind, nil
}

// startupVerdict answers one poll of the startup readiness wait, the clear
// wait and the pre-write gate. prefix is ready_prompt_prefix; "" selects
// status mode, where the record decides and the screen can only withhold.
//
// Prompt mode asks the module on every poll. Status mode asks it only when it
// can decide (D6): an untrimmed "idle" record past the floor (D5) becomes
// PastFloor, and the bound becomes AtBound. Busy markers are not consulted
// (D3). The module reads the screen tail (REQ-007), not the whole block.
func startupVerdict(o paneObservation, prefix string, pastFloor, atBound bool) screen.Verdict {
	if prefix != "" {
		text, err := o.screen.get()
		return screen.Read(screen.Reading{
			Phase:     screen.PhaseStartup,
			Screen:    text,
			ReadErr:   err,
			Prefix:    prefix,
			PastFloor: pastFloor,
			AtBound:   atBound,
		})
	}
	idlePastFloor := pastFloor && o.status.Present && o.status.State == "idle"
	if !idlePastFloor && !atBound {
		return screen.Verdict{Kind: screen.Unknown}
	}
	text, err := o.screen.get()
	return screen.Read(screen.Reading{
		Phase:     screen.PhaseStartup,
		Screen:    text,
		ReadErr:   err,
		PastFloor: idlePastFloor,
		AtBound:   atBound,
	})
}

// turnBaseline readies a nudge's baseline observation before the text is
// typed. Without a status record the screen is the only confirmation signal,
// so it is read now, while it still predates the typed text. With a record the
// screen is never read.
func turnBaseline(o paneObservation) paneObservation {
	if !o.status.Present {
		_, _ = o.screen.get()
	}
	return o
}

// turnVerdict answers nudge confirmation for one poll. A status record that
// shows the turn started is Busy with program_status evidence, and the screen
// is not read. A baseline record that does not show a start leaves nothing the
// screen can add. Otherwise the module compares the poll's screen with the
// baseline it read before typing, and reports the source of the evidence.
func turnVerdict(baseline, now paneObservation) (screen.Kind, NudgeSource) {
	if now.status.Present && turnStarted(baseline.status, now.status) {
		return screen.Busy, NudgeSourceProgramStatus
	}
	if baseline.status.Present {
		return screen.Unknown, ""
	}
	before, beforeErr := baseline.screen.get()
	if beforeErr != nil {
		// The baseline read failed, so the poll's screen cannot confirm
		// anything; skipping it saves a Rex call. The module answers Unknown
		// for the same reading.
		return screen.Unknown, ""
	}
	after, afterErr := now.screen.get()
	verdict := screen.Read(screen.Reading{
		Phase:    screen.PhaseTurn,
		Screen:   after,
		ReadErr:  afterErr,
		Baseline: &screen.Reading{Screen: before},
	})
	return verdict.Kind, nudgeSource(verdict.Source)
}

// lateTurnVerdict answers the resend ladder's check for a turn that started
// after the confirmation window: an untrimmed working or blocked record (D5)
// is LateTurn. Without a status record the screen is the only evidence, and
// the module compares it with the settled sample (the last confirmation
// observation). Without a settled sample only the status record decides.
//
// A status record alone says a turn is running, not which input started it:
// a person attached to the pane or a concurrent nudge starts one too. So the
// verdict reports whether the record was the evidence (statusOnly), and the
// caller keeps the startup marker uncertain instead of claiming the seed
// landed (ADR-0038). A verdict the screen decided means the seed's own settled
// draft gave way to a turn, which is the submit this ladder watched for.
func lateTurnVerdict(settledScreen string, settledOK bool, o paneObservation) (kind screen.Kind, statusOnly bool) {
	switch o.status.State {
	case "working", "blocked":
		return screen.LateTurn, true
	}
	if o.status.Present || !settledOK {
		return screen.Unknown, false
	}
	text, err := o.screen.get()
	return screen.Read(screen.Reading{
		Phase:    screen.PhaseTurn,
		Late:     true,
		Screen:   text,
		ReadErr:  err,
		Baseline: &screen.Reading{Screen: settledScreen},
	}).Kind, false
}

// nudgeSource maps the module's evidence source to the report's. Only the
// confirmation poll's source reaches a report; the late check reports itself.
func nudgeSource(source screen.Source) NudgeSource {
	if source == screen.SourceFocused {
		return NudgeSourceFormatPoll
	}
	return ""
}

// turnStarted reports whether after a nudge the program moved from not-working
// to working, or reported a newer updated_at. A baseline that was already
// working (an immediate override) can only be confirmed by a newer timestamp.
func turnStarted(before, after programStatusSnapshot) bool {
	if before.Present && after.Present && !after.Latest.IsZero() && after.Latest.After(before.Latest) {
		return true
	}
	return after.State == "working" && before.State != "working"
}
