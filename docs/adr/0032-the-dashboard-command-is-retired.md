# 0032. The dashboard command is retired

- Status: Accepted
- Date: 2026-11-29

## Context

`gc <binding> dashboard` drew a rig's workstreams and the bead graph under each
one. It was `pack/commands/dashboard/{run.sh,dashboard.py,help.md}`: a
1337-line Python program that read the bead graph with one `bd export` and
needed `python3` on `PATH`.

Commit `8db918f` ("Some cleanup") deleted `pack/commands/dashboard/**`. The
references to it did not go with it. `pack/tests/check-dashboard.sh` (864
lines) ran the deleted `run.sh` and `dashboard.py`, so `make verify` failed
outright. `pack/README.md`, `docs/rex-runtime-pack.md` and ADR-0008 still
described the command.

## Decision

We retire the dashboard command. The pack ships no `dashboard` binding, its
check is removed, and no document describes it.

- `pack/tests/check-dashboard.sh` is deleted; `pack/tests/verify.sh` no longer
  runs it.
- `pack/README.md` and `docs/rex-runtime-pack.md` no longer name
  `commands/dashboard/` or its flags and exit table.
- ADR-0008 is superseded: the `--json`/`--scope` asymmetry it recorded no
  longer exists, because the JSON model no longer exists.

No migration is needed. The command read city state but never wrote any, so no
city record names it and no `gc doctor` check converts one.

## Consequences

- A rig owner who wants the workstream view must read the bead graph directly
  (`bd export`, `gc convoy show`) instead of `gc rex dashboard`.
- The pack drops its only consumer of `bd`, and the retired `dashboard` command
  was the pack's only reason to depend on Python for that view. The pack still
  ships `status-dashboard`: its launcher runs
  `exec python3 "$dir/status_dashboard.py"` and exits 127 when `python3` is
  missing, so `python3` remains a requirement for that command.
- The docs no longer promise a command that a reader cannot run.

## Alternatives rejected

- Restore `pack/commands/dashboard/**` from the commit before `8db918f`. It is
  a large Python program with its own `bd` and `python3` requirements; it was
  removed deliberately and no caller has asked for it back.
- Keep the docs and mark the command historical. A page that documents a
  command the pack does not ship is worse than no page: the reader has no way
  to tell it is dead.
