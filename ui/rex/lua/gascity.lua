-- Gas City UI for Rex.
--
-- The Control Center is the Gas City extension's single entry point. It lists
-- the rigs of the city the session runs in, titled by the city name. Picking
-- an entry opens a shell in the rig's directory.

--#region Running gc on the session's machine

-- The plugin's Rex-facing work lives in modules under `gascity/`, imported
-- downward only: `wire` is pure string work, `kernel.exec` owns the probe
-- block and its routing, and `kernel.gc` builds the commands that run there.
-- This file is the presentation, the one place that names all three.
--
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

local wire = require("gascity.wire")
local gcmod = require("gascity.kernel.gc")
local surface = require("gascity.kernel.surface")
local city = require("gascity.read.city")
local rigs = require("gascity.read.rigs")
local commands = require("gascity.read.commands")

-- The names the presentation calls: `kernel.gc` runs every command on the
-- executor, and opening a pane needs the session's server directly.
local sh_quote = wire.sh_quote
local gc_pane_script = wire.gc_pane_script
local gc = gcmod.gc

--#endregion

--#region Gas City session and rigs

---A sidecar record for one Rex pane, written by the gc provider. Only the
---fields the Control Center reads are named.
---@class GascityBinding
---@field gc_name string
---@field rex_session_id string
---@field rex_session_label string
---@field work_dir string

---A rig registered with a city, from `gc rig list --json`.
---@class GascityRig
---@field name string
---@field path string
---@field prefix string
---@field hq boolean
---@field suspended boolean
---@field running boolean
---@field beads string

---The `summary` object of `gc rig list --json`.
---@class GascityRigSummary
---@field total integer
---@field suspended integer
---@field running integer

---The parsed output of `gc rig list --json`.
---@class GascityRigs
---@field ok boolean
---@field city_name string
---@field city_path string
---@field rigs GascityRig[]
---@field summary GascityRigSummary

---A command the control center can run, from `gc rex discovery`.
---@class GascityCommand
---@field id string
---@field title string
---@field description string
---@field icon string
---@field words string[]

--#endregion

--#region Control Center model

-- The model is the Control Center's rules as data: which actions it offers,
-- which rigs each action offers, and what picking one does. It is built from
-- the parsed rig report alone and calls nothing, so the rules are read without
-- a picker or a server.

---What picking a rig does: open a shell there, or `gc rig <verb>` it.
---@alias GascityEffect "open_terminal" | "resume" | "suspend" | "run_command"

---One picker item. A rig item carries its rig; an item without one is the
---placeholder an action shows when it offers no rig.
---@class GascityMenuItem
---@field id string
---@field title string
---@field subtitle? string
---@field icon? string
---@field rig? GascityRig
---@field command? GascityCommand

---A Control Center action: its menu item, and the rigs it offers.
---@class GascityMenuAction: GascityMenuItem
---@field effect GascityEffect
---@field items GascityMenuItem[]

---@class GascityMenu
---@field title string
---@field actions GascityMenuAction[]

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
---@return GascityMenuItem
local function rig_item(rig)
	local icon = "terminal"
	if rig.hq then
		icon = "star"
	elseif rig_state(rig) == "suspended" then
		icon = "clock"
	end
	return {
		id = rig.name,
		title = rig.name,
		subtitle = rig.path .. " \194\183 " .. rig_state(rig),
		icon = icon,
		rig = rig,
	}
end

-- The Control Center's actions. `offers` picks the rigs an action lists;
-- `empty` is shown when it lists none. The HQ rig is the city itself: it has
-- no agents to reconcile, so it is never suspended or resumed.
---@type { id: string, title: string, subtitle: string, icon: string, effect: GascityEffect, empty: string, offers: fun(rig: GascityRig): boolean }[]
local ACTIONS = {
	{
		id = "open_terminal",
		title = "Open Terminal",
		subtitle = "Open a shell in the rig's directory.",
		icon = "terminal",
		effect = "open_terminal",
		empty = "No rigs found",
		offers = function()
			return true
		end,
	},
	{
		id = "resume_rig",
		title = "Resume rig",
		subtitle = "Let the reconciler start the rig's agents.",
		icon = "plus",
		effect = "resume",
		empty = "No suspended rigs",
		offers = function(rig)
			return rig_state(rig) == "suspended" and not rig.hq
		end,
	},
	{
		id = "suspend_rig",
		title = "Suspend rig",
		subtitle = "Have the reconciler skip the rig's agents.",
		icon = "clock",
		effect = "suspend",
		empty = "No running rigs",
		offers = function(rig)
			return rig_state(rig) == "running" and not rig.hq
		end,
	},
}

-- control_center builds the Control Center for the city at `city_root` from
-- its rig report and the commands discovery found: titled by the city name
-- (else the root), with each action's rigs already chosen and a Commands
-- action for the discovered commands.
---@param report GascityRigs
---@param city_root string
---@param commands GascityCommand[]?
---@return GascityMenu
local function control_center(report, city_root, commands)
	---@type GascityMenuAction[]
	local actions = {}
	for _, spec in ipairs(ACTIONS) do
		---@type GascityMenuItem[]
		local items = {}
		for _, rig in ipairs(report.rigs or {}) do
			if spec.offers(rig) then
				items[#items + 1] = rig_item(rig)
			end
		end
		if #items == 0 then
			items[1] = { id = "no_rigs", title = spec.empty }
		end
		actions[#actions + 1] = {
			id = spec.id,
			title = spec.title,
			subtitle = spec.subtitle,
			icon = spec.icon,
			effect = spec.effect,
			items = items,
		}
	end

	if commands ~= nil and #commands > 0 then
		---@type GascityMenuItem[]
		local items = {}
		for _, command in ipairs(commands) do
			items[#items + 1] = {
				id = command.id,
				title = command.title,
				subtitle = command.description,
				icon = command.icon,
				command = command,
			}
		end
		actions[#actions + 1] = {
			id = "run_command",
			title = "Commands",
			subtitle = "Run a Gas City command in a floating pane.",
			icon = "terminal",
			effect = "run_command",
			items = items,
		}
	end
	return { title = tostring(report.city_name or city_root), actions = actions }
end

--#endregion

--#region Control Center

-- perform carries out `effect` on `rig` in the city at `city_root`.
---@param ctx RexContext
---@param city_root string
---@param effect GascityEffect
---@param rig GascityRig
---@return any
local function perform(ctx, city_root, effect, rig)
	if effect == "open_terminal" then
		return surface.open_tab(ctx, { cwd = rig.path })
	end
	local output, err = gc(ctx, { city = city_root, "rig", effect, rig.name })
	if output == nil then
		rex.log("error", "gascity: " .. tostring(err))
	end
	return output
end

-- run_command runs a discovered `gc rex` command in a floating pane.
---@param ctx RexContext
---@param city_root string
---@param command GascityCommand
---@return any
local function run_command(ctx, city_root, command)
	-- Name the city explicitly, in the same order as gc(): an inherited city
	-- environment variable in the pane would otherwise target another city
	-- than the one the command was discovered for.
	local words = { sh_quote("--city"), sh_quote(city_root) }
	for _, word in ipairs(command.words or {}) do
		words[#words + 1] = sh_quote(word)
	end
	return surface.open_float(ctx, { script = gc_pane_script(words), cwd = city_root })
end

-- setup registers the Control Center. The entry shim loads this module and
-- calls setup once; the action's run keeps the context Rex hands it.
---@param _ table? Amber plugin config, unused by this extension.
local function setup(_)
	rex.action({
		name = "gascity_control_center",
		title = "Gas City: Control Center",
		description = "Open the Gas City Control Center.",
		category = "Gas City",
		keywords = "gascity control center menu",
		run = function(ctx)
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

			local report, err = rigs.read_rigs(ctx, city_root)
			if report == nil then
				rex.log("error", "gascity_control_center: " .. tostring(err))
				return nil
			end

			local commands_list, commands_err = commands.read_commands(ctx, city_root)
			if commands_list == nil then
				rex.log("warn", "gascity_control_center: " .. tostring(commands_err))
			end

			local menu = control_center(report, city_root, commands_list)
			-- Escape from a rig picker, or picking its placeholder, returns to the
			-- menu; Escape on the menu closes the action.
			while true do
				local action = surface.choose(menu.actions, "", menu.title)
				if action == nil then
					return nil
				end
				local item = surface.choose(action.items, "Filter", action.title)
				if item ~= nil then
					if item.command ~= nil then
						return run_command(ctx, city_root, item.command)
					elseif item.rig ~= nil then
						return perform(ctx, city_root, action.effect, item.rig)
					end
				end
			end
		end,
	})
end

--#endregion

return { setup = setup }
