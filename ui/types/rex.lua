---Rex Lua API — type definitions and completions for the Gas City UI extension.
---
---This file is never executed. The `---@meta` marker tells the Lua language
---server to load it as a definition-only library (wired up by `.luarc.json`),
---so `ui/*.lua` gets completion, hover, and type checking for Rex's global
---`rex` table. Rex runs Lua 5.1 with the full standard library, except that
---`io.popen` and `os.execute` raise; use `rex.exec` instead.
---
---Sources:
---  - https://www.superlogical.com/rex/docs/reference/lua
---  - https://www.superlogical.com/rex/docs/reference/events
---  - https://www.superlogical.com/rex/docs/customize/custom-ui
---@meta

--#region Types

---Context passed to an action's `run`, a key binding's function, an event
---handler, and a timer callback.
---@class RexContext
---@field session_id? string Filled in for API calls made in this context.
---@field block_id? string Absent when the context has no block (e.g. a client action).
---@field client_id? string
---@field origin? "key"|"palette"|"cli"|"api"|"script"|"timer"
---@field server? string

---Fields common to every event.
---@class RexEvent
---@field type string The event's type. Terminal events all use `block_event`.
---@field session_id? string Absent for most server events.
---@field payload? table The event's own fields again.
---@field block_id? string Present on block events.
---@field creator_name? string Present on block events, e.g. `com.superlogical.terminal`.
---@field name? string Present on block events, the name without the creator.
---@field [string] any Event-specific fields (`exit_code`, `pwd`, `title`, ...).

---Event names accepted by `rex.on` and `rex.wait`.
---@alias RexEventName
---| "window_created" | "window_closed" | "window_label_changed"
---| "active_window_changed" | "block_created" | "block_closed"
---| "session_label_changed" | "session_view_changed"
---| "client_connected" | "client_disconnected" | "client_connection_changed"
---| "creator_changed"
---| "block_event"
---| "terminal.child_exited" | "terminal.pwd_changed" | "terminal.title_changed"
---| "terminal.bell" | "terminal.process_changed" | "terminal.desktop_notification"
---| "terminal.progress_report" | "terminal.clipboard_written"
---| "terminal.program_status_changed" | "terminal.program_status_removed"
---| "terminal.program_resume_changed"
---| "session_created" | "session_destroyed"
---| "client_joined" | "client_left" | "client_changed"
---| "keymap_changed" | "hosts_changed" | "tailscale_status_changed"

---A binding recorded by `rex.bind`. Returned by `rex.bindings`.
---@class RexBinding
---@field key string The key or sequence, without its mode.
---@field mode? string
---@field action? string Set for action bindings, `nil` for function bindings.
---@field fn? fun(ctx: RexContext, ev: RexEvent): boolean?
---@field args? table
---@field source string Where it was bound, e.g. `keys.lua:3`.

---A mode declared with `rex.mode`.
---@class RexMode
---@field name string
---@field exclusive boolean
---@field source string

---The table passed to `rex.action`.
---@class RexActionSpec
---@field name string Required. Lowercase letters, digits, and underscores only.
---@field title string Required. Shown in the command palette.
---@field run fun(ctx: RexContext, args: table|nil): any Required.
---@field description? string A longer explanation.
---@field category? string A palette group. Defaults to `Actions`.
---@field keywords? string Extra words for search.
---@field args? table<string, string>|table Argument types or a JSON Schema.
---@field repeats? boolean Run again while the key is held.

---Options for `rex.exec`.
---@class RexExecParams
---@field cwd? string Defaults to Rex's own working directory.
---@field env? table<string, string|false> `false` removes a variable.
---@field clear_env? boolean Start from an empty environment; `env` still applies.
---@field stdin? string Text written to standard input.
---@field timeout? number Seconds, then SIGTERM, then SIGKILL two seconds later.
---@field stdout? false|fun(chunk: string) `false` discards the stream.
---@field stderr? false|fun(chunk: string) `false` discards the stream.
---@field text? boolean `false` keeps CRLF on Windows.
---@field detach? boolean `rex.exec.start` only: let the command outlive its starter.

---Result of `rex.exec` and `RexExecHandle:wait`.
---@class RexExecResult
---@field code integer Exit status, or -1 if a signal ended the command.
---@field signal? string e.g. `SIGTERM`.
---@field stdout string
---@field stderr string
---@field timed_out boolean
---@field ok boolean `code == 0` and not timed out.

---Options for `rex.exec.start`.
---@class RexExecStartParams: RexExecParams
---@field stdin? string|true Text written to standard input, or `true` to leave
---it open for `RexExecHandle:write`.

---Handle returned by `rex.exec.start`.
---@class RexExecHandle
---@field pid integer
---@field wait fun(self: RexExecHandle, seconds?: number): RexExecResult?, string?
---@field write fun(self: RexExecHandle, data: string): boolean, string?
---@field close_stdin fun(self: RexExecHandle)
---@field kill fun(self: RexExecHandle, signal?: string|integer)
---@field running fun(self: RexExecHandle): boolean

---Timer returned by `rex.after` and `rex.every`.
---@class RexTimer
---@field cancel fun(self: RexTimer)
---@field active fun(self: RexTimer): boolean

---A server declared with `rex.host`, or reached with `rex.server`.
---`call` is invoked as `srv.call(method, args)`; the server is the receiver,
---so it takes no `self` parameter of its own.
---@class RexServer
---@field call fun(method: string, args?: table): any, string?
---@field session table
---@field block table

---Argument to `rex.host`.
---@class RexHostSpec
---@field label string Required.
---@field endpoints? string[] Addresses, tried in order.
---@field endpoint? string A single address, in place of `endpoints`.
---@field id? string Stable identity across renames.
---@field icon? string

---Options for `rex.match.*`.
---@class RexMatchOptions
---@field prefix? string Fixed text right before the match, case included.

---A resume-rule matcher.
---@class RexMatcher

---Layout built by `rex.layout.*`.
---@class RexLayout
---@field flavor? string
---@field options? table

---Options for a terminal block created by `rex.layout.block`.
---@class RexTerminalOptions
---@field command? string[] Program and its arguments. No shell reads it.
---@field shell? string `none` starts `command` directly.
---@field cwd? string
---@field initial_input? string Text typed once the terminal starts.
---@field exit? { on_completion: boolean } `false` keeps the terminal open.

---Options for `rex.ui.input`.
---@class RexUIInputOptions
---@field title string
---@field placeholder? string
---@field value? string Pre-filled text.
---@field confirm? string

---One row of `rex.ui.pick`.
---@class RexUIPickItem
---@field id string
---@field title? string
---@field subtitle? string
---@field icon? string
---@field detail? string
---@field selected? boolean

---Options for `rex.ui.pick`.
---@class RexUIPickOptions
---@field title string
---@field items RexUIPickItem[]|string[]
---@field placeholder? string
---@field confirm? string
---@field multiple? boolean

---Options for `rex.ui.pick` when it ticks many items.
---@class RexUIPickOptionsMultiple: RexUIPickOptions
---@field multiple true

---Why a `rex.ui` prompt returned no value.
---@alias RexUIReason
---| "cancelled" | "timeout" | "no_client" | "unsupported" | "busy" | "failed"

--#endregion

rex = {}

-- Script-only values (nil in the config file).
rex.session_id = ""
rex.block_id = nil
rex.args = {}

--#region Key bindings

---Bind a key to an action by name, or to a Lua function called as `fn(ctx, ev)`.
---@param key string Single key, a `>` sequence, or either prefixed with `mode/`.
---@param action string
---@param args? table Arguments passed to the action.
---@overload fun(key: string, fn: fun(ctx: RexContext, ev: RexEvent): boolean?)
function rex.bind(key, action, args) end

---Remove bindings made by this file and the client's defaults for `key`.
---@param key string
---@param target? string|fun(ctx: RexContext, ev: RexEvent): boolean?
---@return integer removed
---@overload fun(mode: { mode: string })
---@overload fun(binding: RexBinding): integer
function rex.unbind(key, target) end

---Declare a key mode and set its options.
---@param name string
---@param options? { exclusive?: boolean }
function rex.mode(name, options) end

---Bindings this file and its requires have made so far, in order.
---@param filter? { key?: string, mode?: string, action?: string }
---@return RexBinding[]
function rex.bindings(filter) end

---Modes declared or bound so far.
---@return RexMode[]
function rex.modes() end

--#endregion

--#region Actions

---Define an action. `run` is called as `run(ctx, args)`; its return value is
---the action's result.
---@param spec RexActionSpec
function rex.action(spec) end

---Run an action and return its result, or `nil` and an error message.
---In the config file only that file's own actions can be invoked.
---@param name string
---@param args? table
---@return any result, string? err
function rex.invoke(name, args) end

---Ask the client to perform one of its own actions (e.g. `pane.zoom`).
---@param name string
---@param args? table
function rex.client.queue(name, args) end

--#endregion

--#region Calling Rex

---Call any server method by its full name.
---@param method string
---@param args? table
---@return any result, string? err
function rex.call(method, args) end

rex.session = {}

---@param args? table
---@return table? result, string? err
function rex.session.view(args) end
---@param args? table
---@return table? result, string? err
function rex.session.list_blocks(args) end
---@param args? table
---@return table? result, string? err
function rex.session.list_clients(args) end
---@param args? table
---@return table? result, string? err
function rex.session.describe_block(args) end
---@param args? table
---@return table? result, string? err
function rex.session.new_window(args) end
---@param args? table
---@return table? result, string? err
function rex.session.new_split(args) end
---@param args? table
---@return table? result, string? err
function rex.session.new_block(args) end
---@param args? table
---@return table? result, string? err
function rex.session.new_layer(args) end
---@param args? table
---@return table? result, string? err
function rex.session.close_window(args) end
---@param args? table
---@return table? result, string? err
function rex.session.close_layer(args) end
---@param args? table
---@return table? result, string? err
function rex.session.move_block(args) end
---@param args? table
---@return table? result, string? err
function rex.session.swap_blocks(args) end
---@param args? table
---@return table? result, string? err
function rex.session.detach_block(args) end
---@param args? table
---@return table? result, string? err
function rex.session.float_block(args) end
---@param args? table
---@return table? result, string? err
function rex.session.zoom_block(args) end
---@param args? table
---@return table? result, string? err
function rex.session.resize_pane(args) end
---@param args? table
---@return table? result, string? err
function rex.session.resize_layer(args) end
---@param args? table
---@return table? result, string? err
function rex.session.raise_layer(args) end
---@param args? table
---@return table? result, string? err
function rex.session.lower_layer(args) end
---@param args? table
---@return table? result, string? err
function rex.session.move_window(args) end
---@param args? table
---@return table? result, string? err
function rex.session.focus_block(args) end
---@param args? table
---@return table? result, string? err
function rex.session.focus_window(args) end
---@param args? table
---@return table? result, string? err
function rex.session.focus_direction(args) end
---@param args? table
---@return table? result, string? err
function rex.session.focus_next_pane(args) end
---@param args? table
---@return table? result, string? err
function rex.session.focus_previous_pane(args) end
---@param args? table
---@return table? result, string? err
function rex.session.focus_next_window(args) end
---@param args? table
---@return table? result, string? err
function rex.session.focus_previous_window(args) end
---@param args? table
---@return table? result, string? err
function rex.session.set_label(args) end
---@param args? table
---@return table? result, string? err
function rex.session.set_window_label(args) end
---@param args? table
---@return table? result, string? err
function rex.session.set_block_label(args) end
---@param args? table
---@return table? result, string? err
function rex.session.attach(args) end
---@param args? table
---@return table? result, string? err
function rex.session.detach(args) end
---@param args? table
---@return table? result, string? err
function rex.session.help(args) end

rex.block = {}

---Call a method on a block. `block_id` defaults to the current block.
---@param creator string Full block kind, e.g. `com.superlogical.terminal`.
---@param method string
---@param args? table
---@return table? result, string? err
function rex.block.call(creator, method, args) end

rex.layout = {}

---One block. `flavor` names what to create, e.g. `com.superlogical.terminal.shell`.
---@param spec { flavor: string, options?: RexTerminalOptions|table }
---@return RexLayout
function rex.layout.block(spec) end

---Two layouts split horizontally. `ratio` (0..1) is the share given to `a`.
---@param ratio number
---@param a RexLayout
---@param b RexLayout
---@return RexLayout
function rex.layout.horizontal(ratio, a, b) end

---Two layouts split vertically. `ratio` (0..1) is the share given to `a`.
---@param ratio number
---@param a RexLayout
---@param b RexLayout
---@return RexLayout
function rex.layout.vertical(ratio, a, b) end

--#endregion

--#region Events (scripts run with `rex do` only)

---Call `fn(ctx, ev)` each time `event` happens.
---@param event RexEventName|string
---@param fn fun(ctx: RexContext, ev: RexEvent)
function rex.on(event, fn) end

---Block until `event` happens. Returns `nil, "timeout"` after `timeout` seconds.
---@param event RexEventName|string
---@param filter? table|fun(ev: RexEvent, ctx: RexContext): boolean
---@param timeout? number
---@return RexEvent? ev, RexContext|string? ctx
function rex.wait(event, filter, timeout) end

---Block for `seconds`, which may be fractional.
---@param seconds number
function rex.sleep(seconds) end

---End the script immediately. `rex do` exits with `code` (default 0).
---@param code? integer
function rex.stop(code) end

---Call `fn(ctx)` once, after `seconds`.
---@param seconds number
---@param fn fun(ctx: RexContext)
---@return RexTimer
function rex.after(seconds, fn) end

---Call `fn(ctx)` every `seconds` until cancelled.
---@param seconds number Must be more than zero.
---@param fn fun(ctx: RexContext)
---@return RexTimer
function rex.every(seconds, fn) end

--#endregion

--#region Hosts and other servers

---Declare another Rex server. Config file only.
---@param spec RexHostSpec
function rex.host(spec) end

---Labels of the other servers available to this action or script.
---@return string[]
function rex.servers() end

---A handle whose `session`, `block`, and `call` go to the named server.
---Raises for an unknown label.
---@param label string
---@return RexServer
function rex.server(label) end

--#endregion

--#region Settings and matchers

---Set the dotted setting `key` to `value`.
---@param key string
---@param value boolean|number|string|table
function rex.set(key, value) end

rex.match = {}

---Match a UUID. Works only with resume rules.
---@param opts? RexMatchOptions
---@return RexMatcher
function rex.match.uuid(opts) end

---Match an identifier (1-128 letters, digits, underscores). Resume rules only.
---@param opts? RexMatchOptions
---@return RexMatcher
function rex.match.id(opts) end

---Match a name. Resume rules only.
---@param opts? RexMatchOptions
---@return RexMatcher
function rex.match.name(opts) end

---Match any non-empty argument that does not start with `-`. Resume rule with
---`detect = true` only.
---@return RexMatcher
function rex.match.any() end

---Match an absolute path inside `dir`, but not `dir` itself.
---@param dir string Absolute or starting with `~`.
---@return RexMatcher
function rex.match.under(dir) end

--#endregion

--#region Commands, JSON, logging

---Run a command and wait for it to exit.
---@param argv string[] Program, then its arguments. No shell reads it.
---@param opts? RexExecParams
---@return RexExecResult? result, string? err
function rex.exec(argv, opts) end

---Start a command and return a handle without waiting.
---@param argv string[]
---@param opts? RexExecStartParams
---@return RexExecHandle? handle, string? err
---@diagnostic disable-next-line: inject-field
function rex.exec.start(argv, opts) end

rex.json = {}

---Encode a value as JSON text.
---@param value any
---@param opts? { indent?: boolean }
---@return string? text, string? err
function rex.json.encode(value, opts) end

---Decode JSON text. `null` becomes `nil`; a `null` in an array is dropped.
---@param text string
---@return any value, string? err
function rex.json.decode(text) end

---Write a log message. `level` defaults to `info`.
---@param level? "debug"|"info"|"warn"|"error"
---@param message string
---@overload fun(message: string)
function rex.log(level, message) end

--#endregion

--#region Custom UI (config actions)

rex.ui = {}

---Prompt for a single line of text in the command palette.
---@param opts RexUIInputOptions
---@return string? value, RexUIReason? why
function rex.ui.input(opts) end

---Show a list of items to pick from in the command palette.
---With `multiple = true` it returns the ticked ids in item order, an empty
---list when none is ticked, and the reason is still the second value.
---@param opts RexUIPickOptions
---@return string? picked, RexUIReason? why
---@overload fun(opts: RexUIPickOptionsMultiple): string[]? picked, RexUIReason? why
function rex.ui.pick(opts) end

--#endregion
