# Rex contract (pinned)

Phase 0 artifact of the native provider (ADR-0012). The Rex surface the
`rex` runtime provider relies on, captured against pinned versions. **Re-run the
probes in §10 after any Rex upgrade** — the CLI/API is pre-1.0.

## 0. Pinned versions

Two Rex versions matter, and they are not the same number. The provider drives
the **CLI** (§7), but the **running server** answers. The server's version is
fixed when that process starts and only moves when someone restarts it — a
restart the provider must never perform (D3).

| Side | Version | Commit | Built | API revision | Probe |
|---|---|---|---|---|---|
| `rex` CLI (pinned surface) | `0.1.0-preview.20` | `e33d2481b81b202b2600a0f40bd440a5282653a9` | 2026-11-16 | 16 (supports 0–16) | `rex version --json` |
| Rex server (running process) | `0.1.0-preview.19` | `ad5a836cb95bf1685a2b2976762949c44f1d0828` | 2026-11-13 | 14 | `rex api call server.version` |

The **effective surface is `min(16, 14) = 14`**: the CLI advertises 16 but
negotiates down to the server's 14. Every table below was verified at revision
14. A server restart on the current build moves it to 16; re-run §10 then.

| Field | Value |
|---|---|
| Server | unix socket (`REX_SERVER` / `~/Library/Application Support/rex/server.sock`) |
| gc side | RPP v0, `docs/reference/exec-session-provider.md` in the gc repo (§9) |
| gc version | `1.5.1` (pinned by `~/.config/nixpkgs/roles/gascity/default.nix` via numtide/llm-agents.nix) |
| RPP verifier | `gc runtime check <executable>` / `gc runtime conformance <executable>` (the executable lands in Phase 4) |
| Captured | 2026-11-17 (server `.19` / rev 14) |
| Re-verified | 2026-11-17 against CLI `.20` / rev 16, negotiated to rev 14, and against the gc 1.5.1 source |

---

## 1. Hierarchy and vocabulary

```
Rex server  →  session  →  tab (window)  →  pane (block)
gc:  city          rig        agent
```

One shared Rex server per machine. `window` = tab, `block` = pane. D1 maps
gc city → Rex session, gc rig → Rex tab, gc agent → Rex pane (Option B).

## 2. Connection

- The `rex` CLI connects automatically and auto-starts a local server.
- `-S <host>` targets another Rex server; `-C <client>` targets a client.
- Every op is a short-lived CLI invocation in v1 (behind `rex.Client`; §7).
- **Version skew is normal.** A CLI can be newer than the server it reaches
  (§0). Pin both; the negotiated API revision is `min(cli, server)`.
- **Block ops are session-scoped.** `rex block call`, `rex send-key`, and
  `rex block inspect` resolve a block inside the caller's session unless `-s
  <session>` (or `-w <window>`) narrows it. The provider always passes the
  session explicitly. `rex api call` takes `session_id` in the JSON body.
- **`--timeout` is a connect/request timeout, not a call budget.** It does not
  bound `rex events` streaming (§5).

## 3. Topology methods

| Method | Inputs | Returns / notes |
|---|---|---|
| `session.create` | `label`, `initial_windows[]` (`layout`, `window_label`) | `session_id`, `initial_windows[] {window_id, block_ids[], revision}`; atomic (all-or-nothing) |
| `session.new_window` | `session_id`, `layout` (block `{flavor, options, label}` or `split`), `window_label`, `focus` | `window_id`, `block_ids[]`, `revision` |
| `session.new_split` | `session_id`, `anchor_id` **or** `window_id`, `direction` `horizontal|vertical`, `side` `before|after`, `ratio` (0<r<1), `layout`, `focus` | creates blocks beside an existing block/split |
| `session.view` | `session_id` | `session_id`, `active_window_id`, `label`, `revision` (increments per change, jumps on restore), `windows[].{window_id, label, focused_block_id, layers[]}`; each `layers[].blocks[]` entry is `{block_id, flavor, label, owner, creator_name, host_id}`. **The view has no `clients` field** |
| `session.list` | — | `sessions[] {session_id, label}` in creation order |
| `session.list_clients` | `session_id` | `clients[] {client_id, principal, info, connected_at, connection_state}` — the attached-client source (§12), not `session.view` |
| `session.destroy` | `session_id` (required) | closes every window and block in the session, hanging up the programs in them. Schema requires an **attached** connection (`session.attach` / `session.bootstrap` / `session.attach_all`) or the call fails `conflict`; an unknown id fails `session_not_found`. **Destructive — never use it in a probe.** The provider calls it in one place: `stop` removes this city's own canonical `[city] <city>` session (the legacy `gc:<city>` label is accepted on read) once its last pane is gone, behind the fail-closed empty check in §12 (GCREX-31) |
| `session.focus_block` / `session.focus_window` | ids | focus a pane / tab |
| `session.move_window` | `session_id`, `window_id`, optional `before_window_id` (omitted: move the window to the end) | `revision`, unchanged when the window is already in place (the call is then a no-op). The window order is `session.view` `windows[]` and the Rex.app tab order; the active window, focus and blocks do not change. Faults: unknown session `session_not_found`; a window not in the session `not_found`; `before_window_id == window_id` `bad_request` (server-side, CLI exit 1, as §8). `rex window move --index 1` equals `before_window_id=<current first window>` only when the window is not already first, because the API rejects `before_window_id == window_id`. The provider calls it once, when it creates the town tab (#47). Source: installed `rex` `0.1.0-preview.21` `api describe session.move_window` |
| `session.set_block_label` / `session.set_window_label` / `session.set_label` | ids, label | ≤128 chars |
| `block.close` | `session_id`, `block_id` **or** `window_id`, `keep_last` | returns `{block_id, revision}`; `keep_last` refuses the last block in a window (`bad_request`, exit 1) |
| `block.event` | `session_id`, `block_id`, `event {type, payload}` | input event; `type` ∈ `key`, `paste`, `mouse`, `wheel`, `focus`. A `paste` payload is `{"text": "..."}`; a `focus` payload is `{"action": "in"\|"out"}` |
| `block.method` / `rex block call` | `session_id`, `block_id`, method name + JSON args | call a block method (§4); `session_id` is required even though `block_id` is unique |
| `target.resolve` / `target.complete` | `kinds[]` (`session\|window\|block\|client`), `queries[]`, optional `context` | resolve labels, window positions, short ids; a target request needs at least one kind (`bad_request` otherwise) |

Terminal block creator: `com.superlogical.terminal`, flavor
`com.superlogical.terminal.shell`. Launch options:
`command` (argv array), `shell` (`none` starts directly), `cwd`, `login`,
`interactive`.

## 4. Terminal block methods

Recurring shape: a method with no input is called with the arg omitted; a
method with input takes one JSON object, and `rex block inspect <block> --json`
carries every method's full input and output schema.

| Method | Input | Output | Use |
|---|---|---|---|
| `process` | — | `{last_exit: {exit_code, error?} \| null, child, foreground, ancestors[], home}`. Each process is `{pid, user_id, user, name, path, invoked_path, argv0, script?, cwd}`, where `script` is set for interpreters such as node. `ancestors` is omitted, not `[]`, when the pane's process has no ancestor (GCREX-31) | `process-alive` and agent-exit detection (`last_exit`) |
| `format` | `{format: text\|html\|vt, trim, unwrap, extra_charsets, extra_cursor, extra_hyperlink, max_bytes}` | `content` always. With `max_bytes` set, `total` is always present and **either** `id` (more remains; `eof` is absent) **or** `eof: true` (complete). With no `max_bytes`, the whole capture comes in one reply or the call fails `too_large` | `peek`; send output; exec output |
| `blob_read` | `{id?, offset?, max_bytes?}` | `{id, data, total, eof}` — all four always present. `id` 0/omitted reads the newest result, `offset` defaults to 0, `max_bytes` defaults to 49152 and is clamped to 983040; results are kept ~5 minutes, then `not_found` | `peek` paging; large events |
| `write` | `{data}` | `{bytes_written}` | type text (`nudge`) |
| `clear` | — | — | `clear-scrollback` (no-op while a full-screen program runs). It drops both the scrollback and the visible screen, so a later `format` is blank. Attached clients stay (GCREX-31) |
| `reset` | — | — | hard reset of a terminal (fallback) |
| `program_status` | — | `{records[] {id, state: idle\|working\|done\|blocked\|error, kind, …}}` — programs report via **OSC 7501** | agent state; idle detection |
| `input_mode` | — | `{echo, canonical, signals, …}` | detect a password/raw prompt. The provider's secret-read guard (#48) treats `canonical && !echo` as a secret read and withholds nudge and send-keys input. `echo:false` alone cannot distinguish a secret read from readline (bash, a python REPL) and is not enough to trigger the guard. The live discriminator is **unverified** beyond one live probe (rex 0.1.0-preview.21, api 18) |
| `size` / `title` / `pwd` | — | terminal geometry + owning client / title + owner / cwd + owner | diagnostics |

**Reply cap.** A control response is capped at **1 048 576 bytes**; `format`
with no `max_bytes` on a larger capture fails `too_large` (413, exit 1). The
provider therefore asks for `max_bytes: 983040` and follows `id` with
`blob_read` until `eof`. 983040 is also `blob_read`'s clamp: our request size,
not the cap.

**Paging rule.** More output remains when the reply carries `id`; read it with
`blob_read {id, offset}` until the `eof` field is true. A `blob_read` with no
`id` is legal (newest result); it fails `not_found` (exit 3) only when nothing
is stored.

`program_status` is **reported by the program itself** (OSC 7501), not detected
by Rex: a program that emits OSC 7501 gives us native idle/busy state. gc 1.5.1
ships no emitter, and the provider cannot add one — writing the sequence to the
pane reaches the program's stdin, not Rex's parser. The emitter is the program
in the pane: **Pi implements the Program Status Protocol** (interactive mode
reports `working`/`blocked`/`done`/`error`/`idle`, gated on terminal capability
detection or `PI_PROGRAM_STATUS=1`), and gc-managed Pi panes report under Rex
(live-verified `{"state":"idle","app":"pi"}`), so `program_status` is populated
for our sessions. When it is empty the provider falls back to scanning `format`
for the ready prompt.

## 5. Terminal block events

`bell`, `child_exited` (`{exit_code, error?}`), `process_changed`
(`{generation, foreground, ancestors}`), `program_status_changed`,
`program_status_removed`, `title_changed`, `pwd_changed`, `size_changed`,
`clipboard_written`, `selection_copied`, `desktop_notification`,
`progress_report`, `url_clicked`.

`rex events --json` streams these plus session create/remove/state changes as
newline-delimited JSON. It runs until interrupted; `--timeout` only covers
connecting and starting delivery (§2). Treat events as **level-triggered hints
to re-poll**, never authoritative transitions (Rex replays/omits under load).

## 6. Input/key names

`rex send-key` / `block.event {type:"key"}` use Rex key bindings: modifiers
joined with `+` (`ctrl+c`, `shift+left`); named keys (`enter`, `esc`); a
bracketed name (`[Slash]`) selects a physical key. `--action` sends one action
instead of press+release. Translate gc/tmux names: `C-c` → `ctrl+c`,
`Enter` → `enter`, `Escape` → `esc`.

`write` types literal text (escape sequences allowed, e.g. `\u001b[A` for Up);
`block.event {type:"paste", payload:{text}}` pastes. `nudge` = `write` text +
submit (Enter).

Live multi-line observation (GCREX-21, 2026-11-18, Rex revision 14, Pi 1.5.2):
a nudge of `line one\nline two` into an idle interactive Pi pane arrived as
**one submitted turn**. Both lines appeared in the same composer/message and Pi
answered them together, so `write` does not turn an embedded newline into an
Enter that submits the first line; the separate Enter submits the whole text.
This is consistent with Rex paste-like insertion, but the wire mechanism
(bracketed paste vs literal newline insertion) was not inspected. A single
observation; control bytes other than newline were not re-tested.

The RPP `nudge` op rejects non-UTF-8 stdin with exit 1 before any Rex call. It
bounds the `write` + Enter pair with one submit deadline. The budget is the
configured submit budget, 10 s by default when unset or not positive, shortened
by the op context's earlier deadline. Once the write succeeds, Enter runs even
if the parent context is cancelled. A cancel cannot then leave text typed and
unsubmitted. A failed Enter is reported as "text was typed but submit key
failed" and recorded under the `GC_NUDGE_SUBMIT_FAILED` meta key.

## 7. Transport abstraction (must stay swappable)

The provider core depends on a `rex.Client` interface, SDK-style, one method per
operation. v1 implementation (`rex/cli`) shells out; a future `rex/wire`
implementation talks the unix socket directly. Provider logic must not know
which is in use. See plan §3 for the interface sketch.

The socket protocol itself is **not documented/stable**; v1 uses the CLI
deliberately. The CLI is the pinned surface (§0): it reports its own version and
API-revision range, and negotiates with whatever server it reaches.

## 8. Rex CLI exit and error codes

Observed at revision 14. Failures print `Error: <message>` on stderr. A
server-side failure is wrapped as
`Error: stream response "<conn>" failed: <server message> (status=<http> code=<code>)`
— the HTTP status and API error code live in the message, not the exit code.
This is the **CLI's** code space; RPP exit codes are separate and defined in §9.

| Exit | Meaning | Evidence |
|---|---|---|
| `0` | success | any op |
| `1` | server reported a failure, or the request/reply failed to decode | `format` over the cap → `control response exceeds 1048576 bytes (status=413 code=too_large)`; `block.close` + `keep_last` → `cannot close the last block in window <id> (status=400 code=bad_request)`; `block.close` with `window_id:"nonsense"` → `netapi: decoding args ... (status=400 code=bad_request)` |
| `2` | client-side usage or validation error | unknown flag (`rex --version`), unknown command, invalid JSON args, a JSON argument that fails validation (`rex api call session.view '{"session_id":"deadbeef"}'`) |
| `3` | target not found: client-side positional resolution or a server `404` | `rex api describe no.such.method`; `rex block call -b block:deadbeef …`; `rex block inspect block:deadbeef`; `rex window list -s session:deadbeef`; `blob_read` for an expired result → `not found: no result is stored (status=404 code=not_found)` |
| `4` | the client could not reach a server: no server on the socket, or the connection failed | `REX_SERVER=unix:///tmp/nonexistent-rex.sock rex api call session.view '{"session_id":"…"}'` → `no Rex server is running at /tmp/nonexistent-rex.sock` (GCREX-41) |

A malformed id lands on different codes by path, all observed: a bad **JSON
argument** is `2`, a bad **positional target** is `3`, and a bad field that
reaches the **server decoder** is `1`. Exit `4` is a later addition to the
observed set: the rex CLI uses it for a server it cannot reach, which the
provider maps to `rex.ErrUnavailable` so `list-running` can answer the
parked-city empty exit `0` instead of failing the inventory.

### 8.1 `rex do` batch script

`rex do` runs several `rex.call`s in one process, so the provider reads an
`is-attached` observation's session view and client list in one invocation
(ADR-0043). The pinned `rex do --help` text settles the argv, the
`rex.args` binding, JSON stdout and the exit contract; it says nothing about the
per-call error shape, the empty-array rewrite, int64 fidelity or client-list
self-inclusion. Those rows are one recorded observation each, and the Source
column says when that is the only source. Probed read-only against Rex
`0.1.0-snapshot.2699`, commit `d98091a`, local server, 2026-12-07. Each row is
the result of one probe on that pinned build, not a general wire guarantee; any
broader reading of a row — another build, server configuration or reply shape —
is `unverified` unless the Source column names independent evidence.

Argv: `rex [-S <server>] do -e <script> --args <json> --json`. The script is
the constant `rex.BatchScript` (`provider/internal/rex/batch.go`): it loops over
`rex.args.calls`, runs `rex.call(c.method, c.args)`, and returns
`{results = out}` with `{ok = r}` or `{err = tostring(e)}` per call. It holds no
policy and no identifier. `--args` is
`{"calls":[{"method":"session.view","args":{"session_id":"…"}},{"method":"session.list_clients","args":{"session_id":"…"}}]}`.
stdout is `{"results":[…]}`, one entry per call, in call order.

| Fact | Observed | Source |
|---|---|---|
| `rex.args` is the decoded `--args` object; the return value prints as JSON on stdout. | `return {a=rex.args}` echoed the object. Exit 0. | `--help` + observed |
| A failed `rex.call` returns `nil, <string>`; the error is an untyped string. | `stream response "control-3" failed: session session:<uuid> not found (status=404 code=session_not_found)`, the same shape from `session.view`, `session.list_clients` and `block.method`/`process`. | observed only (`--help` does not state the error shape) |
| A script that does not raise exits 0 even when every call inside it failed; a raised Lua error exits 1. | `error("boom")` printed `Error: -e:1: boom`, exit 1. Three collected 404s: exit 0. | observed only |
| With an explicitly named socket no server is listening on, `rex do` exits 4 with the same message as `rex api call`, and no `rex-server` process appears. | `REX_SERVER=unix://<scratch>/none.sock`: both exit 4; the `rex-server` process count was unchanged. | observed only; `--help` does not state the autostart policy. Whether rex autostarts a server for a socket it was not told about is `unverified`. |
| A `session.view` reply round-trips through Lua with the same value, int64 `revision` included. | `view equal: True`, revision `15000006272` on both paths. | observed only |
| An empty JSON array comes back as `{}` (Lua has one table type); `rex.json.encode` has the same problem. | `{"records":[]}` returned `{"records":{}}`; `rex.json.encode(rex.json.decode('{"a":[]}'))` returned `{"a":{}}`. | observed only |
| `session.list_clients` includes the reading `rex` process as a `cli` client on both paths. | The two replies differed only in that self-entry. | observed only |

Rules the provider's batch reader and its prefetch caller follow:

- Exit codes go through the same `run` as a single call (§8): 3 is
  `rex.ErrNotFound`, 4 is `rex.ErrUnavailable`, any other non-zero exit is a
  generic error. A non-zero exit, or stdout that is not `{"results":[…]}` with
  one entry per read, fails the whole invocation.
- The provider does not parse the per-call error strings. A failed read, a
  malformed entry and an `ok` that does not decode are all an opaque
  `rex.ErrBatchRead`, so that read seeds nothing. Seeding is per key
  (`provider/internal/provider/opviews.go:124-139`): a successful view is seeded
  even when the same batch's client-list read failed, a client list is seeded
  only with its same-batch view, and a batch that finds the op already holding
  this view seeds neither. Each still-unseeded key then takes the existing
  single `rex api call`, if the observation still needs that read, and §8
  classifies the error.
- An entry is usable only with exactly one arm, `ok` holding an object or
  `err` holding a string, and an `ok` object must carry its kind's payload (a
  non-empty `session_id` for a view, a `clients` array or `{}` for a client
  list).
- `{}` decodes as an empty slice only at the slice positions of a batched
  reply (`windows`, `layers`, `blocks`, `clients`). `rex api call` output is
  decoded strictly, as before.
- Nulls: Lua has no null, so a `null` member disappears in a synthetic
  `rex.json` round trip (observed). Whether live slice-1 reply fields ever
  carry `null` is `unverified`; a missing member decodes like `null`.
- Nil UUID: `session:00000000-…` is a 400 `session_id is required` inside a
  script but a 404 through `rex api call`. Real ids are never nil; a fake must
  not copy either answer into the other path.
- Server lost mid-script: what `rex.call` returns and the exit code are
  `unverified`. The fake binary exits 4; the provider does not depend on the
  answer, because a failed invocation seeds nothing.

## 9. RPP v0 (gc → provider)

Pinned baseline: gc **`1.5.1`** (verify with `gc version`). Source of truth:
`docs/reference/exec-session-provider.md` (the protocol contract) and
`internal/runtime/protocol.go` (the capability constants) in the gc repository
`gastownhall/gascity` at that version; `internal/runtime/REQUIREMENTS.md` is the
behaviour ledger (`RUNTIME-RPP` rows). Those paths are in the gc repo, **not in
this repo**. The mechanical verifier is `gc runtime check <executable>` (or
`gc runtime conformance`), which runs the handshake and exercises every declared
capability; it is implemented in Phase 4.

Invocation: `<script> <operation> <session-name> [args…]` — the script is exec'd
directly, no shell, one process per op. Each call has a deadline: `start` and
`provision` 120 s, `attach` none, everything else 30 s. Each invocation runs in
its own process group; a cancelled call gets `SIGTERM` to the group and then
`SIGKILL` after a 2 s grace (`exec` and `watch-startup` are killed outright).
Trap `TERM`, not just `EXIT`.

Exit codes — the spec has exactly three:

| Code | Meaning |
|---|---|
| `0` | success |
| `1` | failure; stderr carries the message |
| `2` | unknown operation, treated as **success** (forward compatibility) by gc's `run` helper. Not universal: `start` and `provision` treat it as a failure (those two may never be unknown), `attach` runs through `runWithTTY` and so surfaces exit 2 as a failure, and `exec` reads it as "unsupported" before falling back to the driving ops. A provider must therefore never answer `attach` with exit 2. |

Beyond the three spec codes there is herdr-core's **extended input-outcome code
`80`**: the op prints one `{"outcome":"<word>","detail":"…"}` line on stdout
and `<word>[: detail]` on stderr, with `<word>` in `not_sent`, `rejected`,
`unavailable`, `gone`, `busy` or `pending_interaction`. Our provider declares
`input-outcome` (with `carrier.ops`, see below), so gc reads the word
(GCREX-70): `send-keys` answers `80` `rejected` for a key with no Rex spelling
(GCREX-43) and `80` `gone` for a missing or dead pane (GCREX-42); `interrupt`
answers `80` `gone` for a missing or dead pane, `unavailable` when the Rex
server is unreachable, and `not_sent` for another pre-send failure (GCREX-44);
`clear-scrollback` answers `80` `gone` for a missing or dead pane (GCREX-57);
and `nudge` answers `80` `rejected` for non-UTF-8 stdin, `pending_interaction`
for a blocked pane, `busy` for a working pane or a pool-claim refusal,
`unavailable` when the server is unreachable, and `not_sent` for a write or
submit that did not land (GCREX-45, GCREX-69).
A delivered interrupt stays exit `0`; a nudge that reached the pane but whose
turn start was not observed exits `0` with one `delivered_unobserved` line; and
an interrupt send failure that may have written the request stays exit `1`
(outcome unknown). `nudge`'s live-claim guard answers `80` `busy` (GCREX-69);
at gc `544beb8d6` (#9137, post-`v1.5.1`) the stalled-claim backstop refunds
the reservation as a busy deferral rather than spending one of
`idleClaimNudgeMaxAttempts`. The key
grammar follows herdr-core's `translate_key` (`provider/internal/provider/keymap.go`,
pinned by `keymap_test.go`). `TestInputOutcomeMatrix`
(`provider/internal/provider/input_matrix_test.go`) pins the exit-80 words.

gc reads the typed word only when the handshake declares `input-outcome` AND
`carrier.ops`, and the driving ops carry the input (gc
`internal/runtime/exec/outcome.go:186-193`, `outcomesRead`); the four words map
one-to-one to runtime sentinels (gc `internal/runtime/protocol.go:110-175`). The
gc `1.5.1` baseline has neither token and reads exit `80` as a plain error, so
there a gone-pane refusal surfaces as a failure instead of the old best-effort
exit `0`; the installed edge build (`edge-20261118`, source `890a58a3e`) reads
it typed. Rex therefore needs an input-outcome-aware gc for typed refusals; on
`1.5.1` a gone-pane `nudge`, `interrupt` or `send-keys` is a hard error, not the
old exit `0` (gc 1.5.1 `docs/reference/exec-session-provider.md:370`), and
`clear-scrollback` is unaffected in practice because gc discards its result at
both reconciler call sites. Declaring `carrier.ops` also activates
`idle-boundary` on edge: gc's `idleBoundaryDeclared` needs `report-activity`,
`report-attachment`, `carrier.ops` (or `proc.exec`) and `idle-boundary`
(`internal/runtime/exec/idle.go:36-40`), so `WaitForIdle`, ready-prompt
recovery, the idle-proof budget and full idle sleep are live there.
`gc runtime check` reports `capability carrier.ops: interrupt: typed
outcome gone` and `capability input-outcome: nudge to an absent name: exit 80
gone`, and `gc runtime conformance` passes the input group (RPP-INPUT-001/002/
003/004/008/010/012).

Operations — 18 rows:

| Operation | Invocation | Stdin | Stdout |
|---|---|---|---|
| `start` | `script start <name>` | JSON config | — |
| `stop` | `script stop <name>` | — | — |
| `interrupt` | `script interrupt <name>` | — | — |
| `is-running` | `script is-running <name>` | — | `true` or `false` |
| `attach` | `script attach <name>` | tty passthrough | tty passthrough |
| `process-alive` | `script process-alive <name>` | process names (1/line) | `true`, `false`, or empty (cannot tell; gc reads empty as alive) |
| `nudge` | `script nudge <name>` | message text | — |
| `set-meta` | `script set-meta <name> <key>` | value on stdin | — |
| `get-meta` | `script get-meta <name> <key>` | — | value (empty = not set) |
| `remove-meta` | `script remove-meta <name> <key>` | — | — |
| `peek` | `script peek <name> <lines>` | — | captured text |
| `list-running` | `script list-running <prefix>` | — | one name per line |
| `get-last-activity` | `script get-last-activity <name>` | — | RFC3339 or empty |
| `protocol` | `script protocol` | — | handshake JSON (below) |
| `is-attached` | `script is-attached <name>` | — | `true` or `false` |
| `exec` | `script exec <name>` | command | combined output (op exit == command exit) |
| `provision` | `script provision <name>` | JSON config | — |
| `server-stop` | `script server-stop` | — | — |

`server-stop` stops only a server the city owns. The ownership record
`<state-dir>/rex-server.json` names the server's `state_dir`, `instance_id`
and `pid`, and may carry the `endpoint` a client addresses with `-S`; the state
migration reads that endpoint so each city's live-label step reads that city's
server. A record without an `endpoint` leaves that step pending rather than
substituting another server. The op requires the record's state dir to be the city's, requires
the pid to be live on the host, and sends it `SIGTERM` (Rex's clean session-save
stop). No record is exit 2, the unknown-op refusal; a malformed or foreign
record and a pid that is gone are exit 1. The provider never writes the record,
and `server-lifecycle` stays undeclared until supervision writes it (ADR-0026).

Beyond that table, gc also calls `clear-scrollback`, `send-keys`, and
`watch-startup`. Our provider also answers `idle <name>` (GCREX-63), a
one-word point-in-time idle snapshot (`idle`, `busy`, `indeterminate`); gc
1.5.1 never calls it and the token that gates it is ignored. It also answers
`program-status <name>` (GCREX-64), a judged OSC 7501 reading as one JSON line
(`validity` `valid`/`not_armed`/`exited`, with `state` and `kind` when valid);
the pinned gc has no `runtime.ProgramStatusProvider` to consume it and no token
gates it, so the handshake is unchanged and the op is inert there. The dedicated
**driving ops** (`interrupt`, `nudge`, `peek`,
`clear-scrollback`, `send-keys`) are deliberately **not** conformance
requirements: gc drives input and reads output over `exec` (`RPP-CONN-001`) when
a runtime implements it, and falls back to the driving ops when `exec` is
unsupported (exit 2). `watch-startup` stays dedicated because the
request/response `exec` connection cannot carry a stream.

Handshake (`protocol` op):

```json
{"version": 0, "locality": "local", "capabilities": ["report-attachment", "report-activity", "idle-boundary", "carrier.ops", "input-outcome", "observe.v1", "city-scoped"]}
```

`locality` is not in the 1.5.1 baseline, and a baseline gc drops it. Our
handshake declares `"locality":"local"` for the edge build. There,
`ProtocolInfo.DeclaresLocal` (`internal/runtime/protocol.go:213-233`) reads the
field, and `sessionRuntimeIsRemote` (`cmd/gc/storage_verb_exclusion.go:314`) uses
it to allow a storage split. Absent or other means remote. The declaration is
true because Rex boxes run on the controller host under the same user. A
provider pointed at a remote server through a tunnel would make it false. A
script that does not implement `protocol`
(exit 2) is version 0 with no optional capabilities. Unknown capability strings
are ignored (forward compatibility); malformed handshake JSON is an error. Our
handshake additionally declares `idle-boundary` for the `idle` op (GCREX-63),
`carrier.ops` for the five ops gc drives when it does not use exec, and
`input-outcome` for the four driving ops' typed exit 80 (GCREX-70). `idle-boundary`
is outside the 1.5.1 baseline and gc 1.5.1 ignores it; `carrier.ops` and
`input-outcome` are consumed by the edge build gc is pinned to. The handshake
also declares `observe.v1` and `city-scoped` (GCREX-111): `observe.v1` is the
reconciler-v2 profile token the edge build defines (`internal/runtime/protocol.go:89`),
and `city-scoped` is the real per-city isolation GCREX-105 added (RPP-OBSERVE-014).

The pinned baseline has exactly **six** capability strings
(`internal/runtime/protocol.go`):

| Capability | Meaning |
|---|---|
| `report-attachment` | `is-attached <name>` is called and trusted |
| `report-activity` | `get-last-activity <name>` is meaningful for idle/health decisions |
| `proc.exec` | `exec`'s process exit carries the in-box command's exit, disambiguating the overloaded exit 2 |
| `proc.provision` | implements `provision` (box without agent); requires `proc.exec` |
| `proc.stream` | reserved: the persistent bidirectional `stream` op |
| `tty.attach` | reserved: the interactive PTY `attach` connection op |

**Not in the pinned baseline — declare only alongside the behavior it gates.**
Earlier drafts of the provider plan used
capability names that do not exist in the gc 1.5.1 baseline: `fs.host`, `carrier.ops`,
`observe.v1`, `input-outcome`, `city-scoped`, `server-lifecycle`. `idle-boundary` is not a 1.5.1 token; gc's working
tree defines it (`internal/runtime/protocol.go`, ahead of the pin) as the
idle-observation gate, and our provider declares it in the same change that
adds the `idle` snapshot op it gates (GCREX-63). `carrier.ops`
(`protocol.go:41`) selects the five session ops (nudge, peek, send-keys,
interrupt, clear-scrollback) instead of exec, and `input-outcome`
(`protocol.go:118`) types their exit 80; our provider declares both in GCREX-70,
the change that answers typed outcomes (gc reads them only with both,
`internal/runtime/exec/outcome.go:193`). `observe.v1` and `city-scoped` are
declared in GCREX-111, with the whole profile they gate: `observe`, `inventory`,
`kill-object`, `fresh_only` on `start` and exit 2 read as a failure. All four
non-baseline tokens are ignored by gc 1.5.1.
`server-lifecycle` appears only
in a release-gate evidence file for a provider interface, not in `protocol.go`.
Treat all of them as design shorthand. A non-baseline token may be declared only
in the change that implements the behavior it gates, so it stays inert at the
pin and carries meaning only for a gc that consumes it; a token with no
implemented behavior stays undeclared. Concretely, `fs.host` is not a
declaration — agents simply run on gc's host (D4) — and the idle *state* is
reported through `report-activity` plus the block's `program_status`, not through
a handshake token: `idle-boundary` gates the `idle` op, it does not carry the
reading. `GC_READY_PROMPT_PREFIX` is real in gc but is a tmux-provider
environment variable, not part of RPP; round-tripping it through
`set-meta`/`get-meta` is our design.

## 10. Re-verification probes

Run after any Rex upgrade. Every line must match the tables above. Uses
`REX_BLOCK` from the calling pane. It creates exactly one
scratch session, kills only the id it just created, and never executes
`session.destroy` — that op is destructive, and only the guarded empty-session
removal calls it (§12).
Set `GC_SRC` to a gc checkout to re-check the §9 capability names.

```bash
set -uo pipefail
say() { printf '\n== %s ==\n' "$1"; }

say "CLI (pinned surface) — §0"
rex version --json | jq '{rex_version, commit, built_at, api_revision}'

say "Server (running process) — §0"
rex api call server.version | jq '{rex_version, commit, built_at, api_revision}'

say "Exit codes — §8 (want 3, 2, 2)"
rex api describe no.such.method >/dev/null 2>&1; echo "unknown method -> $?"
rex --version >/dev/null 2>&1;                echo "unknown flag   -> $?"
rex block call -b "$REX_BLOCK" format 'nope' >/dev/null 2>&1; echo "bad JSON args  -> $?"

say "Topology methods — §3"
for m in session.create session.new_window session.new_split session.view \
         session.list session.list_clients session.destroy session.focus_block \
         session.focus_window session.set_block_label session.set_window_label \
         session.set_label session.move_window block.close block.event block.method \
         target.resolve; do
  rex api describe "$m" >/dev/null 2>&1 || echo "MISSING $m"
done
echo "checked 17 methods (no MISSING lines = all present)"

say "Terminal block methods — §4 (names the provider relies on)"
rex block inspect "$REX_BLOCK" --json \
  | jq -r '.api.methods | keys[]' \
  | grep -Ex 'process|format|blob_read|write|clear|reset|program_status|input_mode|size|title|pwd' \
  | sort

say "Terminal block events — §5"
rex block inspect "$REX_BLOCK" --json | jq -r '.api.events | keys[]' | sort

say "Scratch session round-trip — §3, §4, §6"
# Safety: kill only a session:* id this block just created. An empty or
# unexpected value aborts instead of being passed to a teardown command.
SID=$(rex session new gc-probe-scratch --json | jq -r '.session_id // empty')
case "$SID" in
  session:*) ;;
  *) echo "no scratch session id (got '$SID'); aborting"; exit 1 ;;
esac
trap 'rex session kill "$SID" >/dev/null 2>&1' EXIT
view() { rex api call session.view "$(jq -nc --arg s "$SID" '{session_id:$s}')"; }
WID=$(view | jq -r '.windows[0].window_id')
BID=$(view | jq -r '.windows[0].layers[0].blocks[0].block_id')
echo "session=$SID window=$WID block=$BID"

rex api call session.new_split "$(jq -nc --arg s "$SID" --arg a "$BID" \
  '{session_id:$s, anchor_id:$a, direction:"horizontal", side:"after", ratio:0.5,
    layout:{block:{flavor:"com.superlogical.terminal.shell", label:"probe"}}}')" \
  | jq -c '{block_ids}'

rex block call -s "$SID" -b "$BID" write '{"data":"echo probe-ok; seq 1 40000\n"}'
sleep 1
fmt=$(rex block call -s "$SID" -b "$BID" format '{"format":"text","trim":true,"max_bytes":5000}')
echo "$fmt" | jq -c '{saw_probe:(.content|contains("probe-ok")), has_id:(.id!=null), has_eof:has("eof"), total}'
BRID=$(echo "$fmt" | jq -r '.id // empty')
if [ -n "$BRID" ]; then
  rex block call -s "$SID" -b "$BID" blob_read "$(jq -nc --argjson i "$BRID" '{id:$i, offset:5000}')" \
    | jq -c '{datalen:(.data|length), total, eof}'
else
  echo "ERROR: format returned no id; paging path not exercised"
fi
rex block call -s "$SID" -b "$BID" process | jq -c '{last_exit, foreground:.foreground.name}'
rex block call -s "$SID" -b "$BID" input_mode | jq -c .
rex block call -s "$SID" -b "$BID" size | jq -c '{columns, rows}'
rex block call -s "$SID" -b "$BID" pwd | jq -c '{pwd}'
rex block call -s "$SID" -b "$BID" program_status | jq -c '.records|length'

# Attached clients come from session.list_clients, not session.view.
rex api call session.list_clients "$(jq -nc --arg s "$SID" '{session_id:$s}')" \
  | jq -c '{client_count:(.clients|length)}'

# Reply cap: >1 MiB with no max_bytes must fail too_large (exit 1).
rex block call -s "$SID" -b "$BID" write '{"data":"head -c 1200000 /dev/zero | tr \"\\0\" x; echo\n"}'
sleep 3
rex block call -s "$SID" -b "$BID" format '{"format":"text"}' >/dev/null 2>&1
echo "format over cap -> $? (want 1: too_large)"

rex send-key -s "$SID" -b "$BID" ctrl+c && echo "ctrl+c ok"
rex send-key -s "$SID" -b "$BID" '[Slash]' && echo '[Slash] ok'

rex api call block.event "$(jq -nc --arg s "$SID" --arg b "$BID" \
  '{session_id:$s, block_id:$b, event:{type:"paste", payload:{text:"x"}}}')" >/dev/null \
  && echo "block.event paste ok"
rex api call block.close "$(jq -nc --arg s "$SID" --arg b "$BID" '{session_id:$s, block_id:$b}')" \
  | jq -c '{block_id, revision}'

# session.destroy is checked from its schema, never executed by the probe (destructive).
rex api describe session.destroy | grep -qE 'must be attached' \
  && echo "session.destroy: attachment requirement present" \
  || echo "MISSING session.destroy attachment requirement"
rex api describe session.destroy | grep -qE 'session_not_found' \
  && echo "session.destroy: session_not_found present" \
  || echo "MISSING session_not_found"

say "Events stream — §5 (exit 124 is the expected kill)"
timeout 3 rex events --json >/dev/null 2>&1; echo "rex events --json -> $? (want 124)"

say "gc side — §9"
gc version
gc runtime check --help | sed -n 's/^The protocol contract is /  protocol contract: /p'
if [ -n "${GC_SRC:-}" ]; then
  spec="$GC_SRC/docs/reference/exec-session-provider.md"
  echo "  capabilities in $GC_SRC/internal/runtime/protocol.go:"
  grep -oE 'ProtocolCapability[A-Za-z]+ *= *"[^"]+"' "$GC_SRC/internal/runtime/protocol.go" \
    | sed 's/.*"\(.*\)"/    \1/'
  echo "  exit-code rows in the spec :"
  sed -n '/^## Exit Codes/,/^## Cancellation/p' "$spec" | grep -E '^\| [0-2] \|' | sed 's/^/    /'
  echo "  op rows in the spec (want 17): $(sed -n '/^## Operations/,/^### Protocol Handshake/p' "$spec" | grep -cE '^\| `[a-z-]+` \|')"
else
  echo "  GC_SRC unset; set it to the gc checkout to re-check the capabilities, exit codes and op table"
fi
```

### 10.1 Probe results (GCREX-31)

Run on 2026-11-21 with rex `0.1.0-preview.21` (commit `202b1b3`,
`api_revision` 18) against the local server. Each probe used one scratch
session, killed by its exact id. `session.destroy` was not called.

**Exit codes (§8).**

| Command | Exit | Observed |
|---|---|---|
| `rex api call session.view '{"session_id":"session:00000000-0000-0000-0000-000000000000"}'` | 3 | `Error: stream response "control-1" failed: session session:00000000-… not found (status=404 code=session_not_found)` |
| the same id through `block.method` with `format` | 3 | the same `session_not_found` message |
| `REX_SERVER=unix:///tmp/nonexistent-rex-31.sock rex api call session.view '{"session_id":"<valid uuid>"}'` | 4 | `Error: no Rex server is running at /tmp/nonexistent-rex-31.sock. …` |
| that `REX_SERVER` with `rex block inspect block:dead --json` | 4 | the same message |
| that `REX_SERVER` with `rex send-key -s <uuid> -b block:<uuid> enter` | 4 | the same message |
| that `REX_SERVER` with `rex api call block.method '{"session_id":…,"block_id":…,"method":"clear","args":{}}'` | 4 | the same message |
| `REX_SERVER=unix:///tmp/not-a-rex-socket-31`, a path that is a regular file | 4 | the same message, so a wrong socket type is a transport failure |
| `rex api call session.view '{"session_id":"session:x"}'` | 2 | `Error: invalid session_id: invalid session ID UUID: invalid UUID length: 1`. The argument check runs before the connection connects, so this exit says nothing about the server. |

Exit 3 is a 404 `not_found` and never a transport failure. A server that is
down or unreachable exits 4. Our `ErrSessionNotFound` mapping of exit 3 is
therefore correct for a down server. One residual: `blob_read` for an expired
result also exits 3 (`not found: no result is stored`), so a page that expires
mid-`peek` reads as not-found. The result hold is about five minutes, longer
than the 30 s op deadline, so gc cannot reach that window.

**`clear` then `format`.** Pane 80×24. It held 200 `SCROLL-<n>` lines and a
1.2 MB line of `x`.

```bash
rex block call -s "$SID" -b "$BID" clear                       # stdout {}
rex block call -s "$SID" -b "$BID" format '{"format":"text","trim":true}'
rex api call session.list_clients "{\"session_id\":\"$SID\"}"
```

Before the clear, `format` without `max_bytes` failed `too_large`. After the
clear (exit 0): `format` returned 1012 bytes of blank rows, `total: 1011`,
with no `SCROLL-` and no `xxxx`. `session.list_clients` listed the app client
`Rex` with the same id before and after. The cli client id changed because
each `rex` call connects again. So `clear` wipes both the scrollback and the
visible screen, and it detaches no client.

**`format` coverage.** Pane 80×24, then `seq 1 200 | sed s/^/SCROLL-/`.

```bash
rex block call -s "$SID" -b "$BID" format '{"format":"text","trim":true,"max_bytes":1000000}'
```

The reply was `{"total":2221,"eof":true}` with 2206 content bytes and 206
non-empty rows. `SCROLL-1` was present, and `SCROLL-200` was the last. So
`format` returns scrollback plus the viewport, not the viewport alone.

**Large capture.** A pane that printed one 1 200 000-byte line of `x`.

```bash
rex block call -s "$SID" -b "$BID" format '{"format":"text"}'                  # exit 1
rex block call -s "$SID" -b "$BID" format '{"format":"text","trim":true,"max_bytes":983040}'
rex block call -s "$SID" -b "$BID" blob_read '{"id":1,"offset":970860,"max_bytes":983040}'
```

Without `max_bytes` the call printed `Error: stream response "control-4"
failed: control response exceeds 1048576 bytes (status=413 code=too_large)`
on stderr, nothing on stdout, and exited 1. `max_bytes: 0` behaves the same
as an absent field. With `max_bytes: 983040` the reply was
`{"id":1,"total":1217315}` with 970 860 content bytes and no `eof`. The
`blob_read` page carried 246 443 data bytes and `eof: true`. So the two
pages cover the 1 217 315-byte capture.

**`send-key` with a good key and a bad key.** The pane ran
`sh -c 'echo READY; read line; echo GOT:$line'`. A `write` typed `MIXED` with
no newline.

```bash
rex send-key -s "$SID" -b "$READ_BID" enter ctrl+                 # exit 2
rex send-key -s "$SID" -b "$READ_BID" ctrl+bogus                 # exit 2
rex send-key -s "$SID" -b "$READ_BID" enter                      # exit 0
```

`enter ctrl+` printed `Error: invalid key "ctrl+": invalid key binding
"ctrl+"`. `ctrl+bogus` printed `Error: invalid key "ctrl+bogus": unknown key
"bogus"`. After each failure the pane still showed `READY` and `MIXED`, with
no `GOT:`. The later `enter` exited 0 and the pane showed `GOT:MIXED`. So the
CLI validates every key before it connects and sends nothing when one key is
bad. The whole key list is atomic on the CLI path the provider uses.

**`process` on a node script.**

```bash
rex window new -s "$SID" --focus=false -- node /tmp/gcrex31-agent.js
rex block call -s "$SID" -b "$NODE_BID" process
```

The reply had `last_exit: null` and `foreground: {pid: 6383, name: "node",
path: "…/nodejs-slim-24.22.2/bin/node", invoked_path: "…/bin/node",
argv0: "node", script: "/tmp/gcrex31-agent.js", cwd: "/private/tmp"}`. It
had no `ancestors` key. So a pane started as `node agent.js` reports `node`
as `name` and as `argv0`, and the script path only in `script`. A name-only
match misses it, and the `script` basename match is required (GCREX-47). A
fish pane in the same probe reported `name: "fish"` and `argv0: "-fish"`,
so `argv0` may carry a leading dash.

## 11. Decisions confirmed (plan D0–D6)

Phase 0 also confirms the plan's decisions against the live surface. The
decisions and their rejected alternatives are ADR-0012 (D0, D2), ADR-0013 (D1)
and ADR-0014 (D3, D4).

| Decision | Confirmation |
|---|---|
| D0 delivery form | Out-of-tree RPP v0 executable via pack `[runtimes.rex]`. §9 records the op set and handshake; `gc runtime check` is the verifier. |
| D1 mapping | session = city, tab = rig, pane = agent. §1; supported by `session.create` + `session.new_window` + `session.new_split`. |
| D2 transport | Shell out to the CLI behind `rex.Client`; the socket protocol is undocumented and revision-numbered (§7). |
| D3 server ownership | Never destroy what we did not create: the shared server (`server.stop` exists and must not be called), other sessions, legacy-labelled sessions, human panes. Do destroy what we did: our panes. The canonical `[city] <city>` session (created in the `FindSession`-miss branch of `provider/internal/provider/provider.go`; the legacy `gc:<city>` label is accepted on read) is ours and **is** destroyed once its last pane is gone, behind the fail-closed empty check (§12, GCREX-31). A server-wide Rex app client is listed on every session, so the client list cannot gate that removal. Never touch the server itself: the one exception is a server the city owns, named by its record (ADR-0026). The version skew in §0 is another reason: it only moves on restart. An opt-in city-owned server is addressable with `GC_REX_SERVER` (`-S`, `gcrex-d3m0i`). The default stays the shared server. Stage 3 (`gcrex-ijj2z`) registers `server-stop` behind the ownership record: it stops only the recorded server (ADR-0026). |
| D4 scope | Local server via the default socket or `-S <host>`; agents run on gc's host. RPP has no declaration for this. |
| D5 sleep tier | Aim for `full` via `report-activity` plus `program_status` (OSC 7501 — emitted by the pane program; Pi does, and gc-managed Pi panes report under Rex). Fall back to `timed_only` if classification proves unreliable. |
| D6 v1 breadth | Core `Provider` + idle/wait + relaunch + metadata sidecar + activity + attachment; skip `ExecProvider` and `DialogProvider`. |

## 12. Open items

- **Resolved since capture.** `format` paging (Phase 1, GCREX-2): the hard
  control-response cap is 1 048 576 bytes; `peek` requests `max_bytes: 983040`
  and follows `id` with `blob_read` until `eof`.
- **`session.destroy` removes only the empty canonical session (GCREX-31).**
  The schema requires an attached connection (or `conflict`) and rejects an
  unknown id with `session_not_found`; `session_id` is mandatory. An earlier
  change (GCREX-65) removed `DestroySession` from `rex.Client` and made `stop`
  close panes only, because the live probe lists a `kind == "app"` client on
  every session (the local app is attached to the server-wide server, not to
  one session). That client list cannot tell a human watching the session from
  the server-wide app (§12 finding 5), so it cannot gate removal: an empty
  canonical session must go. `DestroySession` is back on `rex.Client`, and
  `stop` calls it from one place only, after the pane is closed and the
  incarnation is cleared. The guard, failing closed, is:
  <!-- coderabbit-ai-generated:v1 -->

  <!-- coderabbit-ai-generated-section:v1:3ba588f8dc007031d42853495ce938863a85b0a3b25daa10b0edd7a5d5566884 -->

  1. The caller holds the city-wide state lock (`withStateLock`) for store and
     session mutations. To exclude concurrent launches from any rig,
     `destroyEmptyCitySession` tries to take the per-session launch lock
     exclusively without waiting; if it is busy, the session stays in place.
     `StartNew` holds that same lock in shared mode across the view read and pane
     creation. Teardown holds it across the empty check and destroy. A `StartNew`
     that found the session before it was destroyed retries on
     `session_not_found` (`rex.ErrNotFound`) by finding or creating the session
     again (test `TestStartRecreatesSessionDestroyedBeforeLaunch`).

  <!-- /coderabbit-ai-generated:v1 -->
  2. `session.view` must name this city's canonical label (`[city] <city>`, or the
     legacy `gc:<city>`) and
     carry no windows. A legacy-labelled, foreign or other-city session stays
     (D3), and a session with any pane or block stays.
  3. A view or destroy error keeps the session and returns the error; `Stop`
     reports it. A `session_not_found` on the view or the destroy means the
     session is already gone, which is success.

  The removal is exact: only the session id the closed binding named is a
  candidate, so a duplicate canonical label that another server holds is never
  destroyed. Self-exit of the agent with no later `Stop` still leaves the empty
  shell (no pane-exit watcher; gc v1.5.1 has no such caller). §10 still asserts
  the op's contract from the schema instead of executing it.
- **Empty city session (GCREX-65).** Live record, 2026-11-20 07:09 CET
  (the wall-clock time typed from the operator's shell clock, not a UTC stamp;
  its containing commit `912f392` carries 07:10:44 CET / 06:10:44 UTC, so the
  reading is one minute ahead of the commit — recorded as observed, no
  correction invented; STD-A2), rex
  0.1.0-preview.21 CLI against the running server `0.1.0-preview.20` (rev 16),
  scratch label `gc:gcrex65-scratch` (no real city touched; `gc:my-city` and
  `rex-gas-city` were left alone). One Rex app client (the local Mac app) is
  attached to the server, so it lists on the scratch session too. Every command
  below was actually run in one shell; `$SID` was the shell variable set from
  the create reply:

  ```text
  $ SID=$(rex api call session.create '{"label":"gc:gcrex65-scratch"}' \
          | sed -E 's/.*"session_id":"([^"]+)".*/\1/'); echo $SID
  session:01a1f793-09fb-70bb-9052-13c8f6ab2273
  $ rex window new -s $SID --focus=false scratch -- sleep 2
  window:01a1f793-0a19-747c-99d5-115100841808
  # BEFORE (pane running)
  $ rex session ls
  LABEL               ID
  rex-gas-city        ae020c
  gc:my-city          3f6ccc
  gc:gcrex65-scratch  ab2273
  $ rex session inspect $SID
  session: session:01a1f793-09fb-70bb-9052-13c8f6ab2273
  label: gc:gcrex65-scratch
  active-window: window:01a1f793-0a19-747c-99d5-115100841808
  windows: 1
  clients:
    uid 501 over unix  0s ago  client:01a1f779-7ec2-7518-8f01-351a1750a804
    uid 501 over unix  0s ago  client:01a1f793-0a3b-7148-9569-906e16411447

  WINDOW                                       LABEL    ACTIVE  FOCUSED BLOCK                               BLOCKS
  window:01a1f793-0a19-747c-99d5-115100841808  scratch  true    block:01a1f793-0a0e-73ef-bd73-c04bf3ae2d4a  1
  $ rex api call session.list_clients "{\"session_id\":\"$SID\"}"
  {"clients":[{"client_id":"client:01a1f779-7ec2-7518-8f01-351a1750a804","info":{"kind":"app",...}},{"client_id":"client:01a1f793-0a4d-721b-9323-0f5702eb2712","info":{"kind":"cli",...}}]}
  # AFTER (pane exited, ~5s): the session is still listed, with zero windows
  $ rex session ls
  LABEL               ID
  rex-gas-city        ae020c
  gc:my-city          3f6ccc
  gc:gcrex65-scratch  ab2273
  $ rex session inspect $SID
  session: session:01a1f793-09fb-70bb-9052-13c8f6ab2273
  label: gc:gcrex65-scratch
  active-window: -
  windows: 0
  clients:
    uid 501 over unix  5s ago  client:01a1f779-7ec2-7518-8f01-351a1750a804
    uid 501 over unix  0s ago  client:01a1f793-207d-7a41-9775-b801f1551008
  $ rex api call session.list_clients "{\"session_id\":\"$SID\"}"
  {"clients":[{"client_id":"client:01a1f779-7ec2-7518-8f01-351a1750a804","info":{"kind":"app",...}},{"client_id":"client:01a1f793-208f-7d27-b0ac-15dbd8778141","info":{"kind":"cli",...}}]}
  $ rex api call session.view "{\"session_id\":\"$SID\"}"
  {"revision":3,"session_id":"session:01a1f793-09fb-70bb-9052-13c8f6ab2273","label":"gc:gcrex65-scratch"}
  $ rex api call session.destroy "{\"session_id\":\"$SID\"}"; echo exit=$?
  {}
  exit=0
  $ rex api call session.destroy "{\"session_id\":\"$SID\"}"; echo exit=$?    # again
  Error: stream response "control-1" failed: session session:01a1f793-09fb-70bb-9052-13c8f6ab2273 not found (status=404 code=session_not_found)
  exit=3
  $ rex session ls                       # after destroy: scratch gone
  LABEL         ID
  rex-gas-city  ae020c
  gc:my-city    3f6ccc
  ```

  The `...` elisions inside `session.list_clients` JSON replace the principal,
  version and connection-timestamp fields only; `kind` is shown as returned.
  `session.view` of a still-populated session does include `windows` and
  `active_window_id`; on the empty session both are omitted, so a fresh view
  is the emptiness read. The scratch cleanup is complete: `rex session ls`
  above lists only the two real city sessions.
  `rex session ls` shows short ids (the tail of the session id). The
  unavailable-server branch is recorded from a separate run against a dead
  socket:

  ```text
  $ rex --server unix:///tmp/nonexistent-rex.sock api call session.destroy '{"session_id":"session:01a1f793-09fb-70bb-9052-13c8f6ab2273"}'; echo exit=$?
  Error: no Rex server is running at /tmp/nonexistent-rex.sock. ...
  exit=4
  ```

  Findings: (1) when its last pane exits the session is **not** removed; it stays
  listed with zero windows. (2) An empty `session.view` **omits** `windows`
  (not `"windows":[]`); the CLI decoder sees a nil slice, so `len == 0` is the
  emptiness check on the `session.view` JSON. (3) `session.destroy` through a plain `rex api call`
  returned exit 0 with no `session.attach` and no `conflict`, so the provider
  needs no attach step. (4) A second destroy exits **3**
  (`session_not_found`, maps to `rex.ErrNotFound`); an unreachable server exits
  **4** (`rex.ErrUnavailable`). No new exit-code mapping is needed. (5) An
  attached app client is observed on the session both before and after the pane
  exits, so `kind == "app"` marks an app client present on the session; this
  session-level list cannot tell a client watching this session from the
  server-wide app, so it is not a human-attached signal on its own (§12 skip
  branch). The provider's own connection is the `kind:"cli"` client. (6) `session.destroy` has no revision
  precondition, so a human attaching between the emptiness check and the
  destroy cannot be detected; the window is the `session.view` and the
  `session.destroy`, run back to back under the state flock, and is accepted
  (§12, GCREX-31).
- **Attachment signals.** `session.view` has no `clients` field; attached
  clients come from `session.list_clients`. That is where the D1 risk lands: any
  app client attached to the city session makes every agent in it read as
  attached, so resolve attachment to the active tab / `focused_block_id` and
  report honestly when it cannot be refined. **Resolved (GCREX-4):** the
  provider counts only `info.kind == "app"` clients (its own CLI connection is
  listed too), and reports attached only when the agent's rig tab is the
  session's active window and still contains the agent's pane — Option B tiles
  a rig's agents in one tab, so a human watching that tab sees all of them,
  while an inactive tab's remembered focused block is not visibility. An
  unclassifiable client kind returns an error rather than a false yes.
  **Live-verified:** a fresh scratch session already lists the server-wide Rex
  app client(s), and its first window becomes active even with `focus:false`,
  so a single-agent city still reads attached. **Changed (gcrex-youi):**
  `StartNew` now sends `focus:true` on `session.new_window` only when the name had
  no binding yet, so a brand-new session's tab comes forward; a re-attach, a
  relaunch of a dead pane and a `session.new_split` into an existing tab still
  send `focus:false` and never move the active window. Attachment remains
  session-coarse: the surface cannot say which tab a given client is viewing.
- **Version skew policy.** The CLI is `.20`/rev 16 while the running server is
  `.19`/rev 14. **Resolved (GCREX-6):** server rev 14 is inside the CLI's
  supported range 0..16, so the pilot and promotion need no restarted server;
  none was restarted (D3, ADR-0014). ADR-0017 records the promotion.
- **RPP capability naming.** The plan's `carrier.ops`/`idle-boundary`/`observe.v1`
  vocabulary has no basis in gc 1.5.1 (§9). Rewrite the plan's capability
  language, or confirm a newer gc adds those tokens, before Phase 4.
  **Resolved (GCREX-8):** the plan now uses only the six gc 1.5.1 strings; the
  earlier vocabulary is stated as not in the pinned baseline. GCREX-111 later
  declared `observe.v1` and `city-scoped`, which the edge build defines.
- **Pane process-identity stability:** `block_id` is persisted in the sidecar.
  **Resolved (GCREX-4):** ids are never trusted blindly — a binding is
  re-validated against `session.view`, and a stale or post-restart id is cleared
  and re-resolved by label, so a restart is absorbed.
- **OSC 7501 policy (resolved, GCREX-4; emitter clarified).** The provider does
  not emit OSC 7501 — it cannot, because the pane program owns that stream. Pi
  implements the protocol and gc-managed Pi panes report under Rex
  (live-verified `{"state":"idle","app":"pi"}`), so `program_status` is normally
  populated. `GetLastActivity` prefers `program_status` when Rex reports records
  and otherwise polls `block format`, fingerprinting the output in the activity
  sidecar; it returns which source is in force. The format-poll fallback is the
  documented v1 path. Consuming `program_status` for nudge busy-gating and
  submit confirmation is a separate, still-open item.
- **State directory (resolved, GCREX-4).** Bindings, activity fingerprints and
  metadata live under `$GC_REX_STATE_DIR/<city>`, else
  `$XDG_STATE_HOME/rex-gascity/<city>`, else
  `~/.local/state/rex-gascity/<city>`, one JSON file per `sha256(name)`.
- **Empty-tab teardown (resolved, GCREX-4; amended GCREX-65).** A live probe
  closed a scratch session's only block and `session.view` then reported zero
  windows: Rex removes a tab when its last block closes. Teardown closes blocks
  with `block.close` and never calls `session.close_window`. An empty owned
  session is left in place (above); `Stop` never destroys.
- **Delivery and handshake (resolved, GCREX-5).** `gc-runtime-rex`
  (`provider/cmd/gc-runtime-rex`) is the out-of-tree RPP v0 dispatcher; `pack/pack.toml`
  declares `[runtimes.rex]` with `command = "bin/gc-runtime-rex"` and `protocol = 0`,
  and both `gc runtime check rex` and `gc runtime conformance rex` pass against
  `testdata/city` on the pinned edge build (18/18 checks; conformance 27 of 67
  requirements pass with 39 optional skips and one live-environment failure,
  RPP-OBSERVE-017, which fails identically at the pre-change baseline because a
  Rex app client is attached). The handshake declares version 0, `report-attachment`,
  `report-activity`, `idle-boundary`, `carrier.ops` and `input-outcome` — the
  last three outside the 1.5.1 baseline, declared only in the same change as
  the behavior they gate (`idle` in GCREX-63; the five carrier ops and typed
  exit 80 in GCREX-70) — and `"locality":"local"`. The locality states that
  the Rex server is local to the controller host and is false behind a remote
  tunnel. `proc.exec`/`proc.provision`
  are not declared because `exec`/`provision` stay unimplemented (exit 2).
- **No city in an RPP invocation (resolved, GCREX-17; pilot GCREX-6).** RPP
  carries only the op and session name, and the exec runtime provider passes the
  caller's environment through unchanged, so `GC_REX_CITY`, `GC_CITY_PATH` and
  `GC_CITY` differ between the controller, session processes and nudge pollers.
  The canonical namespace is now caller-independent: `GC_REX_CITY` when set,
  else `default`. `basename(GC_CITY_PATH)` and `GC_CITY` are additional
  read-only namespaces, searched after the canonical one, so a binding written
  by an older build still resolves; deletes cover every namespace. Writes and
  the state lock stay in the canonical directory. Setting `GC_REX_CITY` pins
  the read set to exactly that namespace, so two pinned cities sharing a
  supervisor never cross-resolve. Cities that share a supervisor without
  pinning still share `gc:default`; pinning remains the way to isolate them.
  **Extended (GCREX-35):** an unpinned caller also discovers the sibling city
  state directories under its state base (decoded back to city names and
  trusted only when they re-encode to the same directory), because gc's CLI
  fallback provider is invoked with no `GC_REX_CITY`/`GC_CITY_PATH`/`GC_CITY`
  at all. Reads widen, writes and the lock stay canonical, and revalidation
  against the live `[city] <city>` session keeps a dead city's record from
  answering as running. With no pin an identical name in two live cities
  resolves in read-set order; a pinned caller never reads siblings.
- **Remaining start-config hooks (resolved for the hook/staging fields, GCREX-5/GCREX-56).** The
  dispatcher once ignored the start config's `session_setup`,
  `session_setup_script`, `session_live`, `copy_files` and `overlay_dir`.
  Rex launch options carry no `env` option of their own.
  **Resolved (GCREX-10):** the `env` map is applied. The dispatcher decodes
  `env` from the start config and wraps the launch argv with `env K=V ...`
  (sorted keys) at the command boundary, so a launched pane's process sees
  every managed-session variable. A bare shell (no command) cannot be seeded,
  since Rex has no per-pane env option.
  **Resolved (GCREX-14):** the `nudge` field is decoded and delivered.
  After a successful pane launch, the startup nudge text is written to the
  pane and submitted with Enter, so an agent receives its initial prompt
  immediately. Delivery uses the just-recorded binding's SessionID/BlockID
  directly — no `livePane` re-resolve — so there is no readiness race. The
  nudge is not delivered on a failed launch, an already-running session
  (an already-running session, `StartNew`'s `ErrAlreadyRunning`), or when the
  nudge text is empty. Delivery is best effort: a transport failure is not
  reported as a start failure, so gc never tears down a healthy pane over it.
  **Resolved (GCREX-15):** the `pre_start` hook runs before the pane launches.
  Each entry is executed in order via `/bin/sh -c`, with cwd set to the start
  config's `work_dir` when it already exists and `/` otherwise (mirroring
  runtime-herdr-core's `_setup_cwd`, so a hook may create the work dir) and the
  process environment merged with the start-config `env` map. A non-zero exit
  aborts the launch and leaves no seeded identity or binding behind; after the
  hooks a configured `work_dir` must exist or the start fails. An empty or
  absent `pre_start` is a no-op.
  **Resolved (GCREX-33):** after `pre_start` and the `work_dir` check, the
  provider stages each `pack_overlay_dirs` entry's `per-provider/<GC_PROVIDER>/`
  subtree into the work dir, later entries winning. This is what lets a pack's
  per-provider Pi hook override replace a managed hook the controller's
  preserve predicate would keep.
  **Resolved (GCREX-56):** `copy_files` and `overlay_dir` are staged before
  `pre_start` (a `copy_files` destination that leaves the work dir is refused
  with a warning); `session_setup`/`session_setup_script` run after the launch
  as warnings only; `session_live` warns `SESSION_LIVE_SKIPPED`; `fresh_only`
  refuses a held name with exit 73; and `ready_prompt_prefix`/`ready_delay_ms`
  gate the startup-readiness wait. `process_names` remains unimplemented
  (no Rex process-appeared signal).
- **Rig-tab growth (resolved, GCREX-6).** Always splitting the first pane
  halved it each time (14 splits: 1/2 ... 1/16384). The provider now splits
  the largest-area pane along its longer axis, side `after`, 50%, reading
  geometry from `session.view` `layers[].layout`; with no geometry it falls
  back to the first block, horizontally. A live probe reached 45 panes with no
  layout limit, so no cap was added.

---

## 13. RPP start-config environment and session-name forms (gc 1.5.1)

Added by GCREX-11. Evidence: a captured RPP argv/stdin trace from a live city
(`~/my-city`, rig `my-project`, gc 1.5.1) cross-checked against the gc v1.5.1
source (`internal/session/lifecycle.go`, `internal/agent/session_name.go`,
`cmd/gc/pool_session_name.go`, `cmd/gc/build_desired_state.go`,
`internal/runtime/envsecret.go`, `internal/runtime/fingerprint.go`,
`docs/reference/exec-beads-provider.md`). Every `GC_*` below appeared in the
`start` config `env` map unless the row says otherwise.

### 13.1 Identity encoding (source of truth)

`internal/agent/session_name.go`:

- `SanitizeQualifiedNameForSession`: `/` → `--`, `.` → `__`.
- `UnsanitizeQualifiedNameFromSession` (best effort, not lossless):
  `--` → `/`, `__` → `.`.
- `SessionNameFor(city, agentName, "")` ==
  `SanitizeQualifiedNameForSession(agentName)` when no session template is set.

`cmd/gc/pool_session_name.go`:

- `PoolSessionName(template, beadID) = Sanitize(path.Base(template)) + "-" + beadID`.

### 13.2 Session-name forms

| Form | Observed example | Name rule |
|---|---|---|
| Named agent | `mayor` | `Sanitize(qualified name)` |
| Pool instance (wisp) | `pi-mc-wisp-ybq1` | `PoolSessionName(GC_TEMPLATE, GC_SESSION_ID)` |
| Wisp / session-bead session | `core__control-dispatcher-mc-wisp-6znw` | `PoolSessionName(GC_TEMPLATE, GC_SESSION_ID)` |
| Rig-qualified identity (probe form) | `my-project--core__control-dispatcher`, `my-project--pi` | `Sanitize(rig + "/" + templateBase)` |

A pool instance starts under the runtime name (`pi-mc-wisp-ybq1`,
`core__control-dispatcher-mc-wisp-6znw`); it carries no `--`, so the rig is
present only in `GC_RIG`. gc probes the pool with the rig-qualified identity
(`my-project--core__control-dispatcher`, `my-project--pi`), which is also what
`Unsanitize` derives from a live instance name.

Which op uses which form (observed names):

| Op | Form | Observed argv |
|---|---|---|
| `start` | runtime instance name | `start mayor`, `start pi-mc-wisp-ybq1`, `start core__control-dispatcher-mc-wisp-6znw` |
| `is-running` | runtime instance name and rig-qualified identity | `is-running mayor`, `is-running pi-mc-wisp-ybq1`, `is-running my-project--core__control-dispatcher` |
| `list-running` | rig-qualified sanitized prefix; also short runtime prefixes and empty | `list-running my-project--pi-`, `list-running my-project--core__control-dispatcher-`, `list-running my-project--gc__task-decomposer-`, `list-running pi-`, `list-running` |
| `get-meta` | runtime instance name, and the canonical rig-qualified identity | `get-meta mayor GC_PROVIDER`, `get-meta pi-mc-wisp-ybq1 GC_DRAIN_ACK`, `get-meta core__control-dispatcher-mc-wisp-6znw GC_SESSION_ID`, `get-meta my-project--core__control-dispatcher suspended` |
| `stop`, `nudge`, `peek`, … | runtime instance name | `stop mayor`, `stop pi-mc-wisp-ybq1` |

The provider must therefore resolve a rig-qualified `is-running`/`list-running`
(and a rig-qualified `get-meta`) against a live instance whose primary binding
is the short runtime name (see the alias contract in `docs/rex-provider.md`).
It must not return aliases from `list-running` with an empty prefix: gc's
adoption barrier and dead-session reconciler treat every listed name as a real
session and would mint a phantom orphan bead for an alias.

### 13.3 `GC_*` inventory

The **durable provider contract is exactly `GC_RIG`, `GC_TEMPLATE`, `GC_ALIAS`,
`GC_AGENT`** (GCREX-11). The provider reads these four from the start config to
derive the Rex tab and to record rig-qualified aliases. Every other `GC_*` is
incidental to the provider: present in the start config, but not part of the
provider contract.

Pane labels are display-only and outside the durable contract (GCREX-5qel):
`start` labels a rig-scoped pane `[<agent>] (<identity>)`, resolving the agent
from `GC_TEMPLATE` (agent part) → `GC_ALIAS` → `GC_AGENT` → the `BEADS_ACTOR`
segment after the first `/`; the tag ends at the first `"] "` and a name that
cannot carry a tag keeps the untagged legacy shape. The parenthesis carries the
identity: the whole `GC_SESSION_NAME` for a named/aliased session, or the
marked pool identity `#<bead id>` for an unaliased pool seat whose name
verifies as `Sanitize(agent)+"-"+bead id`. The pool form adds the display-only
`#<GC_SESSION_ID>` tail
(`[gc.implementation-worker] (#mc-wisp-kvqib) #mc-wisp-kvqib`); the tail is
never an identity. The marker inside the parentheses is load-bearing: it is
what keeps `[worker] (seat)` (the town session `seat`) from also naming the
pool seat `worker-seat`. A name that itself starts with the marker is escaped
with one `\`: `[worker] (\#seat)` names the session `#seat`, and an escaped
suffix is never read as a pool identity. The writer escapes a name that starts
with `\` too, so the reader strips exactly one escape.
A blank session name or agent keeps the name-derived label, and town-level
panes keep `[<agent>] (<name>)`. An over-long label is clamped to 128 runes by
two different ladders. The pool form drops its display-only `#` tail first and
never cuts the agent; if the marked identity does not fit, the long form takes
over. The long and town forms keep the identity and cut the agent with `…`,
first with the tail and then without it; only a suffix that cannot fit falls
back to the bare session name. The parenthesis survives the cut, so a clamped
label still names its session; an unmarked untagged short form names nobody.
The launch label, the discovery hint and the recorded label all derive from the
pool-routing-projected env (`launch.Project`), so routing a rewrite of
`BEADS_ACTOR` cannot make them disagree. Discovery reads the marked
parenthesised pool identity or the unmarked full session name and never
re-derives an unmarked suffix as a pool name, so one label cannot name two
sessions. A record-less scan with no start env matches the parenthesised
session name on its own, so resolution never depends on the human-readable
prefix. `GC_SESSION_NAME` and `BEADS_ACTOR`
stay incidental: they only feed this display string.

| Variable | Meaning | When set | Role |
|---|---|---|---|
| `GC_RIG` | rig name (`my-project`); empty for town-level sessions | rig-scoped sessions (empty otherwise) | **Durable**: tab label (`[rig] <rig>`; legacy `Rig: <rig>` accepted on read), alias |
| `GC_TEMPLATE` | qualified template (`my-project/pi`, `my-project/core.control-dispatcher`, `mayor`) | when `Info.Template` is non-empty | **Durable**: alias `Sanitize(GC_TEMPLATE)` |
| `GC_ALIAS` | public routing/display alias (`mayor`, `my-project/core.control-dispatcher`; empty for an unaliased pool instance) | always (explicit empty clears a stale default) | **Durable**: alias `Sanitize(GC_ALIAS)`; first choice for the pane label |
| `GC_AGENT` | durable ownership identity (`mayor`, `mc-wisp-ybq1`, `my-project/core.control-dispatcher`) | when the assignee identity is non-empty | **Durable**: alias `Sanitize(GC_AGENT)` when qualified; pane-label fallback |
| `GC_SESSION_ID` | session/incarnation id (`mc-wisp-ybq1`) | always | incidental |
| `GC_SESSION_NAME` | runtime session name (`pi-mc-wisp-ybq1`) | always | incidental: same value as the `start` argv name, displayed in the pane label |
| `GC_SESSION_ORIGIN` | `named`, `ephemeral`, … | when `Info.SessionOrigin` is non-empty | incidental |
| `GC_INSTANCE_TOKEN` | fence token against stale incarnations | always; secret, may be empty in the env | incidental |
| `GC_CONTINUATION_EPOCH` | conversation identity epoch | always | incidental |
| `GC_RUNTIME_EPOCH` | runtime incarnation counter (generation) | always | incidental |
| `GC_PROVIDER` | gc provider family (`pi`) | agent sessions the manager starts; absent from the control-dispatcher start in the capture | incidental |
| `GC_CITY`, `GC_CITY_PATH` | city root | always (city runtime env) | incidental |
| `GC_CITY_RUNTIME_DIR` | canonical city runtime dir | always | incidental |
| `GC_CONTROL_DISPATCHER_TRACE_DEFAULT` | default control-dispatcher trace path | always | incidental |
| `GC_RIG_ROOT` | rig root path | rig-scoped sessions (empty otherwise) | incidental |
| `GC_DIR` | agent work dir | always (`SyncWorkDirEnv`) | incidental |
| `GC_HOME` | Gas City home (`~/.gc`) | always | incidental |
| `GC_BIN` | gc binary wrapper path (`.gc-wrapped`) | always | incidental |
| `GC_BEADS` | beads provider selector (`bd`) | always | incidental |
| `GC_BEADS_SCOPE_ROOT` | bead-store scope root | always for managed sessions | incidental |
| `GC_DOLT_HOST`, `GC_DOLT_PORT` | Dolt coordinates | always (may be empty) | incidental |
| `GC_DISABLE_USAGE_METRICS` | usage-metrics opt-out (`1`) | when the parent sets it | incidental |
| `GC_SUPERVISOR_PRESERVE_SESSIONS_ON_SIGNAL` | supervisor signal behavior (`1`) | managed-city sessions | incidental |
| `GC_STARTUP_PROMPT_DELIVERED` | launch-only marker that the startup prompt was delivered | some launches (named/restart); absent from the control-dispatcher start | incidental |
| `GC_CONTROLLER_TOKEN` | controller-only token | always; scrubbed to empty at the agent boundary | incidental |
| `GC_SPAWN_ORIGIN`, `GC_TRIGGER_BEAD_ID`, `GC_TRIGGER_BEAD_STORE_REF`, `GC_TRIGGER_WORK_BEAD_ID`, `GC_TRIGGER_WORK_STORE_REF` | demand-spawn markers (`GC_SPAWN_ORIGIN="demand"`) | demand spawns only | incidental |
| `GC_PACKER_PACK` | pack that requested the spawn | pack spawns only | incidental |

`GC_WORKFLOW_TRACE` appears only inside the control-dispatcher launch command
(a `sh -c` prefix), not in the start-config `env` map.

### 13.4 Provider meta keys (get-meta, not start-config env)

gc reads these from the provider over the `get-meta` op, not from the start
config: `GC_PROVIDER`, `GC_SESSION_ID`, `GC_DRAIN_ACK`, `GC_ALIAS`, `GC_AGENT`,
and `suspended`. The capture also shows `get-meta … GC_INSTANCE_TOKEN`, and the
source reads `GC_CONTINUATION_EPOCH` and `GC_RUNTIME_EPOCH` the same way. The
provider serves these from its metadata sidecar (`set-meta`/`get-meta`/
`remove-meta`), which is separate from the launch environment. The meta ops
resolve a rig-qualified alias to the pane's primary name, so a key written
under the runtime instance name is readable under the canonical identity.
