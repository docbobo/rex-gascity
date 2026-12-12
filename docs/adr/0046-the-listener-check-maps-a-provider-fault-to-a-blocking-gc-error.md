# 0046. The listener check maps a provider fault to a blocking gc error

- Status: Accepted
- Date: 2026-12-12

## Context

`pack/doctor/rex-listener/run.sh` is the pack check `rex-gascity-runtime:rex-listener`.
It resolves the provider and runs `gc-runtime-rex listener --doctor
[--dry-run|--fix]` (`provider/internal/provider/listener_doctor.go`). The
provider classifies every city `running`/`stopped`/`wedged`/`wrong-build` and
keeps its own exit contract, documented in `docs/rex-provider.md`: `0` healthy,
`1` a wedge or a build mismatch, `2` the state base or a city cannot be read.
Resolution is not part of the provider's contract: `run.sh` resolves the
provider before it runs it, and when that fails it reports the cause and exits
`2` itself, so the provider never runs and cannot return that code.

gc reads a pack check's exit code as its pack protocol instead: `0` OK, `1` an
advisory warning, `2` an error, and only an error fails the run
(`internal/doctor/pack_checks.go` maps the code, `internal/doctor/doctor.go`
tallies it, and `cmd/gc/cmd_doctor.go` returns non-zero only when a blocking
check failed). run.sh `exec`'d the provider, so the provider's `1` arrived at gc
as a warning: a wedged listener left `gc doctor --check
rex-gascity-runtime:rex-listener` at exit `0`. Issue #359's acceptance criteria,
and the wedge requirement AC-7, need a non-zero `gc doctor` exit for exactly
that fault.

## Decision

We map the provider's fault (`1`) and its unreadable-state error (`2`) onto gc's
error (`2`) in `pack/doctor/rex-listener/run.sh` and `fix.sh`, and let a pass
(`0`) stay a pass. The provider keeps its own 0/1/2 contract; the pack script is
the adapter between the two.

The provider's first stdout line is still gc's message, so the report still says
what the provider said; only the blocking classification changes.

## Consequences

`gc doctor --check rex-gascity-runtime:rex-listener` now exits non-zero whenever
any city is `wedged`, `wrong-build` or unreadable, and `0` only when every city
is `running` or `stopped`. The check has no advisory outcome: it is a fault
check, so it never uses gc's warning code, and a caller who wants the provider's
warning/error distinction runs the provider command directly.

`gc doctor --fix` now reaches `fix.sh` for a wedge. It already did for the
warning — gc fixes any non-OK, fixable result — and `fix.sh` removes sidecars
only where no live listener and no fresh document exist, so a wedged or
wrong-build city (which has a live listener) loses nothing.

## Alternatives rejected

- **Leave run.sh a pass-through and document that the provider's `1` is gc's
  warning.** The acceptance criteria require a non-zero `gc doctor` exit for a
  wedge, and a warning exits `0`; documenting it does not meet them. Proposing
  this again re-opens #359.
- **Make the provider exit `2` for a wedge.** The provider's 0/1/2 contract is
  fixed, and its warning-vs-error split is meaningful to a caller who runs the
  provider directly. The mapping belongs at the gc boundary, not in the
  classifier.
- **A pack manifest flag that makes exit `1` blocking.** `doctor.toml` has no
  severity field — `internal/config/doctor_discovery.go` parses only
  `description`, `run`, `fix` and `warmup` — and gc's mapping is fixed in
  `internal/doctor/pack_checks.go`. Changing gc is out of this pack's scope.
- **Map the provider's `1` to gc's `1` and let a caller read `gc doctor
  --json`.** The exit code is the contract the acceptance criteria name, and a
  runbook operator following `gc doctor --check` does not parse JSON.
