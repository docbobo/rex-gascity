# 0050. The listener document carries clients and program status

- Status: Proposed
- Date: 2026-12-13

## Context

ADR-0044 makes `is-running`, `is-attached` and `get-last-activity` read-only
observations that may answer from `D/listener/state.json`, and
`docs/listener-state.md` is that file's contract. The v1 document carries the
session structure and a running block's process snapshot, which removed the
`session.view` and `block.method process` launches for those ops.

Two facts were still missing, so both read-only ops that need them paid a live
Rex CLI call per row:

- `is-attached` calls `session.list_clients`, because `session.view` has no
  `clients` field (`docs/REX-CONTRACT.md:65-67`).
- `get-last-activity` calls `block.method program_status`, with `block.format`
  as the fallback when no record is present (`provider/internal/provider/activity.go`).

Measured on 2026-12-13, pack 2026.12.03, repo `a98f3ac`, reference city with 7
open sessions, linux/arm64, listener on: 7 `ListClients` calls (165 ms) and 6
`program_status` calls (179 ms) in a ~0.8 s `gc session list`. Each call is one
Rex process. The listener already holds a long-lived connection and receives
`program_status_changed` and `program_status_removed`, so this is a publication
gap, not a reason for a live read.

## Decision

Bump the per-city document to `rex.listener.state.v2` and publish the two
missing facts:

- `sessions.<session_id>.clients` is `null` (unknown: the read failed or has not
  run), `[]` (a successful read found no client), or an array of
  `{client_id, kind}`. `kind` is Rex's raw client kind, so the provider's
  app/peer/cli/unknown classification and its fail-open answer do not change.
- `blocks.<block_id>.program_status` is `null` (unknown) or
  `{read_at, records: [{id, state, kind, updated_at}]}`. `records: []` is a
  successful read that found no record. The document publishes the projected
  records, not a reduced verdict; reduction stays in Go.

The Lua listener seeds both facts, re-reads clients on `session_view_changed`
and once per existing 1-2 s tick, and re-reads one block's program status on
`program_status_changed` and on `program_status_removed`. A removal is a hint,
not proof of an empty status: Rex events carry no ordering guarantee, so a
change that follows a removal inside the drain window must resolve against Rex.
A removal whose block now reports nothing publishes `records: []` because the
read found nothing. Program status is never polled per tick. A failed read
publishes `null`, never an empty value.

The provider's observation memo carries both facts. `IsAttached` answers from a
non-null client list and promotes the memo on a null one, so a document client
list is never mixed with a live view. `GetLastActivity` reduces a present record
list with the existing `reduceProgramStatus` and `statusActivity` rule. Every
null, missing, stale, wrong-build or rejected document keeps today's live reads,
and every mutating path keeps its live source: `KillObject`'s attachment check,
the draft gate, `Start`'s `isRunningLive`, inventory and `Provider.ProgramStatus`
are unchanged.

The v2 reader rejects v1, an unknown key anywhere, a missing required key, a
torn document, a nil map, a zero timestamp and a `null` records list whole. The
document is a cache, not a persisted record (ADR-0043 R10), so v1 is rejected
and republished by the current listener: there is no dual reader and no
`gc doctor` migration. The PR body carries the `Breaking:` line naming the
rejection and the republish.

## Consequences

- A fresh v2 document gives `is-attached` `{views: 0, listClients: 0}` and
  `get-last-activity` `{views: 0, programStatus: 0}`; stale, missing, v1 and
  wrong-build documents keep today's live counts
  (`TestObservationV2DocumentRows`).
- The document remains the one publication surface with one build-id and one
  freshness rule. No provider cache or second timestamp is added.
- Clients cost one `session.list_clients` per tick in the listener, which is one
  long-lived-process read every 1-2 s instead of one Rex process per session row
  in every `gc session list`.
- A listener that predates the change keeps publishing v1, which a v2 reader
  rejects and falls back live. Nothing converts the file; the listener
  republishes under its own build id.
- The `program_status` record list is a fact with its own `updated_at`, so the
  1500 ms settle rule stays scoped to the never-answer-dead liveness reading and
  no new settle rule is added.

## Alternatives rejected

- **Keep live reads only, or poll faster.** The listener already receives the
  program-status events and holds the connection; a faster poll adds Rex
  processes without removing the publication gap.
- **Publish `records: []` on a removal without a Rex call.** Rex events are
  hints and carry no ordering guarantee, so a `program_status_changed` that
  follows a `program_status_removed` before the 50 ms drain would be hidden by
  the empty array, and `get-last-activity` would use its format fallback until
  the next status event for that block. One read on a rare event is cheaper
  than a wrong answer.
- **A provider short-TTL cache in the state dir.** It adds a second freshness
  rule and a second writer beside the listener, and a reader would have to
  reconcile two clocks.
- **Subscribe to undocumented client events.** The Rex contract does not
  document client events; relying on one would make the document depend on an
  internal detail. The existing tick is the documented cadence.
- **Extend v1 with optional fields.** Every layer rejects unknown keys; an
  optional extension would make a v1 reader accept a partial v2 document or a
  v2 reader accept the old shape, which is exactly the drift the strict walk
  exists to catch.
- **A format fingerprint in the document.** The fingerprint fallback is
  `block.format`'s stored sample in the activity store, not a property of the
  program-status record; a second fingerprint in the document would be a second
  answer to the same question.
- **Reduce program status in Lua.** The reduction is Go policy
  (`reduceProgramStatus`) shared with inventory, readiness and delivery. A Lua
  copy would be a second rule that could disagree with the live one.
- **A separate `clients_read_at`.** The session entry's `read_at` and the
  document freshness bound already gate the whole entry; a second timestamp is a
  second freshness rule for one field.
- **A `gc doctor` migration of v1.** The document is a cache, not persisted
  operator state (ADR-0043 R10). There is nothing to convert: the current
  listener republishes it, and a missing or rejected document reads live. A
  migration would give a cache record-like treatment and imply an operator step
  that does not exist.
