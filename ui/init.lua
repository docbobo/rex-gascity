-- Gas City UI for Rex.
--
-- The Control Center is the Gas City extension's single entry point. It reads
-- the machine-wide city registry with `gc cities --json` and opens a menu with
-- one entry per city. Picking an entry runs it.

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

--#region Gas City registry

---A city recorded in Gas City's machine-wide registry.
---@class GascityCity
---@field name string
---@field path string

---The parsed output of `gc cities --json`.
---@class GascityCities
---@field cities GascityCity[]
---@field ok boolean
---@field registry_path string
---@field schema_version string|integer

-- parse_cities turns the JSON that `gc cities --json` writes into a
-- GascityCities. The command emits JSONL, so every non-empty line is decoded
-- until one carries a `cities` array; a payload with no such record is an error.
---@param text string
---@return GascityCities? report, string? err
local function parse_cities(text)
	local last_err = "no JSON record in output"
	for line in text:gmatch("[^\n]+") do
		local value, err = rex.json.decode(line)
		if value == nil then
			last_err = "invalid JSON: " .. tostring(err)
		elseif type(value) == "table" and type(value.cities) == "table" then
			local cities = {}
			for i, city in ipairs(value.cities) do
				if type(city) == "table" then
					cities[i] = {
						name = tostring(city.name),
						path = tostring(city.path),
					}
				end
			end
			value.cities = cities
			return value
		else
			last_err = "record has no cities array"
		end
	end
	return nil, "gc cities: " .. last_err
end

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

-- gc_script runs `gc cities --json`, the machine-wide city registry.
---@param linger boolean
---@return string
local function gc_script(linger)
	return gc_run_script("cities --json", linger)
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

-- read_cities_locally runs gc on this server. It is the path for a run with no
-- session, such as the CLI without -s; the app names a session and takes the
-- block probe below.
---@return GascityCities? report, string? err
local function read_cities_locally()
	local result, err = rex.exec({ "/bin/sh", "-c", gc_script(false) })
	if result == nil then
		return nil, "gc cities: " .. tostring(err)
	end
	local answer, why = read_answer(result.stdout or "")
	if why ~= nil then
		return nil, why
	end
	if answer == nil then
		return nil, "gc cities: no answer"
	end
	if answer.status ~= 0 then
		return nil, "gc cities: exit code " .. tostring(answer.status)
	end
	return parse_cities(answer.output)
end

-- read_cities asks the session's machine for `gc cities --json` and parses it.
---@param ctx RexContext
---@return GascityCities? report, string? err
local function read_cities(ctx)
	if ctx == nil or ctx.session_id == nil or ctx.session_id == "" then
		return read_cities_locally()
	end
	local answer, err = probe(ctx, session_server(ctx), gc_script(true))
	if answer == nil then
		return nil, "gc cities: " .. tostring(err)
	end
	if answer.status ~= 0 then
		return nil, "gc cities: exit code " .. tostring(answer.status)
	end
	return parse_cities(answer.output)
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

-- open_pane opens a terminal pane beside ctx.block_id and returns its id.
---@param ctx RexContext
---@param spec { command?: string[], cwd?: string }
---@return string?
local function open_pane(ctx, spec)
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

	local result, err = rex.session.new_split({
		anchor_id = ctx.block_id,
		direction = "horizontal",
		side = "after",
		focus = true,
		layout = layout,
	})
	if result == nil then
		rex.log("error", "gascity: open pane: " .. tostring(err))
		return nil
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

-- city_entry builds the menu entry for one city. The city name is the entry id,
-- which is what the picked id is matched back to.
---@param city GascityCity
---@return GascityMenuEntry
local function city_entry(city)
	return {
		id = city.name,
		title = city.name,
		subtitle = city.path,
		run = function(ctx)
			-- A city opens a shell in its directory. What a city should open is
			-- not settled yet; this is the placeholder.
			return open_pane(ctx, { cwd = city.path })
		end,
	}
end

-- session_entry is the menu entry for the session the action runs in. Its
-- subtitle is the session id, so the list shows where you are; picking it
-- reports the ids Rex handed the action, which is how a local session is told
-- apart from one on another server.
---@param ctx RexContext
---@return GascityMenuEntry
local function session_entry(ctx)
	local session_id = ctx and ctx.session_id or nil
	local server = ctx and ctx.server or nil
	local block_id = ctx and ctx.block_id or nil
	local client_id = ctx and ctx.client_id or nil
	local origin = ctx and ctx.origin or nil

	return {
		id = "__session__",
		title = "Session",
		subtitle = tostring(session_id or "(no session)"),
		icon = "server",
		run = function()
			---@type RexUIPickItem[]
			local items = {
				{ id = "session_id", title = "Session ID", subtitle = tostring(session_id or "(none)") },
				{ id = "server", title = "Server", subtitle = tostring(server or "(local)") },
				{ id = "block_id", title = "Block ID", subtitle = tostring(block_id or "(none)") },
				{ id = "client_id", title = "Client ID", subtitle = tostring(client_id or "(none)") },
				{ id = "origin", title = "Origin", subtitle = tostring(origin or "(none)") },
			}
			prompt("pick", {
				title = "Session",
				confirm = "Close",
				items = items,
			})
			return nil
		end,
	}
end

-- city_entries maps the registry's cities to menu entries, in registry order.
---@param cities GascityCity[]
---@return GascityMenuEntry[]
local function city_entries(cities)
	---@type GascityMenuEntry[]
	local entries = {}
	for i, city in ipairs(cities) do
		entries[i] = city_entry(city)
	end
	return entries
end

-- rig_entry builds the menu entry for one rig. Picking it opens a shell in the
-- rig's directory, matching how a city entry opens one in the city.
---@param rig GascityRig
---@return GascityMenuEntry
local function rig_entry(rig)
	local subtitle = rig.path
	if rig.running then
		subtitle = subtitle .. " \194\183 running"
	end
	return {
		id = rig.name,
		title = rig.name,
		subtitle = subtitle,
		run = function(ctx)
			return open_pane(ctx, { cwd = rig.path })
		end,
	}
end

-- rig_entries maps a city's rigs to menu entries, in `gc rig list` order.
---@param rigs GascityRig[]
---@return GascityMenuEntry[]
local function rig_entries(rigs)
	---@type GascityMenuEntry[]
	local entries = {}
	for i, rig in ipairs(rigs) do
		entries[i] = rig_entry(rig)
	end
	return entries
end

-- pick_entry shows `entries` and runs the picked one. Returns the entry's
-- result, or nil on cancel or an unsupported prompt.
---@param ctx RexContext
---@param entries GascityMenuEntry[]
---@param placeholder string
local function pick_entry(ctx, entries, placeholder)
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
		title = "Gas City",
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

		-- A session that runs in a city lists that city's rigs. One that does
		-- not falls back to the machine-wide registry of cities.
		if city_root ~= nil then
			local report, err = read_rigs(ctx, city_root)
			if report == nil then
				rex.log("error", "gascity_control_center: " .. tostring(err))
				return nil
			end

			---@type GascityMenuEntry[]
			local entries = { session_entry(ctx) }
			for _, entry in ipairs(rig_entries(report.rigs)) do
				entries[#entries + 1] = entry
			end
			if #report.rigs == 0 then
				entries[#entries + 1] = {
					id = "no_rigs",
					title = "No rigs found",
					subtitle = "City: " .. tostring(report.city_name or city_root),
					run = function()
						return nil
					end,
				}
			end
			return pick_entry(ctx, entries, "Filter rigs")
		end

		local report, err = read_cities(ctx)
		if report == nil then
			rex.log("error", "gascity_control_center: " .. tostring(err))
			return nil
		end

		-- The session entry is always first, so the menu says where the action
		-- runs even when the registry has no cities.
		---@type GascityMenuEntry[]
		local entries = { session_entry(ctx) }
		for _, entry in ipairs(city_entries(report.cities)) do
			entries[#entries + 1] = entry
		end
		if #report.cities == 0 then
			entries[#entries + 1] = {
				id = "no_cities",
				title = "No cities found",
				subtitle = "Registry: " .. tostring(report.registry_path),
				run = function()
					return nil
				end,
			}
		end
		return pick_entry(ctx, entries, "Filter cities")
	end,
})

--#endregion
