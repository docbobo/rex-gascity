# 0039. A detach does not end the composer-draft gate

- Status: Proposed
- Date: 2026-12-01

## Context

ADR-0025 refuses an ordinary `nudge` onto an attached pane whose live composer
holds text. `Provider.guardComposerDraft`
(`provider/internal/provider/pane_delivery.go`) implements it: read attachment,
sample the composer, and on an empty composer wait the settle window
(`defaultDraftSettleWindow`, 500 ms) and sample again so a human who starts
typing as delivery begins is still caught.

The second attachment read decided the gate's scope. When the app client was
gone after the settle window, the gate returned without refusing, on the
reading that a detach ends the gate for this attempt (REQ-004). But a detach
does not empty the composer. The pane still holds the reply the human typed,
and the write that follows appends gc's text to it and presses one Enter, so
the agent receives a merged line and the human's own reply is neither delivered
nor reported. `gcrex-kut71ba` recorded the related case from the other side: a
reply typed into an attached pane that never reached the agent, with no trace
in gc's own records.

## Decision

The composer sample after the settle window runs regardless of attachment, and
a non-empty composer refuses the nudge. A detach ends the gate for an empty
pane, never for text the gate already saw appear.

A pane that never reported an app client is still not gated and reads no
screen: delivery keeps its input behavior byte for byte (REQ-003), including
the number of Rex calls. Only a pane that was attached when the gate began can
reach the second sample.

## Consequences

- A draft that appears while gc is delivering is protected even when the human
  closes the app. The first delivery answers the existing `busy` outcome
  (`ErrNudgeBusy`, detail `refusing to type: attached pane holds a composer
  draft`) instead of typing onto the reply.
- The refusal is per attempt, not a latch. A later delivery to the same
  detached pane re-reads the screen from scratch and, being unattached, takes
  the REQ-003 path: it records the orphaned draft and delivers. A stale draft
  therefore cannot wedge a seat.
- Only a detach inside the settle window pays the extra read; an unattached
  ordinary nudge keeps its call sequence exactly.
- A reply buffered inside the Rex client and never sent to the pane still
  leaves no screen trace, so gc cannot see it, and a reply left unsent on a
  pane that was already detached when delivery began still has no gate. Both
  are recorded as the residual in `gcrex-kut71ba`; neither is a provider
  behavior this ADR changes.

## Alternatives rejected

- **Keep "a detach ends the gate for this attempt."** It is what made the write
  append to and submit a reply the gate had just observed. The detach is the
  human leaving, not the human deleting their text.
- **Gate non-attached panes and refuse there too.** A draft gc itself left
  unsubmitted (a failed submit key, `GC_NUDGE_SUBMIT_FAILED`) would then block
  every later delivery with no human attached to clear it: a wedged seat
  instead of a merged line. REQ-003 keeps unattended panes unconditional.
- **Clear the composer before typing (the resend path's ctrl+u).** It discards
  the human's reply, which is the loss this ADR is about, and a clear key is
  forbidden on an ordinary nudge (REQ-006).
- **Submit the orphaned draft first (Enter-only, then the caller's text).** It
  cannot tell a human's reply from gc's own stale seed on the screen, so it can
  send a late duplicate of a seed the submit key already failed to send. The
  tracked `GC_NUDGE_SUBMIT_FAILED` marker covers only the marker's own window,
  not a seed left typed by a cancel between the write and the key.
