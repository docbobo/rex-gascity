-- Gas City UI: the Control Center's menu as data.
--
-- The model is the menu's vocabulary: what one action is (`GascityOp`), what a
-- picker item may carry, and the rules that turn a list of ops over a city view
-- into the menu the picker shows. It is pure: it requires nothing, names no
-- `rex.`, and calls no op, so the menu rules are read without a picker or a
-- server.

---The city the Control Center runs in: the parsed rig report and the commands
---discovery found, as `control_center.run` assembles them.
---@class GascityCityView
---@field name string
---@field root string
---@field rigs GascityRig[]
---@field commands GascityCommand[]

---One picker item: the four fields `kernel/surface.choose` draws.
---@class GascityPickItem
---@field id string
---@field title string
---@field subtitle? string
---@field icon? string

---A discovered command as a picker item.
---@class GascityCommandItem: GascityPickItem
---@field kind "command"
---@field command GascityCommand

---The item an op shows when it offers nothing and has `empty` text.
---@class GascityPlaceholderItem: GascityPickItem
---@field kind "placeholder"

---A picker item an op can offer. A rig item carries its rig; a command item
---carries its command; a placeholder carries neither.
---@alias GascityItem GascityRigItem|GascityCommandItem|GascityPlaceholderItem

---The functions an op reaches everything outside the menu through: the one
---`env` `control_center.run` builds.
---@class GascityEnv
---@field city GascityCityView
---@field gc fun(args: GascityArgs): string?, string?
---@field open_tab fun(spec: GascityTabSpec): string?
---@field open_float fun(spec: GascityFloatSpec): string?
---@field command_script fun(city_root: string, words: string[]): string

---One Control Center action. An action is its op: dispatch is `op.run`, so the
---only handler reachable from an action is that action's own `run`. `empty` is
---the placeholder text, or absent for "show no action when there is nothing".
---@class GascityOp
---@field id string
---@field title string
---@field subtitle string
---@field icon string
---@field empty? string
---@field targets fun(city: GascityCityView): GascityItem[]
---@field run fun(env: GascityEnv, item: GascityItem): any?, string?

---A menu entry: its op and the items that op offers.
---@class GascityMenuAction
---@field id string
---@field title string
---@field subtitle string
---@field icon string
---@field items GascityItem[]
---@field op GascityOp

---@class GascityMenu
---@field title string
---@field actions GascityMenuAction[]

-- control_center builds the menu for `city` from `registry`: one action per op
-- in registry order, holding the items that op offers. An op that offers
-- nothing keeps its `empty` placeholder, or is left out when it has none. The
-- title is the city's name, or its root when the report named no city.
---@param city GascityCityView
---@param registry GascityOp[]
---@return GascityMenu
local function control_center(city, registry)
	---@type GascityMenuAction[]
	local actions = {}
	for _, op in ipairs(registry) do
		---@type GascityItem[]
		local items = op.targets(city)
		if #items == 0 and op.empty ~= nil then
			items = { { kind = "placeholder", id = "no_rigs", title = op.empty } }
		end
		if #items > 0 then
			actions[#actions + 1] = {
				id = op.id,
				title = op.title,
				subtitle = op.subtitle,
				icon = op.icon,
				items = items,
				op = op,
			}
		end
	end
	return { title = city.name or city.root, actions = actions }
end

return {
	control_center = control_center,
}
