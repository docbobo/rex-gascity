-- Gas City UI: the Control Center's read → render → dispatch loop.
--
-- `run` is the one place the read layer's three results become a
-- `GascityCityView`, and the one place `env` is built: the ops reach gc, a tab,
-- a float and the pane-script builder only through it. The menu itself is pure
-- (`gascity.model.menu`); dispatch is the action's own op, so the only handler
-- an action can reach is its own `run`.

local wire = require("gascity.wire")
local gcmod = require("gascity.kernel.gc")
local surface = require("gascity.kernel.surface")
local city = require("gascity.read.city")
local rigs = require("gascity.read.rigs")
local commands = require("gascity.read.commands")
local menu = require("gascity.model.menu")
local registry = require("gascity.ops.registry")

local gc = gcmod.gc

-- run reads the city around the session, renders the menu, and dispatches the
-- picked item. Escape on the menu returns nil; a placeholder pick, or Escape in
-- a rig picker, returns to the menu. A failed read of the rigs is an error and
-- ends the action; a failed command discovery only warns, and the Commands
-- action is then absent.
---@param ctx RexContext
---@return any, string?
local function run(ctx)
	local city_root, city_err = city.read_city_root(ctx)
	if city_root == nil and city_err ~= nil then
		rex.log("warn", "gascity_control_center: " .. tostring(city_err))
	end

	-- A session that does not run in a city has nothing to act on.
	if city_root == nil then
		surface.choose({
			{
				id = "no_city",
				title = "No city detected",
				subtitle = "Open the Control Center from a session that runs in a city.",
			},
		}, "", "Gas City")
		return nil
	end

	local report, report_err = rigs.read_rigs(ctx, city_root)
	if report == nil then
		-- Returned, so the action's caller reports it once as `gascity: <err>`;
		-- a second log here would report the same failure twice.
		return nil, "read rigs: " .. tostring(report_err)
	end

	local commands_list, commands_err = commands.read_commands(ctx, city_root)
	if commands_list == nil then
		rex.log("warn", "gascity_control_center: " .. tostring(commands_err))
	end

	---@type GascityCityView
	local view = {
		name = tostring(report.city_name or city_root),
		root = city_root,
		rigs = report.rigs or {},
		commands = commands_list or {},
	}

	---@type GascityEnv
	local env = {
		city = view,
		gc = function(args)
			return gc(ctx, args)
		end,
		open_tab = function(spec)
			return surface.open_tab(ctx, spec)
		end,
		open_float = function(spec)
			return surface.open_float(ctx, spec)
		end,
		command_script = wire.gc_city_pane_script,
	}

	local view_menu = menu.control_center(view, registry)
	while true do
		local action = surface.choose(view_menu.actions, "", view_menu.title)
		if action == nil then
			return nil
		end
		local item = surface.choose(action.items, "Filter", action.title)
		if item ~= nil and item.kind ~= "placeholder" then
			local output, err = action.op.run(env, item)
			if err ~= nil then
				rex.log("error", "gascity: " .. tostring(err))
			end
			return output
		end
	end
end

return {
	run = run,
}
