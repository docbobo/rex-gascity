-- Gas City UI: the Resume rig action.
--
-- Picking a suspended non-headquarters rig asks the city's reconciler to start
-- its agents. The HQ rig is the city itself: it has no agents to reconcile, so
-- it is never resumed or suspended.

local rig = require("gascity.model.rig")

local M = {
	id = "resume_rig",
	title = "Resume rig",
	subtitle = "Let the reconciler start the rig's agents.",
	icon = "plus",
	empty = "No suspended rigs",
}

-- targets offers the suspended rigs, in report order, except headquarters.
---@param city GascityCityView
---@return GascityItem[]
function M.targets(city)
	return rig.rig_targets(city.rigs, function(r)
		return rig.rig_state(r) == "suspended" and not r.hq
	end)
end

-- run asks gc to resume the picked rig in the city.
---@param env GascityEnv
---@param item GascityItem
---@return string?, string?
function M.run(env, item)
	---@cast item GascityRigItem
	return env.gc({ city = env.city.root, "rig", "resume", item.rig.name })
end

return M
