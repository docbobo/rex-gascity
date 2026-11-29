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

--#region Probing a session

-- The action's Lua runs on the Rex server that loaded this file, which is not
-- always the machine the session lives on: a session owned by another host (a
-- `rex hosts` entry) runs its blocks there, and `rex.exec` here would ask the
-- wrong machine. Rex routes `rex.server(label)` calls to the owning server, so
-- the registry is read by running the command in a hidden block of the session
-- and reading what the block printed.

local PROBE_FLAVOR = "com.superlogical.terminal.shell"
local FORMAT_METHOD = "com.superlogical.terminal.format"
local BEGIN_MARK = "<<gascity-begin>>"
local END_MARK = "<<gascity-end"
local POLL_TURNS = 50 -- a turn is 50 ms, so two and a half seconds at most
local POLL_NAP = "0.05"

-- A newline and a carriage return, without putting an escape in the Lua source
-- that a reader of this file could mistake for layout.
local NL = string.char(10)
local CR = string.char(13)

---The marked output a probe block printed.
---@class GascityProbeAnswer
---@field output string
---@field status integer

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

-- gc_run_script is the POSIX sh a probe block runs: find gc, then run
-- `command` (already-quoted shell that follows `"$gc"`) and print its output
-- between the two markers. The end marker carries the command's exit status, so
-- a failure is not read as empty output.
---@param command string
---@param linger boolean
---@return string
local function gc_run_script(command, linger)
	local places = {}
	for _, place in ipairs(GC_PLACES) do
		places[#places + 1] = '"' .. place .. '"'
	end
	local lines = {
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
		"echo '" .. BEGIN_MARK .. "'",
		'"$gc" ' .. command,
		"status=$?",
		'echo "' .. END_MARK .. ' $status>>"',
	}
	if linger then
		-- Rex keeps a block that still has a program in it; this one waits to
		-- be closed, so the answer is there to read.
		lines[#lines + 1] = "sleep 30"
	end
	return table.concat(lines, NL)
end

-- bindings_script prints the sidecar of the `mayor` binding for session
-- `session_id`. The sidecar is the record that ties a Rex session to a city:
-- `rex_session_label` names the city and `work_dir` is where its agent
-- started. A session with no city has no record, and the block prints nothing.
---@param session_id string
---@param linger boolean
---@return string
local function bindings_script(session_id, linger)
	local lines = {
		"base=${GC_EXEC_STATE_DIR:-${GC_REX_STATE_DIR:-${XDG_STATE_HOME:-$HOME/.local/state}/rex-gascity}}",
		"s=" .. sh_quote(session_id),
		"echo '" .. BEGIN_MARK .. "'",
		'for f in "$base"/*/bindings/*.json; do',
		'[ -f "$f" ] || continue',
		"grep -Eq '\"rex_session_id\"[[:space:]]*:[[:space:]]*\"'\"$s\"'\"' \"$f\" || continue",
		"grep -Eq '\"gc_name\"[[:space:]]*:[[:space:]]*\"mayor\"' \"$f\" || continue",
		'cat "$f"',
		"break",
		"done",
		'echo "' .. END_MARK .. ' $?>>"',
	}
	if linger then
		lines[#lines + 1] = "sleep 30"
	end
	return table.concat(lines, NL)
end

-- rigs_script runs `gc rig list --json` in the city rooted at `city_root`.
---@param city_root string
---@param linger boolean
---@return string
local function rigs_script(city_root, linger)
	return gc_run_script("--city " .. sh_quote(city_root) .. " rig list --json", linger)
end

-- read_answer pulls the marked output out of a rendered screen. A terminal
-- wraps long lines, so a newline inside the JSON is a wrap: drop them all and
-- the JSON is one line again. Returns nil while the end marker is missing.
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
	local output = screen:sub(first + #BEGIN_MARK, last - 1)
	output = output:gsub(CR, ""):gsub(NL, ""):gsub("^%s+", ""):gsub("%s+$", "")
	local status = screen:sub(last + #END_MARK):match("^%s*(%-?%d+)>>")
	if status == nil then
		return nil, "the machine's answer ended without a readable exit status"
	end
	return { output = output, status = tonumber(status) }
end

-- probe runs `script` in a hidden block of the session `ctx` names, on the
-- server that owns it, and returns what the block printed.
---@param ctx RexContext
---@param srv table
---@param script string
---@return GascityProbeAnswer? answer, string? err
local function probe(ctx, srv, script)
	local session_id = ctx and ctx.session_id
	if session_id == nil or session_id == "" then
		return nil, "no session to read the registry from"
	end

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
		local screen, screen_err = srv.call(FORMAT_METHOD, {
			session_id = session_id,
			block_id = block_id,
			format = "text",
			trim = true,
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

-- parse_binding decodes the sidecar a probe block printed. The block prints
-- one pretty-printed object; read_answer has already joined its lines, so it
-- decodes as one record. Returns nil when the block printed nothing (a
-- session with no city).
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
	local answer, err = probe(ctx, session_server(ctx), bindings_script(ctx.session_id, true))
	if answer == nil then
		return nil, "read the session sidecar: " .. tostring(err)
	end
	if answer.status ~= 0 then
		return nil, "read the session sidecar: exit code " .. tostring(answer.status)
	end
	local binding = parse_binding(answer.output)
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
	local answer, err = probe(ctx, session_server(ctx), rigs_script(city_root, true))
	if answer == nil then
		return nil, "gc rig list: " .. tostring(err)
	end
	if answer.status ~= 0 then
		return nil, "gc rig list: exit code " .. tostring(answer.status)
	end
	return parse_rigs(answer.output)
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
			local ok, perr = pcall(srv.call, "client.perform", {
				client_id = client.client_id,
				action = "session.select",
				session_id = session_id,
				args = { session_id = session_id, window_id = window_id },
			})
			if not ok then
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

--#region Control Center

---A Control Center entry.
---@class GascityMenuEntry
---@field id string
---@field title string
---@field subtitle? string
---@field icon? string
---@field run fun(ctx: RexContext): any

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

-- rig_subtitle is a rig's secondary line: its path and state.
---@param rig GascityRig
---@return string
local function rig_subtitle(rig)
	return rig.path .. " \194\183 " .. rig_state(rig)
end

-- rig_icon is a rig's icon by state: headquarters, a live rig, or a suspended
-- one.
---@param rig GascityRig
---@return string
local function rig_icon(rig)
	if rig.hq then
		return "star"
	end
	if rig_state(rig) == "suspended" then
		return "clock"
	end
	return "terminal"
end

-- rig_control runs `gc rig <verb> <rig>` in the city at `city_root` on the
-- session's machine, and returns what it printed.
---@param ctx RexContext
---@param city_root string
---@param verb string
---@param rig GascityRig
---@return string?
local function rig_control(ctx, city_root, verb, rig)
	local command = "--city " .. sh_quote(city_root) .. " rig " .. verb .. " " .. sh_quote(rig.name)
	local answer, err = probe(ctx, session_server(ctx), gc_run_script(command, true))
	if answer == nil then
		rex.log("error", "gascity: gc rig " .. verb .. ": " .. tostring(err))
		return nil
	end
	if answer.status ~= 0 then
		rex.log("error", "gascity: gc rig " .. verb .. ": exit code " .. tostring(answer.status))
		return nil
	end
	return answer.output
end

-- pick_entry shows `entries` under `title` and runs the picked one. Returns
-- the entry's result, or nil on cancel or an unsupported prompt.
---@param ctx RexContext
---@param entries GascityMenuEntry[]
---@param placeholder string
---@param title? string
local function pick_entry(ctx, entries, placeholder, title)
	---@type table<string, GascityMenuEntry>
	local by_id = {}
	---@type RexUIPickItem[]
	local items = {}
	for _, entry in ipairs(entries) do
		by_id[entry.id] = entry
		items[#items + 1] = {
			id = entry.id,
			title = entry.title,
			subtitle = entry.subtitle,
			icon = entry.icon,
		}
	end

	local picked, why = prompt("pick", {
		title = title or "Gas City",
		placeholder = placeholder,
		confirm = "Open",
		items = items,
	})
	if picked == nil then
		if why ~= "cancelled" and why ~= "unsupported" then
			rex.log("warn", "gascity_control_center: " .. tostring(why or "no answer"))
		end
		return nil
	end

	local entry = by_id[picked]
	if entry == nil then
		return nil
	end
	return entry.run(ctx)
end

-- BACK is returned by a sub-picker the user dismissed with Escape, so its
-- caller can show the parent menu again instead of closing.
local BACK = "gascity:back"
-- rig_picker asks which rig to act on, showing only those `keep` accepts, and
-- runs `act` for the chosen one.
---@param ctx RexContext
---@param rigs GascityRig[]
---@param title string
---@param keep fun(rig: GascityRig): boolean
---@param empty string
---@param act fun(ctx: RexContext, rig: GascityRig): any
---@return any
local function rig_picker(ctx, rigs, title, keep, empty, act)
	---@type GascityMenuEntry[]
	local entries = {}
	for _, rig in ipairs(rigs) do
		if keep(rig) then
			entries[#entries + 1] = {
				id = rig.name,
				title = rig.name,
				subtitle = rig_subtitle(rig),
				icon = rig_icon(rig),
				run = function()
					return act(ctx, rig)
				end,
			}
		end
	end
	if #entries == 0 then
		entries[1] = {
			id = "no_rigs",
			title = empty,
			run = function()
				return nil
			end,
		}
	end
	local result = pick_entry(ctx, entries, "Filter rigs", title)
	if result == nil then
		return BACK
	end
	return result
end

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
			return pick_entry(ctx, {
				{
					id = "no_city",
					title = "No city detected",
					subtitle = "Open the Control Center from a session that runs in a city.",
					run = function()
						return nil
					end,
				},
			}, "", "Gas City")
		end

		local report, err = read_rigs(ctx, city_root)
		if report == nil then
			rex.log("error", "gascity_control_center: " .. tostring(err))
			return nil
		end

		local rigs = report.rigs
		local city_name = tostring(report.city_name or city_root)

		-- The Control Center's actions. Each asks which rig, then acts on it.
		---@type GascityMenuEntry[]
		local actions = {
			{
				id = "open_terminal",
				title = "Open Terminal",
				subtitle = "Open a shell in the rig's directory.",
				icon = "terminal",
				run = function()
					local open = function(c, rig)
						return open_tab(c, { cwd = rig.path })
					end
					return rig_picker(ctx, rigs, "Open Terminal", function() return true end, "No rigs found", open)
				end,
			},
			{
				id = "resume_rig",
				title = "Resume rig",
				subtitle = "Let the reconciler start the rig's agents.",
				icon = "plus",
				run = function()
					local resume = function(c, rig)
						return rig_control(c, city_root, "resume", rig)
					end
					-- The HQ rig is the city itself; it has no agents to reconcile, so it is
					-- not suspended or resumed.
					return rig_picker(ctx, rigs, "Resume rig", function(rig) return rig_state(rig) == "suspended" and not rig.hq end, "No suspended rigs", resume)
				end,
			},
			{
				id = "suspend_rig",
				title = "Suspend rig",
				subtitle = "Have the reconciler skip the rig's agents.",
				icon = "clock",
				run = function()
					local suspend = function(c, rig)
						return rig_control(c, city_root, "suspend", rig)
					end
					return rig_picker(ctx, rigs, "Suspend rig", function(rig) return rig_state(rig) == "running" and not rig.hq end, "No running rigs", suspend)
				end,
			},
		}
		-- Escape from a sub-picker returns here; Escape here closes the action.
		while true do
			local result = pick_entry(ctx, actions, "", city_name)
			if result ~= BACK then
				return result
			end
		end
	end,
})

--#endregion
