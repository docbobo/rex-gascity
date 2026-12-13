-- Gas City listener: watches one Rex session and publishes the state file.
--
-- ADR-0043: one long-lived `rex do` script per city replaces a `rex` process
-- launch with a file read. This script is the writer. It registers handlers for
-- the two kinds of change that matter, marks a session or a block dirty, and a
-- 50 ms timer coalesces the marks into one re-read per dirty target. Nothing is
-- ever applied as a delta: an event is only a hint to re-read.
--
-- It writes `D/listener/state.json` in the `rex.listener.state.v2` format
-- (`docs/listener-state.md`, `pack/listener/state.lua`), with a temporary file
-- and `os.rename` so a reader never sees a torn document. A 1-2 s tick
-- republishes the in-memory document so `published_at` doubles as a liveness
-- proof, and exits when the provider's heartbeat file goes stale.
--
-- Configuration (all four required; the runbook is `docs/listener.md`):
--   GC_REX_LISTENER_SESSION      the one session this city owns
--   GC_REX_LISTENER_STATE_DIR    D, the city state directory
--   GC_REX_LISTENER_HEARTBEAT    the file the provider touches
--   GC_REX_LISTENER_BUILD_ID     this build's identity, stamped verbatim
-- Optional:
--   GC_REX_LISTENER_TICK_MS      republish interval in ms, default 1500,
--                                clamped to [1000, 2000]
--   GC_REX_LISTENER_STALE_AFTER  heartbeat age in seconds, default 30
--
-- The script is plain Lua 5.1 and calls only documented `rex do` host APIs
-- plus os/io. Requiring it (as `pack/tests/listener-script.lua` does) returns
-- the module without running; `rex do pack/listener/listener.lua` runs it.

local M = {}

local function script_root()
	local source = (debug.getinfo(1, "S").source or ""):gsub("^@", "")
	local root = source:match("^(.*)/[^/]+$")
	if root ~= nil and root ~= "" then
		return root
	end
	return (arg and arg[1]) or os.getenv("GC_REPO_ROOT") or "."
end

local here = script_root()
local state = dofile(here .. "/state.lua")

local function timestamp()
	return os.date("!%Y-%m-%dT%H:%M:%S", os.time()) .. ".000Z"
end

local function env(name)
	local value = os.getenv(name)
	if value == nil then
		return nil
	end
	return value
end

local function number_or(value, default)
	local parsed = tonumber(value)
	if parsed == nil then
		return default
	end
	return parsed
end

-- M.config_from_env reads the documented variables and applies the documented
-- defaults. It does not validate; M.run does, before any host call.
function M.config_from_env()
	local tick_ms = number_or(env("GC_REX_LISTENER_TICK_MS"), 1500)
	if tick_ms < 1000 then
		tick_ms = 1000
	elseif tick_ms > 2000 then
		tick_ms = 2000
	end
	return {
		session = env("GC_REX_LISTENER_SESSION"),
		state_dir = env("GC_REX_LISTENER_STATE_DIR"),
		heartbeat = env("GC_REX_LISTENER_HEARTBEAT"),
		build_id = env("GC_REX_LISTENER_BUILD_ID"),
		tick_ms = tick_ms,
		stale_after = number_or(env("GC_REX_LISTENER_STALE_AFTER"), 30),
	}
end

local function blank(value)
	return value == nil or type(value) ~= "string" or value:match("^%s*$") ~= nil
end

-- M.run(config) is the whole script. It returns nothing; it keeps running on
-- the host's event loop until rex.stop, or returns after its last host call
-- when the host has no timers.
function M.run(config)
	config = config or M.config_from_env()

	local missing = false
	local required = {
		{ "GC_REX_LISTENER_SESSION", config.session },
		{ "GC_REX_LISTENER_STATE_DIR", config.state_dir },
		{ "GC_REX_LISTENER_HEARTBEAT", config.heartbeat },
		{ "GC_REX_LISTENER_BUILD_ID", config.build_id },
	}
	for _, item in ipairs(required) do
		if blank(item[2]) then
			io.stderr:write("listener: " .. item[1] .. " is required and must not be blank\n")
			missing = true
		end
	end
	if missing then
		rex.stop(2)
		return
	end

	local existing = rex.exec({ "test", "-d", config.state_dir })
	if existing == nil or existing.code ~= 0 then
		io.stderr:write("listener: GC_REX_LISTENER_STATE_DIR " .. config.state_dir .. " is not an existing directory\n")
		rex.stop(2)
		return
	end

	local directory = config.state_dir .. "/listener"
	local made = rex.exec({ "mkdir", "-p", directory })
	if made == nil or made.code ~= 0 then
		io.stderr:write("listener: cannot create " .. directory .. "\n")
		rex.stop(2)
		return
	end

	local document = {
		schema = state.SCHEMA_V2,
		build_id = config.build_id,
		published_at = timestamp(),
		sessions = {},
		blocks = {},
	}

	local function publish()
		document.published_at = timestamp()
		local temporary = directory .. "/state.json.tmp"
		local destination = directory .. "/state.json"
		local ok, err = pcall(function()
			local file, open_err = io.open(temporary, "wb")
			if file == nil then
				error(open_err or ("cannot open " .. temporary), 0)
			end
			local wrote, write_err = file:write(state.encode(document))
			file:close()
			if not wrote then
				error(write_err or ("cannot write " .. temporary), 0)
			end
			local renamed, rename_err = os.rename(temporary, destination)
			if not renamed then
				error(rename_err or ("cannot rename " .. temporary), 0)
			end
		end)
		if not ok then
			os.remove(temporary)
			rex.log("warn", "listener: publish failed: " .. tostring(err))
		end
	end

	local function as_array(list)
		local out = {}
		for index = 1, #list do
			out[index] = list[index]
		end
		return setmetatable(out, state.array_mt)
	end

	-- session_entry copies only the fields the contract names, so a provider
	-- that grows a field does not change the document's schema.
	local function session_entry(view)
		local windows = {}
		for window_index, window in ipairs(view.windows or {}) do
			local layers = {}
			for layer_index, layer in ipairs(window.layers or {}) do
				local refs = {}
				for block_index, block in ipairs(layer.blocks or {}) do
					refs[block_index] = {
						block_id = block.block_id or state.null,
						flavor = block.flavor or state.null,
						label = block.label or state.null,
						owner = block.owner or state.null,
						creator_name = block.creator_name or state.null,
						host_id = block.host_id or state.null,
					}
				end
				layers[layer_index] = { blocks = as_array(refs) }
			end
			windows[window_index] = {
				window_id = window.window_id or state.null,
				label = window.label or state.null,
				focused_block_id = window.focused_block_id or state.null,
				layers = as_array(layers),
			}
		end
		return {
			label = view.label or state.null,
			revision = view.revision,
			read_at = timestamp(),
			active_window_id = view.active_window_id or state.null,
			clients = state.null,
			windows = as_array(windows),
		}
	end

	local known_blocks = {}

	local function read_session()
		local view, err = rex.call("session.view", { session_id = config.session })
		if view == nil or type(view) ~= "table" then
			rex.log("warn", "listener: session.view failed: " .. tostring(err))
			return false
		end
		document.sessions[config.session] = session_entry(view)
		known_blocks = {}
		for _, window in ipairs(view.windows or {}) do
			for _, layer in ipairs(window.layers or {}) do
				for _, block in ipairs(layer.blocks or {}) do
					if block.block_id ~= nil then
						known_blocks[block.block_id] = true
					end
				end
			end
		end
		return true
	end

	-- project_clients copies the session.list_clients reply down to the two
	-- fields the contract stores: the raw client_id and Rex's raw kind, so the
	-- provider's app/peer/cli/unknown classification is unchanged. A nil reply,
	-- a reply with no clients array, or a non-object element is a failed read,
	-- never an empty list.
	local function project_clients(reply)
		if type(reply) ~= "table" or type(reply.clients) ~= "table" then
			return nil
		end
		local clients = {}
		for index, client in ipairs(reply.clients) do
			if type(client) ~= "table" then
				return nil
			end
			local info = client.info
			clients[index] = {
				client_id = client.client_id or state.null,
				kind = (type(info) == "table" and info.kind) or "",
			}
		end
		return as_array(clients)
	end

	-- project_program_status projects the block.method program_status reply down
	-- to exactly {id, state, kind, updated_at}. It does not reduce: the provider
	-- reduces the published records. An omitted or empty updated_at is JSON
	-- null, the value the live decoder already reads as the zero time. A nil
	-- reply or a reply with no records array is a failed read.
	local function project_program_status(reply)
		if type(reply) ~= "table" or type(reply.records) ~= "table" then
			return nil
		end
		local records = {}
		for index, record in ipairs(reply.records) do
			if type(record) ~= "table" then
				return nil
			end
			local updated_at = record.updated_at
			if type(updated_at) ~= "string" or updated_at == "" then
				updated_at = state.null
			end
			records[index] = {
				id = record.id or "",
				state = record.state or "",
				kind = record.kind or "",
				updated_at = updated_at,
			}
		end
		return {
			read_at = timestamp(),
			records = as_array(records),
		}
	end

	-- read_clients refreshes the one session's clients. A failed read publishes
	-- null: it must never publish [] in place of a failure, because [] is a
	-- definite "no clients" and would tell the provider nobody is watching.
	local function read_clients()
		local reply, err = rex.call("session.list_clients", { session_id = config.session })
		local clients = project_clients(reply)
		local entry = document.sessions[config.session]
		if clients == nil then
			rex.log("warn", "listener: session.list_clients failed: " .. tostring(err))
			if entry ~= nil then
				entry.clients = state.null
			end
			return false
		end
		if entry ~= nil then
			entry.clients = clients
		end
		return true
	end

	-- read_program_status re-reads one block's program status. A failed read
	-- leaves the field null and never publishes records: [], which is a
	-- successful empty read. A block with no entry has nothing to update.
	local function read_program_status(block_id)
		local block = document.blocks[block_id]
		if block == nil then
			return false
		end
		local reply, err = rex.block.call("com.superlogical.terminal", "program_status", { block_id = block_id })
		local entry = project_program_status(reply)
		if entry == nil then
			rex.log("warn", "listener: block program_status " .. block_id .. " failed: " .. tostring(err))
			block.program_status = state.null
			return false
		end
		block.program_status = entry
		return true
	end

	-- same_program_status compares a published program_status value field by
	-- field, so a re-read that changed nothing does not force a publish.
	local function same_program_status(a, b)
		if a == b then
			return true
		end
		if type(a) ~= "table" or type(b) ~= "table" then
			return false
		end
		if a == state.null or b == state.null then
			return a == b
		end
		if a.read_at ~= b.read_at then
			return false
		end
		local left, right = a.records, b.records
		if #left ~= #right then
			return false
		end
		for index = 1, #left do
			local x, y = left[index], right[index]
			if x.id ~= y.id or x.state ~= y.state or x.kind ~= y.kind then
				return false
			end
			local ua, ub = x.updated_at, y.updated_at
			if (ua == state.null) ~= (ub == state.null) then
				return false
			end
			if ua ~= state.null and ua ~= ub then
				return false
			end
		end
		return true
	end

	local function home_string(value)
		if type(value) ~= "string" or value:match("^%s*$") ~= nil then
			return ""
		end
		return value
	end

	-- process_entry keeps the projected snapshot under `process`, so a
	-- restarted listener keeps the child, foreground, ancestors and last exit
	-- without a second read. The creator is the terminal host the block was
	-- opened from.
	--
	-- R11 (docs/listener-state.md): `block.method process` is not published as
	-- it returns. Rex's process object also carries user_id, user,
	-- invoked_path, cwd and script, and the Go reader rejects an unknown key
	-- (DisallowUnknownFields). project_process copies exactly the four fields
	-- the contract stores, for child, foreground and every ancestor.
	local process_fields = { "pid", "name", "argv0", "path" }
	local process_defaults = { pid = 0, name = "", argv0 = "", path = "" }

	local function project_process(value)
		if type(value) ~= "table" then
			return state.null
		end
		local out = {}
		for _, key in ipairs(process_fields) do
			local item = value[key]
			if item == nil then
				item = process_defaults[key]
			end
			out[key] = item
		end
		return out
	end

	local function process_entry(process)
		if process == nil or type(process) ~= "table" then
			return state.null
		end
		local ancestors = {}
		for index, ancestor in ipairs(process.ancestors or {}) do
			ancestors[index] = project_process(ancestor)
		end
		return {
			child = project_process(process.child),
			foreground = project_process(process.foreground),
			ancestors = as_array(ancestors),
			last_exit = process.last_exit or state.null,
			home = home_string(process.home),
		}
	end

	-- block_gone reports whether a block.method process error is the server's
	-- definitive not_found for the block. The host returns an error message
	-- string; a session_not_found or any unrecognized message is transient, and
	-- a transient failure must never drop a block entry (docs/listener.md).
	local function block_gone(err)
		if type(err) ~= "string" then
			return false
		end
		if err:find("session_not_found", 1, true) then
			return false
		end
		return err == "not_found" or err:find("code=not_found", 1, true) ~= nil
	end

	local function read_block(block_id)
		local process, err = rex.block.call("com.superlogical.terminal", "process", { block_id = block_id })
		if process == nil then
			if block_gone(err) then
				-- The pane is definitively gone: drop the entry so this batch
				-- publishes the removal. The session view stays the structure
				-- authority; this is only the early signal.
				document.blocks[block_id] = nil
				return true
			end
			rex.log("warn", "listener: block process " .. block_id .. " failed: " .. tostring(err))
			return false
		end
		local previous = document.blocks[block_id]
		local program_status = state.null
		if previous ~= nil and previous.program_status ~= nil then
			program_status = previous.program_status
		end
		document.blocks[block_id] = {
			read_at = timestamp(),
			process = process_entry(process),
			program_status = program_status,
		}
		return true
	end

	local function seed()
		if not read_session() then
			return false
		end
		read_clients()
		for block_id in pairs(known_blocks) do
			read_block(block_id)
			read_program_status(block_id)
		end
		return true
	end

	-- Handlers only mark a target dirty. The 50 ms timer then re-reads each
	-- dirty target once, whatever the number of events in the window.
	local dirty_session = false
	local dirty_blocks = {}
	local dirty_status = {}
	local pending = nil
	local schedule, drain

	local function mark_session(event)
		if type(event) == "table" and event.session_id ~= nil and event.session_id ~= config.session then
			return
		end
		dirty_session = true
		schedule()
	end

	-- mark_program_status only marks one block's program status dirty; the drain
	-- re-reads that block once, or publishes records: [] for a removal without a
	-- Rex call. An event for a block the session view does not hold is ignored.
	local function mark_program_status(removed)
		return function(event)
			if type(event) ~= "table" or event.block_id == nil or not known_blocks[event.block_id] then
				return
			end
			if removed then
				dirty_status[event.block_id] = "removed"
			elseif dirty_status[event.block_id] == nil then
				dirty_status[event.block_id] = "changed"
			end
			schedule()
		end
	end

	local function mark_blocks(event)
		if type(event) == "table" and event.block_id ~= nil then
			dirty_blocks[event.block_id] = true
		else
			for block_id in pairs(known_blocks) do
				dirty_blocks[block_id] = true
			end
		end
		schedule()
	end

	schedule = function()
		if pending ~= nil then
			return
		end
		pending = rex.after(0.05, drain)
	end

	drain = function()
		pending = nil
		local changed = false
		if dirty_session then
			dirty_session = false
			if read_session() then
				read_clients()
				changed = true
				for block_id in pairs(document.blocks) do
					if not known_blocks[block_id] then
						document.blocks[block_id] = nil
					end
				end
			end
		end
		local dirty = {}
		for block_id in pairs(dirty_blocks) do
			dirty[#dirty + 1] = block_id
		end
		dirty_blocks = {}
		table.sort(dirty)
		for _, block_id in ipairs(dirty) do
			if known_blocks[block_id] and read_block(block_id) then
				changed = true
			end
		end
		local status_dirty = {}
		for block_id, action in pairs(dirty_status) do
			status_dirty[#status_dirty + 1] = { id = block_id, removed = action == "removed" }
		end
		dirty_status = {}
		table.sort(status_dirty, function(left, right) return left.id < right.id end)
		for _, target in ipairs(status_dirty) do
			if known_blocks[target.id] and document.blocks[target.id] ~= nil then
				local before = document.blocks[target.id].program_status
				if target.removed then
					document.blocks[target.id].program_status = {
						read_at = timestamp(),
						records = as_array({}),
					}
				else
					read_program_status(target.id)
				end
				if not same_program_status(before, document.blocks[target.id].program_status) then
					changed = true
				end
			end
		end
		if changed then
			publish()
		end
	end

	rex.on("session_view_changed", mark_session)
	rex.on("terminal.process_changed", mark_blocks)
	rex.on("terminal.child_exited", mark_blocks)
	rex.on("terminal.program_status_changed", mark_program_status(false))
	rex.on("terminal.program_status_removed", mark_program_status(true))

	-- Heartbeat: the provider touches the file; the listener exits when it stops
	-- being touched. A missing or unreadable file is stale by contract
	-- (`docs/listener.md`, "How it ends"), so the run ends instead of
	-- watching forever. The body names the provider's build id; a different id
	-- is a listener this build must not keep publishing for, and an empty or
	-- unrecognizable body is no claim.
	local heartbeat_body_warned = false
	local function heartbeat_mtime()
		local result = rex.exec({ "stat", "-c", "%Y", config.heartbeat })
		if result == nil or result.code ~= 0 then
			result = rex.exec({ "stat", "-f", "%m", config.heartbeat })
		end
		if result == nil or result.code ~= 0 then
			return nil
		end
		return tonumber((result.stdout or ""):match("^%s*(%-?%d+)"))
	end

	-- heartbeat_body reads the provider's one-line build id, capped so a bogus
	-- file cannot block or grow the read. Only a regular file is read: opening a
	-- FIFO or a device could block the synchronous tick, and the provider only
	-- ever writes a regular file here, so any other entry is no claim. The id
	-- shape is the one the provider writes, `<version>+<revision>`
	-- (provider/internal/provider/listenerbuildid.go), so a bare token such as
	-- "garbage" is not an identity claim.
	local function heartbeat_body()
		local regular = rex.exec({ "test", "-f", config.heartbeat })
		if regular == nil or regular.code ~= 0 then
			return nil
		end
		local file = io.open(config.heartbeat, "rb")
		if file == nil then
			return nil
		end
		local body = file:read(512)
		file:close()
		if type(body) ~= "string" then
			return nil
		end
		local first = body:match("^[^\r\n]*") or ""
		local token = first:match("^%s*(.-)%s*$")
		if token == nil or token == "" or token:match("^%S+%+%S+$") == nil then
			return nil
		end
		return token
	end

	local seeded = seed()
	if seeded then
		publish()
	end

	rex.every(config.tick_ms / 1000, function()
		local mtime = heartbeat_mtime()
		if mtime == nil then
			rex.log("warn", "listener: the provider heartbeat is missing or unreadable; exiting")
			rex.stop(0)
			return
		end
		if os.time() - mtime > config.stale_after then
			rex.log("warn", "listener: the provider heartbeat is stale; exiting")
			rex.stop(0)
			return
		else
			local body = heartbeat_body()
			if body ~= nil and body ~= config.build_id then
				if not heartbeat_body_warned then
					heartbeat_body_warned = true
					rex.log("warn", "listener: the provider heartbeat names build " .. body .. "; exiting")
				end
				rex.stop(0)
				return
			end
		end
		if not seeded then
			seeded = seed()
		else
			-- Clients are the one secondary fact polled per tick: one read, and
			-- the tick's existing republish carries a change. Program status is
			-- seed plus events, never a per-tick poll.
			read_clients()
		end
		-- A failed seed retries on the next tick; an empty document is never
		-- published, because it would claim a city with no sessions.
		if seeded then
			publish()
		end
	end)
end

-- `rex do` runs this file as a chunk; `require` passes a module name. Only the
-- former starts the listener, so a test can load it and drive M.run directly.
--
-- `rex do` encodes the chunk's return value as JSON, so the chunk must return
-- nothing on the `rex do` path: returning the module would encode its functions
-- (`cannot encode Lua function as JSON`) and kill the listener right after its
-- first publish. `require` still gets M, because its call passes the module
-- name and skips the run.
if ... == nil then
	M.run(M.config_from_env())
	return
end

return M
