-- Gas City UI: the Open Terminal action.
--
-- Picking a rig opens a shell in its directory. It never runs gc, so the tab is
-- the whole effect.

local rig = require("gascity.model.rig")

local M = {
	id = "open_terminal",
	title = "Open Terminal",
	subtitle = "Open a shell in the rig's directory.",
	icon = "terminal",
	empty = "No rigs found",
}

-- targets offers every rig of the city in report order.
---@param city GascityCityView
---@return GascityItem[]
function M.targets(city)
	return rig.rig_targets(city.rigs, function()
		return true
	end)
end

-- run opens a tab in the picked rig's directory. An opener that returns nil
-- with no error is a success: the surface logs its own failure.
---@param env GascityEnv
---@param item GascityItem
---@return string?
function M.run(env, item)
	---@cast item GascityRigItem
	return env.open_tab({ cwd = item.rig.path })
end

return M
