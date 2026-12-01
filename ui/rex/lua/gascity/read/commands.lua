-- Gas City UI: the command discovery parser and the query that feeds it.
--
-- `parse_commands` turns `gc rex discovery` output into a `GascityCommand`
-- list, and `read_commands` runs that command on the session's machine. Both
-- are exported so the parser can be tested without a session and the query
-- without the plugin.

local gcmod = require("gascity.kernel.gc")

local gc = gcmod.gc

---A command the Control Center can run, from `gc rex discovery`.
---@class GascityCommand
---@field id string
---@field title string
---@field description string
---@field icon string
---@field words string[]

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

return {
	parse_commands = parse_commands,
	read_commands = read_commands,
}
