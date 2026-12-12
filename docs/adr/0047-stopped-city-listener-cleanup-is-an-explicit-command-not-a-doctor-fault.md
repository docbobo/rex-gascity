# 0047. Stopped-city listener cleanup is an explicit command, not a doctor fault

- Status: Proposed
- Date: 2026-12-12

## Context

The `rex-gascity-runtime:rex-listener` doctor row classifies every city as
`running`, `stopped`, `wedged` or `wrong-build`
(`provider/internal/provider/listener_doctor.go`). A `stopped` city exits 0: the
listener was never needed, exited after idle, or left sidecar debris. The
`--fix` path drops `listener.pid`, `heartbeat` and `listener.log` only where no
live listener and no fresh document exist, so a stopped city's debris is exactly
what a cleanup targets.

gc runs a pack check first and dispatches its fix script only when the check
returns non-OK (`gascity internal/doctor/doctor.go:121`). A stopped city is OK
and exits 0, so `gc doctor --fix` never reaches the removal. An operator who
follows the runbook's `gc doctor --fix` leaves the heartbeat in place, and the
dry-run output named that unreachable command.

## Decision

We keep the stopped-city exit contract and expose the cleanup as an explicit
command: `sh pack/doctor/rex-listener/cleanup.sh`, which runs
`gc-runtime-rex listener --doctor --fix` directly. The dry-run output names that
command, and the runbook (`docs/listener.md`) points to it. The hint has two
forms: when the pack root is known from `GC_REX_PACK_DIR` or `GC_PACK_DIR`, it
names `sh '<pack>/doctor/rex-listener/cleanup.sh'`; with neither variable set it
names the running provider's own path,
`'<provider>' listener --doctor --fix`. Each path is one quoted shell word, so
a path with spaces or quotes still runs. Neither form is the gated
`gc doctor --fix`.

## Consequences

An operator removes a stopped city's sidecars with a command that does not
depend on gc's failure gate. `gc doctor --fix` still fixes a `wedged` or
`wrong-build` city (both non-OK), so the gate keeps working where it can. The
pack now carries a third script beside `run.sh` and `fix.sh`; all three resolve
the provider through `provider.sh`, so the command-to-path rule stays in one
place.

## Alternatives rejected

- **Make the check exit non-OK for a stopped city with removable debris.** That
  reports a fault where the provider's contract says `stopped` is healthy and
  exits 0, so `gc doctor` would warn on a city that needs nothing and every
  `gc doctor` run on a quiet city would look unhealthy.
- **Have the check remove the debris itself (a write on the read-only path).**
  The check is read-only by contract; a `gc doctor` without `--fix` must never
  change state.
- **Keep pointing the dry-run hint and the runbook at `gc doctor --fix` and
  document the gate.** The command would still not remove the debris, which is
  the defect.
