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
It is the host adapter: document projection and publication policy live in
`pack/listener/publication.lua`, which it loads.

## Operator controls

Three provider-side environment variables act as kill-switches. Set them where
the runtime provider is built — the supervisor or controller for a managed
city, or the foreground `gc` process for a one-off run. They change what the
next read does; none of them rewrites state.

| Variable | Value | Effect |
| --- | --- | --- |
| `GC_REX_LISTENER_SPAWN` | `0`, `false`, or `off` (case-insensitive) | Disables spawning and heartbeat touching: no script is started and the heartbeat is not created or refreshed. It does not stop a listener that is already running and does not reject the document that listener published: a fresh document from this build is still served. To force live reads, set `GC_REX_LISTENER_MAX_AGE=0` instead. Unset, or any other value (including a typo), keeps spawning on. |
| `GC_REX_LISTENER_MAX_AGE` | `0` | Disables serving from the document: no read accepts `state.json` and every read goes live. A positive value is a Go duration or bare seconds; the default is 3 s. The doctor row is not a reader and keeps classifying an old document: with `0` a verified live same-build listener with a heartbeat inside the idle window still reports `running` (see [The doctor row](#the-doctor-row)). |
| `GC_REX_LISTENER_STALE_AFTER` | bare seconds | The idle window handed to a started listener: when the heartbeat has not been touched for this long, the script exits. The spawner default is 600 s, clamped to `[60, 86400]`; a non-positive or unparseable value means the default. The script's own 30 s default applies only to a hand-run, which has no spawner to pass the value. |

`GC_REX_LISTENER_SPAWN=0` only prevents new starts and heartbeat touches. A
listener already running for the city is not stopped: its fresh document is
still served, and the doctor still reports `running` while its heartbeat is
inside the idle window. Nobody refreshes that heartbeat, so the listener ends
by itself once it ages past `GC_REX_LISTENER_STALE_AFTER`.
`GC_REX_LISTENER_MAX_AGE=0` is the switch that forces this provider to read live
regardless of what a running listener published. Both leave the listener
document in place: the next read behaves as configured, and no cleanup is
implied.

The doctor row reports either setting:

```sh
gc doctor --check rex-gascity-runtime:rex-listener --verbose
```

gc prints only the check's first line unless `--verbose` is passed; the
per-city rows are the details, so `--verbose` is how the evidence is shown. A
city that never needed a listener, or whose spawner is switched off, is
`state=stopped` and exits 0; a disabled hook is not a fault. Switching the
spawner off is not a state of its own: a live same-build listener it leaves
behind still reports `running`, and the row carries no spawn-disabled note. The
row and its evidence are described under [The doctor row](#the-doctor-row),
including the explicit cleanup command for a stopped city's sidecar debris.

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
claim: the listener keeps running while the mtime stays fresh. This is why the
example must use a scratch state directory. Pointed at a live city, the
truncation would clear the provider's claim first, so the listener would find no
claim and keep running, and it would replace the live `listener/state.json` when
it publishes at startup if the initial session read succeeds. Without the
truncation, `touch` would preserve a foreign heartbeat body, so the listener
would exit on a build mismatch, but only after that startup publish (see "The
heartbeat").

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
so the file never claims a city has no sessions. A failed `session.view` read
after a seed keeps the previous session entry and logs one
`rex.log("warn", ...)` line; the next event or tick retries it.

A failed `block.method process` read is not treated as an exit. It keeps the
previous block entry and logs one `rex.log("warn", ...)` line only when the
error is not a definitive `not_found`; a transport failure, a decode error, a
timeout or `session_not_found` is transient and the next event or tick retries
it. A definitive `not_found` - the server answered that the block itself does
not exist - removes `document.blocks[block_id]`, and the same batch publishes
the document without that block, so an exited pane is not left looking running.
The session view remains the structure authority: a re-read also removes a
block the view no longer lists, and the process answer is only the early signal.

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

The pid file is a record, never a handle. Both the listener doctor and the
retirement step read it through one process-identity port (`procIdent` in
`provider/internal/provider/listener_procident.go`): liveness, start ticks,
command line and the `SIGTERM`/`SIGKILL` signals all go through it. The port's
`/proc` adapter is the only listener code that reads the host, so the doctor's
identity evidence and the provider's retirement decision cannot diverge.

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
read. With the spawn switch off nothing is touched, so a city that never opted
in starts no listener and leaves no sidecars behind; a listener already running
still ends by itself once its last touch ages out.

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
- A heartbeat that is not a regular file is never opened: a FIFO or a device
  could block the tick, so its body is not read and it is no claim. The
  provider only writes a regular file here.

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
It walks every city state dir and prints one `state=<token>` row per city,
classified as exactly one of four states. The `Exit` column is the provider
command's code; gc reads the pack adapter's code instead (see [Which command
exposes which codes](#which-command-exposes-which-codes)):

| `state=` | Meaning | Exit |
| --- | --- | --- |
| `running` | A verified live listener of this build published a readable, current-build document inside the freshness bound and keeps a heartbeat inside the idle window. | 0 |
| `stopped` | No verified live listener: the listener was never needed, exited after idle, its pid is gone or reused, or only sidecar debris is left. | 0 |
| `wedged` | A verified live, same-build listener exists, but the document is missing, unparsable, future-dated, older than the reader bound, or the heartbeat is missing or older than the idle window. | 1 |
| `wrong-build` | A verified live listener, or a fresh document, records a build id other than the running provider's. | 1 |

Precedence is wrong-build, then wedged, then running, then stopped. A fresh
document is not a state of its own: a city whose last current-build document is
still inside the freshness bound but whose writer is gone is `stopped`, not
`running`, and the row names the gone writer in its note. A city whose state
cannot be read at all is not one of the four: it reports the read error and
contributes exit 2 after the walk.

The row is not the reader, and the bound it applies is the reader's
(`GC_REX_LISTENER_MAX_AGE`). With the bound at `0` the provider never opens the
document — every read goes live
(`provider/internal/provider/listenerviews.go:236-238`) — while the row still
reads it and skips only the age check
(`provider/internal/provider/listener_doctor.go:315-324`). A verified live
same-build listener with a heartbeat inside the idle window therefore reports
`running` even when its valid, current-build document is an hour old. The age
stays visible as evidence and is not a fault; the `wedged` cause "older than the
reader bound" applies only while a positive bound is in force
(`provider/internal/provider/listener_doctor.go:349-351`).

Each city row names the evidence it inspected: the pid and the absolute
`listener.pid` path, whether the pid passed verification (`verified=[true|false]`,
a live listener of this build, reported separately from the build match), the
current and observed build ids, the absolute `state.json`, `heartbeat` and
`listener.log` paths, the document and heartbeat ages, and the log's byte size
with a bounded last line. Paths are printed even when the file is missing, so an
operator knows where to look; document contents are never printed. Non-healthy
rows also name the freshness and idle bounds in force. The row is stable and
greppable (`state=`, `pid_path=`, `verified=`, `build_id=`, `observed=`, absolute
paths), and a dead pid record of another build is debris and reads as `stopped`,
not `wrong-build`.

`gc-runtime-rex listener --doctor` exits 0 when every city is `running` or
`stopped` (or no city state exists), 1 when any city is `wedged` or
`wrong-build`, and 2 when the state base or a city cannot be read. The walk
never aborts on one unreadable city, and one bad city never hides another's
row.

#### Which command exposes which codes

`gc-runtime-rex listener --doctor` uses the provider's contract above. `gc
doctor --check rex-gascity-runtime:rex-listener` uses gc's pack protocol
instead: `0` is OK, `1` is a warning, and `2` is an error that fails the run.
Because a wedged or wrong-build listener is a fault an operator has to act on,
`run.sh` maps the provider's fault (`1`) and read error (`2`) onto gc's error
(`2`), so `gc doctor` exits non-zero for a wedge rather than reporting it as a
warning. gc runs the check script with no arguments and invokes `fix.sh` for a
non-OK result; both scripts apply the mapping.

The resolution exit is the adapter's, not the provider's. `run.sh` and
`fix.sh` resolve the provider before they run it (through `provider.sh`), and
when that fails they report the cause and exit 2 themselves. The causes are a
bare runtime command that is not on `PATH`, a path that is not executable, or
a cold cache. The shipped `pack.toml` sets `command = "bin/gc-runtime-rex"`,
which contains a separator, so `provider.sh` takes the cache branch and never
searches `PATH`; the `PATH` message applies only when `pack.toml` names a bare
command. A cold cache splits by mode: `run.sh` does not warm it, so a missing
cached binary for the pack version is a resolution failure there and it exits
2; `fix.sh` warms the cache first (`doctor/rex-binary/fix.sh`) and exits 2 only
if the warm-up fails or the binary is still missing afterward.

Exit 2 alone does not establish whether the provider ran. When resolution
fails the provider never runs, so that code is the adapter's; but both scripts
map every non-zero provider exit — the provider's fault (`1`) and its read
error (`2`) — to 2, so a provider that ran and failed also exits 2. Only the
message the script prints distinguishes the two.

The check is read-only. It never writes under `D`, never creates a listener,
and never signals a process. `--dry-run` is that same read-only path and keeps
the provider's exit code.

On a devel build with no `version+revision` identity, a listener is neither
started nor trusted, so every city reports `stopped`/not applicable with a note
that the provider has no build identity, and the row exits 0. It is never
`wrong-build`.

To remove stale sidecars, run the explicit cleanup command:

```sh
sh pack/doctor/rex-listener/cleanup.sh
```

It removes `listener.pid`, `heartbeat` and `listener.log` only for a city with
no verified live listener and no readable, fresh document. It never removes or
rewrites `state.json`, never signals a process, re-asks the classifier after the
removal, and a second run removes nothing.

Do not rely on `gc doctor --fix` for this. gc runs the check first and dispatches
a pack's fix script only when the check returns non-OK
(`gascity internal/doctor/doctor.go:121`), and a stopped city -- the only city a
cleanup targets -- is OK and exits 0, so the gate never reaches the removal. The
dry-run output names the cleanup command for the same reason.

`pack/tests/listener-live.sh` is the opt-in live check
(`GC_REX_LISTENER_LIVE=1 REX_SESSION=session:<id>`); the deterministic driver is
`pack/tests/check-listener-state.sh`.

## Measure it

`pack/tests/listener-bench.sh` drives the acceptance measurement of the listener
(ADR-0043, issue #360): it compares `gc session list` with the listener disabled
and enabled, measures event-to-file latency, and records a sustained event rate.
It is a measurement, not a test: it never runs in CI, and every mode but
`--summary`, `--summary-ns` and `--print-condition` needs a live Rex server and a
populated city.
Opt in with `GC_REX_LISTENER_BENCH=1`; without it the driver refuses before it
reads anything. `pack/tests/check-listener-bench.sh` proves the deterministic
half (the arithmetic and the preconditions) and is the part CI runs.

The measured binary must be the one under test. Build it from a **clean
committed** worktree. The provider is the script the pack's `gc-runtime-rex`
entry point execs, and that entry point caches under **its own** pack version,
so build into the version dir of the pack the target city resolves into an
isolated cache (`pack/bin/_lib.sh:11-18`):

```sh
# <pack> is the pack the target city resolves (for a city that imports this
# repo, the cached checkout of the imported pack), not necessarily this
# worktree. The shim there reads its own pack.toml version.
export GC_RUNTIME_CACHE_DIR=${TMPDIR:-/tmp}/listener-bench-cache
pack=<abs path to the pack the city resolves>
ver=$(. "$pack/bin/_lib.sh"; gc_pack_version "$pack")
bin=$(. "$pack/bin/_lib.sh"; gc_runtime_bin_dir "$ver")
mkdir -p "$bin"
go -C provider build -ldflags "-X main.buildVersion=$ver" \
	-o "$bin/gc-runtime-rex" ./cmd/gc-runtime-rex
"$bin/gc-runtime-rex" version   # expect "version":"$ver" and a 7-char revision
```

Building only under *this* worktree's version is not enough when the city
imports the pack from elsewhere: the shim never looks there. Confirm the
identity before measuring; a devel or dirty build gets no identity, so it never
starts a listener and cannot produce the enabled condition. Record the commit,
the binary's `sha256sum`, the identity string and `uname -a` with the results.

Assert the identity is non-empty before measuring: a devel or dirty build gets
no identity, so it never starts a listener and cannot produce the enabled
condition. Record the commit, the binary's `sha256sum`, the identity string and
`uname -a` with the results.

### The two conditions

| Condition | Env |
| --- | --- |
| disabled | `GC_REX_LISTENER_SPAWN=0 GC_REX_LISTENER_MAX_AGE=0` |
| enabled | `GC_REX_LISTENER_SPAWN=1 GC_REX_LISTENER_MAX_AGE=3s` (defaults) |

Both switches are needed for the disabled condition: `SPAWN=0` keeps a writer
from starting, and `MAX_AGE=0` makes the reader treat any document as stale
(`provider/internal/provider/listenerviews.go:202-214`). `--print-condition
disabled|enabled` prints the exact environment for either condition.

The switches only matter if they reach the provider. The driver sets
`GC_NO_API=1` on every measured run so `gc` answers locally and spawns the
provider itself, inheriting the two variables. Without it a long-lived
`gc supervisor` answers `gc session list` and the switches never leave the
calling shell. If you run `gc session list` by hand for a cross-check, set
`GC_NO_API=1` for the same reason.

### The run

```sh
# Interleaved `gc session list` distribution, disabled vs enabled. Two blocks,
# each with one discarded warm-up run per condition, then 30 recorded runs.
GC_REX_LISTENER_BENCH=1 REX_SESSION=session:<id> sh pack/tests/listener-bench.sh --latency >latency.tsv

# Event-to-file latency for one view change and one process change (>=20 samples
# per kind). Mutates only the measurement session.
GC_REX_LISTENER_BENCH=1 REX_SESSION=session:<id> \
	GC_REX_LISTENER_BENCH_ALLOW_MUTATION=1 \
	sh pack/tests/listener-bench.sh --event-latency

# Sustained (>=600 s) event-rate capture; a scripted fallback runs when the city
# is idle for the whole first minute.
GC_REX_LISTENER_BENCH=1 REX_SESSION=session:<id> \
	sh pack/tests/listener-bench.sh --rate

# Report the actual session/window/block population.
GC_REX_LISTENER_BENCH=1 REX_SESSION=session:<id> \
	sh pack/tests/listener-bench.sh --populate
```

Minimums: at least 30 runs per condition and at least 600 s of capture. Discard
one warm-up `gc session list` per block — the first enabled read after a quiet
period pays the listener's first publish (about 0.3 s), which is not steady
state. Before each enabled block, `--check-document` asserts the document
exists, is fresh and carries the measured build id; a stale or foreign document
makes the enabled run invalid rather than silently measuring the live path. The
driver reports median, p95 and max per condition with the run count and the
population, so the comparison against the 0.8–1.1 s baseline from issue #348 is
explicit.

The numbers, the raw logs and the exact commands go into ADR-0043's
`## Consequences` (replacing the "Not verified" bullet) and the artifact root;
the committed driver, not a host-specific fixture, is what makes them
reproducible.
