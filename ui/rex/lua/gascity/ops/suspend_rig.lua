-- Gas City UI: the Suspend rig action.
--
-- Picking a running non-headquarters rig asks the city's reconciler to skip its
-- agents. The HQ rig is the city itself: it has no agents to reconcile, so it
-- is never resumed or suspended.

local rig = require("gascity.model.rig")

local M = {
	id = "suspend_rig",
	title = "Suspend rig",
	subtitle = "Have the reconciler skip the rig's agents.",
	icon = "clock",
	empty = "No running rigs",
}

-- targets offers the running rigs, in report order, except headquarters.
---@param city GascityCityView
---@return GascityItem[]
function M.targets(city)
	return rig.rig_targets(city.rigs, function(r)
		return rig.rig_state(r) == "running" and not r.hq
	end)
end

-- run asks gc to suspend the picked rig in the city.
---@param env GascityEnv
---@param item GascityItem
---@return string?, string?
function M.run(env, item)
	---@cast item GascityRigItem
	return env.gc({ city = env.city.root, "rig", "suspend", item.rig.name })
end

return M
