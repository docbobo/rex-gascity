# The Gas City UI target architecture

**Status: proposal, not shipped.** Lua keeps Rex actions, keybindings,
prompts, and pane placement. City operations move to `gc-runtime-rex` through
one pack command: `gc rex ui …`. The UI protocol is separate from RPP.

- **Dispatch:** `gc` resolves the city, which must import this pack as `rex`.
  Lua checks the backend's identity and UI protocol, then pins subsequent calls
  to the resolved city root. Release versions are not part of the handshake.
- **Status updates:** Lua opens a pane. The pane sends one request, polls for a
  direct reply by message ID, and renders it. The mayor replies by mail without
  knowing the requesting Rex server or session.
- **Deployment:** The proposal supports a single controller host and account.
  Remote evaluators are outside that scope; cross-account city writes are
  unverified.

See [§10](#10-decisions-and-what-is-still-open) for proposed decisions and open
questions, [§11](#11-what-was-verified-and-what-was-not) for the evidence, and
[the UI reference](../rex-gascity-ui.md) for currently supported behavior.

## 1. Why change the UI?

The extension implements seven actions (`mail_mayor`, `status_update`,
`rigs_suspend`, `rigs_resume`, `rigs_open`, `dashboard`, `doctor`;
`ui/lua/gascity/actions.lua:488-568`). Most of them are Lua programs that write
shell programs:

| Layer | File | Lines | Its job |
|---|---|---|---|
| Action catalogue and bodies | `ui/lua/gascity/actions.lua` | 635 | seven actions, most of them shell-script generators |
| City/import/binding discovery | `ui/lua/gascity/status.lua` | 394 (`M.FILTER` at 31, `M.script` at 122, `M.parse` at 285, `M.binding` at 339, `M.body` at 355, `M.ask` at 378) | answer "which city, which import key, which server owns this pane" by running a shell program in a hidden block and reading the screen |
| Machine discovery | `ui/lua/gascity/machine.lua` | 88 | the same pattern for "which machine, which city, which cities", used by `mail_mayor` (`actions.lua:148`), `status_update` (`:187`) and `doctor` (`report.lua:58`) |
| Rig discovery | `ui/lua/gascity/rigs.lua` | 134 | the same pattern for `gc rig list --json` (`:63`), plus the `gc rig suspend\|resume <name>` argument vectors (`M.commands` at `:125`) |
| Probe transport | `ui/lua/gascity/probe.lua` | 77 | run that hidden block and poll it until an end marker appears |
| Row codec | `ui/lua/gascity/codec.lua` | 244 | `@@`-framed rows over the screen ([ADR-0001](../adr/0001-ui-status-row-framing.md)) |
| `gc` lookup | `ui/lua/gascity/gc.lua` | 63 | shell lines that find `gc` on `PATH`, then in five known places (`:15-21`), or take `gc_bin` |
| Pane-side runner | `ui/lua/gascity/run.lua` | 171 | wrap `gc` commands in a shell script (`M.script` at 36) and run it in a floating layer (`M.pane` at 78) or a hidden block (`M.quiet` at 159); also opens the rig shell (`M.shell` at 103) and the report pane (`M.show` at 134) |
| Shell fragments | `ui/lua/gascity/shell.lua`, `fragments.lua` | 44, 28 | POSIX sh snippets shared by the generators above |
| Mail sender | `ui/lua/gascity/send.lua`, `mail.lua` | 32, 22 | `gc mail send` argument words, run in a floating pane (`send.lua:9`) |
| Report renderer (Lua) | `ui/lua/gascity/report.lua` | 175 | doctor-style rendering |
| Report renderer (shell) | `pack/commands/status-update/run.sh` | 217 (`render_text` at 101) | the same rendering, again |
| Provider dispatcher | `provider/cmd/gc-runtime-rex/main.go` | 778 | RPP v0 ops, doctor check/fix |

Status updates show the cost of this split. `M.body` (`status.lua:355`) tells the
mayor to run

```
gc <binding> status-update --server <server> --session <session> --display <display>
```

So the pane has to learn four facts it cannot read directly and ship them in
prose to another agent. Then `run.sh` builds JSON in shell and renders it in
awk. The requesting pane does not track the request. In the target, an open
pane can resume polling after a timeout without sending another message; it
cannot resume after the pane closes (§5).

## 2. Components and responsibilities

| Component | Owns | Does not own |
|---|---|---|
| Rex Lua extension | Action registration, prompts, and pane placement | City mutations or mail polling |
| `gc` CLI | City selection and dispatch to the imported pack | Rex pane placement |
| Pack UI backend | Action catalogue, city operations, and status pane state and rendering | Rex action registration or session provisioning |

The UI and the RPP provider share an executable, not a protocol. The `ui`
entry point serves the extension; the existing RPP entry points still serve
the Gas City runtime (§3).

```mermaid
flowchart TB
  subgraph rexside["controller host (Rex app, Rex server, gc, pack)"]
    client["Lua action evaluator<br/>(app, server, or rex do)"]
    server["rex server"]
    pane["floating layer<br/>gc rex ui run status_update"]
    gcrex["gc rex ui<br/>(pack command)"]
    provider["gc-runtime-rex ui<br/>(the pack's binary)"]
    client -->|"rex.api.call, new_layer"| server
    server -->|"terminal block"| pane
    client -->|"rex.exec: gc rex ui …"| gcrex
    pane --> gcrex
    gcrex -->|"GC_CITY_PATH, GC_BIN, …"| provider
  end
  subgraph cityside["city (e.g. /home/admin/Shady_Sands)"]
    gcbin["gc CLI"]
    mayor["mayor session"]
  end
  provider -->|"gc mail send --notify"| gcbin
  provider -->|"gc mail thread --json"| gcbin
  gcbin --> mayor
  mayor -->|"gc mail reply"| gcbin
```

Lua registers actions from a generated snapshot of the catalogue. It runs
`gc rex ui …` for the action, or opens a pane that runs it, and gets out of the
way. The backend talks to the city through `gc` only.

### 2.1 The host assumption

The proposal assumes the Rex app, the Rex server, `gc` and the city run on the
same controller host. This extends the provider's local-controller model to
the UI. It does not describe the limits of today's extension. See
[ADR-0012](../adr/0012-ship-the-provider-as-an-out-of-tree-pack-runtime-that-drives-the-rex-cli.md)
and [ADR-0014](../adr/0014-the-provider-never-owns-or-stops-the-shared-rex-server.md).

The assumption matters because a Lua action does not have one fixed home. It
is evaluated by the app, by the server, or by `rex do`, depending on how it was
invoked (`ui/README.md:272-275`). `rex.exec` runs `gc` on whichever machine
evaluated it, and that machine need not own the pane. The hidden-block probe
(`probe.lua:1-8`) exists for that case: a block always runs on the pane's
machine. The target drops the case on purpose (D8). If every evaluator is on
the controller host, `rex.exec` and a pane find the same `gc` and the same city.
A client attached from another machine is outside the supported topology. City
and protocol checks do not detect this topology: both can pass against a city
on the evaluator's machine rather than the pane's machine.

The target also leans on `rex.exec` far more than today's extension does.
Today `rex.exec` runs only `hostname` (`report.lua:26`) and `sleep`
(`probe.lua:53`); every `gc` call runs in a pane or a hidden block
(`run.lua:1-6`). The `exec` surface (§3.1) makes `rex.exec` the transport for
`gc` itself, so Lua must read its exit code and stdout, and keep stderr for the
failure report (§3.4). A live run settles the shape (§11): `rex.exec` returns
`{ok, code, stdout, stderr}`, adds `timed_out` and `signal` when `timeout`
fires, and returns `nil, err` when the program cannot start. It takes a `cwd`
option. It warns about an option it does not know and ignores it, so a
misspelled `cwd` fails visibly in the log, not silently. Rex ships no Lua API
reference, so these facts have one source.

Same host is not the same account. `ui/install.sh:584-587` gives the stub
the umask mode, not 0600, because "the Rex server may run as another account".
Reading the installed tree as another account is supported. But the target
writes to the city's store from two places: the status pane runs
`gc mail send` as the Rex server's account, and `rex.exec` runs
`gc rig suspend` as the account of whichever process evaluated the action
(§2.1). Nobody has checked whether another account can write there. One
account is the supported topology. Another account is `unverified` for the
calls that touch the city, and `doctor` reports the pane's uid next to
the uid that owns the city directory (D16).

### 2.2 The pack is required, as `rex`

Running an action against the city requires this pack under the binding `rex`
(D9). The local `doctor` action can still report why that backend is
unavailable. `gc` names a pack's command namespace by the import binding alone
(`cmd/gc/cmd_commands.go:112-138`, grouped by `BindingName`), with no lookup
by pack name. So a fixed binding is what lets Lua call `gc rex ui …` without
discovering anything. A city that imports the pack under another key gets the
remedy "import this pack as `rex`", from the action and from the pack's
`rex-binding` doctor check (D21).

## 3. One binary, reached through `gc rex ui`

`gc-runtime-rex` today is `gc-runtime-rex <op> <session-name> [args...]`, one
invocation per RPP operation. An unknown op exits 2 (`exitUnknown`,
`provider/cmd/gc-runtime-rex/main.go:34`, returned at `:281`). Two words are
already answered outside the op table: `protocol`, the handshake (`:252`,
body at `:59`), and `version`, which is answered before the provider is built
because the pack's doctor check needs it (`:262`).

The UI adds a third reserved first word beside them, `ui`. People and Lua
reach it through one pack command, `pack/commands/ui/`. Its `run.sh` does
nothing but `exec "$GC_PACK_DIR/bin/gc-runtime-rex" ui "$@"` through the
self-installing shim. `gc` hands a leaf command every word after it as
arguments, with flag parsing off (`cmd/gc/cmd_commands.go:204-214`, `:723-732`;
`TestRunDiscoveredCommand_UsesPackContext`, `cmd/gc/cmd_commands_test.go:71`).
It passes the script's exit code through unchanged (`cmd/gc/main.go:120-127`,
`cmd_commands.go:409-413`):

```
gc rex ui protocol --json            # the UI protocols this pack speaks
gc rex ui actions --json             # the catalogue: static, no gc call
gc rex ui choices <source> --json    # one choice list, e.g. rigs
gc rex ui run <id> [flags]           # one action
gc rex ui whereami --json            # the city gc resolved, and the pane's facts
```

`ui` is not an RPP op and `gc` never sends it as one. The RPP contract
([REX-CONTRACT.md](../REX-CONTRACT.md) §9) and `make conformance` stay unchanged.
Acceptance requires `gc runtime check` and `make conformance` to pass with
`ui` present.

The scope flags `--city` and `--rig` are reserved for `gc`. After the command
words, `gc` accepts them only when they name the command's own city
(`pack-spec.md:639-645`). So `ui` defines no flag by either name, and choosing a
city goes before the binding (§3.2).

`gc` still hands them to the script. The leaf disables flag parsing, so a
pre-binding `gc --city <root> rex ui run x` arrives as
`--city <root> run x` (§11). `gc` has already checked that the value names the
bound city (`checkDiscoveredLeafScope`, `cmd/gc/cmd_commands.go:286-292`). The
backend therefore skips leading `--city`/`--rig` pairs before it reads its own
words, and takes the city from `GC_CITY_PATH` only.

`--json` is not passed through untouched either. `gc` checks whether a command
declares JSON support before it runs it (`cmd/gc/json_schema.go:113-150`). A
pack command declares it with a `schemas/result.schema.json` file next to
`run.sh` (`cmd/gc/cmd_commands.go:201`, `json_schema.go:463-468`). Without it,
`gc` prints a warning to stderr and runs the command anyway, and with
`GC_JSON_CONTRACT_STRICT=1` it refuses `--json` with `json_unsupported` (§11).
So `pack/commands/ui/` ships `schemas/result.schema.json`. With it, `gc` also
answers `gc rex ui --json-schema`. The file only declares support: `gc` does
not check the output against it, and passes the script's stdout and exit code
through unchanged, even for non-JSON output (§11). The backend's own tests
pin the JSON shapes.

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
missing", not "the value must come from the picker". Lua forwards a list
value as one flag with today's comma-separated syntax, `--rigs alpha,beta`.

| Field | Required | Meaning |
|---|---|---|
| `id` | yes | stable key. Lua registers the Rex action `gascity_<id>`, so the ids keep today's spelling and users' keybindings keep working |
| `title`, `description`, `keywords`, `icon` | yes | what the menu and the picker show |
| `surface` | yes | `pane`, `exec`, or `lua`, below |
| `args` | yes, may be empty | what Lua collects before it runs the action. A choice list is a named `source`, never a command |

The catalogue names no program and carries no `argv`. Lua builds the argument
vector `gc rex ui run <id> …` from the collected values. It never interpolates
them into shell source. The catalogue is data about what the app can do. It
is not a way to launch something else.

`ui actions` is static: it answers from the binary alone and never calls `gc`.
Lua does not call it at load. It registers from a generated snapshot of it
(§7).

`surface` tells Lua how to dispatch the action after collecting arguments:

| Surface | Actions | Dispatch |
|---|---|---|
| `pane` | `status_update` | Resolve the city first (§3.2), then open a layer running `gc rex ui run <id>` in the pane's directory. |
| `exec` | `mail_mayor`, `rigs_suspend`, `rigs_resume` | Run `gc rex ui run <id> --json` without opening a pane. Return the result to the Rex action. For `mail_mayor` this is a visible change: today it sends from a floating pane (`send.lua:19-24`), so a person sees the send happen. The app does not show an action's result (`actions.lua:468`), so a successful send from a key or the palette now shows nothing; a failure still surfaces as the action's error. |
| `lua` | `rigs_open` | Take the selected rig's `path` from `ui choices rigs`, then open the shell in Rex. The catalogue declares the action; Lua owns placement. |

`dashboard` is removed from the UI (D20). The pack command `gc rex dashboard`
stays, so people can still run it by hand.

`doctor` is not in the catalogue. Lua always registers `gascity_doctor` itself
(D10), because it has to work when the backend cannot run. When
`gc rex ui run doctor` runs, the backend renders the report. `--json` gives the
same facts as data:

- its own path and build, OS and arch;
- the city `gc` resolved;
- whether that city imports this pack as `rex`;
- the `gc` it resolves;
- the UI protocols it speaks;
- the pane's uid and the uid that owns the city directory.

When `gc rex ui` cannot run, Lua shows a short report naming the step that
failed (§3.4). What needs Rex context — the invoking pane and who invoked it —
is added by the client that has it. Lua opens the report pane for `key` and
`palette` and returns the text as the action result otherwise, which is what
`gascity_doctor` does today (`ui/lua/gascity/actions.lua:463-484`).

**Choice lists.** `ui choices <source> --json` returns `[{value, label, path?}]`.
Rigs carry `path`, which `rigs_open` uses without a second call.

**Results.** `ui run <id> --json` for an `exec` id prints
`{ok, output, data?, error?}`. On exit 0 Lua passes `output` through as the
Rex action result. On exit 1 it raises `error` as the action's error, as
`rigs_move` does today with `gc`'s output (`actions.lua:296-303`). Exit codes:

| Code | Meaning |
|---|---|
| 0 | the action succeeded |
| 1 | the action failed; `error` says why |
| 2 | usage error, unknown id, or a `lua` id (D11) |
| 3 | more input is needed: `{ok:false, needs:{arg, source, choices}}`, so Lua can prompt straight from the payload |

### 3.2 Which city

`gc` finds the city. The binary reads `GC_CITY_PATH` and resolves nothing
itself (D19).

- Without an explicit city, Lua runs `gc` in the invoking pane's directory, and
  `gc` walks up from there (`findCity`, `cmd/gc/city_discovery.go:21`). For
  `exec` actions that is `rex.exec({"gc", "rex", "ui", …}, {cwd = <pane cwd>})`;
  `rex.exec` takes `cwd` (§2.1), so no shell wrapper is needed. For `pane`
  actions the layer is opened with `cwd` set to the pane's directory. The pack
  command runs in the caller's directory, not the city root (§11).
- With an explicit city — the action's `city` argument, or the `city` setting —
  Lua puts it before the binding: `gc --city <value> rex ui …`. `gc` accepts a
  registered name or the exact city root, and does not walk up from a path
  (`cmd/gc/main.go:941-946`, `cmd/gc/city_arg_resolve.go:255`). So the pane's
  directory is never passed as `--city`.
- When no city is found, `gc rex` does not exist yet: pack commands are built
  from the city's config. Lua then prompts from core `gc cities --json`
  (`{cities:[{name,path}]}`, §11) and retries with `gc --city <path>`. It never
  picks a city silently.

Lua checks the protocol (§3.4) and obtains the resolved city root from
`gc rex ui whereami --json` before it opens a pane or fetches choices. It pins
subsequent calls to that root with `gc --city <resolved> rex ui …`. Choices
and execution therefore address the same city, even after a prompt. Before a
destructive action dispatches, Lua reads the city at the confirmed root again
and refuses to dispatch when the name there changed, so a replaced city is
never stopped in the confirmed one's place. The confirmed name also travels
with the stop as `--expect-name`, and the backend compares it with the city at
the root at the moment of the stop, so a city replaced between that recheck and
the dispatch is refused too. `city` is an action input, not a
flag forwarded to `ui run`.

### 3.3 Settings Lua still owns

The backend cannot read `~/.config/rex/gascity.lua`: it is Lua, and the
backend is Go. After the removals in §8, four settings remain
(`ui/lua/gascity/config.lua:14-22`):

| Setting | Reaches the backend as |
|---|---|
| `city` | `gc --city <value>` before the binding (§3.2) |
| `recipient` | `--recipient <alias>` on `ui run mail_mayor` and `ui run status_update` |
| `notify` | `--notify` or `--no-notify` on `ui run mail_mayor` |
| `subject_width` | `--subject-width <n>` on `ui run mail_mayor` |

Lua appends these flags from the settings, not from prompts, so they are not
catalogue `args`. Their names and meaning are part of the UI contract, and a
change to them bumps the protocol (D18). The backend's defaults match
`config.lua`, so a person running `gc rex ui run status_update` by hand gets
the same recipient as the action (D23).

`city` is passed as written. `config.lua:115` keeps a leading `~` for the
pane's machine to expand; under the controller-host assumption (§2.1) Lua can
expand it itself before it builds `gc --city`.

### 3.4 Handshake, and what a failure says

`gc rex ui protocol --json` answers `{"pack":"rex-gascity-runtime","protocols":[2]}`.
The Lua tree speaks exactly one UI protocol, a constant in the generated
snapshot. Before dispatch, Lua checks the response's `pack` and refuses a
foreign backend. It also refuses when its protocol is absent from the list
(D17):

```
this UI speaks ui protocol 2; the city's `rex` pack speaks [3]. Update the pack or the UI.
```

Release versions are never compared at run time. `ui/version` still equals
`[pack] version` for releases (§9), but that rule governs how releases are cut,
not what may talk to what.

Any change to the UI contract bumps the protocol (D18). The contract includes the
catalogue's IDs, arguments and surfaces, the command and JSON interfaces,
and the exit codes. Adding an action bumps it too: otherwise the snapshot would
offer an action the city's pack lacks. Advertising multiple versions would
require a way to select and honor a version for later calls; this proposal
defines only protocol 2.

A failing action names the step that failed and its fix:

1. `gc` is not on `PATH`.
2. No city was found for this directory: offer the `gc cities` prompt. An
   invalid explicit city is an error, not a reason to silently change targets.
3. The city's config does not load: show `gc`'s message, which names the file
   and line.
4. The UI entry point is missing or belongs to another pack: check the `rex`
   binding and that the imported pack includes `ui`. Preserve stderr when the
   pack command exists but fails (for example, a shim install error).
5. The backend's UI protocol does not match: show the mismatch above.

<!-- coderabbit-ai-generated:v1 -->

<!-- coderabbit-ai-generated-section:v1:23fbb0f3642309c1ce71f029d5b5b8f9fce1bc67d88037d631130ba60b5a25a6 -->

<!-- coderabbit-ai-generated-section:v1:9b2b62c1eb6705e6470725d733def316d59a81cbd04501f703fac725133d8aba -->

Steps 2 to 4 look alike from outside. With no city, a broken `city.toml`, or no
`rex` binding, `gc rex ui protocol --json` exits 1 with the same
`json_command_not_found` error on stdout (§11). Only then does Lua run the
read-only core probe in the failed protocol call's working directory. If that
call specified `--city <value>`, the probe runs
`gc --city <value> rig list --json` with the same value; otherwise it runs
`gc rig list --json`, preserving the normal city resolution behavior (§3.2). The result reports the city's state as data
(`cmd/gc/cmd_rig.go:721`, `:985`):

```mermaid
sequenceDiagram
  participant L as Lua extension
  participant G as gc
  alt Protocol call specified a city
    L->>G: gc --city <value> rex ui protocol --json (cwd)
    G-->>L: json_command_not_found
    L->>G: gc --city <value> rig list --json (same cwd)
  else Protocol call had no explicit city
    L->>G: gc rex ui protocol --json (cwd)
    G-->>L: json_command_not_found
    L->>G: gc rig list --json (same cwd)
  end
  G-->>L: city state or error
  L->>L: Diagnose step 2, 3, or 4; prompt only without an explicit city
```

<!-- /coderabbit-ai-generated:v1 -->

| `gc rig list --json` | Step |
|---|---|
| `error.code` `city_resolve_failed` | 2 |
| `error.code` `config_load_failed` | 3 |
| `ok: true` | 4 |

The probe costs about 0.02 s when it fails and 0.9 s when it succeeds on
`Shady_Sands`, so it runs only after the protocol call fails. `gc status --json`
reports the same two codes (`cmd/gc/cmd_citystatus.go:175`, `:190`) but took
2.7 s on `Shady_Sands`. `gc config show --json` is faster but reports both
failures as the generic `command_failed` and puts the reason only in stderr.

`gascity_doctor` shows the same five steps when `gc rex ui run doctor` cannot
run.

### 3.5 What the pane app does

`gc rex ui run status_update` is a line-mode TUI. It reads keys in raw mode,
writes plain lines, and re-renders in place. Raw mode comes from
`golang.org/x/term`, the one module dependency (D4).

In a Rex pane, a pack command gets the pane's terminal on stdin and stderr,
but a pipe on stdout (§11). `gc` hands the child its own `os.Stdin`
(`cmd/gc/cmd_pack_commands.go:116`, wired at `cmd_commands.go:404`) and its
stderr. Its stdout is a `switchableWriter` (`cmd/gc/main.go:217`), not a file,
so Go's `exec` puts a pipe in between and copies. So the app sets raw mode and
reads the size on stdin, and draws on stderr (D24). It refuses to start, with
a one-line message, when stdin or stderr is not a terminal. Writing to stdout
would still reach the pane, through `gc`'s copy, but stdout is not a terminal,
so its size cannot be read and nothing guarantees it is flushed promptly.

Drawing on stderr has one consequence: anything else written there lands on
the screen. `gc` writes diagnostics to stderr, for example the
`tmux state cache: refresh failed …` lines `gc status --json` printed to
stderr in the scratch city, which runs no tmux server. So the app captures the stderr of every `gc` it runs and never lets a
child inherit the terminal. It shows captured text only as filtered text in
its own error lines. It writes nothing to stdout.

What the pane shows, at roughly 60 columns:

```text
Gas City · Status update — Shady_Sands
────────────────────────────────────────────────────────────
To:      mayor
City:    /home/admin/Shady_Sands
Request: gcg-29107  (gc mail thread gcg-29107 --json)

Waiting for response… 24s
[q] close
```

When the reply lands, the window keeps its header and renders the body where
the waiting text was. The header keeps the reply tied to its request ID.
Treat reply bodies and CLI errors as text, not terminal instructions. The
pane renderer must preserve the control-character filtering in today's
renderer (`strip_controls`, `pack/commands/status-update/run.sh:66-80`).

The request ID and its `gc mail thread` line are shown as text, so a user can
select them with the mouse. A user's own selection raises `selection_copied`
(`docs/REX-CONTRACT.md:127`). A copy key is deferred until the clipboard write
sequence is verified against a live Rex terminal (§10, §11).

`q` ends the app, and the layer closes with it. The terminal flavor closes the
block when its program exits: `exit.on_completion` "Whether to close the
terminal when its program exits. A quick failure leaves it open either way.
Defaults to true." (`rex api call block_creator.list`, option schema). So the
pane app sets no exit option, and today's `"exit":{"on_completion":false}`
(`pack/commands/status-update/run.sh:199`, pinned by
`pack/tests/check-status-update.sh:72` and `:153`) goes away with the command.
The Lua panes that keep `on_completion = false` (`ui/tests/run.lua:2640`,
`:2725`) are not affected. The failure path stays on screen without it.

The app is a pure state machine under a thin loop. The pure part is
`state + event → state, lines`. The loop owns the TTY, the clock and the
subprocesses. Tests run at three levels:

- Unit tests drive the pure part: every transition in §5, the `reply_to`
  selection (D12), the control-character filter, and budget timing on a fake
  clock.
- One e2e test runs `gc-runtime-rex ui run status_update` on a pty, against a
  fake `gc` named by `$GC_BIN`, with no Rex.
- `ui/tests/run.lua` stubs `rex.exec`, and checks the argument vectors, the
  `gc cities` prompt and the exit-3 prompt path.

## 4. The wire back: the mail thread, not a mailbox

The pane sends one request and saves the returned **message ID**. It polls
`gc mail thread <message-id> --json`; it does not need a mailbox of its own
or a separate thread ID. Within `messages[]`, the first message whose `id`
differs from the request ID and whose `reply_to` equals that ID is the direct
reply (D12). The request itself and unrelated thread traffic cannot complete
the wait. The subject and `from` are display data, not correlation keys;
`reply_to` identifies the request, not the sender's identity (§11).

A successful `--notify` send does not establish that the recipient can run.
The edge build accepted a request for a suspended recipient; the wake path,
not the mail result, named the reason and remedy (§11). The pane reads
recipient status separately from the thread (§5).

A scratch-city probe and a live mayor round trip on `edge-20261124` support
this correlation method. Neither exercised the proposed pane or polling
schedule (§11).

```mermaid
sequenceDiagram
  autonumber
  actor U as user
  participant L as Lua extension
  participant A as gc rex ui run status_update (pane)
  participant G as gc
  participant M as mayor session
  U->>L: gascity_status_update
  L->>G: gc rex ui protocol --json (in the pane's directory)
  G-->>L: pack identity, supported UI protocols
  L->>G: gc rex ui whereami --json
  G-->>L: resolved city root
  L->>A: new_layer(gc --city <city> rex ui run status_update)
  Note over L,A: Lua opens the layer, then the app owns the pane
  A->>G: gc mail send mayor --notify -s "Status update requested"
  G-->>A: id gcg-N, thread thread-…
  A->>A: render "Waiting for response…"
  loop Until matching reply or timeout (default 10m, polling 2s backing off to 10s)
    opt Recipient replies
      M->>G: gc mail reply gcg-N -m "## Summary…"
    end
    A->>G: gc mail thread gcg-N --json
    G-->>A: messages[]
    A->>A: Check for a direct reply
    opt No direct reply yet
      A->>G: gc session list --json, gc status --json
      G-->>A: session and city status
      A->>A: Update the recipient banner if status is known
    end
  end
  A->>A: Render the reply or show a timeout
```

The example uses the default recipient, `mayor`; the action must carry
through the configured `recipient` (`ui/lua/gascity/actions.lua:232-245`),
which Lua passes as `--recipient` (§3.3). The proposed instruction is *“Reply to this
message with the update”* instead of a command carrying a server, a session,
and a display mode.
Nothing about the Rex server travels in the mail.

## 5. The app's states

```mermaid
stateDiagram-v2
  [*] --> Resolving
  Resolving --> Failed: city or gc gone
  Resolving --> Sending: city and gc resolved
  Sending --> Waiting: message id returned
  Sending --> Failed: definite send failure
  Sending --> SendUncertain: delivery outcome unknown
  Waiting --> Waiting: no reply, transient poll failure, or recipient state changed
  Waiting --> Rendered: matching direct reply
  Waiting --> TimedOut: budget exhausted
  TimedOut --> Waiting: r (same thread)
  Rendered --> Sending: r (new mail)
  Failed --> Resolving: r
  Waiting --> [*]: q
  Rendered --> [*]: q
  TimedOut --> [*]: q
  Failed --> [*]: q
  SendUncertain --> [*]: q
```

A pane moves from resolution to sending to waiting, then renders a reply or
shows why it could not. Lua resolved the city before it opened the pane
(§3.2), so `Resolving` only rechecks the city it was given. `r` depends on the
state:

- After a timeout it keeps polling the same thread with a fresh budget,
  because the reply may still come and a second mail would only add noise.
- After a rendered reply it sends a new mail, because the user wants a fresh
  update.
- After a definite resolution or send failure it starts again from Resolving.
- A transient poll failure keeps the original message ID and stays within the
  poll budget. Bound all poll subprocesses, including the recipient checks,
  by the remaining budget so a stalled command cannot prevent a timeout.
- If a send may have succeeded but returned no usable ID, show that delivery
  is uncertain; don't resend as a retry.

A recipient that cannot run is a banner inside `Waiting`, not a state of its
own (D13). A successful send is not a readiness signal (§4). The recipient
checks read:

- Read `gc session list --json` and match the recipient in the returned rows;
  `session list` takes no positional alias on the edge build (§11).
- Read `gc status --json` for city and agent status. If the recipient cannot
  be matched or either check fails, treat that part of the status as unknown
  and keep polling the mail thread.

The banner is advisory. Show `gc agent resume <alias>` when the status
explicitly says the agent is suspended, and `gc resume` when city suspension
is confirmed (§11). Do not infer suspension from a stopped controller or an
asleep session, and do not call `gc session wake` just to obtain a diagnosis.
Poll at the slow interval while the banner shows. A matching reply takes
precedence over the banner, and the wait budget still applies.

`q` closes the pane from any state that waits for the user, including Waiting.
A timed-out pane stays open and shows the sent message ID so the user can
inspect the thread by hand. Waiting state is local to the running pane:
`q` stops polling, not delivery, and reopening the action starts a new
request rather than restoring the previous one.

The budget and the poll interval are flags with defaults, not settings in
`gascity.lua`. The budget defaults to 10 minutes. Polling starts at every 2
seconds and backs off to every 10. Lua passes neither. A person who wants other
values runs `gc rex ui run status_update --budget 30m` in any pane of the city.

## 6. Install and `gc`

The UI installer writes no path to the backend. Lua runs `gc rex ui …`, and
`gc` runs whatever pack the city imports as `rex`. The pack's `bin/` shim
fills the version-keyed cache on first use, as it already does for the
runtime:

| Path | What it is |
|---|---|
| `${GC_RUNTIME_CACHE_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/rex-gascity}/<version>/<os>-<arch>/gc-runtime-rex` | the release binary (`~/.cache/rex-gascity/2026.11.08/linux-arm64/gc-runtime-rex`); `<os>-<arch>` comes from `gc_runtime_bin_dir` (`pack/bin/_lib.sh:54`) |
| `${…cache}/<version>/ui/` | the extension tree (`ui/install.sh:18`, set at `:279`) |
| `pack/bin/gc-runtime-rex` | the self-installing shim (`pack/pack.toml:7-8` wires it as `[runtimes.rex] command`); `pack/commands/ui/run.sh` execs it too |

Lua and the pane launch the outer `gc` from `PATH`. For calls back into `gc`,
the backend uses the `GC_BIN` supplied by that invocation (upstream
`docs/reference/specs/pack-spec.md:630`; `cmd/gc/cmd_commands.go:434-445`,
`:489-494`, §11). There is no Lua `gc_bin` setting or search of known install
places. If the outer `gc` cannot be found, say "`gc` is not on `PATH`" (§3.4).

Nothing retargets the backend from the Rex side. There is no binary path, no
`bin` setting, no environment override and no program name in the catalogue.
What runs is decided by the city's own import, which the user controls through
`gc` (D6). The protocol handshake (§3.4) catches a Lua tree paired with a pack
that speaks another contract.

### 6.1 `REX_GASCITY_ROOT` goes

The stub reads one override today:
`local root = os.getenv("REX_GASCITY_ROOT") or "<installed root>"`
(`ui/install.sh:591`), documented for "trying a branch"
([rex-gascity-ui.md](../rex-gascity-ui.md), `ui/README.md:95`). The target
deletes it as part of the breaking change (§8).

Trying a branch means pairing both halves from the checkout (D7):

- Import the pack from the checkout and use a backend built from that same
  checkout. Keep it isolated from the normal runtime cache.
- Use `ui/install.sh --from-source` for the Lua tree.

A local import is not enough by itself. The current shim reads `[pack] version`
then executes the cached release or fetches the release asset; it does not
build the checkout (`pack/bin/gc-runtime-rex:18-48`, `:103-106`). How the source
build is supplied to the shim without replacing a released runtime is still
open (§10). A successful handshake proves protocol compatibility, not source
provenance.

## 7. Action registration at load

```mermaid
sequenceDiagram
  participant R as rex client (Lua)
  participant G as gc rex ui
  participant C as gc (city)
  R->>R: register actions from catalogue.lua (no exec, no gc)

  Note over R,G: At action time, check protocol and pin the city (§3)
  R->>G: gc --city <city> rex ui choices rigs --json
  G->>C: gc rig list --json
  C-->>G: rigs
  G-->>R: [{value, label, path}]
  R->>G: gc --city <city> rex ui run rigs_suspend --rigs rex-gascity --json
  G->>C: gc rig suspend rex-gascity
  G-->>R: {ok, output} and an exit code
```

At load, Lua registers from `ui/lua/gascity/catalogue.lua`. That is a snapshot
of `gc-runtime-rex ui actions --json` plus the UI protocol constant, written by
`make catalogue` and marked "generated, do not edit" (D15). Loading calls
neither `rex.exec` nor `gc`. A missing or broken backend shows up only when an
action runs, with the step that failed (§3.4). Direct `gascity_<id>` names and
existing keybindings keep working.

A Go test in `provider/cmd/gc-runtime-rex` compares the committed snapshot with freshly
generated output and points to `make catalogue` on drift. `pack/tests/verify.sh`
runs the same check. Snapshot equality cannot by itself detect a missing protocol
bump if both files were updated. That check needs a previous contract baseline
(D18); its form is open (§10). The generated file is Lua data, not Go.

## 8. What deletes what

| Goes away | Replaced by |
|---|---|
| `pack/commands/status-update/` (whole command) and `pack/tests/check-status-update.sh` | `gc rex ui run status_update` and its Go tests (§3.5) |
| the `status-update` sections of `docs/rex-gascity-ui.md:148-149` and `docs/rex-runtime-pack.md:182-190` | the reference docs describe `gc rex ui` instead |
| `status.lua` (whole file) | `gc` finds the city; no action needs the import key (D9) |
| `machine.lua` (whole file) | `gc` finds the city; `doctor`'s machine facts come from `ui run doctor --json` |
| `rigs.lua` (whole file) | `ui choices rigs`, `ui run rigs_suspend`, `ui run rigs_resume` |
| `probe.lua`, `codec.lua` | nothing: nothing reaches a remote pane any more (D8). ADR-0001 is superseded |
| `gc.lua` and the `gc_bin` setting | `gc` from `PATH` (§6) |
| `shell.lua`, `fragments.lua` | nothing: Lua no longer writes shell (§3.1) |
| `run.lua`'s script builders (`M.script`, `M.quiet`) | `rex.exec` of an argument vector (§3.2). Its placement helpers (`M.pane`, `M.shell`, `M.show`) stay, because Lua still owns placement |
| `send.lua`, `mail.lua` | `ui run mail_mayor` (§3.1) |
| `message.lua` | nothing: `init.lua` does not load it; only `ui/tests/run.lua:19` requires it |
| `report.lua` and `ansi.lua`, which only it uses | the Go renderer behind `ui run doctor`, and a five-step failure report in `actions.lua` (§3.4, D10) |
| `render_text` in the retired status command | the pane app's renderer |
| the `dashboard` action | nothing in the UI; `gc rex dashboard` stays (D20) |
| the `pack_binding` setting | the fixed binding `rex` (D9) |
| `status_update`'s `display` argument and the `status_display` setting | nothing (D14) |
| `REX_GASCITY_ROOT` in the stub (§6.1) | importing the pack from the checkout plus `--from-source` (D7) |

This is a breaking change. The PR body carries a `Breaking:` line naming:

- the removal of `gc <binding> status-update` and its `--server`, `--session`,
  `--display`, `--template` and `--body-file` flags, which the mail body taught;
- the removal of the `gascity_dashboard` action;
- `gascity_mail_mayor` sending without a floating pane (§3.1);
- the removal of the `gc_bin`, `pack_binding` and `status_display` settings;
- the removal of `REX_GASCITY_ROOT`;
- the requirement that the city imports this pack as `rex`;
- the controller-host requirement for the new UI (§2.1).

The upgrade note should explain how to update the city import and remove
retired UI settings, then reload the Rex config once the matching UI and pack
are installed. A retired setting left in `gascity.lua` is logged as an unknown
setting and ignored (`config.lua:104`); it does not stop the extension from
loading. Older request mail still contains the retired command: request
a fresh update from the new UI instead. This proposal does not change the
format of provider state or labels.

## 9. Invariants this keeps

- Keep Go in the runtime module under `provider/`. The extension adds no Go
  under `ui/` and no Lua under `pack/`. `pack/commands/ui/run.sh` is shell.
- `ui/install.sh` stays the only host-side writer. It writes the stub it
  already owns, and only appends to `init.lua`
  ([ADR-0019](../adr/0019-the-ui-ships-from-this-repo-through-one-installer-that-edits-only-init-lua.md)).
- `ui/version` still equals `[pack] version` for releases. At run time, the UI
  and the backend agree by UI protocol, not by version (§3.4).
- The RPP op table, the handshake tokens and `make conformance` are untouched.
<!-- coderabbit-ai-generated:v1 -->

<!-- coderabbit-ai-generated-section:v1:d0dad939b20fcf211321decea80331e4b3fccd0ce2e13f7f7bf5870a546413a9 -->

<!-- coderabbit-ai-generated-section:v1:4f99d7437b4d99894a32fe27fb0f5abc6ddfba867ba5e211219a9c13fe1e93b8 -->

- Lua runs only `gc rex ui …`, `gc cities --json` and the failure-path probe
  `gc [--city <value>] rig list --json` (§3.4), with `gc` from `PATH`.
  No setting, environment variable or catalogue entry names a program (§6).

<!-- /coderabbit-ai-generated:v1 -->
- Loading the extension never calls `rex.exec` or `gc` (§7).
- No module dependency beyond `golang.org/x/term` and the `golang.org/x/sys` it
  pulls in. `go.sum` is committed; there is no `vendor/` (D4, D22).

## 10. Decisions and what is still open

These are proposed decisions, not approved ADRs. Record the decisions and
rejected alternatives as ADRs when the work is scheduled.

| # | Decision | Rejected alternative | Why |
|---|---|---|---|
| D1 | The app lives in `gc-runtime-rex` behind a reserved `ui` first word, reached through one pack command, `gc rex ui` | a separate `gascity-ui` binary; one pack command per action (`gc rex <action>`) | one artifact, already shipped with the pack, already has `gc`, `rex` and namespace code; one `ui` entry can still run a non-Go script from the pack later |
| D2 | Poll `gc mail thread` by the sent message ID | a mailbox per pane; pushing into the block | polling needs neither a new session identity nor a Rex input path (§11) |
| D3 | The binary owns the action catalogue; Lua owns Rex interaction | keep the catalogue in Lua | one source for the metadata and execution routes |
| D4 | A line-mode TUI on `golang.org/x/term`, no framework | bubbletea/tview; a hand-rolled `ioctl` via `syscall` | `x/term` is the smallest correct raw-mode implementation; a framework is a dependency tree for a screen of plain lines |
| D5 | The `status-update` command, its pack dir and its renderer are deleted | keep `gc <binding> status-update` as an alias | breaking changes are preferred over legacy paths |
| D6 | Lua runs only `gc rex ui`, with `gc` from `PATH`, and the catalogue names no program | call the installed binary directly at a path the installer wrote; a `bin` or `gc_bin` setting; a search of known `gc` install places | the UI and the pack are a pair, so the city's imported pack is the backend; `gc` already supplies the city and the `GC_*` environment; a program named by the catalogue or a setting is a way to run arbitrary programs |
| D7 | `REX_GASCITY_ROOT` is deleted; a branch test pairs a source-built backend with `--from-source` Lua (§6.1) | keep it; stage a branch binary beside the release cache | overriding only the Lua tree pairs it with the wrong backend; writing the release cache would also swap the city's RPP runtime |
| D8 | Restrict the UI to the controller host | keep the hidden-block probe for remote evaluators | `rex.exec` and a pane then find the same `gc` and city without a remote probe |
| D9 | City-backed actions require this pack under `rex`; local `doctor` can diagnose its absence | work without the pack, as `mail_mayor` does today; discover the binding or take it from `pack_binding` | the UI and the pack are a pair; `gc` names the namespace by binding only (`cmd/gc/cmd_commands.go:112-138`), so a fixed binding removes all discovery from Lua |
| D10 | Lua always registers `doctor`; the backend renders the report, and Lua shows the failed step when the backend cannot run | register `doctor` from the catalogue; keep `report.lua` | `doctor` must work exactly when the backend is broken; only the client knows the invoking pane and whether a person is looking (`ctx.origin`) |
| D11 | `ui run` executes `pane` and `exec` IDs plus the reserved diagnostic `doctor`; a `lua` ID exits 2 with the reason | also execute `lua` ids | a `lua` action's effect is a placement anchored on the caller — `anchor_id = ctx.block_id`, `focus = true`, `session_id` (`ui/lua/gascity/run.lua:103-131`), `new_layer` on the pane's session (`:78-101`); a binary has no caller handle to anchor to |
| D12 | A reply is the first message in the thread with `id != sent` and `reply_to == sent` | first message that is not the request; mailbox per pane; trusting `from` | `reply_to` is the structural fact that names a direct answer; `from` is a claimed alias (`gc mail send human --from mayor` exits 0), so it is displayed, never trusted |
| D13 | A recipient that cannot run is a banner inside `Waiting`, rechecked every poll, naming the wake refusal's remedy | a separate `Blocked` state; fail fast at send; a plain "waiting" | A successful `--notify` send does not establish readiness (§11); a banner keeps one budget and does not block a reply |
| D14 | `status_update`'s `display` argument and the `status_display` setting are deleted | keep them for a future renderer | the only legal value is `text` (`pack/commands/status-update/run.sh:169-172`), and D5 deletes the renderer they choose |
| D15 | Lua registers actions only from a generated snapshot, pinned by a Go test and `verify.sh` | call `ui actions` with `rex.exec` at load; discover actions lazily | a load-time `rex.exec` would run `gc` on every config reload, and an empty or failing answer would empty the menu exactly when the backend is broken; the snapshot keeps names and keybindings working |
| D16 | One controller host and one account are supported; another account is `unverified` for calls that touch the city, and `doctor` reports both uids | require one account outright; claim another account works | the tree is readable by any account (`ui/install.sh:584-587`, §11), but nobody has checked writes to the city's store from another account |
| D17 | The UI and the backend agree by a UI protocol number, from `gc rex ui protocol --json` | compare `ui/version` with the pack's version; no check | a pair should be able to evolve without lockstep releases; the protocol names the contract, not the build |
| D18 | Any change to the UI contract bumps the protocol, including a new action | additive changes keep the protocol | the snapshot would otherwise offer an action the city's pack lacks; one integer and no partial compatibility is what a test can enforce |
| D19 | `gc` resolves the city from the pane's directory or `gc --city`; when none is found, Lua prompts from `gc cities --json` | the binary resolves the city; pass the pane's directory as `--city`; `ui choices cities` | `gc --city` takes only the exact root (`cmd/gc/main.go:941-946`), and `gc rex` does not exist until a city is found |
| D20 | The `dashboard` action is removed from the UI; the pack command stays | migrate it into the binary; keep a Lua binding resolver for it | not needed now; it was the last user of the Lua binding resolver |
| D21 | A `rex-binding` doctor check probes `gc rex ui protocol` | match each import's source in `gc config show --json` | the probe checks the endpoint the UI will call. Report why the probe failed; a failed probe alone does not prove the pack is bound under another name |
| D22 | `go.sum` is committed and nothing is vendored | vendor `x/term` and `x/sys` | the release build is a plain `go build` (`.github/workflows/release.yml:88`); vendoring adds a tree for two modules |
| D23 | Lua passes the remaining settings (`recipient`, `notify`, `subject_width`) to `ui run` as flags; the backend's defaults match `config.lua` (§3.3) | the backend reads `gascity.lua`; settings become catalogue `args` | the backend is Go and cannot evaluate a Lua settings file; `args` are what a person is prompted for, and nobody should be prompted for the recipient |
| D24 | The pane app reads keys and size on stdin and draws on stderr (§3.5) | draw on stdout; open `/dev/tty` | `gc` gives a pack command a pipe on stdout and the terminal on stdin and stderr (§11); `/dev/tty` was not tested. The cost is that child `gc` stderr must be captured, never inherited (§3.5) |

Still open, and deliberately not decided here:

- How a branch test supplies its source-built backend without touching the
  released runtime cache (§6.1).
- What baseline detects an unchanged protocol number after a contract change
  (§7).
- A copy key in the pane, once the clipboard write sequence is verified (§3.5).
- Whether a client attached from another machine is ever supported (§2.1).
  The target does not support it (D8); this is not a claim about the shipped UI.

## 11. What was verified, and what was not

Original observations from 2026-11-29 against a live `rex` server, a scratch
city (`gc init --template minimal --no-start /tmp/gcv`) and one live mail round
trip in the `Shady_Sands` city, by running the commands. A second round the
same day settled the `rex.exec`, pack-command and city-probe questions, with a
scratch city and a throwaway pack imported as `rex`. The `gc` on `PATH` was
`edge-20261124`, not the pinned `v1.5.1`.

The root `AGENTS.md` asks for two sources per gc claim. The table records
observations and source references separately; where either is missing, the
row is not fully corroborated. Upstream code references are to
`gastownhall/gascity` rev `42f005d69334630c326bb3eac685543a57f47ccf`, the
revision pinned for `edge-20261124`. The pinned `v1.5.1` tag named in
`provider/internal/provider/AGENTS.md` was not available in the local gc checkout, so
these findings were not checked against that tag. The edge build supports
this proposal, but compatibility with `v1.5.1` is unverified. Recheck the
contracts against the supported `gc` version before shipping. For Rex, the table
distinguishes live observations from what [REX-CONTRACT.md](../REX-CONTRACT.md)
documents.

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
| A `--notify` send succeeded for a suspended recipient | `gc mail send mayor -s … -m … --notify --json` → `"notified":true`, `notify_op_ids`, exit 0, while the session was `suspended` and the agent `suspended`; `gc nudge status mayor --json` then listed 4 pending lane ops, `source:"gc:mail"`, `deliver_after` at send time, `expires_at` 24h later | missing: gc source |
| A wake refusal names the reason and the remedy | `gc session wake mayor` → stderr `wake recorded for session gcg-2, but it will not start: agent "mayor" is suspended; run `gc agent resume mayor``, JSON `ok:false`, `code:"op_failed"`, `… failed{refused:will_not_start}`, exit 1; after `gc agent resume mayor` the same call returned `state:"wake_requested"`; under `gc suspend /tmp/gcv` it said `the city is suspended; run `gc resume`` | missing: gc source |
| Session and agent state are readable JSON; `session list` takes no positional alias | Scratch responses included `sessions[].state`, `controller.running`, `agents[].suspended`, and `summary.suspended_sessions`. `gc session list --help` on `edge-20261124` shows `gc session list [flags]` and describes the JSON rows. | `cmd/gc/cmd_session.go:794-845` (`Args: cobra.NoArgs`); `cmd/gc/cmd_status.go:118`, `cmd/gc/cmd_citystatus.go:105` |
| `gc mail list` has no JSON; `gc mail thread` does | `gc mail list --json` → `{"code":"json_unsupported","message":"command \"mail\" does not declare JSON support"}`; `gc mail thread gcg-1 --json` returned `messages[]` | missing: gc source |
| A live mayor replies to a new mail, in the same thread | In the live `Shady_Sands` city: `gc mail send mayor -s "Status update requested" -m "…" --notify --json` → `id:"gcg-212993"`, `thread_id:"thread-6e1f313534cb"`, `notified:true`, `notify_op_ids:["gcg-op-ju6232pprjlw7gychz3yrsid24"]`; 11s later `gc mail thread gcg-212993 --json` → `gcg-214017`, `from:"mayor"`, `subject:"Re: Status update requested"`, `body:"ready"`, `reply_to:"gcg-212993"`; `gc nudge status mayor --json` afterwards → `pending 0`, `in_flight 0`, `dead 0` | missing: gc source |
| A reply carries `reply_to` | `gc mail reply gcg-1 --json` → `{"id":"gcg-4097","subject":"Re: gcv probe 1","thread_id":"thread-9858f8dfd568","reply_to":"gcg-1"}`; `gc mail thread gcg-1 --json` returned both messages, request first | `cmd/gc/cmd_mail.go:97`, `:120` expose `reply_to` in mail results; `:3039-3064` writes thread messages as JSON |
| A sender alias is claimed, not authenticated | `gc mail send human --from mayor` → `"from":"mayor"`, exit 0, from a plain shell; an invented alias is refused | missing: gc source |
| A program in the pane can write the client clipboard | `rex api list` → `com.superlogical.terminal.clipboard_read`, "Read text that a program in the terminal copied to the clipboard", copies kept about a minute; `clipboard_written` in `docs/REX-CONTRACT.md:127` | the write sequence itself is unverified |
| A terminal block closes when its program exits | `rex api call block_creator.list` → `exit.on_completion` "Whether to close the terminal when its program exits. A quick failure leaves it open either way. Defaults to true." | not in REX-CONTRACT.md |
| The installed binary is readable and executable by any account | `stat` → `-rwxr-xr-x admin ~/.cache/rex-gascity/2026.11.08/linux-arm64/gc-runtime-rex`; the stub is written with the umask's mode for the same reason (`ui/install.sh:584-587`) | `pack/bin/_lib.sh:54` |
| A pack's commands live under the import binding, `gc <binding> <words>` | `addDiscoveredCommandsToRoot` groups entries by `BindingName` and adds one namespace per binding, skipping one that shadows a core command (`cmd/gc/cmd_commands.go:112-138`) | conflict: the doc comment at `internal/config/config.go:1189` says "gc <pack-name> <command-name>", while the code groups by binding. The code is followed here; missing: live run (`gc rex` was not imported in `Shady_Sands`) |
| A leaf pack command gets the words after it as arguments, and its exit code passes through | `DisableFlagParsing` on the leaf (`cmd/gc/cmd_commands.go:204-214`); trailing words sliced into `commandArgs` (`:723-732`); `exitForCode` keeps the code (`cmd/gc/main.go:120-127`) | `TestRunDiscoveredCommand_UsesPackContext` (`cmd/gc/cmd_commands_test.go:71`, `args=hello world`) covers argument delivery; live: a script's `exit 3` came back from `gc rex ui` as exit 3, and `--flag "a b"` arrived as two words, unquoted |
| A pack command gets the city's environment, and `--city` after the words must name its own city | `GC_BIN`, `GC_CITY_PATH`, `GC_PACK_DIR`, … set at `cmd/gc/cmd_commands.go:434-438` | `docs/reference/specs/pack-spec.md:626-645`; live: run from `cityA/agents`, the script saw `GC_CITY_PATH=…/cityA`, `GC_BIN=…/gascity-edge-20261124/bin/.gc-wrapped` and `PWD=…/cityA/agents`; `gc rex ui --city /tmp hello` was refused with "put it before the pack binding" |
| `gc --city` takes a name or the exact city root, and does not walk up | `validateCityPath` requires `city.toml` or `.gc/` at the path (`cmd/gc/main.go:941-946`), via `resolveCityFlagValue` (`cmd/gc/city_arg_resolve.go:255`); `findCity` walks up only from the working directory (`cmd/gc/city_discovery.go:21`) | live: from a directory outside any city, `gc --city <cityA root> rex ui hello` ran cityA's command; `gc --city cityA …` (an unregistered name) gave `unknown command "rex"` |
| In a Rex pane, a pack command gets the terminal on stdin and stderr and a pipe on stdout | `var stdin = func() io.Reader { return os.Stdin }` (`cmd/gc/cmd_pack_commands.go:116`), assigned to `cmd.Stdin` (`cmd/gc/cmd_commands.go:404`); stdout is `execStdout := &switchableWriter{…}` (`cmd/gc/main.go:217`), set as `cmd.Stdout` (`cmd/gc/cmd_commands.go:405`), and a non-file writer gets a pipe | live, in a new Rex session: `fd/0` and `fd/2` were `/dev/pts/13`, `fd/1` was `pipe:[41274968]`; `stty size` on stdin gave `24 80`; `stty raw -echo` and restoring it succeeded |
| A pre-binding `--city` reaches the script's argv | the leaf sets `DisableFlagParsing` (`cmd/gc/cmd_commands.go:209`); `checkDiscoveredLeafScope` lets "the pre-leaf scope that selected it" pass (`:286-292`) | live: `gc --city <root> rex ui hello` → the script saw `args=--city <root> hello` |
| A pack command declares JSON support with `schemas/result.schema.json` | the leaf's schema dir is `<command dir>/schemas` (`cmd/gc/cmd_commands.go:201`); `readCommandSchema` reads `<role>.schema.json` from it, and the `result` role decides support (`cmd/gc/json_schema.go:447-468`) | live: without the file, `--json` printed `does not declare JSON support; allowing --json pass-through` and ran; with `GC_JSON_CONTRACT_STRICT=1` it exited 1 with `json_unsupported`; with the file, strict mode ran the script and `gc rex ui --json-schema` reported `json_supported:true`; with the file, in both modes, a script printing `{"ok":false,…}` with exit 1, a `needs` payload with exit 3, and plain text with exit 0 each came back byte-for-byte with the same exit code |
| A missing pack command looks the same with no city, a broken config, or no binding | `json_command_not_found` (`cmd/gc/json_schema.go:140`) | live: `gc rex ui protocol --json` → exit 1, `{"ok":false,"error":{"code":"json_command_not_found",…}}` in all three cases; without `--json`, stderr `gc: unknown command "rex"` |
| `gc rig list --json` separates no city from a broken config | `city_resolve_failed` (`cmd/gc/cmd_rig.go:721`), `config_load_failed` (`:985`) | live: exit 1 with each code, about 0.02 s; `ok:true` with `rigs[]` in a working city (0.03 s scratch, 0.91 s `Shady_Sands`) |
| `rex.exec` returns a table with the exit code and both streams, and takes `cwd` | `rex do` script: `exit 3` with output on both streams → `{ok=false, code=3, stdout="out\n", stderr="err\n"}`; a missing program → `nil, "…: no such file or directory"`; `timeout=1` on `sleep 5` → `code=-1, timed_out=true, signal="SIGTERM"`; `{cwd="/tmp"}` → `pwd` printed `/tmp`; an unknown option `dir` → warning `option "dir" is not supported by this version of Rex and was ignored` | missing: Rex ships no Lua API reference (`rex-0.1.0-snapshot.2699`); not in REX-CONTRACT.md |

Where each gc row's second source is, in the edge tree:

- `--notify` is the flag text, not a promise: `cmd/gc/cmd_mail.go:1915` (and
  `:2024` for reply) — "request a recipient turn (including a managed wake if
  not running), even with earlier unread mail".
- The send cannot report a wake refusal: `cmd/gc/cmd_mail.go:2373-2391`. A
  nudge error only goes to stderr ("nudge failed"), `notified`
  (`:83`) and `notify_op_ids` record what happened, and the command still exits
  0. That is why §5 reads the recipient's state separately while waiting, rather than inferring it from the send.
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

The following checks remain open:

- Whether reserving `ui` leaves RPP behavior unchanged. The word is answered
  before the op table and `gc` never sends it as an op, so the boundary should
  be untouched. The gate is `gc runtime check` and `make conformance` with `ui`
  present. Neither was run for this revision, and CI must run them.
  `unverified`.
- `gc rex ui …` end to end with the real backend. A throwaway pack under `rex`
  showed that `--city` selection, arguments, exit codes, `--json` and raw mode
  work through a pack command (rows above). The real `gc-runtime-rex ui` and
  its pane app do not exist yet, so nothing has run them.
- Recipient matching from session and status rows, including how to confirm
  city suspension without a wake. Until confirmed, the banner must not
  suggest a remedy based on ambiguous status (§5).
- Whether the Rex terminal honours the clipboard write sequence (§3.5). The
  server side is verified; the escape is not.
