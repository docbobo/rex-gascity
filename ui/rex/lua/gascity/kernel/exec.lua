-- Gas City UI executor: the plugin's only port to Rex.
--
-- The action's Lua runs on the Rex server that loaded the plugin, which is not
-- always the machine the session lives on: a session owned by another host (a
-- `rex hosts` entry) runs its blocks there, and `rex.exec` here would ask the
-- wrong machine. Rex routes `rex.server(label)` calls to the owning server, so
-- a command runs in a hidden block of the session and its answer is read from
-- what the block printed.
--
-- The port is three functions, each returning `nil, err` on failure:
--
--   session_server(ctx)      the Rex server that owns the session
--   probe(ctx, script)       run a script in a hidden block, read its answer
--   run_marked(ctx, script)  the same, with a nonzero exit as an error
--
-- The wire format (markers, base64, quoting) lives in `gascity.wire`; this
-- module owns routing, polling and closing the block.

local wire = require("gascity.wire")
local read_answer = wire.read_answer

local PROBE_FLAVOR = "com.superlogical.terminal.shell"
local BLOCK_METHOD = "block.method"
local POLL_TURNS = 50 -- a turn is 50 ms, so two and a half seconds at most
local POLL_NAP = "0.05"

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

return {
	session_server = session_server,
	probe = probe,
	run_marked = run_marked,
}
