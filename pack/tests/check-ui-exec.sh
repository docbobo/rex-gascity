#!/bin/sh
# Guard for the executor contract. `gascity.kernel.gc` runs on the executor
# port (`gascity.kernel.exec`), so a check can drive it with the in-memory
# twin instead of a Rex server:
#
#   (a) a nonzero exit is `nil` plus an error, never the block's output;
#   (b) status 0 returns the output whole;
#   (c) the `gc` error names the positional words, and a `city` argument is
#       not among them.
#
# The twin is injected at the port's module name
# (`package.loaded["gascity.kernel.exec"]`), which is the seam ui/AGENTS.md
# names. No Rex server, live UI or Lua test framework is needed.
#
# The Lua interpreter is not a runtime dependency of the pack: without one this
# check reports that it could not verify and exits 0. Where it exists (CI, a
# workstation), a broken exit-status contract or error prefix fails here.
#
# Usage: sh pack/tests/check-ui-exec.sh
# Exits non-zero with a one-line reason on the first failed assertion.
set -eu

repo=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd)
port=$repo/ui/rex/lua/gascity/kernel/gc.lua
twin=$repo/pack/tests/ui-fake-exec.lua

fail() {
	echo "check-ui-exec: $*" >&2
	exit 1
}

[ -f "$port" ] || fail "ui/rex/lua/gascity/kernel/gc.lua does not exist; the executor contract has no module to hold it"
[ -f "$twin" ] || fail "pack/tests/ui-fake-exec.lua does not exist; the executor twin is the seam this check drives"

lua=
for candidate in lua lua5.1 lua5.4 luajit; do
	if command -v "$candidate" >/dev/null 2>&1; then
		lua=$candidate
		break
	fi
done
if [ -z "$lua" ]; then
	echo "check-ui-exec: no lua on PATH, so the executor contract could not be verified"
	exit 0
fi

work=$(mktemp -d "${TMPDIR:-/tmp}/check-ui-exec.XXXXXX")
trap 'rm -rf "$work"' EXIT HUP INT TERM

cat >"$work/driver.lua" <<'LUA'
local repo = assert(arg[1])
package.path = repo .. "/ui/rex/lua/?.lua;" .. package.path

local exec = dofile(repo .. "/pack/tests/ui-fake-exec.lua")
package.loaded["gascity.kernel.exec"] = exec
local gcmod = require("gascity.kernel.gc")

local function fail(message)
	io.stderr:write("check-ui-exec: " .. message .. "\n")
	os.exit(1)
end

local ctx = { session_id = "sess-1" }

-- (a) A nonzero exit is an error, never output.
exec.reset()
exec.answers = { { output = "boom", status = 3 } }
local out, err = gcmod.on_session(ctx, { "echo hi" })
if out ~= nil then
	fail("on_session returned output for a nonzero exit: " .. tostring(out))
end
if type(err) ~= "string" or err == "" then
	fail("on_session did not report a nonzero exit")
end
if err:find("boom", 1, true) then
	fail("on_session put the block's output into the error: " .. err)
end

exec.reset()
exec.answers = { { output = "boom", status = 3 } }
out, err = gcmod.gc(ctx, { city = "/the/city", "rig", "list" })
if out ~= nil then
	fail("gc returned output for a nonzero exit: " .. tostring(out))
end
if type(err) ~= "string" then
	fail("gc did not report a nonzero exit")
end
-- (c) The error names the positional words, and the city is not one of them.
if not err:find("gc rig list", 1, true) then
	fail("the gc error does not name the positional words: " .. err)
end
if err:find("/the/city", 1, true) then
	fail("the gc error names the city among the positional words: " .. err)
end

-- `--city` is quoted before the positional words, so the pane and the probe
-- target the same city the command was built for.
local script = exec.scripts[1]
if type(script) ~= "string" then
	fail("gc did not hand the executor a script")
end
if not script:find("'--city' '/the/city' 'rig' 'list'", 1, true) then
	fail("the gc script does not pass --city before the positional words: " .. script)
end

-- (b) Status 0 returns the output whole, newlines and all.
local payload = '{"a":1}\n{"b":2}\n'
exec.reset()
exec.answers = { { output = payload, status = 0 } }
out, err = gcmod.gc(ctx, { "rig", "list" })
if out ~= payload then
	fail("gc did not return the output whole: " .. tostring(out))
end
if err ~= nil then
	fail("gc reported an error for a zero exit: " .. tostring(err))
end

os.exit(0)
LUA

"$lua" "$work/driver.lua" "$repo" || fail "the executor contract no longer holds"

echo "check-ui-exec: a nonzero exit is an error and the gc error names its words"
