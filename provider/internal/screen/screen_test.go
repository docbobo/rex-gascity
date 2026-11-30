package screen

import (
	"errors"
	"strconv"
	"strings"
	"testing"
)

// errScreenRead is the read error a failing screen fixture returns.
var errScreenRead = errors.New("screen read failed")

// Screens shared by several rows.
const (
	trustDialog      = "Do you trust the files in this folder?\n❯ 1. Yes, proceed\n  2. No, exit\n"
	busyScreen       = "working\nesc to interrupt\n"
	prefixCursorMenu = "rate limit\nREADY> 1. Retry\n  2. Wait\n"
	plainEditor      = "pi v1\n❯ "
)

// Dialog names the two rate-limit checks report.
const (
	trustDialogName   = "Trust this folder?"
	rateLimitName     = "rate-limit"
	rateLimitMenuName = "rate-limit-menu"
)

// row is one TestReadVerdicts case: one Reading, the verdict it must yield, and
// the name/source/echo when the row asks for them.
type row struct {
	name    string
	reading Reading
	want    Kind
	dialog  string
	source  Source
	echo    bool
}

// startupRows are the readiness wait, the clear wait's poll and the pre-write
// gate: startup in prompt mode (Prefix set) and in status mode (Prefix "").
// Status-mode rows carry PastFloor only where the caller saw an untrimmed
// "idle" record, and AtBound where the wait's bound arrived.
var startupRows = []row{
	{name: "prompt: dialog", reading: Reading{Prefix: "❯ ", Screen: trustDialog}, want: Dialog, dialog: trustDialogName},
	{name: "prompt: dialog over a matching prompt", reading: Reading{Prefix: "READY>", Screen: "READY>\n" + trustDialog}, want: Dialog, dialog: trustDialogName},
	{name: "prompt: ready prompt", reading: Reading{Prefix: "❯ ", Screen: "booting\n❯ "}, want: Ready},
	{name: "prompt: no prompt yet", reading: Reading{Prefix: "❯ ", Screen: "booting\n"}, want: Withheld},
	{name: "prompt: read fails at the bound", reading: Reading{Prefix: "❯ ", ReadErr: errScreenRead, AtBound: true}, want: Unknown},
	{name: "prompt: ignores the floor and an idle record", reading: Reading{Prefix: "❯ ", PastFloor: true, Screen: "booting\n"}, want: Withheld},
	{name: "status: idle past the floor", reading: Reading{PastFloor: true, Screen: "❯ "}, want: Idle},
	{name: "status: GCREX-59 dialog over an idle record", reading: Reading{PastFloor: true, Screen: trustDialog}, want: Dialog, dialog: trustDialogName},
	{name: "status: idle past the floor, read fails", reading: Reading{PastFloor: true, ReadErr: errScreenRead}, want: Idle},
	{name: "status: dialog at the bound", reading: Reading{AtBound: true, Screen: trustDialog}, want: Dialog, dialog: trustDialogName},
	// The pre-write gate in status mode also reports the seed's echo, so a
	// typed seed that matches a dialog marker is never a fresh sighting.
	{name: "status: seed echoes the dialog at the gate", reading: Reading{PastFloor: true, AtBound: true, Screen: trustDialog, Seed: trustDialog}, want: Dialog, dialog: trustDialogName, echo: true},
	{name: "status: no dialog at the bound", reading: Reading{AtBound: true, Screen: "booting\n"}, want: Unknown},
	{name: "status: read fails at the bound", reading: Reading{AtBound: true, ReadErr: errScreenRead}, want: Unknown},
	{name: "status: no question asked", reading: Reading{Screen: trustDialog}, want: Unknown},
	// D2: prompt mode checks menu cursors with the configured prefix, status
	// mode with none.
	{name: "D2 prompt: prefix cursor beside a bare mention", reading: Reading{Prefix: "READY>", Screen: prefixCursorMenu}, want: Dialog, dialog: rateLimitMenuName},
	{name: "D2 status: same screen at the bound", reading: Reading{AtBound: true, Screen: prefixCursorMenu}, want: Unknown},
	// D3: startup does not consult busy markers; at the settle bound it delivers.
	{name: "D3 status: busy marker at the bound", reading: Reading{AtBound: true, Screen: busyScreen}, want: Unknown},
	// D4: prompt mode accepts only the configured prefix.
	{name: "D4 prompt: another ready glyph", reading: Reading{Prefix: "❯ ", Screen: "booting\n› "}, want: Withheld},
	// The seed's own text may be the dialog the gate sees after a write.
	{name: "prompt: seed echoes the dialog", reading: Reading{Prefix: "❯ ", Screen: trustDialog, Seed: trustDialog}, want: Dialog, dialog: trustDialogName, echo: true},
	{name: "prompt: seed quotes a dialog marker", reading: Reading{Prefix: "❯ ", Screen: plainEditor + "please trust this folder", Seed: "please trust this folder, then run gc prime"}, want: Dialog, dialog: trustDialogName, echo: true},
	{name: "prompt: seed is not the dialog on screen", reading: Reading{Prefix: "❯ ", Screen: trustDialog, Seed: "please fix the failing test"}, want: Dialog, dialog: trustDialogName},
	{name: "prompt: seed matches another dialog", reading: Reading{Prefix: "❯ ", Screen: trustDialog, Seed: "Usage limit reached"}, want: Dialog, dialog: trustDialogName},
}

// idleRows are IdleSnapshot's screen branch.
var idleRows = []row{
	{name: "idle: empty screen", reading: Reading{Phase: PhaseIdle}, want: Unknown},
	{name: "idle: startup dialog", reading: Reading{Phase: PhaseIdle, Screen: trustDialog}, want: Dialog, dialog: trustDialogName},
	{name: "idle: ready prompt", reading: Reading{Phase: PhaseIdle, Screen: "booting\n❯ "}, want: Ready},
	{name: "idle: anything else", reading: Reading{Phase: PhaseIdle, Screen: "booting\n"}, want: Unknown},
	{name: "idle: read fails", reading: Reading{Phase: PhaseIdle, ReadErr: errScreenRead}, want: Unknown},
	// D2: the idle snapshot checks menu cursors with no prefix, so a prefix
	// cursor is no menu.
	{name: "D2 idle: prefix cursor is no menu cursor", reading: Reading{Phase: PhaseIdle, Screen: prefixCursorMenu}, want: Unknown},
	// D3: the idle snapshot consults busy markers.
	{name: "D3 idle: busy marker without a record", reading: Reading{Phase: PhaseIdle, Screen: busyScreen}, want: Busy},
	// D4: the idle snapshot accepts any ready glyph.
	{name: "D4 idle: any ready glyph", reading: Reading{Phase: PhaseIdle, Screen: "booting\n› "}, want: Ready},
}

// turnRows are the confirmation poll (Baseline is the pre-write baseline) and
// the resend ladder's late check (Late, Baseline is the last confirmation
// sample).
var turnRows = []row{
	{name: "turn: screen changed", reading: Reading{Phase: PhaseTurn, Screen: "prompt> hello", Baseline: &Reading{Screen: "prompt>"}}, want: Busy, source: SourceFocused},
	// The typed seed's own echo changes the screen. A composer that still
	// holds a draft means the submit did not land, so it is not a turn.
	{name: "turn: composer still holds the draft", reading: Reading{Phase: PhaseTurn, Screen: "pi v1\n❯ [Pasted text #1 +118 lines]", Baseline: &Reading{Screen: plainEditor}}, want: Unknown},
	{name: "turn: composer cleared and busy marker", reading: Reading{Phase: PhaseTurn, Screen: "✻ Working…\n❯ \n  esc to interrupt", Baseline: &Reading{Screen: plainEditor}}, want: Busy, source: SourceFocused},
	{name: "turn: screen unchanged", reading: Reading{Phase: PhaseTurn, Screen: "prompt>", Baseline: &Reading{Screen: "prompt>"}}, want: Unknown},
	{name: "turn: poll read fails", reading: Reading{Phase: PhaseTurn, ReadErr: errScreenRead, Baseline: &Reading{Screen: "prompt>"}}, want: Unknown},
	{name: "turn: baseline read failed", reading: Reading{Phase: PhaseTurn, Screen: "prompt> hello", Baseline: &Reading{ReadErr: errScreenRead}}, want: Unknown},
	{name: "turn: no baseline", reading: Reading{Phase: PhaseTurn, Screen: "prompt> hello"}, want: Unknown},

	{name: "late turn: unchanged screen", reading: Reading{Phase: PhaseTurn, Late: true, Screen: "a", Baseline: &Reading{Screen: "a"}}, want: Unknown},
	// Without a status record the screen is the only late-turn evidence: a
	// busy marker means the earlier submit started a turn still running.
	{name: "late turn: busy marker", reading: Reading{Phase: PhaseTurn, Late: true, Screen: "working\n  esc to interrupt", Baseline: &Reading{Screen: "working\n"}}, want: LateTurn, source: SourceSettled},
	{name: "late turn: empty composer and busy marker", reading: Reading{Phase: PhaseTurn, Late: true, Screen: "❯ \n  esc to interrupt", Baseline: &Reading{Screen: "❯ "}}, want: LateTurn, source: SourceSettled},
	// A composer that still holds a draft outranks a busy marker, which can
	// be the draft's own text: the earlier submit did not land.
	{name: "late turn: draft holds the seed", reading: Reading{Phase: PhaseTurn, Late: true, Screen: "❯ [Pasted text #1 +118 lines]\n  esc to interrupt", Baseline: &Reading{Screen: "❯ "}}, want: Unknown},
	// A busy marker already on the settled screen is scrollback, not a turn
	// that started during the backoff: the resend may proceed.
	{name: "late turn: unchanged stale marker", reading: Reading{Phase: PhaseTurn, Late: true, Screen: busyScreen, Baseline: &Reading{Screen: busyScreen}}, want: Unknown},
	// An unrelated line changing around an unchanged marker is not new busy
	// evidence: the marker was already there when the submit was written.
	{name: "late turn: stale marker and unrelated change", reading: Reading{Phase: PhaseTurn, Late: true, Screen: busyScreen + "ready", Baseline: &Reading{Screen: busyScreen + "loading"}}, want: Unknown},
	// A settled draft can show the seed's own marker text; the turn that then
	// starts clears the composer and shows the marker as live activity.
	{name: "late turn: draft-owned marker then running", reading: Reading{Phase: PhaseTurn, Late: true, Screen: "❯ \n  esc to interrupt", Baseline: &Reading{Screen: "❯ explain esc to interrupt"}}, want: LateTurn, source: SourceSettled},
	// A marker above the draft is prior turn evidence even though the draft
	// itself is not: initialization clearing only the draft must not resend.
	{name: "late turn: marker above the draft", reading: Reading{Phase: PhaseTurn, Late: true, Screen: "esc to interrupt\n❯ ", Baseline: &Reading{Screen: "esc to interrupt\n❯ prime prompt"}}, want: Unknown},
	// The draft text also occurs inside the footer hint. Only the draft row
	// is draft-owned; the footer copy is carried over, and no second marker
	// appeared, so this is not a new turn.
	{name: "late turn: draft text also in footer", reading: Reading{Phase: PhaseTurn, Late: true, Screen: "❯ \nesc to interrupt", Baseline: &Reading{Screen: "❯ interrupt\nesc to interrupt"}}, want: Unknown},
	// A marker the settled sample already carried is scrollback, but a footer
	// drawn after the window adds a second marker line: the turn started.
	{name: "late turn: carried marker and a new footer", reading: Reading{Phase: PhaseTurn, Late: true, Screen: "esc to interrupt\n❯ \n  esc to interrupt", Baseline: &Reading{Screen: "esc to interrupt\n❯ press enter"}}, want: LateTurn, source: SourceSettled},
	// An empty settled sample leaves nothing to compare the marker against.
	{name: "late turn: empty settled sample", reading: Reading{Phase: PhaseTurn, Late: true, Screen: "  esc to interrupt", Baseline: &Reading{}}, want: LateTurn, source: SourceUnsettled},
	// With no settled sample the caller does not ask.
	{name: "late turn: no settled sample", reading: Reading{Phase: PhaseTurn, Late: true, Screen: busyScreen}, want: Unknown},
	{name: "late turn: read fails", reading: Reading{Phase: PhaseTurn, Late: true, ReadErr: errScreenRead, Baseline: &Reading{Screen: "❯ "}}, want: Unknown},
}

// parityRows are REQ-013: the 43 cases of the deleted per-predicate parity
// tests, each asked on a question where the pinned predicate decides the
// verdict. A row's trailing comment names its source case by file:line at
// 296b74f.
var parityRows = []row{
	// From TestShowsDialogMatchesHerdrCoreReadiness: runtime-herdr-core
	// readiness.py (pinned 0f07496) test_herdrcore_readiness.py. shows_dialog is
	// named-dialog OR any rate-limit marker (gc's ContainsRateLimitDialog), and
	// a Codex screen that has finished starting shows none. Each case is asked
	// (a) on startup in status mode at the bound with no record, and (b) on the
	// idle snapshot with no record.
	{name: "trust dialog (shows_dialog, startup)", reading: Reading{AtBound: true, Screen: trustDialog}, want: Dialog, dialog: trustDialogName},                                                                                                    // readiness_internal_test.go:17
	{name: "trust dialog (shows_dialog, idle)", reading: Reading{Phase: PhaseIdle, Screen: trustDialog}, want: Dialog, dialog: trustDialogName},                                                                                                         // readiness_internal_test.go:17
	{name: "bypass permissions (shows_dialog, startup)", reading: Reading{AtBound: true, Screen: "WARNING: Claude Code running in Bypass Permissions mode\n❯ 1. No, exit\n  2. Yes, I accept\n"}, want: Dialog, dialog: "Bypass Permissions mode"}, // readiness_internal_test.go:18
	{name: "bypass permissions (shows_dialog, idle)", reading: Reading{Phase: PhaseIdle, Screen: "WARNING: Claude Code running in Bypass Permissions mode\n❯ 1. No, exit\n  2. Yes, I accept\n"}, want: Dialog, dialog: "Bypass Permissions mode"},      // readiness_internal_test.go:18
	{name: "custom api key (shows_dialog, startup)", reading: Reading{AtBound: true, Screen: "Detected a custom API key in your environment\n"}, want: Dialog, dialog: "Detected a custom API key in your environment"},                            // readiness_internal_test.go:19
	{name: "custom api key (shows_dialog, idle)", reading: Reading{Phase: PhaseIdle, Screen: "Detected a custom API key in your environment\n"}, want: Dialog, dialog: "Detected a custom API key in your environment"},                                 // readiness_internal_test.go:19
	{name: "theme picker with /theme (shows_dialog, startup)", reading: Reading{AtBound: true, Screen: "Choose the text style\nTo change this later, run /theme\n"}, want: Dialog, dialog: "Choose the text style"},                                // readiness_internal_test.go:20
	{name: "theme picker with /theme (shows_dialog, idle)", reading: Reading{Phase: PhaseIdle, Screen: "Choose the text style\nTo change this later, run /theme\n"}, want: Dialog, dialog: "Choose the text style"},                                     // readiness_internal_test.go:20
	{name: "theme picker without every marker (shows_dialog, startup)", reading: Reading{AtBound: true, Screen: "Choose the text style\n"}, want: Unknown},                                                                                         // readiness_internal_test.go:21
	{name: "theme picker without every marker (shows_dialog, idle)", reading: Reading{Phase: PhaseIdle, Screen: "Choose the text style\n"}, want: Unknown},                                                                                              // readiness_internal_test.go:21
	{name: "hook review with every marker (shows_dialog, startup)", reading: Reading{AtBound: true, Screen: "Hooks need review\nTrust all and continue\nContinue without trusting\n"}, want: Dialog, dialog: "Hooks need review"},                  // readiness_internal_test.go:22
	{name: "hook review with every marker (shows_dialog, idle)", reading: Reading{Phase: PhaseIdle, Screen: "Hooks need review\nTrust all and continue\nContinue without trusting\n"}, want: Dialog, dialog: "Hooks need review"},                       // readiness_internal_test.go:22
	{name: "hook review missing a marker (shows_dialog, startup)", reading: Reading{AtBound: true, Screen: "Hooks need review\nTrust all and continue\n"}, want: Unknown},                                                                          // readiness_internal_test.go:23
	{name: "hook review missing a marker (shows_dialog, idle)", reading: Reading{Phase: PhaseIdle, Screen: "Hooks need review\nTrust all and continue\n"}, want: Unknown},                                                                               // readiness_internal_test.go:23
	{name: "usage limit (shows_dialog, startup)", reading: Reading{AtBound: true, Screen: "You've hit your limit\n"}, want: Dialog, dialog: rateLimitName},                                                                                         // readiness_internal_test.go:24
	{name: "usage limit (shows_dialog, idle)", reading: Reading{Phase: PhaseIdle, Screen: "You've hit your limit\n"}, want: Dialog, dialog: rateLimitName},                                                                                              // readiness_internal_test.go:24
	// Old false. The idle row is then decided by screenShowsReadyPrompt, which sees "❯ ".
	{name: "a live composer is no dialog (shows_dialog, startup)", reading: Reading{AtBound: true, Screen: "❯ Try it\n"}, want: Unknown}, // readiness_internal_test.go:25
	{name: "a live composer is no dialog (shows_dialog, idle)", reading: Reading{Phase: PhaseIdle, Screen: "❯ Try it\n"}, want: Ready},        // readiness_internal_test.go:25
	// Old false. The idle row is then decided by screenShowsReadyPrompt, which sees "› ".
	{name: "codex settled hides the bare mention (shows_dialog, startup)", reading: Reading{AtBound: true, Screen: "OpenAI Codex\n› ask about the rate limit\n  gpt-5 · ~/repo\n"}, want: Unknown}, // readiness_internal_test.go:26
	{name: "codex settled hides the bare mention (shows_dialog, idle)", reading: Reading{Phase: PhaseIdle, Screen: "OpenAI Codex\n› ask about the rate limit\n  gpt-5 · ~/repo\n"}, want: Ready},        // readiness_internal_test.go:26
	// herdr-core shows_dialog says dialog; withholds_first_turn narrows it; dead
	// matcher deleted in #44. The rows pin today's live verdicts. The idle row is
	// decided by screenShowsReadyPrompt, which sees "› ".
	{name: "codex not settled shows the bare mention (shows_dialog, startup)", reading: Reading{AtBound: true, Screen: "OpenAI Codex\n› ask about the rate limit\n"}, want: Unknown}, // readiness_internal_test.go:27
	{name: "codex not settled shows the bare mention (shows_dialog, idle)", reading: Reading{Phase: PhaseIdle, Screen: "OpenAI Codex\n› ask about the rate limit\n"}, want: Ready},        // readiness_internal_test.go:27
	// herdr-core shows_dialog says dialog; withholds_first_turn narrows it; dead
	// matcher deleted in #44. The rows pin today's live verdicts: a one-option
	// menu has no numbered neighbour, so menuCursorRow reads "› 1. Retry" as a
	// composer and the idle row is decided by screenShowsReadyPrompt (the
	// single-option Codex rate-limit menu follow-up in the #44 PR body).
	{name: "codex rate-limit menu is a dialog (shows_dialog, startup)", reading: Reading{AtBound: true, Screen: "OpenAI Codex\nrate limit\n› 1. Retry\n  enter confirm · esc skip\n"}, want: Unknown}, // readiness_internal_test.go:28
	{name: "codex rate-limit menu is a dialog (shows_dialog, idle)", reading: Reading{Phase: PhaseIdle, Screen: "OpenAI Codex\nrate limit\n› 1. Retry\n  enter confirm · esc skip\n"}, want: Ready},        // readiness_internal_test.go:28

	// From TestWithholdsFirstTurnMatchesHerdrCoreReadiness: runtime-herdr-core
	// readiness.py (pinned 0f07496) test_herdrcore_readiness.py. A named dialog,
	// a high-confidence rate-limit screen, or a bare "rate limit" mention beside
	// a numbered menu's cursor row withholds; a bare mention with no menu does
	// not. A case with a prefix is asked on startup in prompt mode with that
	// prefix; a case with no prefix on startup in status mode at the bound. An
	// old false in prompt mode is then decided by screenHasPromptPrefix:
	// prompt-ready when the screen shows the prefix, else waiting.
	{name: "trust dialog (withholds_first_turn, startup)", reading: Reading{Prefix: "❯ ", Screen: trustDialog}, want: Dialog, dialog: trustDialogName},                                       // readiness_internal_test.go:53
	{name: "usage limit with a prompt (withholds_first_turn, startup)", reading: Reading{Prefix: "READY>", Screen: "You've hit your limit\nREADY> \n"}, want: Dialog, dialog: rateLimitName}, // readiness_internal_test.go:54
	// Old false. The row is then decided by screenHasPromptPrefix, which sees READY>.
	{name: "bare mention under the prompt (withholds_first_turn, startup)", reading: Reading{Prefix: "READY>", Screen: "READY> \n  rate limit: 40% used\n"}, want: Ready},                                                                // readiness_internal_test.go:55
	{name: "bare mention with no prompt (withholds_first_turn, startup)", reading: Reading{Prefix: "READY>", Screen: "booting\n  rate limit: 40% used\n"}, want: Withheld},                                                               // readiness_internal_test.go:56
	{name: "bare mention beside a glyph with no prefix, status line (withholds_first_turn, startup)", reading: Reading{AtBound: true, Screen: "❯ \n  Rate limit resets at 5pm\n"}, want: Unknown},                                        // readiness_internal_test.go:57
	{name: "bare mention on its own line (withholds_first_turn, startup)", reading: Reading{AtBound: true, Screen: "Rate limit reached\nretrying...\n"}, want: Unknown},                                                                  // readiness_internal_test.go:58
	{name: "bare mention on the marker's own line (withholds_first_turn, startup)", reading: Reading{AtBound: true, Screen: "Rate limit reached: 100%\n"}, want: Unknown},                                                                // readiness_internal_test.go:59
	{name: "bare mention in a tip (withholds_first_turn, startup)", reading: Reading{Prefix: "❯ ", Screen: "Welcome\nTip: avoid hitting the rate limit by...\n"}, want: Withheld},                                                        // readiness_internal_test.go:60
	{name: "numbered list with no cursor row (withholds_first_turn, startup)", reading: Reading{Prefix: "❯ ", Screen: "Tips:\n1. mind the rate limit\n2. use /compact\n"}, want: Withheld},                                               // readiness_internal_test.go:61
	{name: "provider rate-limit screen (withholds_first_turn, startup)", reading: Reading{AtBound: true, Screen: "Rate limit reached\n1. Keep trying\n2. Stop\n"}, want: Dialog, dialog: rateLimitMenuName},                              // readiness_internal_test.go:62
	{name: "provider rate-limit screen with a cursor (withholds_first_turn, startup)", reading: Reading{Prefix: "❯ ", Screen: "Rate limit reached\n❯ 1. Keep trying\n  2. Stop\n"}, want: Dialog, dialog: rateLimitMenuName},             // readiness_internal_test.go:63
	{name: "uppercase provider rate-limit screen (withholds_first_turn, startup)", reading: Reading{AtBound: true, Screen: "RATE LIMIT REACHED\n1. Keep trying\n2. Stop\n"}, want: Dialog, dialog: rateLimitMenuName},                    // readiness_internal_test.go:64
	{name: "usage-limit menu with a cursor (withholds_first_turn, startup)", reading: Reading{AtBound: true, Screen: "Usage limit reached for gemini-3-flash-preview.\n1. Keep trying\n2. Stop\n"}, want: Dialog, dialog: rateLimitName}, // readiness_internal_test.go:65
	{name: "bare mention beside a cursor and prefix (withholds_first_turn, startup)", reading: Reading{Prefix: "❯ ", Screen: "rate limit\n❯ 1. Retry\n  2. Wait\n"}, want: Dialog, dialog: rateLimitMenuName},                            // readiness_internal_test.go:66
	{name: "bare mention beside a glyph with no prefix, menu cursor (withholds_first_turn, startup)", reading: Reading{AtBound: true, Screen: "rate limit\n❯ 1. Retry\n  2. Wait\n"}, want: Dialog, dialog: rateLimitMenuName},           // readiness_internal_test.go:67
	{name: "bare mention beside a prefix cursor (withholds_first_turn, startup)", reading: Reading{Prefix: "READY>", Screen: "rate limit\nREADY> 1. Retry\n  2. Wait\n"}, want: Dialog, dialog: rateLimitMenuName},                       // readiness_internal_test.go:68
	{name: "codex settled hides the menu (withholds_first_turn, startup)", reading: Reading{AtBound: true, Screen: "OpenAI Codex\n› why did Rate limit reached show Keep trying and Stop\n  gpt-5 · ~/repo\n"}, want: Unknown},           // readiness_internal_test.go:69
	// Old false. The row is then decided by screenHasPromptPrefix, which sees READY>.
	{name: "a plain prompt (withholds_first_turn, startup)", reading: Reading{Prefix: "READY>", Screen: "READY> \n"}, want: Ready}, // readiness_internal_test.go:70

	// From TestscreenHasPromptPrefixMatchesGcPaneShowsReadyPrompt: gc's
	// paneShowsReadyPrompt. The deleted test cited gc v1.5.1
	// internal/runtime/tmux/tmux.go:4199-4231, which holds matchesPromptPrefix
	// and stripLeadingBoxBorder; paneShowsReadyPrompt and isMenuCursorRow are at
	// gc edge 890a58a3e internal/runtime/tmux/tmux.go:5554 and :5583.
	// The bottom-most prompt line decides, NBSP reads as a space, one leading
	// box border is skipped, the bare glyph counts, and a numbered menu's cursor
	// row is no prompt. Each case is asked on startup in prompt mode with its
	// prefix.
	{name: "bare glyph on its own line (paneShowsReadyPrompt, startup)", reading: Reading{Prefix: "❯ ", Screen: "booting\n❯ "}, want: Ready},            // nudge_prompt_internal_test.go:18
	{name: "glyph then draft text (paneShowsReadyPrompt, startup)", reading: Reading{Prefix: "❯ ", Screen: "booting\n❯ hello"}, want: Ready},            // nudge_prompt_internal_test.go:19
	{name: "bare glyph with no trailing space (paneShowsReadyPrompt, startup)", reading: Reading{Prefix: "❯ ", Screen: "booting\n❯"}, want: Ready},      // nudge_prompt_internal_test.go:20
	{name: "nbsp between glyph and text (paneShowsReadyPrompt, startup)", reading: Reading{Prefix: "❯ ", Screen: "booting\n❯\u00a0hello"}, want: Ready}, // nudge_prompt_internal_test.go:21
	{name: "box border before the glyph (paneShowsReadyPrompt, startup)", reading: Reading{Prefix: "❯ ", Screen: "booting\n│ ❯ hello"}, want: Ready},    // nudge_prompt_internal_test.go:22
	{name: "thick box border before the glyph (paneShowsReadyPrompt, startup)", reading: Reading{Prefix: "❯ ", Screen: "booting\n┃❯ "}, want: Ready},    // nudge_prompt_internal_test.go:23
	{name: "glyph only in past output (paneShowsReadyPrompt, startup)", reading: Reading{Prefix: "❯ ", Screen: "❯ old turn\ndone"}, want: Ready},        // nudge_prompt_internal_test.go:24
	// Masked: the screen matches the trust dialog's "trust this folder" marker
	// (startupDialogGroups), so prompt mode reads dialog before the prompt rule
	// runs. The direct predicate rows keep the old false.
	{name: "selected dialog option is no prompt (paneShowsReadyPrompt, startup)", reading: Reading{Prefix: "❯ ", Screen: "Do you trust this folder?\n❯ 1. Yes\n  2. No"}, want: Dialog, dialog: trustDialogName}, // nudge_prompt_internal_test.go:25
	{name: "second dialog option below the cursor (paneShowsReadyPrompt, startup)", reading: Reading{Prefix: "❯ ", Screen: "Menu\n❯ 2. Keep trying\n  1. Stop"}, want: Withheld},                                 // nudge_prompt_internal_test.go:26
	{name: "a draft starting 1. is still a prompt (paneShowsReadyPrompt, startup)", reading: Reading{Prefix: "❯ ", Screen: "booting\n❯ 1. fix the test\n"}, want: Ready},                                         // nudge_prompt_internal_test.go:27
	{name: "no glyph anywhere (paneShowsReadyPrompt, startup)", reading: Reading{Prefix: "❯ ", Screen: "booting\nworking"}, want: Withheld},                                                                      // nudge_prompt_internal_test.go:28
	// Masked by mode selection: an empty prefix is status mode, which never asks
	// screenHasPromptPrefix. The direct predicate rows keep the old false.
	{name: "empty prefix matches nothing (paneShowsReadyPrompt, startup)", reading: Reading{AtBound: true, Screen: "booting\n❯ "}, want: Unknown},        // nudge_prompt_internal_test.go:29
	{name: "border glyph alone is not the prefix (paneShowsReadyPrompt, startup)", reading: Reading{Prefix: "❯ ", Screen: "booting\n│"}, want: Withheld}, // nudge_prompt_internal_test.go:30
}

// composerRows are the attached-draft gate: a recognized live composer that
// holds text is Draft, one that is empty is Ready, and no recognized prompt is
// Unknown.
var composerRows = []row{
	{name: "composer: bare glyph", reading: Reading{Phase: PhaseComposer, Screen: "done\n❯ "}, want: Ready},
	{name: "composer: single-line draft", reading: Reading{Phase: PhaseComposer, Screen: "❯ half a sentence"}, want: Draft},
	{name: "composer: numbered menu cursor", reading: Reading{Phase: PhaseComposer, Screen: "❯ 1. Trust this folder?\n  2. No, exit"}, want: Unknown},
	{name: "composer: no prompt", reading: Reading{Phase: PhaseComposer, Screen: "plain output only"}, want: Unknown},
	{name: "composer: empty screen", reading: Reading{Phase: PhaseComposer}, want: Unknown},
	{name: "composer: read fails", reading: Reading{Phase: PhaseComposer, ReadErr: errScreenRead, Screen: plainEditor}, want: Unknown},
}

// TestReadVerdicts maps one Reading to one Verdict for every phase, and pins
// the dialog name, the evidence source and the seed echo. Rows named D2-D4 pin
// the divergences issue #44 keeps.
func TestReadVerdicts(t *testing.T) {
	rows := []row{}
	for _, group := range [][]row{startupRows, idleRows, turnRows, parityRows, composerRows} {
		rows = append(rows, group...)
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			got := Read(r.reading)
			if got.Kind != r.want {
				t.Errorf("Kind = %v, want %v", got.Kind, r.want)
			}
			if got.Dialog != r.dialog {
				t.Errorf("Dialog = %q, want %q", got.Dialog, r.dialog)
			}
			if got.Source != r.source {
				t.Errorf("Source = %v, want %v", got.Source, r.source)
			}
			if got.Echo != r.echo {
				t.Errorf("Echo = %v, want %v", got.Echo, r.echo)
			}
		})
	}
}

// predicateRows hold the parity cases no verdict row can observe (masked
// cases), asserted directly on the predicate. Nothing else belongs here.
var predicateRows = []struct {
	name   string
	screen string
	prefix string
	want   bool
}{
	// nudge_prompt_internal_test.go:25: prompt mode reads this screen as a
	// dialog before it asks screenHasPromptPrefix.
	{"selected dialog option is no prompt", "Do you trust this folder?\n❯ 1. Yes\n  2. No", "❯ ", false},
	// nudge_prompt_internal_test.go:29: an empty prefix selects status mode. The
	// guard mirrors gc v1.5.1 matchesPromptPrefix
	// (internal/runtime/tmux/tmux.go:4204-4206).
	{"empty prefix matches nothing", "booting\n❯ ", "", false},
}

// TestscreenHasPromptPrefix pins the ready-prompt scanner on its own, including
// the cases a phase's ordering masks.
func TestScreenHasPromptPrefix(t *testing.T) {
	cases := []struct {
		screen, prefix string
		want           bool
	}{
		{"❯ ", "❯ ", true},
		{"❯ draft", "❯ ", true},
		{"❯ 1. Yes\n  2. No", "❯ ", false},
		{"plain", "❯ ", false},
		{"", "❯ ", false},
		{"❯ ", "", false},
	}
	for _, tc := range cases {
		if got := screenHasPromptPrefix(tc.screen, tc.prefix); got != tc.want {
			t.Errorf("screenHasPromptPrefix(%q, %q) = %v, want %v", tc.screen, tc.prefix, got, tc.want)
		}
	}
	for _, row := range predicateRows {
		t.Run(row.name, func(t *testing.T) {
			if got := screenHasPromptPrefix(row.screen, row.prefix); got != row.want {
				t.Errorf("screenHasPromptPrefix(%q, %q) = %v, want %v", row.screen, row.prefix, got, row.want)
			}
		})
	}
}

// TestcomposerDraftRest covers REQ-001 and the fixture list in REQ-009: the
// bottom-most prompt row is the live composer, a numbered-menu cursor is not,
// and NBSP or one box border is skipped exactly as promptRest does.
func TestComposerDraftRest(t *testing.T) {
	cases := []struct {
		name   string
		screen string
		want   string
		ok     bool
	}{
		{name: "bare glyph", screen: "done\n❯ ", want: "", ok: true},
		{name: "single-line draft", screen: "❯ half a sentence", want: "half a sentence", ok: true},
		{name: "multiline draft", screen: "❯ first line\nsecond line", want: "first line", ok: true},
		{name: "transcript above the composer", screen: "assistant: hi\n❯ my draft", want: "my draft", ok: true},
		{name: "bottom-most row wins", screen: "❯ old\nnew output\n› live", want: "live", ok: true},
		{name: "numbered menu cursor", screen: "❯ 1. Trust this folder?\n  2. No, exit", ok: false},
		{name: "nbsp prefix", screen: "\u00a0❯ draft", want: "draft", ok: true},
		{name: "box border", screen: "│ > draft", want: "draft", ok: true},
		{name: "no prompt", screen: "plain output only", ok: false},
		{name: "empty screen", screen: "", ok: false},
		{name: "second glyph", screen: "> other", want: "other", ok: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := composerDraftRest(tc.screen)
			if ok != tc.ok || got != tc.want {
				t.Errorf("composerDraftRest(%q) = %q, %v; want %q, %v", tc.screen, got, ok, tc.want, tc.ok)
			}
		})
	}
}

// TestMatchedStartupDialogNames pins REQ-005: one stable name per dialog (the
// first marker of its first group), checked in the withhold rule's order.
func TestMatchedStartupDialogNames(t *testing.T) {
	cases := []struct {
		name, screen, prefix, want string
		ok                         bool
	}{
		{"trust alternative keeps the group's first marker", "Do you trust the files in this folder?\n❯ 1. Yes, proceed\n  2. No, exit\n", "", "Trust this folder?", true},
		{"lower-case trust alternative", "please trust this folder", "", "Trust this folder?", true},
		{"theme dialog", "Choose the text style\n/theme\n", "", "Choose the text style", true},
		{"hooks dialog with lower-case alternatives", "hooks need review\ntrust all\nenter to review hooks\n", "", "Hooks need review", true},
		{"named dialog before a rate limit", "Trust this folder?\nUsage limit reached\n", "", "Trust this folder?", true},
		{"rate limit", "Usage limit reached\n", "", "rate-limit", true},
		{"rate-limit menu", "rate limit\nKeep trying\nStop\n", "", "rate-limit-menu", true},
		{"plain editor", "pi v1\n❯ ", "", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := matchedStartupDialog(c.screen, c.prefix)
			if got != c.want || ok != c.ok {
				t.Fatalf("matchedStartupDialog = %q, %v; want %q, %v", got, ok, c.want, c.ok)
			}
			// The startup question reports the same answer: Dialog exactly when
			// a dialog is named.
			if v := Read(Reading{Prefix: c.prefix, AtBound: c.prefix == "", Screen: c.screen}); (v.Kind == Dialog) != c.ok || (c.ok && v.Dialog != c.want) {
				t.Fatalf("Read = %v %q, want Dialog %v %q", v.Kind, v.Dialog, c.ok, c.want)
			}
		})
	}
}

// TestStartupScreenTail pins REQ-007: the startup path reads the last 120 lines
// and a shorter screen whole.
func TestStartupScreenTail(t *testing.T) {
	short := "line 1\nline 2\n"
	if got := startupTail(short); got != short {
		t.Fatalf("startupTail(short) = %q, want %q", got, short)
	}
	var b strings.Builder
	for i := 1; i <= 200; i++ {
		b.WriteString("line " + strconv.Itoa(i) + "\n")
	}
	long := b.String()
	got := startupTail(long)
	if strings.Contains(got, "line 80\n") || !strings.Contains(got, "line 81\n") {
		t.Fatalf("startupTail kept the wrong lines: %q", got)
	}
	if strings.Count(got, "\n") != 120 {
		t.Fatalf("startupTail kept %d lines, want 120", strings.Count(got, "\n"))
	}
	if got := startupTail(strings.TrimSuffix(long, "\n")); !strings.HasPrefix(got, "line 81\n") {
		t.Fatalf("startupTail without a final newline = %q", got)
	}
}
