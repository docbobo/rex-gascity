-- Gas City UI for Rex.
--
-- The Control Center is the Gas City extension's single entry point: it reads
-- the city the session runs in, renders its menu from the op registry, and
-- dispatches the picked item. The work lives in modules under `gascity/`,
-- imported downward only; this file registers the one action and hands its run
-- to `gascity.control_center`.

-- The modules are found from this file's own directory: the shim loads the
-- plugin with `loadfile` and never adds `rex/lua` to the search path, and a
-- driver that `require`s the plugin already has it. Loading each module from
-- its literal path makes both loaders work without the shim knowing the module
-- layout.
local source = (debug.getinfo(1, "S") or {}).source or ""
if source:sub(1, 1) == "@" then
	source = source:sub(2)
end
local here = source:match("^(.*)/gascity%.lua$")

-- Resolve `gascity.*` from this file's own directory with a loader that never
-- inserts `here` into `package.path`: Lua splits that string at `;`, so a cache
-- directory such as `/tmp/rex;cache` would make the search entry miss and the
-- shim would register its failed-to-load fallback. The loader maps a module
-- name to its literal path and `require` still caches the result under
-- `package.loaded`, so the modules' own `require`s find each other.
local function from_plugin_dir(name)
	if name:sub(1, 8) ~= "gascity." then
		return nil
	end
	local path = here .. "/" .. name:gsub("%.", "/") .. ".lua"
	local chunk = loadfile(path)
	if chunk == nil then
		return "\n\tno module '" .. name .. "' at '" .. path .. "'"
	end
	return chunk
end

if here ~= nil then
	table.insert(package.loaders or package.searchers, 1, from_plugin_dir)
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
