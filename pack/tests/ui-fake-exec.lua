-- In-memory executor twin for the UI checks.
--
-- `gascity.kernel.exec` is the UI's only port to Rex: `session_server`,
-- `probe` and `run_marked`. This file stands in for it, so a check can drive
-- `gascity.kernel.gc` with scripted answers and no Rex server, no session and
-- no I/O. Load it and assign it to
-- `package.loaded["gascity.kernel.exec"]` before requiring a module that
-- calls the port.

local M = {}

-- answers is the queue of `{ output = ..., status = ... }` the test hands
-- back, in order; scripts records every script the module passed to probe.
M.answers = {}
M.scripts = {}

function M.reset()
	M.answers = {}
	M.scripts = {}
end

-- session_server is the local stand-in: the twin runs nowhere, so it reports
-- the context's server label and nothing else.
function M.session_server(ctx)
	return { label = ctx and ctx.server or "twin" }
end

-- probe records `script` and returns the next scripted answer, as the real
-- probe would once the block had printed it.
function M.probe(_, script)
	M.scripts[#M.scripts + 1] = script
	local answer = table.remove(M.answers, 1)
	if answer == nil then
		return nil, "the twin has no scripted answer"
	end
	return { output = answer.output, status = answer.status }
end

-- run_marked keeps the real contract: a nonzero exit is an error, never
-- output.
function M.run_marked(ctx, script)
	local answer, err = M.probe(ctx, script)
	if answer == nil then
		return nil, tostring(err)
	end
	if answer.status ~= 0 then
		return nil, "exit code " .. tostring(answer.status)
	end
	return answer.output
end

return M
