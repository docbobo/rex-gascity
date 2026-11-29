-- Gas City UI for Rex.
--
-- The Control Center is the Gas City extension's single entry point. It opens a
-- menu of Gas City actions and runs the one that is picked. Today it holds one
-- placeholder entry.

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

-- The Control Center entries, in the order the menu shows them.
--
-- Each entry has a stable id and a title, and does its work in `run`. The menu
-- calls `run` directly rather than through rex.invoke, because a prompt does not
-- work in an action that rex.invoke runs.
--- One Control Center entry.
---@class GascityMenuEntry
---@field id string
---@field title string
---@field subtitle? string
---@field icon? string
---@field run fun(ctx: RexContext): any

---@type GascityMenuEntry[]
local entries = {
	{
		id = "hello_world",
		title = "Hello World",
		run = function()
			rex.log("info", "gascity: Hello World")
			return { output = "Hello World" }
		end,
	},
}

rex.action({
	name = "gascity_control_center",
	title = "Gas City: Control Center",
	description = "Open the Gas City Control Center.",
	category = "Gas City",
	keywords = "gascity control center menu",
	run = function(ctx)
		local items = {}
		for _, entry in ipairs(entries) do
			items[#items + 1] = {
				id = entry.id,
				title = entry.title,
				subtitle = entry.subtitle,
				icon = entry.icon,
			}
		end

		local picked, why = prompt("pick", {
			title = "Gas City",
			placeholder = "Filter commands",
			confirm = "Run",
			items = items,
		})
		if picked == nil then
			if why ~= "cancelled" and why ~= "unsupported" then
				rex.log("warn", "gascity_control_center: " .. tostring(why or "no answer"))
			end
			return nil
		end

		for _, entry in ipairs(entries) do
			if entry.id == picked then
				return entry.run(ctx)
			end
		end
		return nil
	end,
})
