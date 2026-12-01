#!/bin/sh
# Guard for the UI probe: the marked script a probe block runs, and the answer
# the reader pulls back out of its screen.
#
# ui/init.lua runs on the Rex server, so this drives its pure functions with a
# stub `rex` table instead of a server: `marked_script` encodes a payload (the
# shell half, run through real sh here) and `read_answer` decodes the screen it
# produced. It also runs `probe` against a stub server and checks that the
# screen read uses the documented `block.method` shape. That is the seam ui/AGENTS.md names, not the picker or an action.
#
# The Lua interpreter is not a runtime dependency of the pack: without one this
# check reports that it could not verify and exits 0. Where it exists (CI, a
# workstation), a removed encoder or decoder fails here.
#
# Usage: sh pack/tests/check-ui-probe.sh
# Exits non-zero with a one-line reason on the first failed assertion.
set -eu

repo=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
# The plugin module holds the presentation body; the entry file is a loader.
# The wire helpers are their own module (`gascity.wire`) and the pane-script
# builder moved there with them, so this driver requires modules only and never
# loads the plugin chunk: a presentation syntax error cannot break a script
# builder's test.
init=$repo/ui/rex/lua/gascity.lua
wire=$repo/ui/rex/lua/gascity/wire.lua

fail() {
	echo "check-ui-probe: $*" >&2
	exit 1
}

[ -f "$init" ] || fail "ui/rex/lua/gascity.lua does not exist"
[ -f "$wire" ] || fail "ui/rex/lua/gascity/wire.lua does not exist; the wire helpers are their own module"

lua=
for candidate in lua lua5.1 lua5.4 luajit; do
	if command -v "$candidate" >/dev/null 2>&1; then
		lua=$candidate
		break
	fi
done
if [ -z "$lua" ]; then
	echo "check-ui-probe: no lua on PATH, so the probe could not be verified"
	exit 0
fi

work=$(mktemp -d "${TMPDIR:-/tmp}/check-ui-probe.XXXXXX")
trap 'rm -rf "$work"' EXIT HUP INT TERM

cat >"$work/driver.lua" <<'LUA'
-- The payload two JSONL records apart, so a reader that joins lines fails.
local payload = '{"a":1}\n{"b":2}\n'
local body = { "printf '{\"a\":1}\\n{\"b\":2}\\n'" }

local init = assert(arg[1])
local mode = assert(arg[2])

-- The wire helpers are a module of their own. `ui/rex/lua/?.lua` is the
-- search template .luarc.json names, so it is the one this driver uses.
local lua_dir = assert(init:match("^(.*)/gascity%.lua$"))
package.path = lua_dir .. "/?.lua;" .. package.path
local wire = require("gascity.wire")

-- The probe reaches the host through `rex`; the `call` mode replaces
-- `rex.server` with its stub server.
rex = {
	log = function() end,
	exec = function() end,
	server = function() end,
}

local probe = require("gascity.kernel.exec").probe
local read_answer, marked_script = wire.read_answer, wire.marked_script

local function fail(message)
	io.stderr:write("check-ui-probe: " .. message .. "\n")
	os.exit(1)
end

if mode == "write" then
	local path = assert(arg[3])
	local out = assert(io.open(path, "w"))
	out:write(marked_script(body))
	out:close()
	os.exit(0)
end

-- The screen read goes through the documented block-method shape:
-- `block.method` with `method` and its input under `args`. A flattened call
-- (`com.superlogical.terminal.format` with `format`/`trim` at the top level)
-- does not reach the formatter's arguments.
if mode == "call" then
	local calls = {}
	local srv = {
		session = {
			new_block = function()
				return { block_id = "blk-1" }
			end,
		},
		call = function(method, args)
			calls[#calls + 1] = { method = method, args = args }
			if method == "block.method" then
				return { content = "" }
			end
			return nil
		end,
	}
	rex.server = function()
		return srv
	end
	probe({ session_id = "sess-1", server = "elsewhere" }, "echo hi")
	local format
	for _, call in ipairs(calls) do
		local args = call.args
		if call.method == "block.method" and args and args.method == "format" then
			format = call
		end
	end
	if format == nil then
		fail("probe did not call block.method with the format method")
	end
	if format.args.session_id ~= "sess-1" or format.args.block_id ~= "blk-1" then
		fail("the format call did not name the session and block")
	end
	if type(format.args.args) ~= "table" then
		fail("the format call did not put the method input under args")
	end
	if format.args.args.format ~= "text" or format.args.args.trim ~= true then
		fail("the format call did not ask for trimmed text")
	end
	os.exit(0)
end

-- The city's pane script names the city before the discovered words, so a pane
-- that inherits a GC city variable cannot target a different city than the one
-- the command was discovered for. `wire` owns the script text; the dispatch
-- that opens the float is the op registry's (pack/tests/check-ui-ops.sh).
if mode == "runcommand" then
	local script = wire.gc_city_pane_script("/the/city", { "rex", "pane" })
	if type(script) ~= "string" then
		fail("the city pane script is not a string")
	end
	-- The complete exec line is compared, not a prefix: an argument appended
	-- after the discovered words, or a dropped final word, must fail.
	local exec
	for line in script:gmatch("[^\n]+") do
		if line:sub(1, 5) == "exec " then
			exec = line
		end
	end
	if exec ~= 'exec "$gc" \'--city\' \'/the/city\' \'rex\' \'pane\'' then
		fail("the city pane script does not run the complete exec line: " .. tostring(exec))
	end
	os.exit(0)
end

if mode ~= "read" then
	fail("unknown mode " .. tostring(mode))
end

local screen = io.read("*a")
local answer = read_answer(screen)
if answer == nil then
	fail("read_answer found no answer in the marked screen")
end
if answer.status ~= 0 then
	fail("read_answer reported exit " .. tostring(answer.status) .. ", want 0")
end
if answer.output ~= payload then
	fail(
		"read_answer returned "
			.. string.format("%q", answer.output)
			.. ", want "
			.. string.format("%q", payload)
	)
end

-- A terminal wraps a long line: the same screen with line breaks inside the
-- base64 still decodes to the same bytes.
local begin_mark = "<<gascity-begin>>"
local wrapped = {}
for line in (screen .. "\n"):gmatch("([^\n]*)\n") do
	if #line > 8 and not line:find("<<gascity", 1, true) then
		local pieces = {}
		for i = 1, #line, 7 do
			pieces[#pieces + 1] = line:sub(i, i + 6)
		end
		wrapped[#wrapped + 1] = table.concat(pieces, "\r\n")
	else
		wrapped[#wrapped + 1] = line
	end
end
local rewrapped = read_answer(table.concat(wrapped, "\r\n"))
if rewrapped == nil or rewrapped.output ~= payload then
	fail("a wrapped screen did not decode back to the same bytes")
end

-- The end marker carries the body's status.
local status_screen = begin_mark .. "\n</gascity>\n<<gascity-end 3>>"
local status_answer = read_answer(status_screen)
if status_answer == nil or status_answer.status ~= 3 then
	fail("read_answer did not read the exit status from the end marker")
end

-- No end marker yet: the block is still running.
if read_answer(begin_mark .. "\n") ~= nil then
	fail("read_answer answered before the end marker")
end

LUA

"$lua" "$work/driver.lua" "$init" write "$work/probe.sh" ||
	fail "the driver could not write the probe script"

if command -v timeout >/dev/null 2>&1; then
	# The script waits to be closed, as a probe block does; the markers and the
	# answer are printed before the wait.
	timeout 5 sh "$work/probe.sh" >"$work/screen" 2>"$work/err" || true
	[ -s "$work/screen" ] || fail "the probe script printed nothing"
	grep -q '<<gascity-begin>>' "$work/screen" || fail "the probe script lost the begin marker"
	grep -q '<<gascity-end 0>>' "$work/screen" || fail "the probe script lost the end marker"
	"$lua" "$work/driver.lua" "$init" read <"$work/screen" ||
		fail "the written probe answer did not read back"
fi

"$lua" "$work/driver.lua" "$init" call ||
	fail "the probe read the screen without the documented block-method shape"

"$lua" "$work/driver.lua" "$init" runcommand ||
	fail "the city pane script does not pass the discovered city to gc"

# A missing command reports 127 through the end marker instead of exiting
# before it: the same script with a body that fails.
cat >"$work/fail.sh" <<'SH'
SH
"$lua" - "$init" "$work/fail.sh" <<'LUA' || fail "the failing body could not be written"
local init, path = arg[1], arg[2]
local lua_dir = assert(init:match("^(.*)/gascity%.lua$"))
package.path = lua_dir .. "/?.lua;" .. package.path
local marked_script = require("gascity.wire").marked_script
local out = assert(io.open(path, "w"))
out:write(marked_script({ "echo 'not here' >&2", "exit 127" }))
out:close()
LUA
if command -v timeout >/dev/null 2>&1; then
	timeout 5 sh "$work/fail.sh" >"$work/fail.out" 2>"$work/fail.err" || true
	grep -q '<<gascity-end 127>>' "$work/fail.out" ||
		fail "a body that exits 127 skipped the end marker"
fi

# A diagnostic on stderr must stay out of the marker stream. The body runs in a
# subshell whose stdout alone is encoded; a `grep` on an unreadable binding
# writes its diagnostic to stderr and still exits zero, so leaving stderr in the
# block's stream lets read_answer decode the diagnostic as part of the answer.
"$lua" - "$init" "$work/diag.sh" <<'LUA' || fail "the diagnostic body could not be written"
local init, path = arg[1], arg[2]
local lua_dir = assert(init:match("^(.*)/gascity%.lua$"))
package.path = lua_dir .. "/?.lua;" .. package.path
local marked_script = require("gascity.wire").marked_script
local out = assert(io.open(path, "w"))
out:write(marked_script({
	"echo 'grep: cannot read: Permission denied' >&2",
	"printf '{\"a\":1}\\n{\"b\":2}\\n'",
}))
out:close()
LUA
if command -v timeout >/dev/null 2>&1; then
	# A terminal gives a block one stream: merge stderr into stdout here so the
	# test sees what read_answer sees.
	timeout 5 sh "$work/diag.sh" >"$work/diag.out" 2>&1 || true
	if sed -n '/<<gascity-begin>>/,/<<gascity-end/p' "$work/diag.out" | grep -q 'Permission denied'; then
		fail "a stderr diagnostic reached the probe markers and would be decoded with the answer"
	fi
	"$lua" "$work/driver.lua" "$init" read <"$work/diag.out" ||
		fail "a stderr diagnostic corrupted the probe answer"
fi

echo "check-ui-probe: the probe encodes its answer and reads it back with its newlines"
