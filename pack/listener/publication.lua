-- Gas City listener: document projection and publication policy.
--
-- This module owns the v2 listener state document policy (docs/listener-state.md) that used to sit
-- inside pack/listener/listener.lua: session, client, program-status and
-- process projection, dirty-set draining, change detection, seeding and the
-- atomic state.json write. It is plain Lua 5.1 with no host API calls: the
-- clock, every read and the warn sink arrive through M.new's options, and the
-- publish goes through standard io and os.rename. The host adapter in
-- listener.lua keeps event/timer registration, heartbeat checks and the raw
-- host reads.
--
-- The codec in state.lua is reused unchanged. JSON null is state.null and a
-- JSON array carries state.array_mt, so the nullable and empty distinctions
-- of the v2 contract stay in one place.

local M = {}

local function module_dir()
	local source = (debug.getinfo(1, "S").source or ""):gsub("^@", "")
	local root = source:match("^(.*)/[^/]+$")
	if root ~= nil and root ~= "" then
		return root
	end
	return "."
end

package.path = module_dir() .. "/?.lua;" .. package.path
local state = require("state")

local function as_array(list)
	local out = {}
	for index = 1, #list do
		out[index] = list[index]
	end
	return setmetatable(out, state.array_mt)
end

-- session_entry copies only the fields the contract names, so a provider
-- that grows a field does not change the document's schema.
function M.session_entry(view, read_at)
	local windows = {}
	for window_index, window in ipairs(view.windows or {}) do
		local layers = {}
		for layer_index, layer in ipairs(window.layers or {}) do
			local refs = {}
			for block_index, block in ipairs(layer.blocks or {}) do
				refs[block_index] = {
					block_id = block.block_id or state.null,
					flavor = block.flavor or state.null,
					label = block.label or "",
					owner = block.owner or "",
					creator_name = block.creator_name or "",
					host_id = block.host_id or "",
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
		read_at = read_at,
		active_window_id = view.active_window_id or state.null,
		clients = state.null,
		windows = as_array(windows),
	}
end

-- project_clients copies the session.list_clients reply down to the two
-- fields the contract stores: the raw client_id and the host's raw kind, so
-- the provider's app/peer/cli/unknown classification is unchanged. A nil
-- reply, a reply with no clients array, or a non-object element is a failed
-- read, never an empty list.
function M.project_clients(reply)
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
function M.project_program_status(reply, read_at)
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
		read_at = read_at,
		records = as_array(records),
	}
end

-- same_program_status compares a published program_status value field by
-- field, so a re-read that changed nothing does not force a publish.
function M.same_program_status(a, b)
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

function M.home_string(value)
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
-- it returns. The process object also carries user_id, user, invoked_path,
-- cwd and script, and the Go reader rejects an unknown key
-- (DisallowUnknownFields). project_process copies exactly the four fields
-- the contract stores, for child, foreground and every ancestor.
local process_fields = { "pid", "name", "argv0", "path" }
local process_defaults = { pid = 0, name = "", argv0 = "", path = "" }

function M.project_process(value)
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

function M.process_entry(process)
	if process == nil or type(process) ~= "table" then
		return state.null
	end
	local ancestors = {}
	for index, ancestor in ipairs(process.ancestors or {}) do
		ancestors[index] = M.project_process(ancestor)
	end
	return {
		child = M.project_process(process.child),
		foreground = M.project_process(process.foreground),
		ancestors = as_array(ancestors),
		last_exit = process.last_exit or state.null,
		home = M.home_string(process.home),
	}
end

-- block_gone reports whether a block.method process error is the server's
-- definitive not_found for the block. The host returns an error message
-- string; a session_not_found or any unrecognized message is transient, and
-- a transient failure must never drop a block entry (docs/listener.md).
function M.block_gone(err)
	if type(err) ~= "string" then
		return false
	end
	if err:find("session_not_found", 1, true) then
		return false
	end
	return err == "not_found" or err:find("code=not_found", 1, true) ~= nil
end


-- M.new(opts) returns the publication object: it owns the document table,
-- known_blocks, the dirty sets and the seeded flag. Reads, the clock and the
-- warn sink are injected; the module performs the atomic state.json write and
-- rename itself, so the publication protocol has one owner.
function M.new(opts)
	local pub = {}
	local session_id = opts.session_id
	local directory = opts.directory
	local now = opts.now
	local host_read_session = opts.read_session
	local host_read_clients = opts.read_clients
	local host_read_process = opts.read_process
	local host_read_program_status = opts.read_program_status
	local warn = opts.warn

	local document = {
		schema = state.SCHEMA_V2,
		build_id = opts.build_id,
		published_at = now(),
		sessions = {},
		blocks = {},
	}
	local known_blocks = {}
	local dirty_session = false
	local dirty_blocks = {}
	local dirty_status = {}
	local seeded = false

	function pub:document()
		return document
	end

	function pub:publish()
		document.published_at = now()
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
			warn("listener: publish failed: " .. tostring(err))
			return false
		end
		return true
	end

	local function read_session()
		local view, err = host_read_session()
		if view == nil or type(view) ~= "table" then
			warn("listener: session.view failed: " .. tostring(err))
			return false
		end
		document.sessions[session_id] = M.session_entry(view, now())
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

	-- read_clients refreshes the one session's clients. A failed read publishes
	-- null: it must never publish [] in place of a failure, because [] is a
	-- definite "no clients" and would tell the provider nobody is watching.
	local function read_clients()
		local reply, err = host_read_clients()
		local clients = M.project_clients(reply)
		local entry = document.sessions[session_id]
		if clients == nil then
			warn("listener: session.list_clients failed: " .. tostring(err))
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
		local reply, err = host_read_program_status(block_id)
		local entry = M.project_program_status(reply, now())
		if entry == nil then
			warn("listener: block program_status " .. block_id .. " failed: " .. tostring(err))
			block.program_status = state.null
			return false
		end
		block.program_status = entry
		return true
	end

	local function read_block(block_id)
		local process, err = host_read_process(block_id)
		if process == nil then
			if M.block_gone(err) then
				-- The pane is definitively gone: drop the entry so this batch
				-- publishes the removal. The session view stays the structure
				-- authority; this is only the early signal.
				document.blocks[block_id] = nil
				return true
			end
			warn("listener: block process " .. block_id .. " failed: " .. tostring(err))
			return false
		end
		local previous = document.blocks[block_id]
		local program_status = state.null
		if previous ~= nil and previous.program_status ~= nil then
			program_status = previous.program_status
		end
		document.blocks[block_id] = {
			read_at = now(),
			process = M.process_entry(process),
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

	function pub:mark_session(event)
		if type(event) == "table" and event.session_id ~= nil and event.session_id ~= session_id then
			return false
		end
		dirty_session = true
		return true
	end

	-- mark_program_status only marks one block's program status dirty; the drain
	-- re-reads that block once. A removal is not proof of an empty status:
	-- events are hints with no ordering guarantee, so a change that follows a
	-- removal before the drain must still resolve against the host. An event for
	-- a block the session view does not hold is ignored.
	function pub:mark_program_status(event)
		if type(event) ~= "table" or event.block_id == nil or not known_blocks[event.block_id] then
			return false
		end
		dirty_status[event.block_id] = true
		return true
	end

	function pub:mark_blocks(event)
		if type(event) == "table" and event.block_id ~= nil then
			dirty_blocks[event.block_id] = true
		else
			for block_id in pairs(known_blocks) do
				dirty_blocks[block_id] = true
			end
		end
		return true
	end

	-- drain re-reads each dirty target once, whatever the number of events in
	-- the window, and publishes only when a re-read changed something.
	function pub:drain()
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
		for block_id in pairs(dirty_status) do
			status_dirty[#status_dirty + 1] = block_id
		end
		dirty_status = {}
		table.sort(status_dirty)
		for _, block_id in ipairs(status_dirty) do
			if known_blocks[block_id] and document.blocks[block_id] ~= nil then
				local before = document.blocks[block_id].program_status
				read_program_status(block_id)
				if not M.same_program_status(before, document.blocks[block_id].program_status) then
					changed = true
				end
			end
		end
		if changed then
			return pub:publish()
		end
		return false
	end

	-- tick is the initial seed/publish and each periodic tick. Before the seed
	-- succeeds it retries the seed and publishes nothing; once seeded it polls
	-- clients and republishes unconditionally for freshness/liveness.
	function pub:tick()
		if not seeded then
			seeded = seed()
		else
			-- Clients are the one secondary fact polled per tick: one read, and
			-- the tick's republish carries a change. Program status is seed plus
			-- events, never a per-tick poll.
			read_clients()
		end
		-- A failed seed retries on the next tick; an empty document is never
		-- published, because it would claim a city with no sessions.
		if seeded then
			return pub:publish()
		end
		return false
	end

	return pub
end

return M
