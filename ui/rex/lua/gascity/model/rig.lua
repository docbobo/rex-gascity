-- Gas City UI: a rig as the Control Center shows it.
--
-- The rig model is pure data work: `rig_state` reads one field, `rig_item`
-- renders one rig as a picker item, and `rig_targets` filters a rig report in
-- its report order. Nothing here requires a module or names `rex.`, so the
-- rules are read without a picker or a server.

---A rig, as a picker item: the fields the picker shows and the rig it names.
---@class GascityRigItem
---@field kind "rig"
---@field id string
---@field title string
---@field subtitle? string
---@field icon? string
---@field rig GascityRig

-- rig_state is a rig's display state, read from `suspended` alone. `gc rig list`
-- also reports `running` (a runtime probe of whether agents are up), but the
-- Control Center only acts on suspension, so it does not show that.
---@param rig GascityRig
---@return "running" | "suspended"
local function rig_state(rig)
	if rig.suspended then
		return "suspended"
	end
	return "running"
end

-- rig_item is a rig as a picker item: its path and state below the name, and
-- an icon for headquarters, a live rig, or a suspended one.
---@param rig GascityRig
---@return GascityRigItem
local function rig_item(rig)
	local icon = "terminal"
	if rig.hq then
		icon = "star"
	elseif rig_state(rig) == "suspended" then
		icon = "clock"
	end
	return {
		kind = "rig",
		id = rig.name,
		title = rig.name,
		subtitle = rig.path .. " \194\183 " .. rig_state(rig),
		icon = icon,
		rig = rig,
	}
end

-- rig_targets is the rigs of `rigs` in report order that `offers` accepts,
-- each one as a picker item. It takes the report list, not a city view, so the
-- predicate stays the caller's rule and the iteration stays here.
---@param rigs GascityRig[]
---@param offers fun(rig: GascityRig): boolean
---@return GascityRigItem[]
local function rig_targets(rigs, offers)
	local items = {}
	for _, rig in ipairs(rigs or {}) do
		if offers(rig) then
			items[#items + 1] = rig_item(rig)
		end
	end
	return items
end

return {
	rig_state = rig_state,
	rig_item = rig_item,
	rig_targets = rig_targets,
}
