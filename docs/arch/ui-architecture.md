# The Gas City UI target architecture

**Status: proposal, not shipped.** Keep Rex actions, keybindings, prompts,
and pane placement in Lua. Move city discovery and `gc` commands into the
installed `gc-runtime-rex` binary. For status updates, Lua opens a pane and
hands off: the pane sends the request, polls its mail thread, and renders
the reply. The mayor no longer needs to know which Rex server or session to
reach.

See [§10](#10-decisions-and-what-is-still-open) for proposed decisions and open
questions, [§11](#11-what-was-verified-and-what-was-not) for the evidence, and
[the UI reference](../rex-gascity-ui.md) for currently supported behavior.

## 1. What is wrong with today's shape

The extension implements seven actions (`mail_mayor`, `status_update`,
`rigs_suspend`, `rigs_resume`, `rigs_open`, `dashboard`, `doctor`;
`ui/lua/gascity/actions.lua:488-568`). Most of them are Lua programs that write
shell programs:

| Layer | File | Lines | Its job |
|---|---|---|---|
| Action catalogue and bodies | `ui/lua/gascity/actions.lua` | 635 | seven actions, most of them shell-script generators |
| City/import/binding discovery | `ui/lua/gascity/status.lua` | 394 (`M.FILTER` at 31, `M.script` at 122, `M.parse` at 285, `M.binding` at 339, `M.body` at 355, `M.ask` at 378) | answer "which city, which import key, which server owns this pane" by running a shell program in a hidden block and reading the screen |
| Rig discovery | `ui/lua/gascity/rigs.lua` | 134 | the same pattern for `gc rig list --json` (`:63`), plus the `gc rig suspend\|resume <name>` argument vectors (`M.commands` at `:125`) |
| Probe transport | `ui/lua/gascity/probe.lua` | 77 | run that hidden block and poll it until an end marker appears |
| Row codec | `ui/lua/gascity/codec.lua` | 244 | `@@`-framed rows over the screen ([ADR-0001](../adr/0001-ui-status-row-framing.md)) |
| Report renderer (Lua) | `ui/lua/gascity/report.lua` | 175 | doctor-style rendering |
| Report renderer (shell) | `pack/commands/status-update/run.sh` | 217 (`render_text` at 101) | the same rendering, again |
| Provider dispatcher | `cmd/gc-runtime-rex/main.go` | 738 | RPP v0 ops, doctor check/fix |

Status updates show the cost of this split. `M.body` (`status.lua:355`) tells the
mayor to run

```
gc <binding> status-update --server <server> --session <session> --display <display>
```

So the pane has to learn four facts it cannot read directly and ship them in
prose to another agent. Then `run.sh` builds JSON in shell and renders it in
awk. The requesting pane has no request state to show while it waits or to
resume after a timeout.

## 2. The target in one picture

Lua owns the Rex-facing interaction: registering actions, collecting inputs,
and placing panes. Go owns the city-facing work: discovering the city,
running `gc`, and managing the status request and its terminal output.

```mermaid
flowchart TB
  subgraph rexside["controller host (Rex app, Rex server, provider)"]
    client["Lua action evaluator<br/>(app, server, or rex do)"]
    server["rex server"]
    pane["floating layer<br/>gc-runtime-rex ui run status_update"]
    provider["gc-runtime-rex<br/>RPP v0 dispatcher<br/>+ ui subcommands"]
    client -->|"rex.api.call, new_layer"| server
    server -->|"terminal block"| pane
    client -->|"rex.exec: ui actions --json"| provider
  end
  subgraph cityside["city (e.g. /home/admin/Shady_Sands)"]
    gcbin["gc CLI"]
    mayor["mayor session"]
  end
  pane -->|"gc mail send --notify"| gcbin
  pane -->|"gc mail thread --json"| gcbin
  gcbin --> mayor
  mayor -->|"gc mail reply"| gcbin
```

Lua asks the binary for the action list, opens a pane running the binary, and
gets out of the way. The pane talks to the city through `gc mail` only.

### 2.1 The host assumption

The proposal assumes the Rex app, Rex server, and provider binary run on
the same controller host. This extends the provider's local-controller model
to the UI; it does not describe the limits of today's extension. See
[ADR-0012](../adr/0012-ship-the-provider-as-an-out-of-tree-pack-runtime-that-drives-the-rex-cli.md)
and [ADR-0014](../adr/0014-the-provider-never-owns-or-stops-the-shared-rex-server.md).

The assumption matters because a Lua action does not have one fixed home. It
is evaluated by the app, by the server, or by `rex do`, depending on how it was
invoked (`ui/README.md:272-275`). `rex.exec` runs on whichever machine
evaluated it, and that machine need not own the pane. The hidden-block probe
(`probe.lua:1-8`) exists for that case: a block always runs on the pane's
machine. The target drops the case on purpose. If every evaluator is on the
controller host, `rex.exec` and a pane run in the same place, and the binary
path the installer wrote is valid for both. A client attached from another
machine is outside the supported topology. Reinstalling a missing binary can
repair a local install (§6); it does not make a remote client supported.

Same host is not the same account. `ui/install.sh:584-587` gives the stub
the umask mode, not 0600, because "the Rex server may run as another account". The
binary path sits under the installing user's cache, so a server running as
another account must be able to read and execute it — and it can: the installed
binary is `-rwxr-xr-x` (§11). The target therefore needs one host and a
readable cache, not one account (D16).

## 3. One binary, two surfaces

`gc-runtime-rex` today is `gc-runtime-rex <op> <session-name> [args...]`, one
invocation per RPP operation. An unknown op exits 2 (`exitUnknown`,
`cmd/gc-runtime-rex/main.go:34`, returned at `:260`). Two words are already
answered outside the op table: `protocol`, the handshake (`main.go:231`, body
at `:59`), and `version`, which is answered before the provider is built
because the pack's doctor check needs it (`main.go:241`).

The UI adds a third reserved first word beside them:

```
gc-runtime-rex ui actions --json            # the catalogue: static, no gc call
gc-runtime-rex ui choices <source> --json   # one choice list, e.g. rigs
gc-runtime-rex ui run <id> [flags]          # one action
gc-runtime-rex ui whereami --json           # city, import key, binary path
```

`ui` is not an RPP op and `gc` never calls it. The RPP contract
([REX-CONTRACT.md](../REX-CONTRACT.md) §9) and `make conformance` stay unchanged.
Acceptance requires `gc runtime check` and `make conformance` to pass with
`ui` present.

### 3.1 The catalogue

```json
[
  {
    "id": "status_update",
    "title": "Ask the Mayor for a Status Update…",
    "description": "Ask the mayor for a status update, shown in a floating pane of this session.",
    "keywords": "gascity mayor status update report progress",
    "icon": "document",
    "surface": "pane",
    "args": [{ "name": "city", "type": "string", "required": false }]
  },
  {
    "id": "rigs_suspend",
    "title": "Suspend a Rig…",
    "description": "Suspend rigs of the city the pane belongs to.",
    "keywords": "gascity rig suspend agents pause stop",
    "icon": "clock",
    "surface": "exec",
    "args": [{ "name": "city", "type": "string", "required": false },
             { "name": "rigs", "type": "string", "required": false,
               "choices": { "source": "rigs" } }]
  }
]
```

The values are today's (`actions.lua:500-533`). Two of them constrain the
catalogue. Rex's icon set is closed and drops an unknown name
(`actions.lua:73`), so the binary can only name icons Rex already has. And
`rigs` stays optional: today `rex do gascity_rigs_suspend rigs=alpha,beta`
skips the picker (`named_rigs`, `actions.lua:59`), and a missing value opens
it. A `choices` source therefore means "offer these when the value is
missing", not "the value must come from the picker".

| Field | Required | Meaning |
|---|---|---|
| `id` | yes | stable key. Lua registers the Rex action `gascity_<id>`, so the ids keep today's spelling and users' keybindings keep working |
| `title`, `description`, `keywords`, `icon` | yes | what the menu and the picker show |
| `surface` | yes | `pane`, `exec`, or `lua`, below |
| `args` | yes, may be empty | what Lua collects before it runs the action. A choice list is a named `source`, never a command |

The catalogue names no program and carries no `argv`. For binary-backed
operations Lua builds an argument vector using the installed binary path and
the collected values; it does not interpolate them into shell source. A choice list is resolved by `ui choices <source> --json`. The
catalogue is data about what the app can do; it is not a way to launch
something else.

`ui actions` is static: it answers from the binary alone and never calls `gc`.
The Rex client loads the catalogue once per config load, so that call must not
depend on a city being reachable or `gc` being fast. Anything that needs the
city — the binding, the rig list — is resolved later by `ui run`, `ui choices`
or `ui whereami`, when the user has asked for it.

`surface` tells Lua how to dispatch the action after collecting arguments:

| Surface | Actions | Dispatch |
|---|---|---|
| `pane` | `status_update`, `dashboard` | Open a layer running `ui run <id>` for commands that need their own terminal. |
| `exec` | `mail_mayor`, `rigs_suspend`, `rigs_resume` | Invoke `ui run <id>` without opening a pane. Return the result to the Rex action. |
| `lua` | `rigs_open` | Get the selected rig's path from the binary, then open the shell in Rex. The catalogue declares the action; Lua owns placement. |

That covers six of the seven IDs. `doctor` is the seventh, surface `exec`
(D10): `ui run doctor` renders the report, and `--json` gives the same facts as
data — its own path and build, OS and arch, the resolved city and import
binding, the `gc` it resolves, and the cache root. What needs Rex context — the
invoking pane and who invoked it — is added by the client that has it: Lua
chooses where the text goes, opening the report pane for `key` and `palette`
and returning it as the action result otherwise, which is what `gascity_doctor`
does today (`ui/lua/gascity/actions.lua:463-484`). The split is the one the rest
of this document uses: the binary owns rendering, the client places panes.

Choice lookup and execution must agree on the target city. Lua passes the
invoking pane's directory, not the Rex client's working directory, and carries
through an explicit or configured city where the action supports it. If
choice lookup resolves a city, carry that city into execution. If the target
is ambiguous, ask the user to select a city or fail; do not silently pick one.

### 3.2 What the pane app does

`ui run status_update` is a line-mode TUI: it reads keys in raw mode, writes
plain lines, and re-renders in place. It uses no full-screen framework and adds
no module dependency; `go.mod` has none today.

What the pane shows, at roughly 60 columns:

```text
Gas City · Status update — Shady_Sands
────────────────────────────────────────────────────────────
To:      mayor
City:    /home/admin/Shady_Sands
Request: gcg-29107

Waiting for response… 24s
[q] close   [c] copy request ID
```

When the reply lands, the window keeps its header and renders the body where
the waiting text was. The header keeps the reply tied to its request ID.
Treat reply bodies and CLI errors as text, not terminal instructions. The
pane renderer must preserve the control-character filtering in today's
renderer (`pack/commands/status-update/run.sh:64-78`).

The `c` shortcut copies the sanitized body or, while waiting, the sent message
ID and its `gc mail thread <id> --json` line. A program in a Rex terminal can
put text on the client clipboard: the server advertises
`com.superlogical.terminal.clipboard_read`, "Read text that a program in the
terminal copied to the clipboard", keeps each copy for about a minute, and
raises a `clipboard_written` block event (`rex api list`;
`docs/REX-CONTRACT.md:127`). The write sequence the Rex terminal honours is
still `unverified` (§11), so the ID is shown as text too; a client that
ignores the write loses nothing. A user's own mouse selection raises
`selection_copied` (`docs/REX-CONTRACT.md:127`).

`q` ends the app, and the layer closes with it. The terminal flavor closes the
block when its program exits: `exit.on_completion` "Whether to close the
terminal when its program exits. A quick failure leaves it open either way.
Defaults to true." (`rex api call block_creator.list`, option schema). So the
pane app sets no exit option, and today's `"exit":{"on_completion":false}`
(`pack/commands/status-update/run.sh:199`, pinned by `ui/tests/run.lua:2562`)
goes away with the command. The failure path stays on screen without it.

## 4. The wire back: the mail thread, not a mailbox

These observations are from a scratch city on an edge build of `gc`; none
is verified against the pinned version (§11):

- `gc mail send` returns `{"id": "gcg-1", "message": {"thread_id": "thread-dd84…"}}`.
  `gc mail reply gcg-1` returns a new id in the **same** thread with
  `"reply_to": "gcg-1"`.
- `gc mail thread <id> --json` returns every message in the thread with
  `from`, `to`, `body`, `created_at`, `read`, ordered by time.
- A reply carries `reply_to` and a `Re:` subject. `gc mail reply gcg-1` from
  the scratch shell returned `{"id":"gcg-4097","from":"human","to":"human",
  "subject":"Re: gcv probe 1","thread_id":"thread-9858f8dfd568",
  "reply_to":"gcg-1"}`.
- The scratch city rejected an invented sender. `gc mail send --from
  gascity-ui/verify` returned `invalid sender "gascity-ui/verify": session not
  found`. The proposal does not create a managed sender session for each pane.
- A real alias is accepted, whoever sends it: `gc mail send human --from mayor`
  exited 0 and recorded `"from":"mayor"` from a plain shell. The CLI checks
  that the alias exists, not who is claiming it.

The app does not need a mailbox of its own. It sends one request, remembers
the sent message ID, and polls that thread. The reply it renders is the first
message in `messages[]` whose `id` is not the sent ID and whose `reply_to` is
the sent ID — a direct reply to this request (D12). A message without
`reply_to` is shown as thread traffic, never as the answer. `from` is claimed,
not authenticated (§11), so the pane shows it as the sender's own claim and
never gates rendering on it.

`--notify` is not a signal the pane can wait on. It returns success whatever
the recipient's state, and the refusal lives in the wake path, which names the
reason and the remedy (§5, §11). The pane reads the recipient's state before
it calls the request "waiting".

That path was then run end to end against a live mayor, not just the scratch
city: one `gc mail send mayor … --notify` (`gcg-212993`, `notified:true`, one
notify op), the mayor's reply eleven seconds later (`gcg-214017`, `from:
"mayor"`, `Re:` subject, `reply_to: gcg-212993`, same thread), and its lane op
gone from `gc nudge status mayor --json` (`pending 0`, `dead 0`). Selection by
`reply_to` (D12) is therefore what the live thread supports, and a poll every
2s would have rendered the reply on the second try.

```mermaid
sequenceDiagram
  autonumber
  actor U as user
  participant L as Lua extension
  participant A as ui run status_update (pane)
  participant G as gc
  participant M as mayor session
  U->>L: gascity_status_update
  L->>A: new_layer(binary ui run status_update)
  Note over L,A: Lua opens the layer, then the app owns the pane
  A->>A: resolve city and import key
  A->>G: gc mail send mayor --notify -s "Status update requested"
  G-->>A: id gcg-N, thread thread-…
  A->>A: render "Waiting for response…"
  loop Until matching reply or timeout (proposed: 2s, backing off to 10s)
    opt Recipient replies
      M->>G: gc mail reply gcg-N -m "## Summary…"
    end
    A->>G: gc mail thread gcg-N --json
    G-->>A: messages[]
    A->>A: Check for a matching reply
  end
  A->>A: Render the reply or show a timeout
```

The example uses the default recipient, `mayor`; the action must carry
through the configured `recipient` (`ui/lua/gascity/actions.lua:232-245`,
`ui/lua/gascity/config.lua`). The proposed instruction is *“Reply to this
message with the update”* instead of a command carrying a server, a session,
and a display mode.
Nothing about the Rex server travels in the mail.

## 5. The app's states

```mermaid
stateDiagram-v2
  [*] --> Resolving
  Resolving --> Failed: no city, no gc
  Resolving --> Sending: city and gc resolved
  Sending --> Waiting: message id returned
  Sending --> Failed: definite send failure
  Sending --> SendUncertain: delivery outcome unknown
  Sending --> Blocked: recipient cannot run
  Waiting --> Waiting: no reply or transient poll failure
  Waiting --> Rendered: matching reply with a body
  Waiting --> TimedOut: budget exhausted
  TimedOut --> Waiting: r (same thread)
  Rendered --> Sending: r (new mail)
  Failed --> Resolving: r
  Waiting --> [*]: q
  Rendered --> [*]: q
  TimedOut --> [*]: q
  Failed --> [*]: q
  SendUncertain --> [*]: q
  Blocked --> Waiting: r (recheck)
  Blocked --> [*]: q
```

A pane moves from resolution to sending to waiting, then renders a reply or
shows why it could not. `r` depends on the state:

- After a timeout it keeps polling the same thread, because the reply may
  still come and a second mail would only add noise.
- After a rendered reply it sends a new mail, because the user wants a fresh
  update.
- After a definite resolution or send failure it starts again from Resolving.
- A transient poll failure keeps the original message ID and stays within the
  poll budget. Bound each `gc mail thread` invocation by the remaining budget
  so a stalled subprocess cannot prevent a timeout.
- If a send may have succeeded but returned no usable ID, show that delivery
  is uncertain; don't resend as a retry.
- A recipient that cannot run is its own state, not a wait and not a failure
  (D13). `gc mail send --notify` exits 0 and files the wake as a deferred lane
  operation whatever the recipient's state (`"notified":true`,
  `notify_op_ids`), so the send cannot report a refusal. The pane reads the
  state from `gc session list <alias> --json` (`state` is `active`,
  `suspended`, `asleep` or `closed`) and `gc status --json`
  (`controller.running`, `agents[].suspended`), and shows it with the remedy
  the wake path names: agent suspended → `gc agent resume <alias>`; city
  suspended → `gc resume` (§11). Those strings are the CLI's own
  (`cmd/gc/api_state_wake_refusal.go:95`, `:100`). It keeps polling on the slow
  interval, and
  keeps the ID for `q`: the mail is durable and unread, so a later resume
  still answers it.

`q` closes the pane from any state that waits for the user, including Waiting.
A timed-out pane stays open and shows the sent message ID so the user can
inspect the thread by hand. Waiting state is local to the running pane:
`q` stops polling, not delivery, and reopening the action starts a new
request rather than restoring the previous one.

The budget and the poll interval are flags with defaults, not settings in
`gascity.lua`. Lua passes neither. A person who wants other values runs
`gc-runtime-rex ui run status_update --budget 5m` in any pane.

## 6. One path, fixed at install time

The provider is already installed, version-keyed, and self-installing. Verified
paths on a live machine:

| Path | What it is |
|---|---|
| `${GC_RUNTIME_CACHE_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/rex-gascity}/<version>/<os>-<arch>/gc-runtime-rex` | the release binary (`~/.cache/rex-gascity/2026.11.08/linux-arm64/gc-runtime-rex`); `<os>-<arch>` comes from `gc_runtime_bin_dir` (`pack/bin/_lib.sh:54`) |
| `${…cache}/<version>/ui/` | the extension tree (`ui/install.sh:18`, set at `:279`) |
| `pack/bin/gc-runtime-rex` | the self-installing shim (`pack/pack.toml:7-8` wires it as `[runtimes.rex] command`). It fills the cache on first use |

The installer writes one path; Lua does not try to discover the pack via
`gc`. On the tested edge build, `gc config show --json` exposed the import
source, not an installed pack directory, and `gc pack list --json` was
unsupported (unverified on the pinned version, §11).

`ui/install.sh` already writes the load stub with the installed
root (`ui/install.sh:588-596`). The stub is the installer's own file, so it can
carry one more line naming the binary above. There is no second writer and no
resolution logic in Lua.

The installer computes the path using the shim's cache layout, including
when `ui/install.sh` runs without `pack/bin/_lib.sh`. Installing the Lua tree
does not guarantee the binary exists yet: the shim can populate the cache
later. The binary must exist before the Rex client can load the catalogue.

The extension runs that path and only that path. There is no `bin` setting, no
environment override, no `PATH` search, and no program name in the catalogue.
A missing binary prevents catalogue loading, before any action pane can open.
Report the missing path at load and direct the user to repair the provider
install and reload the Rex config. Do not try a second candidate. Once the
binary is available, `ui whereami --json` reports its path without modifying
anything.

This is deliberate. A retargetable menu entry is a config file that runs
arbitrary programs. A fallback would also let a stale stub read one build's
catalogue and run another build's `ui run`. That is exactly the skew that
`ui/version` and the version-keyed cache exist to prevent. The path is decided
once, at install time, next to the tree it belongs to.

### 6.1 `REX_GASCITY_ROOT` goes

The stub reads one override today:
`local root = os.getenv("REX_GASCITY_ROOT") or "<installed root>"`
(`ui/install.sh:591`), documented for "trying a branch"
([rex-gascity-ui.md](../rex-gascity-ui.md), `ui/README.md:95`). With a fixed
binary line beside it, that override is the skew above: a branch's Lua tree
would drive the installed version's binary.

The target deletes it as part of the breaking change (§8). The existing
`ui/install.sh --from-source` installs the Lua tree beside the script. It does
not establish that the installed binary came from the same checkout: two
branches can share a version.

The pairing is per install, not per version, and the stub is the record of it
(D7): one `ui/install.sh` run writes one stub naming the tree it just staged
and the binary beside it, so the two always come from the same run. Two
checkouts at the same version are last-install-wins — there is no cross-build
pairing left to go wrong, only a branch test that replaced the previous one.
What `--from-source` still needs is to stage the Go binary from its own
checkout under the same `<version>/<os>-<arch>` dir and name it in the stub;
today it stages the Lua tree only. That is open (§10).

### 6.2 The pane's `gc`

The pane's `gc` is not a new knob either. It takes `$GC_BIN` when the city set
it and otherwise `gc` from `PATH`. That is how the provider resolves it today
(`internal/provider/nudge.go:304-307`). The extension's own `gc_bin` setting
(`ui/lua/gascity/config.lua:15`) stays what it is — the path for the shell
scripts some actions still run — and never reaches the app.

## 7. Action discovery at load

```mermaid
sequenceDiagram
  participant R as rex client (Lua)
  participant P as gc-runtime-rex
  participant G as gc
  R->>P: rex.exec ui actions --json
  P-->>R: catalogue: id, title, icon, args, surface
  R->>R: register actions, menu, and key bindings

  R->>P: ui choices rigs --json
  P->>G: gc config show --json (city, imports)
  P->>G: gc rig list --json
  G-->>P: config, rigs
  P-->>R: choices
  R->>P: ui run rigs_suspend --rigs rex-gascity
  P->>G: gc rig suspend rex-gascity
  P-->>R: exit code and a typed result
```

At load, Lua asks the binary for the catalogue and registers what it says;
`gc` is not called. When the user runs an action with a choice argument, Lua
fetches the choices, then runs the action, and only those two calls touch the
city.

One call at load supplies metadata for the six actions in the proposed
catalogue. Lua dispatches those actions by surface instead of generating
city commands. `doctor` stays registered separately until its contract is
settled.

**Design gate:** load-time `rex.exec` is `unverified` (§11). The existing calls
are in action paths (`ui/lua/gascity/probe.lua:53`,
`ui/lua/gascity/report.lua:26`). The fallback is a generated snapshot, not
discovery (D15): `ui/lua/gascity/catalogue.lua` holds the same `ui actions
--json` payload, generated by a command and pinned by a Go test that fails when
the two differ, so there is still one source for the metadata. When the binary
cannot run at load, the extension registers from the snapshot; direct
`gascity_<id>` names and existing keybindings keep working, and a run against a
missing binary fails with the reinstall line (§6). `ui actions` is a static
answer (§3.1), so the snapshot cannot go stale against a city.

## 8. What deletes what

| Goes away | Replaced by |
|---|---|
| `pack/commands/status-update/run.sh` (whole file) | the pane app |
| `status.lua` `M.FILTER`, `M.script`, `M.parse`, `M.body`, `M.ask` (about 310 of 394 lines) | `ui whereami` in Go, which reads `gc config show --json` directly |
| `status.lua` `M.binding`, `M.is_this_pack` | `ui whereami` in Go, and they stay only while `dashboard` still resolves the binding Lua-side (`actions.lua:427`) |
| the `@@` rows that only this action used | the binary's own JSON |
| `render_text` in the retired status command | the pane app's renderer |
| `report.lua` | the Go renderer behind `ui run doctor` (D10) |
| `rigs_suspend` / `rigs_resume` shell generators, and `rigs.lua` once `rigs_open` takes its path from the binary | `ui run rigs_suspend`, `ui run rigs_resume` and `ui choices rigs` |
| `REX_GASCITY_ROOT` in the stub (§6.1) | a paired source install, whose contract is still open (§10) |

`codec.lua` and `probe.lua` stay until the last action that uses them moves.
ADR-0001 (the row framing) is superseded when they go.

This is a breaking change. The PR body carries a `Breaking:` line naming:

- the removal of `gc <binding> status-update` and its `--server`, `--session`,
  `--display`, `--template` and `--body-file` flags, which the mail body taught;
- the removal of `REX_GASCITY_ROOT`;
- the controller-host requirement for the new UI (§2.1).

The migration note says “restart the city” and reload the Rex config once
the matching UI and binary are installed. Older request mail still contains
the retired command; request a fresh update from the new UI instead. The
proposal does not keep a compatibility shim.

## 9. Invariants this keeps

- Keep Go in the runtime binary under `cmd/` and `internal/`. The extension
  adds no Go under `ui/` and no Lua under `pack/`.
- `ui/install.sh` stays the only host-side writer. It writes the stub it
  already owns, and only appends to `init.lua`
  ([ADR-0019](../adr/0019-the-ui-ships-from-this-repo-through-one-installer-that-edits-only-init-lua.md)).
- `ui/version` still equals `[pack] version`, so the stub, the tree and the
  binary cache stay one version.
- The RPP op table, the handshake tokens and `make conformance` are untouched.
- Nothing retargets the binary or the tree: no setting, no environment
  variable, no `PATH` search, and no program name in the catalogue (§6).
- Loading the extension never calls `gc` (§3.1).
- No new Go module dependency.

## 10. Decisions and what is still open

These are proposed decisions, not approved ADRs. Record the decisions and
rejected alternatives as ADRs when the work is scheduled.

| # | Decision | Rejected alternative | Why |
|---|---|---|---|
| D1 | The app lives in `gc-runtime-rex` behind a reserved `ui` first word | a separate `gascity-ui` binary | one artifact, one version, already installed on the controller host, already has `gc`, `rex` and namespace code |
| D2 | Poll `gc mail thread` by the sent message ID | a mailbox per pane; pushing into the block | polling needs neither a new session identity nor a Rex input path (§11) |
| D3 | The binary owns the migrated action catalogue; Lua owns Rex interaction | keep the migrated catalogue in Lua | one source for the metadata and execution routes of the migrated actions |
| D4 | A line-mode TUI with no framework | bubbletea/tview | `go.mod` has no dependencies today |
| D5 | The `status-update` command, its pack dir and its renderer are deleted | keep `gc <binding> status-update` as an alias | breaking changes are preferred over legacy paths |
| D6 | The app is the installed binary at one path the installer wrote, and the catalogue names no program | a `bin` setting, an environment override, a `PATH` fallback, or `argv` in the catalogue | a retargetable menu entry is a way to run arbitrary programs, and it would let one build's catalogue drive another build's `ui run` |
| D7 | `REX_GASCITY_ROOT` is deleted | keep it for trying a branch | overriding only the Lua tree lets it drive a binary from a different build |
| D8 | Restrict the UI to the controller host | keep the hidden-block probe for remote evaluators | one install path serves both the Lua evaluator and the pane without a remote probe |
| D9 | `status_update` needs no pack import binding: the city reachable from the pane's directory (or `--city`), `gc`, and the recipient alias | keep resolving `Imports.<key>.Source` first, as the current action does | the wire is `gc mail send` and `gc mail thread`, and the binding only named the `status-update` command that D5 deletes; `mail_mayor` already sends without one (`ui/lua/gascity/actions.lua:121-178`), and requiring the import turns a mail round trip into a pack-installation check |
| D10 | `doctor` is `exec`: the binary renders the report, `--json` gives the same facts, and the client puts the text in a pane or returns it | keep the Lua renderer, or move the pane into the binary | only the client knows the invoking pane and whether a person is looking (`ctx.origin`, §3.1); one renderer, in Go, is what D5 does to the status renderer |
| D11 | `ui run` executes only `surface: "pane"` and `"exec"` ids; a `lua` id exits 2 with the reason | also execute `lua` ids, so a client that is not the extension can call every action | a `lua` action's effect is a placement anchored on the caller — `anchor_id = ctx.block_id`, `focus = true`, `session_id` (`ui/lua/gascity/run.lua:103-131`), `new_layer` on the pane's session (`:78-101`); a binary has no caller handle to anchor to, and adding a `--block` flag would make the binary act on a handle it cannot validate, which is the shape D6 rejects |
| D12 | A reply is the first message in the thread with `id != sent` and `reply_to == sent` | first message that is not the request; mailbox per pane; trusting `from` | `reply_to` is the structural fact that names a direct answer; `from` is a claimed alias that any local sender can set (`gc mail send human --from mayor` exits 0), so it is displayed, never trusted |
| D13 | A recipient that cannot run is a `Blocked` state naming the wake refusal's remedy, still polling slowly | fail fast at send; render an ordinary "waiting" state | `gc mail send --notify` exits 0 and files the wake as a deferred op whatever the recipient's state, so the refusal is only available from state and wake answers (§11); the mail is durable and unread, so a later resume still answers it |
| D14 | `status_update`'s `display` argument and the `status_display` setting are deleted | keep them for a future renderer | the only legal value is `text` (`pack/commands/status-update/run.sh:169-172`: `display $display is not available (text)`), and D5 deletes the renderer they choose |
| D15 | A generated catalogue snapshot, pinned by a test that diffs it against `ui actions --json`, is the fallback when the binary cannot run at load | discover actions lazily, or register nothing and fail the config load | keeps direct `gascity_<id>` names and existing keybindings; `ui actions` is static, so the snapshot cannot drift against a city, only against the binary, which the test catches |
| D16 | One controller host, not one account: the server may run as another account that can read the tree and execute the cached binary | require the server and the installer to share an account | the installer already writes for that case — the stub takes the umask's mode, not 0600 (`ui/install.sh:583-587`), and the installed binary is `-rwxr-xr-x` (§11) |

Still open, and deliberately not decided here:

- A live mayor reply to a *new* mail (§11).
- Whether `rex.exec` may run while the config loads (§7). The snapshot (D15)
  makes this decide which path is primary, not whether the design works.
- How `--from-source` stages a Go binary from its own checkout beside the Lua
  tree it installs (§6.1). The pairing itself is per install (D7).
- Whether a client attached from another machine is ever supported (§2.1).
  Today it is not (D8), and reinstalling cannot make it so.

## 11. What was verified, and what was not

Original observations from 2026-11-29 against a live `rex` server, a scratch city
(`gc init --template minimal --no-start /tmp/gcv`) and one live mail round trip
in the `Shady_Sands` city, by running the commands.
The `gc` on `PATH` was `edge-20261124`, not the pinned `v1.5.1`.

The root `AGENTS.md` asks for two sources per gc claim. Each gc row below has
two: a live run, and the source read at the checked-out tree `~/gascity`
(`gastownhall/gascity`, rev `42f005d69334630c326bb3eac685543a57f47ccf`,
2026-11-24 — the rev the flake pinned for `edge-20261124`, so it is the build
this machine runs). It is not the `v1.5.1` tag `internal/provider/AGENTS.md`
names: rows are sourced against the running edge, and `unverified` against
`v1.5.1` until someone reads that tag. The Rex rows describe the live server
only; [REX-CONTRACT.md](../REX-CONTRACT.md) does not yet pin them.

| Claim | Evidence | Second source |
|---|---|---|
| Mail round trip correlates by thread | `gc mail send` → `gcg-1` / `thread-dd84…`; `gc mail reply gcg-1` → `gcg-1025` in the same thread with `reply_to`; `gc mail thread gcg-1 --json` returns both with bodies | missing: gc source |
| The CLI advertises `--notify` as a request for a recipient turn | `gc mail send --help`: "request a recipient turn (including a managed wake if not running)" | missing: gc source |
| The scratch city rejected an invented sender | `gc mail send --from gascity-ui/verify` → `invalid sender "gascity-ui/verify": session not found` | missing: gc source |
| Imports are JSON, pack dirs are not | `gc config show --json` → `config.Imports.<key>.Source`; `gc pack list --json` → `json_unsupported` | missing: gc source |
| The city list is JSON | `gc cities --json` → `{"cities":[{"name":"Shady_Sands","path":"/home/admin/Shady_Sands"}],…}` | missing: gc source |
| The terminal block advertises no direct write method | `rex api call session.describe_block` on a live block: 15 `api.methods`, listed below | not in REX-CONTRACT.md |
| The pane has no `REX_SERVER` | `env` in a pane: `REX_BLOCK`, `REX_BIN_DIR`, `TERM=xterm-rex`; the `rex` CLI discovers the server on its own | not in REX-CONTRACT.md |
| The binary cache path | `~/.cache/rex-gascity/<version>/<os>-<arch>/gc-runtime-rex` exists for 2026.11.06, .07 and .08 | `pack/bin/_lib.sh:54` |
| A Lua action can be evaluated by the app, the server or `rex do` | `ui/README.md:272-275` | missing: not in REX-CONTRACT.md |
| `--notify` succeeds whatever the recipient's state | `gc mail send mayor -s … -m … --notify --json` → `"notified":true`, `notify_op_ids`, exit 0, while the session was `suspended` and the agent `suspended`; `gc nudge status mayor --json` then listed 4 pending lane ops, `source:"gc:mail"`, `deliver_after` at send time, `expires_at` 24h later | missing: gc source |
| A wake refusal names the reason and the remedy | `gc session wake mayor` → stderr `wake recorded for session gcg-2, but it will not start: agent "mayor" is suspended; run `gc agent resume mayor``, JSON `ok:false`, `code:"op_failed"`, `… failed{refused:will_not_start}`, exit 1; after `gc agent resume mayor` the same call returned `state:"wake_requested"`; under `gc suspend /tmp/gcv` it said `the city is suspended; run `gc resume`` | missing: gc source |
| Session and agent state are readable JSON | `gc session list --json` → `state` ∈ `active`, `suspended`, `asleep`; `gc status --json` → `controller.running`, `agents[].suspended`, `summary.suspended_sessions` | missing: gc source |
| `gc mail list` has no JSON; `gc mail thread` does | `gc mail list --json` → `{"code":"json_unsupported","message":"command \"mail\" does not declare JSON support"}`; `gc mail thread gcg-1 --json` returned `messages[]` | missing: gc source |
| A live mayor replies to a new mail, in the same thread | In the live `Shady_Sands` city: `gc mail send mayor -s "Status update requested" -m "…" --notify --json` → `id:"gcg-212993"`, `thread_id:"thread-6e1f313534cb"`, `notified:true`, `notify_op_ids:["gcg-op-ju6232pprjlw7gychz3yrsid24"]`; 11s later `gc mail thread gcg-212993 --json` → `gcg-214017`, `from:"mayor"`, `subject:"Re: Status update requested"`, `body:"ready"`, `reply_to:"gcg-212993"`; `gc nudge status mayor --json` afterwards → `pending 0`, `in_flight 0`, `dead 0` | missing: gc source |
| A reply carries `reply_to` | `gc mail reply gcg-1 --json` → `{"id":"gcg-4097","subject":"Re: gcv probe 1","thread_id":"thread-9858f8dfd568","reply_to":"gcg-1"}`; `gc mail thread gcg-1 --json` returned both messages, request first | missing: gc source |
| A sender alias is claimed, not authenticated | `gc mail send human --from mayor` → `"from":"mayor"`, exit 0, from a plain shell; an invented alias is refused | missing: gc source |
| A program in the pane can write the client clipboard | `rex api list` → `com.superlogical.terminal.clipboard_read`, "Read text that a program in the terminal copied to the clipboard", copies kept about a minute; `clipboard_written` in `docs/REX-CONTRACT.md:127` | the write sequence itself is unverified |
| A terminal block closes when its program exits | `rex api call block_creator.list` → `exit.on_completion` "Whether to close the terminal when its program exits. A quick failure leaves it open either way. Defaults to true." | not in REX-CONTRACT.md |
| The installed binary is readable and executable by any account | `stat` → `-rwxr-xr-x admin ~/.cache/rex-gascity/2026.11.08/linux-arm64/gc-runtime-rex`; the stub is written with the umask's mode for the same reason (`ui/install.sh:583-587`) | `pack/bin/_lib.sh:54` |

Where each gc row's second source is, in the edge tree:

- `--notify` is the flag text, not a promise: `cmd/gc/cmd_mail.go:1915` (and
  `:2024` for reply) — "request a recipient turn (including a managed wake if
  not running), even with earlier unread mail".
- The send cannot report a wake refusal: `cmd/gc/cmd_mail.go:2373-2391`. A
  nudge error only goes to stderr ("nudge failed"), `notified`
  (`:83`) and `notify_op_ids` record what happened, and the command still exits
  0. That is why §5 has a `Blocked` state read from state, not from the send.
- The refusal text comes from one predicate: `wakeWillNotStart`,
  "CONTRACT v5.9 D8 7(a)'s one will-not-start predicate, shared by
  `gc session wake` and the API wake" (`cmd/gc/api_state_wake_refusal.go:37`),
  with the remedy strings at `:95` (city) and `:100` (any other scope). It is
  `package main`, so `gc-runtime-rex` cannot import it; the pane's copy is a
  citation, and `gc session wake <alias> --json` is the only surface that
  returns the verdict as data.
- `reply_to` is a field of the mail result (`cmd/gc/cmd_mail.go:97`, copied at
  `:120`), and the reply path fills it.
- Sender identity is resolved, not proven: the only check is that the alias
  exists (`cmd/gc/cmd_mail.go:2237`, `invalid sender`), so `--from` names a
  mailbox, not a speaker.
- JSON support is per command, decided by the command's schema
  (`cmd/gc/json_schema.go:148`, "command %q does not declare JSON support"),
  and the authority a script can query is `gc <cmd> --json-schema`, not a
  hand-kept list.
- `gc status --json` carries `suspended` per agent (`cmd/gc/cmd_status.go:118`)
  and `suspended_sessions` on the city (`cmd/gc/cmd_citystatus.go:105`).

The block method list, in full: `blob_read`, `clear`, `clipboard_read`,
`download_begin`, `format`, `input_mode`, `list_dir`, `modes`, `ports`,
`process`, `program_resume_records`, `program_status`, `pwd`, `reset`,
`resize`. None of them writes input. The server does offer `block.event` (a
key press or a paste) and `block.method` (a method the block's creator
provides, which the terminal creator does not).

The scratch-city run is useful evidence for classifying a recipient; the live
round trip below covers delivery and the reply. The following checks remain
open:

- Whether reserving `ui` leaves RPP behavior unchanged. The word is answered
  before the op table and `gc` never emits it, so the boundary should be
  untouched; the gate is `gc runtime check` and `make conformance` with `ui`
  present. Neither was run for this revision: the sandbox has no `go` and no
  `make` (`which go`, `which make` both empty; `make conformance` →
  `make: No such file or directory`). CI must run them. `unverified`.
- Whether `rex.exec` may run while the config loads (§7). The snapshot fallback
  (D15) makes the answer decide which path is primary, not whether the design
  works.
- Whether the Rex terminal honours the clipboard write sequence behind `c`
  (§3.2). The server side is verified; the escape is not.
