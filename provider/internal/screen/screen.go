// Package screen is the provider's one reader of a pane's rendered screen.
//
// Every screen question the provider asks used to live in its own predicate,
// and each caller combined those predicates in its own order (readiness.go,
// panestate.go). The combinations drifted: issue #44's D1-D6 and GCREX-59 are
// the record of it. This package replaces them with one question and one
// answer. A caller describes one observation as a Reading, names the phase it
// is in, and gets one Verdict back. It cannot see a marker list, a dialog
// table or a prompt glyph, so it cannot combine them differently from another
// caller, and a screen question this package does not know about is a compile
// error.
//
// The rules keep their old shape on purpose. Each phase applies its old
// caller's order, including the divergences between the phases: the idle
// snapshot accepts any ready glyph where startup in prompt mode accepts only
// the configured prefix, and startup in status mode reads no screen before the
// ready_delay_ms floor or the wait's bound.
//
// The rules are ported from runtime-herdr-core's herdrcore/readiness.py (pinned
// 0f07496), which in turn narrows gc's own startup-dialog detection (gc v1.5.1
// internal/runtime/dialog.go:1706-1917, ContainsRateLimitDialog and
// containsPromptIndicator) and gc's paneShowsReadyPrompt (gc v1.5.1
// internal/runtime/tmux/tmux.go:4199-4231).
package screen

import (
	"strconv"
	"strings"
)

// Phase selects which question a Reading asks.
type Phase int

const (
	// PhaseStartup is the first turn's readiness: the readiness wait's poll,
	// the dialog clear wait's poll, and the pre-write gate. A startup dialog
	// owns the input, and the first turn's Enter must never land in one.
	PhaseStartup Phase = iota
	// PhaseIdle is IdleSnapshot: is the pane at an idle interactive boundary
	// now?
	PhaseIdle
	// PhaseTurn is nudge confirmation and the resend ladder: did the turn
	// start?
	PhaseTurn
	// PhaseComposer is the attached-draft gate: does the live composer hold
	// text a person is typing? Its verdicts are the answer: Ready means the
	// recognized composer is empty, Draft means it contains text (Draft carries
	// that text), and Unknown means no recognized composer shows, so emptiness
	// is unknown rather than assumed.
	PhaseComposer
)

// Kind is the one answer a Reading yields. It is the only vocabulary a caller
// has; there is no second verdict type.
type Kind int

const (
	// Ready: the pane can take a turn now. In Startup it is the configured
	// ready prompt (prompt mode) or an idle record past the floor (status
	// mode); in Idle it is a ready glyph at the composer row; in Composer it is
	// a recognized composer that is empty.
	//
	// Idle's Ready and Composer's Ready are not the same answer. Idle asks
	// whether the pane sits at an idle interactive boundary, so it accepts the
	// ready glyph with any text after it: a screen whose composer holds
	// "Try it" under "❯ " is Ready in Idle. Composer asks whether the live
	// composer holds a draft, so that same screen is Draft. Never use Idle's
	// Ready to establish that writing will preserve an existing draft; ask
	// PhaseComposer for that.
	//
	// "Any text" is limited to what survives the earlier checks in readIdle:
	// the startup-dialog and busy-marker checks run before the ready glyph, so
	// text that matches either one wins. A footer reading "esc to interrupt"
	// makes Idle report Busy, not Ready.
	Ready Kind = iota
	// Busy: a turn runs, or is blocked on an interaction.
	Busy
	// Withheld: no prompt prefix yet, so the first turn stays withheld.
	Withheld
	// Dialog: a startup dialog owns the input.
	Dialog
	// LateTurn: the resend ladder's own answer, a turn that started after the
	// confirmation window.
	LateTurn
	// Idle: startup in status mode, an idle record past the ready floor. The
	// first turn may be typed, but the caller reports this as its own outcome,
	// distinct from a prompt-mode Ready.
	Idle
	// Draft: the live composer holds text the caller must not overwrite.
	Draft
	// Unknown: the read failed, or the screen settles nowhere.
	Unknown
)

// Source names the evidence behind a Busy or LateTurn verdict.
type Source int

const (
	SourceNone Source = iota
	// SourceFocused: the confirmation poll saw the focused pane's screen
	// change after the seed was typed.
	SourceFocused
	// SourceSettled: the late check found a busy marker that the settled
	// sample did not already carry.
	SourceSettled
	// SourceUnsettled: the late check found a busy marker with an empty
	// settled sample, so there was nothing to compare it against.
	SourceUnsettled
)

// Reading is the module's whole input: one observation of a pane, and the
// phase that says which question to ask of it. It carries no predicate, no
// marker and no prefix list.
type Reading struct {
	// Screen is the pane's rendered output. A failed read leaves it empty and
	// sets ReadErr.
	Screen string
	// ReadErr is the error a screen read returned. A failed read is never a
	// verdict: Startup withholds, Idle reports the error itself, Turn has no
	// evidence.
	ReadErr error
	// Prefix is the configured ready_prompt_prefix. "" selects startup's status
	// mode, and is the only mode that consults a program_status record.
	Prefix string
	// Phase selects the question.
	Phase Phase
	// PastFloor reports that the ready_delay_ms floor has elapsed. In startup's
	// status mode it also carries the caller's record check: the caller sets it
	// only for an untrimmed "idle" program_status record, so Ready here means
	// "an idle record past the floor and no dialog".
	PastFloor bool
	// AtBound reports that the wait's bound has arrived. In startup's status
	// mode it is the caller asking one last time, and a dialog still withholds;
	// without a dialog the bound is where the wait ends, not where the screen
	// delivers.
	AtBound bool
	// Baseline is the Turn phase's earlier sample: the pre-write baseline for
	// the confirmation poll, or the last confirmation sample for the resend
	// ladder's late check (Late).
	Baseline *Reading
	// Seed is the text this delivery typed. Startup compares it with the dialog
	// on screen, so a gate match the seed alone would produce is reported as an
	// echo (Verdict.Echo) rather than as a fresh sighting.
	Seed string
	// Late selects the resend ladder's late check instead of the confirmation
	// poll. Both are Turn readings; only the comparison against Baseline
	// differs.
	Late bool
}

// Verdict is the module's whole output.
type Verdict struct {
	// Kind is the answer.
	Kind Kind
	// Dialog names the startup dialog on screen when Kind is Dialog: the first
	// marker of the dialog's first group, whichever alternative matched, so one
	// dialog always has one name (#205, REQ-005).
	Dialog string
	// Source names the evidence behind a Busy or LateTurn verdict.
	Source Source
	// Echo reports that the seed's own text matches the dialog name, so a gate
	// match after a write may be the seed's echo (REQ-005).
	Echo bool
	// Draft is the live composer's draft text when Kind is Draft.
	Draft string
	// Screen is the view the verdict was decided on: the startup tail for
	// Startup, the whole screen otherwise. It is what a caller records as the
	// evidence it saw, so the tail rule (REQ-007) has one definition.
	Screen string
}

// Read answers the question r.Phase asks of one observation.
func Read(r Reading) Verdict {
	switch r.Phase {
	case PhaseIdle:
		return readIdle(r)
	case PhaseTurn:
		return readTurn(r)
	case PhaseComposer:
		return readComposer(r)
	default:
		return readStartup(r)
	}
}

// readStartup answers the first turn's readiness. prefix "" selects status
// mode; anything else is prompt mode, where the configured prompt is the only
// readiness signal.
func readStartup(r Reading) Verdict {
	if r.Prefix != "" {
		return readStartupPrompt(r)
	}
	return readStartupStatus(r)
}

// readStartupPrompt is prompt mode: a dialog withholds, the configured prompt
// is Ready, anything else (a failed read too) is Withheld. It reads the screen
// tail, not the whole block (REQ-007).
func readStartupPrompt(r Reading) Verdict {
	if r.ReadErr != nil {
		return Verdict{Kind: Unknown}
	}
	view := startupTail(r.Screen)
	name, ok := matchedStartupDialog(view, r.Prefix)
	if !ok {
		if screenHasPromptPrefix(view, r.Prefix) {
			return Verdict{Kind: Ready, Screen: view}
		}
		return Verdict{Kind: Withheld, Screen: view}
	}
	return Verdict{
		Kind:   Dialog,
		Dialog: name,
		Echo:   seedEchoes(r.Seed, r.Prefix, name),
		Screen: view,
	}
}

// readStartupStatus is status mode: the program_status record decides, and the
// screen can only withhold. A dialog withholds, an idle record past the floor
// is Ready, and at the bound a dialog still withholds. The caller reads the
// screen only when it can decide (D6), so it asks here only past the floor or
// at the bound. A failed read is no dialog.
func readStartupStatus(r Reading) Verdict {
	if !r.PastFloor && !r.AtBound {
		return Verdict{Kind: Unknown}
	}
	view := ""
	if r.ReadErr == nil {
		view = startupTail(r.Screen)
		if name, ok := matchedStartupDialog(view, ""); ok {
			return Verdict{Kind: Dialog, Dialog: name, Echo: seedEchoes(r.Seed, r.Prefix, name), Screen: view}
		}
	}
	if r.PastFloor {
		return Verdict{Kind: Idle, Screen: view}
	}
	return Verdict{Kind: Unknown}
}

// readIdle answers IdleSnapshot's screen branch: a startup dialog is Dialog, a
// busy marker is Busy, a ready glyph at the composer row is Ready (D4), and
// anything else is Unknown. Menu cursors are checked with no prefix (D2) and
// busy markers are consulted (D3).
//
// Ready here means "idle boundary", not "empty composer": screenShowsReadyPrompt
// accepts text after the glyph, so "❯ Try it" is Ready in Idle while the
// attached-draft gate reads the same screen as Draft (PhaseComposer). The
// dialog and busy-marker checks above run first, so that acceptance is not
// unconditional: a footer reading "esc to interrupt" is Busy, not Ready.
func readIdle(r Reading) Verdict {
	if r.ReadErr != nil || r.Screen == "" {
		return Verdict{Kind: Unknown}
	}
	if name, ok := matchedStartupDialog(r.Screen, ""); ok {
		return Verdict{Kind: Dialog, Dialog: name, Screen: r.Screen}
	}
	if screenShowsBusyMarker(r.Screen) {
		return Verdict{Kind: Busy, Screen: r.Screen}
	}
	if screenShowsReadyPrompt(r.Screen) {
		return Verdict{Kind: Ready, Screen: r.Screen}
	}
	return Verdict{Kind: Unknown, Screen: r.Screen}
}

// readTurn answers nudge confirmation, or the resend ladder's late check when
// r.Late is set. A failed read is no evidence either way.
func readTurn(r Reading) Verdict {
	if r.ReadErr != nil {
		return Verdict{Kind: Unknown}
	}
	if r.Late {
		return readLateTurn(r)
	}
	return readConfirmTurn(r)
}

// readConfirmTurn is the confirmation poll: a screen that changed since the
// pre-write baseline is Busy with format_poll evidence, unless the live
// composer still holds a draft. Typing the seed changes the screen by itself,
// so the seed's own echo is not a turn start; a started turn clears the
// composer (gcrex-45eos8h, gcrex-7xmm42r).
func readConfirmTurn(r Reading) Verdict {
	if r.Baseline == nil || r.Baseline.ReadErr != nil {
		return Verdict{Kind: Unknown}
	}
	// Equal rendered text is the unchanged sample. The provider's sha256
	// fingerprint asked the same question; it never separated two different
	// texts, and it cannot hide the echo's own change either.
	if r.Screen == r.Baseline.Screen {
		return Verdict{Kind: Unknown}
	}
	// A composer that still holds text means the submit did not land. The
	// check runs before the busy marker so scrollback from an earlier turn
	// cannot confirm a seed that is still sitting in the draft. An
	// unrecognized composer is unknown, not empty, so it keeps the old rule.
	if holdsDraft(r.Screen) {
		return Verdict{Kind: Unknown}
	}
	return Verdict{Kind: Busy, Source: SourceFocused, Screen: r.Screen}
}

// readLateTurn is the resend ladder's late check: a busy marker the settled
// sample did not already carry is the turn (the pane re-draws its footer). A
// marker the sample already carried is the seed's echo or scrollback, and an
// unrelated line changing around an old marker is not busy evidence. A
// composer that still holds a draft also means the earlier submit did not
// land. Without a settled sample the caller does not ask.
func readLateTurn(r Reading) Verdict {
	if r.Baseline == nil {
		return Verdict{Kind: Unknown}
	}
	if !newBusyEvidence(r.Baseline.Screen, r.Screen) {
		return Verdict{Kind: Unknown}
	}
	if holdsDraft(r.Screen) {
		return Verdict{Kind: Unknown}
	}
	source := SourceSettled
	if r.Baseline.Screen == "" {
		// Nothing to compare the marker against: it is evidence of a turn, but
		// not settled evidence.
		source = SourceUnsettled
	}
	return Verdict{Kind: LateTurn, Source: source, Screen: r.Screen}
}

// readComposer answers the attached-draft gate: Draft when the live composer
// holds text, Ready when it is recognized and empty, Unknown when no
// recognized live prompt shows (unknown is not empty).
func readComposer(r Reading) Verdict {
	if r.ReadErr != nil {
		return Verdict{Kind: Unknown}
	}
	rest, ok := composerDraftRest(r.Screen)
	switch {
	case !ok:
		return Verdict{Kind: Unknown}
	case rest != "":
		return Verdict{Kind: Draft, Draft: rest, Screen: r.Screen}
	default:
		return Verdict{Kind: Ready, Screen: r.Screen}
	}
}

// startupDialogGroups lists the named startup dialogs, mirroring readiness.py's
// DIALOGS: each dialog is a group of alternative markers, and the screen shows
// that dialog when it shows one marker from every group. Keep this list and the
// rate-limit markers below in step with herdrcore/readiness.py.
var startupDialogGroups = [][][]string{
	{{"Choose the text style"}, {"/theme"}},
	{{"Resume from summary"}, {"Resume full session as-is"}, {"Enter to confirm"}},
	{{"Update available!"}, {"Skip until next version"}, {"Press enter to continue"}},
	{{
		"Trust this folder?",
		"trust this folder",
		"Quick safety check",
		"Do you trust the contents of this directory?",
		"Do you trust the files in this folder?",
		"Trust project folder?",
	}},
	{{"Allow external CLAUDE.md"}, {"allow external imports"}},
	{{"New MCP server found"}, {"Use this and all future MCP servers"}},
	{
		{"Hooks need review", "hooks need review"},
		{"Trust all and continue", "trust all"},
		{"Continue without trusting", "enter to review hooks"},
	},
	{{"Bypass Permissions mode"}},
	{{"Detected a custom API key in your environment", "Do you want to use this API key?"}},
}

// rateLimitDialogMarkers is readiness.py's RATE_LIMIT_DIALOG: the
// high-confidence provider rate-limit screen markers gc reads as a dialog.
var rateLimitDialogMarkers = []string{"Usage limit reached", "You've hit your limit", "/rate-limit-options"}

// bareRateLimitMarkers is readiness.py's BARE_RATE_LIMIT: the low-confidence
// mention that only counts beside a menu cursor row.
var bareRateLimitMarkers = []string{"rate limit", "Rate limit"}

// rateLimitMenuOptions is readiness.py's RATE_LIMIT_MENU: the options gc's
// ContainsProviderRateLimitScreen reads beside a "rate limit" mention.
var rateLimitMenuOptions = []string{"Keep trying", "Stop"}

// codexBanner and codexStatusSeparator are readiness.py's CODEX_BANNER and
// CODEX_STATUS_SEPARATOR: once Codex draws its status line under its prompt, a
// stale "rate limit" line in scrollback no longer counts.
const (
	codexBanner          = "OpenAI Codex"
	codexStatusSeparator = " · "
)

// startupPromptGlyphs and startupPromptEndings are readiness.py's PROMPT_GLYPHS
// and PROMPT_ENDINGS: the glyphs that mark a shell or agent prompt, standalone
// or before text, and the suffixes a bare prompt line can end in.
var (
	startupPromptGlyphs  = []string{"❯", "›", ">"}
	startupPromptEndings = []string{">", "$", "%", "#", "❯", "›"}
)

// busyMarkers are the literal active-processing indicators a pane shows while a
// turn runs. They carry the three literal clauses of gc's
// paneContainsBusyIndicator (internal/runtime/tmux/tmux.go:6240-6251 at the gc
// edge this provider is verified against); gc's two spinner regexes
// (claudeBusySpinnerRe and claudeBareGerundSpinnerRe) are not ported, so a
// spinner-only pane that emits no OSC 7501 status reads indeterminate here
// where tmux reads busy. That is the safe direction: an unclassified pane is
// evidence of neither state, and the program_status record is the primary
// reading; this scan only runs for an agent that emits no OSC 7501 status.
var busyMarkers = []string{
	"esc to interrupt",
	"Press Esc or Ctrl+C to cancel",
	"[current working directory ",
}

// readyPromptPrefixes are the prompt glyphs a ready composer can show: ❯ is the
// default idle prefix gc uses for tmux (`internal/runtime/tmux/tmux.go:5738`,
// gc's `defaultReadyPromptPrefix`), and the `›`/`>` pair is this provider's
// readiness glyph set (`startupPromptGlyphs` above, from readiness.py's
// `PROMPT_GLYPHS`). The provider has no per-session ready prefix at op time, so
// a conservative default set keeps the fallback from calling a pane idle on a
// glyph it does not recognise.
var readyPromptPrefixes = []string{"❯ ", "› ", "> "}

// startupDialogTailLines is how much of the pane's screen the startup path
// reads: the last 120 lines, as gc's startup-dialog peek does (gc v1.5.1
// internal/runtime/dialog.go:18, startupDialogPeekLines). A marker that
// scrolled above it no longer counts (#205, REQ-007).
const startupDialogTailLines = 120

// startupTail is the last startupDialogTailLines lines of screen. A
// final newline ends the last line and is kept, not counted. A shorter screen
// is returned whole.
func startupTail(screen string) string {
	end := len(strings.TrimSuffix(screen, "\n"))
	for range startupDialogTailLines {
		cut := strings.LastIndexByte(screen[:end], '\n')
		if cut < 0 {
			return screen
		}
		end = cut
	}
	return screen[end+1:]
}

// Names matchedStartupDialog gives the two rate-limit checks.
const (
	dialogNameRateLimit     = "rate-limit"
	dialogNameRateLimitMenu = "rate-limit-menu"
)

// matchedStartupDialog names the startup dialog the screen shows. It checks in
// the order the withhold rule uses and returns the first match: the named
// dialogs in startupDialogGroups order, then the rate-limit screen, then the
// rate-limit menu. A named dialog's name is the first marker of its first
// group, whichever alternative matched, so one dialog always has one name
// (#205, REQ-005).
func matchedStartupDialog(screen, prefix string) (string, bool) {
	for _, groups := range startupDialogGroups {
		if dialogGroupsMatch(screen, groups) {
			return groups[0][0], true
		}
	}
	if rateLimited(screen, rateLimitDialogMarkers) {
		return dialogNameRateLimit, true
	}
	if rateLimitMenu(screen, prefix) {
		return dialogNameRateLimitMenu, true
	}
	return "", false
}

// seedEchoes reports whether the seed's own text matches the named dialog, so
// a gate match after a write may be the seed's echo (REQ-005). The seed is
// matched as typed, not tail-trimmed.
func seedEchoes(seed, prefix, name string) bool {
	if seed == "" {
		return false
	}
	got, ok := matchedStartupDialog(seed, prefix)
	return ok && got == name
}

// dialogGroupsMatch reports whether one marker from each group is on screen.
func dialogGroupsMatch(screen string, groups [][]string) bool {
	for _, alternatives := range groups {
		matched := false
		for _, marker := range alternatives {
			if strings.Contains(screen, marker) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

// rateLimited is readiness.py's _rate_limited: a marker shows, unless Codex has
// finished starting and the marker is only stale scrollback.
func rateLimited(screen string, markers []string) bool {
	if strings.Contains(screen, codexBanner) && codexSettled(screen) {
		return false
	}
	for _, marker := range markers {
		if strings.Contains(screen, marker) {
			return true
		}
	}
	return false
}

// rateLimitMenu is readiness.py's _rate_limit_menu: gc's provider rate-limit
// screen (the mention with its options), or a bare mention beside a numbered
// menu's cursor row. A numbered list with no cursor row (a tip's) is no menu.
func rateLimitMenu(screen, prefix string) bool {
	if strings.Contains(screen, codexBanner) && codexSettled(screen) {
		return false
	}
	if strings.Contains(strings.ToLower(screen), "rate limit") && containsAll(screen, rateLimitMenuOptions) {
		return true
	}
	return rateLimited(screen, bareRateLimitMarkers) && showsMenuCursor(screen, prefix)
}

// showsMenuCursor is readiness.py's _shows_menu_cursor: some line is a numbered
// menu's cursor row, marked by the configured prefix or by a prompt glyph and a
// space.
func showsMenuCursor(screen, prefix string) bool {
	cursors := make([]string, 0, len(startupPromptGlyphs)+1)
	for _, glyph := range startupPromptGlyphs {
		cursors = append(cursors, glyph+" ")
	}
	if prefix != "" {
		cursors = append(cursors, prefix)
	}
	lines := strings.Split(screen, "\n")
	for _, cursor := range cursors {
		for index := range lines {
			if menuCursorRow(lines, index, cursor) {
				return true
			}
		}
	}
	return false
}

// codexSettled is readiness.py's _codex_settled: Codex drew its status line
// ("<model> · <dir>") under its bottom-most prompt line, which it does once
// startup is over.
func codexSettled(screen string) bool {
	lines := strings.Split(screen, "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		if !promptIndicator(lines[index]) {
			continue
		}
		for _, below := range lines[index+1:] {
			if strings.Contains(below, codexStatusSeparator) {
				return true
			}
		}
		return false
	}
	return false
}

// promptIndicator is readiness.py's _prompt_indicator for one line: a shell or
// agent prompt, its glyph alone or before text that is not a numbered menu row
// ("› 1."), or a line ending in a prompt ending.
func promptIndicator(line string) bool {
	text := stripBorder(strings.ReplaceAll(line, "\u00a0", " "))
	text = strings.TrimRight(text, " \t")
	if text == "" {
		return false
	}
	for _, glyph := range startupPromptGlyphs {
		if text == glyph {
			return true
		}
		if rest, ok := strings.CutPrefix(text, glyph+" "); ok && !isNumbered(rest) {
			return true
		}
	}
	for _, ending := range startupPromptEndings {
		if strings.HasSuffix(text, ending) {
			return true
		}
	}
	return false
}

// isNumbered is readiness.py's _numbered: digits, then a dot.
func isNumbered(text string) bool {
	digits := 0
	for digits < len(text) && text[digits] >= '0' && text[digits] <= '9' {
		digits++
	}
	return digits > 0 && digits < len(text) && text[digits] == '.'
}

// containsAll reports whether every substring is on screen.
func containsAll(screen string, subs []string) bool {
	for _, sub := range subs {
		if !strings.Contains(screen, sub) {
			return false
		}
	}
	return true
}

// screenHasPromptPrefix reports whether the screen's live composer shows
// prefix. It reads the screen as gc's paneShowsReadyPrompt does (gc v1.5.1
// internal/runtime/tmux/tmux.go:4199-4231): the bottom-most line showing the
// prefix is the composer (lines above it are past turns), NBSP reads as a
// space, one leading box border is skipped, the bare glyph counts, and the
// cursor row of a numbered menu is no prompt (a startup dialog marks its
// selected option with the same glyph, and typing would pick it). A screen
// showing a dialog as a whole is GCREX-59's gap, not this function's.
func screenHasPromptPrefix(screen, prefix string) bool {
	if prefix == "" {
		return false
	}
	lines := strings.Split(screen, "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		if _, ok := promptRest(lines[index], prefix); ok {
			return !menuCursorRow(lines, index, prefix)
		}
	}
	return false
}

// composerDraftRest reports what the pane's live composer holds. It counts only
// a recognized ready prompt (readyPromptPrefixes: the same glyphs the idle
// snapshot accepts), so an unprefixed composer (Pi's default rendering) is
// unknown rather than empty. A numbered-menu cursor row is a dialog option, not
// a composer. ok=false means "unknown": the screen shows no recognized live
// prompt, or it could not be read.
func composerDraftRest(screen string) (rest string, ok bool) {
	if screen == "" {
		return "", false
	}
	lines := strings.Split(screen, "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		for _, prefix := range readyPromptPrefixes {
			if rest, ok := promptRest(lines[index], prefix); ok && !menuCursorRow(lines, index, prefix) {
				return rest, true
			}
		}
	}
	return "", false
}

// holdsDraft reports whether a recognized live composer holds text.
func holdsDraft(screen string) bool {
	rest, ok := composerDraftRest(screen)
	return ok && rest != ""
}

// promptRest is gc's promptLineRest: what follows prefix on line, and whether
// the line shows it at all. "" means the bare glyph. One leading box border is
// skipped, and an empty prefix matches nothing.
func promptRest(line, prefix string) (string, bool) {
	if prefix == "" {
		return "", false
	}
	text := strings.ReplaceAll(strings.TrimSpace(line), "\u00a0", " ")
	prefix = strings.ReplaceAll(prefix, "\u00a0", " ")
	bare := strings.TrimSpace(prefix)
	for _, candidate := range []string{text, stripBorder(text)} {
		if strings.HasPrefix(candidate, prefix) {
			return strings.TrimLeft(candidate[len(prefix):], " "), true
		}
		if bare != "" && candidate == bare {
			return "", true
		}
	}
	return "", false
}

// menuCursorRow is gc's isMenuCursorRow: a line whose rest reads "N. " is a
// numbered menu's cursor row when the nearest non-blank line above or below it
// is option N-1 or N+1 (unselected options carry no glyph).
func menuCursorRow(lines []string, index int, prefix string) bool {
	rest, ok := promptRest(lines[index], prefix)
	if !ok {
		return false
	}
	number, ok := optionNumber(rest)
	if !ok {
		return false
	}
	for _, step := range []int{-1, 1} {
		if n, ok := neighbourOption(lines, index, step); ok && (n == number-1 || n == number+1) {
			return true
		}
	}
	return false
}

// neighbourOption is the option number of the nearest non-blank line from
// index in direction step, if that line is a numbered option.
func neighbourOption(lines []string, index, step int) (int, bool) {
	for at := index + step; at >= 0 && at < len(lines); at += step {
		row := stripBorder(strings.ReplaceAll(strings.TrimSpace(lines[at]), "\u00a0", " "))
		if row != "" {
			return optionNumber(row)
		}
	}
	return 0, false
}

// optionNumber is gc's menuOptionNumber: N for text starting with ASCII digits
// followed by ". ".
func optionNumber(text string) (int, bool) {
	digits := 0
	for digits < len(text) && text[digits] >= '0' && text[digits] <= '9' {
		digits++
	}
	if digits == 0 || !strings.HasPrefix(text[digits:], ". ") {
		return 0, false
	}
	n, err := strconv.Atoi(text[:digits])
	if err != nil {
		return 0, false
	}
	return n, true
}

// stripBorder removes one leading box border and the blanks around it, matching
// gc's stripLeadingBoxBorder (gc v1.5.1 internal/runtime/tmux/tmux.go:4204-4213).
func stripBorder(text string) string {
	text = strings.TrimLeft(text, " \t")
	for _, border := range []string{"│", "┃"} {
		if strings.HasPrefix(text, border) {
			return strings.TrimLeft(text[len(border):], " \t")
		}
	}
	return text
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

// screenShowsReadyPrompt reports whether some ready prompt prefix has a ready
// glyph at its bottom-most matching row. It searches readyPromptPrefixes in
// order and returns on the first prefix whose bottom-most matching line is not
// a numbered-menu cursor row, so this is a per-prefix search, not a selection
// of the bottom-most prompt-prefixed row across all prefixes: for
// "❯ prior\n› 1. choice\n2. choice" the earlier ❯ row answers true before the
// later menu cursor row is examined. Text after the prefix is accepted; only a
// numbered-menu cursor row is excluded. That is what gc's paneShowsReadyPrompt
// does in its current source. Parity against the pinned gc v1.5.1 is
// unverified, because that tag has no paneShowsReadyPrompt.
//
// Accepting text after the glyph is deliberate: idle readiness asks whether the
// pane is at an interactive boundary, and a composer holding a draft is still
// one. It is also why Idle's Ready cannot tell a caller that the composer is
// empty. The composer's own verdicts do: PhaseComposer's Ready means the
// recognized composer is empty, and its Draft means the composer holds text.
func screenShowsReadyPrompt(screen string) bool {
	for _, prefix := range readyPromptPrefixes {
		if screenHasPromptPrefix(screen, prefix) {
			return true
		}
	}
	return false
}
