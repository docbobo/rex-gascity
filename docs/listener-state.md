# The per-city listener state file

ADR-0043 ([0043-a-per-city-listener-publishes-rex-state-to-a-file.md](adr/0043-a-per-city-listener-publishes-rex-state-to-a-file.md))
decides that a long-lived `rex do` script per city publishes Rex state to one
file, so the provider reads the file instead of launching `rex` for every read.
This doc is the file's contract: where it lives, what it holds, and when a
reader must reject it.

The file is a cache, not a record. The listener that writes it is described in
[listener.md](listener.md) — how to run it, what it needs, and when it exits.
Spawning it, locking it, its heartbeat and its exit are the listener ticket's
work. This doc names the directory layout so that the writer and the reader
agree, and nothing else.

`rex.listener.state.v2` is the only version this doc describes. A v1
document is rejected whole and republished by the current listener.

## The file

`D` is the city state directory (`provider.StateDir`, from `stateBase` in
`provider/internal/provider/statedir.go:18`). The contract's document sits in a
`listener/` subtree beside the existing sidecar stores:

| Path | Owner | Purpose |
| --- | --- | --- |
| `D/listener/state.json` | listener writes, provider reads | the published state; **this contract** |
| `D/listener/spawn.lock` | provider | flock that de-duplicates listener spawns |
| `D/listener/heartbeat` | provider touches, listener reads | liveness the listener exits on |
| `D/listener/listener.log` | listener stdio | the detached script's output |

Only `state.json` is defined here. The other three are named so the directory
has one agreed layout; their behaviour belongs to the listener ticket.

`testdata/listener-state/state.v2.json` is a committed document in this format,
and `testdata/listener-state/schema.v2.json` is a JSON Schema (draft 2020-12)
that accepts it with `additionalProperties: false` at every level. Both sides
of the contract are tested against that fixture: the Go parser in
`provider/internal/listenerstate` and the Lua codec in `pack/listener/state.lua`.
The v1 pair (`state.v1.json`, `schema.v1.json`) is retained as the rejection
input, so a reader that quietly accepted the old shape fails the tests.

## Envelope

Every key is required; no other top-level key is allowed.

```json
{
  "schema": "rex.listener.state.v2",
  "build_id": "2026.12.02+669e4ae",
  "published_at": "2026-12-08T10:22:31.412Z",
  "sessions": { "<session_id>": { } },
  "blocks": { "<block_id>": { } }
}
```

- `schema` is the version marker (R1).
- `build_id` is the writer's own build identity: version plus VCS revision, the
  identity `provider/cmd/gc-runtime-rex`'s build-info code already reports
  (R4).
- `published_at` is when this document was produced, RFC 3339 with a zone and
  millisecond precision (R3).
- `sessions` is keyed by `session_id`; `blocks` by `block_id`. Both are objects
  and both are required even when empty (`{}`).

## Session entry

The structure state the listener read, one entry per session, keyed by
`session_id`:

```json
{
  "label": "[city] Shady Sands",
  "revision": 7,
  "read_at": "2026-12-08T10:22:31.380Z",
  "active_window_id": "<window_id>",
  "clients": [
    { "client_id": "<client_id>", "kind": "app" }
  ],
  "windows": [
    {
      "window_id": "<window_id>",
      "label": "[rig] rex-gascity",
      "focused_block_id": "<block_id>",
      "layers": [
        { "blocks": [
          { "block_id": "<block_id>", "flavor": "terminal", "label": "agent",
            "owner": "<owner>", "creator_name": "<name>", "host_id": "<host>" }
        ] }
      ]
    }
  ]
}
```

The window, layer and block field names are Rex's `session.view` response, not
names this contract invents: `session_id`, `active_window_id`, `label`,
`revision`, `windows[].{window_id,label,focused_block_id,layers[]}`,
`layers[].blocks[]{block_id,flavor,label,owner,creator_name,host_id}`
(see [REX-CONTRACT.md](REX-CONTRACT.md) at `:65`).

`revision` is the `session.view` revision observed at read time, never a counter
the listener invents. It jumps on restore, so it is opaque to the reader (R9).

`clients` is the listener's `session.list_clients` read and has three states
(R13): `null` means unknown — the read failed or has not run; `[]` means a
successful read found no client; and an array of `{client_id, kind}` means a
successful read. `kind` is Rex's raw client kind, so the provider's existing
app/peer/cli/unknown classification and its fail-open answer are unchanged. A
failed read publishes `null`; it never publishes `[]` in place of a failure,
because `[]` tells a reader that nobody is watching.

## Block entry

The process state the listener read, one entry per block, keyed by `block_id`:

```json
{
  "read_at": "2026-12-08T10:22:31.395Z",
  "process": {
    "child": null,
    "foreground": { "pid": 12345, "name": "coreutils", "argv0": "sleep", "path": "/nix/store/…/sleep" },
    "ancestors": [],
    "last_exit": null,
    "home": "/home/user"
  },
  "program_status": {
    "read_at": "2026-12-08T10:22:31.395Z",
    "records": [
      { "id": "r-1", "state": "working", "kind": "", "updated_at": "2026-12-08T10:22:30Z" }
    ]
  }
}
```

`process` keeps `child`, `foreground`, `ancestors`, `last_exit` and `home`, and
none of `generation`, because the snapshot does not have one and an event
cannot be ordered against it. `child`, `foreground` and `last_exit` may be
`null`; `ancestors` is always an array, possibly empty; whole `process` objects
are required.

`program_status` is the listener's `block.method program_status` read and has
three states (R13): `null` means unknown — the read failed or has not run;
`{read_at, records: []}` means a successful read found no record; and an object
with a non-empty record array means a successful read. A present object always
carries `records` as an array, so `records: null` rejects the file rather than
meaning unknown. Each record is projected to exactly
`{id, state, kind, updated_at}`, where `state` is the raw OSC 7501 word, `kind`
is the raw record kind, and `updated_at` is RFC 3339 or `null` when Rex omitted
it. The document publishes the projected records, not a reduced verdict:
reduction stays in Go. A failed read publishes `null`, never `records: []`, so a
reader can tell an unknown status from a known empty one.

### Process projection

`block.method process` is not published as it returns. The writer projects each
process object, and `process` is that projection (R11). Rex's process is
`{pid, user_id, user, name, path, invoked_path, argv0, script?, cwd}`, where
`script` is set for interpreters such as node
([REX-CONTRACT.md](REX-CONTRACT.md) at `:90`). The state file stores four of
those fields per process and no others:

| Rex field | Stored as |
| --- | --- |
| `pid` | `pid` |
| `name` | `name` |
| `argv0` | `argv0` |
| `path` | `path` |

`user_id`, `user`, `invoked_path`, `cwd` and `script` are dropped. Two
independent checks enforce the drop, so a verbatim copy is not a compatible
alternative: `Parse` decodes with `DisallowUnknownFields`
(`provider/internal/listenerstate/state.go:137`), and `process_info` in
`testdata/listener-state/schema.v2.json` sets `additionalProperties: false`.
A document that carried any of the dropped fields rejects whole under R2.

`ancestors` needs an empty-array normalization on the same pass. Rex omits the
key when the pane's process has no ancestor (GCREX-31,
[REX-CONTRACT.md](REX-CONTRACT.md) at `:90`); this contract requires it, and
`checkProcess` (`provider/internal/listenerstate/required.go:141`) rejects its
absence. The writer emits `[]` for that case: never an absent key, never
`null`. `child` and `foreground` are projected the same way when present and
stay `null` when the snapshot has no such process, and each `ancestors` entry
goes through the same `project_process` (`pack/listener/publication.lua:184`), so
an ancestor carries those four fields and nothing else.
`pack/tests/listener-script.lua` asserts the exact key set of every projected
ancestor; an entry written in the old `{command=…}` shape fails the
`capture ancestor <n> keys` expectation by name. `last_exit`
is not a process and keeps its own exit shape: `{exit_code, error?}` or
`null`, copied as an exit record. A four-field projection of `last_exit` would
drop `exit_code`, which `checkProcess`
(`provider/internal/listenerstate/required.go:220`) requires, and the schema's
`exit_info` (`testdata/listener-state/schema.v2.json`) permits only
`exit_code` and `error`, so the document would reject under R2. `home` is
copied as the string it is.

`testdata/listener-state/state.v2.json` is the projected form: every process
carries only the four fields and every `ancestors` is an array. The Go reader's
`TestRejectVerbatimRexProcess` asserts both halves of the rule, so the fixture
and the parser cannot drift from this procedure.

## Rules (normative)

**R1 — Version.** `schema` must be exactly `rex.listener.state.v2`. Any other
value — older, newer, absent — rejects the whole file. A v1 document is
rejected by a v2 reader and republished by the current listener; it is not
partially understood, and there is no dual reader.

**R2 — Well-formedness.** Invalid JSON, a truncated document, a non-object
root, an unknown key, or a missing required key rejects the whole file. No
partial state is returned: the parser yields either an empty state and an
error, or a fully populated state. A missing key is not the same as a present
zero value, so presence is checked, not inferred from a decoded default.
Strings are UTF-8, not ASCII: a `\uXXXX` escape decodes to the UTF-8 bytes of
its Unicode scalar value, surrogate pairs included, and an escape that names
no scalar value — a lone surrogate, a truncated unit, a non-hex digit — is
malformed JSON and rejects the file. A declared scalar is checked too: `null`
where the schema declares a string or an integer, an empty string where it
declares `minLength: 1`, and a `pid` below `0` all reject the whole file.
`null` is accepted only for `child`, `foreground`, `last_exit`, `clients`,
`program_status` and `program_status.records[].updated_at`, the six fields the
schema declares nullable. A required array is an array: `null` is rejected
there, while a JSON `[]` is the empty array the schema permits. That
distinction carries the meaning of `clients` and `program_status` (R13): a null
is unknown, an empty array is a successful read that found nothing.
`program_status` carries its null on the whole object, not on `records`: once
the object is present, `records` must be an array, so a `records: null`
rejects the file instead of meaning unknown.

**R3 — Freshness.** A `published_at` older than the bound is "no listener".
The default bound is 3 s, because the listener republishes every 1–2 s.
`GC_REX_LISTENER_MAX_AGE` overrides it; it accepts a Go duration (`3s`,
`500ms`), a bare number of seconds (`2`, `0.5`), and `0`, which disables the
cache. Anything else is an error: a bare number that is non-finite (`NaN`,
`+Inf`) or too large for a `time.Duration` is rejected rather than converted,
because such a conversion silently disables or saturates the bound.
A clock skew greater than the bound also reads as stale, which is the safe
direction.

**R4 — Build id.** `build_id` must equal the reading binary's own build id
(version plus VCS revision). A mismatch is "no listener"; the listener ticket
also retires the old script. The running script obeys the same id: when the
heartbeat body names another build it exits 0 after one warning and publishes
nothing further (`docs/listener.md`, "The heartbeat").

**R5 — Fallback is invisible.** Every rejection above means "read live exactly
as today". No rejection reaches the user as an error. The provider logs one line
per process per distinct reason, not one per read.

**R6 — Read ops only.** Mutating ops never consult the file (ADR-0043 scope,
unchanged from ADR-0042). No mutating caller reads it.

**R7 — No freshness claim.** `revision` and `read_at` are provenance, not a
promise. Anything that gates a lifecycle decision — binding validation,
incarnation, liveness before a kill — still reads live. A document that lacks a
pane answers nothing: the resolution repeats live before it may report the
session absent or drop a stored binding.

**R8 — Atomic read.** The writer publishes with a temporary file in the same
directory plus `os.rename`, so a reader sees the previous document or the new
one, never a partial one. A reader that catches the previous document relies on
R3, not on the rename.

**R9 — Revision is Rex's.** `revision` is the `session.view` revision observed at
read time, never a counter the listener invents.

**R10 — Cache, not record.** A missing or deleted `listener/` directory is "no
listener". Nothing migrates, nothing is repaired, and no persisted gc or Rex
record changes.

**R11 — Projected process.** A `process` object is the writer's projection of
`block.method process`, never that response copied whole: each process carries
exactly `pid`, `name`, `argv0` and `path`, and `ancestors` is present as an
array, empty when Rex omitted it. `last_exit` is not a process: it is the exit
record `{exit_code, error?}` or `null`, and projecting it to four process
fields would drop `exit_code`. Any other process field rejects the whole file
under R2.

**R12 — Reader settle rule.** A running block entry may answer a read op only
when `published_at - read_at >= 1500 ms`. A smaller or negative delta answers
nothing, so the reader goes live. Both stamps are the writer's, so no provider
clock moves the boundary. The 1500 ms bound covers the 50 ms coalescer, the read
and publish margin, and the writer's whole-second stamp granularity: a fresh
read that crosses a second boundary already shows a one-second delta, which is
why the requirements' 250 ms proposal was rejected. A missing block, a
`last_exit` and an empty process snapshot still answer nothing, and the document
still never answers dead. The limit is timestamp-only: a forward clock step can
widen trust to the batch that just ran, and ordering a snapshot against the
event stream would need a generation the document intentionally lacks.

**R13 — Secondary facts are three-state.** `clients` and `program_status`
each publish one of three states. `null` means the read failed or has not run,
and the reader must fall through live. For `clients`, `[]` means a successful
read found nothing, and an array of clients means a successful read. For
`program_status`, the three states are `null`, an object `{read_at, records}`
with `records: []`, and that object with a non-empty `records` array; a reader
may answer from either object state. A failed read publishes
`program_status: null`; it never substitutes `records: []`, because that would
turn an unknown into a definite negative. `program_status.records` itself is
never `null`: once the object is present, `records` is an array, so
`records: null` rejects the file (R2).

**R14 — Read schedule.** The seed reads `session.view`, one
`session.list_clients`, and, per block, `block.method process` and
`block.method program_status`. `program_status_changed` and
`program_status_removed` mark one block; the 50 ms drain re-reads that block's
program status in both cases. A removal is a hint, not a `records: []` verdict:
Rex events carry no ordering guarantee, so a change that follows a removal
inside one drain window still resolves against Rex. Program status is never
polled per tick. `session_view_changed` re-reads the view and
`session.list_clients` together, and each existing tick polls
`session.list_clients` once; the tick's republish carries a change, and an
unchanged list publishes nothing new. Program status is seed plus events;
clients are seed, view change and one poll per tick.

## Publishing

The listener writes `D/listener/state.json` by creating a temporary file in the
same directory and renaming it over the destination (the precedent is
`writeServerRecordFile` in `provider/internal/provider/serverrecord.go:186-210`).
It projects every process object as R11 describes and every program-status
record as R13 describes before writing, so the document holds the projections
rather than Rex's responses. A reader therefore
sees the previous document or the new one, never a partial one (R8); a document
caught just before the rename is handled by the freshness bound, not by the
rename.

## What a read op answers from it

`is-running`, `is-attached` and `get-last-activity` are the three read ops that
consult the document (ADR-0044 and ADR-0050,
`Provider.readObservationViews` in
`provider/internal/provider/listenerviews.go`). They answer their `session.view`
structure from it, a pane's liveness only when the document last saw that
program running, attachment from a non-null `clients` list, and last activity
from a non-null `program_status` object. A missing block, a `last_exit`, or an
empty process snapshot answers nothing, so the op reads live. A block the
writer re-read inside the settle bound answers nothing too, so a just-changed
block goes live (`R12`). The document may therefore say "alive" for the
freshness bound, but it may never say "dead"; `R7` is what makes that safe, and
`R6` is what keeps a launch or a kill on a live read (`Start`'s already-running
pre-check included).

`is-attached` answers from the document when `clients` is known: `[]` is a
definite "nobody is watching", and an app client that owns the block in the
active window is attachment. A `null` `clients` value promotes the observation
memo (drops the document and every view it cached) and then reads
`session.list_clients` and the view live, so one answer never mixes a document
client list with a live view. `get-last-activity` reduces the records of a
non-null `program_status` with the same `reduceProgramStatus` rule the live read
uses; `records: []` is a successful empty read, so activity takes the
`block.format` fingerprint fallback exactly as before, and a null
`program_status` reads `block.method program_status` live.

Two reads stay live even for those ops: `block.format` for the empty-record
fallback, and the `ListSessions` scan an uncached resolve makes. Any `null`
field, and any missing, stale, wrong-build or rejected document, falls back to
today's live reads for both facts.

A resolve that answers from the document writes nothing: it neither drops a
stale record nor saves an adopted pane. A document published before a restart
still lists the retired pane under the record's tab and pane label, so saving
that adoption would replace the committed record of the pane that replaced it.
A pane whose block is not the record's own is therefore not found in the
document.

A document that does not hold the pane's session is a miss, not a verdict. The
resolve repeats the read with a live-only memo (`liveRetryFor` in
`provider/internal/provider/binding.go`), for `resolveLive` and `resolveFresh`
alike and for the label scan a name with no stored binding falls back to. That
live pass may write, so it is what drops the stale record or settles and saves
the adoption; only it may report a pane stopped. A positive answer from the
document still answers with no launch.

The one kill switch is `GC_REX_LISTENER_MAX_AGE=0` (`R3`): every read goes live
and the file is never opened. There is no second switch.

A devel or dirty build resolves to an empty build id
(`listenerBuildIDFrom` in `provider/cmd/gc-runtime-rex/main.go`, `R4`), and an
empty id matches nothing, so such a build always reads live. A release binary
is the only reader that can ever answer from the file.

## Fallback

Every rejection — absent, unreadable, torn, wrong version, wrong build, stale —
means the provider reads live exactly as it does today. The fallback is
invisible: no rejection is shown to the user as an error, and the provider logs
one line per process per distinct reason rather than one per read (R5). Only
read operations consult the file (R6), and nothing that gates a lifecycle
decision treats the document's `revision` or `read_at` as proof of anything
(R7).

## A deletable cache

`D/listener/` can be deleted at any time. Its absence is "no listener", not a
broken city: nothing migrates, nothing is repaired, and no persisted gc or Rex
record changes (R10). The next listener republishes the document, and the
provider reads live until it does.
