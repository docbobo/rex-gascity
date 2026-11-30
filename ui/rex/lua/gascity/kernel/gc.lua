-- Gas City UI: run gc, or a POSIX sh body, on the session's machine.
--
-- The module's interface is two functions:
--
--   gc(ctx, args)          runs gc with `args` on the session's machine
--   on_session(ctx, lines) runs a POSIX sh body there
--
-- Both return the printed output, or nil and an error. A nonzero exit is an
-- error, never output. Quoting, finding gc, the markers, server routing,
-- polling and closing the block stay inside `gascity.wire` and
-- `gascity.kernel.exec`.

local wire = require("gascity.wire")
local exec = require("gascity.kernel.exec")
local marked_script = wire.marked_script
local sh_quote = wire.sh_quote
local gc_script = wire.gc_script
local run_marked = exec.run_marked

---Arguments for `gc`: the positional words, and the city root to run in.
---@class GascityArgs
---@field city? string
---@field [integer] string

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

return {
	on_session = on_session,
	gc = gc,
}
