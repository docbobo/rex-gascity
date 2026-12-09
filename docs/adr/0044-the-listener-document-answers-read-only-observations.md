# 0044. The listener document answers read-only observations, and only a running reading is reused

- Status: Accepted
- Date: 2026-12-08

## Context

ADR-0043 defines a per-city listener that publishes Rex state to
`D/listener/state.json`, and `docs/listener-state.md` is that file's contract.
Decision R6 there says only read ops consult it; R7 says nothing that gates a
lifecycle decision treats its `revision` or `read_at` as proof.

That leaves the provider side open: which observations count as reads, and what
may they answer? gc polls three of them while a city runs — `is-running`,
`is-attached` and `get-last-activity` (`docs/rex-provider.md:279`) — and each one
today launches `rex` for `session.view` and, for liveness, `block.method
process`.

`is-running` has no third answer on the wire (`docs/rex-provider.md:908`), so a
launch is the only way it can say "alive", and gc acts on that answer: a stale
"not running" is a contract-drift restart, a progress-stall recycle, or a
drain-ack escalation that kills a live pane.

## Decision

A read-only observation (`is-running`, `is-attached`, `get-last-activity`)
constructs its memo through `Provider.readObservationViews`
(`provider/internal/provider/listenerviews.go`). With an accepted document the
memo answers structure from the snapshot (`listenerSnapshot.view`,
`provider/internal/provider/listenerviews.go`) and answers a pane's liveness
from the document **only when the document last saw the program running**
(`listenerSnapshot.runningLife`). A missing block, a `last_exit`, or an empty
process snapshot answers nothing, so the read falls through to the live
`block.method process`.

Mutating paths keep live reads. `Start`'s already-running pre-check asks the
same question through `Provider.isRunningLive`
(`provider/internal/provider/provider.go`), which builds a live memo, so a
document can never suppress a launch or a kill.

## Consequences

- The three polling ops cost no `session.view` and no process launch while a
  document is fresh, which is the read the listener exists to remove.
- A stale dead reading costs one live read; the cache never makes an op answer
  "dead" from the document.
- The seam is one interface method, `paneLifeSource.cachedRunningLife`
  (`provider/internal/provider/listenerviews.go`), implemented only by the
  snapshot-bearing memo. A caller that passes the raw client cannot route a
  liveness question through it by accident, and
  `TestMutatingOpsNeverReadTheListenerFile` pins that with a malformed document.
- A new read op must choose its memo deliberately: `readObservationViews` to
  read the file, `newOpViews(p.client)` to stay live.
- A snapshot miss in a resolve is answered live from the same memo
  (`opViews.promote`, `provider/internal/provider/opviews.go`): the document and
  every answer it cached are dropped, so the view read that follows the resolve
  in that observation (`IsAttached`, `provider/internal/provider/attach.go`) is
  live too. A document can predate a pane (ADR-0043 R7), so replaying its miss
  answered `not found` for a pane the live app owned. A resolve that retries on
  a fresh memo instead leaves the caller's memo on a miss the document made.
  `TestIsAttachedReadsTheLiveViewWhenTheSnapshotPredatesThePane` pins it.
- A pass over the document writes no record: it neither drops a stale binding
  nor saves an adopted pane. The document can predate a restart, so the pane it
  lists under the record's labels is the retired one; only the live pass settles
  and saves an adoption.

## Alternatives rejected

- **Answer "not running" from a dead or absent cached reading too.** It saves
  the one launch, but it makes a stale document authoritative about death. gc
  turns that answer into a restart or a kill, and the contract's direction is
  the opposite: a cache may say "alive" for a bounded time, never "dead".
- **Let mutating paths read the document.** `Start` asks `is-running` before it
  launches; a stale "not running" there starts a second process into a name that
  already has one. R6 already excludes it, and the same argument applies to any
  future mutating caller.
- **Give each op its own freshness bound.** The document already has one bound
  (`R3`, `GC_REX_LISTENER_MAX_AGE`). A second bound per op is a second rule
  whose interaction with the first nobody would remember.
- **Save the adoption the document's scan finds.** The document can predate a
  restart, so the pane it lists under the record's tab and pane label is the
  retired one. Saving it over the committed record clears the replacement's
  `CreatedAt` and marks it adopted, and a later live scan back to the
  replacement preserves that loss (`is-running` then reports a changed object
  for a pane that never changed).
- **Answer structure only, never liveness.** `is-running` would keep paying a
  `block.method process` launch per probe, which is the poll the listener was
  added to remove; the document already carries the process snapshot the answer
  comes from.
