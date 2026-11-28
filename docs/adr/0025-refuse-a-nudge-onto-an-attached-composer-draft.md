# 0025. Refuse a nudge onto an attached pane's live composer draft

- Status: Proposed
- Date: 2026-11-28

## Context

`nudge` types a message into a pane and presses Enter. When a person is
attached to that pane and has text in the live composer, the delivery appends
to the draft and submits it, so the person's half-written sentence is sent as
part of the nudge. The provider already refuses a working or blocked pane with
`ErrNudgeBusy` (`internal/provider/nudge.go`), and gc refunds a `busy` input
outcome on the target Edge build. Attachment is available through
`IsAttached`/`attached` (`internal/provider/attach.go`), and the rendered
screen through `paneScreen` (`internal/provider/nudge_delivery.go`) and
`composerDraftRest` (`internal/provider/readiness.go`).

The runtime must not block, edit, or clear a human's composer, and it must not
newly block unattended agent panes.

## Decision

We add an attached-only, two-sample composer-draft gate to the ordinary nudge
path (`internal/provider/draft_gate.go`, entered from
`deliverPaneTextOnce`). When `GuardComposerDraft` is set — only by
`NudgeReport` — and a human is attached:

1. Sample the live composer. A non-empty draft refuses with the existing
   `busy` outcome and the fixed detail
   `refusing to type: attached pane holds a composer draft`; nothing is typed.
2. An empty live composer waits the settle window
   (`defaultDraftSettleWindow`, 500 ms) and samples again. A draft that appears
   inside the window refuses.
3. An unknown reading — failed capture, no recognized live prompt, or a failed
   attachment read — never refuses; delivery proceeds and the reason is
   recorded in the nudge diagnostics.

The secret-input guard is re-run after the settle window and before the write.
The no-clear-key rule is pinned by a test. The bound on a repeated refusal is
gc's queued-nudge retry budget; the provider adds no timer.

## Consequences

A person's draft is left untouched and the nudge is retried later. The
provider's `busy` accounting is reused, so no gc change is required. An
ordinary nudge to an attached pane now performs an attachment read and up to
two screen reads, adding latency bounded by the settle window. A pane whose
composer renders without a recognized prompt (Pi's default composer) is not
protected; the gate treats it as unknown and delivers. The check-to-write race
is narrowed, not closed: a keystroke after the second sample can still race the
write, and no provider-wide lock is held across a human's typing.

## Alternatives rejected

- **A new `ErrNudgeComposing` sentinel and outcome word.** It needs the same gc
  change as reusing `busy` (SCOPE-003) and adds a wire word gc does not know.
- **Gate every pane, attached or not.** It would block unattended agent panes
  that legitimately receive nudges, and a non-attached pane has no human
  watching its composer (REQ-003).
- **A pane-keyed refusal timer with `maxDraftWait`.** The provider is a per-op
  process and the only store is one record per session name, so an in-memory
  timer cannot span attempts and a pane-keyed stamp can expire a newer reminder
  against an older deadline (REQ-007). The bound belongs to gc's retry budget.
- **Clear the draft with Ctrl+U instead of refusing.** It discards input a
  person may still be typing and solves the wrong problem; clearing is a
  non-goal. The provider never presses a clear key on an ordinary nudge
  (REQ-006).
- **Hold a provider-wide lock across the two samples and the write.** It would
  serialize unrelated deliveries and still not prevent a keystroke after the
  last sample.
