# 0048. Listener process identity is a port

- Status: Accepted
- Date: 2026-12-13

## Context

The provider decides whether the pid in `D/listener/listener.pid` is still the
listener this city started, and acts on that decision, inside
`provider/internal/provider/listener_spawn.go`. The rule is: the pid is alive,
its start ticks match the record, and its command line names `listener.lua`;
only such a pid is signalled, with `SIGTERM`, a bounded wait, then `SIGKILL`.
The doctor's `ProcessAlive` and `Identity` evidence
(`provider/internal/provider/listener_doctor.go`) uses the same helpers.

Those helpers read the host directly: `kill(pid, 0)`, `/proc/<pid>/stat` and
`/proc/<pid>/cmdline`. The only test seam is the whole spawner, which can
observe a spawn spec but cannot answer "is this pid ours?". The identity rule
was therefore tested by recording the test binary's own pid and by forking a
shell script, with a Linux-only skip and real signals. The safety property that
matters — a pid that is not provably the listener is never signalled
(`docs/listener.md`) — had no direct test.

## Decision

We put process identity behind one unexported four-method port, `procIdent`:
`Alive(pid) bool`, `StartTicks(pid) (uint64, bool)`, `Cmdline(pid) (string,
bool)` and `Signal(pid, sig) error`. A `/proc` adapter, `procFS`, keeps today's
exact decisions, including `EPERM` meaning alive (exposed as the pure
`aliveFromKill` helper) and the "after the last `)`" start-ticks parse. A fake
adapter holds a per-pid table, records signals in call order and models a
process that exits on `SIGTERM` versus one that ignores it.

`Provider` holds the port and defaults it in `New`, beside the spawner;
`WithProcessIdentity` replaces it. `listenerSpawnSpec` carries it to retirement
and the pid write, and gains `RetireWait`/`RetirePoll` so the escalation test
runs in milliseconds instead of a second. `ListenerDoctorOptions` gains the
same unexported seam; the doctor runs as a separate process with no `Provider`,
so "the same implementation" is the same `procFS` adapter, not a shared object.

The implementation lives in
`provider/internal/provider/listener_procident.go`. It is the only non-test
file under `provider/internal/provider` that reads `/proc` for a listener or
signals one. The retirement rule, the pid-record format, the doctor's states,
fields and exit codes, and the listener script protocol do not change.

## Consequences

The identity decision and the signals it gates are tested deterministically: a
dead pid, a reused pid, a foreign command line, `EPERM`-means-alive and
"no signal before identity passes" need no `/proc` and no child process. A
future change to the rule has one seam and one fake to extend. The doctor and
the provider cannot disagree about identity because they share the adapter.

A caller that already used the free functions keeps compiling through the
default-argument wrappers (`listenerIdentity`, `writeListenerPid`), which are
the production default path rather than test-only shims. Adding fields to
`listenerSpawnSpec` is safe today because every literal is keyed, but a future
positional literal would need updating.

No migration is needed: nothing persisted changes shape, so this is a
refactor with no user-visible behavior change.

## Alternatives rejected

- **Extend `prochost.Host` with start ticks and cmdline.** `prochost.Host` is
  the one seam over the ps *table* that reap/observe use, and adding
  single-pid reads would give it two jobs and a second host read. Keeping the
  identity port separate also keeps its fake small.
- **Keep the inline reads and test with forked processes.** That is today's
  shape: host-dependent, Linux-only, and it cannot express the "no signal
  before identity passes" case without a real foreign process. The property is
  the reason the code exists.
- **Move the port to a new `internal/procident` package now.** Only one
  package needs it. Exporting it before a second consumer exists fixes an API
  around one call site; move it when a second package needs the port.
- **Split `Signal` out of the identity port.** The fake must cover both the
  decision and the action to test signal ordering and the safety rule. Two
  ports would let a test prove one half and leave the other on the host.
