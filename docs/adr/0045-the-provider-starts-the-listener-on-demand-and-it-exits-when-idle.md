# 0045. The provider starts the listener on demand and it exits when idle

- Status: Accepted
- Date: 2026-12-09

## Context

ADR-0043 put one listener per city in front of the expensive `rex` reads, and
ADR-0044 let a fresh, build-matching `D/listener/state.json` answer
`is-running`, `is-attached` and `get-last-activity`. The document is only worth
reading if something writes it. Until this change nothing did: every city read
live, and the document's freshness bound only ever read as "no listener".

The constraints on the writer are unusual. The provider is a short-lived
process: gc runs `gc-runtime-rex` once per operation, so there is no daemon and
no place to own a child process. A city is read in bursts (a `gc` command
issues several ops back to back) and then may go unused for hours or days. The
listener script already knows how to stop itself: it exits when
`D/listener/heartbeat` is older than `GC_REX_LISTENER_STALE_AFTER`
(`pack/listener/listener.lua`, `docs/listener.md`).

A city also survives upgrades. A listener started by build A keeps running
after build B is installed, publishing a document whose `build_id` B rejects.
The record of that process is a pid file the next build cannot trust on its
own, because pids are reused.

## Decision

We start the listener from the read-only observation path, on demand, and let it
exit on its own when the city goes quiet.

- After the binding resolves, `GetLastActivity` and `IsAttached`
  (`provider/internal/provider/activity.go`,
  `provider/internal/provider/attach.go`) call
  `Provider.maybeSpawnListener` (`provider/internal/provider/listener_spawn.go`)
  once per observation, and `Provider.readObservationViews`
  (`provider/internal/provider/listenerviews.go`) touches
  `D/listener/heartbeat`.
- The spawn is elected with a non-blocking `flock` on
  `D/listener/spawn.lock`: the winner starts one script, every loser returns
  immediately. No caller ever waits for another caller's spawn.
- The child is `rex do -s session:<id> <script>` in its own session
  (`Setsid`), stdin from `/dev/null`, stdout and stderr appended to
  `D/listener/listener.log`. The winner writes `pid`, `build_id` and the pid's
  `/proc` start ticks to `D/listener/listener.pid` before releasing the lock.
- Before starting, the winner retires a recorded listener of another build. Only
  a pid whose start ticks still match and whose command line names
  `listener.lua` is signalled; anything else is dropped from the record without
  a signal.
- A build with no `version+revision` identity (devel, dirty) never starts a
  listener and never touches the heartbeat. It reads live.
- `GC_REX_LISTENER_SPAWN` (`0`/`false`/`off`) turns the whole path off.
  `GC_REX_LISTENER_STALE_AFTER` (default 600 s, clamped `[60, 86400]`) is the
  idle window handed to the script.
- The spawn is fail-open: an error is one `listener: spawn: ...` warning line,
  never a failed read.
- `gc doctor --check rex-gascity-runtime:rex-listener` reports the process, the
  document and the heartbeat per city; its `--fix` removes sidecars only where
  no live listener and no fresh document exist, never signals a process and
  never removes `state.json`.

## Consequences

A city needs no service management: the first read after a quiet stretch starts
the script, and the script ends itself once the reads stop. The provider holds
no long-lived child, so a crash cannot orphan a supervised process — at worst
it leaves a pid file the next build identity-checks. Two simultaneous reads cost
one lock and no duplicate script.

The provider now writes under `D/listener/` on every read (a heartbeat touch),
so a read-only op is not quite side-effect free; the switch off restores that.
The idle default of 600 s means a listener typically outlives one `gc` command
by many minutes, which is the intent: the next command should find a fresh
document rather than pay a `rex` launch.

A pid file alone is not proof of identity; the doctor and the retirement step
must keep checking start ticks and the command line, and a pid record that fails
that check is dropped, not repaired.

## Alternatives rejected

- **A per-city daemon under a service manager.** gc has no hook that runs once
  per city and outlives ops; the pack would need a supervisor, a restart
  policy and a stop path, and a city that is never read would still hold a
  process.
- **Starting the listener from `start` only.** A city whose sessions were
  started by an older build, or by a `rex` run outside gc, has sessions to read
  and no `start` to hang the spawn on. The read path is the only place every
  observation passes.
- **Restarting the listener from `is-running` when the pid looks dead.** That
  turns a status read into a write and hides the fault the doctor exists to
  report; the read path starts a listener only when the election says none is
  running, and the doctor reports the rest.
- **A blocking lock (wait for the other starter and share its result).** The
  provider is invoked per op by gc, so a read that waits on another op's spawn
  makes latency depend on an unrelated process. The loser returns and answers
  from whatever document exists.
- **Trusting the pid in `listener.pid` and signalling it.** Pids are reused;
  killing a pid that now belongs to someone else is unacceptable. The record is
  evidence to verify (start ticks, command line), not authority.
- **A longer default idle window (hours).** It keeps a listener for a city that
  is genuinely unused, and the document's own freshness bound already decides
  when a document is too old to serve. The idle window answers only "is the
  provider still reading this city".
- **Killing the listener on uninstall or upgrade.** The provider does not own
  the process and cannot prove ownership across builds; the retirement step on
  the next read is the one place a verified old listener is stopped.
