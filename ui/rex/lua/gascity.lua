-- Gas City UI for Rex.
--
-- The Control Center is the Gas City extension's single entry point: it reads
-- the city the session runs in, renders its menu from the op registry, and
-- dispatches the picked item. The work lives in modules under `gascity/`,
-- imported downward only; this file registers the one action and hands its run
-- to `gascity.control_center`.

-- The modules are found from this file's own directory: the shim loads the
-- plugin with `loadfile` and never adds `rex/lua` to the search path, and a
-- driver that `require`s the plugin already has it. Prepending the directory
-- makes both loaders work without the shim knowing the module layout.
local source = (debug.getinfo(1, "S") or {}).source or ""
if source:sub(1, 1) == "@" then
	source = source:sub(2)
end
local here = source:match("^(.*)/gascity%.lua$")
if here ~= nil then
	package.path = here .. "/?.lua;" .. package.path
end

local control_center = require("gascity.control_center")

-- setup registers the Control Center. The entry shim loads this module and
-- calls setup once; the action's run is the control center's read → render →
-- dispatch loop, which keeps the context Rex hands it.
---@param _ table? Amber plugin config, unused by this extension.
local function setup(_)
	rex.action({
		name = "gascity_control_center",
		title = "Gas City: Control Center",
		description = "Open the Gas City Control Center.",
		category = "Gas City",
		keywords = "gascity control center menu",
		run = control_center.run,
	})
end

return { setup = setup }
