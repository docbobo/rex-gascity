#!/bin/sh
# Guard for the Control Center's operation registry: the rig model the menu
# renders, the ops each action is, and the menu the registry builds.
#
# The extension's layers are a static text scan (pack/tests/check-ui-layers.sh);
# this check drives the modules themselves. It needs no Rex server: the model,
# the menu and every op read a plain table, and an op reaches Rex or a
# subprocess only through the `env` table this driver hands it. That is the
# seam ui/AGENTS.md names, not the picker or an action's loop.
#
# The Lua interpreter is not a runtime dependency of the pack: without one this
# check reports that it could not verify and exits 0. Where it exists (CI, a
# workstation), a missing op, a changed menu, or a wrong `gc` word fails here.
#
# Usage: sh pack/tests/check-ui-ops.sh
# Exits non-zero with a one-line reason on the first failed assertion.
set -eu

repo=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd)
lua_dir=$repo/ui/rex/lua

lua=
for candidate in lua lua5.1 lua5.4 luajit; do
	if command -v "$candidate" >/dev/null 2>&1; then
		lua=$candidate
		break
	fi
done
if [ -z "$lua" ]; then
	echo "check-ui-ops: no lua on PATH, so the op registry could not be verified"
	exit 0
fi

work=$(mktemp -d "${TMPDIR:-/tmp}/check-ui-ops.XXXXXX")
trap 'rm -rf "$work"' EXIT HUP INT TERM

cat >"$work/driver.lua" <<'LUA'
-- One driver, one mode per phase. `lua_dir` is the plugin's own module root,
-- the same `ui/rex/lua/?.lua` template .luarc.json names.
local lua_dir = assert(arg[1], "the module root was not passed")
local mode = assert(arg[2], "the mode was not passed")
package.path = lua_dir .. "/?.lua;" .. package.path

local function fail(message)
	io.stderr:write("check-ui-ops: " .. message .. "\n")
	os.exit(1)
end

local function eq(got, want, what)
	if got ~= want then
		fail(what .. ": got " .. tostring(got) .. ", want " .. tostring(want))
	end
end

-- exec_line is the command a pane script finally runs: its last `exec` line.
-- A test compares that whole line, not a prefix: a substring match would still
-- pass with an argument appended after the expected words.
local function exec_line(script)
	if type(script) ~= "string" then
		return nil
	end
	local found
	for line in script:gmatch("[^\n]+") do
		if line:sub(1, 5) == "exec " then
			found = line
		end
	end
	return found
end

-- The model phase: the rig model the menu renders.
if mode == "model" then
	local rig = require("gascity.model.rig")

	local hq = { name = "hq", path = "/c/hq", prefix = "hq", hq = true, suspended = false, running = true, beads = "" }
	local live = { name = "live", path = "/c/live", prefix = "live", hq = false, suspended = false, running = true, beads = "" }
	local sleepy = { name = "sleepy", path = "/c/sleepy", prefix = "sleepy", hq = false, suspended = true, running = false, beads = "" }

	eq(rig.rig_state(live), "running", "a rig that is not suspended is running")
	eq(rig.rig_state(sleepy), "suspended", "a suspended rig is suspended")
	-- State is `suspended` alone: `gc rig list` also reports `running`, a
	-- runtime probe, but the Control Center only acts on suspension.
	eq(rig.rig_state({ suspended = true, running = true }), "suspended", "state ignores running=true")
	eq(rig.rig_state({ suspended = false, running = false }), "running", "state ignores running=false")

	local hq_item = rig.rig_item(hq)
	eq(hq_item.kind, "rig", "a rig item is kind rig")
	eq(hq_item.id, "hq", "a rig item's id is its rig name")
	eq(hq_item.title, "hq", "a rig item's title is its rig name")
	eq(hq_item.subtitle, "/c/hq \194\183 running", "a rig item's subtitle is its path and state")
	eq(hq_item.icon, "star", "headquarters takes the star icon")
	eq(hq_item.rig, hq, "a rig item carries its rig")
	eq(rig.rig_item(live).icon, "terminal", "a live rig takes the terminal icon")
	eq(rig.rig_item(sleepy).icon, "clock", "a suspended rig takes the clock icon")
	eq(rig.rig_item(sleepy).subtitle, "/c/sleepy \194\183 suspended", "a suspended rig's subtitle")

	local all = rig.rig_targets({ hq, live, sleepy }, function()
		return true
	end)
	eq(#all, 3, "rig_targets keeps every rig a predicate accepts")
	eq(all[1].id, "hq", "rig_targets keeps report order 1")
	eq(all[2].id, "live", "rig_targets keeps report order 2")
	eq(all[3].id, "sleepy", "rig_targets keeps report order 3")

	local suspended = rig.rig_targets({ hq, live, sleepy }, function(r)
		return rig.rig_state(r) == "suspended" and not r.hq
	end)
	eq(#suspended, 1, "rig_targets filters by the predicate")
	eq(suspended[1].id, "sleepy", "rig_targets keeps the rig the predicate accepts")

	eq(#rig.rig_targets({}, function()
		return true
	end), 0, "no rigs, no targets")
	os.exit(0)
end

-- The fixtures: a city whose rigs cover headquarters, a live rig, and a
-- suspended rig, plus two discovered commands.
local function city_view()
	return {
		name = "Testville",
		root = "/c",
		rigs = {
			{ name = "hq", path = "/c/hq", prefix = "hq", hq = true, suspended = false, running = true, beads = "" },
			{ name = "live", path = "/c/live", prefix = "live", hq = false, suspended = false, running = true, beads = "" },
			{ name = "sleepy", path = "/c/sleepy", prefix = "sleepy", hq = false, suspended = true, running = false, beads = "" },
		},
		commands = {
			{ id = "cmd1", title = "List rigs", description = "gc rig list", icon = "terminal", words = { "rig", "list" } },
			{ id = "cmd2", title = "Status", description = "gc status", icon = "terminal", words = { "status" } },
		},
	}
end

local function ids(items)
	local out = {}
	for i, item in ipairs(items) do
		out[i] = item.id
	end
	return table.concat(out, ",")
end

local function registry_by_id()
	local registry = require("gascity.ops.registry")
	local by_id = {}
	for _, op in ipairs(registry) do
		by_id[op.id] = op
	end
	return registry, by_id
end

-- The op phase: every action is an op in the registry, with the rigs it offers
-- and the run it performs against the `env` the dispatch hands it.
if mode == "ops" then
	local wire = require("gascity.wire")
	local registry, op = registry_by_id()
	local city = city_view()

	eq(#registry, 4, "the registry holds four actions")
	eq(registry[1].id, "open_terminal", "registry order 1")
	eq(registry[2].id, "resume_rig", "registry order 2")
	eq(registry[3].id, "suspend_rig", "registry order 3")
	eq(registry[4].id, "run_command", "registry order 4")

	eq(ids(op.open_terminal.targets(city)), "hq,live,sleepy", "open terminal offers every rig in report order")
	eq(ids(op.resume_rig.targets(city)), "sleepy", "resume offers the suspended non-HQ rig")
	eq(ids(op.suspend_rig.targets(city)), "live", "suspend offers the running non-HQ rig")
	eq(ids(op.run_command.targets(city)), "cmd1,cmd2", "commands keep discovery order")

	eq(op.open_terminal.empty, "No rigs found", "open terminal placeholder text")
	eq(op.resume_rig.empty, "No suspended rigs", "resume placeholder text")
	eq(op.suspend_rig.empty, "No running rigs", "suspend placeholder text")
	eq(op.run_command.empty, nil, "run_command shows no placeholder")

	local calls = {}
	local env = {
		city = city,
		gc = function(args)
			calls[#calls + 1] = args
			return "ok"
		end,
		open_tab = function(spec)
			calls[#calls + 1] = { tab = spec }
			return "tab-1"
		end,
		open_float = function(spec)
			calls[#calls + 1] = { float = spec }
			return "float-1"
		end,
		command_script = wire.gc_city_pane_script,
	}

	eq(op.resume_rig.run(env, op.resume_rig.targets(city)[1]), "ok", "resume returns the gc result")
	local resume_args = calls[1]
	eq(resume_args.city, "/c", "resume names the city")
	eq(resume_args[1], "rig", "resume runs gc rig")
	eq(resume_args[2], "resume", "resume runs the resume verb")
	eq(resume_args[3], "sleepy", "resume names the picked rig")

	calls = {}
	eq(op.suspend_rig.run(env, op.suspend_rig.targets(city)[1]), "ok", "suspend returns the gc result")
	eq(calls[1].city, "/c", "suspend names the city")
	eq(calls[1][1], "rig", "suspend runs gc rig")
	eq(calls[1][2], "suspend", "suspend runs the suspend verb")
	eq(calls[1][3], "live", "suspend names the picked rig")

	calls = {}
	env.gc = function()
		fail("open_terminal ran gc")
	end
	local live_item = op.open_terminal.targets(city)[2]
	eq(op.open_terminal.run(env, live_item), "tab-1", "open terminal returns the tab id")
	eq(#calls, 1, "open terminal opens one tab")
	eq(calls[1].tab.cwd, "/c/live", "open terminal opens the rig's directory")

	-- Both a single-word and a multi-word command: the complete exec line is
	-- compared, so an appended argument fails and a dropped final word fails
	-- on the command that has more than one.
	local want_exec = {
		cmd1 = 'exec "$gc" \'--city\' \'/c\' \'rig\' \'list\'',
		cmd2 = 'exec "$gc" \'--city\' \'/c\' \'status\'',
	}
	local targets = op.run_command.targets(city)
	eq(#targets, 2, "run_command offers both discovered commands")
	for i = 1, #targets do
		local item = targets[i]
		calls = {}
		eq(op.run_command.run(env, item), "float-1", "run_command returns the float id for " .. item.id)
		eq(calls[1].float.cwd, "/c", "run_command keeps the city as the pane directory for " .. item.id)
		local script = calls[1].float.script
		if type(script) ~= "string" then
			fail("run_command did not build a pane script for " .. item.id)
		end
		eq(exec_line(script), want_exec[item.id], "run_command builds the complete exec line for " .. item.id)
	end

	-- A failure is the opener's `nil, err`; an opener returning nil with no
	-- error is a success, and the surface's own log stays the report.
	env.gc = function()
		return nil, "boom"
	end
	local value, err = op.resume_rig.run(env, op.resume_rig.targets(city)[1])
	eq(value, nil, "a failed gc returns no value")
	eq(err, "boom", "a failed gc propagates its error")
	env.open_tab = function()
		return nil
	end
	local ok, okerr = op.open_terminal.run(env, op.open_terminal.targets(city)[1])
	eq(ok, nil, "an opener returning nil returns nil")
	eq(okerr, nil, "an opener returning nil with no error is not a failure")
	os.exit(0)
end

-- The menu phase: the Control Center built from the city view and the registry.
-- This is the moved slice-0 characterization: the same fixture and assertions.
if mode == "menu" then
	local menu_model = require("gascity.model.menu")
	local registry = registry_by_id()
	local city = city_view()

	local menu = menu_model.control_center(city, registry)
	eq(menu.title, "Testville", "title uses the city name")
	eq(#menu.actions, 4, "four actions when commands were found")
	eq(menu.actions[1].id, "open_terminal", "entry order 1")
	eq(menu.actions[2].id, "resume_rig", "entry order 2")
	eq(menu.actions[3].id, "suspend_rig", "entry order 3")
	eq(menu.actions[4].id, "run_command", "entry order 4")
	eq(menu.actions[1].op, registry[1], "an action carries its registry op")
	eq(ids(menu.actions[1].items), "hq,live,sleepy", "open terminal offers every rig in report order")
	eq(ids(menu.actions[2].items), "sleepy", "resume offers the suspended non-HQ rig")
	eq(ids(menu.actions[3].items), "live", "suspend offers the running non-HQ rig")
	eq(ids(menu.actions[4].items), "cmd1,cmd2", "commands keep discovery order")

	for _, action in ipairs({ menu.actions[2], menu.actions[3] }) do
		for _, item in ipairs(action.items) do
			if item.id == "hq" then
				fail("HQ is offered for " .. action.id)
			end
		end
	end

	-- An entry that offers nothing keeps its placeholder instead of vanishing.
	local bare = menu_model.control_center({ root = "/the/root", rigs = { city.rigs[1] } }, registry)
	eq(bare.title, "/the/root", "title falls back to the root")
	eq(ids(bare.actions[2].items), "no_rigs", "an empty resume entry shows a placeholder")
	eq(bare.actions[2].items[1].title, "No suspended rigs", "resume placeholder text")
	eq(bare.actions[2].items[1].kind, "placeholder", "a placeholder is a placeholder")
	eq(ids(bare.actions[3].items), "no_rigs", "an empty suspend entry shows a placeholder")
	eq(bare.actions[3].items[1].title, "No running rigs", "suspend placeholder text")

	-- HQ is excluded by the HQ flag, not by its state: this HQ rig is suspended,
	-- so a Resume predicate that dropped `not rig.hq` would offer it while the
	-- suspension check still kept it out of Suspend.
	local hq_suspended = menu_model.control_center({
		root = "/c",
		rigs = {
			{ name = "hq", path = "/c/hq", prefix = "hq", hq = true, suspended = true, running = false, beads = "" },
			{ name = "sleepy", path = "/c/sleepy", prefix = "sleepy", hq = false, suspended = true, running = false, beads = "" },
		},
	}, registry)
	eq(ids(hq_suspended.actions[2].items), "sleepy", "resume excludes a suspended HQ rig")
	eq(ids(hq_suspended.actions[3].items), "no_rigs", "suspend excludes a suspended HQ rig")

	-- No Commands entry when discovery found none, and the same for an empty list.
	eq(#bare.actions, 3, "no commands, no Commands entry")
	local none = menu_model.control_center({ root = "/c", rigs = city.rigs, commands = {} }, registry)
	eq(#none.actions, 3, "an empty command list adds no Commands entry")
	os.exit(0)
end

fail("unknown mode " .. tostring(mode))
LUA

"$lua" "$work/driver.lua" "$lua_dir" model || exit 1
"$lua" "$work/driver.lua" "$lua_dir" ops || exit 1
"$lua" "$work/driver.lua" "$lua_dir" menu || exit 1

echo "check-ui-ops: the Control Center is a registry of ops behind the pure rig model"
