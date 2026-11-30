package provider

import (
	"context"
	"strings"
	"time"
)

// The pane-state module is meant to answer every question the provider asks
// about what a pane shows: is it idle (IdleSnapshot), is it ready for the first
// turn (the startup readiness wait), and did a nudged turn start (nudge
// confirmation and the resend ladder). Each question has one entry point that
// takes one observation of the pane and returns one verdict. The screen
// predicates in readiness.go are called from here and nowhere else.
//
// The callers combine program_status and the screen differently on purpose.
// Those divergences (D1-D6, issue #44) are kept, and TestPaneStateVerdict pins
// each one as a named row:
//
//   - D1: the idle snapshot trusts a status record over a dialog on screen.
//   - D2: the idle snapshot checks menu cursors with "" only; startup uses the
//     configured ready_prompt_prefix in prompt mode.
//   - D3: startup does not consult busyMarkers.
//   - D4: the idle snapshot reads readyPromptPrefixes; startup only the
//     configured prefix.
//   - D5: the idle snapshot trims the status state; startup and the resend
//     ladder do not.
//   - D6: startup in status mode reads no screen before the floor and the
//     bound.

// paneVerdict is the pane-state module's one answer.
type paneVerdict string

const (
	verdictWaiting     paneVerdict = "waiting"      // evidence of nothing yet, or not decided
	verdictDialog      paneVerdict = "dialog"       // a startup dialog owns the input
	verdictPromptReady paneVerdict = "prompt-ready" // the configured ready prompt shows
	verdictIdle        paneVerdict = "idle"         // an idle boundary
	verdictBusy        paneVerdict = "busy"         // a turn runs, or is blocked on an interaction
)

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
// D5) and the screen is not read (D1). Without a record the screen decides: a
// startup dialog is dialog, a busyMarkers line is busy, a bare ready prompt over
// readyPromptPrefixes is idle (D4), anything else is waiting. Menu cursors are
// checked with an empty prefix (D2) and busy markers are consulted (D3). A
// failed screen read is returned as the error and is never a verdict.
func idleVerdict(o paneObservation) (paneVerdict, error) {
	if o.status.Present {
		switch strings.TrimSpace(o.status.State) {
		case "idle":
			return verdictIdle, nil
		case "working", "blocked":
			return verdictBusy, nil
		default:
			return verdictWaiting, nil
		}
	}
	screen, err := o.screen.get()
	if err != nil {
		return "", err
	}
	switch {
	case screen == "":
		return verdictWaiting, nil
	case withholdsFirstTurn(screen, ""):
		return verdictDialog, nil
	case screenShowsBusyMarker(screen):
		return verdictBusy, nil
	case screenShowsReadyPrompt(screen):
		return verdictIdle, nil
	default:
		return verdictWaiting, nil
	}
}

// startupVerdict answers one poll of the startup readiness wait. prefix is
// ready_prompt_prefix; "" selects status mode. pastFloor reports that the
// ready_delay_ms floor has elapsed, atBound that the wait's bound has. waiting
// with atBound means "deliver on the bound".
//
// Prompt mode reads the screen on every poll: a dialog withholds, the
// configured prompt is prompt-ready, anything else (a failed read too) waits.
// Status mode reads the screen only when it can decide (D6): an untrimmed
// "idle" record past the floor (D5) is idle unless a dialog shows (GCREX-59),
// and at the bound a dialog withholds. Busy markers are not consulted (D3). A
// failed read there means "no dialog". It reads the screen tail
// (startupScreen), not the whole block (REQ-007).
func startupVerdict(o paneObservation, prefix string, pastFloor, atBound bool) paneVerdict {
	if prefix != "" {
		screen, err := startupScreen(o)
		switch {
		case err != nil:
			return verdictWaiting
		case withholdsFirstTurn(screen, prefix):
			return verdictDialog
		case screenHasPromptPrefix(screen, prefix):
			return verdictPromptReady
		default:
			return verdictWaiting
		}
	}
	if pastFloor && o.status.Present && o.status.State == "idle" {
		if screenWithholdsFirstTurn(o) {
			return verdictDialog
		}
		return verdictIdle
	}
	if atBound && screenWithholdsFirstTurn(o) {
		return verdictDialog
	}
	return verdictWaiting
}

// screenWithholdsFirstTurn is status mode's dialog check: the screen reads and
// shows a dialog with no configured prefix. A failed read is no dialog.
func screenWithholdsFirstTurn(o paneObservation) bool {
	screen, err := startupScreen(o)
	return err == nil && withholdsFirstTurn(screen, "")
}

// startupScreen is the startup path's view of the pane: the last
// startupDialogTailLines lines of the observation's one screen read (REQ-007).
// idleVerdict and the delivery ladder read the whole screen and never call it.
func startupScreen(o paneObservation) (string, error) {
	screen, err := o.screen.get()
	if err != nil {
		return "", err
	}
	return startupScreenTail(screen), nil
}

// startupDialog reads the startup screen and names the dialog it shows, from
// the observation's one memoized read. ok is false for a clear read and for a
// failed one; err tells them apart. The startup path calls it to record
// evidence (#205, REQ-006); it decides nothing startupVerdict does not.
func startupDialog(o paneObservation, prefix string) (name, screen string, ok bool, err error) {
	screen, err = startupScreen(o)
	if err != nil {
		return "", "", false, err
	}
	name, ok = matchedStartupDialog(screen, prefix)
	return name, screen, ok, nil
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
// shows the turn started is busy with program_status evidence, and the screen
// is not read. Otherwise, when the baseline had no record and its screen read
// succeeded, the poll reads the screen and a changed fingerprint is busy with
// format_poll evidence, unless the live composer still holds a draft. Typing
// the text changes the screen by itself, so the seed's own echo is not a turn
// start; a started turn clears the composer (gcrex-45eos8h, gcrex-7xmm42r).
// Anything else is waiting.
func turnVerdict(baseline, now paneObservation) (paneVerdict, NudgeSource) {
	if now.status.Present && turnStarted(baseline.status, now.status) {
		return verdictBusy, NudgeSourceProgramStatus
	}
	if baseline.status.Present {
		return verdictWaiting, ""
	}
	before, err := baseline.screen.get()
	if err != nil {
		return verdictWaiting, ""
	}
	after, err := now.screen.get()
	if err != nil || formatFingerprint(after) == formatFingerprint(before) {
		return verdictWaiting, ""
	}
	// A composer that still holds text means the submit did not land. The
	// check runs before the busy marker so scrollback from an earlier turn
	// cannot confirm a seed that is still sitting in the draft. An
	// unrecognized composer is unknown, not empty, so it keeps the old rule.
	if rest, ok := composerDraftRest(after); ok && rest != "" {
		return verdictWaiting, ""
	}
	return verdictBusy, NudgeSourceFormatPoll
}

// lateTurnVerdict answers the resend ladder's check for a turn that started
// after the confirmation window: an untrimmed working or blocked record (D5)
// is busy. Without a status record the screen is the only evidence, and a busy
// marker counts only when it is new since the settled sample (the last
// confirmation observation): a marker the sample already carried is the seed's
// echo or scrollback, while a marker line that appears during the backoff is
// the turn (the pane re-draws its footer). An unrelated line changing around an
// old marker is not busy evidence. A composer that still holds a draft also
// means the earlier submit did not land. Without a settled sample only the
// status record decides.
func lateTurnVerdict(settledScreen string, settledOK bool, o paneObservation) paneVerdict {
	switch o.status.State {
	case "working", "blocked":
		return verdictBusy
	}
	if o.status.Present || !settledOK {
		return verdictWaiting
	}
	screen, err := o.screen.get()
	if err != nil || !newBusyEvidence(settledScreen, screen) {
		return verdictWaiting
	}
	if rest, ok := composerDraftRest(screen); ok && rest != "" {
		return verdictWaiting
	}
	return verdictBusy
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

// newBusyEvidence reports a busy marker line that the earlier sample did not
// already carry. Presence alone cannot tell a carried-over marker (an earlier
// turn's footer, or the seed's own text) from a marker the pane drew after the
// window, so each marker line in the settled sample cancels one in the current
// screen: a leftover copy matches, a newly drawn footer does not. Both samples
// drop the composer row first, so a seed that reads "esc to interrupt" is never
// counted as activity of its own.
func newBusyEvidence(settledScreen, screen string) bool {
	carried := map[string]int{}
	for _, line := range strings.Split(withoutComposerRow(settledScreen), "\n") {
		if busyMarkerLine(line) {
			carried[line]++
		}
	}
	for _, line := range strings.Split(withoutComposerRow(screen), "\n") {
		if !busyMarkerLine(line) {
			continue
		}
		if carried[line] > 0 {
			carried[line]--
			continue
		}
		return true
	}
	return false
}

// busyMarkerLine reports whether line carries a busy marker.
func busyMarkerLine(line string) bool {
	for _, marker := range busyMarkers {
		if strings.Contains(line, marker) {
			return true
		}
	}
	return false
}

// withoutComposerRow drops the bottom-most recognized composer line, so the
// text it holds is never counted as activity.
func withoutComposerRow(screen string) string {
	lines := strings.Split(screen, "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		for _, prefix := range readyPromptPrefixes {
			if _, ok := promptRest(lines[index], prefix); ok && !menuCursorRow(lines, index, prefix) {
				return strings.Join(append(lines[:index:index], lines[index+1:]...), "\n")
			}
		}
	}
	return screen
}

// screenShowsBusyMarker reports whether a busyMarkers line is on screen.
func screenShowsBusyMarker(screen string) bool {
	for _, marker := range busyMarkers {
		if strings.Contains(screen, marker) {
			return true
		}
	}
	return false
}

// screenShowsReadyPrompt reports whether the bottom-most prompt-prefixed line is
// a bare ready composer. It reuses screenHasPromptPrefix over
// readyPromptPrefixes. Text after the prefix is accepted; only a numbered-menu
// cursor row is excluded. That is what gc's paneShowsReadyPrompt does in its
// current source. Parity against the pinned gc v1.5.1 is unverified, because
// that tag has no paneShowsReadyPrompt.
func screenShowsReadyPrompt(screen string) bool {
	for _, prefix := range readyPromptPrefixes {
		if screenHasPromptPrefix(screen, prefix) {
			return true
		}
	}
	return false
}
