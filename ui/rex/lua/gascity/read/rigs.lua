-- Gas City UI: the rig report parser and the query that feeds it.
--
-- `parse_rigs` turns `gc rig list --json` output into a `GascityRigs`, and
-- `read_rigs` runs that command on the session's machine. Both are exported so
-- the parser can be tested without a session and the query without the plugin.

local gcmod = require("gascity.kernel.gc")

local gc = gcmod.gc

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

-- read_rigs asks the session's machine for `gc rig list --json` in the city
-- at `city_root` and parses it.
---@param ctx RexContext
---@param city_root string
---@return GascityRigs? report, string? err
local function read_rigs(ctx, city_root)
	local output, err = gc(ctx, { city = city_root, "rig", "list", "--json" })
	if output == nil then
		return nil, err
	end
	return parse_rigs(output)
end

return {
	parse_rigs = parse_rigs,
	read_rigs = read_rigs,
}
