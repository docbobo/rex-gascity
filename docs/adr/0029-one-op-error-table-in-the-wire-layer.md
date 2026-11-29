# 0029. One op error table in the wire layer

- Status: Accepted
- Date: 2026-11-29

## Context

The RPP wire result of a failed op is a process exit code plus the bytes on
stdout and stderr. `cmd/gc-runtime-rex` used to build it in three places: its
handlers `opStart`, `opPeek` and `opServerStop` constructed coded `*exitError`
values, and `handlerExitCode` separately special-cased
`*provider.InputOutcomeError` (exit 80). The provider's sentinel doc comments
named the same wire codes again, so one mapping was written down twice and the
two copies could drift.

The codes themselves are herdr-core's contract: `start` answers 73 for a
`fresh_only` collision, 75 for an unavailable Rex, and 1 for
`provider.ErrAlreadyRunning` with `session "<name>" already running`; any other
`start` error matches no row and answers the default 1 with
`gc-runtime-rex: start: <err>`. `peek` answers 66 with
`no screen for '<name>'`; `server-stop` answers 2 with the unknown-op refusal
when the city holds no ownership record; the four driving input ops answer 80
when the provider reports a typed input outcome. Every other op failure is exit
1 with `gc-runtime-rex: <op>: <err>`.

## Decision

We keep one per-op table and one renderer in
`cmd/gc-runtime-rex/opwire.go`. `opErrors` is keyed by op name and each row
declares the error identity it matches (probe identity plus `errors.Is` or
`errors.As`), its exit code, and a small emitter for the bytes. A nil entry
states that the op answers only the default row. `renderOpError` walks the op's
rows, applies the first match, and otherwise writes the default row.

Handlers return the provider or rex error unchanged; they never construct a
coded error. Input ops still get their typed outcome from `inputPolicies` and
`classifyInput` in `internal/provider`, and the exit-80 emitter renders the
outcome word the provider chose.

`TestOpErrorMatrix` pins the table: it requires an entry for every op in `ops`,
an expectation for every declared probe, and asserts code, stdout bytes and the
full stderr line for every op × row pair plus every op's default. A red row is
a filled-in table and one renderer.

## Consequences

Adding an op forces a table decision: registering it in `ops` without an
`opErrors` entry fails `TestOpErrorMatrix` with
`op %q has no error-mapping decision`. Changing a code or a message means
editing the row and its expectation in the matrix, so the wire contract cannot
change silently. The provider stays wire-agnostic: its sentinels and
`InputOutcomeError` say what happened, and callers classify with
`errors.Is`/`errors.As`; nothing in `internal/provider` names an exit code.
The trace line still records the code `renderOpError` returned.

The table is the only place a code is assigned, but it is not a general error
formatter: an op whose failure needs a distinct message adds an emitter, not a
branch in its handler.

## Alternatives rejected

- Scattered handler checks (the old shape): each handler builds its own coded
  error, so the op's wire result lives next to logic that is not about the wire,
  and `TestOpErrorMatrix` cannot state "every op has a decision" without
  reaching into handlers.
- Codes on provider sentinel types (`Code() int` on `ErrFreshCollision`, and so
  on): it puts the RPP wire contract in `internal/provider`, which the fake and
  the tests import, and it forces a new field on every sentinel an op maps.
  Sentinels describe provider state; the code is the client's answer to it.
- Rows embedded in `opSpec` (code fields on the dispatch table): the table is
  also the registration source, so computing the matrix's sorted op set from
  one structure couples op registration and wire policy; a registration edit
  then silently edits the wire contract in the same literal, and the
  "no decision" guard cannot distinguish them.
