# 0043. Batch an observation's first Rex reads in one `rex do` script

- Status: Proposed
- Date: 2026-12-07

## Context

Every Rex read is one `rex` process (`provider/internal/rex/cli/cli.go` `run`),
and process spawn is the dominant cost of a read. `is-attached` made two on its
common path: the fresh resolve's `session.view` and `attached`'s
`session.list_clients`. `rex do -e CODE --args JSON --json` runs several
`rex.call`s in one process (docs/REX-CONTRACT.md §8.1), but inside a script Rex
reports a failed call only as an untyped string and returns an empty array as
`{}` (observed); it also drops `null` members in a synthetic `rex.json` round
trip, though whether live reply fields carry `null` is `unverified`. Rex and Gas
City cannot change for this work. Triage of
docbobo/rex-gascity#348 by the maintainer (2026-12-07) scoped slice 1 to the
transport primitive and the `is-attached` bundle, preferred a narrow capability
over growing `rex.Client`, and left the error mapping open.

ADR-0042 bounds the observation memo to one op process. This ADR extends that
memo; it does not supersede ADR-0042.

## Decision

Decision (2026-12-07):

- We add an optional `rex.BatchReader` with a closed, typed set of read-only
  reads (`rex.ReadSessionView`, `rex.ReadClients`). `rex.Client` does not grow.
- `cli.Client` runs a batch as one `rex do` with one fixed script constant,
  `rex.BatchScript`. Identifiers travel only in `--args` JSON.
- We classify nothing inside a batch. A per-read failure, a malformed entry or
  an undecodable `ok` is an opaque `rex.ErrBatchRead`; only successes are
  seeded into the observation reader, and every unseeded key falls through to
  today's single call, whose exit code classifies the error as before.
- A batched client list is seeded only with its paired view, so a failed view
  keeps today's read order (view, then client list).
- The prefetch runs inside the fresh resolve, after its one store lookup, for
  the first trusted candidate (one trust predicate shared with `revalidate`).
  `IsAttached` enables it; mutating paths (`kill-object`, the composer-draft
  gate) pass the raw client, which has no prefetch capability, so they never
  see a seeded value.
- A batched reply decodes `{}` as an empty slice only at slice-typed positions;
  `rex api call` output stays strict.
- Test wrappers that embed `*faketest.Fake` and override `SessionView` or
  `ListClients` must define their own `ReadBatch` (or use
  `faketest.WithoutBatch`): Go has no virtual dispatch, so the inherited
  `Fake.ReadBatch` would bypass the override.

## Consequences

- `is-attached` costs one `rex` process on its common path instead of two. A
  stale candidate whose batched view still succeeds costs no more than before.
  A candidate whose session is gone seeds nothing (its batched view fails), so
  `revalidate` reads the view again as a single call: that one case costs one
  more process than the non-batched path. So does any other failed batch or
  per-read view failure. Both are error paths.
- Error classes and answers are unchanged by construction: the batch can only
  add answers that a single read would have produced.
- A later slice adds a kind (`ReadProcess`, `ReadProgramStatus`) and a memo key;
  the interface and the prefetch shape stay.
- The fakes must move with the wire textually, not behaviorally: the fake
  binary accepts only `rex.BatchScript`, and
  `TestBatchScriptHasNoPolicyOrIdentifiers` pins that script's required calls
  and its ban on identifiers. A caller that sends any other script fails the
  fake-backed suites loudly. Neither guard executes the Lua, and client and
  fake read the same constant, so editing `rex.BatchScript` in a way that keeps
  those pins satisfied (for example stopping after a failed call) is not
  detected: such an edit needs the fake's `doCmd` dispatch reviewed against the
  new script.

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
