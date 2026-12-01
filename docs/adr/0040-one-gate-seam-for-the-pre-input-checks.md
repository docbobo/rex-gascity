# 0040. One gate seam for the pre-input checks

- Status: Proposed
- Date: 2026-12-01

## Context

The delivery ladder runs two kinds of gate before it feeds a pane: the
attached-only composer-draft gate (`Provider.guardComposerDraft`,
`provider/internal/provider/pane_delivery.go`) and the startup dialog gate
(`startupDialogGate`, `provider/internal/provider/nudge_delivery.go`).

They reached the ladder by different routes, and the ladder inferred behavior
from which one it held:

- The draft gate was a `bool` field on the delivery request, consumed as a
  positional argument of `deliverPaneTextOnce`.
- The dialog gate was an interface value, checked ad hoc: `capped` before the
  first attempt, `check` at pre-write, pre-resend and pre-submit.
- The post-settle secret re-check existed only because the ladder knew the
  draft gate was the one that waited. The hard stop existed only because it
  knew the dialog gate was the one that capped. Which points a gate ran at was
  a property of its concrete type, not of its contract.

Every one of those facts is what `preInputChecks`
(`provider/internal/provider/preinput.go`, #239) needs to publish the order.
The table could only list the gates it was handed as opaque names, and each new
gate would have to be threaded through the call chain as another parameter.

## Decision

The ladder knows a gate by three things and nothing else: a static contract
(`gateSpec`: check name, the ladder points it runs at, whether it waits a
settle window, whether it caps the first attempt's reads), where the input call
sits (`gateCall`: point, typed, binding), and one answer (`gateOutcome`: stop,
waited, reason, the dialog's stop).

- `inputGate` is `spec()`, `capFirstAttempt()`, `check()`.
- A request carries a list of gates (`paneTextRequest.Gates`). The draft gate
  is `composerDraftGate{p, b}`; the dialog gate is `startupDialogGate{p, b, w}`.
- `preInputChecks` appends one row per gate whose spec applies at the point,
  in the caller's order, and the post-settle secret row after a gate that
  waits.
- `capFirstAttempt` (`provider/internal/provider/pane_delivery.go`) hands the
  first attempt the hard stop of the first gate whose spec caps, and every
  later attempt the caller's context.
- A resend's table runs its gate rows at the pre-resend point
  (`preInputContext.gatePoint`), so the dialog gate reads where seed text may
  already be on screen.

Behavior is unchanged for both gates: same reads, same order, same markers,
same refusals, same call counts.

## Consequences

- Adding a gate is a spec and a `check`. The ladder needs no new field, no new
  positional argument, and no new `if` that asks which gate it holds.
- The order table is the only place that decides when a gate runs, and
  `preinput_check_order_test.go` pins it; `gate_spec_test.go` pins each spec's
  contract, the resend gate point, one check per gate per point, and the hard
  stop's first-attempt-only scope.
- A gate's spec hides what it reads (screen tail, attachment, composer) and
  how long it waits; a caller supplies gates and nothing else.

## Alternatives rejected

- **Two fields on the request (a dialog gate and a draft bool).** That is the
  shape this replaces: the ladder keeps the knowledge of which gate waits and
  which caps, and the next gate adds a third field.
- **Let each gate decide its own point by inspecting the attempt.** The gate
  would then own the ladder's sequencing, and #239's one published order would
  be split across the gates again.
- **Cap every attempt, not just the first.** The hard stop exists because the
  first write may still be prevented (nothing is typed). After the first seed
  is submitted, a bounded read would cut the resend's check short instead of
  reporting the cancel it saw.
- **Have the draft gate also run at pre-resend.** A resend submits a seed the
  pane already accepted; its risk is a clear key or a second seed, not
  appending to a human's draft, and a draft probe there would add two reads to
  every recovery.
