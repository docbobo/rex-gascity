# 0028. The provider keeps only the port entry points

- Status: Accepted
- Date: 2026-11-29

## Context

The runtime talks to the provider through `rppProvider`
(`provider/cmd/gc-runtime-rex/port.go`): one method per op handler. The `ops`
table (`provider/cmd/gc-runtime-rex/main.go:216-227`) already bound `start` to
`StartNew`, `nudge` to `NudgeReport` and `peek` to `PeekLines`, so no
production caller used `Provider.Start`, `Provider.Peek`, `Provider.Nudge` or
`Provider.NudgeImmediate`. Those four exported methods survived only for the
provider's own tests.

`Provider.Start` was the idempotent start: it took the per-name lock, checked
`IsRunning` and returned `ErrAlreadyRunning` for a live pane, then ran the same
post-lock tail (`failIfAgentEnded`, `runSessionSetup`, `deliverStartupNudge`)
that `StartNew` runs. Keeping both meant two copies of the gate and the tail,
and the tests exercised the copy production never called.

## Decision

We keep only the port entry points. `StartNew`, `PeekLines` and `NudgeReport`
are the provider's public start, peek and nudge surface;
`Start`, `Peek`, `Nudge` and `NudgeImmediate` are deleted. The idempotent start
is deleted as a representable state, not deprecated: a second `StartNew` for a
live pane is refused with `ErrAlreadyRunning`, and a caller that must replace a
pane calls `Stop` first. Two qualifiers belong to that refusal:

- `FreshOnly` with any stored record, live or dead, returns
  `ErrFreshCollision` before the liveness check, so callers must handle both
  errors.
- A stale record can hide a live pane from the liveness gate. `StartNew` then
  resolves and adopts that pane instead of returning `ErrAlreadyRunning`, so a
  successful return does not prove the pane was newly created. `TestProviderExposesOnlyPortEntryPoints`
(`provider/internal/provider/entrypoints_test.go`) reflects on the exported
method set, so a deleted method cannot quietly return.

## Consequences

- One start path owns the `IsRunning` gate and the post-lock tail
  (`provider/internal/provider/provider.go`), so the liveness check the port
  exercises is the one the tests exercise.
- `NudgeReport` returns a report and takes a `NudgeMode`; `PeekLines` takes a
  line count. A caller that only wants the old effect discards the report or
  passes zero lines.
- Breaking: `provider.Provider` no longer exports `Start`, `Peek`, `Nudge` or
  `NudgeImmediate`. Out-of-tree Go callers must use the three port methods; no
  compatibility shim is provided. The RPP wire contract is unchanged.
- The `IsRunning` gate is no longer covered by a second, test-only start path.
  `TestStartFocusesOnlyOnCreate`, `TestStartTwiceCreatesNoDuplicatePane` and
  the other converted start tests now drive `StartNew` (REQ-008).

## Alternatives rejected

- **Keep `Start` as a deprecated wrapper around `StartNew`.** It preserves a
  second exported start path with no production caller, keeps the gate and the
  tail duplicated, and the deprecation would outlive any plausible delete date.
  The repo restarts rather than carrying compatibility debt, so there is no
  persisted state or external consumer that needs the name.
- **Keep `Start` as an unexported idempotent test helper.** The idempotent
  behavior is already a property of `StartNew` (`ErrAlreadyRunning`), so the
  helper would test a copy of the gate rather than the gate production runs.
  It also keeps a second start implementation for tests only.
- **Convert the tests while keeping the exported dead methods.** The methods
  stay exported and undocumented-as-live, and the structural contract test
  cannot tell a future caller that the port is the only supported surface.
  Production behavior would be identical, so the only thing kept is the
  ambiguity this change removes.

ADR 0009 covers the RPP `start` op, which stays welded (`provision` and `exec`
stay unimplemented); retiring the Go method does not change that decision.
