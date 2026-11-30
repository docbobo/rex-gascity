#!/bin/sh
# Guard for the read layer. `gascity.read.city`, `gascity.read.rigs` and
# `gascity.read.commands` each hold a parser beside the query that feeds it:
#
#   (a) each parser returns the shape the plugin has always returned. These
#       tests pin the move: they assert fields, not a "cleaned up" output.
#   (b) each query runs on the executor port (`gascity.kernel.exec`): a
#       canned success screen is parsed, and a nonzero exit is `nil` plus an
#       error string, never output.
#
# The parser tests require the read module directly, so they fail before the
# module exists. The query tests drive the same module on the in-memory twin in
# `pack/tests/ui-fake-exec.lua`, injected at the port's module name. No Rex
# server, live UI or Lua test framework is needed.
#
# The Lua interpreter is not a runtime dependency of the pack: without one this
# check reports that it could not verify and exits 0. Where it exists (CI, a
# workstation), a broken parser or a broken failure path fails here.
#
# Usage: sh pack/tests/check-ui-read.sh
# Exits non-zero with a one-line reason on the first failed assertion.
set -eu

repo=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd)
read_dir=$repo/ui/rex/lua/gascity/read
twin=$repo/pack/tests/ui-fake-exec.lua

fail() {
	echo "check-ui-read: $*" >&2
	exit 1
}

[ -d "$read_dir" ] || fail "ui/rex/lua/gascity/read/ does not exist; the read layer has no home"
[ -f "$twin" ] || fail "pack/tests/ui-fake-exec.lua does not exist; the executor twin is the seam this check drives"

lua=
for candidate in lua lua5.1 lua5.4 luajit; do
	if command -v "$candidate" >/dev/null 2>&1; then
		lua=$candidate
		break
	fi
done
if [ -z "$lua" ]; then
	echo "check-ui-read: no lua on PATH, so the read layer could not be verified"
	exit 0
fi

work=$(mktemp -d "${TMPDIR:-/tmp}/check-ui-read.XXXXXX")
trap 'rm -rf "$work"' EXIT HUP INT TERM

cat >"$work/driver.lua" <<'LUA'
local repo = assert(arg[1])
package.path = repo .. "/ui/rex/lua/?.lua;" .. package.path

local twin = dofile(repo .. "/pack/tests/ui-fake-exec.lua")
package.loaded["gascity.kernel.exec"] = twin

local function fail(message)
	io.stderr:write("check-ui-read: " .. message .. "\n")
	os.exit(1)
end

-- A small JSON decoder for the canned parser inputs. Rex supplies the real
-- `rex.json.decode` at runtime; the parsers only need it to turn a screen into
-- the tables they read.
local function decode(text)
	if type(text) ~= "string" then
		return nil, "not a string"
	end
	local i = 1
	local function bad(message)
		error("json: " .. message .. " at " .. i, 0)
	end
	local function skip()
		while true do
			local _, stop = text:find("^%s+", i)
			if stop == nil then
				return
			end
			i = stop + 1
		end
	end
	local value
	local function str()
		if text:sub(i, i) ~= '"' then
			bad("expected string")
		end
		i = i + 1
		local out = {}
		while true do
			local c = text:sub(i, i)
			if c == "" then
				bad("unterminated string")
			elseif c == '"' then
				i = i + 1
				return table.concat(out)
			elseif c == "\\" then
				local e = text:sub(i + 1, i + 1)
				if e == "u" then
					local n = tonumber(text:sub(i + 2, i + 5), 16)
					if n == nil then
						bad("bad unicode escape")
					end
					out[#out + 1] = string.char(n % 256) -- the inputs are ASCII
					i = i + 6
				else
					local map = {
						n = "\n",
						t = "\t",
						r = "\r",
						b = "\b",
						f = "\f",
						['"'] = '"',
						["\\"] = "\\",
						["/"] = "/",
					}
					out[#out + 1] = map[e] or e
					i = i + 2
				end
			else
				out[#out + 1] = c
				i = i + 1
			end
		end
	end
	value = function()
		skip()
		local c = text:sub(i, i)
		if c == "{" then
			i = i + 1
			local object = {}
			skip()
			if text:sub(i, i) == "}" then
				i = i + 1
				return object
			end
			while true do
				skip()
				local key = str()
				skip()
				if text:sub(i, i) ~= ":" then
					bad("expected colon")
				end
				i = i + 1
				object[key] = value()
				skip()
				local d = text:sub(i, i)
				if d == "," then
					i = i + 1
				elseif d == "}" then
					i = i + 1
					return object
				else
					bad("expected , or }")
				end
			end
		elseif c == "[" then
			i = i + 1
			local array = {}
			skip()
			if text:sub(i, i) == "]" then
				i = i + 1
				return array
			end
			while true do
				array[#array + 1] = value()
				skip()
				local d = text:sub(i, i)
				if d == "," then
					i = i + 1
				elseif d == "]" then
					i = i + 1
					return array
				else
					bad("expected , or ]")
				end
			end
		elseif c == '"' then
			return str()
		elseif text:sub(i, i + 3) == "true" then
			i = i + 4
			return true
		elseif text:sub(i, i + 4) == "false" then
			i = i + 5
			return false
		elseif text:sub(i, i + 3) == "null" then
			i = i + 4
			return nil
		end
		local number = text:match("^-?%d+%.?%d*[eE]?[+-]?%d*", i)
		if number == nil or number == "" then
			bad("unexpected character " .. c)
		end
		i = i + #number
		return tonumber(number)
	end
	local ok, result = pcall(value)
	if not ok then
		return nil, result
	end
	skip()
	if i <= #text then
		return nil, "trailing data"
	end
	return result
end

rex = {
	json = { decode = decode },
	log = function() end,
}

local city = require("gascity.read.city")
local rigs = require("gascity.read.rigs")
local commands = require("gascity.read.commands")

local function eq(got, want, what)
	if got ~= want then
		fail(what .. ": got " .. tostring(got) .. ", want " .. tostring(want))
	end
end

local binding_json =
	'{"gc_name":"mayor","rex_session_id":"sess-1","rex_session_label":"/city","work_dir":"/city"}'
local rigs_line = '{"ok":true,"city_name":"City","city_path":"/city","rigs":['
	.. '{"name":"alpha","path":"/city/alpha","prefix":"al","hq":true,'
	.. '"suspended":false,"running":true,"beads":3}],'
	.. '"summary":{"total":1,"suspended":0,"running":1}}'
local commands_line = '{"ok":true,"commands":['
	.. '{"id":"rigs","title":"Rigs","description":"List rigs","icon":"star",'
	.. '"words":["gc","rig","list"]},'
	.. '{"id":"bare","title":"Bare","description":"No icon","words":[1]}]}'

-- (a) The parsers keep their output shape; the move did not "fix" anything.
local binding = city.parse_binding(binding_json)
if type(binding) ~= "table" then
	fail("parse_binding did not return a table: " .. tostring(binding))
end
eq(binding.work_dir, "/city", "parse_binding work_dir")
eq(binding.rex_session_label, "/city", "parse_binding rex_session_label")
eq(city.parse_binding(""), nil, "parse_binding of an empty screen")
eq(city.parse_binding(" \n\t"), nil, "parse_binding of a whitespace screen")

local report, report_err = rigs.parse_rigs(rigs_line)
if report == nil then
	fail("parse_rigs did not return a report: " .. tostring(report_err))
end
eq(report.city_name, "City", "parse_rigs city_name")
local rig = report.rigs and report.rigs[1]
if type(rig) ~= "table" then
	fail("parse_rigs did not return the rig")
end
eq(rig.name, "alpha", "parse_rigs rig name")
eq(rig.path, "/city/alpha", "parse_rigs rig path")
eq(rig.prefix, "al", "parse_rigs rig prefix")
eq(rig.hq, true, "parse_rigs rig hq")
eq(rig.suspended, false, "parse_rigs rig suspended")
eq(rig.running, true, "parse_rigs rig running")
eq(rig.beads, "3", "parse_rigs rig beads")

local bad_report, bad_err = rigs.parse_rigs('{"ok":false,"error":{"code":"E_RIGS","message":"no city"}}')
eq(bad_report, nil, "parse_rigs failure report")
eq(bad_err, "E_RIGS: no city", "parse_rigs failure error")

local list, list_err = commands.parse_commands(commands_line)
if list == nil then
	fail("parse_commands did not return a list: " .. tostring(list_err))
end
eq(#list, 2, "parse_commands command count")
eq(list[1].id, "rigs", "parse_commands id")
eq(list[1].title, "Rigs", "parse_commands title")
eq(list[1].description, "List rigs", "parse_commands description")
eq(list[1].icon, "star", "parse_commands icon")
eq(list[1].words[1], "gc", "parse_commands words")
eq(list[2].icon, "terminal", "parse_commands default icon")
eq(list[2].words[1], "1", "parse_commands word coercion")

local bad_list, bad_list_err =
	commands.parse_commands('{"ok":false,"error":{"code":"E_CMD","message":"bad words"}}')
eq(bad_list, nil, "parse_commands failure list")
eq(bad_list_err, "E_CMD: bad words", "parse_commands failure error")

-- (b) The queries run on the executor twin: a canned success is parsed, a
-- nonzero exit is nil plus an error string (never output).
local ctx = { session_id = "sess-1" }

twin.reset()
twin.answers = { { output = binding_json, status = 0 } }
local city_root, city_err = city.read_city_root(ctx)
eq(city_root, "/city", "read_city_root success")
eq(city_err, nil, "read_city_root success error")

twin.reset()
twin.answers = { { output = "ignored", status = 1 } }
city_root, city_err = city.read_city_root(ctx)
eq(city_root, nil, "read_city_root failure output")
if type(city_err) ~= "string" or city_err == "" then
	fail("read_city_root did not report a failure")
end

twin.reset()
twin.answers = { { output = rigs_line, status = 0 } }
report, report_err = rigs.read_rigs(ctx, "/city")
if report == nil then
	fail("read_rigs did not return a report: " .. tostring(report_err))
end
eq(report.rigs[1].name, "alpha", "read_rigs success")

twin.reset()
twin.answers = { { output = "ignored", status = 1 } }
report, report_err = rigs.read_rigs(ctx, "/city")
eq(report, nil, "read_rigs failure output")
if type(report_err) ~= "string" or report_err == "" then
	fail("read_rigs did not report a failure")
end

twin.reset()
twin.answers = { { output = commands_line, status = 0 } }
list, list_err = commands.read_commands(ctx, "/city")
if list == nil then
	fail("read_commands did not return a list: " .. tostring(list_err))
end
eq(#list, 2, "read_commands success")

twin.reset()
twin.answers = { { output = "ignored", status = 1 } }
list, list_err = commands.read_commands(ctx, "/city")
eq(list, nil, "read_commands failure output")
if type(list_err) ~= "string" or list_err == "" then
	fail("read_commands did not report a failure")
end

os.exit(0)
LUA

"$lua" "$work/driver.lua" "$repo" || fail "the read layer no longer holds"

echo "check-ui-read: each parser sits beside its query and a failure is never output"
