# Rex Configuration

Rex configuration is Lua and lives in a single file, `init.lua`, which the
**Rex server** reads, not the client. Rex runs without any configuration; add a
file when you want to change something.

Upstream docs: <https://www.superlogical.com/rex/docs/customize> (every page is
also available as markdown by appending `.md`, and all pages in one file at
<https://www.superlogical.com/rex/docs/llms-full.txt>).

## Layout of this extension

The extension is a module tree under `ui/` behind one loader:

- `ui/rex/lua/gascity.lua` — the plugin module and the presentation. It
  returns `{ setup = setup }`; Rex calls `setup`, which registers
  `gascity_control_center` and hands its `run` to
  `gascity.control_center.run`. It requires the control center and nothing
  else from the tree.
- `ui/rex/lua/gascity/control_center.lua` — the read → render → dispatch loop.
  `run` reads the city, the rig report and the discovered commands, builds the
  one `GascityCityView` and the one `env` table the ops act through, then
  dispatches the picked item's op. It is the only place `env` is constructed.
- `ui/rex/lua/gascity/model/rig.lua` — the rig view: `rig_state`, `rig_item`
  and `rig_targets`. It requires nothing.
- `ui/rex/lua/gascity/model/menu.lua` — the menu as data: the `GascityOp`,
  item and city-view classes, and `control_center(city, registry)`, which
  turns a registry of ops into the actions the picker shows. It requires
  nothing and never requires `ops/`.
- `ui/rex/lua/gascity/ops/registry.lua` — the four ops in menu order:
  `open_terminal`, `resume_rig`, `suspend_rig`, `run_command`. This is the
  only list of actions.
- `ui/rex/lua/gascity/ops/{open_terminal,resume_rig,suspend_rig,run_command}.lua`
  — one action per op: its `targets(city)` and its `run(env, item)`. An op
  requires only `gascity.model.*`, acts through the `env` it is handed and
  names no `rex.`.
- `ui/rex/lua/gascity/kernel/surface.lua` — the six functions that talk to
  Rex itself: `prompt`, `client_views_session`, `select_window`, `open_tab`,
  `open_float`, `choose`. It requires `gascity.kernel.exec` for the session's
  server and nothing else.
- `ui/rex/lua/gascity/read/city.lua` — `parse_binding` and `read_city_root`,
  the city sidecar parser beside the query that feeds it. It requires
  `gascity.wire` and `gascity.kernel.gc`.
- `ui/rex/lua/gascity/read/rigs.lua` — `parse_rigs` and `read_rigs`, the rig
  report parser beside its query. It requires `gascity.kernel.gc`.
- `ui/rex/lua/gascity/read/commands.lua` — `parse_commands` and
  `read_commands`, the discovery parser beside its query. It requires
  `gascity.kernel.gc`.
- `ui/rex/lua/gascity/wire.lua` — the pure wire helpers: `GC_PLACES`,
  `sh_quote`, `marked_script`, `gc_script`, `gc_pane_script`,
  `gc_city_pane_script`, `b64_decode`, `read_answer` and their constants. It
  requires nothing and names no `rex.`.
- `ui/rex/lua/gascity/kernel/exec.lua` — the executor port: `session_server`,
  `probe`, `run_marked` and the probe constants. It requires only
  `gascity.wire`.
- `ui/rex/lua/gascity/kernel/gc.lua` — `on_session` and `gc`. It requires
  `gascity.wire` and `gascity.kernel.exec`, never the plugin.
- `ui/init.lua` — the shim Rex loads. It resolves its own directory from
  `debug.getinfo(1, "S").source`, loads `<root>/rex/lua/gascity.lua` with
  `loadfile`, and calls `plugin.setup({})`. The `setup` argument is unused by
  this implementation; `AmberPluginContext` (below) describes the Amber host
  contract, not something the shim passes. On failure it registers a one-item
  "Gas City UI failed to load" action instead of raising into the user's
  config. This is why a broken plugin cannot take the rest of the config down;
  keep the body out of this file (ADR-0034).

Imports go downward only: `gascity.lua` → `control_center` → `read/*`,
`kernel/*`, `model/*`, `ops/registry` and `wire`, with `kernel.surface`
beside them (it requires only `kernel.exec`). `read/*` may require only
`wire` and a `kernel` module (ADR-0035); `model/*` may require only
`model/*`; `ops/*` may require only `model/*` and a sibling op, and reaches
everything else through the `env` it is handed, never through `rex.`; a
sibling op is never `ops/registry`, which requires every op and would close a
require cycle with one that required it.
`control_center` never calls `rex.action`, because every action is an op.
`pack/tests/check-ui-layers.sh` enforces those as static text scans (rules 6
and 7), including a require split across lines and a module named as a Lua
long string (`require([[gascity.x]])`). The plugin
resolves its own directory and installs a `require` loader that maps every
`gascity.*` name to that directory's files by literal path, never inserting
the directory into `package.path` (Lua splits `package.path` at `;`, so an
install path that contains one would miss its modules). So the shim's
`loadfile` and a driver's `require` both find the same tree; `ui/init.lua`
never learns the module layout.

`ui/types/rex.lua` declares the Rex API and `ui/types/amber.lua` declares the
`AmberPluginContext` record the Amber host passes to `setup`; a Rex config load
calls `setup({})` and reads none of it. `.luarc.json`
adds `ui/rex/lua/?.lua` to `runtime.path` (a list of module-search patterns)
so LuaLS resolves the plugin module. `ui/install.sh` is
the only host-side writer: it stages `<cache>/<version>/ui/` and writes the
config stub and block.

## Release identity

`ui/version` equals `[pack] version` in `pack/pack.toml`. One tag cuts the
provider and the UI. The installer builds its cache path from this file
(`<cache>/<version>/ui/`), and the doctor check compares the loaded copy
against it. `pack/tests/check-ui-version.sh` fails the release gate on a
mismatch, so the two files move together in release prep only (ADR-0006).

## Tests and TDD

Work test-first for logic: write the failing test, watch it go red, then write
the code that turns it green. Every logic change to `ui/rex/lua/gascity.lua`
lands with a
test that fails without it. This is the repo-wide rule in the top-level
`AGENTS.md`, applied here.

Test the logic, not the UI. A test must not open the picker, invoke the
action's `run(ctx)` end-to-end, or assert on `rex.ui.pick` items. The seam is
the pure functions — output parsing (`parse_binding`, `parse_rigs`,
`parse_commands`), answer extraction (`read_answer`), quoting and the script
builders (`sh_quote`, `gc_script`, `gc_pane_script`,
`gc_city_pane_script`), and the entry builders (`rig_state`, `rig_item`,
`rig_targets`, `control_center`, and each op's `targets`/`run` against a stub
`env`). Drive the UI by hand instead.

The harness is `pack/tests/check-ui-probe.sh`, and `pack/tests/verify.sh` (and
so CI) runs it. It drives the wire modules directly: `marked_script` writes a
probe script that runs through real `sh`, `read_answer` decodes the screen that
produces, and the probe's screen read — taken from `gascity.kernel.exec` — is
checked for the documented `block.method` shape (the method and its input
under `args`). It never loads the plugin chunk, so a presentation syntax error
cannot break a wire test. It also checks that the probe encodes stdout alone, so a
stderr diagnostic (a `grep` on an unreadable binding) cannot be decoded as
part of the answer, and that `wire.gc_city_pane_script` passes `--city
<city_root>` before the discovered words. It exits 0 with a notice
when no Lua interpreter is on PATH, since Lua is not a pack dependency; the
`pack-verify` CI job installs one so the check runs there.

The op registry has its own harness, `pack/tests/check-ui-ops.sh`. It requires
`gascity.model.rig`, the four ops and `gascity.ops.registry` directly, so a
missing module fails before the tree is ready: the model phase pins
`rig_state`/`rig_item`/`rig_targets`, the ops phase drives each op's `targets`
(order, HQ exclusion, `empty` text) and its `run` against a recording stub
`env` (the `gc` words, the tab and float calls, the pane-script order, a
propagated `nil, err`, and an opener's bare `nil`), and the menu phase is the
slice-0 Control Center characterization, built from
`menu.control_center(city, registry)`. It needs no Rex server.

The executor contract has its own harness, `pack/tests/check-ui-exec.sh`.
It drives `gascity.kernel.gc` on the in-memory twin in
`pack/tests/ui-fake-exec.lua`, injected at the port's own module name,
`package.loaded["gascity.kernel.exec"]`, for the `gc` error prefix and the
argument order: the error names the positional words without the `city`
argument, and the executor is handed `--city` before them. The exit-status
branch is then driven through the production `gascity.kernel.exec`: the driver
unloads the twin and answers a stub `rex` whose hidden block returns a real
marked screen, so status 3 must be `nil` plus an error (never the block's
output) and status 0 returns the output whole. A twin that rejected status 3
itself would hide a `run_marked` that returned the output for it. The check
needs no Rex server.

The read layer has its own harness, `pack/tests/check-ui-read.sh`. It requires
`gascity.read.city`, `gascity.read.rigs` and `gascity.read.commands` directly,
so it fails before a module exists, and pins each parser's current output with
canned screens (`parse_binding`, `parse_rigs`, `parse_commands`). It then
drives each query (`read_city_root`, `read_rigs`, `read_commands`) on the same
`pack/tests/ui-fake-exec.lua` twin: a canned success screen is parsed, and a
nonzero exit must be `nil` plus an error string, never output.

A change that the harness does not cover — a picker item, an action's wiring —
still wants a by-hand check:

- `rex config check ui/init.lua` — zero errors and the expected `actions`
  count.
- LuaLS `--checklevel=Hint` — no problems found.

A Lua test runner for the rest of the UI is separate, planned work. Do not
make it a prerequisite for a change, and do not pull a Rex server or a live UI
into a unit test.

## Location and reload

- macOS/Linux: `$XDG_CONFIG_HOME/rex/init.lua`, else `~/.config/rex/init.lua`.
- Windows: `%AppData%\rex\init.lua`.
- `REX_CONFIG` overrides the path. It must be set in the **server** process
  environment, since the server reads the file.
- Rex does **not** watch the file. After editing, run `rex config reload` on
  the machine running the server. It is refused over a remote connection.
- `require("keys")` loads other Lua files stored beside `init.lua`.
- Lua 5.1 with the full standard library, except `io.popen` and `os.execute`
  (they raise an error). Use `rex.exec` instead.

Validate without applying, on any file:

```sh
rex config check              # your own file
rex config check draft.lua    # another file
```

It prints the loaded changes (`bindings`, `removals`, `modes`, `actions`,
`settings`, `resume rules`) and exits 1 on any error.

## Execution model

`init.lua` runs top to bottom on every load. Load-time is for **defining**
things (`rex.bind`, `rex.action`, `rex.set`, `rex.host`). Callbacks (`run`
functions, key functions, event handlers) are deferred until invoked. Rex API
calls such as `rex.session.new_window` do **not** work at load time (no client
yet); they warn and the rest of the file still loads.

- A bad `rex` call is skipped; the rest of the file loads. A Lua syntax error
  fails the whole load; on reload the last good load's bindings and actions
  stay in force.
- To run Lua once, top to bottom, against a live session, write a script and
  run it with `rex do` instead.

### Where each function works

| Function | Config (load) | Config (later) | Script (load) | Script (later) |
| --- | --- | --- | --- | --- |
| `rex.bind`, `rex.unbind` | yes | functions only | no effect | no effect |
| `rex.mode`, `rex.bindings`, `rex.modes` | yes | error | no effect | error |
| `rex.action` | yes | error | yes | error |
| `rex.host`, `rex.set`, `rex.match.*` | yes | `match.*` only | no effect | `match.*` only |
| `rex.on` | warning | error | yes | error |
| `rex.call`, `rex.session.*`, `rex.block.call` | fails | yes | yes | yes |
| `rex.invoke`, `rex.client.queue` | warning / error | yes | yes | yes |
| `rex.exec`, `rex.exec.start`, `rex.layout.*`, `rex.json.*`, `rex.log` | yes | yes | yes | yes |
| `rex.sleep`, `rex.wait`, `rex.stop`, `rex.after`, `rex.every` | missing | missing | yes | yes |
| `rex.args`, `rex.session_id`, `rex.block_id` | missing | missing | yes | yes |

`no effect` = accepted but useless (a script's bindings never reach the
server). `missing` = the name is `nil`. `fails` = returns `nil` + error and
warns.

## Keyboard shortcuts

```lua
rex.bind(key, action[, args])
rex.bind(key, fn)          -- fn(ctx, ev), return true if handled; not allowed in a mode
rex.unbind(key[, target])  -- target = action name or function; removes this file's bindings
```

- Key syntax: zero or more modifiers plus one key, joined by `+`, e.g.
  `shift+cmd+d`. Case and modifier order don't matter.
- Modifiers and aliases: `cmd` (`command`, `super`, `meta`, `win`), `ctrl`
  (`control`), `alt` (`opt`, `option`), `shift`.
- Key names: `a`, `1`, `,`, plus `enter`, `escape`, `tab`, `space`,
  `backspace`, `delete`, arrows, `home`, `end`, `pageup`, `pagedown`,
  `f1`–`f12`.
- Keys follow keyboard layout. For a physical key, use its US-layout name in
  brackets, e.g. `ctrl+[KeyA]` (W3C `KeyboardEvent.code` values). Write the
  key **without** shift applied (`cmd+shift+=`, not `cmd++`).
- Resolution order, low to high: client defaults → configuration file →
  shortcuts set in the app itself. The newest binding for a key wins.
- Actions come from the client: `rex client ls` then
  `rex -C <label> actions`. Custom actions are listed by `rex actions`.

Debug: `rex keymap` prints each loaded binding with its source file:line and
the modes loaded.

## Key sequences

Two or more keys pressed in turn, joined by `>`:

```lua
rex.bind("ctrl+b>c", "client.tab.new")
rex.bind("ctrl+x>ctrl+k>s", "session.switch")
```

- Escape cancels a sequence partway.
- A key either runs an action immediately or starts a sequence, never both.
  If bound both ways, the newer binding wins. A file sequence also hides a
  client default for its first key.
- `rex.unbind("ctrl+b>c")` removes that sequence; `rex.unbind("ctrl+b")`
  removes only the plain binding. A future change will allow prefix removal.
- In a function, `ev.keybinding` is the last key and `ev.prefix` lists keys
  before it.

## Key modes

A named set of shortcuts active only while the mode is on. Bind with
`mode/key`:

```lua
rex.bind("cmd+r", "client.mode.enter", { name = "resize" })
rex.bind("resize/left", "pane.resize", { direction = "left" })

rex.mode("resize", { exclusive = true })  -- ignore unbound keys while active
```

- Mode names: lowercase letters, digits, `_`, `-`.
- Actions: `client.mode.enter` (`name`, optional `once = true`),
  `client.mode.exit`, `client.mode.exit_all`. Escape leaves the current mode
  unless rebound.
- Modes nest; the most recent is checked first. A binding in a mode must name
  an action.
- `rex.unbind("resize/left")` removes and **blocks** the key in the mode;
  add an action name to remove without blocking. `rex.unbind{ mode = "resize" }`
  removes the whole mode.

## Custom actions

```lua
rex.action{
  name  = "scratch",                 -- lowercase letters, digits, underscores; no dot
  title = "Open Scratch Window",     -- command palette text
  run   = function(ctx, args) ... end,
  description = "...", category = "Actions", keywords = "...",
  args  = { file = "string", ratio = "number?" },  -- or a JSON Schema table
  repeats = false,
}
rex.bind("shift+cmd+n", "scratch")
```

- Dotted names (`pane.split`) belong to clients/blocks; custom names never
  contain a dot.
- Arg types: `string`, `number`, `integer`, `boolean`, `object`, `array`,
  `any`; trailing `?` optional. Declared args are type-checked (client warns,
  CLI rejects).
- `run(ctx, args)`: `ctx` has `session_id`, `block_id`, `client_id`,
  `origin` (`key`/`palette`/`cli`/`api`/`script`), `server`. API calls
  default to the action's session. The return value is the action result
  (printed as JSON by the CLI).
- A failed API call returns `nil, err` and does not raise; check the second
  value when it matters. `error(msg)` fails the action and reports it.
- Run it: bind a key, search the palette by title, or `rex do <name> k=v`.
  `rex actions` lists loaded custom actions. `rex do <file> --action <name> k=v`
  loads a file and runs one action without touching the running config.
- `rex.invoke(name[, args])` calls another action (nests up to 16 deep).
- `rex.client.queue(name[, args])` asks the client to run one of its own
  actions (e.g. `pane.zoom`); queued actions run after `run` returns and are
  discarded if it fails. Requires a client (needs Remote Control on).
- `rex.exec(argv[, opts])` runs a command and returns `code`, `signal`,
  `stdout`, `stderr`, `timed_out`, `ok`. A non-zero exit is a result, not an
  error. `opts`: `cwd`, `env`, `clear_env`, `stdin`, `timeout`, `stdout`,
  `stderr`, `text`. While an action waits, the server still handles keys.
  Use `rex.exec.start(argv, { detach = true })` for a command that outlives
  the action.

## Custom UI

An action can pause and ask the person, in the command palette:

```lua
local name, why = rex.ui.input{ title = "New branch", placeholder = "feature/", value = "feature/", confirm = "Create branch" }
local dir, why  = rex.ui.pick{ title = "Open project", items = { { id = "/p", title = "p", subtitle = "~/p", icon = "folder" } } }
```

- `rex.ui.input` fields: `title` (required), `placeholder`, `value`,
  `confirm`, `timeout` (default 300s, max 3600).
- `rex.ui.pick` adds `items` (max 2000); each item: `id` (required, unique),
  `title`, `subtitle`, `icon`, `detail`, `selected`. Item may be a plain
  string. Icons: `document`, `folder`, `branch`, `terminal`, `code`,
  `server`, `database`, `package`, `globe`, `link`, `person`, `tag`, `clock`,
  `star`, `gear`, `plus`.
- `multiple = true` ticks many, returns ids in `items` order.
  `allow_other = true` accepts typed text, returns `{ text = "..." }`. The two
  can't combine.
- No answer returns `nil, reason, detail`; reason is one of `cancelled`,
  `timeout`, `no_client`, `unsupported`, `busy`, `failed`. Check the reason,
  not `detail`.
- A prompt only works inside an action's `run` and functions it calls
  directly — not in a key function, `rex.on` handler, config top level,
  `pcall`/`xpcall`, `rex.invoke`, or library callbacks. To ask from a key,
  define an action and bind the key to its name.
- Every connected app is asked; first answer wins. `rex do` waits too
  (`--timeout`).
- Apps see `client_prompt_requested` / `client_prompt_ended` and answer with
  `client.reply` (control API revision 17).

## Settings and resume rules

`rex.set(key, value)` sets a dot-delimited setting. Unknown keys warn, not
error. Settings only apply while the file loads. Today settings are only used
for resume rules; a future Rex will use the same interface for general
settings.

Resume rules decide which programs Rex resumes when it restores a session.
Built-ins: `claude`, `codex`, `copilot`, `crush`, `gemini`, `opencode`, `pi`.

```lua
rex.set("resume.defaults", false)                      -- turn off all built-ins
rex.set("resume.trust.codex", false)                   -- remove one rule
rex.set("resume.trust.claude.dir", "~/code")           -- restrict to directories
rex.set("resume.trust.claude.dir", { "~/code", "/srv/work" })
rex.set("resume.trust.claude.flags.--model", "drop")   -- keep/drop/refuse a flag
rex.set("resume.trust.claude.flags.--dangerously-skip-permissions", false)
```

- A rule has `command` (list: program name/path, then fixed strings,
  alternates `{ "--resume", "-r" }`, and matchers), `flags`, `dir`.
- Matchers: `rex.match.uuid`, `rex.match.id`, `rex.match.name` (all take
  `{ prefix = "..." }`), `rex.match.under(dir)`, `rex.match.any` (detect
  rules only). `~` is the server user's home.
- With `flags`, a program started with an unlisted flag is not resumed.
  Flag value kinds: `"none"`, `1`, `"optional"`, `"many"`; action is
  `"keep"`/`"drop"`/`"refuse"` (or `false`).
- `except = { "run", "server" }` excludes subcommands (needs `flags`).
- `detect = true` resumes a program that doesn't report (e.g. `ssh`, `htop`);
  `run = { ... }` says what to start when the process list differs from the
  launch command (e.g. `npm run dev`).
- Changing a built-in: set only the member you want
  (`resume.trust.<rule>.<member>`). Setting the whole rule replaces it.

Debug: `rex config check` lists rules in force and warnings; `rex block call -b
"$REX_BLOCK" program_resume_records` shows `untrusted_reason` values.

## Events (`rex.on`) — scripts only

`rex.on` works only in a script run with `rex do`, never in `init.lua`:

```lua
rex.on("terminal.pwd_changed", function(ctx, ev) ... end)
```

- `ev` holds event fields; `ctx` has `session_id`, and `block_id` for a block
  event. API calls default to the event's session.
- Event names: session/server types (`window_created`, `block_closed`, ...),
  per-block kinds (`terminal.pwd_changed`, `terminal.bell`,
  `terminal.child_exited`, ...), or `block_event` for all. A misspelled name
  is not an error — it is simply never called.
- Scope: the current session, `-s <label>`, or `--all`.
- Stop with `rex.stop(code)`, `--for 10m`, session destruction, or Ctrl-C.
- A handler error is printed and the script keeps running (`--fail-fast` to
  stop). Use `rex.after`/`rex.every` for deferred work instead of sleeping.
- `rex.wait(event[, filter][, timeout])` blocks for one event; use it for
  sequential scripts.

## Lua API quick index

- Key bindings: `rex.bind`, `rex.unbind`, `rex.mode`, `rex.bindings`,
  `rex.modes`.
- Actions: `rex.action`, `rex.invoke`, `rex.client.queue`.
- Rex calls (return result or `nil, err`): `rex.session.<method>(args)`
  (`view`, `new_window`, `new_split`, `new_layer`, `focus_direction`,
  `set_block_label`, `resize_pane`, ...), `rex.call(method[, args])`,
  `rex.block.call(creator, method[, args])`.
  Terminal methods: `format`, `process`, `pwd`, `title`, `size`, `write`,
  `reset`, `resize`, `set_theme`, `program_status`, `list_dir`.
- Layouts: `rex.layout.block{ flavor, options }`,
  `rex.layout.horizontal(ratio, a, b)`, `rex.layout.vertical(ratio, a, b)`.
  Terminal options: `command`, `shell`, `cwd`, `initial_input`, `exit`.
- Events/timers/values (scripts): `rex.on`, `rex.wait`, `rex.sleep`,
  `rex.stop`, `rex.after`, `rex.every`, `rex.args`, `rex.session_id`,
  `rex.block_id`.
- Commands/util: `rex.exec`, `rex.exec.start`, `rex.json.encode/decode`,
  `rex.log`.
- Hosts: `rex.host{ label, endpoints|endpoint, id, icon }`, `rex.servers()`,
  `rex.server(label)`.
- Discover the API: `rex api list`, `rex api describe <method>`,
  `rex actions`, `rex client ls`, `rex --help`, `rex COMMAND --help`.

## Documentation links

- Customize index: <https://www.superlogical.com/rex/docs/customize>
- Configuration file: <https://www.superlogical.com/rex/docs/customize/config>
- Keyboard shortcuts: <https://www.superlogical.com/rex/docs/customize/keyboard-shortcuts>
- Key sequences: <https://www.superlogical.com/rex/docs/customize/key-sequences>
- Key modes: <https://www.superlogical.com/rex/docs/customize/key-modes>
- Custom actions: <https://www.superlogical.com/rex/docs/customize/actions>
- Custom UI: <https://www.superlogical.com/rex/docs/customize/custom-ui>
- Resume rules: <https://www.superlogical.com/rex/docs/customize/resume-rules>
- Lua API reference: <https://www.superlogical.com/rex/docs/reference/lua>
- Events reference: <https://www.superlogical.com/rex/docs/reference/events>
- CLI commands: <https://www.superlogical.com/rex/docs/reference/cli>
- Server API methods: <https://www.superlogical.com/rex/docs/reference/api>
- Mac actions: <https://www.superlogical.com/rex/docs/reference/mac-actions>
- Mac settings: <https://www.superlogical.com/rex/docs/reference/mac-settings>
- Automate (CLI, agents, Lua scripts/events, shell): <https://www.superlogical.com/rex/docs/automate/cli>
- Session restore: <https://www.superlogical.com/rex/docs/features/session-restore>
- Program resume protocol: <https://www.superlogical.com/rex/docs/build/program-resume>
- Program status protocol: <https://www.superlogical.com/rex/docs/build/program-status>
- All pages in one file: <https://www.superlogical.com/rex/docs/llms-full.txt>
- Search endpoint: <https://www.superlogical.com/rex/docs/search.json?q=your+query>
