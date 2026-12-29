# Rex Session Provider (`gc-runtime-rex`)

`gc-runtime-rex` is a Gas City runtime provider for [Rex](https://rex.dev) that speaks Runtime Provider Protocol v0 (RPP v0). It runs Gas City agents as native Rex terminal panes rather than tmux panes.

## Prerequisites

- `rex` CLI on `PATH` (or set via `GC_REX_BIN`).
- A reachable Rex server (local socket or `REX_SERVER`). Verify connectivity with `rex session ls`.
- Gas City (`gc`) with RPP v0 pack runtime support. The install and build commands below address `pack/install.sh`, `pack/pack.toml` and the `Makefile` by paths relative to the repository root, so run them from the root of a `rex-gascity` checkout.

## Install

Install `gc-runtime-rex` with the pack installer. Run the command below from the root of a `rex-gascity` checkout: it spells `pack/install.sh` relative to the repository root, so `sh pack/install.sh` from any other working directory fails with a missing-file error. The installer fetches the release asset that matches the version in `pack/pack.toml`:

```sh
sh pack/install.sh
```

From a source checkout, build and install it with the version this checkout's
pack declares:

```sh
sh pack/install.sh --from-source
```

From a local checkout, you can also build into `./bin`:

```sh
make build
```

This writes `bin/gc-runtime-rex`. Prepend `bin/` to `PATH` or copy the binary into a directory on `PATH`.

## Pack and City Configuration

The runtime pack lives at `pack/pack.toml`:

```toml
[pack]
name = "rex-gascity-runtime"
version = "2026.11.08"
schema = 2
description = "Gas City runtime pack for Rex: a native Rex session provider speaking RPP v0."

[runtimes.rex]
command = "bin/gc-runtime-rex"
protocol = 0
```

`command = "bin/gc-runtime-rex"` contains a path separator, so `gc` resolves it
against the pack directory, and the shipped shim installs the matching release
into the version-keyed cache.

### Pool-claim nudge and live claims (GCREX-67 residual risk)

The pack carries no Pi hook override. The core pack's managed
`.pi/extensions/gc-hooks.js` is the only hook, and the runtime pack stages only
the per-provider overlays a city configures through `pack_overlay_dirs`
(`provider/internal/provider/overlay.go` `stagePackOverlays`, pinned by
`TestStagePackOverlaysStagesConfiguredSubtree`). The claim guard against
GCREX-33 now lives only in the provider's `NudgeReport`.

`gc`'s stalled-claim backstop re-queues the fallback pool-claim nudge (`Run gc
hook --claim --drain-ack --json now; …`) for a pool slot whose routed trigger
bead still reads open (gc v1.5.1 `cmd/gc/idle_nudge.go` `defaultPoolClaimNudge`;
90 s grace, `docs/reference/config.md`). `NudgeReport` refuses to type that prompt
while the session still holds a live claim (`provider/internal/provider/nudge.go`
`ErrNudgeClaimHeld`, via the `probeLiveClaim` liveness predicate, which mirrors
gc v1.5.1 `cmd/gc/session_ownership.go` `claimedWorkStillHeldBy`: a closed,
released, or foreign-owned claim is not held). Nothing is typed, so a working
seat is not sent back through `gc hook --claim`. The refusal answers exit 80 as
the RPP `busy` input outcome. gc `v1.5.1` has no `input-outcome` vocabulary, so
80 is a plain error there and the delivery attempt is spent, the same cost as
the old exit 1. A gc at `890a58a3e` / `544beb8d6` (#9137 only, not in `v1.5.1`;
inert at the pin) maps the word to `runtime.ErrSessionBusy`, and the
stalled-claim backstop refunds the reservation instead of spending it
(GCREX-69).

Residual risk at the `v1.5.1` pin. gc reserves the delivery attempt before
calling the provider and does not refund a refused nudge whose word it cannot
classify (gc v1.5.1 `cmd/gc/nudge_backstop.go`: `reserve` precedes `sp.Nudge`;
only gc edge refunds `ErrSessionBusy`/pending-interaction). At the cap
(`idleClaimNudgeMaxAttempts = 3`, gc v1.5.1 `cmd/gc/idle_nudge.go:54`) v1.5.1
only gives up and logs (`poolClaimBackstop.exhausted` is a no-op at the pin),
but gc edge drains and recycles the slot (`cmd/gc/idle_nudge.go`
`poolClaimBackstop.exhausted`, working tree). A seat that stays on one live
claim across three backstop ticks can therefore be drained on gc edge. On a gc
edge at `544beb8d6` (#9137, post-`v1.5.1`) the `busy` refusal is refunded, so
the drain risk remains only for a gc edge that predates that commit, or for a
non-`busy` failure.

Already-staged work directories. gc's `hooks.PreserveManagedFile` predicate
decides from the marker already on the destination (gc v1.5.1
`internal/hooks/preserve.go:29`), so a worktree or shared checkout that the
removed overlay already staged keeps its `GC_PI_HOOK_VERSION = 100`
`.pi/extensions/gc-hooks.js` and its old claim guard. Remove that file by hand
from each such work directory to fall back to gc's managed hook.

### Composer-draft gate on an attached pane

An ordinary `nudge` (`NudgeReport`) refuses to type when a human is
attached to the pane and the live composer already holds text. The gate is
attached-only: a non-attached pane keeps today's behavior byte for byte — no
draft sampling, no clear key, paste and submit — so unattended agent panes are
never newly blocked (REQ-003). Startup delivery (`StartNew`'s seed) does not run
the gate.

The gate reads the rendered screen twice. It samples the composer once; a
non-empty draft refuses immediately. An empty live composer waits the settle
window (`defaultDraftSettleWindow`, 500 ms; `WithDraftSettleWindow`) and
samples again, so a human who starts typing just as delivery begins is still
caught (REQ-004). The second sample runs whether or not the app client is still
attached: a detach does not empty the composer, so text that appeared while the
gate waited still refuses (ADR-0039). A refused nudge types nothing and answers
the existing RPP `busy` outcome (exit 80) with the fixed detail
`refusing to type: attached pane holds a composer draft`, distinct from the
Wait-mode "pane is working" detail (REQ-005). No new outcome word or sentinel
is introduced.

A pane that never reported an app client returns before the first sample, so an
unattended ordinary nudge keeps its call sequence and its input behavior exactly
(REQ-003) and a stale draft cannot wedge the seat. A reply the Rex client
buffered and never sent to the pane leaves no screen trace at all, and a reply
left unsent on a pane that was already detached when the gate began reads as a
non-attached pane; both stay out of the gate and are recorded as the residual in
`gcrex-kut71ba` (ADR-0039).

A failed attachment read fails open toward "not attached", and a failed screen
capture or a screen with no recognized live prompt is *unknown*, not empty:
delivery proceeds and the reason is recorded in
`<stateDir>/diagnostics/<name>-nudge-draft-gate.json`. Neither condition refuses
or aborts the nudge (REQ-002, REQ-012). The secret-input guard is re-run after
the settle window and before the write, so a password prompt that appeared
during the pause still withholds the text (REQ-011).

**Expiry and visibility.** There is no provider-side refusal timer. The bound
on a repeated refusal is gc's own queued-nudge retry budget. On the target gc
Edge build (`gc version --long` reports `edge-20261124`, pinned at
`gastownhall/gascity` `42f005d`) a `busy` refusal is released without spending
a delivery attempt; a `not_sent` outcome is not a terminal expiry and stays
transient in the lane. At gc `v1.5.1` exit 80 is a plain error, so a refusal is
charged against the attempt budget there. The two gc revisions cited during
planning disagree (`42f005d` versus `544beb8d6`/`#9137`); where the live
runtime behavior cannot be exercised in this environment those claims are
marked **unverified** rather than rounded up.

**Composer coverage.** Draft protection requires a recognized live prompt in
the Rex capture (for example, `> `). It does not cover Pi's default composer.

The check-to-write race is narrowed by the two samples and a short write path;
it is not closed, and no provider-wide lock is held across a human's
keystrokes. ADR-0025 records the decision and the rejected alternatives.

Include the pack in your city's `city.toml` (paths in `includes` resolve relative to `city.toml`):

```toml
[workspace]
name = "my-city"
includes = ["path/to/rex-gascity/pack"]
```

Select the provider for the whole city in `city.toml`:

```toml
[session]
provider = "rex"
```

Or select it for a single invocation without editing `[session]`:

```sh
GC_SESSION=rex gc start
```

`GC_SESSION` only applies to the process that builds the session provider. For a supervised city, the supervisor or controller that is already running picks the provider from its own environment, so `GC_SESSION=rex gc start` has no effect there. It works only when `gc start` runs a foreground controller (or another process) that constructs the provider itself. For managed cities, set `[session] provider = "rex"` in `city.toml`.

### Validating the Pack Runtime

Validate the pack registration and RPP implementation with `gc`'s built-in checks:

```sh
GC_REX_CITY=rex-verify gc runtime check rex --city /path/to/city
GC_REX_CITY=rex-verify gc runtime conformance rex --city /path/to/city
```

From this repository, `make check` and `make conformance` build `bin/gc-runtime-rex` and run both suites against `testdata/city`.

Always verify that the output includes `resolved runtime "rex" from pack ...`. If `city.toml` fails to load, `gc runtime check rex` falls back to any bare `rex` executable on `PATH` instead of running `gc-runtime-rex`.

### Doctor Check

The pack registers a `gc doctor` check named `rex-gascity-runtime:rex-binary` (from
`pack/doctor/rex-binary/`). Run it directly, or as part of the full sweep:

```sh
gc doctor --check rex-gascity-runtime:rex-binary --city /path/to/city
gc doctor --city /path/to/city
```

The check:

- resolves the runtime command from `pack/pack.toml`, accepting a bare name on
  `PATH` or a path relative to the pack directory;
- confirms the provider answers the `protocol` op with an RPP v0 handshake;
- compares the provider's reported version against the `[pack] version` in
  `pack.toml` (see [Version match](#version-match));
- resolves the `rex` CLI, honoring `GC_REX_BIN`.

It exits `0` when the provider matches and both binaries are present, `1` for a
warning, and `2` when the provider binary or the `rex` CLI cannot be resolved,
or the provider's version disagrees with the pack. The first stdout line is the
message; later lines name the missing binary and give a remediation. A missing
provider otherwise surfaces only as opaque agent state (`unknown (partial
status)`) and a supervisor log line:

```text
exec: "gc-runtime-rex": executable file not found in $PATH
```

A supervisor or controller resolves the provider with its own `PATH`, so the
directory that holds `gc-runtime-rex` must be on that environment's `PATH`, not
just your interactive shell's.

#### Per-city listener

A second check, `rex-gascity-runtime:rex-listener` (from
`pack/doctor/rex-listener/`), covers the long-lived per-city listener that
publishes `D/listener/state.json`. `docs/listener.md` is the runbook; this is
what the row reports.

```sh
gc doctor --check rex-gascity-runtime:rex-listener --verbose
sh pack/doctor/rex-listener/cleanup.sh
```

gc prints only the check's first line unless `--verbose` is passed, so the
per-city rows need it to be shown. The provider command
`gc-runtime-rex listener --doctor` walks every city state dir (no `--city` is
needed) and prints one row per city with exactly one `state=` token. The `Exit`
column below is that command's exit code; gc reads the pack adapter's code
instead (see [Which command exposes which codes]
(#which-command-exposes-which-codes)):

| `state=` | Meaning | Exit |
| --- | --- | --- |
| `running` | A verified live listener of this build published a readable, current-build document inside `GC_REX_LISTENER_MAX_AGE` and keeps a heartbeat inside `GC_REX_LISTENER_STALE_AFTER`. | 0 |
| `stopped` | No verified live listener: never needed, exited after idle, pid gone or reused, or sidecar debris. | 0 |
| `wedged` | A verified live, same-build listener exists but the document is missing, unparsable, future-dated, older than the reader bound, or the heartbeat is missing or older than the idle window. | 1 |
| `wrong-build` | A verified live listener, or a fresh document, records a build id other than the running provider's. Both ids are shown. | 1 |

Precedence is wrong-build, then wedged, then running, then stopped. A fresh
document is not a state of its own: a city whose last current-build document is
still inside the freshness bound but whose writer is gone is `stopped`, not
`running`. A city whose state cannot be read is not one of the four: it reports
the failing path and reason and contributes exit 2 after the walk. The walk
never aborts, so one unreadable city does not hide the others.

`GC_REX_LISTENER_MAX_AGE=0` is the one exception to the age test, and the row is
not the reader. With the bound at `0` the provider never opens the document —
every read goes live (`provider/internal/provider/listenerviews.go:236-238`) —
while the row still reads it and skips only the age check
(`provider/internal/provider/listener_doctor.go:315-324`). A verified live
same-build listener with a heartbeat inside `GC_REX_LISTENER_STALE_AFTER`
therefore reports `running` even when its valid, current-build document is an
hour old. The document age is still printed as evidence and is not a fault; the
`wedged` cause "older than the reader bound" applies only while a positive bound
is in force (`provider/internal/provider/listener_doctor.go:349-351`).

Every row names the evidence it inspected: the pid and its absolute
`listener.pid` path, whether the pid passed verification (`verified=`), a live
listener of this build kept separate from the build match, the current
`build_id` and `observed` build id, and the absolute paths of
`D/listener/state.json`, `D/listener/heartbeat` and `D/listener/listener.log`,
with the document and heartbeat ages and the log's byte size and bounded last
line. Missing files still print their paths. A non-healthy row also prints the
freshness and idle bounds in force. Document contents are never printed, and the
row is stable and greppable (`state=`, `pid_path=`, `verified=`, `build_id=`,
`observed=`, absolute paths).

`gc-runtime-rex listener --doctor` exits `0` when every city is `running` or
`stopped` (or no city state exists), `1` when any city is `wedged` or
`wrong-build`, and `2` when the state base or a city cannot be read. The check
path is read-only: no signal, no process kill, no write under `D`, and no
listener is created. `--fix` removes `listener.pid`, `heartbeat` and
`listener.log` only for a city with no verified live listener and no readable,
fresh document; it never removes or rewrites `state.json`, never signals a
process, re-runs the classifier after the removal, and a second run removes
nothing. A `--dry-run` lists what it would remove and keeps the provider's exit
code.

#### Tab rules doctor row

The pack registers `rex-gascity-runtime:rex-tab-rules`
(`pack/doctor/rex-tab-rules/`). It runs
`gc-runtime-rex tab-rules --doctor [--city <path>]`, which resolves the city
root the way `start` does (`--city` overrides `GC_EXEC_CITY_PATH`, else
`GC_CITY_PATH`), loads `rex.toml` with the same loader `start` uses, and
prints findings prefixed `rex-tab-rules:`:

- exit `0` — `rex.toml` is absent, or it is valid with no town-capture rule;
- exit `1` — a rule ahead of the catch-all has no `match.env.GC_RIG`
  condition and so captures town starts; `start` still applies it;
- exit `2` — `rex.toml` fails to load (carrying the same loader error text
  `start` warns about), or the city root is unreadable/unusable, or the
  provider cannot be resolved.

The check is read-only: there is no `fix.sh`, because a bad `rex.toml`
belongs to the operator. `run.sh` preserves the provider's exit codes
`0`/`1`/`2` unchanged, matching gc's pack protocol.

#### Which command exposes which codes

The provider and gc use different exit-code contracts, and a wedge must gate
`gc doctor` rather than pass as advice:

- `gc-runtime-rex listener --doctor [--dry-run|--fix]` — the provider. Exits
  `0` when every city is `running`/`stopped`, `1` when any city is `wedged` or
  `wrong-build`, `2` when the state base or a city cannot be read. The provider
  does not report a resolution failure: its binary is what would have to run to
  report it.
- `gc-runtime-rex tab-rules --doctor [--city <path>]` — the provider. Exits
  `0` clean (absent file or valid file with no town-capture rule), `1`
  advisory warning (a rule ahead of the catch-all with no `match.env.GC_RIG`
  condition), `2` load error, unreadable/unusable city root, or bad usage.
- `gc doctor --check rex-gascity-runtime:rex-tab-rules` — the pack check. It
  resolves the cached provider and passes the provider's `0`/`1`/`2` through
  unchanged; a resolution failure exits `2`. There is no `fix.sh`: the check
  is read-only.
- `gc doctor --check rex-gascity-runtime:rex-listener` — the pack check. gc's
  pack protocol is `0` OK, `1` warning, `2` error, and only an error fails the
  run, so `run.sh` maps the provider's fault (`1`) and read error (`2`) onto
  gc's error (`2`): a wedged or wrong-build listener makes `gc doctor` exit
  non-zero. The check never reports the provider's fault as gc's warning. The
  same scripts also exit `2` themselves when they cannot resolve the provider —
  a bare runtime command that is not on `PATH`, a path that is not executable,
  or a cold cache — before any provider command runs; that resolution exit is
  the adapter's, never the provider's. The shipped `pack.toml` sets
  `command = "bin/gc-runtime-rex"`, which contains a separator, so `provider.sh`
  takes the cache branch and never searches `PATH`; the `PATH` message applies
  only when `pack.toml` names a bare command. A cold cache splits by mode:
  `run.sh` exits `2` when no cached binary exists for the pack version, while
  `fix.sh` warms the cache (`doctor/rex-binary/fix.sh`) and exits `2` only if
  the warm-up fails or the binary is still missing after it. Exit `2` alone
  does not establish whether the provider ran: both scripts map every non-zero
  provider exit to `2`, so a provider that ran and failed leaves the same code
  as a resolution failure.

`gc doctor` runs the check script with no arguments and invokes `fix.sh` for a
non-OK result; both scripts apply the same mapping. `docs/listener.md` records
the same distinction under its `The doctor row` heading.

`gc doctor --fix` does not reach that removal for a stopped city. gc runs the
check first and dispatches a pack's fix script only when the check returns
non-OK (`gascity internal/doctor/doctor.go:121`), and a stopped city -- the only
city a cleanup targets -- is OK and exits 0. The explicit cleanup is
`sh pack/doctor/rex-listener/cleanup.sh`, which runs the same bounded removal
directly; the dry-run output names it.

A devel build with no `version+revision` identity starts no listener and trusts
none, so every city reports `stopped`/not applicable with a note that the
provider has no build identity, exit `0`; it is never `wrong-build`. Switching
the spawner off is not a state of its own: it stops new starts and heartbeat
touches only, so a live same-build listener it leaves running still reports
`running`, and no row carries a spawn-disabled note.

#### Version match

gc resolves and handshakes the provider but never compares the binary it
installed against the version the pack declares, so a pack upgrade that leaves
an older `gc-runtime-rex` on `PATH` shows up only as an opaque runtime error.
The check closes that gap: the provider answers the `version` op with one JSON
line carrying the module version and VCS revision it was built from —

```json
{"module":"github.com/docbobo/rex-gascity","version":"0.1.0","revision":"e6f743b8b2a0"}
```

A clean build omits `modified`, and a build with no VCS revision omits
`revision`; the provider prints only the fields it resolved. The check
compares that `version` against the `[pack] version` in
`pack.toml`. The semantics are:

- **Match (exit 0)**: the reported version equals the declared version after a
  leading `v` and any `+build-metadata` suffix are stripped, so a tagged
  `v2026.11.08` and an `-ldflags`-stamped `2026.11.08` both match `version = "2026.11.08"`.
- **Mismatch (exit 2)**: a determined version that differs, with a remediation
  naming the pack's version.
- **Undeterminable (exit 1)**: the provider reports no version or has no
  `version` op. This is the no-VCS/no-module-info case: the toolchain embeds
  the placeholder `(devel)`, which the provider reports as an empty version. A
  bare local `go install` from a Git checkout is not this case — it reports a
  module pseudo-version and so is a determined mismatch (exit 2). The binary
  still handshakes, so this warns rather than errors.
- **Local and dirty builds**: `make build` and `make install` stamp the pack's
  version with `-ldflags "-X main.buildVersion=<version>"`, so a build from
  this repository matches. A `go install` from an untagged tree reports a
  module pseudo-version, which does not match the declared release and so
  errors; a build from a modified tree reports `"modified":true` and, when its
  version still matches, passes with a note.
- **No declared version**: when `pack.toml` has no `[pack] version`, the check
  has nothing to compare against, so it skips the comparison and reports only
  the handshake result.

## Protocol and Capabilities

`gc-runtime-rex protocol` returns the RPP v0 handshake:

```json
{"version":0,"locality":"local","capabilities":["report-attachment","report-activity","idle-boundary","carrier.ops","input-outcome","observe.v1","city-scoped","proc.provision","proc.launch"]}
```

- **Locality**: `"locality":"local"` states that Rex boxes run on the
  controller host under the same user. The server is a unix socket under the
  controller's `Application Support`, and state is a local spool. gc reads the
  field through `ProtocolInfo.DeclaresLocal` (`internal/runtime/protocol.go:213-233`).
  An absent or other value means remote, and `sessionRuntimeIsRemote`
  (`cmd/gc/storage_verb_exclusion.go:314`) then refuses a storage split without
  `--force=remote-runtime`. The declaration is a statement of deployment fact.
  A provider pointed at a remote Rex server through a tunnel would make it
  false.
- **Declared capabilities**: `report-attachment` (`is-attached`), `report-activity` (`get-last-activity`), `idle-boundary` (`idle`), `carrier.ops` (the five session ops gc drives instead of exec) and `input-outcome` (the typed exit-80 words on driving ops; gc 1.5.1 ignores it and reads a refusal as a plain error, a gc at `544beb8d6` (#9137, post-`v1.5.1`) reads the word and refunds a `busy` nudge), plus `observe.v1` (the reconciler-v2 profile: `observe`, `inventory`, `kill-object` and `fresh_only`) and `city-scoped` (real per-city state isolation).
- **Split launch**: `proc.provision` and `proc.launch` (ADR-0052).
- **Capabilities not declared**: `proc.exec`, `proc.stream`,
  `tty.attach`, and `fs.host`. `fs.host` adds work-dir staging rules the
  provider does not implement. Locality alone states the deployment fact.

Implemented RPP operations: `protocol`, `start`, `provision`, `launch`, `stop`, `attach`, `is-running`, `interrupt`, `nudge`, `send-keys`, `clear-scrollback`, `process-alive`, `peek`, `list-running`, `get-last-activity`, `idle`, `program-status`, `is-attached`, `set-meta`, `get-meta`, `remove-meta`, `observe`, `inventory`, `kill-object`, `server-stop`.

`server-stop` is registered but `server-lifecycle` stays undeclared. The op stops only the Rex server the city owns, named by the ownership record `<state-dir>/rex-server.json` (`state_dir`, `instance_id`, `pid`, plus an optional `endpoint`): it checks the pid is live, then sends `SIGTERM`, Rex's clean session-save stop (ADR-0026). The state migration also reads `endpoint` to address that city's own server; a record with no `endpoint` leaves the city's live-label step pending instead of probing another server. Without the record it answers exit 2, the unknown-op refusal it gave before registration, so the shared user server is never signalled. The token stays undeclared until the supervision change that writes the record lands: a declared token makes gc run `server-stop` on every `gc stop`, including a city on the shared server, where the refusal would be a teardown failure. `gc 1.5.1` ignores the token either way.

Two of these are Rex-only, and `docs/REX-CONTRACT.md` §9 has their contract:

- `idle <name>` (GCREX-63) answers one word, `idle`, `busy` or `indeterminate`, from the pane's `program_status` and screen. It is gated by `idle-boundary`. A failed read exits 1 and is never `idle`.
- `program-status <name>` (GCREX-64) answers one JSON line with the judged OSC 7501 reading: `validity` (`valid`, `not_armed`, `exited`) and, when valid, `state` and `kind`. No token gates it. It stays inert until gc's exec backend reads a `ProgramStatusProvider`.

## Identity Mapping

Gas City sessions map onto the three-level Rex hierarchy. Every generated
label carries a bracketed kind tag; the name after it is the identity.

| Gas City | Rex | Label / Rule |
|---|---|---|
| City | Session | `[city] <city>` (one Rex session per city namespace); the pre-tag `gc:<city>` is still accepted |
| Rig | Tab (window) | Chosen by the city's `rex.toml` tab rules; the embedded defaults are `[rig] <GC_RIG>` whenever `GC_RIG` is non-empty and `[city] <pin>` otherwise (`[city] Gas City` when no pin is set). The pane label never decides the tab; see [Tab rules](#tab-rules-rextoml) |
| Agent | Pane (block) | `[<agent>] (<session>)`; the agent is the agent part of `GC_TEMPLATE` (else `GC_ALIAS`, then `GC_AGENT`, then the `BEADS_ACTOR` segment after the first `/`). An unaliased pool seat whose session name verifies as `<agent>-<bead id>` gets `[<agent>] (#<bead id>) #<session id>`; every other session keeps the long `(<GC_SESSION_NAME>)` form, and a town-level start keeps `[<agent>] (<name>)`. A start with no resolvable agent keeps the bare session name |

- The bracketed text names the kind of identity that follows; only a pane with
  no agent identity stays bare (`mayor`, `shell`). One parenthesis rule serves
  all three levels: the contents of `(...)` are the identity.
- Starting an agent opens the tab its evaluated tab rule names (see
[Tab rules](#tab-rules-rextoml)); with no `rex.toml` the embedded defaults
reproduce the earlier mapping: a start env carrying `GC_RIG` joins
`[rig] <GC_RIG>` even when the runtime name has no `--` (a wisp instance
`gc__implementation-worker-mc-wisp-s5gax5`), and a start with no `GC_RIG`
and a town-level name opens the city pin tab (`[city] my-city`), or
`[city] Gas City` when the process has no pin. A rig-shaped name with empty
`GC_RIG` now takes the town tab for new starts (ADR-0053).
- Session names are unchanged; the session *label* gains the tag. A pane label
  is display-only (see below).
- The pane label is `"[<agent>] (<suffix>)"` (GCREX-5qel, gcrex-7n06r):
  - R1 town-level start (no `GC_RIG`) is `[<agent>] (<name>)`, with the
    session name in the parentheses and no display tail;
  - R2 rig-scoped agent prefix is the agent part of `GC_TEMPLATE`
    (`path.Base`): `gc.implementation-worker`, `core.control-dispatcher`.
    When `GC_TEMPLATE` is absent it falls back to `GC_ALIAS`, then
    `GC_AGENT`, then the `BEADS_ACTOR` segment after the first `/`;
  - R3 suffix: an unaliased pool/ephemeral seat whose session name verifies as
    `Sanitize(agent)+"-"+bead id` reads
    `[<agent>] (#<bead id>) #<session id>` — the `#` inside the parentheses
    marks the pool identity, and the trailing `#<session id>` is display-only;
    a named/aliased session, or any name the env cannot verify, uses the whole
    `GC_SESSION_NAME` in the parentheses, escaped with one `\` when the name
    itself starts with `#` (see below). The suffix candidate is the bead id
    from `GC_AGENT` (a value containing `/` or `.` is a qualified agent, never
    a bead id), else `GC_SESSION_ID`; a seat with neither falls back to the
    template's agent part and the verification fails, so it gets the long form;
  - R4 a pane with no gc env (started by hand, `shell`) is never relabelled.

  A blank session name or agent keeps the name-derived label, and an
  over-long label is clamped to 128 runes. The two forms shorten differently.
  The pool form drops its display-only `#<session id>` tail first, keeping
  `[<agent>] (#<bead id>)`, and never cuts the agent: if the marked identity
  does not fit, the long form takes over. The long and town forms keep the
  identity and cut the agent with `…` to fit, first with the display tail and
  then without it; only a suffix that cannot fit at all falls back to the bare
  session name. A cut agent ends in `…` (`paneLabelShortened`), so the cut
  stays visible.
- How a short label is verified: gc's pool runtime name is
  `Sanitize(path.Base(GC_TEMPLATE)) + "-" + beadID` (`PoolSessionName`,
  `cmd/gc/pool_session_name.go` at v1.5.1), with `Sanitize` mapping `/` to
  `--` and `.` to `__` (`internal/agent/session_name.go`). Before emitting the
  pool form the provider asserts `Sanitize(agent)+"-"+suffix ==
  GC_SESSION_NAME`; when that fails (gc has changed its name shape before) it
  emits the long `"[<agent>] (<GC_SESSION_NAME>)"` form rather than a guess.
  The candidate suffix is only tried: without `GC_AGENT` and `GC_SESSION_ID`
  the fallback candidate is the template's agent part, so the check fails and
  the long form is emitted.
  Discovery applies the same rule (`identityMatch`): the marked short form
  (tagged `[agent] (#<bead id>)` or the legacy untagged `agent (#<bead id>)`)
  names session `n` when its identity is exactly
  `Sanitize(agent)+"-"+bead id`; an unmarked suffix names only the session
  whose complete name equals the parentheses. The marker is what keeps a
  label to one session: without it `[worker] (seat)` would name both the town
  session `seat` and the pool seat `worker-seat`. Shortening the agent keeps
  the identity — the parenthesis survives the cut — and the trailing `#` tail
  is display-only: it is never compared, so it alone never names a session.
  A complete session name that itself starts with `#` is escaped in the
  suffix: `[worker] (\#seat)` names the session `#seat`, while
  `[worker] (#seat)` keeps naming only the pool seat `worker-seat`. The
  writer puts one `\` in front of a name that starts with `#` or with `\`
  itself, and the reader strips exactly one and never treats an escaped
  suffix as a pool identity, so one label still decodes to one session. The
  escape is part of the suffix, so it survives shortening and the 128-rune
  clamp the same way the name does. This is what lets a rig-scoped `#seat`
  keep a name-bearing label: a record-less scan cannot derive the rig tab
  (`[rig] Indigo`) from the name, so the pane must still answer to it.
- The launch label, the discovery hint and the recorded label all come from the same pool-routing-projected env (`launch.Project`), the one the pane itself runs with. Deriving the launch label from the pre-projection env would disagree with the hint whenever routing rewrites `BEADS_ACTOR`, and a restart with the sidecar record lost would launch a duplicate pane.
- With no sidecar record and no start env (`is-running`, `stop`), the fallback scan accepts a pane label whose parenthesised suffix names the session — the long `(<GC_SESSION_NAME>)` form (its suffix escaped with one `\` when the name starts with `#`), or the verified pool short form `Sanitize(agent)+"-"+bead id == name` (written `#<bead id>`) — as well as the exact name-derived label, so a live pane is found without any start env. A shortened short form names nobody: such a pane is left alone rather than risking another session's stop.
- A pane started by a build before GCREX-72 still sits in a tab labelled `__town` or the bare rig name (`Indigo`). Resolution, discovery and `start` accept that label for a record with no stored tab label or a scan that finds no derived one, so an upgrade reuses the live pane instead of opening a second tab. A record that carries a stored tab label is scanned in that tab alone: the same pane label in another tab is a different binding, never an adoption. New tabs always use the labels above.
- Starting more agents in the same rig splits panes into that rig's existing tab. Each new pane splits the largest-area pane along its longer axis (horizontal when width >= height, else vertical) at 50%, so panes stay balanced. If the layout has no usable geometry, it falls back to splitting the first block horizontally.
- `stop` closes only the city-owned agent block (`rex block close`). Closing the last pane in a tab removes that tab automatically in Rex. Teardown never stops the shared Rex server and never destroys a session: the live probe hit the plan's approved skip branch because the Rex app is listed on every session of the shared server, so the empty canonical `[city] <city>` shell stays listed and the next `StartNew` reuses it (`docs/REX-CONTRACT.md` §12).

### Rig from the start config

gc 1.5.1 starts pool and wisp instances under a runtime name that carries no
`--` (`pi-mc-wisp-ybq1`, `core__control-dispatcher-mc-wisp-6znw`); the rig
arrives out of band in the start config `env` as `GC_RIG`.

The provider's embedded default tab rules (used when the city has no `rex.toml`) reproduce
the fixed mapping:

- a non-empty `GC_RIG` wins regardless of the name shape: `[rig] <GC_RIG>`,
  including a town-level name with no `--`;
- with no `GC_RIG`, the catch-all uses the town label: `[city] <pin>`, or
  `[city] Gas City` when no pin is set. A rig-shaped name (`<rig>--<agent>`)
  with empty `GC_RIG` therefore takes the town tab for new starts
  (ADR-0053); the legacy name-derived `[rig] <rig>` reader stays for stored
  records.

A city `rex.toml` overrides these defaults for new starts; see
[Tab rules](#tab-rules-rextoml).

Every generated label is clamped to Rex's 128-character limit, except the
canonical session label: `[city] <city>` keeps the city identity whole, because
two long city names that shared a truncated label would fold into one Rex
session.

The pane label is `[<agent>] (<suffix>)` for a rig-scoped session, with the
agent resolved from `GC_TEMPLATE` (agent part) → `GC_ALIAS` → `GC_AGENT` → the
`BEADS_ACTOR` segment after the first `/`. An unaliased pool seat whose name
verifies as `Sanitize(agent)+"-"+bead id` gets the marked short
`[<agent>] (#<bead id>)` suffix; every other session keeps
`[<agent>] (<GC_SESSION_NAME>)`. A blank session name or agent keeps the
name-derived label, and an over-long label is clamped as described above. A
shortened agent ends in `…`, and that marked label names no session.
`GC_SESSION_NAME` is load-bearing for the long label.

At `start` the provider records the pane's binding under the runtime name it
was started with, plus rig-qualified aliases derived from the start config
(`Sanitize` maps `/` to `--` and `.` to `__`):

- `Sanitize(GC_TEMPLATE)` when `GC_TEMPLATE` is non-empty (for example
  `my-project--pi`, `my-project--core__control-dispatcher`);
- `Sanitize(GC_ALIAS)` when `GC_ALIAS` is non-empty (usually the same as the
  template alias);
- `Sanitize(GC_AGENT)` when `GC_AGENT` is qualified (contains `/` or `.`);
- `Sanitize(GC_RIG + "/" + name)` when `GC_RIG` is non-empty and the start
  name is town-level (no `--`, for example `my-project--pi-mc-wisp-ybq1`).

Empty names and duplicates are dropped; each alias points at the same pane as
the primary binding.

`IsRunning`, `Stop`, `ClearScrollback`, `PeekLines`, `Binding`, and the metadata ops
resolve through those aliases and through the gc session ID a binding claims.
At `start` the start config's `GC_SESSION_ID` is stored on the binding as
`ClaimSessionID` (`provider/internal/provider/provider.go:619`,
`provider/internal/provider/identity.go:85`), and every binding lookup answers
when that field equals the requested name
(`provider/internal/provider/stores.go:150`,
`provider/internal/provider/binding.go:387`). That lets gc address a running
session by its session bead id without a live label scan. The claimed-ID match
applies only when the binding has a recorded claim: a legacy binding, or one
started without `GC_SESSION_ID`, carries no `ClaimSessionID` and resolves only
by its primary name and aliases; an empty claim id matches no non-empty name.
`ListRunning(prefix)` does not match claimed session IDs; it matches primary
names and aliases only. `IsRunning` is true when the name is the primary
binding, an alias, or the claimed session ID of any live primary binding that
answers to it.
`ListRunning(prefix)` emits a live primary name when it matches the prefix,
plus each matching alias when the prefix is non-empty, sorted and deduped. This
is what lets gc's rig-qualified probes (`is-running
my-project--core__control-dispatcher`, `list-running my-project--pi-`) resolve
to live instances. The empty prefix deliberately lists primary names only:
gc's adoption barrier and dead-session reconciler treat every name returned by
`list-running` as a real session, so emitting an alias there would mint a
phantom orphan session bead.

Bindings written before this change (or without a start-config env) carry no
stored aliases and keep resolving by the derived tab label (the town label for
town-level names, `[rig] <rig>` or the legacy `Rig: <rig>` from the name split
otherwise) and the pane label.

### Tab rules (`rex.toml`)

A city can place a start's pane in a chosen tab by declaring ordered
`[[tab_rule]]` tables in `<city root>/rex.toml`, beside `city.toml`
(ADR-0053). The provider reads the file fresh on every `start`; nothing is
cached across starts. A rule edit moves no running pane and relabels no live
tab: the new rules apply to the next start of each agent (REQ-014).

Grammar:

```toml
[[tab_rule]]
match.name = 'crew-.*'            # regexp on the start name
match.city = 'my-city'            # regexp on the resolved city name
match.env.GC_TEMPLATE = '/crew$'  # regexp on a GC_* start-env key
tab = 'crew'                      # template: {name}, {city}, {env.GC_*}
```

- Every condition in a rule must hold; an absent condition is ignored, and a
  rule with no conditions is the catch-all.
- `match.name`, `match.city` and `match.env.*` values are Go regexps
  (unanchored unless written so).
- `match.env` keys must start with `GC_`; `GC_INSTANCE_TOKEN` is never
  readable by a rule.
- `tab` is required. Placeholders are `{name}` (the start name), `{city}`
  (the resolved city name; `match.city` and `{city}` share the same value,
  including the `Gas City` fallback when no city pin is present) and
  `{env.<KEY>}` for an allowed `GC_*` key. An unknown, malformed or
  unclosed placeholder is a load error.
- Unknown keys, a bad regexp, a missing `tab`, a disallowed env key or
  placeholder, and a rule after the catch-all are load errors.

Evaluation order:

1. City rules in file order.
2. The embedded defaults: `match.env.GC_RIG = '.+'` → `[rig] {env.GC_RIG}`,
   then a catch-all → `[city] {city}`.
3. The first matching rule whose render is non-empty wins; an empty render is
   a non-match and evaluation continues. An unset start-env key reads as
   `""`.
4. The winning label is clamped to Rex's 128-rune limit
   (`clampRexLabel`); the empty-render check runs on the unclamped render, so
   clamping never turns a match into a skip.
5. A winning catch-all makes the label the town tab, which is placed first
   when the tab is created.

The embedded defaults reproduce the earlier fixed mapping for new starts,
except the ADR-0053 empty-`GC_RIG` case: a rig-shaped name with empty
`GC_RIG` (for example `Indigo--dog-1`, with a directory that is not a
configured rig) now takes the town tab for new starts. No stored record or
live window is relabelled; the pre-tag readers keep reading old labels (see
[State version and the migration](#state-version-and-the-migration)).

`start` evaluates the rules once during planning and stores the resulting tab
on the binding (`Binding.TabLabel`). Later operations (`stop`,
`is-running`, `peek-lines`, ...) use that stored tab, so editing
`rex.toml` never moves or renames a live pane. When a binding exists, its
stored tab is the only tab searched.

When no binding exists, `start` scans the evaluated tab first and then every
tab for the pane identity, so a pane left in a tab an earlier rule chose is
found and reused, and its window label is adopted into the new binding.

A missing `rex.toml` means the embedded defaults with no warning. Any other
load error falls back to the embedded defaults for that start and warns once
through the provider warning sink (`p.warnf` / `WithWarnings`):

```text
start <name>: rex.toml: <error>; using embedded tab rules
```

The migration exemption: the tagged-labels step loads the city's `rex.toml`
with the same loader and keeps a stored or live tab label that any city rule or
embedded default can produce; pre-tag labels no rule can produce
(`__town`, `Rig: <rig>`, the bare rig name) still convert. Each migrated
city's rules come from that city's own root: the step resolves the city name
through gc's supervisor registry (`$GC_HOME/cities.toml`, default
`~/.gc/cities.toml`), falling back to `GC_EXEC_CITY_PATH` or
`GC_CITY_PATH` only when that path names the city (by its basename or the
process city pin), so one city's rules are never applied to another city in
the same migration walk. Match conditions
are ignored for the exemption, conservatively: if any start could have
rendered the label under a configured rule, the migration must not rename it.
A load error during migration falls back to the embedded defaults and adds a
step warning instead of failing the step. The migration never applies rules to
choose a new label; it only asks whether a stored label is already canonical
(REQ-009, REQ-014).

The pack registers the doctor row `rex-gascity-runtime:rex-tab-rules`
(`pack/doctor/rex-tab-rules/`), which runs
`gc-runtime-rex tab-rules --doctor [--city <path>]`: see
[Tab rules doctor row](#tab-rules-doctor-row).

## State version and the migration

State is versioned per city at `<state base>/<city>/format-version`, and the
current version is 2. A city at version 2 has no fallback state directory left
to merge and no session, tab, pane or binding record still carrying a pre-tag
label.

Builds before the bracketed kind tags (ADR-0022) wrote `gc:<city>` session
labels, `Rig: <rig>` tab labels and untagged pane labels `<agent> (<identity>)`.
Some cities also keep their state under a fallback directory name (`default`, or
the city name a caller inferred from its cwd) instead of the pinned one. Both
spellings are read, so a pre-tag city keeps working until someone looks.

The provider advances a city one ordered step at a time:

1. **merge fallback state** — a fallback directory that names the city is
   merged into the city's pinned directory. The city's ownership record
   (`rex-server.json`) is carried first, before any obstruction can block the
   merge, so the address of the server whose state moves is settled at the
   pinned dir even while the source waits for a person: the record keeps its
   instance id, pid and endpoint and only `state_dir` is rewritten to the dir
   the state moved to. A destination record is canonical and is not
   overwritten only when it decodes and names the destination dir: a record
   naming another dir is one `ServerAddressIn` refuses, so retiring the source
   for it would finish the merge with no server the city can resolve. A
   destination record that is a symbolic link is an obstruction that blocks the
   merge and keeps the source, because the readable check follows the link and
   would accept a link to the very source file the merge then retires. Such a
   destination record, like a source record that does not decode, is not a
   regular file (a directory or FIFO named `rex-server.json`), or names another
   state dir, is a manual step that keeps the source record and blocks the
   merge. The source record's own `state_dir` is settled first, before the
   destination is consulted: a source record naming a third dir is the only
   pointer to that dir's server, so it blocks the merge even when the
   destination already holds a usable record. Only an absent entry is no record: a non-regular entry is read as a
   marker the merge reports, because treating it as absent would move the
   bindings and leave a source that no longer identifies the city. The source
   copy is retired only when the merge finishes. A record filename present in both
   directories is a canonical-copy conflict: the destination copy wins and the
   source entry is retired, so a completed merge leaves no source behind to
   replay. Only a regular file that decodes to a record naming its identity is
   a destination copy: a binding must name its session, window, bound pane and
   session label and match its filename, an activity record must name its pane
   incarnation, and a
   metadata entry is a session-keyed directory, so a plain file there is never
   a copy. A symbolic link, a directory, a FIFO, an unreadable entry, or one
   that decodes to an empty record is an obstruction, so the step blocks and
   the source stays for a retry. A zero-byte, truncated or bare `null` record
   opens fine, so the readable check is not enough on its own. A destination
   store directory that links to the source store is an obstruction too,
   because the two paths then name one store and retiring a leaf would delete
   the shared file. When both directories carry a readable version marker, the
   merge is
   refused and reported as a manual step instead of guessed: reconcile the two
   directories by hand, even when their
   marker values match. A source whose marker cannot be read is a different
   case: that source is left in place and reported, while other sources may
   already have transferred into the destination; the city stays at the version
   before this step, so the merge is planned again once the source marker is
   removed. Correcting an unreadable source marker to a readable value instead
   creates the two-marker case when the destination is also marked; reconcile
   both directories by hand then. A city whose marker is already past this step
   still inspects fallback dirs: pending source records replay the steps from the
   merge, and the marker is lowered first so an interrupted tag conversion is
   planned again after the source is gone. A sibling directory whose records
   cannot be read is not ownership evidence: the merge skips it and records a
   warning against the city it was walking, while the walk reports the read
   failure on that sibling's own entry. Nothing is stranded by the skip: once
   the sibling's records are readable and name the city, the next run replans
   the merge even though the marker already passed it. A sibling that carries a
   version marker is the exception: a marker is written only after a dir's own
   steps ran, so it is a real state dir rather than a stray one. A marker whose
   presence cannot even be settled — the stat failed for a reason other than
   absence — counts as marked, because the failure is not proof that the dir is
   a stray one. The city then stays before the merge step and the sibling is
   reported as manual work until it is readable or removed by hand. Advancing past it would leave the city
   marked while the sibling stayed a second marker, and the two-marker rule
   would refuse the merge the run could still have done.
2. **tagged labels** — each binding record whose stored labels are pre-tag is
   rewritten to the tagged spellings, and the live session, tab and pane labels
   are renamed to match. The step reads each city's own server address from
   `<state-dir>/rex-server.json`: a record names the address passed to `rex -S`.
   A record still sitting in a legacy fallback dir that names only this city is
   read too, so the step never probes the shared server while the city's record
   waits to be merged. A city with no ownership record is on the shared server;
   only the process's pinned city substitutes `GC_REX_SERVER`, so an unpinned
   process applies it to no city. A city-owned record that does not name an
   `endpoint` defers the step instead of reading a different server, as does an
   ownership entry that exists but cannot be read (a dangling symlink, a
   non-regular file): the entry is detected without following the link, so only
   a genuinely absent entry takes the shared-server default. A fallback dir
   whose binding records cannot be read is not evidence that the city has no
   record: when that dir also carries an ownership entry, the address stays
   unknown and the step defers, because the hidden entry may be the city's only
   one. A fallback dir with no ownership entry settles nothing and is skipped,
   so a recordless city still takes the shared-server default. A record
   converts all-or-nothing: with no Rex server the record and its live label are
   left untouched and the city stays behind. A record whose live window is gone
   is reported, not rewritten.
   Before a live pane is retagged it must sit in the record's window and carry a
   label that names the record's session (or exactly the label the record
   stores); a pane that names another session is a manual step, because copying
   its label into the record would make the Binder accept a pane it rejects.
   The step loads each city's own `rex.toml` (its root resolved per city;
   see the migration exemption above) with the tab-rules loader and exempts
   a stored or live tab label that any city rule or embedded default can
   produce (match conditions are ignored, conservatively): such a label is
   already canonical and is not renamed. Pre-tag labels no rule can produce
   still convert. A load error falls back to the embedded defaults and adds a
   step warning instead of failing the step. The migration never applies rules
   to choose a new label (REQ-009, REQ-014).

After a city's steps succeed the runner writes its `format-version`, so the next
run skips it. A step is idempotent: a second run finds nothing to do. The walk
advances each city independently, so a stalled Rex server leaves only that city
behind; the others reach the current version in the same run.

The provider answers `gc-runtime-rex migrate --doctor [--dry-run]`. The dry run
is read-only and reports, per city, the step it would apply next and whether it
can; `--doctor` applies. A manual step goes to stderr and keeps the exit code
non-zero. The walk trusts a directory name only when it round-trips through the
state-name encoding, and leaves an empty stray directory (a leftover fake test
city) alone: writing a marker into it would invent state. A `bindings`
directory that is missing or empty is absence for a city without a
`format-version` marker, and a missing one stays valid for a marker-only city.
Any other read error (for example, `bindings` is a regular file, or permission
denied) is reported against that city as a failed entry, whether or not the
directory carries a marker: the marker settles whether the city exists, not
whether its records can be inspected, so a city already at the newest version
with an unreadable store is a failed entry instead of an empty success. The
legacy `default` directory is always inspected as a possible source of another
city's records, so it does not go through that absence check.

The pack registers this as the `rex-gascity-runtime:rex-state-migrations` doctor
check (`pack/doctor/rex-state-migrations/`). It is a warning (exit 1) while any
city is behind or left a manual step, and an error (exit 2) only when the
provider cannot be resolved or the state cannot be read. `gc doctor --fix`
advances every city. Nothing migrates automatically, because renaming live
labels is not something a session start should do. The decision, and why the
pre-tag readers stay until the city is migrated, is
[ADR-0030](adr/0030-state-migrates-per-city-through-versioned-steps.md).

## Sidecar State and Environment Variables

Because RPP invokes `gc-runtime-rex` as a short-lived process per operation, pane bindings, activity observations, and session metadata are stored on disk per city.

### State Directory Resolution

Base directory precedence:

1. `$GC_REX_STATE_DIR` (if non-empty)
2. `$XDG_STATE_HOME/rex-gascity` (if `XDG_STATE_HOME` is set)
3. `~/.local/state/rex-gascity`

Within that base directory, each city uses `<base>/<encoded-city>/` (percent-encoded so distinct city names always map to distinct directories, including on case-insensitive filesystems such as macOS APFS: only `a-z`, `0-9` and `-` stay literal, and every other byte, including uppercase letters, becomes `%XX`), containing `bindings/`, `activity/`, `meta/`, an optional `rex-server.json` ownership record for `server-stop` and the city's own Rex endpoint, and an
`flock` file `lock`. Starts and stops also take a per-name flock under
`locks/<name>.lock`, and the launch takes a per-rig flock under
`locks/tab-<rig>.lock`; those serialize one name (or one shared tab) without
holding the city-wide `lock` across a hook or the blocking launch.

The dispatcher resolves one canonical namespace and, when needed, reads a small
ordered set of legacy namespaces:

- **Canonical:** gc's per-op city name `$GC_EXEC_CITY_NAME`, else
  `basename($GC_EXEC_CITY_PATH)` (GCREX-71), else `$GC_REX_CITY`, else
  `"default"`. New sessions, new bindings, metadata writes and the state lock
  use this namespace. gc's two variables outrank the provider's own pin,
  because gc sets them on every op it runs the provider for.
- **Read set:** the canonical namespace first, then `basename($GC_CITY_PATH)`
  and `$GC_CITY` when they differ. Reads fall back through the set in order;
  deletes cover every directory. A record written by an older build (or by a
  caller that carried `GC_CITY_PATH`) therefore still resolves.
- **Unpinned discovery (GCREX-35):** when no city pin is set, the read set
  also includes the sibling city state directories under the same base. Each
  directory name is decoded (the inverse of the percent encoding) and only a
  name that re-encodes to the same directory is trusted; duplicates of an
  existing candidate are skipped and the rest are sorted after the env-derived
  entries. This is what lets the gc CLI fallback provider — invoked with none
  of `GC_EXEC_CITY_NAME`, `GC_EXEC_CITY_PATH`, `GC_REX_CITY`, `GC_CITY_PATH` or
  `GC_CITY` at all — resolve a binding the pinned controller wrote. Discovery
  only widens reads: a live pane still has to revalidate against its
  `[city] <city>` Rex session, so a dead city's record is never reported as
  running. The relaxation is that an unpinned caller cannot
  name a city, so if two live cities hold the same session name, the name
  resolves in read-set order (canonical `default`, then env fallbacks, then
  sorted siblings). Pin a caller with `GC_REX_CITY` to keep it isolated.
- **Pinned:** when a city pin is set (`GC_EXEC_CITY_NAME`,
  `GC_EXEC_CITY_PATH` or `GC_REX_CITY`) the read set is exactly that one
  namespace, so cities pinned to different values never cross-resolve and
  pinned callers never read sibling directories.

### City Namespace Resolution

RPP v0 passes no city identifier on argv or stdin, and the exec runtime provider
passes the caller's environment through unchanged. The controller, session
processes and the nudge poller therefore see different incidental `GC_CITY*`
values for the same city. To keep the provider from disagreeing with itself,
the canonical namespace is caller-independent:

1. `$GC_EXEC_CITY_NAME` when set (gc's name for the city it serves)
2. `basename($GC_EXEC_CITY_PATH)` when the name is absent and that path names a
   directory (gc edge sets both on every op)
3. `$GC_REX_CITY` when set (the provider's own pin, for running outside gc)
4. `"default"` otherwise

The pin is a city **name**, never a path: gc's absolute
`GC_EXEC_CITY_PATH` names the city by its last path component, so the Rex
session label stays `[city] my-city` and a city's sidecar state stays in one
namespace. Using the raw path as the pin made the label `[city] /Users/…/my-city`
and split the state the moment gc started setting the variable (GCREX-71).

`basename($GC_CITY_PATH)` and `$GC_CITY` do **not** select the canonical store;
they are only additional read namespaces for records written by earlier
versions.

An unpinned caller additionally discovers the city pins that share its state
base: sibling directories are decoded back to city names and appended to the
read set (GCREX-35). Without this, a `GC_REX_CITY`-pinned controller writes its
bindings under e.g. `my-city/`, while a shell with no city env resolves only
`default/` and every lookup answers "not running" for a live pane. The fix is
provider-side because gc's CLI fallback provider invocation carries no city
environment at all; the provider has to find the pin, and revalidation keeps
the widened read honest.

### Environment Knobs

| Variable | Default | Purpose |
|---|---|---|
| `GC_REX_BIN` | `rex` (resolved via `PATH`) | Path or name of the `rex` CLI binary used by the provider |
| `GC_EXEC_CITY_NAME` | unset | gc's per-op city name; pins the canonical city namespace (highest precedence) |
| `GC_EXEC_CITY_PATH` | unset | gc's per-op city path; names the city by its last path component when `GC_EXEC_CITY_NAME` is unset |
| `GC_REX_CITY` | `"default"` | Pins the canonical city namespace for the `[city] <city>` Rex session label and sidecar state subdirectory; also removes all fallback read namespaces |
| `GC_REX_STATE_DIR` | `$XDG_STATE_HOME/rex-gascity` or `~/.local/state/rex-gascity` | Overrides the base directory for per-city sidecar state |
| `GC_REX_LISTENER_SPAWN` | on | `0`, `false` or `off` (case-insensitive) stops the provider from starting the per-city listener and from touching the heartbeat; it does not stop a listener already running or reject its document, so use `GC_REX_LISTENER_MAX_AGE=0` to force reads live |
| `GC_REX_LISTENER_MAX_AGE` | `3s` | How old a `published_at` the provider accepts from the listener document; a Go duration or bare seconds, and `0` disables serving from the document so every read goes live |
| `GC_REX_LISTENER_SCRIPT` | `$GC_PACK_DIR/listener/listener.lua` | Explicit path of the listener script to start |
| `GC_REX_LISTENER_STALE_AFTER` | `600` | Idle seconds handed to a started listener before it exits; clamped to `[60, 86400]` |

### Start-config `GC_*` environment

RPP `start` carries the launch config as JSON on stdin, including an `env` map.
gc 1.5.1 ships every managed-session variable there. The provider's durable
contract is exactly four of them: `GC_RIG`, `GC_TEMPLATE`, `GC_ALIAS`, and
`GC_AGENT` (used to derive the tab and the aliases above). The rest are
incidental to the provider and are applied to the launched process unchanged
(GCREX-10). Empty values in the start-config env are applied as unset
(`env -u KEY`) at the launch boundary, matching RPP and gc's tmux adapter. An
omitted `env` is the same as an empty one: the provider normalizes the projected
env to an empty map, so a fresh start resolves against the labels the name
implies instead of a stale record's labels and does not launch a duplicate.

For an unaliased pool or demand seat the provider keeps `GC_ALIAS` empty and
routes the seat's **work-query agent identity** back to `GC_TEMPLATE` by setting
`BEADS_ACTOR` to the template. `GC_AGENT`, `GC_SESSION_ID`, the tokens and the
caller's map are untouched, and the empty `GC_ALIAS` is emitted as
`env -u GC_ALIAS` at the launch boundary. The pane still answers to the template
name: the template is recorded as a binding alias independently of `GC_ALIAS`.

Two gc 1.5.1 behaviours make this the shape that works, and a live city run
proved both (see GCREX-32 notes):

- **A blank `GC_ALIAS` alone cannot discover the routed step.** gc's hook
  resolves the work-query agent from `firstNonEmpty(GC_ALIAS, BEADS_ACTOR,
  GC_AGENT, GC_SESSION_NAME)` (`hookSessionAgentForQuery`,
  `cmd/gc/cmd_hook.go:818`), and `hookWorkQueryStores`
  (`cmd/gc/hook_cross_store.go:107`) resolves the rig from that agent. gc ships
  `GC_ALIAS` empty and `GC_AGENT`/`BEADS_ACTOR` as the session bead id, so the
  query runs against an identity that resolves to no rig and never reads the
  store the routed step lives in (gastownhall/gascity#5716). With `GC_ALIAS`
  empty and `BEADS_ACTOR` set to the template the query reads the rig and city
  stores and finds the step.
- **`GC_ALIAS` must stay empty for the claim.** gc's claim writer
  `hookClaimAssigneeIdentity` (`cmd/gc/cmd_hook.go:866`) records a claim under
  `alias` first, so a synthesized `GC_ALIAS` makes every slot claim under one
  shared string that no open session bead answers to. A second seat then adopts
  the first's `in_progress` bead
  (`hookClaimExistingAssignment`/`certifyHookAdoption`,
  `cmd/gc/cmd_hook_claim.go:472-477`), and `releaseOrphanedPoolAssignments`
  (`cmd/gc/pool_session_name.go:211`) reopens the claim, respawning the pool so
  a duplicate seat can close the shared step and drain the real worker mid-edit
  (the GCREX-18 deviation). With `GC_ALIAS` empty the claim is recorded under
  `GC_SESSION_ID`, the concrete session bead id, which a live session answers to
  (`sessionBeadAssigneeIdentities`, `cmd/gc/pool_session_name.go:29`) and which
  every slot holds its own copy of, so seats single-flight.

On `stop`, if the pane's work dir is a git work tree with modified tracked
files, the provider writes `<state dir>/diagnostics/<name>.json` naming the
worker, its aliases, its `GC_SESSION_ID`, the changed files and the file edited
last. Untracked files are ignored. The check runs before the pane is closed (or
from the stored binding when the pane is already gone), and git runs with
`GIT_OPTIONAL_LOCKS=0` so it never takes the index lock. This leaves a trace
when gc drains a worker that still held edits. It is best effort: both git calls
share one 3 s budget, every error is swallowed, and a clean tree, a non-git dir,
or an unset state dir writes nothing and never affects `stop`.
The full inventory (meaning, when set, durable vs incidental) and the observed
RPP session-name forms are in `docs/REX-CONTRACT.md` §13.

### Diagnostics writers

Every artifact under `<state dir>/diagnostics/` is written through
`Provider.diagnostic`, which owns one path rule for all four callers. It does
nothing when the canonical state directory is empty, sanitizes the binding name
by replacing every character outside `A-Za-z0-9._-` with `_`, and writes
`<state dir>/diagnostics/<name><suffix>`. Write errors are ignored: the writer
is best effort and never changes a delivery, start or stop result.

### Startup timing diagnostic (GCREX-58)

Every `start` that delivers a nudge writes
`<state dir>/diagnostics/<name>-startup-timing.json`, so a slow start can be
attributed to a stage instead of guessed at. gc records only the total
`start_resolved` duration; this file separates the stages, in whole
milliseconds:

| Field | Meaning |
|---|---|
| `launch_ms` | the pane launch (`NewSplit`/`NewWindow`) |
| `readiness_ms` | the `program_status` readiness wait |
| `readiness_outcome` | how the wait ended: `idle`, `window-bound` (a status record was present but never idle before the 15 s window), `settle-bound` (no status record at all before the 3 s settle delay), `prompt`/`prompt-bound` (a configured `ready_prompt_prefix` appeared, or its window elapsed), `dialog` (the last read showed a startup dialog, so the seed was not typed, GCREX-59, #205), `dialog-cleared` (a dialog was seen, then a poll showed a clear screen and a ready verdict. That poll can be the deadline poll, the first one whose screen read returned at or after the deadline. Readiness is then resolved, and the seed goes to the delivery ladder. A gate there can still stop it before it types), `dialog-unresolved` (a dialog was seen, and the clear wait ended without a delivery: the deadline poll's read was clear but not ready or failed, or the `pre-write` gate at or after the deadline failed to read), `ended` (the pane's program had already exited, failing a non-`one_shot` start before its first turn), `canceled`, or `disabled` |
| `write_ms` | the first nudge text write |
| `confirm_ms` | the first post-Enter confirmation poll |
| `confirmed` | whether the first attempt's turn start was observed |
| `attempts[]` | one entry per recovery: `attempt` (2-based), `backoff_ms`, `write_ms` (0 when the recovery only pressed Enter), `confirm_ms`, `confirmed` |
| `dialog` | the startup dialog of the most recent sighting, by its stable name (the first marker of its first group, or `rate-limit`/`rate-limit-menu`). Only when this start saw a dialog |
| `dialog_screen` | the screen tail that sighting read, the last 4096 bytes. Raw pane text that can hold seed text after a write, so it stays in this private file |
| `dialog_gate` | `pre-write`, `pre-submit` or `pre-resend` when the startup dialog gate saw it. Absent when the readiness wait did |
| `dialog_suspect` | `seed` when the match may be the seed's own echo (the seed's text alone matches that dialog). Otherwise absent |
| `total_ms` | `launch_ms` plus everything from readiness on |

`readiness_outcome` is the load-bearing field: `idle` means the wait returned
as soon as the program reported ready, while `window-bound`/`settle-bound` mean
the wait was capped by the bound, so cutting the bound is (or is not) a lever.
A `dialog` or `dialog-unresolved` outcome means the seed was never typed.
`dialog-cleared` means a dialog was seen, then a poll had a clear read and a
ready verdict no later than the deadline poll. That poll can be the deadline
poll. Readiness is resolved, and the seed goes to the gated ladder. A gate
there can still stop it before it types (see "Startup seed and dialogs").
`readiness_ms` covers the readiness wait and any clear wait. `prompt`/`prompt-bound` are the `ready_prompt_prefix`
twin of `idle`/`window-bound`.
An `ended` outcome is not a bound: the pane's program was already gone, and a
non-`one_shot` start fails with `the agent exited during startup, before its
first turn`.
The file is best effort and never changes the start result; an unset state dir
writes nothing, and a start that delivers no nudge (empty `nudge`, no launch,
an already-alive pane) writes nothing.

gc also reads provider metadata over `get-meta` (not the start env):
`GC_PROVIDER`, `GC_SESSION_ID`, `GC_DRAIN_ACK`, `GC_ALIAS`, `GC_AGENT`, and
`suspended`. The provider serves these from its metadata sidecar. `set-meta`,
`get-meta`, and `remove-meta` resolve a rig-qualified alias to the pane's
primary name, because gc reads some keys (`suspended`, `GC_SESSION_ID`) under
the canonical identity even when the pane was started under a short pool name.

### Startup seed and dialogs (#205)

On controllers supporting `proc.provision` plus `proc.launch`, `provision`
stages the directory and runs `pre_start`. `launch` creates the pane and
runs session setup without replaying preparation or typing the seed. A
`fresh_only` launch refuses a running agent (exit 73); a warm relaunch
replaces it. On warm replacement, omitted or empty instance tokens and
runtime or continuation epochs keep their previous values. Nonempty
values replace them. gc handles dialogs and queues the first turn via `nudge`.
The legacy startup timing file below is not a delivery receipt on this path.

For legacy `start` the exec script owns the startup seed (`nudge`). gc's exec
`Start` runs the script's `start`, then `dismissStartupDialogs`, then returns.
It never sends the seed again (gc v1.5.1
`internal/runtime/exec/exec.go:211-231`, edge 890a58a3e
`internal/runtime/exec/exec.go:462-514`). gc stamps `primed_at` from its
routing plan, not from delivery (edge
`cmd/gc/session_lifecycle_parallel.go:3311-3315`,
`cmd/gc/startup_prompt_delivery.go:63-70`). Neither v1.5.1 nor edge reads
`GC_STARTUP_DELIVERY_UNCONFIRMED` (`git grep` finds no hit). gc's queued-nudge
backstop covers pool slots only (edge `cmd/gc/idle_nudge.go:88-136`). So for a
named session such as the mayor, the marker is the only signal that the seed
did not land. The second source for this behavior is `make test` and
`make conformance` (ADR-0011).

- **Screen tail.** The startup dialog check, the dialog gate and the
  prompt-mode ready check read only the last 120 lines of the block text.
  gc's `startupDialogPeekLines` does the same (gc v1.5.1
  `internal/runtime/dialog.go:18`). `IdleSnapshot` and the nudge ladder still
  read the whole screen.
- **Clear window.** When the startup wait first sees a dialog, `StartNew` keeps
  polling for a clear window (15 s by default). It never types, and it
  measures the window from that first sighting. It delivers the seed through
  the normal ladder only after a poll with a successful screen read, no
  dialog, and a ready verdict. A ready verdict is an `idle` record past the
  `ready_delay_ms` floor, or the configured prompt (`dialog-cleared`). After a
  sighting, the bound fallbacks (`window-bound`, `settle-bound`,
  `prompt-bound`) no longer deliver.
- **Deadline.** The deadline poll is the first poll at or after the deadline.
  It can still deliver. Otherwise the seed is not typed and `start` exits 0.
  It never fails, because gc would stop a healthy pane
  (`cleanupAfterStartFailure`, gc v1.5.1 `exec.go:223-228,262-270`). A read
  showing the dialog gives `dialog` and
  `withheld: the pane shows a startup dialog (<name>)`. A clear-but-not-ready
  or failed read gives `dialog-unresolved` and
  `withheld: a startup dialog was seen (<name>); the pane was not clear and ready when the clear window ended`.
- **Hard stop.** After a sighting, every Rex call of the wait runs under a
  context that ends at the deadline plus one poll interval. This includes the
  pre-write gate read. A call cut off there is a failed read. The hard stop
  bounds those Rex calls only. Once the pre-write gate shows a clear screen,
  the ladder runs under its own contexts. The marker and timing-file writes
  run after the capped phase and are outside it.
- **Outer limit.** Nothing bounds the time from the start of the wait to the
  first sighting locally. The readiness wait plus the clear window take about
  30 s with the defaults. That is an estimate, not a bound. gc's 120 s
  `startTimeout` kills the whole script, launch and ladder included. It is a
  separate outer limit (gc v1.5.1 `exec.go:204-206`).
- **Dialog gate.** Startup delivery reads the screen tail before each input
  call. It reads at `pre-write` before the first write and at `pre-submit`
  before every submit key (under the submit key's own context). At
  `pre-resend` it reads before each recovery's Enter. A dialog there, or a
  failed read after this start saw a dialog, sends no input. A recovery types
  nothing, so its `pre-resend` read is the only one before the Enter. Before any sighting, a failed read fails open. At
  `pre-write` the wait resumes polling until the same
  deadline only when the gate read returned before the deadline and the clear
  wait is enabled. Otherwise the wait ends there with no input. A dialog gives
  `dialog`, and a failed read gives `dialog-unresolved`. At
  `pre-submit` the marker reads
  `delivery failed: the seed was typed but not submitted, <reason>`. At
  `pre-resend` it reads
  `delivered but not confirmed: <reason> before a resend`. The unreadable
  form is `the screen could not be read after a startup dialog was seen
  (<name>)`. Ordinary `nudge`
  calls run no gate. The gate is a snapshot check, not an atomic one. The read
  and the input call are separate Rex calls, so a dialog that draws between
  them is not caught. A stop leaves the readiness outcome the wait reached,
  for example `idle` or `dialog-cleared`. A start that typed the seed reads
  as delivered, not `canceled` (#208); a parent cancel before the first write
  still gives `canceled`.
- **Evidence.** The startup-timing file records `dialog`, `dialog_screen`
  (last 4096 bytes), `dialog_gate` and `dialog_suspect` for the most recent
  sighting. `dialog_screen` can hold seed text after a write. It stays in that
  private file and never goes into a marker or a log line.
- **Residual cases.** A dialog that only gc answers after `start` returns
  leaves the seed undelivered while gc reports the session primed. Making
  `primed_at` follow delivery is an upstream gc change. A seed that quotes a
  dialog marker (for example `trust this folder`) can match its own echo
  after the write. The gate then stops with
  `a startup dialog may have appeared (<name>); the seed contains its marker text`
  and `dialog_suspect=seed`. The seed stays typed but unsubmitted.
- **Unverified.** Whether the #205 incident's match was a real dialog or a
  scrollback false positive, and whether gc runs `dismissStartupDialogs` for
  `builtin:pi`. The new evidence fields answer the first one next time.

ADR-0021 records why the recovery runs inside `start`.

### Identity metadata before launch

`start` seeds the start-config identity keys into the metadata sidecar and
records a provisional binding **before** the blocking `NewWindow`/`NewSplit`
call. gc's pending-create ownership check reads `GC_SESSION_ID`,
`GC_INSTANCE_TOKEN`, and `GC_RUNTIME_EPOCH` through `get-meta`; without the seed,
a reconciler tick during Rex's startup-dialog dismissal sees an empty identity
and rolls the fresh pending create back as "live runtime belongs to another
session". The provisional binding carries no block ID yet, but lets `get-meta`
resolve the runtime name and its rig-qualified aliases. The final binding
replaces it when the launch returns. A failed start clears the seeded identity
and provisional binding; `stop` clears the same keys before forgetting the pane,
so a prior life's token cannot outlive it. ADR-0015 records the decision.

### Wrapped-gc process names

The provider captures `GC_BIN` from the start config and persists its basename
on the pane binding. `process-alive` expands the incoming gc hints with that
basename when a hint is `gc` (and with gc's `kimi` -> `kimi-code` alias), so a
control dispatcher launched as `$GC_BIN` (`/nix/store/.../bin/.gc-wrapped`, not
`gc`) is still observed as a live agent. Without the expansion gc reads the
live pane as a dead/zombie seat and closes the session bead without issuing
`stop`, leaving the pane and its process behind. This mirrors
`runtime-herdr-core`'s `expand_names`; ADR-0016 records the decision.

## Known v1 Limits

- **No city in RPP v0 invocations (GCREX-17, extended by GCREX-35)**: An RPP call carries only the operation and agent session name, and the caller's `GC_CITY*` values are incidental. The canonical namespace is `GC_REX_CITY` when set, else `"default"`; `basename(GC_CITY_PATH)` and `GC_CITY` are read-only fallbacks for legacy records. An unpinned caller also discovers the sibling city state directories under its base, so a binding written under a `GC_REX_CITY` pin still resolves when the caller carries no city env at all (GCREX-35). Start, `is-running`, `get-last-activity`, `peek`, `list-running`, `stop`, `get-meta` and `set-meta` therefore agree on one store regardless of which caller invokes them. Cities on one Rex server still share the `gc:default` session unless each is pinned with `GC_REX_CITY`; pinning also prevents cross-city fallback reads, and the discovered sibling set is ordered so a duplicate name resolves deterministically.
- **Launched command exit closes its pane**: The provider sets no keep_open, so an agent command that exits closes its Rex block, and closing the last block removes the tab. `is-running` reports such a vanished pane as not running, not as an error.
- **Start config `env` map is applied via the `env` argv wrapper**: Rex terminal launch options have no per-pane environment map, so the provider prefixes the launch command with `env K=V ...` (sorted keys). A bare shell (no command) cannot be seeded and still inherits the Rex server's environment.
- **Setup hooks run with warnings only (GCREX-56)**: `session_setup` entries and `session_setup_script` run after the pane launches, in order, with `/bin/sh -c` in the start config's `work_dir` (or `/`), with the launch environment plus `GC_SESSION=<name>`. A hook failure is written to stderr as a `start: session_setup[i] …` warning and never fails the start, mirroring runtime-herdr-core. A non-empty `session_live` is never applied (it styles a tmux server Rex does not run) and warns `SESSION_LIVE_SKIPPED` once. Warnings go to the provider's warning writer (stderr in production); gc 1.5.1 drops a successful start's stderr, so they are an operator diagnostic.
- **Startup `nudge` is delivered after a bounded readiness wait (GCREX-14, GCREX-34):** The `nudge` field in the `start` JSON payload is typed into the freshly launched pane and submitted with Enter, so the agent receives its initial prompt. Before typing, the provider polls the pane's `program_status` and delivers as soon as the newest record reports `idle`; the full window is 15 s (matching gc's `defaultReadyProbeTimeout`), while a program that has reported no status at all is given a shorter 3 s settle delay so a non-status agent is not held for the whole window. The wait honours the start context. Before typing, the provider reads the last 120 lines of the pane's rendered screen. It holds the nudge back when that screen shows a startup dialog gc knows: a workspace-trust, theme, resume, update, MCP/hook-trust, bypass-permissions, custom-key or rate-limit screen. The dialog marks its selected option with the prompt glyph, so the turn's Enter would pick it. gc answers the dialog only once `start` returns. The dialog list, the rate-limit markers and the Codex settled-status guard are ported from runtime-herdr-core's `herdrcore/readiness.py`; after a sighting it waits a bounded clear window and delivers only after a clear, ready poll. A seed left undelivered sets `GC_STARTUP_DELIVERY_UNCONFIRMED` to `withheld: …` naming the dialog. It records `readiness_outcome` `dialog` or `dialog-unresolved`, never a failed start (GCREX-59, #205, see "Startup seed and dialogs"). Otherwise, after the Enter, the provider observes the pane for a bounded confirmation window, extended by 1 s per KiB of typed text so a large seed's own paste is not mistaken for a lost submit (gcrex-2diucls: the mayor's 10542-byte seed reached its turn 6.8 s after a 17 ms write, past the flat 3 s window, and the ladder retyped it into a second prompt); a delivered but unconfirmed nudge leaves `GC_STARTUP_DELIVERY_UNCONFIRMED` in the pane's metadata (and a diagnostic file), and a confirmed delivery clears that key. On a pane with no `program_status` record the confirmation reads the rendered screen, but a change that leaves a recognized live composer draft in place is not a turn start: typing the text changes the screen, so the seed's own draft keeps the delivery unconfirmed (the seed's own echo). A delivered but unconfirmed submit is recovered with Enter, never by retyping: the ladder waits one of its backoffs (2/4/6/8 s, mirroring gc's `startupNudgeRetryBackoffs`, and stops after two recoveries) and presses Enter again, because the seed is already in the pane and a second write would duplicate it (gcrex-2diucls; herdr's `agent_prompt_stalled` model, gas-90h). Before pressing, it treats a pane that has since gone `working` or `blocked`, or shows a busy marker line the last confirmation poll did not already carry (a marker inside that poll's draft text does not count, and each marker line the poll carried cancels one identical line in the current screen, wherever it sits) with no status record and no composer draft, as a landed submit and stops; a `working` or `blocked` record alone also stops it, because a second write would duplicate the seed, but it does not clear the marker (ADR-0038). It re-types only on positive evidence that the pane lost the text: no `program_status` record, a recognized live prompt, and an empty composer. That evidence is a sample, so the retype attempt re-reads the baseline before writing and refuses when it reports `working`, whatever the nudge mode: a turn that started between the sample and the write stops the retype, so the ladder reports a late turn and types nothing; the record says a turn is running, not which input started it, so `GC_STARTUP_DELIVERY_UNCONFIRMED` stays set with a `late-turn: …` detail naming the uncertain turn and, when a status record is the evidence, that record's state and kind (#335, ADR-0038). It never clears the draft line, and a third Enter is never pressed, so a recovery cannot interrupt the turn the previous one started (gastownhall/gascity#7665). A recovery attempt re-runs its own pre-write checks before that Enter: a secret read there stops it, because the Enter would submit into a password prompt the seed the first write left on screen (#48, #335), while a composer-draft refusal, when that gate runs, does not stop it, because the draft is the seed the recovery submits. Readiness detection and the TUI accepting input are not the same moment, so this rescues the lost-Enter case the readiness wait alone does not. Each stage of the attempt is timed and written to the startup-timing diagnostic above (`readiness_outcome` distinguishes an idle return from a bound, a withheld dialog or an ended agent; GCREX-58, GCREX-59). `ready_delay_ms` floors the wait (capped at 60 s), and `ready_prompt_prefix`, when set, makes the pane's rendered prompt the readiness signal instead of `program_status` — read as gc's `paneShowsReadyPrompt` does (bottom-most prompt line wins, NBSP reads as a space, one box border is skipped, and a numbered menu's cursor row is not a prompt) — while `ready_delay_ms` then only bounds that wait; GCREX-56 added both. The nudge is not delivered on a failed launch, an already-running session (`StartNew`'s `ErrAlreadyRunning`), or when the nudge text is empty. Delivery never fails the start. Before any dialog sighting, a timeout or a canceled context still delivers the nudge best-effort when the context lets it. After a sighting, the bound fallbacks no longer deliver. A timeout only runs the clear wait to its deadline poll, and then `dialog` or `dialog-unresolved` returns without typing. A transport failure is not a start failure, so a healthy pane is never torn down over it. No gc backstop covers an undelivered first prompt of a named session. gc's queued-nudge backstop covers pool slots only (gc edge `cmd/gc/idle_nudge.go:88-136`), so `GC_STARTUP_DELIVERY_UNCONFIRMED` is the only signal. The readiness wait has one failure of its own: when the pane's program has already exited before its first turn, a non-`one_shot` start fails with `the agent exited during startup, before its first turn` (`readiness_outcome` `ended`), and `lifecycle=one_shot` skips it.
- **File staging (GCREX-56)**: before `pre_start`, the provider stages each `copy_files` entry into the work dir (a destination that leaves the work dir is refused with a warning; a missing source is skipped) and stages an `overlay_dir`'s universal subtree (minus the top-level `per-provider` and `.gc`) plus its `per-provider/<GC_PROVIDER>` subtree. Staging writes through an `os.Root` of the work dir, so a symlinked destination inside the work dir cannot escape it, and a `copy_files` source that already is its destination is skipped. After `pre_start` it stages each `pack_overlay_dirs` entry's `per-provider/<GC_PROVIDER>` subtree, so a pack's per-provider hook override replaces an existing managed file. Unlike gc, managed hook/settings files are overwritten rather than JSON-merged.
- **`fresh_only` refuses a held name (GCREX-56)**: a start with `fresh_only` fails with exit 73 `session "<name>" already exists (fresh_only)` when any binding record holds the name, live or dead, instead of recycling it. A binding read that fails is reported before that check, so an unreadable store never reads as a free name. gc 1.5.1 never sends `fresh_only`.
- **`pre_start` runs before the pane launches** (GCREX-15, GCREX-25.2): each entry is executed in order with `/bin/sh -c`, cwd set to the start config's `work_dir` when that directory already exists and to `/` otherwise (mirroring runtime-herdr-core's `_setup_cwd`, so a hook can create the work dir), and the process environment merged with the start-config `env` map. Each hook runs under a per-hook timeout (30 s by default, `WithPreStartHookTimeout`) capped by whatever remains of the start budget (the op context's deadline when it carries one, else 120 s, `WithStartBudget`); a hook that outlives it fails the start with `pre_start[i]: … timed out after D`. A non-zero exit aborts the launch and leaves no seeded identity or binding behind. After the hooks, a configured `work_dir` must be an existing directory or the start fails. An empty or absent `pre_start` is a no-op.
- **`list-running` only sees known panes**: It is derived from the sidecar bindings plus a liveness check, not from a scan of Rex. A live pane with no cached binding (for example after the state dir was removed) is not listed. It emits each live primary binding whose name matches the prefix, plus each matching rig-qualified alias when the prefix is non-empty; the empty prefix lists primary names only. If the binding store cannot be enumerated (a corrupt record, an unreadable directory), `list-running` returns an error instead of a truncated list; gc reads that as "could not enumerate" and keeps the city.
- **Unimplemented operations exit 2**: `exec` and `watch-startup` are not implemented and exit with code `2` per RPP v0. `copy-to` is not registered, so it also exits 2. `server-stop` is registered but exits 2 when the city carries no ownership record (ADR-0026), so a city on the shared server never signals it. At `v1.5.1`, gc's exec `CopyTo` runs `copy-to` best-effort (`internal/runtime/exec/exec.go:793-797`). The retired parity doc said gc never sends it. Whether a 1.5.1 city reaches that call for an exec provider is `unverified`. When `watch-startup` is unsupported, gc falls back to `runtime.AcceptStartupDialogs` over `peek` and `send-keys` (`internal/runtime/exec/exec.go:376-380` at `v1.5.1`). ADR-0009 records why `start` stays welded.
- **`attach` is a hint, not a pty passthrough (GCREX-20)**: gc 1.5.1 calls `attach` from `gc session attach` and `gc session new` through `runWithTTY`, which does not apply the exit-2-is-success rule, so a Rex-backed session cannot answer exit 2 without failing the command. The provider registers `attach` and always exits 0, printing a one-line hint. Without `GC_REX_SERVER` the hint opens the Rex app and names the session. With `GC_REX_SERVER` set the session lives on a city-owned server, not the app's ambient one, so the hint names that server and points at Add Remote Host; it never suggests an in-terminal attach command, which Rex does not have. The app can reach a non-default server: Add Remote Host takes a Unix socket path when the app runs on that host, and a remote machine reaches it through a network listener or SSH (Rex's Remote Access reference). It reads no Rex state, so an unknown session and an unreachable server succeed too. No `tty.attach` capability is declared: this is a hint path, not an interactive connection.
- **The three polled read ops answer from the listener document (ADR-0044)**: `is-running`, `is-attached` and `get-last-activity` build their memo through `Provider.readObservationViews` (`provider/internal/provider/listenerviews.go`), so a fresh, build-matching `D/listener/state.json` (`docs/listener-state.md`) answers their `session.view` structure and their running-pane liveness without a `rex` launch. Only a cached **running** reading is reused: a missing block, a `last_exit` or an empty process snapshot still reads live, because a cache may say "alive" for the freshness bound but never "dead". Mutating paths keep live reads — the `Start` already-running pre-check goes through `isRunningLive` — so a stale document cannot suppress a launch or a kill (`TestMutatingOpsNeverReadTheListenerFile`). A document that misses the pane's session is not a verdict: `resolveLive` and `resolveFresh` repeat the read with a live-only memo (`liveRetryFor` in `provider/internal/provider/binding.go`), including the label scan a name with no stored binding falls back to, so only a live read reports a pane stopped or drops its binding (`TestResolveLiveFallsBackWhenSnapshotPredatesThePane`, `TestResolveLiveWithoutABindingFallsBackWhenSnapshotPredatesThePane`, `TestResolveFreshFallsBackWhenSnapshotPredatesThePane`).
- **The provider starts the listener on demand and it exits when idle (ADR-0045)**: the same read-only path touches `D/listener/heartbeat` and, unless `GC_REX_LISTENER_SPAWN` is off, elects one starter under `D/listener/spawn.lock` and runs `rex do -s session:<id> <script>` detached, logging to `D/listener/listener.log` and recording `D/listener/listener.pid`. The election winner retires a recorded listener of another build first, after checking the pid's `/proc` start ticks and command line, so a stale pid is never signalled. A devel build (no `version+revision` identity) never starts one. A failed spawn is a warning, never a failed read. The script exits on its own when the heartbeat ages past `GC_REX_LISTENER_STALE_AFTER` (default 600 s), so nothing has to stop it. Runbooks: `docs/listener.md`; doctor row: `rex-gascity-runtime:rex-listener` (`pack/doctor/rex-listener/`, `gc-runtime-rex listener --doctor [--dry-run|--fix]`), which classifies every city as `running`, `stopped`, `wedged` or `wrong-build` with the pid, build ids, document, heartbeat and log as evidence (see [Per-city listener](#per-city-listener)), and whose `--fix` drops only the sidecars of a city with no live listener and no readable, fresh document.
- **`nudge` is busy-gated on the agent's OSC 7501 status (GCREX-16, GCREX-21)**: the pane program emits OSC 7501 status frames (Pi does; gc-managed Pi panes report `idle`/`working`/…), and Rex stores them as `program_status`. `nudge` reads the newest record before it types. A `working` pane answers the `busy` input outcome. A `blocked` pane answers `pending_interaction` and names the blocked kind. Both exit 80 and type nothing (`provider/internal/provider/pane_delivery.go`, `input.go`; `TestNudgeBusyIsBusyOutcome`, `TestNudgeBlockedIsPendingInteraction`). A program that reports no status is not gated.
- **Teardown leaves a shared server and the session intact**: Stopping agents closes only city-owned blocks (`rex block close`) and never stops the shared Rex server. After the last pane closes, the empty canonical `[city] <city>` session is left in place — the live probe lists the server-wide Rex app client on every session, which is the approved skip branch — and the next `StartNew` reuses it (`docs/REX-CONTRACT.md` §12). A city-owned server is the one exception: when the city's ownership record names its pid, `server-stop` sends that pid `SIGTERM` and Rex saves its sessions before exiting (ADR-0026).

## Operational risks

These are risks in how gc reads the provider, not provider defects.

- **A Rex outage reads as "everything is dead".** At `v1.5.1`, gc's exec
  `IsRunning` reads an op error the same as `false`
  (`internal/runtime/exec/exec.go:652-674`, `boxOccupancy`). While the Rex
  server is unreachable, every session therefore looks dead, and the reconciler
  starts replacements. The provider's own liveness reads answer `unknown`, never
  `dead` (ADR-0002), but `is-running` has no third answer on the wire.
- **`rex` exit 3 is broad.** `provider/internal/rex/cli/cli.go:59-60` maps every exit 3
  to `rex.ErrNotFound`, and the driving ops treat not-found as success. Exit 3
  is a 404 `not_found` answer and never a transport failure (`REX-CONTRACT.md`
  §10.1, GCREX-31). A down server exits 4, which the client reads as
  unavailable. The one other exit-3 cause is an expired `blob_read` result, and
  its five-minute hold outlives the 30 s op deadline.
- **Probe fan-out.** One gc `IsAttached`, `GetLastActivity` or `ProcessAlive`
  observation can cost up to four provider invocations, because two
  `is-running` probes come first. Each one is a Rex round trip. This is
  `unverified` against `v1.5.1`: the retired parity doc recorded it, and the gc
  seam-layer source was not re-read for this move.

ADR-0017 records the GCREX-6 pilot and the promotion to a supported opt-in backend.
