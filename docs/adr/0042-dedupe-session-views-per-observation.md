# 0042. dedupe session views per observation

- Status: Accepted
- Date: 2026-12-07

## Context

`gc session list` asks the provider three read-only observations per active row
(`is-running`, `is-attached`, `get-last-activity`), and each observation is its
own provider process
(`provider/cmd/gc-runtime-rex/main.go:1-6`). Every Rex read is a separate `rex`
process (`provider/internal/rex/cli/cli.go:48`), so a repeated `SessionView`
inside one observation is a full process spawn plus IPC round trip.

Three reads were redundant at `d2bd174`:

- `IsAttached` (`provider/internal/provider/attach.go:23`) resolved fresh, which
  read the view in `Binder.revalidate`
  (`provider/internal/provider/binding.go:323`), and then `attached` read the
  same session's view again to find the live block location
  (`provider/internal/provider/attach.go:60`).
- A stale stored binding sends `revalidate` into the label scan
  (`Binder.findLive`, `provider/internal/provider/binding.go:606`), which read
  the view of the same session id a second time in that observation.
- `IsRunning` (`provider/internal/provider/provider.go:597`) and
  `GetLastActivity` (`provider/internal/provider/activity.go:62`) resolve
  through the same path, so they paid the rescan duplicate too.

## Decision

We read one `SessionView` per addressed session id per read-only observation,
through an observation-scoped reader.

- `provider/internal/provider/opviews.go` defines `viewReader` and `opViews`, a
  memo of `map[rex.SessionID]viewAnswer` that replays the first answer —
  view or error — for the life of the op.
- `Binder.Resolve` keeps its signature and answers with the raw client;
  `Binder.ResolveObserved(ctx, req, vr viewReader)` threads the reader through
  `resolveLive`, `resolveFresh`, `revalidate` and `findLive`.
- `IsAttached`, `IsRunning` and `GetLastActivity` construct the memo and pass
  it to the resolve. `attached` takes the reader, so `IsAttached` answers the
  attachment decision from the view its resolve already read.
- Mutating paths pass `p.client`, never a memo: `KillObject`
  (`provider/internal/provider/observe.go:486`) and both reads of
  `guardComposerDraft` (`provider/internal/provider/pane_delivery.go:615`,
  `:635`) stay fresh, which is what ADR-0039's settle-window re-read depends
  on.

`SessionView` carries no liveness and no program status, so the second read on
`is-running` (`BlockProcess`) and on `get-last-activity`
(`BlockProgramStatus`) stays. `readPaneLife`
(`provider/internal/provider/panelive.go:43`) and `programStatusSnapshot`
(`provider/internal/provider/programstatus.go:121`) remain the single
classification seams.

## Consequences

- `is-attached` drops from 3 `rex` calls to 2 (one `SessionView`, one
  `ListClients`); a stale-record rescan drops from 3 to 2 for `is-running` and
  `get-last-activity`, and from 4 to 3 for `is-attached`.
- `is-running` and `get-last-activity` stay at 2 calls on the common path: one
  view plus the one read that is the only source for that answer.
- Every answer is unchanged. The memo dies with the op process, so no record,
  label or persisted shape changes and no migration is needed.
- A caller that needs a fresh view must pass `p.client`; a caller that passes a
  memo gets its own observation's snapshot. `TestMutatingPathsReadFreshViews`
  and `TestKillObjectKeepsAReplacementThatLandsBeforeTheClose`
  (`provider/internal/provider/review_round_internal_test.go:164`) guard the
  boundary.

## Alternatives rejected

- **A only — collapse the second `SessionView` in `IsAttached`.** It removes the
  one duplicate but leaves the stale-record rescan reading the same session
  twice, so REQ-007 ("at most one `SessionView` per addressed session id per
  observation") would not hold and `is-running`/`get-last-activity` would gain
  nothing.
- **C — a short-TTL read-only view cache.** The provider is one process per op,
  so a TTL cache cannot serve a second observation; a per-observation memo
  already covers the only window it could help. It would add a second lifetime
  and a staleness question to reason about, and buy nothing measurable.
- **Drop `revalidate` to save the view call.** `revalidate` is the label and
  block check that performs the stale-active downgrade REQ-010 requires. Removing
  it would make a stale binding answer running.
- **A persistent `rex` client instead of a per-call spawn.** That removes the
  amplification at its root, but it is a transport change outside this issue's
  scope (REQ-014) and belongs in its own proposal.
- **Cache assembled list rows.** gc renders them; the provider owns no list
  cache, and caching rows would change what gc sees rather than how often Rex is
  read.
