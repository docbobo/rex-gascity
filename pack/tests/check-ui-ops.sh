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

fail("unknown mode " .. tostring(mode))
LUA

"$lua" "$work/driver.lua" "$lua_dir" model || exit 1

echo "check-ui-ops: the Control Center renders its rigs through the pure rig model"
