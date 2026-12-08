# 0043. Batch an observation's first Rex reads in one `rex do` script

- Status: Proposed
- Date: 2026-12-07

## Context

Every Rex read is one `rex` process (`provider/internal/rex/cli/cli.go` `run`),
and process spawn is the dominant cost of a read. `is-attached` made two on its
common path: the fresh resolve's `session.view` and `attached`'s
`session.list_clients`. `is-running` also made two: the resolve's
`session.view` and its liveness read, `block.process`. `get-last-activity` made
two more: the view and `block.program_status`, its preferred source. `rex do -e
CODE --args JSON --json` runs several `rex.call`s in one process
(docs/REX-CONTRACT.md §8.1), but inside a script Rex reports a failed call only
as an untyped string and returns an empty array as `{}` (observed); it also
drops `null` members in a synthetic `rex.json` round trip, though whether live
reply fields carry `null` is `unverified`. Rex and Gas City cannot change for
this work. Triage of docbobo/rex-gascity#348 by the maintainer (2026-12-07)
scoped slice 1 to the transport primitive and the `is-attached` bundle, and
slices 2–3 to `is-running` and `get-last-activity`; it preferred a narrow
capability over growing `rex.Client`, and left the error mapping open.

ADR-0042 bounds the observation memo to one op process. This ADR extends that
memo; it does not supersede ADR-0042.

## Decision

Decision (2026-12-07):

- We add an optional `rex.BatchReader` with a closed, typed set of read-only
  reads (`rex.ReadSessionView`, `rex.ReadClients`, `rex.ReadBlockProcess`,
  `rex.ReadProgramStatus`). `rex.Client` does not grow.
- `cli.Client` runs a batch as one `rex do` with one fixed script constant,
  `rex.BatchScript`. Identifiers travel only in `--args` JSON.
- We classify nothing inside a batch. A per-read failure, a malformed entry or
  an undecodable `ok` is an opaque `rex.ErrBatchRead`; only successes are
  seeded into the observation reader, and every unseeded key falls through to
  today's single call, whose exit code classifies the error as before.
- The batch's first read is always the candidate's session view, and its second
  read is whatever that op needs next for itself: the client list for
  `is-attached`, that pane's block process for `is-running`, that pane's program
  status for `get-last-activity`.
- A batched second answer is seeded only with its paired view, so a failed view
  keeps today's read order (view, then the second read). It is keyed by pane,
  not only by session, so one pane's answer never answers another's.
- A batched pane answer is the op's first answer for that pane: `is-running`'s
  `liveOnly` and `get-last-activity`'s preferred source replay it from the same
  observation reader, so the check that consumes it costs no extra call.
- The prefetch runs inside the fresh resolve, after its one store lookup, for
  the first trusted candidate (one trust predicate shared with `revalidate`),
  and inside the live resolve for its first stored candidate. `IsAttached`,
  `IsRunning` and `GetLastActivity` enable it; mutating paths (`kill-object`,
  the composer-draft gate) pass the raw client, which has no prefetch
  capability, so they never see a seeded value.
- A batched reply decodes `{}` as an empty slice only at slice-typed positions;
  `rex api call` output stays strict.
- Test wrappers that embed `*faketest.Fake` and override `SessionView` or
  `ListClients` must define their own `ReadBatch` (or use
  `faketest.WithoutBatch`): Go has no virtual dispatch, so the inherited
  `Fake.ReadBatch` would bypass the override.

## Consequences

- `is-attached`, `is-running` and `get-last-activity` cost one `rex` process on
  their common paths instead of two. A stale candidate costs no more than
  before; a failed batch or per-read failure costs at most one extra process,
  on an error path.
- Measured (this host, `provider/internal/rex/cli/bench_test.go`,
  `BenchmarkSessionViewThenBlockProcess` against
  `BenchmarkReadBatchViewProcess`, 60 iterations, two counts): the batch wins
  where the spawn dominates (1w-5p: 3.9–4.2 ms → 2.0 ms) and roughly breaks even
  at 4w-25p (4.1 ms → 2.6 ms), but loses at 10w-50p (4.4–4.6 ms → 5.2–5.4 ms,
  0.70 MB → 2.9 MB per op). The loss is the `{}`→`[]` rewrite: it decodes the
  whole view into `any` and re-encodes it (`emptyObjectsAsArrays`), so its cost
  grows with the view while the spawn it saves is constant. Follow-up, not part
  of slices 2–3: rewrite only when a slice position actually holds `{}`, or
  decode through slice-tolerant types.
- Error classes and answers are unchanged by construction: the batch can only
  add answers that a single read would have produced.
- The closed read set and the prefetch shape did not change when the two panes
  reads were added, as this ADR predicted; a later slice adds a key, not a
  mechanism.
- The fakes must move with the wire: the fake binary accepts only
  `rex.BatchScript`, so a script change fails the fake-backed suites loudly.

## Alternatives rejected

- Composite methods on `rex.Client` (`SessionViewAndClients`, …): every
  implementation and fake grows, and the view read sits deep in `revalidate`,
  so the binder would have to be restructured for a transport optimization.
- Running the resolve and classification in Lua: duplicates attachment and
  liveness policy in a second language, which #348 forbids, and needs the
  binding store inside the script.
- Parsing `code=` tokens out of Rex's per-call error strings: brittle, and
  structured errors would need a Rex change, which is out of scope.
- Seeding per-read errors into the memo: the error class would come from a
  string, not from `run`'s exit-code mapping, and could differ from today's.
- A generic method-string batch API (`ReadBatch([]struct{Method string; …})`):
  any caller could batch a mutating method; the closed kind set prevents that.
- Encoding `[]` correctly on the Lua side: impossible, `rex.json` cannot tell
  `[]` from `{}`.
- A second binding-store lookup to choose the candidate before the resolve:
  adds a store scan to the path being optimized and can batch a different
  record from the one the resolve revalidates.
- Batching the pane reads of `idle` or `program-status`, or several panes in one
  invocation: those ops read one pane, they have no second first-read to pair,
  and a cross-pane batch would make one pane's failure decide another's answer.
- Keying a batched pane answer by session alone: two panes of one window would
  then share the first pane's process or status answer.
