-- Gas City UI for Rex: the entry file Rex loads.
--
-- The extension body lives in rex/lua/gascity.lua beside this file. This file
-- only finds that module, loads it once, and calls its setup. A load that
-- fails registers a one-item fallback instead of raising into the user's
-- config, so a broken plugin leaves the rest of the config intact.

-- Resolve this file's directory from the chunk name Rex gives it.
local source = debug.getinfo(1, "S").source or ""
if source:sub(1, 1) == "@" then
	source = source:sub(2)
end
local root = source:match("^(.*)/init%.lua$")
if root == nil and source == "init.lua" then
	root = "."
end

local loaded = false
if root ~= nil then
	-- Load the exact sibling file. A `;` in root would split a package.path
	-- entry, and `require` would then silently miss the plugin.
	loaded = pcall(function()
		local chunk = assert(loadfile(root .. "/rex/lua/gascity.lua"))
		local plugin = chunk()
		if type(plugin) ~= "table" or type(plugin.setup) ~= "function" then
			error("gascity: the module is not a plugin")
		end
		plugin.setup({})
	end)
end

-- The fallback is a working action, not a silent no-op: it says the UI failed
-- to load. It is guarded on rex.ui.pick, since an older server has no prompt
-- API and the action then does nothing rather than raising.
if not loaded then
	rex.action({
		name = "gascity_control_center",
		title = "Gas City: Control Center",
		description = "Open the Gas City Control Center.",
		category = "Gas City",
		keywords = "gascity control center menu",
		run = function()
			local ui = rex.ui
			if type(ui) ~= "table" or type(ui.pick) ~= "function" then
				rex.log("error", "gascity_control_center: this server has no rex.ui.pick")
				return nil
			end
			ui.pick({
				title = "Gas City",
				placeholder = "",
				confirm = "Open",
				items = {
					{
						id = "load_failed",
						title = "Gas City UI failed to load",
					},
				},
			})
			return nil
		end,
	})
end

return
