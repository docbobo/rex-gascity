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

```sh
D=/path/to/city-state-dir
mkdir -p "$D/listener"
touch "$D/listener/heartbeat"
# In another shell, keep the heartbeat fresh, as the provider will:
while :; do touch "$D/listener/heartbeat"; sleep 2; done

GC_REX_LISTENER_SESSION=session:<id> \
GC_REX_LISTENER_STATE_DIR="$D" \
GC_REX_LISTENER_HEARTBEAT="$D/listener/heartbeat" \
GC_REX_LISTENER_BUILD_ID="$(date -u +%Y%m%dT%H%M%SZ)" \
	rex do -s session:<id> pack/listener/listener.lua
```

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
| `GC_REX_LISTENER_BUILD_ID` | this build's identity, stamped into the document verbatim |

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
read at all (missing and unreadable are stale by contract). It never republishes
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

## Not in this ticket

Spawning the listener, the spawn lock, the provider's heartbeat touch loop, and
retiring a previous build's script belong to the provider-side ticket. The
provider reads live until that wiring lands, exactly as it does today
(contract R5, R10). `pack/tests/listener-live.sh` is the opt-in live check
(`GC_REX_LISTENER_LIVE=1 REX_SESSION=session:<id>`); the deterministic driver is
`pack/tests/check-listener-state.sh`.
