#!/bin/sh
# Guard for the UI entry: both load paths register the Control Center once, and
# a plugin module that raises cannot break the user's Rex config.
#
# Rex loads one file, ui/init.lua. This check builds a scratch tree, stubs the
# `rex` table, and runs each path in a fresh Lua process:
#
#   dofile   the entry file the user's config loads (the shim)
#   driver   a minimal Amber-like driver: require("gascity").setup({})
#   fallback a module that raises makes the shim register the one-item
#            "Gas City UI failed to load" action and finish without an error
#   error    under the driver the same raise is still the caller's to catch
#
# Lua is not a runtime dependency of the pack: without an interpreter this
# check reports that it could not verify and exits 0. Where one exists (CI, a
# workstation), a missing module, a missing shim guard or a swallowed error
# fails here.
#
# Usage: sh pack/tests/check-ui-loader.sh
# Exits non-zero with a one-line reason on the first failed assertion.
set -eu

repo=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
entry=$repo/ui/init.lua
plugin=$repo/ui/rex/lua/gascity.lua

fail() {
	echo "check-ui-loader: $*" >&2
	exit 1
}

lua=
for candidate in lua lua5.1 lua5.4 luajit; do
	if command -v "$candidate" >/dev/null 2>&1; then
		lua=$candidate
		break
	fi
done
if [ -z "$lua" ]; then
	echo "check-ui-loader: no lua on PATH, so the loader could not be verified"
	exit 0
fi

[ -f "$entry" ] || fail "ui/init.lua does not exist"
[ -f "$plugin" ] || fail "ui/rex/lua/gascity.lua does not exist"

work=$(mktemp -d "${TMPDIR:-/tmp}/check-ui-loader.XXXXXX")
trap 'rm -rf "$work"' EXIT HUP INT TERM

# The healthy tree: the entry file and the plugin module, laid out as shipped.
mkdir -p "$work/ui/rex/lua"
cp "$entry" "$work/ui/init.lua"
# The whole module tree: the plugin requires gascity/wire.lua and
# gascity/kernel/*.lua, so a scratch tree with only the plugin cannot load.
cp -R "$repo/ui/rex/lua/." "$work/ui/rex/lua/"

# The semicolon tree: the same layout under a directory whose name contains
# `;`. Lua splits `package.path` at `;`, so a plugin that inserted its own
# directory there would miss its modules and the shim would register the
# failed-to-load fallback. The plugin must load its modules by literal path.
semi="$work/cache;dir"
mkdir -p "$semi/ui/rex/lua"
cp "$entry" "$semi/ui/init.lua"
cp -R "$repo/ui/rex/lua/." "$semi/ui/rex/lua/"

# The broken tree: the same entry, and a module that raises on load.
mkdir -p "$work/broken/rex/lua"
cp "$entry" "$work/broken/init.lua"
printf '%s\n' 'error("boom from the plugin")' >"$work/broken/rex/lua/gascity.lua"

cat >"$work/driver.lua" <<'LUA'
local mode = assert(arg[1])
local init = assert(arg[2])
local tree = assert(arg[3])

local registered = {}
rex = {
	action = function(spec)
		registered[#registered + 1] = spec
	end,
	log = function() end,
	ui = {
		pick = function()
			return nil
		end,
	},
}

local function fail(message)
	io.stderr:write("check-ui-loader: " .. message .. "\n")
	os.exit(1)
end

local function one_registration(what)
	if #registered ~= 1 then
		fail(what .. " registered " .. #registered .. " actions, want 1")
	end
	if registered[1].name ~= "gascity_control_center" then
		fail(what .. " registered " .. tostring(registered[1].name) .. ", want gascity_control_center")
	end
end

-- The action name is not proof: the shim's fallback registers the same name.
-- Where the run function is defined separates the plugin from the fallback:
-- the plugin's run lives in a module under `rex/lua/gascity/` (the Control
-- Center loop is `gascity/control_center.lua`, ADR-0036), the fallback's run
-- in the shim itself. The plugin tree, not one file, is what separates them.
local function run_source(what, want)
	local info = debug.getinfo(registered[1].run, "S")
	local src = (info and info.source) or ""
	if not src:find(want, 1, true) then
		fail(what .. " run is defined in " .. src .. ", want " .. want)
	end
end

if mode == "dofile" then
	dofile(init)
	one_registration("dofile(ui/init.lua)")
	run_source("dofile(ui/init.lua)", "rex/lua/gascity")
	os.exit(0)
end

if mode == "driver" then
	package.path = tree .. "/rex/lua/?.lua;" .. package.path
	local plugin = require("gascity")
	if type(plugin) ~= "table" or type(plugin.setup) ~= "function" then
		fail("the plugin module is not a table with a setup function")
	end
	plugin.setup({}, { session_id = "sess-1" })
	one_registration("the Amber-like driver")
	run_source("the Amber-like driver", "rex/lua/gascity")
	os.exit(0)
end

if mode == "fallback" then
	local ok, err = pcall(dofile, init)
	if not ok then
		fail("the shim let the module error reach the config: " .. tostring(err))
	end
	one_registration("the shim's fallback")
	if type(registered[1].run) ~= "function" then
		fail("the fallback action has no run function")
	end
	run_source("the shim's fallback", "init.lua")
	os.exit(0)
end

if mode == "error" then
	package.path = tree .. "/rex/lua/?.lua;" .. package.path
	local ok, err = pcall(function()
		require("gascity").setup({}, {})
	end)
	if ok then
		fail("the driver did not see the module error in its pcall")
	end
	if not tostring(err):find("boom from the plugin", 1, true) then
		fail("the driver's pcall got " .. tostring(err))
	end
	os.exit(0)
end

fail("unknown mode " .. tostring(mode))
LUA

"$lua" "$work/driver.lua" dofile "$work/ui/init.lua" "$work/ui" ||
	fail "dofile(ui/init.lua) did not register the Control Center once"

"$lua" "$work/driver.lua" driver "$work/ui/init.lua" "$work/ui" ||
	fail "the Amber-like driver did not register the Control Center once"

"$lua" "$work/driver.lua" dofile "$semi/ui/init.lua" "$semi/ui" ||
	fail "a cache directory containing ';' did not register the Control Center"

"$lua" "$work/driver.lua" fallback "$work/broken/init.lua" "$work/broken" ||
	fail "a raising module was not isolated into the failed-to-load fallback"

"$lua" "$work/driver.lua" error "$work/broken/init.lua" "$work/broken" ||
	fail "the driver did not see the module error inside its own pcall"

echo "check-ui-loader: the plugin and its fallback register from their own files, once"
