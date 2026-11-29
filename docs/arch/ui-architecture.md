# The Gas City UI target architecture

**Status: proposal, not shipped.** Lua keeps Rex actions, keybindings,
prompts, and pane placement. City operations move to `gc-runtime-rex` through
one pack command: `gc rex ui …`. The UI protocol is separate from RPP.

- **Control Center:** One Rex action, `gascity_control_center` on
  `ctrl+b>g`, opens the Gas City UI. It asks the city's pack what it supports
  with one `gascity_introspect` call and runs a method with `gascity_invoke`.
  No action is registered per method.
- **Dispatch:** One Rex session is one city (ADR-0013). Lua names the city
  from the session's label, finds its root in `gc cities --json`, and pins
  every call to that root; the pane's directory plays no part. The city must
  import this pack as `rex`. The introspect reply carries the backend's
  identity, UI protocol, and the provider's verdict that the session is the
  city's. Release versions are not part of the handshake.
- **First methods:** Suspend a Rig, Resume a Rig, Open a Rig and Stop City.
  All run hidden or in Lua (D50). Visible methods — a block that shows a
  method's own screen, such as a status update — are designed and dispatched
  but none ships yet; §3.5, §4 and §5 hold their deferred design.
- **Deployment:** The proposal supports a single controller host and account.
  Remote evaluators are outside that scope; cross-account city writes are
  unverified.

See [§10](#10-decisions-and-what-is-still-open) for proposed decisions and open
questions, [§11](#11-what-was-verified-and-what-was-not) for the evidence, and
[the UI reference](../rex-gascity-ui.md) for currently supported behavior.

## 1. Why change the UI?

The extension implements seven actions (`mail_mayor`, `status_update`,
`rigs_suspend`, `rigs_resume`, `rigs_open`, `dashboard`, `doctor`;
`ui/lua/gascity/actions.lua:493-564`), plus `stop_city`, registered from a
catalogue snapshot (`actions.lua:589-614`). Most of the seven are Lua programs
that write shell programs:

| Layer | File | Lines | Its job |
|---|---|---|---|
| Action catalogue and bodies | `ui/lua/gascity/actions.lua` | 686 | seven actions, most of them shell-script generators, and the `gascity_menu` picker |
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
| Stop City | `ui/lua/gascity/stopcity.lua`, `catalogue.lua`, `client.lua` | 195, 19, 268 | the first action on the `gc rex ui` backend: a generated catalogue snapshot, the client that calls the backend, and Stop City's resolve-confirm-dispatch flow |
| Small helpers | `ui/lua/gascity/pane.lua`, `text.lua` | 26, 64 | a pane's working directory; trimming, quoting and truncation |
| Provider dispatcher | `provider/cmd/gc-runtime-rex/main.go` | 778 | RPP v0 ops, doctor check/fix |

Status updates show the cost of this split. `M.body` (`status.lua:355`) tells the
mayor to run

```
gc <binding> status-update --server <server> --session <session> --display <display>
```

So the pane has to learn four facts it cannot read directly and ship them in
prose to another agent. Then `run.sh` builds JSON in shell and renders it in
awk. The requesting pane does not track the request. The deferred status
method (§4, §5) fixes that: an open block can resume polling after a timeout
without sending another message; it cannot resume after the block closes.

## 2. Components and responsibilities

| Component | Owns | Does not own |
|---|---|---|
| Rex Lua extension | Action registration, the session-to-city lookup, prompts, and pane placement | City mutations or mail polling |
| `gc` CLI | The city registry, resolving `--city <root>`, and dispatch to the imported pack | Choosing the city, which Lua does from the session (§3.2); Rex pane placement |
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

Lua registers three fixed actions and builds the Control Center's menu from
the city's introspect reply each time it opens. It runs `gc rex ui …` for the
chosen method, or opens a pane that runs it, and gets out of the way. The
backend talks to the city through `gc` only. The floating layer and the mail
flows in the diagram are the deferred visible path (§3.5, §4); the first
catalogue uses only the `rex.exec` edge (D50).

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
(`run.lua:1-6`). The `hidden` surface (§3.1) makes `rex.exec` the transport for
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
writes to the city's store: `rex.exec` runs `gc rig suspend` as the account of
whichever process evaluated the action (§2.1), and a visible method, once one
ships, runs its `gc` calls as the Rex server's account. Nobody has checked whether another account can write there. One
account is the supported topology. Another account is `unverified` for the
calls that touch the city (D16). Nothing in the UI reports which account ran
a call.

### 2.2 The pack is required, as `rex`

Running an action against the city requires this pack under the binding `rex`
(D9). When the backend is unavailable, the Control Center's error names the
step that failed (§3.4). `gc` names a pack's command namespace by the import binding alone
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
gc rex ui introspect [--session <id>] --json  # identity, protocols, city, ownership, catalogue
gc rex ui choices <source> --json       # one choice list, e.g. rigs
gc rex ui run <id> [--dry-run | --confirm <token>] [--<arg> <value> …]  # one action, or its preview
```

`introspect` replaces the `protocol`, `actions` and `whereami` words that
`508ae3f` added (D26). Those words were never released, so no persisted state
or installed UI reads them, and they are removed rather than kept as aliases.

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

### 3.1 The Control Center, introspect and invoke

Lua registers three Rex actions and no action per method (D25):

| Rex action | Arguments | What it does |
|---|---|---|
| `gascity_control_center` | none | the Gas City UI for the invoking session's city, bound to `ctrl+b>g`; replaces `gascity_menu` |
| `gascity_introspect` | `city?` | returns the introspect reply below |
| `gascity_invoke` | `method`, `args?` (a JSON object), `city?`, `dry_run?`, `confirm?` | runs one `hidden` method, or previews it |

Without `city`, the two public actions use the invoking session's city, found
as §3.2 describes. With it, `city` is a registered city name, looked up in the
same `gc cities --json` list; it is for scripts that run outside any city
session (D44).

The Control Center calls the client module directly, not through
`rex.invoke`. An action that `rex.invoke` runs cannot prompt
(`ui/lua/gascity/actions.lua:121-124`), and the Control Center is where every
prompt happens. `gascity_introspect` and `gascity_invoke` are thin public
wrappers over the same module, for `rex do` and scripts. `gascity_invoke`
never prompts: a missing argument returns the exit-3 `needs` payload, with
its choices, to the caller (D27).

`gascity_invoke` takes the method's arguments as one JSON object because a
Rex action's argument schema is fixed, and `rex do` types pairs against it
(`rex do --help`). The keys are the introspected arg names; the backend checks
them against the method's declared `args` and exits 2 on an unknown key
(D36). So

```sh
rex do gascity_invoke method=rigs_suspend args='{"rigs":"alpha,beta"}'
```

replaces today's `rex do gascity_rigs_suspend rigs=alpha,beta`. Each key
becomes one flag, `--<name> <value>`, with the name as introspect spelled it;
a `multiple` arg's value is already comma-joined (D55). `dry_run` and
`confirm` are `gascity_invoke`'s own arguments, never keys in `args`, so they
cannot collide with a method's arg names (D33). `confirm` carries the token a
dry run returned (below). Protocol 1 has no settings flags (§3.3), so neither
the Control Center nor `gascity_invoke` appends any.

Both public actions open the city exactly as the Control Center does (§3.2):
the label or `city`, then `gc cities --json`, then `introspect` with its
`pack`, protocol and ownership checks. `gascity_invoke` then calls `run`, so a
script pays three `gc` calls where the open Control Center pays one per
method. `--session <id>` goes along only when the call has a session. With
`city` and no session there is nothing to check ownership against, and the
check is skipped: the script named the city itself.

`gascity_invoke` runs `hidden` methods only. It refuses a `visible` or `lua`
method with exit 2 and the reason (D28): only the Control Center holds the
caller's pane to place a block or a shell against, and `rex do` may name no
pane at all (`736eeea`). A script that wants a visible method runs
`gc --city <name> rex ui run <id>` in its own terminal, where the program
draws as it would in a Control Center block.

#### The introspect reply

```json
{
  "pack": "rex-gascity-runtime",
  "protocols": [1],
  "city": { "name": "Shady_Sands", "root": "/home/admin/Shady_Sands" },
  "session": "owned",
  "actions": [
  {
    "id": "rigs_suspend",
    "title": "Suspend a Rig…",
    "description": "Suspend rigs of this session's city.",
    "keywords": "gascity rig suspend agents pause stop",
    "icon": "clock",
    "surface": "hidden",
    "args": [{ "name": "rigs", "type": "string", "required": false,
               "multiple": true, "choices": { "source": "rigs_active" } }]
  },
  {
    "id": "stop_city",
    "title": "Stop City…",
    "description": "Stop this Gas City. The city's agents stop with it.",
    "keywords": "gascity city stop shutdown halt",
    "icon": "server",
    "surface": "hidden",
    "confirm": true,
    "args": []
  }
  ]
}
```

The full first catalogue (D50):

| Method | Surface | Args | Choices | Confirms |
|---|---|---|---|---|
| `rigs_suspend` | `hidden` | `rigs?`, multiple | `rigs_active` | no |
| `rigs_resume` | `hidden` | `rigs?`, multiple | `rigs_suspended` | no |
| `rigs_open` | `lua` | `rig?` | `rigs` | no |
| `stop_city` | `hidden` | none | none | dry-run preview and token (D52) |

`mail_mayor` and `status_update`, today's two mail actions, are not in it, and
neither is a visible method (D50). `gc rex status-update` stays as a pack
command a person can run by hand until a visible method replaces it (D53).

No method declares a `city` arg. The city is chosen once, before any method
runs (§3.2), and reaches the backend as `gc --city <root>`; a method's `args`
are only what it needs within that city.

`pack` and `protocols` keep this name and place in every protocol. Lua reads
them first and refuses the rest of the reply when either check fails (§3.4).
`city` is the root `gc` resolved, read from `GC_CITY_PATH`; it costs no
further `gc` call. `session` answers `--session <id>`: `owned` or
`not_owned`, from the provider's record (§3.2), and is absent without the
flag. One call therefore gives Lua the handshake, the ownership verdict, and
the menu (D29).

`actions` is static per build: the binary answers from its own table and never
calls `gc` for it (D30). It does not filter by city state, such as hiding
"Resume a Rig" when no rig is suspended. State lives in `choices`, and an empty
choice list is shown as empty.

The values are today's (`actions.lua:500-533`). Two of them constrain the
catalogue. Rex's icon set is closed and drops an unknown name
(`actions.lua:73`), so the binary can only name icons Rex already has. And
`rigs` stays optional: a `rigs` value in `args` skips the picker, as
`rex do gascity_rigs_suspend rigs=alpha,beta` does today (`named_rigs`,
`actions.lua:59`), and a missing value opens it. A `choices` source therefore
means "offer these when the value is missing", not "the value must come from
the picker". Lua forwards a list value as one flag with today's
comma-separated syntax, `--rigs alpha,beta`.

| Field | Required | Meaning |
|---|---|---|
| `id` | yes | stable key, the `method` of `gascity_invoke`. No Rex action is registered for it |
| `title`, `description`, `keywords`, `icon` | yes | what the Control Center's picker shows |
| `surface` | yes | `visible`, `hidden`, or `lua`, below |
| `confirm` | no, default `false`; `hidden` methods only | the method needs a confirmed preview before it runs (below). A `visible` method confirms inside its own block |
| `args` | yes, may be empty | what Lua collects before it runs the action, in order |
| `args[].name` | yes | the key in `gascity_invoke`'s `args`, and the flag `--<name>` |
| `args[].type` | yes | `string`, the only type in protocol 1 |
| `args[].required` | yes | a missing required arg is exit 3 with `needs`; a missing optional one with `choices` opens the picker in the Control Center |
| `args[].choices.source` | no | a named choice list (below), never a command |
| `args[].multiple` | no, default `false` | Lua offers a multi-select picker and joins the picks with commas into one value (D55). Inferred from nothing else, such as the arg's name |

The catalogue names no program and carries no `argv`. Lua builds the argument
vector `gc rex ui run <id> …` from the collected values. It never interpolates
them into shell source. The catalogue is data about what the app can do. It
is not a way to launch something else.

The Control Center calls introspect every time it opens. Lua keeps no cache,
so a pack upgrade or a city switch shows up on the next open (D31). It hides
an entry whose `surface` it does not know, or whose `lua` id it has no handler
for, and logs it once (D32). Such an entry comes from a pack newer than the
UI, within the same protocol. A `visible` or `hidden` method needs no
handler: Lua dispatches every one the same way, so a pack adds one without a
UI release (D45).

`surface` tells Lua how to dispatch the action after collecting arguments:

| Surface | Actions | Dispatch |
|---|---|---|
| `visible` | none yet (D50) | Open a layer in the city's session running `gc --city <root> rex ui run <id> <flags>`, with `cwd` at the city root (§3.2). The same code for every `visible` id; no per-id handler (D45). The program owns the block from then on (§3.5). Ships in protocol 1 with no method using it, tested against a fake method, so the first visible method needs no UI release |
| `hidden` | `rigs_suspend`, `rigs_resume`, `stop_city` | Run `gc --city <root> rex ui run <id> --json` with `rex.exec`, open nothing, and return `output` as the Control Center's result. A failure surfaces as the action's error. |
| `lua` | `rigs_open` | Take the selected rig's `path` from `ui choices rigs`, then open the shell in Rex. The catalogue declares the action; Lua owns placement and needs a handler for the id. |

The names say what the person sees, not how Lua runs it (D46).

**Who sees the outcome is the pack's choice per method.** Rex drops an
action's result when a key or the palette ran it (`actions.lua:468`), and
`rex api list` offers no notification method (§11). So a `hidden` method's
success leaves nothing on screen, by design; its failure is still the action's
error. A method whose outcome a person needs to see — a status report — is
declared `visible`, and its block shows the outcome (D49).

In the first catalogue every method is `hidden` or `lua`, so a successful
suspend, resume or stop shows nothing in the Control Center. A stopped city's
agents leave the screen. Whether a suspended rig's panes change at all is
`unverified`: `gc rig suspend --help` says only that "the reconciler skips
them and gc hook returns empty" (§11). So `rigs_suspend` and `rigs_resume` are
the first methods to make `visible` once visible methods ship (D57).

`dashboard` is removed from the UI (D20). The pack command `gc rex dashboard`
stays, so people can still run it by hand.

`doctor` is removed from the UI (D10). There is no `gascity_doctor` action and
no `ui run doctor`. When the backend cannot run, the Control Center raises the
failed step as its action error (§3.4) instead of opening a menu.

#### Confirmation and dry-run

A `visible` method that needs confirmation asks inside its own block: the
program shows its preview, reads y or n, and shows the result on the same
screen (D48). Lua does nothing extra for it. No visible method ships yet; what
follows applies to `hidden` methods, which have no block to ask in.

Every `hidden` method accepts a dry run: `ui run <id> --dry-run`, or
`gascity_invoke … dry_run=true` (D33). A dry run changes nothing and returns
`{ok, output, confirm?}`, where `output` says what the real call would do. For
a `confirm` method it is a preview built from the city, for example "Stop
Shady_Sands at /home/admin/Shady_Sands. 6 agents stop with it."; for the rest
it is one line, "would run …". `dry_run` is its own `gascity_invoke` argument,
never a key in `args`, so it cannot collide with a method's own arg name.

None of `gc stop`, `gc rig suspend`, `gc rig resume` and `gc mail send` has a
dry-run flag on `edge-20261124` (`--help` of each). A dry run is the backend's
own reading of the city, not a simulation by `gc`: it says what the call will
do, not that it will succeed.

A `confirm` method runs only with a token from its own dry run (D34):

1. The Control Center calls the method with `--dry-run`. The reply carries
   `output` and an opaque `confirm` token, derived from the resolved city root,
   the city's name, the method and its arguments.
2. It shows `output` as the confirm prompt.
3. On yes it calls the method again with `--confirm <token>`. The backend
   recomputes the token and exits 1 with "the city changed since the preview"
   when they differ. Without a token the call exits 3 with
   `needs:{arg:"confirm"}`.

The token covers identity: which city, at which root, under which name, and
which method with which arguments. It does not cover the preview's figures,
such as the number of agents: an agent that starts between preview and
confirm does not void the token, and stops with the city. The token has no
expiry; it stays valid as long as the city it names does.

So the city and the action that run are the ones the person saw, and the check
sits in the backend alone.
A script can dry-run and pass the token back; it cannot skip the step by
accident. This replaces Lua's re-read of the city before a destructive action
(§3.2), and `stopcity.lua`'s own prompt: `stop_city` is the one `confirm`
method in the first catalogue (D52). Lua's confirm step is generic, driven by
`confirm: true`, so it needs no handler for the id.

**Choice lists.** `ui choices <source> --json` returns `[{value, label, path?}]`.
Choice lists have no public Rex action (D27). The Control Center fetches them
through the client module; a script gets them in the exit-3 `needs.choices`
payload when it leaves an argument out. The backend builds all three rig
sources from one `$GC_BIN rig list --json`, whose rows carry `name`, `path`,
`hq`, `suspended` and `running` (§11):

| Source | Rows | Used by |
|---|---|---|
| `rigs_active` | `suspended: false`, `hq: false` | `rigs_suspend` |
| `rigs_suspended` | `suspended: true`, `hq: false` | `rigs_resume` |
| `rigs` | every rig, with `path` | `rigs_open`, which uses `path` without a second call |

A picker offers only what makes sense, and an empty list ends the method with
"No rig to suspend" or "No rig to resume" (D54). The HQ rig, the city's own
directory (`hq: true`), is never offered for suspend or resume, and
`ui run rigs_suspend` and `ui run rigs_resume` refuse it by name with exit 2.
Stopping the whole city is `stop_city`'s job, and what `gc` does when the HQ
rig is suspended is `unverified`.

**Several rigs.** `gc rig suspend` and `gc rig resume` take one rig each
(`gc rig suspend [name]`, §11), so the backend runs one per named rig. It tries
every rig even after one fails, and exits 0 only when all succeeded (D56).
Otherwise it exits 1; `error` names the rigs that failed and those that
changed, and `data.rigs[]` carries `{name, ok, error?}` for each.

**Results.** `ui run <id> --json` for a `hidden` id prints
`{ok, output, data?, error?}`. On exit 0 Lua passes `output` through as the
Rex action result. On exit 1 it raises `error` as the action's error, as the
suspend and resume actions do today with `gc`'s output (`rigs_move`,
`actions.lua:261`, raising at `:302-310`). Exit codes:

| Code | Meaning |
|---|---|
| 0 | the action succeeded, or the dry run produced its preview |
| 1 | the action failed, partly or wholly, or the city changed since the preview; `error` says why |
| 2 | usage error, unknown id, unknown `args` key, the HQ rig named for suspend or resume, a `lua` id (D11), or a `visible` id without a terminal on stdin and stderr (§3.5). `gascity_invoke` refuses a `visible` id itself, before any call (D28) |
| 3 | more input is needed: `{ok:false, needs:{arg, source, choices}}`, including a missing `confirm` token, so the caller can prompt straight from the payload |

### 3.2 Which city

One Rex session is one city: the provider opens one session per city and
labels it after the city (ADR-0013). So the session the Control Center was
opened from names the city, and nothing else does (D19). The pane's
directory plays no part. A pane in a city's session can sit anywhere: a new
block takes the directory of whoever created it, and a person `cd`s freely
(§11). Several cities on one host can each run their own pack version, and a
city that does not run on Rex has no session at all; neither changes the rule.

The binary still resolves nothing itself: it reads `GC_CITY_PATH`, which `gc`
sets from the `--city` Lua passes.

#### Opening: three steps

```mermaid
sequenceDiagram
  participant L as Lua (Control Center)
  participant R as rex server
  participant G as gc
  L->>R: rex.call("session.list")
  R-->>L: sessions[{session_id, label}]
  L->>L: label of ctx.session_id → city name (or refuse)
  L->>G: gc cities --json (any directory)
  G-->>L: cities[{name, path}]
  L->>L: city name → root (or refuse)
  L->>G: gc --city <root> rex ui introspect --session <id> --json
  G-->>L: pack, protocols, city, session: owned, catalogue
```

1. **Name the session's city from its label** (D38). Entirely in Lua and in
   the Rex server, with no process started, because no city is known yet and
   `gc rex` does not exist until one is.
   - Take `ctx.session_id`. Rex passes it to an action run from a key, the
     palette or a pane. When it is empty, as for a `rex do` from a plain shell
     (`ui/lua/gascity/probe.lua:24-29`), the Control Center refuses; a script
     names `city` instead (§3.1).
   - Find that session's label in `rex.call("session.list", {})`, which
     returns each session's `session_id` and `label` (§11).
   - Parse the label with the provider's rule, `cityOfSessionLabel`
     (`provider/internal/provider/sessionname.go:73-81`): a label starting
     with `[city] ` (ADR-0022) or with the legacy `gc:` names the city that
     follows the prefix, taken as written, with no trimming, case folding or
     unescaping. Any other label refuses with "This session is not a Gas City
     session" and the label (D42). The `gc:` rung is read forever (ADR-0022),
     so this reader is not compat-debt. The rule now lives in Go and in Lua;
     one fixture table of label → name, read by both test suites, keeps the
     two parsers from drifting.
2. **Find the city's root in the registry** (D37). `gc cities --json` is core
   `gc`: it needs no city and no pack, and runs from any directory. It
   returns `{cities:[{name,path}]}` in about 0.04 s (§11). Look the name up
   by exact, case-sensitive match on `name`, and take its `path` as the root.
   - No match refuses with "`<name>` is not a registered Gas City". Stopping a
     supervisor-registered city also unregisters it (`ui/lua/gascity/stopcity.lua:19`,
     one source), so this is what the session of a stopped city shows; the
     message says so rather than calling the session foreign, and names the
     command that starts the city again. Starting a city stays outside the
     Control Center, which cannot reach an unregistered city (D58). Which
     command restarts an unregistered city is `unverified`; the message's
     remedy text waits on that check.
   - The registry lookup is what makes an unregistered name its own error:
     passed straight to `gc --city`, it fails with the same
     `json_command_not_found` as a city without the pack (§3.4).
   - The design assumes registered city names are unique, so a name matches
     at most one entry. That is an assumption, not a fact checked against
     `gc`; if `gc` allows two cities of one name, step 3's ownership check
     still refuses the wrong one.
3. **Ask the city.** `gc --city <root> rex ui introspect --session <id> --json`
   returns the handshake, the catalogue, and the provider's verdict on the
   session (§3.1). `session: not_owned` refuses: the label named a city, but
   the provider never opened or adopted that session for it, for example a
   scratch session renamed by hand (D39).

The label only picks which city to ask; the provider's record decides. On the
host this was written against:

| Session | Label | Name | Root | Outcome |
|---|---|---|---|---|
| `c18d96` | `gc:Shady_Sands` | `Shady_Sands` | `/home/admin/Shady_Sands` | step 3 fails with §3.4's failure 6: its `rex` pack predates `ui` |
| `8f35d7` | `[city] New_Vegas` | `New_Vegas` | `/home/admin/New_Vegas` | step 3 runs |
| `1c9479` | `misty-isle` | none | none | refused at step 1, before any `gc` call |

After opening, every call is pinned with `gc --city <root> rex ui …`, and a
`visible` method's layer opens in the city's session with `cwd` set to the
root. `gc --city` takes the
exact root and does not walk up from a path (`cmd/gc/main.go:941-946`,
`cmd/gc/city_arg_resolve.go:255`). Choices and execution therefore address
the same city. The public actions share no state between calls, so the
Control Center passes the root to each. A replaced city is never stopped in
the confirmed one's place: the `confirm` token covers the city's name, and
the backend refuses a token that no longer matches (§3.1). `city` is an action
input, not a flag forwarded to `ui run`.

#### The provider's session record

The provider writes `rex-session.json` into the city's state dir when it
creates or adopts the city's session, next to `rex-server.json`
([ADR-0026](../adr/0026-server-stop-only-behind-a-city-ownership-record.md)):

```json
{ "session_id": "session:01a222c6-20f4-78b9-b684-c41ddfc18d96",
  "city": "Shady_Sands", "root": "/home/admin/Shady_Sands" }
```

`ui introspect --session <id>` compares `<id>` with it and answers `owned` or
`not_owned` (D40). The provider is the only writer, through its own
`stateBase` (`provider/internal/provider/statedir.go:18`); Lua never reads
the state dir.

Today ownership is spread across the per-agent bindings: each binding record
carries `rex_session_id`, `rex_session_label` and `work_dir` (§11). But a
binding whose pane is gone is deleted (`provider/internal/provider/binding.go:262`),
so a city with no running agent, for example right after Stop City, has no
record of its session. Ownership is a fact about the city, so it gets a
city-level record.

A city that predates the record still has bindings. Until the record exists,
`ui introspect` derives ownership from them: the session is `owned` when at
least one binding exists and every binding names it, and `not_owned`
otherwise. A city with neither the record nor a binding cannot be checked,
so it is refused until the provider next creates or adopts its session and
writes the record. That fallback reader is
`compat-debt: per-agent bindings as the session-ownership record`, retired by
the `rex-session-record` doctor check. `gc doctor --fix` writes the record from
the bindings and refuses when they name more than one session or there are
none (D41). The check is idempotent and reports what it wrote. The fallback
reader is deleted in the change that shows every city holds the record.

### 3.3 Settings Lua still owns

The backend cannot read `~/.config/rex/gascity.lua`: it is Lua, and the
backend is Go. None of the first methods reads a setting, so protocol 1
passes no settings flags. The `city` setting goes: the session names the city
(§3.2).

Three settings return with the mail methods (D50), and the rule for them is
already decided (D23). Until then they stay in `config.lua` and reach nothing:

| Setting | Will reach the backend as |
|---|---|
| `recipient` | `--recipient <alias>` on the mail and status methods |
| `notify` | `--notify` or `--no-notify` on the mail method |
| `subject_width` | `--subject-width <n>` on the mail method |

Lua will append these flags from the settings, not from prompts, so they are
not catalogue `args`. The Control Center and `gascity_invoke` will append them
the same way. Their names and meaning will be part of the UI contract, so
adding them bumps the protocol (D18). The backend's defaults will match
`config.lua`, so a person running the command by hand gets the same
recipient as the action (D23).

### 3.4 Handshake, and what a failure says

The handshake is the first two fields of the introspect reply (§3.1):
`{"pack":"rex-gascity-runtime","protocols":[1], …}`. The Lua tree speaks
exactly one UI protocol, a constant in `client.lua`. Before it reads anything
else in the reply, Lua checks `pack` and refuses a foreign backend. It also
refuses when its protocol is absent from the list (D17), naming the city,
because cities on one host can run different pack versions (D43):

```
this UI speaks ui protocol 1; New_Vegas's `rex` pack speaks [2]. Update that city's pack or the UI.
```

Release versions are never compared at run time. `ui/version` still equals
`[pack] version` for releases (§9), but that rule governs how releases are cut,
not what may talk to what.

A change bumps the protocol only when a Lua tree could not read the result
safely (D18). The contract is:

- the shape of the introspect reply and of a catalogue entry;
- `gascity_invoke`'s arguments and the `ui run` result shape;
- the exit codes;
- the set of surfaces;
- the dry-run and `confirm` token rules;
- the settings flags, of which protocol 1 has none (§3.3).

Adding an action does not bump it. The menu comes from the city at run time,
so a UI never offers an action the city's pack lacks, and an action a UI
cannot dispatch is hidden (§3.1). Advertising multiple versions would require a
way to select and honor a version for later calls; this proposal defines only
protocol 1.

When opening fails (§3.2), the Control Center opens no menu and offers no
picker. It raises the failed step and its fix as its action error, as the
other actions fail (§3.1, D35):

1. `gc` is not on `PATH`.
2. The session names no registered city. Two messages: the label is not a
   city label ("not a Gas City session", with the label), or it names a city
   `gc cities --json` does not list ("`<name>` is not a registered Gas City";
   a stopped city is unregistered) (D42).
3. The registered root is no longer a city, for example a moved or deleted
   directory.
4. The city's config does not load: show `gc`'s message, which names the file
   and line.
5. The city does not import this pack as `rex`: import it under that binding.
6. The city's `rex` pack has no UI backend, because it predates `ui`: update
   that city's pack. Preserve stderr when the pack command exists but fails
   (for example, a shim install error).
7. The provider does not own this session (`session: not_owned`): the label
   names the city, but the session is not the one its provider opened.
8. The backend's UI protocol does not match: show the mismatch above.

<!-- coderabbit-ai-generated:v1 -->

<!-- coderabbit-ai-generated-section:v1:23fbb0f3642309c1ce71f029d5b5b8f9fce1bc67d88037d631130ba60b5a25a6 -->

<!-- coderabbit-ai-generated-section:v1:9b2b62c1eb6705e6470725d733def316d59a81cbd04501f703fac725133d8aba -->

Failure 2 is decided in Lua before any call into the city: a foreign label
before any process starts, an unregistered name after `gc cities --json`.
Failures 3 to 6 surface as the
introspect call's error:

- **Failure 6 has its own code.** A city that imports `rex` from a pack without
  `ui` answers `json_unsupported`, `command "rex" does not declare JSON
  support`: `gc` takes `ui introspect` as words for the `rex` group itself
  (§11, Shady_Sands). Lua reads that as failure 6 with no further call.
- **Failures 3 to 5 look alike.** A root that is no longer a city, a broken
  `city.toml`, or no `rex` binding all exit 1 with
  `json_command_not_found`. `gc` raises it before it reads any word after
  `rex`; §11 observed it with `protocol`, and with `introspect` for an
  unregistered name. Only then does Lua run the read-only core probe
  `gc --city <root> rig list --json` with the same root. Its result reports
  the city's state as data (`cmd/gc/cmd_rig.go:721`, `:985`):

```mermaid
sequenceDiagram
  participant L as Lua extension
  participant G as gc
  L->>G: gc --city <root> rex ui introspect --session <id> --json
  alt json_unsupported naming "rex"
    G-->>L: the pack has no ui
    L->>L: failure 6
  else json_command_not_found
    G-->>L: no rex ui command
    L->>G: gc --city <root> rig list --json
    G-->>L: city state or error
    L->>L: failure 3, 4 or 5
  end
```

<!-- /coderabbit-ai-generated:v1 -->

| `gc rig list --json` | Failure |
|---|---|
| `error.code` `city_resolve_failed` | 3 |
| `error.code` `config_load_failed` | 4 |
| `ok: true` | 5 |

Failure 6's code was observed with `gc`'s default JSON mode. Under
`GC_JSON_CONTRACT_STRICT=1` a `ui` command without its schema file also
answers `json_unsupported`, naming `rex ui` rather than `rex`
(`cmd/gc/json_schema.go:148`). The pack ships the schema (§3), so that case
is a packaging bug, not failure 6; Lua tells them apart by the command the
message names. That distinction rests on the message text alone and is
`unverified` against a strict-mode run.

The probe costs about 0.02 s when it fails and 0.9 s when it succeeds on
`Shady_Sands`, so it runs only after the introspect call fails. `gc status --json`
reports the same two codes (`cmd/gc/cmd_citystatus.go:175`, `:190`) but took
2.7 s on `Shady_Sands`. `gc config show --json` is faster but reports both
failures as the generic `command_failed` and puts the reason only in stderr.

The time a successful introspect call takes, from `rex.exec` through `gc`,
`run.sh` and the shim to the binary, is unmeasured. It is the delay before the
Control Center's picker appears (§10).

### 3.5 What a visible program does (deferred)

**Deferred (D50).** No visible method ships in the first catalogue. Lua's
`visible` dispatch does ship (§3.1); this section is the design the first
visible program follows, kept with the evidence it rests on (§11).

Every `visible` method is a program that owns its block (D47). The rules in
this section hold for all of them; `status_update` is the worked example.

- It keeps the block until the person presses `q`. The block closes when its
  program exits (below), so a report that printed and exited would vanish;
  holding the block is the program's job, and Lua sets no exit option.
- It confirms inside the block when it needs to (§3.1, D48), and shows its
  outcome there. That block is how a person sees a visible method's result.
- It reads keys and the size on stdin and draws on stderr (D24), refuses to
  start without a terminal on both, and treats everything it shows from `gc`
  or the city as text, not terminal instructions.

Each is a line-mode TUI. It reads keys in raw mode, writes plain lines, and
re-renders in place. Raw mode comes from `golang.org/x/term`, the one module
dependency (D4). The backend shares one loop, terminal handling and
control-character filter across them; each method adds its own state machine.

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
visible program sets no exit option (D47), and today's `"exit":{"on_completion":false}`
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
- `ui/tests/run.lua` stubs `rex.exec` and `rex.call`, and checks the argument
  vectors, the session-to-city lookup against the shared label fixture
  (§3.2), and the exit-3 prompt path.

## 4. Deferred: the wire back, the mail thread, not a mailbox

**Deferred (D50).** This section and §5 design `status_update` as a visible
method. It is not in the first catalogue; until it ships, people run the
existing `gc rex status-update` pack command by hand (D53).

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
  U->>L: gascity_control_center
  L->>L: session label → city name (§3.2)
  L->>G: gc cities --json
  G-->>L: registered cities → root
  L->>G: gc --city <root> rex ui introspect --session <id> --json
  G-->>L: pack identity, UI protocols, city, session owned, catalogue
  U->>L: picks "Ask the Mayor for a Status Update…"
  L->>A: new_layer(gc --city <root> rex ui run status_update)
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

## 5. Deferred: the status app's states

**Deferred (D50)**, with §4.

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
values runs `gc --city <name> rex ui run status_update --budget 30m` from any terminal.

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

## 7. Registration at load, and the Control Center at run time

```mermaid
sequenceDiagram
  actor U as user
  participant R as rex client (Lua)
  participant G as gc rex ui
  participant C as gc (city)
  R->>R: register gascity_control_center, gascity_introspect, gascity_invoke (no exec, no gc)

  U->>R: ctrl+b>g
  R->>R: session label → city name (§3.2)
  R->>C: gc cities --json
  C-->>R: cities[{name, path}] → root
  R->>G: gc --city <root> rex ui introspect --session <id> --json
  G-->>R: pack, protocols, city, session owned, catalogue
  R->>R: check pack, protocol and ownership; pin the root (§3.2, §3.4)
  U->>R: picks "Suspend a Rig…"
  R->>G: gc --city <root> rex ui choices rigs --json
  G->>C: gc rig list --json
  C-->>G: rigs
  G-->>R: [{value, label, path}]
  U->>R: picks rex-gascity
  R->>G: gc --city <root> rex ui run rigs_suspend --rigs rex-gascity --json
  G->>C: gc rig suspend rex-gascity
  G-->>R: {ok, output} and an exit code
```

At load, Lua registers three fixed actions and binds `ctrl+b>g` (D25).
Loading calls neither `rex.exec` nor `gc`, so a config reload costs no
`gc` call. A missing or broken backend shows up only when the Control Center
opens, with the step that failed (§3.4). A `confirm` method adds a dry-run
round trip before the real one (§3.1).

No action is registered per method, so there is no catalogue snapshot in the
Lua tree, no `make catalogue`, and no drift test: `ui/lua/gascity/catalogue.lua`
and its generator go. The UI protocol constant moves into `client.lua`. The
backend's Go tests pin the introspect reply's shape. Whether a contract change
came with a protocol bump still needs a previous contract baseline (D18); its
form is open (§10).

## 8. What deletes what

| Goes away | Replaced by |
|---|---|
| `status.lua` (whole file) | `gc` finds the city; no action needs the import key (D9) |
| `machine.lua` (whole file) | `gc` finds the city; nothing reports machine facts any more (D10) |
| `rigs.lua` (whole file) | `ui choices rigs`, `ui run rigs_suspend`, `ui run rigs_resume` |
| `probe.lua`, `codec.lua` | nothing: nothing reaches a remote pane any more (D8). ADR-0001 is superseded |
| `gc.lua` and the `gc_bin` setting | `gc` from `PATH` (§6) |
| `shell.lua`, `fragments.lua` | nothing: Lua no longer writes shell (§3.1) |
| `run.lua`'s script builders (`M.script`, `M.quiet`) | `rex.exec` of an argument vector (§3.1). Its placement helpers (`M.pane`, `M.shell`, `M.show`) stay, because Lua still owns placement |
| `send.lua`, `mail.lua`, and the `gascity_mail_mayor` action | nothing for now: no mail method is in the first catalogue (D50) |
| the `gascity_status_update` action | nothing in the UI for now; the pack command `gc rex status-update` stays for running by hand (D53) |
| `message.lua` | nothing: `init.lua` does not load it; only `ui/tests/run.lua:19` requires it |
| `report.lua` and `ansi.lua`, which only it uses | nothing: the `doctor` action goes (D10). A failed handshake is the Control Center's error (§3.4) |
| the `gascity_doctor` action | nothing (D10) |
| every per-action Rex name (`gascity_mail_mayor`, `gascity_rigs_suspend`, `gascity_stop_city`, …) | `gascity_invoke method=<id>` for `hidden` methods, and the Control Center for all of them (D25) |
| `gascity_menu` | `gascity_control_center`, on the same `ctrl+b>g` (D25) |
| `ui/lua/gascity/catalogue.lua`, `make catalogue` and its drift test | the introspect reply at run time (§7) |
| the backend words `protocol`, `actions`, `whereami` (unreleased) | `introspect` (D26) |
| `stopcity.lua` (whole file), with its confirm prompt and Lua's city re-read | the `hidden` `stop_city` method, confirmed through its dry-run preview and token by Lua's generic confirm step (D52) |
| the `dashboard` action | nothing in the UI; `gc rex dashboard` stays (D20) |
| the `pack_binding` setting | the fixed binding `rex` (D9) |
| the `city` setting, the `gc cities` picker, and city resolution from the pane's directory | the invoking session names the city (§3.2, D19) |
| `status_update`'s `display` argument and the `status_display` setting | nothing (D14) |
| `REX_GASCITY_ROOT` in the stub (§6.1) | importing the pack from the checkout plus `--from-source` (D7) |

This is a breaking change. The PR body carries a `Breaking:` line naming:

- the removal of the `gascity_mail_mayor` and `gascity_status_update`
  actions, with no Control Center method in their place yet (D50);
  `gc rex status-update` stays as a pack command for running by hand (D53);
- the removal of the `gascity_dashboard` and `gascity_doctor` actions;
- the removal of every per-action Rex name: keybindings and `rex do` calls
  that name `gascity_<id>` move to the Control Center or to
  `rex do gascity_invoke method=<id> args='{…}'` (§3.1);
- `gascity_menu` renamed to `gascity_control_center`; `ctrl+b>g` follows it;
- `stop_city` run from a script needs a dry run and its token (§3.1);
- the removal of the `gc_bin`, `pack_binding`, `status_display` and `city`
  settings;
- the Control Center acting only on the invoking session's city: a pane's
  directory no longer picks the city, and a session whose label names no
  registered city gets an error, not a picker (§3.2);
- the new `rex-session.json` provider record, written for existing cities by
  the `rex-session-record` check of `gc doctor --fix` (§3.2);
- the removal of `REX_GASCITY_ROOT`;
- the requirement that the city imports this pack as `rex`;
- the controller-host requirement for the new UI (§2.1).

The upgrade note should explain how to update the city import and remove
retired UI settings, then reload the Rex config once the matching UI and pack
are installed. A retired setting left in `gascity.lua` is logged as an unknown
setting and ignored (`config.lua:104`); it does not stop the extension from
loading. The upgrade note also says to run
`gc doctor --fix` in each city, which writes the session record a running
city lacks. This proposal adds one
provider record, `rex-session.json`, and changes the format of no existing
provider state or label.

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
  `gc --city <root> rig list --json` (§3.4), with `gc` from `PATH`.
  No setting, environment variable or catalogue entry names a program (§6).

<!-- /coderabbit-ai-generated:v1 -->
- Loading the extension never calls `rex.exec` or `gc` (§7).
- The first catalogue adds no module dependency. `golang.org/x/term`, and the
  `golang.org/x/sys` it pulls in, arrive with the first visible program and
  are the only ones it adds (D4). `go.sum` is committed; there is no `vendor/`
  (D22).

## 10. Decisions and what is still open

These are proposed decisions, not approved ADRs. Record the decisions and
rejected alternatives as ADRs when the work is scheduled.

D2, D4, D12, D13, D24, D47 and D48 are the deferred design of visible methods
(D50), and D23 the deferred rule for the mail methods' settings: decided, and
applied when those methods ship. D51 is not used. D5, the
deletion of the `status-update` pack command, is deferred until a visible
method replaces it (D53).

| # | Decision | Rejected alternative | Why |
|---|---|---|---|
| D1 | The app lives in `gc-runtime-rex` behind a reserved `ui` first word, reached through one pack command, `gc rex ui` | a separate `gascity-ui` binary; one pack command per action (`gc rex <action>`) | one artifact, already shipped with the pack, already has `gc`, `rex` and namespace code; one `ui` entry can still run a non-Go script from the pack later |
| D2 | Poll `gc mail thread` by the sent message ID | a mailbox per pane; pushing into the block | polling needs neither a new session identity nor a Rex input path (§11) |
| D3 | The binary owns the action catalogue; Lua owns Rex interaction | keep the catalogue in Lua | one source for the metadata and execution routes |
| D4 | A line-mode TUI on `golang.org/x/term`, no framework | bubbletea/tview; a hand-rolled `ioctl` via `syscall` | `x/term` is the smallest correct raw-mode implementation; a framework is a dependency tree for a screen of plain lines |
| D5 | Deferred by D53: the `status-update` command, its pack dir and its renderer are deleted in the change that ships the visible status method | keep `gc <binding> status-update` as an alias | breaking changes are preferred over legacy paths |
| D6 | Lua runs only `gc rex ui`, with `gc` from `PATH`, and the catalogue names no program | call the installed binary directly at a path the installer wrote; a `bin` or `gc_bin` setting; a search of known `gc` install places | the UI and the pack are a pair, so the city's imported pack is the backend; `gc` already supplies the city and the `GC_*` environment; a program named by the catalogue or a setting is a way to run arbitrary programs |
| D7 | `REX_GASCITY_ROOT` is deleted; a branch test pairs a source-built backend with `--from-source` Lua (§6.1) | keep it; stage a branch binary beside the release cache | overriding only the Lua tree pairs it with the wrong backend; writing the release cache would also swap the city's RPP runtime |
| D8 | Restrict the UI to the controller host | keep the hidden-block probe for remote evaluators | `rex.exec` and a pane then find the same `gc` and city without a remote probe |
| D9 | City-backed actions require this pack under `rex`; the Control Center's error names its absence (§3.4) | work without the pack, as `mail_mayor` does today; discover the binding or take it from `pack_binding` | the UI and the pack are a pair; `gc` names the namespace by binding only (`cmd/gc/cmd_commands.go:112-138`), so a fixed binding removes all discovery from Lua |
| D10 | The `doctor` action is removed, with `report.lua`, `ansi.lua` and `machine.lua`; there is no `ui run doctor` | Lua always registers `doctor` and the backend renders its report; keep `report.lua` | the facts it reported are no longer needed by any decision: `gc` finds the city, and a failed handshake already names its step as the Control Center's error (D35) |
| D11 | `ui run` executes `visible` and `hidden` IDs; a `lua` ID exits 2 with the reason | also execute `lua` ids | a `lua` action's effect is a placement anchored on the caller — `anchor_id = ctx.block_id`, `focus = true`, `session_id` (`ui/lua/gascity/run.lua:103-131`), `new_layer` on the pane's session (`:78-101`); a binary has no caller handle to anchor to |
| D12 | A reply is the first message in the thread with `id != sent` and `reply_to == sent` | first message that is not the request; mailbox per pane; trusting `from` | `reply_to` is the structural fact that names a direct answer; `from` is a claimed alias (`gc mail send human --from mayor` exits 0), so it is displayed, never trusted |
| D13 | A recipient that cannot run is a banner inside `Waiting`, rechecked every poll, naming the wake refusal's remedy | a separate `Blocked` state; fail fast at send; a plain "waiting" | A successful `--notify` send does not establish readiness (§11); a banner keeps one budget and does not block a reply |
| D14 | `status_update`'s `display` argument and the `status_display` setting are deleted | keep them for a future renderer | the only legal value is `text` (`pack/commands/status-update/run.sh:169-172`), and the deferred visible status method (D5, D53) replaces the renderer they choose; the pack command keeps its own flag meanwhile |
| D15 | Loading registers the three fixed actions and never calls `gc`; the catalogue is read when the Control Center opens | call `ui actions` with `rex.exec` at load; register per-action names from a generated snapshot (superseded by D25) | a load-time `rex.exec` would run `gc` on every config reload, and an empty or failing answer would empty the menu exactly when the backend is broken |
| D16 | One controller host and one account are supported; another account is `unverified` for calls that touch the city. Nothing reports the uids | `doctor` reports the pane's uid and the city directory's owner; a `gc doctor` check for it; require one account outright | the doc already rules the other-account topology out of scope, and nobody has reported running it; a check for an unsupported topology is work with no user |
| D17 | The UI and the backend agree by a UI protocol number, from the `pack` and `protocols` fields of `gc rex ui introspect --json` | compare `ui/version` with the pack's version; no check | a pair should be able to evolve without lockstep releases; the protocol names the contract, not the build |
| D18 | A change bumps the protocol only when a Lua tree could not read the result safely (§3.4); a new action does not | any change bumps it, including a new action | the menu comes from the city at run time, so a new action is data a UI shows or hides (D32), not a contract change; one integer and no partial compatibility is still what a test can enforce |
| D19 | The invoking Rex session names the city; Lua pins `gc --city <root>`. The pane's directory and a `city` setting play no part | `gc` walks up from the pane's directory, with a `city` setting and a `gc cities` picker as fallbacks; the binary resolves the city | one session is one city (ADR-0013); a pane in a city's session can sit in any directory, and a live run resolved no city from a pane of `gc:Shady_Sands` (§11). `gc --city` takes the exact root (`cmd/gc/main.go:941-946`) |
| D20 | The `dashboard` action is removed from the UI; the pack command stays | migrate it into the binary; keep a Lua binding resolver for it | not needed now; it was the last user of the Lua binding resolver |
| D21 | A `rex-binding` doctor check probes `gc rex ui introspect` | match each import's source in `gc config show --json` | the probe checks the endpoint the UI will call. Report why the probe failed; a failed probe alone does not prove the pack is bound under another name |
| D22 | `go.sum` is committed and nothing is vendored | vendor `x/term` and `x/sys` | the release build is a plain `go build` (`.github/workflows/release.yml:88`); vendoring adds a tree for two modules |
| D23 | Deferred with the mail methods (D50): Lua will pass the remaining settings (`recipient`, `notify`, `subject_width`) to `ui run` as flags; the backend's defaults match `config.lua` (§3.3) | the backend reads `gascity.lua`; settings become catalogue `args` | the backend is Go and cannot evaluate a Lua settings file; `args` are what a person is prompted for, and nobody should be prompted for the recipient |
| D24 | A visible program reads keys and size on stdin and draws on stderr (§3.5) | draw on stdout; open `/dev/tty` | `gc` gives a pack command a pipe on stdout and the terminal on stdin and stderr (§11); `/dev/tty` was not tested. The cost is that child `gc` stderr must be captured, never inherited (§3.5) |
| D25 | Lua registers three Rex actions: `gascity_control_center` on `ctrl+b>g` (replacing `gascity_menu`), `gascity_introspect` and `gascity_invoke`. No action is registered per method | keep a Rex action per method, registered from a snapshot (D15 as first proposed), beside or instead of the Control Center; keep the `gascity_menu` name | per-action names need a snapshot in the Lua tree and a protocol bump for every new action; two paths to the same action are a dual path. Per-action keybindings and `rex do gascity_<id>` break, and are listed under `Breaking:`; the rename costs nothing extra once they do |
| D26 | `ui introspect` replaces the `protocol`, `actions` and `whereami` words | keep them as aliases for people running them by hand | they arrived in `508ae3f` and were never released, so no installed UI or persisted record reads them |
| D27 | The Control Center calls the client module directly and does every prompt; `gascity_invoke` never prompts and returns the exit-3 `needs` payload; choice lists have no public action | route the Control Center through `rex.invoke`; a public `gascity_choices` action | an action `rex.invoke` runs cannot prompt (`ui/lua/gascity/actions.lua:121-124`); `needs.choices` already gives a script the choices exactly when it needs them |
| D28 | `gascity_invoke` runs `hidden` methods only; `visible` and `lua` ids exit 2 with the reason. A script runs a visible method as `gc --city <name> rex ui run <id>` in its own terminal | open a layer in `ctx`'s session when there is one; open it in the city's session, now known from §3.2 | only the Control Center holds the caller's pane; `rex do` may name none (`736eeea`); a script would be placing windows in a session it is not attached to, and the direct command is one line |
| D29 | One introspect call returns the handshake, the resolved city, the session ownership verdict and the catalogue | separate `protocol`, `whereami` and `actions` calls | one round trip before the picker instead of three; `pack` and `protocols` are frozen at the top level, so the check still comes before anything else is read |
| D30 | Introspect's action list is static per build; city state stays in `choices` | filter actions by city state | filtering needs `gc` calls on every open; an empty choice list already says there is nothing to do |
| D31 | The Control Center calls introspect on every open, with no cache | a per-session or time-based cache | a cache shows stale actions after a pack upgrade or a city switch; add one only if the measured round trip calls for it (§3.4) |
| D32 | The Control Center hides, and logs once, an entry with an unknown surface or a `lua` id it has no handler for | show it disabled with "update the UI" | an entry the person cannot run is noise; the log serves whoever debugs it |
| D33 | Every `hidden` method accepts a dry run; `dry_run` is its own `gascity_invoke` argument, not a key in `args` | a per-method `dry_run` flag in the catalogue; `dry_run` inside `args` | one rule is simpler for scripts than a per-method check; outside `args` it cannot collide with a method's own arg name |
| D34 | A `hidden` `confirm` method runs only with the token from its own dry run, passed as `gascity_invoke`'s own `confirm` argument; the backend recomputes it from the city root, the city name, the method and the arguments | a bare `confirmed: true` flag plus Lua's re-read of the city; no confirmation for scripts; a fixed confirm text in Lua | what runs is what the person saw, the check sits in the backend alone, and a script cannot skip it by accident; the backend knows the facts a prompt should show |
| D35 | A failed opening raises the §3.4 step as the Control Center's error, with no picker | open the picker with one entry explaining the failure; offer a `gc cities` picker when no city is found | that is how the other actions fail; an entry that only explains is a message, not an action; a city picker would break one session, one city (D19) |
| D36 | `gascity_invoke` takes the method's arguments as one JSON object, `args`, checked by the backend against the method's declared args | fixed generic slots (`arg1`…`argN`); a comma-separated `k=v` string | a Rex action's schema is fixed (`rex do --help`); JSON keeps names and types and needs no second escaping scheme |
| D37 | Opening reads the session label first, with no process started, then looks the name up in core `gc cities --json` | pass the label's name straight to `gc --city <name>`; call `gc cities` before reading the label | about 0.04 s (§11); an unknown name passed to `gc --city` fails with the same `json_command_not_found` as a city without the pack, and the list gives the exact root to pin |
| D38 | Lua parses the session label into a city name with the provider's rule, both rungs, checked against one fixture both test suites read | the backend parses it; match the label against every registered city's two label shapes; read the provider's state dir from Lua | the backend cannot answer before a city is known; the state dir's root depends on `gc`'s environment (`statedir.go:18`) and its files are internal; a shared fixture keeps the Go and Lua parsers equal |
| D39 | `ui introspect --session <id>` returns the provider's ownership verdict, and Lua refuses `not_owned` | trust the label once it matches a registered city | labels are cosmetic and can be renamed by hand; the verdict costs no extra call, and only the provider's record ties a session to a city by identity |
| D40 | The provider writes a city-level `rex-session.json` when it creates or adopts the city's session | derive ownership from the per-agent bindings | bindings are deleted with their panes (`binding.go:262`), so a city with no running agent would lose its session; ownership is a fact about the city |
| D41 | The `rex-session-record` doctor check writes the record for existing cities from their bindings with `--fix`; until then `ui introspect` reads the bindings, as named compat-debt | write the record only at the next session create or adopt | a running city would be refused until something recreated its session; the doctor check is the migration that retires the fallback reader |
| D42 | A session whose label names no registered city is refused, with one message for a foreign label and another for an unregistered city, which is what a stopped city's session shows | fall back to a `gc cities` picker | a picker would map one session to any city, which one session, one city rules out |
| D43 | One UI tree speaks one protocol; a city whose pack lacks it is refused, by name | packs keep listing the previous protocol for a release, and `gascity_invoke` carries a negotiated `--protocol` | cities on one host can run different pack versions, so the error has to say which city to update; `protocols` is already a list, so negotiation can be added without a break, and D18 leaves few bumps |
| D44 | `gascity_introspect` and `gascity_invoke` take `city` as a registered name, for scripts outside a city session | a `session` argument resolved through the label | scripts think in cities, and the name goes through the same `gc cities --json` lookup |
| D45 | Lua dispatches every `visible` method the same way: collect its `args`, open a layer in the city's session running `gc --city <root> rex ui run <id> <flags>`. Only `lua` methods need a per-id handler. The dispatch ships in protocol 1 with no visible method, tested against a fake one | a Lua handler per `pane` id | a pack can add a visible method, such as a status report, without a UI release; the backend owns what the block shows and Lua only places it |
| D46 | `surface` is `visible`, `hidden` or `lua` | keep `pane` and `exec` | the values name what the person sees, which is why the field exists; protocol 1 is unreleased, so the rename is free |
| D47 | A visible program keeps its block until the person presses `q`; Lua sets no exit option | a catalogue field such as `keep_open`, with Lua setting `exit.on_completion=false` | one rule for every visible method; a block closes when its program exits (§3.5), and a quick failure stays open either way |
| D48 | A `visible` method confirms inside its own block; the dry-run and token rules (D33, D34) cover `hidden` methods only | Lua runs the dry run and confirms before it opens the block | the block is already interactive, and the preview, the answer and the outcome belong on one screen |
| D49 | The pack decides per method whether a person sees the outcome: `visible` shows it in its block, `hidden` stays silent on success | a Lua report pane for every `key` or `palette` success; keep the picker open and show the result; wait for a Rex notification method | Rex drops an action's result and has no notification method (§11); declaring the method `visible` puts feedback where the method's author decides, with no special case in Lua |
| D50 | The first catalogue is `rigs_suspend`, `rigs_resume`, `rigs_open` and `stop_city`, all `hidden` or `lua`. Mail and status methods and a city status report are deferred to a later change with visible methods; the dashboard stays out of the UI (D20) | ship `status_update` and `mail_mayor` in the first change; drop `visible` from protocol 1 until a method uses it | the first change proves the Control Center, the session-to-city lookup and introspection on the smallest useful set; keeping the `visible` dispatch means the first visible method is a pack-only change, not a coordinated UI and pack release |
| D52 | `stop_city` is `hidden` with `confirm: true`: Lua's generic confirm step shows the dry-run preview and passes the token back | drop it with the visible items; make it `visible` and confirm in its block | it already ships (`508ae3f`) and is the one destructive method; the token design was built for it, and the city stopping is itself visible |
| D53 | The `gc rex status-update` pack command stays until a visible method replaces it; the `gascity_status_update` and `gascity_mail_mayor` actions go now | delete the pack command now, as D5 planned; keep the old Lua actions beside the Control Center | it costs nothing to leave and keeps status updates possible by hand; old per-action names beside the Control Center would be a dual path (D25) |
| D54 | Rig choices come from three sources, `rigs_active`, `rigs_suspended` and `rigs`, built from one `gc rig list --json`; the HQ rig is never offered for suspend or resume and is refused by name | one `rigs` source, with the backend reporting "already suspended"; offer the HQ rig like any other | a picker should offer only what makes sense, and an empty list says there is nothing to do (D30); what `gc` does to a suspended HQ rig is unverified, and stopping a city is `stop_city`'s job |
| D55 | A catalogue arg declares `multiple: true` for a multi-select picker; the picks travel as one comma-separated value | Lua infers it from the arg's name | inferring from a name is the hidden rule introspection exists to remove; today's picker already supports `multiple` (`actions.lua:100-103`) |
| D56 | A multi-rig suspend or resume tries every rig, exits 0 only when all succeeded, and reports each rig in `data.rigs[]` | stop at the first failure | `gc rig suspend` takes one rig per call; each rig is independent, and stopping early leaves the rest in an arbitrary state |
| D57 | `rigs_suspend` and `rigs_resume` are `hidden` now and the first methods to make `visible` | keep them hidden for good | visible methods are deferred (D50); a silent success that may change nothing on screen is the weakest feedback, since whether a suspended rig's panes change is unverified |
| D58 | Starting a city stays outside the Control Center; the "not a registered Gas City" message names the command that starts it again | a host-level entry point, opened outside any city session, that lists stopped cities | Stop City unregisters the city, so its session's Control Center cannot reach it (§3.2); a host-level picker brings back the many-to-one mapping D19 and D42 reject |

Still open, and deliberately not decided here:

- How a branch test supplies its source-built backend without touching the
  released runtime cache (§6.1).
- What baseline detects an unchanged protocol number after a contract change
  (§7).
- A copy key in the pane, once the clipboard write sequence is verified (§3.5).
- Which command starts a city that Stop City unregistered, for the remedy in
  D58's message. `unverified`.
- Whether a suspended rig's agent panes change on screen (D57). `unverified`.
- What `gc` does when the HQ rig is suspended (D54). `unverified`.
- The `rex.exec` timeout for a hidden call. `stop_city` may take a while, and
  a timeout that fires mid-stop leaves the outcome unknown; how the Control
  Center reports that case is undecided.
- How long one introspect round trip takes, and so whether D31's no-cache rule
  holds (§3.4).
- The backend shipped in `508ae3f` does not yet skip the `--city` pair `gc`
  forwards (§3), and `pack/commands/ui/` has no `schemas/result.schema.json`.
  Until both land, pinning a city fails: `gc --city New_Vegas rex ui protocol
  --json` exits 2 with `ui: unknown subcommand "--city"` (§11).
- Whether a client attached from another machine is ever supported (§2.1).
  The target does not support it (D8); this is not a claim about the shipped UI.

## 11. What was verified, and what was not

Original observations from 2026-11-29 against a live `rex` server, a scratch
city (`gc init --template minimal --no-start /tmp/gcv`) and one live mail round
trip in the `Shady_Sands` city, by running the commands. A second round the
same day settled the `rex.exec`, pack-command and city-probe questions, with a
scratch city and a throwaway pack imported as `rex`. A third round the same
day ran read-only probes in the host's three Rex sessions (`gc:Shady_Sands`,
`[city] New_Vegas` and the non-city `misty-isle`), against two cities that
import different builds of this pack. The `gc` on `PATH` was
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
| A missing pack command looks the same with no city, a broken config, or no binding | `json_command_not_found` (`cmd/gc/json_schema.go:140`) | live: `gc rex ui protocol --json` → exit 1, `{"ok":false,"error":{"code":"json_command_not_found",…}}` in all three cases; without `--json`, stderr `gc: unknown command "rex"`; third round: `gc --city Vault_13 rex ui introspect --json` (an unregistered name) → the same code |
| A city whose `rex` pack predates `ui` answers differently | third round, live: in `Shady_Sands`, which imports `rex` from `github.com/docbobo/rex-gascity//pack`, `gc rex` lists only `dashboard` and `status-update`, and `gc --city Shady_Sands rex ui protocol --json` → exit 1, `{"ok":false,"error":{"code":"json_unsupported","message":"command \"rex\" does not declare JSON support",…}}` | missing: gc source for why the `rex` group, not a missing leaf, is named; the message format is `cmd/gc/json_schema.go:148` |
| `gc rig list --json` separates no city from a broken config | `city_resolve_failed` (`cmd/gc/cmd_rig.go:721`), `config_load_failed` (`:985`) | live: exit 1 with each code, about 0.02 s; `ok:true` with `rigs[]` in a working city (0.03 s scratch, 0.91 s `Shady_Sands`) |
| A rig list carries each rig's state, and suspend takes one rig | third round, live: `gc rig list --json` in `Shady_Sands` → `rigs[]` rows with `name`, `path`, `prefix`, `hq`, `suspended`, `running`, `beads`; the city itself is a row with `hq: true`; `gc rig suspend --help` → `gc rig suspend [name] [flags]`, "the reconciler skips them and gc hook returns empty" | missing: gc source; today's argv builder already issues one `gc rig <kind> <name>` per rig (`ui/lua/gascity/rigs.lua:125-131`) |
| A city session is labelled after its city, in either rung, and Lua can read the label | third round, live: `rex do -e` with `rex.call("session.list", {})` → `session:…c41ddfc18d96 => gc:Shady_Sands`, `session:…8783738f35d7 => [city] New_Vegas`, `session:…f3342b1c9479 => misty-isle` | `rexSessionLabel` and `legacySessionLabel` (`provider/internal/provider/sessionname.go:52`, `:57`), parsed by `cityOfSessionLabel` (`:73-81`); ADR-0013, ADR-0022 |
| A pane's directory does not name its session's city | third round, live: `rex run -s <session> -- sh -c 'pwd; gc rex'` in each of the three sessions printed the caller's directory, `/home/admin/rex-gascity`, and `unknown command "rex"`, including in `gc:Shady_Sands`, whose pane the caller was | `rex run --help`: `-c, --cwd` sets the directory; without it the block does not take a session's |
| The provider records each agent pane's Rex session | `~/.local/state/rex-gascity/<city>/bindings/*.json` carry `rex_session_id`, `rex_session_label` and `work_dir`, e.g. New_Vegas's mayor → `session:01a22704-…8783738f35d7`, `/home/admin/New_Vegas`; Shady_Sands' records say `[city] Shady_Sands` while the live label is `gc:Shady_Sands` | `Binding` (`provider/internal/provider/binding.go:14`); a record whose pane is gone is deleted (`:262`) |
| Rex offers no method to show a person a message | third round, live: `rex api list` filtered for `notif`, `toast`, `message` and `alert` matched none; the hits for `status` were `server.status`, `server.apple.privacy_status` and the terminal's `ports` and `program_status` | missing: not in REX-CONTRACT.md; Rex ships no API reference beyond `rex api list` |
| `gc cities --json` is fast from any directory | third round, live, from `/home/admin/rex-gascity`: 0.037 s, 0.042 s, 0.051 s | missing: gc source |
| `gc --city <name>` reaches a city's pack from outside any city, but the shipped backend rejects the forwarded flag | third round, live: `gc --city New_Vegas rex ui protocol --json` → stderr `gc-runtime-rex: ui: unknown subcommand "--city"`, exit 2, after `gc`'s warning that `rex ui` declares no JSON support | `provider/cmd/gc-runtime-rex/ui.go` has no code that skips a leading `--city`/`--rig` pair; `pack/commands/ui/` has no `schemas/` |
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
  work through a pack command (rows above). `508ae3f` added a first `ui`
  surface (`protocol`, `actions`, `whereami`, `run` for `stop_city`), which
  the third round reached by name and which rejects the forwarded `--city`
  (rows above). `introspect`, dry-run, the session check and the visible programs do
  not exist yet, so nothing has run them.
- Recipient matching from session and status rows, including how to confirm
  city suspension without a wake. Until confirmed, the banner must not
  suggest a remedy based on ambiguous status (§5).
- Whether the Rex terminal honours the clipboard write sequence (§3.5). The
  server side is verified; the escape is not.
