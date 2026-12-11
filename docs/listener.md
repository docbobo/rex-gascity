# The per-city listener

The listener is one long-lived `rex do` script per city. It watches a single Rex
session, re-reads the state an event invalidated, and publishes
`D/listener/state.json` so the provider can read that file instead of launching
`rex` for every read (ADR-0043,
[0043-a-per-city-listener-publishes-rex-state-to-a-file.md](adr/0043-a-per-city-listener-publishes-rex-state-to-a-file.md)).
The file's contract — its envelope, entries and the rules a reader rejects it by
— is [listener-state.md](listener-state.md). This doc is the runbook for the
script itself: how to run it by hand, what it needs, and how it ends.

The script is `pack/listener/listener.lua`. It is plain Lua 5.1 and calls only
documented `rex do` host APIs plus `os` and `io`.

## Run it by hand

Use a scratch state directory, not a city's live one:

```sh
D=$(mktemp -d)
mkdir -p "$D/listener"
: > "$D/listener/heartbeat"
# Keep the heartbeat fresh from this shell, as the provider will:
while :; do touch "$D/listener/heartbeat"; sleep 2; done &
HEARTBEAT_PID=$!

# GC_REX_LISTENER_BUILD_ID is the provider's build id, <version>+<revision>;
# the heartbeat section below defines the form.
GC_REX_LISTENER_SESSION=session:<id> \
GC_REX_LISTENER_STATE_DIR="$D" \
GC_REX_LISTENER_HEARTBEAT="$D/listener/heartbeat" \
GC_REX_LISTENER_BUILD_ID="2026.12.02+669e4ae" \
	rex do -s session:<id> pack/listener/listener.lua

# When the listener exits, stop refreshing the heartbeat:
kill "$HEARTBEAT_PID"
```

The heartbeat starts empty because `: >` truncates it, and an empty body is not a
claim: the listener keeps running while the mtime stays fresh. `touch` on a
heartbeat the provider already wrote preserves its body, so running this example
against a live city's state directory would hand the script a claim naming
another build, and it would exit on its first check (see "The heartbeat").

The `2026.12.02+669e4ae` above is only a placeholder in the scratch run. To use
the provider's actual build id, run `gc-runtime-rex version` (the binary behind
the pack's `bin/gc-runtime-rex`); it prints the build report:

```json
{"module":"github.com/docbobo/rex-gascity","version":"2026.12.02","revision":"669e4ae1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7"}
```

The build id is the report's `version` plus `+` plus the first seven characters
of its `revision`, for example `2026.12.02+669e4ae`. A report with an empty
`version`, an empty `revision` or `modified: true` has no build id (a devel or
dirty build never starts a listener either), so leave the heartbeat empty and
keep the placeholder there.

`-s` scopes the script to the one session in `GC_REX_LISTENER_SESSION`. Without
it the script would hear every session; the environment variable alone decides
which session the published document holds, but the event stream is scoped by
`-s`.

## Environment

Required. Each one is checked before the first host call; a missing or blank
value writes one `io.stderr` line and exits with status 2.

| Variable | Value |
| --- | --- |
| `GC_REX_LISTENER_SESSION` | the one Rex session this city owns (`session:<id>`) |
| `GC_REX_LISTENER_STATE_DIR` | `D`, the city state directory (`provider.StateDir`); the listener creates `D/listener/` inside it and writes only there. `D` itself must exist. |
| `GC_REX_LISTENER_HEARTBEAT` | the file the provider touches; the listener exits when it goes stale |
| `GC_REX_LISTENER_BUILD_ID` | this build's identity, `<version>+<revision>`, stamped into the document verbatim; the heartbeat claim format is in "The heartbeat" |

Optional.

| Variable | Default | Notes |
| --- | --- | --- |
| `GC_REX_LISTENER_TICK_MS` | `1500` | ms between republishes, clamped to `[1000, 2000]` |
| `GC_REX_LISTENER_STALE_AFTER` | `30` | bare seconds of heartbeat age before the listener exits |

Do not reuse `GC_EXEC_STATE_DIR`: that names the state *root*
(`provider/internal/cityscope/scope.go:30,62`), not the city's `D`.

## What it writes

`D/listener/state.json`, in the `rex.listener.state.v1` format defined by
[listener-state.md](listener-state.md). Every write is a temporary file in the
same directory renamed over the destination, so a reader sees the previous
document or the new one, never a partial one (contract R8). Nothing else in `D`
is created or modified.

The document starts with the empty envelope, gains the configured session from
the first `session.view` read, and gains one `blocks[]` entry per block the
session holds. A tick republishes the current in-memory document with a fresh
`published_at` even when no event arrived, which is why the file's age is a
liveness proof. A tick never re-reads the session on its own: only an event
invalidates state.

A failed `session.view` seed publishes nothing and is retried on the next tick,
so the file never claims a city has no sessions. A failed `session.view` or
`block.method process` read after a seed keeps the previous entry and logs one
`rex.log("warn", ...)` line; the next event or tick retries it.

## How it ends

The listener exits with status 0, after one `rex.log("warn", ...)` line, when the
heartbeat file's mtime is older than `GC_REX_LISTENER_STALE_AFTER` or cannot be
read at all (missing and unreadable are stale by contract). The provider is the
one that keeps it alive: every read-only observation touches the heartbeat, and
when the city stops being read the file goes stale and the script ends by
itself. No one stops it, and a restart of the provider only has to start the
next one. It never republishes
after deciding to exit, so the last document stays as it was and its
`published_at` freezes. That is the signal the reader's freshness bound reacts
to.

Configuration errors exit with status 2 before any host call. The script has no
other exit path: it runs until the heartbeat says the provider is gone.

The reader's bound is separate. `GC_REX_LISTENER_MAX_AGE` (Go duration, bare
seconds, or `0` to disable) is how old a `published_at` the provider accepts;
its default is 3 s, so one missed tick is tolerated before the file reads as "no
listener". `GC_REX_LISTENER_STALE_AFTER` is the writer's exit rule and is
deliberately much longer: it answers "is the provider still alive", not "is this
document recent enough to serve". Keep `STALE_AFTER` above the tick and well
above `MAX_AGE`; the defaults do that.

## Who starts it

Nobody starts the script by hand in a city. The provider starts it on demand
from the read-only path: after the binding resolves, `GetLastActivity` and
`IsAttached` (`provider/internal/provider/activity.go`,
`provider/internal/provider/attach.go`) call
`Provider.maybeSpawnListener` (`provider/internal/provider/listener_spawn.go`)
for the one session that observation resolved. The spawn
is fail-open: an error writes one `listener: spawn: ...` line to the provider's
warnings and changes no answer, so a read never turns into an error because the
script could not start.

What the spawn does, in order:

1. Does nothing while `GC_REX_LISTENER_SPAWN` is `0`, `false` or `off`
   (case-insensitive; anything else, including a typo, keeps the feature on).
2. Does nothing when the build has no identity (`version+revision`): a devel or
   dirty build cannot trust a published document, so it never starts a
   listener and never touches the heartbeat. It reads live, as before.
3. Takes a non-blocking `flock` on `D/listener/spawn.lock`. The winner starts;
   every loser returns immediately instead of waiting, so two simultaneous
   reads start exactly one script.
4. Retires a recorded listener of another build. Only a pid whose recorded
   `/proc` start ticks still match and whose command line names `listener.lua`
   is signalled (`SIGTERM`, then `SIGKILL` after 1 s); any other pid is dropped
   from the record without a signal. A same-build listener that is alive is
   kept.
5. Starts `rex do -s session:<id> <script>` in its own session (`Setsid`), with
   stdin from `/dev/null` and stdout and stderr appended to
   `D/listener/listener.log`. It records `pid`, `build_id` and `start_ticks` in
   `D/listener/listener.pid` before releasing the lock, so the next observation
   sees the process it just started.

The script path comes from `GC_REX_LISTENER_SCRIPT`, then
`$GC_PACK_DIR/listener/listener.lua`, then
`$GC_REX_PACK_DIR/listener/listener.lua`. A path that does not name an existing
file means no spawn.

The idle window the provider hands the script is `GC_REX_LISTENER_STALE_AFTER`
(bare seconds): default `600`, clamped to `[60, 86400]`. The default is long
enough that the listener outlives a quiet stretch between two `gc` commands and
still exits on its own when the city goes unused; it is the answer to "the
provider is gone", not to "this document is old" (that is `GC_REX_LISTENER_MAX_AGE`).

## The heartbeat

The heartbeat file's mtime is the script's liveness input: every read-only
observation touches the file before it answers, creating it when it is missing.
That is the touch loop that keeps the script alive: the script exits when the
heartbeat is older than its idle window, and the provider refreshes it on every
read. With the spawn switch off nothing is touched, so a city that opted out
leaves no sidecars behind.

The file's body, when it carries one, is the build id of the provider that
claimed the city: one line, `<build_id>\n` (the value of
`GC_REX_LISTENER_BUILD_ID`). The script reads the body as a claim, separately
from the mtime:

- The script reads at most the first 512 bytes of the file, so a bogus or
  oversized file cannot block the tick, and only the first line of those bytes
  counts.
- That first line, trimmed of surrounding whitespace, must have the form
  `<version>+<revision>`: two non-empty, whitespace-free runs separated by a
  `+`, for example `2026.12.02+669e4ae`. The script applies exactly the check
  `^%S+%+%S+$` (one or more non-space characters, a `+`, then one or more
  non-space characters), so either run may itself contain a `+`. That is the
  shape `listenerBuildID` writes
  (`provider/internal/provider/listenerbuildid.go`), except that the provider
  truncates the revision to seven characters; the script checks only the shape,
  never whether the version or revision exist.
- A body naming a different build id makes the script log one warning naming
  that build, exit with status 0, and publish nothing further, so the last
  document stays frozen.
- An empty body, or one that is not a build id, is not a claim: a provider that
  only touches the mtime leaves the script running while the mtime is fresh.
  Anything that fails the form above is not a build id — a bare token such as
  `garbage`, a token containing whitespace, or a timestamp such as the
  `20261211T0751Z` form. Such a body is silently ignored, not an exit.

The mtime staleness rule keeps its current meaning and priority — a stale
heartbeat still wins, whatever the body says.

## What lives beside the document

Everything is under `D/listener/`; nothing is written anywhere else.

| File | Owner | Purpose |
| --- | --- | --- |
| `state.json` | the script | the published document (contract R8) |
| `heartbeat` | the provider | mtime is the script's liveness input; the body, when present, names the claiming build |
| `listener.pid` | the provider | `pid`, `build_id`, `start_ticks` of the script it started |
| `listener.log` | the script | stdout and stderr, appended |
| `spawn.lock` | the provider | the election lock; empty |

The pid file is a record, not an authority: the doctor (and the retirement
step) re-check the pid's start ticks and command line before acting on it.

## The doctor row

`pack/doctor/rex-listener/` registers `gc doctor --check
rex-gascity-runtime:rex-listener`; all behavior is `gc-runtime-rex listener
--doctor [--dry-run|--fix]` (`provider/internal/provider/listener_doctor.go`).
It walks every city state dir and reports, per city, the recorded process and
whether it is really a listener of this build, the document and its age, the
heartbeat, the log size and the last log line. Exit 0 when every city is
consistent or never needed a listener, 1 on a fault (a pid that is not a live
listener, a heartbeat with no pid, a document whose build disagrees with the
pid record), 2 when the state cannot be read or the provider cannot be
resolved.

`gc doctor --fix` removes `listener.pid`, `heartbeat` and `listener.log` only
for a city with no live listener **and** no fresh document. It never signals a
process and never removes `state.json`; a second run removes nothing.

`pack/tests/listener-live.sh` is the opt-in live check
(`GC_REX_LISTENER_LIVE=1 REX_SESSION=session:<id>`); the deterministic driver is
`pack/tests/check-listener-state.sh`.
