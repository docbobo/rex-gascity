# 0043. A per-city listener publishes Rex state to a file

- Status: Accepted
- Date: 2026-12-08

## Context

Every Rex read the provider makes is a separate `rex` process
(`provider/internal/rex/cli/cli.go:48`), and every gc op is its own provider
process (`provider/cmd/gc-runtime-rex/main.go:1-6`). ADR-0042 removed the
duplicate reads inside one op. It could not remove the launch itself: one
`gc session list` still pays one `rex` launch per read, and issue #348 measured
that as the dominant cost. The launch floor on the author's machine is
30–70 ms (`rex --help` 30 ms, `rex api call server.status` 70 ms,
`rex do -e 'return 1'` 50 ms); a file read is a fraction of that.

A city maps to one Rex session (ADR-0013), so one watcher per city sees every
change the provider can read there.

What Rex gives us, verified against a live server on 2026-12-08:

- `rex events --all --json` streams every event. A subscriber is a server-level
  client and does not appear in `session.list_clients`.
- `session_view_changed` carries only `{revision}`. It is a pointer, not a view.
- `terminal.process_changed` carries `generation` and sometimes only
  `{generation}`; other times `foreground` and `ancestors`. The `process`
  snapshot (`block.method process`) has **no** `generation`
  (`child`, `foreground`, `ancestors`, `last_exit`, `home`). An event cannot be
  ordered against a process snapshot, so process state cannot be seeded from
  events.
- A `rex do` script can call any server method (`rex.call`,
  `rex.block.call`), register handlers (`rex.on`), run timers (`rex.after`,
  `rex.every`), write files, and exit (`rex.stop`). It cannot serve a socket.
  `io.read` blocks its event handlers, so one script cannot answer requests on
  stdin and watch events at the same time.
- About 45% of `--all` traffic is `progress_report`, roughly one event per second
  per active session. It carries no structural information.

## Decision

We start one long-lived `rex do` script per city. It owns the watching. The
provider reads a file.

- The script registers `rex.on` handlers for `session_view_changed`,
  `terminal.process_changed` and `terminal.child_exited`. It ignores every other
  event.
- Both kinds of state are **invalidate-and-reread**. An event marks a session or
  block dirty. A 50 ms timer coalesces dirty marks into one re-read
  (`session.view` for structure, `block.call(com.superlogical.terminal,
  process)` for each dirty block). No event payload is ever applied as a delta.
- After each batch the script writes one state file with `os.rename` from a
  temp file, so a reader never sees a torn write. Each entry carries its
  `revision` (structure) or `read_at` (process), and the file carries
  `published_at`.
- The script republishes on a 1–2 s tick even with no events, so
  `published_at` doubles as a liveness proof.
- The provider treats a file older than a bound, or with a different build id,
  as "no listener" and reads live exactly as it does today.
- The provider owns spawning. It takes an exclusive lock or pidfile before it
  starts the script detached (`setsid`, stdio to a log), so two scripts never
  race.
- The script exits when a heartbeat file the provider touches goes stale
  (`rex.every` reads it, then `rex.stop`). A new build id starts a fresh script
  and retires the old one.
- Scope is read ops only. Mutating ops (start, stop, nudge, send-keys,
  kill-object) read live, as ADR-0042 already requires.

## Consequences

- A cached read costs a file read, not a `rex` launch. A one-off measurement:
  `rex api call session.view` took 23.5 ms per call; the same 20-read loop over
  a state file took 3.7 ms per read, almost all of it `cat`'s own launch.
- The cache is only as fresh as the last publish. A provider cannot ask "are you
  caught up"; it can only compare `published_at` with a bound. Anything that
  gates a lifecycle decision (binding validation, incarnation, liveness before
  a kill) must still read live. Mirror-wide staleness is not acceptable.
- A crashed script leaves a valid-looking file. Measured: after `kill -9` the
  file stayed at revision 7 while live moved to 11, and only `published_at`
  gave it away. The republish tick and the age bound are what make a crash safe.
- A listener is a new long-lived process that can wedge. It needs an env
  kill-switch that forces the one-shot path and a `gc doctor` check that reports
  whether a script runs, its build id and the file's age.
- Process names differ by machine. On the author's Nix host `sleep` reports
  `foreground.name = "coreutils"`. Anything that matches by name must use
  `argv0` or `path`; this ADR does not change how the provider matches.
- No persisted record, label or on-disk format that gc or Rex reads changes. The
  state file is a cache the next listener rewrites, so no migration is needed.
- Verified, not assumed (single 50-block session on one machine, one run each):
  - Startup race: 10 windows created during startup, file ended at live revision.
  - Burst: 60 concurrent creates, 126 events, 12 publishes, file matched live.
  - Idle exit: the script left when the heartbeat went stale.
  - Process state: 50 blocks, 0 stale against live after settling; seed read
    cost about 1–2 ms of script CPU per block; first file in 0.334 s from spawn.
- Measured, not assumed (2026-12-11): the `enabled` condition is currently
  **unreachable**, so the benefit is still unverified against the 0.8–1.1 s
  baseline from #348. The delivered driver (`pack/tests/listener-bench.sh`;
  runbook in `docs/listener.md` "Measure it") could not start the listener: the
  shipped spawner passes `-s session:session:<uuid>` because it prefixes
  `binding.SessionID`, which already carries the scheme
  (`provider/internal/provider/listener_spawn.go:348`). `rex do` rejects that
  target as an invalid session ID, so no document is published and every read
  falls back live (docbobo/rex-gascity#388). What could be measured — host
  `gas-city` (aarch64, Linux 7.3.5), scratch build `2026.12.01+4c5dbb7`, one
  city session / 3 windows / 8 blocks, listener disabled
  (`GC_REX_LISTENER_SPAWN=0 GC_REX_LISTENER_MAX_AGE=0`), N=30 — is median
  1658.8 ms, p95 1970.5 ms, max 2088.4 ms. That is above the #348 baseline, but
  it is not evidence for or against the listener. Re-run `--latency` once #388
  is fixed.
- Still unverified: a sustained agent workload, event-to-file wall latency, the
  rate of `process_changed` under real tool use (our 5-minute sample was
  dominated by short-lived blocks), and the enabled half of the Go side
  (reading, locking, spawning, the version check).

## Alternatives rejected

- **Reimplement the Rex wire protocol in Go.** It would remove the launch at its
  root, but it duplicates a protocol the server owns, couples us to its
  versioning, and was ruled out as a direction for this project.
- **Batch several reads into one Lua call per op (#348 / #349).** It still pays
  one `rex` launch per op. Issue #349 did not merge, and a warm listener makes
  batching worthless for reads. Do not ship both against the same read.
- **A Go listener with a Unix socket, plus a `rex events` child and a `rex do`
  request child.** It adds per-request freshness answers, but it needs three
  long-lived processes and two supervised children. A single script is enough
  because a file cannot ask "as of when", and we answer that with an age bound
  and a live fallback. If the file turns out to be too coarse, a socket can be
  added in front of the same cache.
- **Apply event payloads as deltas (snapshot plus delta).** `process_changed`
  payloads are partial, and the process snapshot carries no `generation`, so a
  delta cannot be ordered against it. A delta engine would serve state we cannot
  justify during a gap, which is exactly when the cache is under stress.
- **Serve and watch from one script on stdin.** `io.read` blocks `rex.on`
  handlers; events only fire after stdin closes.
- **Order the snapshot against the stream with a pid beacon.** Not needed:
  inside one script, handlers register before the first read, and revision keys
  order the result. Measured: 10 concurrent creates during startup ended at live.
- **One listener per user or per Rex server.** Each city has its own state
  directory and Rex session. A shared listener would multiplex cities it does
  not own.
- **Cache assembled list rows.** gc renders them; the provider owns no list
  cache, and caching rows would change what gc sees rather than how often Rex is
  read.
