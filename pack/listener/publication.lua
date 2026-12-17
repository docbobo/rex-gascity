-- Gas City listener: document projection and publication policy.
--
-- This module owns the rex.listener.state.v2 document policy that used to sit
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

return M
