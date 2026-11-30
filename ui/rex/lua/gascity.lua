-- Gas City UI for Rex.
--
-- The Control Center is the Gas City extension's single entry point. It lists
-- the rigs of the city the session runs in, titled by the city name. Picking
-- an entry opens a shell in the rig's directory.

-- The prompt API landed in control API revision 17. An older server has no
-- rex.ui, or a rex.ui without the function. That is "unsupported", not a crash
-- and not an error: the caller returns without sending anything.
local function prompt(kind, opts)
	local ui = rex.ui
	local fn = type(ui) == "table" and ui[kind] or nil
	if type(fn) ~= "function" then
		rex.log(
			"warn",
			"rex.ui." .. kind .. " needs control API revision 17. This server is older"
		)
		return nil, "unsupported"
	end
	return fn(opts)
end

--#region Running gc on the session's machine

-- The action's Lua runs on the Rex server that loaded this file, which is not
-- always the machine the session lives on: a session owned by another host (a
-- `rex hosts` entry) runs its blocks there, and `rex.exec` here would ask the
-- wrong machine. Rex routes `rex.server(label)` calls to the owning server, so
-- a command runs in a hidden block of the session and its answer is read from
-- what the block printed.
--
-- The module's interface is two functions:
--
--   gc(ctx, args)          runs gc with `args` on the session's machine
--   on_session(ctx, lines) runs a POSIX sh body there
--
-- Both return the printed output, or nil and an error. A nonzero exit is an
-- error, never output. Quoting, finding gc, the markers, server routing,
-- polling and closing the block stay inside.

local PROBE_FLAVOR = "com.superlogical.terminal.shell"
local BLOCK_METHOD = "block.method"
local BEGIN_MARK = "<<gascity-begin>>"
local END_MARK = "<<gascity-end"
local POLL_TURNS = 50 -- a turn is 50 ms, so two and a half seconds at most
local POLL_NAP = "0.05"

-- A newline, without putting an escape in the Lua source that a reader of
-- this file could mistake for layout.
local NL = string.char(10)

---The marked output a probe block printed.
---@class GascityProbeAnswer
---@field output string
---@field status integer

---Arguments for `gc`: the positional words, and the city root to run in.
---@class GascityArgs
---@field city? string
---@field [integer] string

-- Where gc might be when the machine's PATH misses it.
local GC_PLACES = {
	"/run/current-system/sw/bin/gc",
	"/etc/profiles/per-user/$USER/bin/gc",
	"$HOME/.nix-profile/bin/gc",
	"$HOME/.local/bin/gc",
	"$HOME/go/bin/gc",
}

-- sh_quote wraps a value as a single-quoted POSIX sh word, so a path or an id
-- with spaces or quotes reaches the command whole.
---@param value string
---@return string
local function sh_quote(value)
	return "'" .. tostring(value):gsub("'", "'\\''") .. "'"
end

-- marked_script is the sh a probe block runs: `body`, printed between the two
-- markers as base64. Encoding keeps the block's own newlines: a terminal wraps
-- a long line, so raw output would come back with newlines a reader cannot
-- tell from real ones, merging two JSONL records into one. The body runs in a
-- subshell, so an `exit` inside it (a missing command, say) still reaches the
-- markers, and the end marker carries its status. The block then waits to be
-- closed: Rex keeps a block that still has a program in it, so the answer is
-- there to read.
---@param body string[]
---@return string
local function marked_script(body)
	local lines = {
		"if ! command -v base64 >/dev/null 2>&1; then",
		'echo "base64 is not on this machine" >&2',
		"exit 127",
		"fi",
		'tmp=$(mktemp "${TMPDIR:-/tmp}/gascity-probe.XXXXXX") || exit 1',
		"echo '" .. BEGIN_MARK .. "'",
		"(",
	}
	for _, line in ipairs(body) do
		lines[#lines + 1] = line
	end
	-- Encode stdout alone. Diagnostics on stderr (a `grep` on an unreadable
	-- binding, say) can still exit zero, and a block gives them the same
	-- screen as stdout: leaving them in would let read_answer decode them with
	-- the answer. The body's status still reports a failure.
	lines[#lines + 1] = ') > "$tmp" 2>/dev/null'
	lines[#lines + 1] = "status=$?"
	lines[#lines + 1] = "base64 < \"$tmp\" | tr -d '\\n'"
	lines[#lines + 1] = "printf '\\n'"
	lines[#lines + 1] = 'rm -f "$tmp"'
	lines[#lines + 1] = 'echo "' .. END_MARK .. ' $status>>"'
	lines[#lines + 1] = "sleep 30"
	return table.concat(lines, NL)
end

-- gc_script finds gc and runs it with the already-quoted `words`. The lookup
-- is part of the body, so a machine without gc reports 127 through the end
-- marker instead of exiting the block before it prints one.
---@param words string[]
---@return string
local function gc_script(words)
	local places = {}
	for _, place in ipairs(GC_PLACES) do
		places[#places + 1] = '"' .. place .. '"'
	end
	return marked_script({
		"gc=gc",
		"if ! command -v gc >/dev/null 2>&1; then",
		"for p in " .. table.concat(places, " ") .. "; do",
		'if [ -x "$p" ]; then gc="$p"; break; fi',
		"done",
		"fi",
		'if ! command -v "$gc" >/dev/null 2>&1; then',
		'echo "gc is not on this machine" >&2',
		"exit 127",
		"fi",
		'"$gc" ' .. table.concat(words, " "),
	})
end

-- gc_pane_script finds gc and runs it with the already-quoted `words`, leaving
-- the command's own output in the pane (no probe markers).
---@param words string[]
---@return string
local function gc_pane_script(words)
	local places = {}
	for _, place in ipairs(GC_PLACES) do
		places[#places + 1] = '"' .. place .. '"'
	end
	return table.concat({
		"gc=gc",
		"if ! command -v gc >/dev/null 2>&1; then",
		"for p in " .. table.concat(places, " ") .. "; do",
		'if [ -x "$p" ]; then gc="$p"; break; fi',
		"done",
		"fi",
		'if ! command -v "$gc" >/dev/null 2>&1; then',
		'echo "gc is not on this machine" >&2',
		"exit 127",
		"fi",
		'exec "$gc" ' .. table.concat(words, " "),
	}, NL)
end

-- The base64 alphabet, for decoding a probe block's answer.
local B64_ALPHABET = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
local B64_VALUE = {}
for i = 1, #B64_ALPHABET do
	B64_VALUE[B64_ALPHABET:sub(i, i)] = i - 1
end

-- b64_decode restores the bytes a probe block printed as base64.
---@param text string
---@return string? decoded, string? err
local function b64_decode(text)
	local out = {}
	local bits, nbits = 0, 0
	for i = 1, #text do
		local ch = text:sub(i, i)
		if ch == "=" then
			break
		end
		local value = B64_VALUE[ch]
		if value == nil then
			return nil, "the machine's answer is not base64"
		end
		bits = bits * 64 + value
		nbits = nbits + 6
		if nbits >= 8 then
			nbits = nbits - 8
			out[#out + 1] = string.char(math.floor(bits / 2 ^ nbits) % 256)
			bits = bits % 2 ^ nbits
		end
	end
	return table.concat(out)
end

-- read_answer pulls the marked output out of a rendered screen. The block
-- prints its output as base64, so a wrapped line is whitespace to drop rather
-- than a newline lost from the record: decoding restores the output exactly,
-- with its JSONL records still separate. Returns nil while the end marker is
-- missing.
---@param screen string
---@return GascityProbeAnswer? answer, string? err
local function read_answer(screen)
	local first = screen:find(BEGIN_MARK, 1, true)
	if first == nil then
		return nil
	end
	local last = screen:find(END_MARK, first, true)
	if last == nil then
		return nil
	end
	local status = screen:sub(last + #END_MARK):match("^%s*(%-?%d+)>>")
	if status == nil then
		return nil, "the machine's answer ended without a readable exit status"
	end
	local encoded = screen:sub(first + #BEGIN_MARK, last - 1)
	encoded = encoded:gsub("[^%w%+/=]", "")
	local output, err = b64_decode(encoded)
	if output == nil then
		return nil, err
	end
	return { output = output, status = tonumber(status) }
end

-- session_server is the Rex server that owns the session the action was run
-- for, or the local `rex` when the context names no other server.
---@param ctx RexContext
---@return table
local function session_server(ctx)
	local label = ctx and ctx.server
	if label == nil or label == "" then
		return rex
	end
	local ok, srv = pcall(rex.server, label)
	if ok and srv ~= nil then
		return srv
	end
	rex.log("warn", "gascity_control_center: unknown server: " .. tostring(label))
	return rex
end

-- probe runs `script` in a hidden block of the session `ctx` names, on the
-- server that owns it, and returns what the block printed.
---@param ctx RexContext
---@param script string
---@return GascityProbeAnswer? answer, string? err
local function probe(ctx, script)
	local session_id = ctx and ctx.session_id
	if session_id == nil or session_id == "" then
		return nil, "no session to run in"
	end
	local srv = session_server(ctx)

	-- A call for a session on another server needs that session's stream open.
	srv.call("session.attach", { session_id = session_id })

	local block, err = srv.session.new_block({
		session_id = session_id,
		flavor = PROBE_FLAVOR,
		label = "gascity-probe",
		options = {
			shell = "none",
			command = { "/bin/sh", "-c", script },
		},
	})
	if block == nil or block.block_id == nil then
		return nil, "cannot open a probe block: " .. tostring(err)
	end

	local block_id = block.block_id
	local function close()
		srv.call("block.close", { session_id = session_id, block_id = block_id })
	end

	local answer, reason
	for _ = 1, POLL_TURNS do
		-- Rex has no sleep for an action; a command that waits is how one waits.
		rex.exec({ "/bin/sh", "-c", "sleep " .. POLL_NAP })
		-- The block-method RPC takes the method and its input under `args`;
		-- the method name alone is not an RPC method (REX-CONTRACT §4).
		local screen, screen_err = srv.call(BLOCK_METHOD, {
			session_id = session_id,
			block_id = block_id,
			method = "format",
			args = { format = "text", trim = true },
		})
		if screen == nil then
			reason = tostring(screen_err)
		elseif screen.content ~= nil then
			local got, why = read_answer(screen.content)
			if why ~= nil then
				close()
				return nil, why
			end
			if got ~= nil then
				answer = got
				break
			end
		end
	end
	close()
	if answer == nil then
		return nil, reason or "the machine did not answer in time"
	end
	return answer
end

-- run_marked runs a marked script and returns its output. A nonzero exit is an
-- error, never output.
---@param ctx RexContext
---@param script string
---@return string? output, string? err
local function run_marked(ctx, script)
	local answer, err = probe(ctx, script)
	if answer == nil then
		return nil, tostring(err)
	end
	if answer.status ~= 0 then
		return nil, "exit code " .. tostring(answer.status)
	end
	return answer.output
end

-- on_session runs the sh `body` in a hidden block of the session `ctx` names
-- and returns what it printed.
---@param ctx RexContext
---@param body string[]
---@return string? output, string? err
local function on_session(ctx, body)
	return run_marked(ctx, marked_script(body))
end

-- gc runs `gc [--city <args.city>] <args...>` on the session's machine and
-- returns what it printed. An error names the positional words.
---@param ctx RexContext
---@param args GascityArgs
---@return string? output, string? err
local function gc(ctx, args)
	local words = {}
	if args.city ~= nil then
		words[#words + 1] = sh_quote("--city")
		words[#words + 1] = sh_quote(args.city)
	end
	for _, word in ipairs(args) do
		words[#words + 1] = sh_quote(word)
	end
	local output, err = run_marked(ctx, gc_script(words))
	if output == nil then
		return nil, "gc " .. table.concat(args, " ") .. ": " .. tostring(err)
	end
	return output
end

--#endregion

--#region Gas City session and rigs

---A sidecar record for one Rex pane, written by the gc provider. Only the
---fields the Control Center reads are named.
---@class GascityBinding
---@field gc_name string
---@field rex_session_id string
---@field rex_session_label string
---@field work_dir string

---A rig registered with a city, from `gc rig list --json`.
---@class GascityRig
---@field name string
---@field path string
---@field prefix string
---@field hq boolean
---@field suspended boolean
---@field running boolean
---@field beads string

---The `summary` object of `gc rig list --json`.
---@class GascityRigSummary
---@field total integer
---@field suspended integer
---@field running integer

---The parsed output of `gc rig list --json`.
---@class GascityRigs
---@field ok boolean
---@field city_name string
---@field city_path string
---@field rigs GascityRig[]
---@field summary GascityRigSummary

---A command the control center can run, from `gc rex discovery`.
---@class GascityCommand
---@field id string
---@field title string
---@field description string
---@field icon string
---@field words string[]

-- bindings_lines prints the sidecar of the `mayor` binding for session
-- `session_id`. The sidecar is the record that ties a Rex session to a city:
-- `rex_session_label` names the city and `work_dir` is where its agent
-- started. A session with no city has no record, and the block prints nothing.
--
-- This reads the provider's storage directly; asking the provider's binding
-- table instead is provider-side work.
---@param session_id string
---@return string[]
local function bindings_lines(session_id)
	return {
		"base=${GC_EXEC_STATE_DIR:-${GC_REX_STATE_DIR:-${XDG_STATE_HOME:-$HOME/.local/state}/rex-gascity}}",
		"s=" .. sh_quote(session_id),
		"found=",
		'for f in "$base"/*/bindings/*.json; do',
		'[ -f "$f" ] || continue',
		"grep -Eq '\"rex_session_id\"[[:space:]]*:[[:space:]]*\"'\"$s\"'\"' \"$f\" || continue",
		"grep -Eq '\"gc_name\"[[:space:]]*:[[:space:]]*\"mayor\"' \"$f\" || continue",
		'found=$f',
		"break",
		"done",
		'if [ -n "$found" ]; then cat "$found"; fi',
	}
end

-- parse_binding decodes the sidecar a probe block printed. The block prints
-- one pretty-printed object, so it decodes as one record; its newlines reach
-- here because read_answer decodes what the block printed rather than joining
-- the screen's lines. Returns nil when the block printed nothing (a session
-- with no city).
---@param text string
---@return GascityBinding? binding
local function parse_binding(text)
	local trimmed = text:gsub("^%s+", ""):gsub("%s+$", "")
	if trimmed == "" then
		return nil
	end
	local value = rex.json.decode(trimmed)
	if type(value) == "table" and type(value.work_dir) == "string" and value.work_dir ~= "" then
		return value
	end
	return nil
end

-- parse_rigs turns the JSON that `gc rig list --json` writes into a
-- GascityRigs. Like `gc cities`, the command emits JSONL, so every non-empty
-- line is decoded until one carries a `rigs` array; a failure record is
-- reported as the error.
---@param text string
---@return GascityRigs? report, string? err
local function parse_rigs(text)
	local last_err = "no JSON record in output"
	for line in text:gmatch("[^\n]+") do
		local value, err = rex.json.decode(line)
		if value == nil then
			last_err = "invalid JSON: " .. tostring(err)
		elseif type(value) == "table" and type(value.rigs) == "table" then
			local rigs = {}
			for i, rig in ipairs(value.rigs) do
				if type(rig) == "table" then
					rigs[i] = {
						name = tostring(rig.name),
						path = tostring(rig.path),
						prefix = tostring(rig.prefix),
						hq = rig.hq == true,
						suspended = rig.suspended == true,
						running = rig.running == true,
						beads = tostring(rig.beads),
					}
				end
			end
			value.rigs = rigs
			return value
		elseif type(value) == "table" and value.ok == false then
			local detail = value.error
			if type(detail) == "table" then
				return nil, tostring(detail.code) .. ": " .. tostring(detail.message)
			end
			return nil, tostring(value.code) .. ": " .. tostring(value.message)
		else
			last_err = "record has no rigs array"
		end
	end
	return nil, "gc rig list: " .. last_err
end

-- parse_commands turns the JSON that `gc rex discovery` writes into a list
-- of GascityCommand. Like `gc cities`, the command emits JSONL, so every
-- non-empty line is decoded until one carries a `commands` array; a failure
-- record is reported as the error.
---@param text string
---@return GascityCommand[]? commands, string? err
local function parse_commands(text)
	local last_err = "no JSON record in output"
	for line in text:gmatch("[^\n]+") do
		local value, err = rex.json.decode(line)
		if value == nil then
			last_err = "invalid JSON: " .. tostring(err)
		elseif type(value) == "table" and type(value.commands) == "table" then
			local commands = {}
			for i, command in ipairs(value.commands) do
				if type(command) == "table" and type(command.words) == "table" then
					local words = {}
					for j, word in ipairs(command.words) do
						words[j] = tostring(word)
					end
					commands[i] = {
						id = tostring(command.id),
						title = tostring(command.title),
						description = tostring(command.description),
						icon = command.icon and tostring(command.icon) or "terminal",
						words = words,
					}
				end
			end
			return commands
		elseif type(value) == "table" and value.ok == false then
			local detail = value.error
			if type(detail) == "table" then
				return nil, tostring(detail.code) .. ": " .. tostring(detail.message)
			end
			return nil, tostring(value.code) .. ": " .. tostring(value.message)
		else
			last_err = "record has no commands array"
		end
	end
	return nil, "gc rex discovery: " .. last_err
end

-- read_city_root asks the session's machine for the sidecar of its `mayor`
-- and returns the city root the mayor started in, or nil when the session has
-- no city. The mayor is started in the city root, so its work_dir is that
-- root.
---@param ctx RexContext
---@return string? city_root, string? err
local function read_city_root(ctx)
	if ctx == nil or ctx.session_id == nil or ctx.session_id == "" then
		return nil
	end
	local output, err = on_session(ctx, bindings_lines(ctx.session_id))
	if output == nil then
		return nil, "read the session sidecar: " .. tostring(err)
	end
	local binding = parse_binding(output)
	if binding == nil then
		return nil
	end
	return binding.work_dir
end

-- read_rigs asks the session's machine for `gc rig list --json` in the city
-- at `city_root` and parses it.
---@param ctx RexContext
---@param city_root string
---@return GascityRigs? report, string? err
local function read_rigs(ctx, city_root)
	local output, err = gc(ctx, { city = city_root, "rig", "list", "--json" })
	if output == nil then
		return nil, err
	end
	return parse_rigs(output)
end

-- read_commands asks the session's machine for `gc rex discovery` in the city
-- at `city_root` and parses it.
---@param ctx RexContext
---@param city_root string
---@return GascityCommand[]? commands, string? err
local function read_commands(ctx, city_root)
	local output, err = gc(ctx, { city = city_root, "rex", "discovery" })
	if output == nil then
		return nil, err
	end
	return parse_commands(output)
end

--#endregion

-- The Rex flavor that runs a shell or a chosen command. It matches the flavor
-- gc's provider launches its own panes with (provider/internal/launch/launch.go).
local terminal_flavor = "com.superlogical.terminal.shell"

-- client_views_session reports whether a client is attached to `session_id`.
---@param client table
---@param session_id string
---@return boolean
local function client_views_session(client, session_id)
	local ids = client.session_ids
	if type(ids) ~= "table" then
		return false
	end
	for _, id in ipairs(ids) do
		if id == session_id then
			return true
		end
	end
	return false
end

-- select_window asks the Rex app attached to `session_id` to show `window_id`.
-- Focusing on the server (new_window's own focus, or session.focus_block) does
-- not move the app's view, so the app has to run its own action; client.perform
-- reaches it on whichever server owns the session.
---@param srv table
---@param session_id string
---@param window_id string
local function select_window(srv, session_id, window_id)
	local listing, err = srv.call("client.list", {})
	if listing == nil then
		rex.log("warn", "gascity: list clients: " .. tostring(err))
		return
	end
	for _, client in ipairs(listing.clients or {}) do
		local info = client.info or {}
		if info.kind == "app" and client_views_session(client, session_id) then
			local ok, result, perr = pcall(srv.call, "client.perform", {
				client_id = client.client_id,
				action = "session.select",
				session_id = session_id,
				args = { session_id = session_id, window_id = window_id },
			})
			if not ok then
				rex.log("warn", "gascity: select window: " .. tostring(result))
			elseif result == nil then
				rex.log("warn", "gascity: select window: " .. tostring(perr))
			end
		end
	end
end

-- open_tab opens a terminal tab in the session the action ran for, in `spec`'s
-- directory and running `spec.command`, and returns the new block's id. A new
-- window becomes the active tab in Rex, so its shell takes focus, which a split
-- on the current tab does not reliably.
---@param ctx RexContext
---@param spec { command?: string[], cwd?: string }
---@return string?
local function open_tab(ctx, spec)
	---@type RexTerminalOptions
	local opts = {}
	if spec.command then
		opts.command = spec.command
	end
	if spec.cwd then
		opts.cwd = spec.cwd
	end

	local layout = rex.layout.block({
		flavor = terminal_flavor,
		options = opts,
	})

	local session_id = ctx and ctx.session_id
	if session_id == nil or session_id == "" then
		rex.log("error", "gascity: open tab: no session to open it in")
		return nil
	end

	-- The session may live on another server, reached the same way the probe
	-- reaches it: attach its stream, then call through it.
	local srv = session_server(ctx)
	srv.call("session.attach", { session_id = session_id })

	local result, err = srv.session.new_window({
		session_id = session_id,
		layout = layout,
	})
	if result == nil then
		rex.log("error", "gascity: open tab: " .. tostring(err))
		return nil
	end

	-- The new window is active on the server; ask the app to show it too.
	if result.window_id ~= nil then
		select_window(srv, session_id, result.window_id)
	end

	local ids = result.block_ids
	return ids and ids[1]
end

-- open_float opens a floating pane over the session's current view and runs
-- `spec.script` in it, returning the new block's id. The pane stays open
-- when the command exits (exit.on_completion = false), so its output is
-- readable.
---@param ctx RexContext
---@param spec { script: string, cwd?: string }
---@return string?
local function open_float(ctx, spec)
	local session_id = ctx and ctx.session_id
	if session_id == nil or session_id == "" then
		rex.log("error", "gascity: open float: no session to open it in")
		return nil
	end

	---@type RexTerminalOptions
	local opts = {
		shell = "none",
		command = { "/bin/sh", "-c", spec.script },
		exit = { on_completion = false },
	}
	if spec.cwd then
		opts.cwd = spec.cwd
	end

	local layout = rex.layout.block({
		flavor = terminal_flavor,
		options = opts,
	})

	local srv = session_server(ctx)
	srv.call("session.attach", { session_id = session_id })

	local result, err = srv.session.new_layer({
		session_id = session_id,
		layout = layout,
		bounds = { 0.08, 0.16, 0.84, 0.56 },
		focus = true,
	})
	if result == nil then
		rex.log("error", "gascity: open float: " .. tostring(err))
		return nil
	end

	local ids = result.block_ids
	return ids and ids[1]
end

--#region Control Center model

-- The model is the Control Center's rules as data: which actions it offers,
-- which rigs each action offers, and what picking one does. It is built from
-- the parsed rig report alone and calls nothing, so the rules are read without
-- a picker or a server.

---What picking a rig does: open a shell there, or `gc rig <verb>` it.
---@alias GascityEffect "open_terminal" | "resume" | "suspend" | "run_command"

---One picker item. A rig item carries its rig; an item without one is the
---placeholder an action shows when it offers no rig.
---@class GascityMenuItem
---@field id string
---@field title string
---@field subtitle? string
---@field icon? string
---@field rig? GascityRig
---@field command? GascityCommand

---A Control Center action: its menu item, and the rigs it offers.
---@class GascityMenuAction: GascityMenuItem
---@field effect GascityEffect
---@field items GascityMenuItem[]

---@class GascityMenu
---@field title string
---@field actions GascityMenuAction[]

-- rig_state is a rig's display state, read from `suspended` alone. `gc rig list`
-- also reports `running` (a runtime probe of whether agents are up), but the
-- Control Center only acts on suspension, so it does not show that.
---@param rig GascityRig
---@return "running" | "suspended"
local function rig_state(rig)
	if rig.suspended then
		return "suspended"
	end
	return "running"
end

-- rig_item is a rig as a picker item: its path and state below the name, and
-- an icon for headquarters, a live rig, or a suspended one.
---@param rig GascityRig
---@return GascityMenuItem
local function rig_item(rig)
	local icon = "terminal"
	if rig.hq then
		icon = "star"
	elseif rig_state(rig) == "suspended" then
		icon = "clock"
	end
	return {
		id = rig.name,
		title = rig.name,
		subtitle = rig.path .. " \194\183 " .. rig_state(rig),
		icon = icon,
		rig = rig,
	}
end

-- The Control Center's actions. `offers` picks the rigs an action lists;
-- `empty` is shown when it lists none. The HQ rig is the city itself: it has
-- no agents to reconcile, so it is never suspended or resumed.
---@type { id: string, title: string, subtitle: string, icon: string, effect: GascityEffect, empty: string, offers: fun(rig: GascityRig): boolean }[]
local ACTIONS = {
	{
		id = "open_terminal",
		title = "Open Terminal",
		subtitle = "Open a shell in the rig's directory.",
		icon = "terminal",
		effect = "open_terminal",
		empty = "No rigs found",
		offers = function()
			return true
		end,
	},
	{
		id = "resume_rig",
		title = "Resume rig",
		subtitle = "Let the reconciler start the rig's agents.",
		icon = "plus",
		effect = "resume",
		empty = "No suspended rigs",
		offers = function(rig)
			return rig_state(rig) == "suspended" and not rig.hq
		end,
	},
	{
		id = "suspend_rig",
		title = "Suspend rig",
		subtitle = "Have the reconciler skip the rig's agents.",
		icon = "clock",
		effect = "suspend",
		empty = "No running rigs",
		offers = function(rig)
			return rig_state(rig) == "running" and not rig.hq
		end,
	},
}

-- control_center builds the Control Center for the city at `city_root` from
-- its rig report and the commands discovery found: titled by the city name
-- (else the root), with each action's rigs already chosen and a Commands
-- action for the discovered commands.
---@param report GascityRigs
---@param city_root string
---@param commands GascityCommand[]?
---@return GascityMenu
local function control_center(report, city_root, commands)
	---@type GascityMenuAction[]
	local actions = {}
	for _, spec in ipairs(ACTIONS) do
		---@type GascityMenuItem[]
		local items = {}
		for _, rig in ipairs(report.rigs or {}) do
			if spec.offers(rig) then
				items[#items + 1] = rig_item(rig)
			end
		end
		if #items == 0 then
			items[1] = { id = "no_rigs", title = spec.empty }
		end
		actions[#actions + 1] = {
			id = spec.id,
			title = spec.title,
			subtitle = spec.subtitle,
			icon = spec.icon,
			effect = spec.effect,
			items = items,
		}
	end

	if commands ~= nil and #commands > 0 then
		---@type GascityMenuItem[]
		local items = {}
		for _, command in ipairs(commands) do
			items[#items + 1] = {
				id = command.id,
				title = command.title,
				subtitle = command.description,
				icon = command.icon,
				command = command,
			}
		end
		actions[#actions + 1] = {
			id = "run_command",
			title = "Commands",
			subtitle = "Run a Gas City command in a floating pane.",
			icon = "terminal",
			effect = "run_command",
			items = items,
		}
	end
	return { title = tostring(report.city_name or city_root), actions = actions }
end

--#endregion

--#region Control Center

-- choose shows `items` under `title` and returns the picked one, or nil on
-- cancel or an unsupported prompt.
---@generic T: GascityMenuItem
---@param items T[]
---@param placeholder string
---@param title string
---@return T?
local function choose(items, placeholder, title)
	local by_id = {}
	---@type RexUIPickItem[]
	local pick_items = {}
	for _, item in ipairs(items) do
		by_id[item.id] = item
		pick_items[#pick_items + 1] = {
			id = item.id,
			title = item.title,
			subtitle = item.subtitle,
			icon = item.icon,
		}
	end

	local picked, why = prompt("pick", {
		title = title,
		placeholder = placeholder,
		confirm = "Open",
		items = pick_items,
	})
	if picked == nil then
		if why ~= "cancelled" and why ~= "unsupported" then
			rex.log("warn", "gascity_control_center: " .. tostring(why or "no answer"))
		end
		return nil
	end
	return by_id[picked]
end

-- perform carries out `effect` on `rig` in the city at `city_root`.
---@param ctx RexContext
---@param city_root string
---@param effect GascityEffect
---@param rig GascityRig
---@return any
local function perform(ctx, city_root, effect, rig)
	if effect == "open_terminal" then
		return open_tab(ctx, { cwd = rig.path })
	end
	local output, err = gc(ctx, { city = city_root, "rig", effect, rig.name })
	if output == nil then
		rex.log("error", "gascity: " .. tostring(err))
	end
	return output
end

-- run_command runs a discovered `gc rex` command in a floating pane.
---@param ctx RexContext
---@param city_root string
---@param command GascityCommand
---@return any
local function run_command(ctx, city_root, command)
	-- Name the city explicitly, in the same order as gc(): an inherited city
	-- environment variable in the pane would otherwise target another city
	-- than the one the command was discovered for.
	local words = { sh_quote("--city"), sh_quote(city_root) }
	for _, word in ipairs(command.words or {}) do
		words[#words + 1] = sh_quote(word)
	end
	return open_float(ctx, { script = gc_pane_script(words), cwd = city_root })
end

-- setup registers the Control Center. The entry shim loads this module and
-- calls setup once; the action's run keeps the context Rex hands it.
---@param _ table? Amber plugin config, unused by this extension.
local function setup(_)
	rex.action({
		name = "gascity_control_center",
		title = "Gas City: Control Center",
		description = "Open the Gas City Control Center.",
		category = "Gas City",
		keywords = "gascity control center menu",
		run = function(ctx)
			local city_root, city_err = read_city_root(ctx)
			if city_root == nil and city_err ~= nil then
				rex.log("warn", "gascity_control_center: " .. tostring(city_err))
			end

			-- A session that does not run in a city has nothing to act on.
			if city_root == nil then
				choose({
					{
						id = "no_city",
						title = "No city detected",
						subtitle = "Open the Control Center from a session that runs in a city.",
					},
				}, "", "Gas City")
				return nil
			end

			local report, err = read_rigs(ctx, city_root)
			if report == nil then
				rex.log("error", "gascity_control_center: " .. tostring(err))
				return nil
			end

			local commands, commands_err = read_commands(ctx, city_root)
			if commands == nil then
				rex.log("warn", "gascity_control_center: " .. tostring(commands_err))
			end

			local menu = control_center(report, city_root, commands)
			-- Escape from a rig picker, or picking its placeholder, returns to the
			-- menu; Escape on the menu closes the action.
			while true do
				local action = choose(menu.actions, "", menu.title)
				if action == nil then
					return nil
				end
				local item = choose(action.items, "Filter", action.title)
				if item ~= nil then
					if item.command ~= nil then
						return run_command(ctx, city_root, item.command)
					elseif item.rig ~= nil then
						return perform(ctx, city_root, action.effect, item.rig)
					end
				end
			end
		end,
	})
end

--#endregion

return { setup = setup }
