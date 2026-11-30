-- Gas City UI: the Commands action.
--
-- Picking a discovered `gc rex` command runs it in a floating pane in the city
-- root, in the foreground of its own pane. The pane script names the city
-- before the command's words; `env.command_script` is the wire builder that
-- quotes both.
--
-- It has no `empty` text: with no discovered command it offers nothing, so the
-- menu leaves the action out rather than showing a placeholder.

local M = {
	id = "run_command",
	title = "Commands",
	subtitle = "Run a Gas City command in a floating pane.",
	icon = "terminal",
}

-- targets offers the discovered commands in discovery order.
---@param city GascityCityView
---@return GascityItem[]
function M.targets(city)
	---@type GascityItem[]
	local items = {}
	for _, command in ipairs(city.commands or {}) do
		items[#items + 1] = {
			kind = "command",
			id = command.id,
			title = command.title,
			subtitle = command.description,
			icon = command.icon,
			command = command,
		}
	end
	return items
end

-- run opens a floating pane in the city root and runs the picked command there.
---@param env GascityEnv
---@param item GascityItem
---@return string?
function M.run(env, item)
	---@cast item GascityCommandItem
	return env.open_float({
		script = env.command_script(env.city.root, item.command.words),
		cwd = env.city.root,
	})
end

return M
