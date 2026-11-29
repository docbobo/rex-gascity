-- Running a command on the machine that owns the session, without a pane.
--
-- Sometimes the action needs something from the pane's machine that its own Lua
-- cannot see: whether the pane is inside a city, which cities or rigs that
-- machine has, or the result of a command that should not show a pane at all.
-- A block runs there. This makes one that is never placed anywhere, runs a
-- shell command in it, reads what it printed and how it exited, and closes it
-- again.
--
-- An action cannot wait: Rex has no sleep or wait for one. It can run a command
-- that waits, so each turn of the loop below runs sleep through /bin/sh, then
-- reads the block.

local M = {}

local codec = require("gascity.codec")

local TERMINAL = "com.superlogical.terminal"
local NAP = "0.05"
local TURNS = 60 -- a turn is 50 ms, so three seconds at most
local PATIENCE = 400 -- and twenty seconds for something slow

-- The session to run in. An action run over `rex do -S` may carry no
-- session_id, even though the server has sessions. One session is unambiguous,
-- so use it; several need a choice, and the caller must name one with -s.
local function session_for(ctx)
	ctx = ctx or {}
	if ctx.session_id ~= nil and ctx.session_id ~= "" then
		return ctx.session_id
	end

	local listed, err = rex.call("session.list", {})
	if listed == nil then
		return nil, "no session to probe in: " .. tostring(err)
	end
	local sessions = type(listed) == "table" and listed.sessions or {}
	if type(sessions) ~= "table" then
		sessions = {}
	end
	if #sessions == 0 then
		return nil, "no session to probe in"
	end
	if #sessions == 1 then
		return sessions[1].session_id
	end

	local labels = {}
	for _, session in ipairs(sessions) do
		labels[#labels + 1] = session.label or session.session_id
	end
	return nil,
		"no session to probe in: choose one with -s (" .. table.concat(labels, ", ") .. ")"
end

-- Runs `script` in a hidden block of the session `ctx` names.
--
-- `opts.cwd` sets the directory it runs in, and `opts.patience` allows a longer
-- wait for a slow command. Returns `{ output = ..., status = ... }`, or nil and
-- a reason when there is no answer.
function M.run(ctx, script, opts)
	opts = opts or {}

	local session_id, reason = session_for(ctx)
	if session_id == nil then
		return nil, reason
	end

	-- A connection that named no session is not attached to one either, and
	-- session.new_block needs an attached stream. Attach to the session the
	-- list made unambiguous, then leave it as it was.
	local attached = ctx == nil or ctx.session_id == nil or ctx.session_id == ""
	if attached then
		local view, attach_err = rex.call("session.attach", { session_id = session_id })
		if view == nil then
			return nil, "cannot attach to session " .. session_id .. ": " .. tostring(attach_err)
		end
	end

	local block, err = rex.session.new_block({
		session_id = session_id,
		flavor = TERMINAL .. ".shell",
		label = "gascity-probe",
		options = {
			cwd = opts.cwd,
			shell = "none",
			command = { "/bin/sh", "-c", codec.wrap(script) },
		},
	})
	if block == nil then
		if attached then
			rex.call("session.detach", { session_id = session_id })
		end
		return nil, tostring(err)
	end

	local block_id = block.block_id
	local function close()
		rex.call("block.close", { session_id = session_id, block_id = block_id })
		if attached then
			rex.call("session.detach", { session_id = session_id })
		end
	end

	for _ = 1, opts.patience and PATIENCE or TURNS do
		-- /bin/sleep is not on every Unix: NixOS has sleep on PATH only.
		-- Run it through /bin/sh, which the probe already requires.
		local waited, wait_err = rex.exec({ "/bin/sh", "-c", "sleep " .. NAP })
		if waited == nil then
			close()
			return nil, "cannot wait between screen reads: " .. tostring(wait_err)
		end
		local screen = rex.block.call(TERMINAL, "format", { block_id = block_id, trim = true })
		local content = screen and (screen.content or screen.text)
		if content ~= nil then
			local answer, reason = codec.read(content)
			if reason ~= nil then
				close()
				return nil, reason
			end
			if answer ~= nil then
				close()
				return answer
			end
		end
	end

	close()
	return nil, "the machine did not answer in time"
end

return M
