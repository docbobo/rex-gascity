# 0038. A bare program_status record does not clear the startup-delivery marker

- Status: Accepted
- Date: 2026-12-01

## Context

Startup delivery leaves `GC_STARTUP_DELIVERY_UNCONFIRMED` on a pane when the
seed was typed but its turn could not be confirmed
(`internal/provider/nudge_delivery.go`, `recordStartupDeliveryUnconfirmed`).
For a named session the marker is the only signal: gc never reads it
(`git grep` finds no hit), stamps `primed_at` from its routing plan, and its
queued-nudge backstop covers pool slots only (gc edge
`cmd/gc/idle_nudge.go:88-136`). See `docs/rex-provider.md`, "Startup seed and
dialogs".

`deliverPaneText` (`internal/provider/pane_delivery.go`) reports a late turn
from two places: the resend ladder's late check after a backoff
(`lateTurnVerdict`, `internal/provider/panestate.go`), and the recovery retype's
own baseline read (`errRecoveryTurnStarted`, added by #335 so a retype cannot
type the seed a second time into a pane already running a turn).
`finishStartupDelivery` mapped both to `clearStartupDeliveryUnconfirmed`, on the
reasoning that a running turn is the earlier submit landing.

`lateTurnVerdict` returns a late turn for two different readings. With no
`program_status` record it compares the pane's screen with the last
confirmation poll's sample; the seed's own settled draft giving way to a turn is
positive evidence that the seed's submit started that turn. With a record it
returns a late turn whenever the record says `working` or `blocked`, and a
record says only that a turn is running. A person attached to the pane, or a
concurrent gc nudge, starts a turn too, and neither carries the seed.
CodeRabbit raised this on docbobo/rex-gascity#337 for the recovery branch
(`provider/internal/provider/pane_delivery.go:213-214`): stopping input is
right, but the record does not support "the seed was received".

## Decision

We keep the marker unless the ladder's own evidence shows the seed's submit
started the turn. Evidence is the screen comparison against the confirmation
poll's sample: the seed's own settled draft gave way to a turn. A bare
`working` or `blocked` record is not evidence, at either late-turn site. The
ladder still stops on both stops: no second write, no further Enter. The marker
then records `late-turn: a turn started while the ladder waited; the seed may
not be in that turn`, so an operator who reads it can check the running pane
before resending.

## Consequences

A seed that landed behind a status record keeps a marker an operator must read
and clear by hand. The marker says a turn is running; it does not claim the seed
was lost. The alternative error is silent: a named session that never received
its first prompt, which nothing else rescues. A late turn that only the screen
proves still clears the key, so the common late-seed case (gcrex-2diucls) gets
no false marker. The marker keeps one key and one string value; `late-turn:`
joins `withheld:` and the existing failure details, and no reader has to
distinguish values to find a pane that needs a look.

## Alternatives rejected

- **Clear the marker on a `working` or `blocked` record (the state at PR
  #337).** It asserts the seed landed from evidence that does not carry that
  information: the record names a running turn, not its input, and an attached
  person or a concurrent nudge starts turns too.
- **Never clear the marker on any late turn.** It also drops the screen
  comparison, which does prove the seed's own draft gave way to a turn, and it
  would leave a false marker on every large seed that lands after the
  confirmation window — the case the per-KiB window extension exists for
  (gcrex-2diucls).
- **Add a second metadata key for the uncertain state.** Two keys describing
  one pane state need precedence rules of their own and a migration for panes
  written before it. A new value of the existing key is read by every consumer
  that already greps it, and `withheld:` and the failure details keep their
  meaning.
- **Stop the retype and retype anyway on a later attempt.** A second write
  duplicates a seed the pane may already hold, which is exactly #335 and
  gcrex-2diucls.
