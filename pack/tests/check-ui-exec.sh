#!/bin/sh
# Guard for the executor contract. `gascity.kernel.gc` runs on the executor
# port (`gascity.kernel.exec`), so a check can drive it without a Rex server:
#
#   (a) a nonzero exit is `nil` plus an error, never the block's output;
#   (b) status 0 returns the output whole;
#   (c) the `gc` error names the positional words, and a `city` argument is
#       not among them.
#
# The status branch is the production one. The twin only answers the port, so
# a check that stopped at the twin would pass even if the real `run_marked`
# returned the output for a nonzero exit. The driver therefore unloads the
# twin and drives the production `gascity.kernel.exec` with a stub `rex`
# whose hidden block answers a real marked screen (status 3 and status 0).
#
# The twin is injected at the port's module name
# (`package.loaded["gascity.kernel.exec"]`), which is the seam ui/AGENTS.md
# names, for the `gc` error prefix and the argument order only. No Rex
# server, live UI or Lua test framework is needed.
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

local twin = dofile(repo .. "/pack/tests/ui-fake-exec.lua")
package.loaded["gascity.kernel.exec"] = twin
local gcmod = require("gascity.kernel.gc")

local function fail(message)
	io.stderr:write("check-ui-exec: " .. message .. "\n")
	os.exit(1)
end

local ctx = { session_id = "sess-1" }

-- (a) A nonzero exit is an error, never output.
twin.reset()
twin.answers = { { output = "boom", status = 3 } }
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

twin.reset()
twin.answers = { { output = "boom", status = 3 } }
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
local script = twin.scripts[1]
if type(script) ~= "string" then
	fail("gc did not hand the executor a script")
end
if not script:find("'--city' '/the/city' 'rig' 'list'", 1, true) then
	fail("the gc script does not pass --city before the positional words: " .. script)
end

-- (b) Status 0 returns the output whole, newlines and all.
local payload = '{"a":1}\n{"b":2}\n'
twin.reset()
twin.answers = { { output = payload, status = 0 } }
out, err = gcmod.gc(ctx, { "rig", "list" })
if out ~= payload then
	fail("gc did not return the output whole: " .. tostring(out))
end
if err ~= nil then
	fail("gc reported an error for a zero exit: " .. tostring(err))
end

-- The status branch belongs to the production executor, not the twin: a twin
-- that rejects status 3 itself would hide a `run_marked` that returned the
-- output for it. Drop the twin and the cached gc module, then answer the port
-- through a stub Rex whose hidden block prints a real marked screen.
package.loaded["gascity.kernel.exec"] = nil
package.loaded["gascity.kernel.gc"] = nil

local wire = require("gascity.wire")

-- marked_screen is the screen a probe block would print for `body`: the real
-- marked script, run through sh. The stub block prints its answer and exits
-- instead of waiting to be closed.
local function marked_screen(body)
	local marked = wire.marked_script(body):gsub("\nsleep 30$", "\n")
	local path = os.tmpname()
	local file = assert(io.open(path, "w"))
	file:write(marked)
	file:close()
	local pipe = assert(io.popen("sh " .. wire.sh_quote(path) .. " 2>/dev/null"))
	local screen = pipe:read("*a")
	pipe:close()
	os.remove(path)
	if screen == nil or not screen:find(wire.BEGIN_MARK, 1, true) then
		fail("the stub block printed no marked answer: " .. tostring(screen))
	end
	return screen
end

-- stub_rex answers the production port with `screen`, so `run_marked` reads it
-- as it would read a block's screen.
local function stub_rex(screen)
	local srv = {
		session = {
			new_block = function()
				return { block_id = "blk-1" }
			end,
		},
		call = function(method)
			if method == "block.method" then
				return { content = screen }
			end
			return nil
		end,
	}
	rex = {
		exec = function() end,
		log = function() end,
		server = function()
			return srv
		end,
	}
end

local prod = require("gascity.kernel.gc")
local pctx = { session_id = "sess-1", server = "stub" }

-- (a) The production run_marked turns status 3 into an error: no output, and
-- it names the exit it saw rather than failing on the screen read.
stub_rex(marked_screen({ "printf 'boom'", "exit 3" }))
out, err = prod.gc(pctx, { city = "/the/city", "rig", "list" })
if out ~= nil then
	fail("the production executor returned output for exit 3: " .. tostring(out))
end
if type(err) ~= "string" then
	fail("the production executor did not report exit 3")
end
if err:find("boom", 1, true) then
	fail("the production executor put the block's output into the error: " .. err)
end
if not err:find("exit code 3", 1, true) then
	fail("the production executor did not report the exit status: " .. err)
end

-- (b) Status 0 comes back whole, newlines and all, through the same path.
stub_rex(marked_screen({ "printf '{\"a\":1}\\n{\"b\":2}\\n'" }))
local whole, whole_err = prod.gc(pctx, { "rig", "list" })
if whole ~= payload then
	fail("the production executor did not return the output whole: " .. tostring(whole))
end
if whole_err ~= nil then
	fail("the production executor reported an error for exit 0: " .. tostring(whole_err))
end

os.exit(0)
LUA

"$lua" "$work/driver.lua" "$repo" || fail "the executor contract no longer holds"

echo "check-ui-exec: a nonzero exit is an error and the gc error names its words"
