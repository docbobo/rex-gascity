-- Tests for the Gas City extension. Runs outside Rex, with a stub `rex`.
--
--   lua tests/run.lua      (from the repository root; Lua 5.1 or LuaJIT)

-- The repository root, worked out from the path this script was called with.
local dir = ((arg and arg[0]) or ""):match("^(.*)/[^/]+$")
local root = dir and dir:gsub("/?tests$", "") or "."
if root == "" then
	root = "."
end

package.path = root .. "/lua/?.lua;" .. root .. "/lua/?/init.lua;" .. package.path

local text = require("gascity.text")
local ansi = require("gascity.ansi")
local config = require("gascity.config")
local gc = require("gascity.gc")
local pane = require("gascity.pane")
local message = require("gascity.message")
local rigs = require("gascity.rigs")
local run = require("gascity.run")
local machine = require("gascity.machine")
local probe = require("gascity.probe")
local report = require("gascity.report")
local status = require("gascity.status")
local actions = require("gascity.actions")
local codec = require("gascity.codec")
local fragments = require("gascity.fragments")
local shell = require("gascity.shell")
local catalogue = require("gascity.catalogue")
local client = require("gascity.client")
local stopcity = require("gascity.stopcity")

local fixture = root .. "/tests/fixtures"

-- The closed icon set Rex accepts. A name outside it is dropped.
local REX_ICONS = {}
for _, name in ipairs({
	"document",
	"folder",
	"branch",
	"terminal",
	"code",
	"server",
	"database",
	"package",
	"globe",
	"link",
	"person",
	"tag",
	"clock",
	"star",
	"gear",
	"plus",
}) do
	REX_ICONS[name] = true
end

-- The stub that stands in for Rex -----------------------------------------

local stub = {
	execs = {},
	logs = {},
	actions = {},
	binds = {},
	layers = {},
	pane_cwd = nil,
	prompt = nil,
	answer = nil,
	why = nil,
	exec_error = nil,
	exec_respond = nil,
	layer_error = nil,
	format = nil,
	block_error = nil,
	split_error = nil,
	-- Tests that do not name a session see a server with one, like a probe
	-- against a host that has exactly one.
	session_list = { sessions = { { session_id = "session:default", label = "default" } } },
	session_list_error = nil,
	attached = {},
	detached = {},
	attach_error = nil,
	json_text = nil,
	json_value = nil,
	json_error = nil,
	blocks = {},
	splits = {},
	closed = {},
	picks = nil,
	pick_count = 0,
	picked = nil,
	pick_why = nil,
	pick_answers = nil,
}

function stub.reset()
	stub.execs = {}
	stub.logs = {}
	stub.actions = {}
	stub.binds = {}
	stub.layers = {}
	stub.pane_cwd = nil
	stub.prompt = nil
	stub.answer = nil
	stub.why = nil
	stub.exec_error = nil
	stub.exec_respond = nil
	stub.layer_error = nil
	stub.format = nil
	stub.blocks = {}
	stub.splits = {}
	stub.closed = {}
	stub.picks = nil
	stub.pick_count = 0
	stub.picked = nil
	stub.pick_why = nil
	stub.pick_answers = nil
	stub.block_error = nil
	stub.split_error = nil
	stub.session_list = { sessions = { { session_id = "session:default", label = "default" } } }
	stub.session_list_error = nil
	stub.attached = {}
	stub.detached = {}
	stub.attach_error = nil
	stub.json_text = nil
	stub.json_value = nil
	stub.json_error = nil
	rex.ui = stub.ui_saved
end

function stub.logged(level, needle)
	for _, entry in ipairs(stub.logs) do
		if entry[1] == level and tostring(entry[2]):find(needle, 1, true) then
			return true
		end
	end
	return false
end

-- The block in the only layer that was created.
function stub.block()
	local layer = stub.layers[1]
	return layer and layer.layout and layer.layout.block or nil
end

local BEGIN_MARK = "<<gascity-begin>>"
local END_MARK = "<<gascity-end"

-- A complete answer. `lines` are the fields a real script prints. A line
-- without `@@` is plain text, kept as it is. The `esc` function's line stands
-- in for the plumbing a real script prints first.
local function probe_answer(lines, status)
	local rows = {}
	for _, line in ipairs(lines) do
		rows[#rows + 1] = line
	end
	return "Last login: sometime\n"
		.. BEGIN_MARK
		.. "\n"
		.. "esc() { V=$1 awk 'function enc(v) { return v }'; }\n"
		.. table.concat(rows, "\n")
		.. "\n"
		.. END_MARK
		.. " "
		.. tostring(status or 0)
		.. ">>\nsome prompt"
end


rex = {
	exec = function(argv, opts)
		stub.execs[#stub.execs + 1] = { argv = argv, opts = opts }
		if argv[1] == "hostname" then
			return { code = 0, stdout = "test-machine\n", stderr = "", ok = true }
		end
		if stub.exec_error ~= nil then
			return nil, stub.exec_error
		end
		if stub.exec_respond ~= nil then
			return stub.exec_respond(argv, opts)
		end
		return { code = 0, stdout = "ok\n", stderr = "", ok = true }
	end,
	log = function(level, message)
		stub.logs[#stub.logs + 1] = { level, message }
	end,
	block = {
		call = function(_, method)
			if method == "format" then
				if type(stub.format) == "table" then
					return { content = table.remove(stub.format, 1) or stub.format[1] }
				end
				return { content = stub.format }
			end
			if method == "process" then
				if stub.pane_cwd == nil then
					return nil
				end
				return { foreground = { cwd = stub.pane_cwd } }
			end
			return nil
		end,
	},
	call = function(method, args)
		if method == "block.close" then
			stub.closed[#stub.closed + 1] = args.block_id
			return { closed = true }
		end
		if method == "session.list" then
			if stub.session_list_error ~= nil then
				return nil, stub.session_list_error
			end
			return stub.session_list or { sessions = {} }
		end
		if method == "session.attach" then
			if stub.attach_error ~= nil then
				return nil, stub.attach_error
			end
			stub.attached[#stub.attached + 1] = args.session_id
			return { client_id = "client:probe", session_id = args.session_id }
		end
		if method == "session.detach" then
			stub.detached[#stub.detached + 1] = args.session_id
			return { detached = true }
		end
		return nil, "unexpected call " .. tostring(method)
	end,
	session = {
		new_block = function(args)
			if stub.block_error ~= nil then
				return nil, stub.block_error
			end
			stub.blocks[#stub.blocks + 1] = args
			return { block_id = "block:probe" }
		end,
		new_split = function(args)
			if stub.split_error ~= nil then
				return nil, stub.split_error
			end
			if args.anchor_id == nil and args.window_id == nil then
				return nil, "session.new_split needs an anchor_id or a window_id"
			end
			stub.splits[#stub.splits + 1] = args
			return { window_id = "window:1", block_ids = { "block:probe" } }
		end,
		new_layer = function(args)
			if stub.layer_error ~= nil then
				return nil, stub.layer_error
			end
			stub.layers[#stub.layers + 1] = args
			return { layer_id = "layer:1" }
		end,
	},
	layout = {
		block = function(spec)
			return { block = spec }
		end,
	},
	action = function(definition)
		stub.actions[definition.name] = definition
	end,
	bind = function(key, name)
		stub.binds[key] = name
	end,
	json = {
		decode = function(source)
			stub.json_text = source
			return stub.json_value, stub.json_error
		end,
	},
	ui = {
		pick = function(opts)
			stub.picks = opts
			stub.pick_count = stub.pick_count + 1
			if stub.pick_answers ~= nil and stub.pick_answers[stub.pick_count] ~= nil then
				return stub.pick_answers[stub.pick_count]
			end
			if stub.picked == nil then
				return nil, stub.pick_why or "cancelled"
			end
			return stub.picked
		end,
		input = function(opts)
			stub.prompt = opts
			if stub.answer == nil then
				return nil, stub.why or "cancelled"
			end
			return stub.answer
		end,
	},
}

-- The prompt API is saved so a case can remove it and reset restores it.
stub.ui_saved = rex.ui

-- How many warnings a case logged.
local function warns()
	local count = 0
	for _, entry in ipairs(stub.logs) do
		if entry[1] == "warn" then
			count = count + 1
		end
	end
	return count
end

-- A tiny test runner -----------------------------------------------------

local failures = 0
local checks = 0

local function fail(message)
	failures = failures + 1
	print("  FAIL " .. message)
end

local function equal(got, want, what)
	checks = checks + 1
	if got ~= want then
		fail(string.format("%s: want %s, got %s", what, tostring(want), tostring(got)))
	end
end

local function truthy(got, what)
	checks = checks + 1
	if not got then
		fail(what .. ": want a value, got " .. tostring(got))
	end
end

local function falsy(got, what)
	checks = checks + 1
	if got then
		fail(what .. ": want nil or false, got " .. tostring(got))
	end
end

local function contains(haystack, needle, what)
	checks = checks + 1
	if type(haystack) ~= "string" or haystack:find(needle, 1, true) == nil then
		fail(string.format("%s: %q is not in:\n%s", what, needle, tostring(haystack)))
	end
end

local function same(got, want, what)
	checks = checks + 1
	local ok = got ~= nil
	if ok then
		for index, value in ipairs(want) do
			if got[index] ~= value then
				ok = false
			end
		end
		if #got ~= #want then
			ok = false
		end
	end
	if not ok then
		fail(
			string.format(
				"%s: want [%s], got [%s]",
				what,
				table.concat(want, " | "),
				table.concat(got or {}, " | ")
			)
		)
	end
end

local function test(name, fn)
	print(name)
	stub.reset()
	local places = gc.places
	fn()
	gc.places = places
end

-- Running shell ----------------------------------------------------------
--
-- A test that cares what a generated script does runs it, instead of reading
-- the text back. /bin/sh is already a hard requirement of the extension, so
-- the suite may use it too.

local function sh(command)
	local pipe = assert(io.popen(command))
	local out = pipe:read("*a")
	local closed = pipe:close()
	return out, closed
end

local function write_file(path, content)
	local file = assert(io.open(path, "w"))
	file:write(content)
	file:close()
end

local function remove(path)
	sh("rm -rf " .. text.quote(path))
end

-- A fresh directory, by its resolved path, so a printed $PWD matches it.
local function scratch()
	local dir = text.trim(sh('mktemp -d "${TMPDIR:-/tmp}/gascity-test.XXXXXX"'))
	return text.trim(sh("cd " .. text.quote(dir) .. " && pwd -P"))
end

-- A stub gc that prints each argument it is given, one per line.
local GC_ECHO = table.concat({
	"#!/bin/sh",
	'for w; do printf "[%s]\\n" "$w"; done',
}, "\n") .. "\n"

-- Writes an executable file at `dir/name`, making its directory.
local function install(dir, name, content)
	local path = dir .. "/" .. name
	sh("mkdir -p " .. text.quote(path:match("^(.*)/[^/]+$")))
	write_file(path, content)
	sh("chmod +x " .. text.quote(path))
	return path
end

-- Runs `text` with /bin/sh in `opts.dir` (a scratch directory by default).
--
-- `opts.workdir` is created under it and used as the working directory.
-- `opts.path` is PATH, `/usr/bin:/bin` unless given. `opts.env` adds `K=V`
-- prefixes. The output comes back with a last line `__status=N`. A CPU limit
-- kills a loop that never ends, so a broken fragment fails instead of hanging.
local function run_fragment(source, opts)
	opts = opts or {}
	local dir = opts.dir or scratch()
	local work = dir
	if opts.workdir then
		work = dir .. "/" .. opts.workdir
		sh("mkdir -p " .. text.quote(work))
	end
	write_file(dir .. "/fragment.sh", source .. "\n")
	local out = sh(
		"cd "
			.. text.quote(work)
			.. " && env -i HOME=\"$HOME\" PATH="
			.. text.quote(opts.path or "/usr/bin:/bin")
			.. " "
			.. (opts.env or "")
			.. " /bin/sh -c 'ulimit -t 5; exec /bin/sh \"$0\"' "
			.. text.quote(dir .. "/fragment.sh")
			.. " 2>&1; printf '__status=%s\\n' \"$?\""
	)
	return out, dir
end

-- Runs a probe's wrapped script. `sleep` returns at once, so the block's wait
-- for a person does not hold the suite.
local function run_wrapped(script, opts)
	opts = opts or {}
	opts.dir = opts.dir or scratch()
	install(opts.dir .. "/bin", "sleep", "#!/bin/sh\nexit 0\n")
	opts.path = opts.dir .. "/bin:" .. (opts.path or "/usr/bin:/bin")
	return run_fragment(script, opts)
end

-- Runs a generated script with stub `gc` and `sleep` on PATH. `gc` prints
-- its arguments; `sleep` returns at once, as in `run_wrapped`.
local function run_script(source, opts)
	opts = opts or {}
	opts.dir = opts.dir or scratch()
	install(opts.dir .. "/bin", "gc", GC_ECHO)
	install(opts.dir .. "/bin", "sleep", "#!/bin/sh\nexit 0\n")
	opts.path = opts.dir .. "/bin:" .. (opts.path or "/usr/bin:/bin")
	return run_fragment(source, opts)
end

-- The codec --------------------------------------------------------------

test("codec: a value line that looks like a field is data", function()
	local dir = scratch()
	local out = run_wrapped(
		codec.wrap(
			codec.emit("host", text.quote("alpha\nhost|forged"))
				.. "\n"
				.. codec.emit("pane", text.quote("/work"))
		),
		{ dir = dir }
	)
	remove(dir)
	local rows = assert(codec.read(out))
	local parsed = assert(codec.rows(rows.output, { "host", "pane" }))
	equal(#parsed, 2, "two fields, not three")
	equal(parsed[1].kind, "host", "the first")
	equal(codec.value(parsed[1]), "alpha\nhost|forged", "the forged line stays data")
	equal(codec.value(parsed[2]), "/work", "the second")
end)

test("codec: escaped values round-trip", function()
	local values = {
		"",
		"|",
		"@@",
		"%",
		"\t",
		"\r",
		"\n",
		"<<gascity-begin>>",
		"<<gascity-end 0>>",
		"alpha\nhost|forged",
		"Grüße — 東京",
	}
	for _, value in ipairs(values) do
		local escaped = codec.escape(value)
		falsy(escaped:find("@@", 1, true), "no raw @@ in " .. escaped)
		falsy(escaped:find("|", 1, true), "no raw bar in " .. escaped)
		equal(codec.unescape(escaped), value, "round trip")
	end
end)

test("codec: a wrapped value gets no inserted newline", function()
	local json = '{"rigs":[' .. string.rep('{"name":"alpha","path":"/work/alpha"},', 5) .. '{"name":"beta"}]}'
	local escaped = codec.escape(json)
	local split = "@@host|" .. escaped
	for offset = 1, #split - 1, 7 do
		local wrapped = split:sub(1, offset) .. "\n" .. split:sub(offset + 1)
		local rows = assert(codec.rows(wrapped, { "host" }))
		equal(#rows, 1, "one row at offset " .. offset)
		equal(codec.value(rows[1]), json, "the whole value at offset " .. offset)
	end
	-- A split between the name and the bar.
	local rows = assert(codec.rows("@@hos\nt|" .. escaped, { "host" }))
	equal(codec.value(rows[1]), json, "the split between name and bar")
	-- A split inside a %xx sequence.
	local seq = "@@host|a%2\n5b"
	rows = assert(codec.rows(seq, { "host" }))
	equal(codec.value(rows[1]), "a%b", "the split inside %25")
end)

test("codec: marker-only mode keeps a bare-named continuation as data", function()
	local key = string.rep("a", 71) .. "city"
	local source = "https://github.com/docbobo/rex-gascity//pack"
	-- A wrap at 81 columns leaves the key's tail and the bar on the next line.
	local wrapped = "@@import|" .. string.rep("a", 71) .. "\ncity|" .. source
	local rows = assert(codec.rows(wrapped, { "city", "import" }, { marker_only = true }))
	equal(#rows, 1, "one row")
	equal(rows[1].kind, "import", "the row kind")
	local parts = assert(codec.parts(rows[1].value))
	equal(parts[1], key, "the whole key")
	equal(parts[2], source, "the source")
	-- The default mode keeps bare rows for the callers that print no marker.
	rows = assert(codec.rows("host|alpha\npane|/work", { "host", "pane" }))
	equal(#rows, 2, "bare rows still read")
end)

test("codec: an empty answer and an answer with no known field are empty", function()
	local rows, reason = codec.rows("", { "host" })
	equal(reason, nil, "no error")
	equal(#rows, 0, "empty")
	rows = assert(codec.rows("@@other|value", { "host" }))
	equal(#rows, 0, "an unknown kind is not a field")
end)

test("codec: a malformed row is reported", function()
	local rows, reason = codec.rows("@@host", { "host" })
	equal(rows, nil, "no rows")
	contains(reason, "no name and bar", "the reason")
	rows, reason = codec.rows("@@host|%zz", { "host" })
	equal(rows, nil, "no rows")
	contains(reason, "bad escape", "the reason")
	rows, reason = codec.rows("@@host|a%2", { "host" })
	equal(rows, nil, "no rows")
	contains(reason, "bad escape", "the reason")
end)

-- The server's Lua VM panics when gmatch iterates a temporary string and the
-- loop body allocates. Iterating a long answer while allocating must not
-- crash, so codec.rows and codec.parts bind the string to a local first.
test("codec: rows and parts survive allocation during iteration", function()
	local lines = {}
	for i = 1, 200 do
		lines[#lines + 1] = "@@host|" .. codec.escape("value " .. i)
	end
	local rows = assert(codec.rows(table.concat(lines, "\n"), { "host" }))
	equal(#rows, 200, "every row reads")
	local parts = assert(codec.parts("a|b|c"))
	equal(#parts, 3, "the parts split")
	equal(parts[2], "b", "the middle part")
end)

test("codec: the shell esc function matches the Lua escape table", function()
	local dir = scratch()
	local value = "a|b@@c%d<e\tf\ng\rh"
	local out = run_wrapped(
		codec.wrap(
			"v=" .. text.quote(value) .. "\n" .. codec.emit("escaped", "\"$v\"")
		),
		{ dir = dir }
	)
	remove(dir)
	local rows = assert(codec.read(out))
	local parsed = assert(codec.rows(rows.output, { "escaped" }))
	equal(#parsed, 1, "one row")
	equal(parsed[1].value, codec.escape(value), "the shell and Lua encoders agree")
	equal(codec.value(parsed[1]), value, "and it round-trips")
end)

-- The shell fragments ----------------------------------------------------

local function walk(var)
	return table.concat(fragments.walk_up_city(var), "\n")
end

local WALK_PRINT = '\nif [ -n "$city" ]; then printf "%s\\n" "$city"; fi'

test("fragments: the walk-up finds a city.toml above the pane", function()
	local dir = scratch()
	write_file(dir .. "/city.toml", "")
	local out = run_fragment(walk("city") .. WALK_PRINT, { dir = dir, workdir = "rigs/alpha" })
	remove(dir)
	equal(out, dir .. "\n__status=0\n", "the directory with city.toml")
end)

test("fragments: the walk-up accepts a .gc directory", function()
	local dir = scratch()
	sh("mkdir " .. text.quote(dir .. "/.gc"))
	local out = run_fragment(walk("city") .. WALK_PRINT, { dir = dir, workdir = "rigs/alpha" })
	remove(dir)
	equal(out, dir .. "\n__status=0\n", "the directory with .gc")
end)

test("fragments: the walk-up stops at the filesystem root", function()
	local dir = scratch()
	local out = run_fragment(walk("city") .. WALK_PRINT, { dir = dir, workdir = "rigs/alpha" })
	remove(dir)
	equal(out, "__status=0\n", "nothing, and no loop")
end)

test("fragments: the tr strip leaves one JSON line", function()
	local dir = scratch()
	write_file(dir .. "/rows", '{"rigs":[\n{"name":"alpha"}\n]}\n')
	local out = run_fragment("cat rows | " .. fragments.one_line_json() .. '\nprintf "\\n"', { dir = dir })
	remove(dir)
	equal(out, '{"rigs":[{"name":"alpha"}]}\n__status=0\n', "the same bytes, no newline")
end)

local function shell_case(variable, value)
	return variable .. "=" .. text.quote(value) .. "\n"
		.. table.concat(shell.tilde(variable), "\n")
		.. '\nprintf "%s\\n" "$' .. variable .. '"'
end

test("shell: the walk stops at the nearest ancestor with city.toml", function()
	local dir = scratch()
	sh("mkdir -p " .. text.quote(dir .. "/a/b/c"))
	write_file(dir .. "/a/city.toml", "")
	local out = run_fragment(table.concat(shell.city_walk("city"), "\n") .. WALK_PRINT, {
		dir = dir,
		workdir = "a/b/c",
	})
	remove(dir)
	equal(out, dir .. "/a\n__status=0\n", "the nearest ancestor")
end)

test("shell: a .gc directory also marks the city", function()
	local dir = scratch()
	sh("mkdir -p " .. text.quote(dir .. "/a/.gc") .. " " .. text.quote(dir .. "/a/b"))
	local out = run_fragment(table.concat(shell.city_walk("city"), "\n") .. WALK_PRINT, {
		dir = dir,
		workdir = "a/b",
	})
	remove(dir)
	equal(out, dir .. "/a\n__status=0\n", "the directory with .gc")
end)

test("shell: the walk leaves the city empty when there is none", function()
	local dir = scratch()
	local out = run_fragment(table.concat(shell.city_walk("city"), "\n") .. WALK_PRINT, {
		dir = dir,
		workdir = "a/b",
	})
	remove(dir)
	equal(out, "__status=0\n", "nothing, and no loop")
end)

test("shell: a leading ~ is expanded with the running machine's home", function()
	local dir = scratch()
	local out = run_fragment(shell_case("city", "~/cities/two"), { dir = dir, env = "HOME=/home/tester" })
	remove(dir)
	equal(out, "/home/tester/cities/two\n__status=0\n", "HOME plus the tail")
end)

test("shell: a bare ~ is the home", function()
	local dir = scratch()
	local out = run_fragment(shell_case("city", "~"), { dir = dir, env = "HOME=/home/tester" })
	remove(dir)
	equal(out, "/home/tester\n__status=0\n", "HOME alone")
end)

test("shell: another path is unchanged", function()
	local dir = scratch()
	local out = run_fragment(shell_case("city", "/abs/two"), { dir = dir })
	remove(dir)
	equal(out, "/abs/two\n__status=0\n", "the same path")
end)

test("rigs: a missing gc is reported as gc.MISSING", function()
	local dir = scratch()
	-- gc_bin skips PATH and the fallback places, so the host's gc cannot answer.
	local settings = config.resolve(nil)
	settings.gc_bin = dir .. "/nothing/gc"
	-- A decoy gc on PATH proves gc_bin bypasses the lookup.
	install(dir .. "/bin", "gc", GC_ECHO)
	stub.format = probe_answer({})
	rigs.find(settings, { session_id = "session:1" }, { cwd = dir .. "/work" })
	local out = run_wrapped(stub.blocks[1].options.command[3], {
		dir = dir,
		env = "HOME=" .. dir .. "/home",
		workdir = "work",
	})
	remove(dir)
	local rows = assert(codec.read(out))
	contains(rows.output, gc.MISSING, "the guard's message")
	contains(rows.output, "@@gc|missing", "the marker row")
	equal(rows.status, 0, "the script still ends")
	local answer, err = rigs.parse(rows.output:gsub("^[^\n]*\n", ""))
	equal(answer, nil, "no answer")
	equal(err, gc.MISSING, "gc.MISSING, not the list's error")
end)

-- Settings ---------------------------------------------------------------
-- Settings ---------------------------------------------------------------

test("config: defaults when no file is named", function()
	local settings = config.resolve(nil)
	equal(settings.recipient, "mayor", "recipient")
	equal(settings.notify, true, "notify")
	equal(settings.gc_bin, nil, "gc_bin")
end)

test("config: a settings file overrides the defaults", function()
	local settings = config.resolve(fixture .. "/settings.lua")
	equal(settings.recipient, "mayor", "recipient")
	equal(settings.notify, false, "notify")
	equal(settings.subject_width, 40, "subject_width")
	equal(settings.gc_bin, "/opt/gc/bin/gc", "gc_bin")
end)

test("config: a missing file is not an error", function()
	local settings = config.resolve(fixture .. "/nope.lua")
	equal(settings.recipient, "mayor", "recipient")
	equal(#stub.logs, 0, "no warnings")
end)

test("config: a broken file is reported and ignored", function()
	local settings = config.resolve(fixture .. "/broken.lua")
	equal(settings.recipient, "mayor", "recipient")
	truthy(stub.logged("warn", "cannot read"), "warns about the broken file")
end)

test("config: an unknown setting is reported", function()
	config.resolve(fixture .. "/unknown.lua")
	truthy(stub.logged("warn", "unknown setting 'colour'"), "warns about the unknown setting")
end)

test("config: a setting of the wrong type is reported", function()
	local settings = config.resolve(fixture .. "/wrongtype.lua")
	equal(settings.notify, true, "keeps the default")
	truthy(stub.logged("warn", "notify"), "names the setting")
end)

test("config: a leading ~ is expanded", function()
	local settings = config.resolve(nil)
	settings.gc_bin = "~/bin/gc"
	settings = config.resolve(fixture .. "/tilde.lua")
	equal(settings.gc_bin, (os.getenv("HOME") or "") .. "/bin/gc", "expanded")
end)

test("config: a city keeps its ~ for the session machine to expand", function()
	local settings = config.resolve(fixture .. "/tilde.lua")
	equal(settings.city, "~/cities/two", "the city is not expanded here")
end)

test("config: a home with a percent is expanded literally", function()
	equal(config.expand("~/city", "/home/a%0"), "/home/a%0/city", "the percent is kept")
	equal(config.expand("~", "/home/a%0"), "/home/a%0", "a bare tilde too")
end)

test("config: the status settings have defaults", function()
	local settings = config.resolve(nil)
	equal(settings.pack_binding, nil, "pack_binding")
	equal(settings.status_display, "text", "status_display")
end)

test("config: the status settings can be set", function()
	local settings = config.resolve(fixture .. "/status.lua")
	equal(settings.pack_binding, "mine", "pack_binding")
	equal(settings.status_display, "markdown", "status_display")
	equal(#stub.logs, 0, "no warnings")
end)

test("config: a status setting of the wrong type is reported", function()
	local settings = config.resolve(fixture .. "/status-wrongtype.lua")
	equal(settings.pack_binding, nil, "pack_binding keeps its default")
	equal(settings.status_display, "text", "status_display keeps its default")
	truthy(stub.logged("warn", "pack_binding"), "names pack_binding")
	truthy(stub.logged("warn", "status_display"), "names status_display")
end)

-- Text -------------------------------------------------------------------

test("text: trim and collapse", function()
	equal(text.trim("  a b  "), "a b", "trim")
	equal(text.collapse(" a\n\n b\tc "), "a b c", "collapse")
	equal(text.basename("/a/b/city"), "city", "basename")
	equal(text.basename("/a/b/city/"), "city", "basename with a trailing slash")
end)

test("text: quote keeps one word one argument", function()
	equal(text.quote("plain"), "'plain'", "plain")
	equal(text.quote("it's"), "'it'\\''s'", "an inner quote")
	equal(text.quote("$HOME `x`"), "'$HOME `x`'", "no expansion")
end)

test("text: truncate keeps short text", function()
	equal(text.truncate("Build is green", 20), "Build is green", "short text")
end)

test("text: truncate cuts at a word and marks it", function()
	equal(text.truncate("the quick brown fox jumps", 14), "the quick…", "cuts at a space")
	equal(text.truncate("the quick brown fox jumps", 9), "the quick…", "a space at the edge counts")
end)

test("text: truncate never splits a UTF-8 character", function()
	local subject = text.truncate("Grüße aus der Stadt", 8)
	equal(subject:sub(-3), "…", "ends with an ellipsis")
	truthy(subject:find("Grüße", 1, true) == 1, "keeps whole characters")
end)

-- The pane ---------------------------------------------------------------

test("pane: returns the directory the program reported", function()
	stub.pane_cwd = "/work"
	equal(pane.cwd("block:1"), "/work", "cwd")
end)

test("pane: returns nil when nothing reported one", function()
	equal(pane.cwd("block:1"), nil, "cwd")
end)

-- The shell helper -------------------------------------------------------

test("The shell helper: a visible split in the chosen directory", function()
	local id = run.shell({ session_id = "session:1", block_id = "block:1" }, { cwd = "/work/alpha", label = "gascity:alpha" })
	equal(id, "block:probe", "returns the block id")

	local split = stub.splits[1]
	equal(split.session_id, "session:1", "the session it was asked for")
	equal(split.anchor_id, "block:1", "split beside the block in ctx")
	equal(split.direction, "horizontal", "side by side")
	equal(split.side, "after", "to the right")
	equal(split.focus, true, "the window is made active")
	local block = split.layout.block
	equal(block.flavor, "com.superlogical.terminal.shell", "a terminal")
	equal(block.label, "gascity:alpha", "the label")
	equal(block.options.cwd, "/work/alpha", "the directory, unchanged")
	equal(block.options.command, nil, "no command, so it is interactive")
end)

test("The shell helper: an error from the session is returned", function()
	stub.split_error = "boom"
	local id, err = run.shell({ session_id = "session:1", block_id = "block:1" }, { cwd = "/work/alpha" })
	equal(id, nil, "no block")
	equal(err, "boom", "the error, as a string")
end)

-- Mail -------------------------------------------------------------------

test("message: the subject is the message on one line", function()
	equal(message.subject_for("Build is green", 72), "Build is green", "subject")
	equal(message.subject_for("build\nis\tgreen", 72), "build is green", "collapsed")
end)

test("message: the argv for gc mail send", function()
	local settings = config.resolve(nil)
	same(
		message.args(settings, "Build is green", "Build is green"),
		{ "mail", "send", "mayor", "-s", "Build is green", "-m", "Build is green", "--notify" },
		"argv"
	)

	settings.notify = false
	same(
		message.args(settings, "hello", "hello"),
		{ "mail", "send", "mayor", "-s", "hello", "-m", "hello" },
		"argv without --notify"
	)
end)

test("message: a failing pane returns nil and the error", function()
	local app = {
		config = config.resolve(nil),
		run = {
			script = run.script,
			pane = function() return nil, "no pane" end,
		},
	}
	local id, err = message.message(app, { block_id = "block:1" }, { body = "hello" })
	equal(id, nil, "no layer")
	equal(err, "no pane", "the error")
end)

-- The script a pane runs ------------------------------------------------

test("run: quotes every word, so a message arrives as it was typed", function()
	local out, dir = run_script(run.script(config.resolve(nil), {
		message.args(config.resolve(nil), "it's $HOME", "it's $HOME"),
	}))
	remove(dir)
	equal(
		out,
		"[mail]\n[send]\n[mayor]\n[-s]\n[it's $HOME]\n[-m]\n[it's $HOME]\n[--notify]\n__status=0\n",
		"every word arrives as one argument"
	)
end)

test("run: several commands run in order, stopping at the first failure", function()
	local script = run.script(config.resolve(nil), {
		{ "rig", "suspend", "alpha" },
		{ "rig", "suspend", "beta" },
		{ "rig", "suspend", "gamma" },
	})
	local dir = scratch()
	install(dir .. "/bin", "gc", table.concat({
		"#!/bin/sh",
		'for w; do printf "[%s]" "$w"; done',
		'printf "\\n"',
		'case " $* " in *" beta "*) exit 1 ;; esac',
	}, "\n") .. "\n")
	local out = run_fragment(script, { dir = dir, path = dir .. "/bin:/usr/bin:/bin" })
	remove(dir)
	equal(out, "[rig][suspend][alpha]\n[rig][suspend][beta]\n__status=1\n", "alpha then beta, and gamma never")
end)

test("run: a city adds --city to every command and expands a leading ~", function()
	local dir = scratch()
	local home = dir .. "/home"
	sh("mkdir -p " .. text.quote(home .. "/cities/two"))
	local script = run.script(
		config.resolve(nil),
		{ { "rig", "suspend", "alpha" }, { "rig", "suspend", "beta" } },
		{ city = "~/cities/two" }
	)
	local out = run_script(script, { dir = dir, env = "HOME=" .. text.quote(home) })
	remove(dir)
	equal(
		out,
		"[--city]\n["
			.. home
			.. "/cities/two]\n[rig]\n[suspend]\n[alpha]\n[--city]\n["
			.. home
			.. "/cities/two]\n[rig]\n[suspend]\n[beta]\n__status=0\n",
		"the city, expanded, before each command"
	)
end)

test("run: without a city the pane decides", function()
	local out, dir = run_script(run.script(config.resolve(nil), { { "rig", "list" } }))
	remove(dir)
	equal(out, "[rig]\n[list]\n__status=0\n", "gc gets no --city")
end)

test("run: a set gc_bin is used as it is", function()
	local dir = scratch()
	local settings = config.resolve(nil)
	settings.gc_bin = install(dir .. "/configured", "gc", GC_ECHO)
	install(dir .. "/bin", "gc", "#!/bin/sh\nprintf '[decoy]\\n'\n")
	local out = run_fragment(run.script(settings, { { "rig", "list" } }), {
		dir = dir,
		path = dir .. "/bin:/usr/bin:/bin",
	})
	remove(dir)
	equal(out, "[rig]\n[list]\n__status=0\n", "the configured program, not the one on PATH")
end)

test("run: a script that cannot find gc says so and stops", function()
	local dir = scratch()
	local home = dir .. "/home"
	sh("mkdir -p " .. text.quote(dir .. "/empty") .. " " .. text.quote(home))
	install(home .. "/.nix-profile/bin", "gc", GC_ECHO)
	gc.places = { dir .. "/nothing/gc" }
	local out = run_fragment(run.script(config.resolve(nil), { { "rig", "list" } }), {
		dir = dir,
		path = dir .. "/empty",
		env = "HOME=" .. text.quote(home),
	})
	remove(dir)
	contains(out, "gc is not on this machine", "the message")
	contains(out, "__status=127", "and stops")
end)

test("run: without gc_bin a gc on PATH is used", function()
	local dir = scratch()
	local home = dir .. "/home"
	sh("mkdir -p " .. text.quote(home))
	local out = run_script(run.script(config.resolve(nil), { { "rig", "list" } }), {
		dir = dir,
		env = "HOME=" .. text.quote(home),
	})
	remove(dir)
	equal(out, "[rig]\n[list]\n__status=0\n", "the gc on PATH")
end)

test("run: without gc_bin a gc in a usual place is found", function()
	local dir = scratch()
	local home = dir .. "/home"
	sh("mkdir -p " .. text.quote(dir .. "/empty"))
	install(home .. "/.local/bin", "gc", GC_ECHO)
	install(home .. "/.nix-profile/bin", "gc", "#!/bin/sh\nprintf '[decoy]\\n'\n")
	gc.places = { home .. "/.local/bin/gc" }
	local out = run_fragment(run.script(config.resolve(nil), { { "rig", "list" } }), {
		dir = dir,
		path = dir .. "/empty",
		env = "HOME=" .. text.quote(home),
	})
	remove(dir)
	equal(out, "[rig]\n[list]\n__status=0\n", "the profile place")
end)

test("run: each fallback program path is quoted", function()
	local dir = scratch()
	local home = dir .. "/home dir"
	sh("mkdir -p " .. text.quote(dir .. "/empty"))
	install(home .. "/.local/bin", "gc", GC_ECHO)
	install(home .. "/.nix-profile/bin", "gc", "#!/bin/sh\nprintf '[decoy]\\n'\n")
	gc.places = { home .. "/.local/bin/gc" }
	local out = run_fragment(run.script(config.resolve(nil), { { "rig", "list" } }), {
		dir = dir,
		path = dir .. "/empty",
		env = "HOME=" .. text.quote(home),
	})
	remove(dir)
	equal(out, "[rig]\n[list]\n__status=0\n", "a space in HOME does not split the path")
end)

test("probe: never stops before its end marker", function()
	stub.format = probe_answer({})
	machine.ask(config.resolve(nil), { session_id = "session:1" }, { cwd = "/work" })
	local dir = scratch()
	local home = dir .. "/home"
	sh("mkdir -p " .. text.quote(dir .. "/empty") .. " " .. text.quote(home))
	local out = run_wrapped(stub.blocks[1].options.command[3], {
		dir = dir,
		path = dir .. "/empty",
		workdir = "work",
		env = "HOME=" .. text.quote(home),
	})
	remove(dir)
	contains(out, "gascity-end", "the end marker is printed")
end)

-- Sending ----------------------------------------------------------------

local function app_with(overrides)
	local app = {
		root = "/repo",
		config = config.resolve(nil),
		pane = pane,
		machine = machine,
		rigs = rigs,
		run = run,
		send = message,
		report = report,
		status = status,
	}
	for key, value in pairs(overrides or {}) do
		app[key] = value
	end
	return app
end

local function run_action(args, ctx)
	actions.register(app_with({}))
	local context = ctx or { block_id = "block:1", session_id = "session:1" }
	local ok, result = pcall(stub.actions.gascity_mail_mayor.run, context, args or {})
	return ok, result
end

test("action: it is registered, bound, and takes optional arguments", function()
	run_action({})
	local definition = stub.actions.gascity_mail_mayor
	truthy(definition, "registered")
	equal(definition.title, "Gas City: Message the Mayor…", "title")
	equal(definition.args.body, "string?", "body is optional")
	equal(stub.binds["ctrl+b>g"], "gascity_menu", "the key opens the Gas City menu")
end)

test("action: puts the command in a pane of the same session", function()
	stub.pane_cwd = "/work/city/rig"
	local ok, result = run_action({ body = "Build is green" })
	truthy(ok, "no error: " .. tostring(result))
	equal(result.recipient, "mayor", "recipient")
	equal(result.subject, "Build is green", "subject")
	equal(result.layer_id, "layer:1", "layer")

	local layer = stub.layers[1]
	equal(layer.session_id, "session:1", "the session it was run for")
	equal(layer.focus, false, "does not take the focus")

	local block = stub.block()
	equal(block.flavor, "com.superlogical.terminal.shell", "flavor")
	equal(block.label, "gascity-mail", "label")
	equal(block.options.cwd, "/work/city/rig", "runs in the pane's directory")
	equal(block.options.shell, nil, "Rex runs the program and closes the pane on success")
	equal(block.options.command[1], "/bin/sh", "the shell doing the work")
	local out, dir = run_script(block.options.command[3])
	remove(dir)
	equal(
		out,
		"[mail]\n[send]\n[mayor]\n[-s]\n[Build is green]\n[-m]\n[Build is green]\n[--notify]\n__status=0\n",
		"the message, sent to the mayor"
	)
end)

test("action: a city argument overrides the pane", function()
	stub.pane_cwd = "/work/one"
	local ok, result = run_action({ body = "hello", city = "/cities/two" })
	truthy(ok, "no error: " .. tostring(result))
	equal(result.city, "/cities/two", "the city")
	local out, dir = run_script(stub.block().options.command[3])
	remove(dir)
	contains(out, "[--city]\n[/cities/two]\n", "passed to the script as --city")
end)

test("action: the city setting is the default for that argument", function()
	stub.pane_cwd = "/work/one"
	local app = app_with({})
	app.config.city = "/cities/set"
	actions.register(app)
	local ok, result = pcall(stub.actions.gascity_mail_mayor.run, { block_id = "block:1" }, { body = "hello" })
	truthy(ok, "no error: " .. tostring(result))
	equal(result.city, "/cities/set", "the setting")
	local out, dir = run_script(stub.block().options.command[3])
	remove(dir)
	contains(out, "[--city]\n[/cities/set]\n", "the setting, as --city")
end)

test("action: a pane inside a city sends there without asking", function()
	stub.pane_cwd = "/work/one"
	stub.format = probe_answer({ "@@pane|/work/one", '@@cities|{"cities":[{"name":"two","path":"/cities/two"}]}' })
	local ok, result = run_action({ body = "hello" })
	truthy(ok, "no error: " .. tostring(result))
	equal(stub.picks, nil, "did not ask")
	equal(result.city, nil, "no city named")
	local out, dir = run_script(stub.block().options.command[3])
	remove(dir)
	falsy(out:find("[--city]", 1, true), "gc walks up itself")
end)

test("action: one city on the machine is used without asking", function()
	stub.pane_cwd = "/work/nowhere"
	stub.format = probe_answer({ '@@cities|{"cities":[{"name":"one","path":"/cities/one"}]}' })
	stub.json_value = { cities = { { name = "one", path = "/cities/one" } } }
	local ok, result = run_action({ body = "hello" })
	truthy(ok, "no error: " .. tostring(result))
	equal(stub.picks, nil, "did not ask")
	equal(result.city, "/cities/one", "the only city")
end)

test("action: several cities are offered", function()
	stub.pane_cwd = "/work/nowhere"
	stub.format = probe_answer({
		'@@cities|{"cities":[{"name":"one","path":"/cities/one"},{"name":"two","path":"/cities/two"}]}',
	})
	stub.json_value = { cities = {
		{ name = "one", path = "/cities/one" },
		{ name = "two", path = "/cities/two" },
	} }
	stub.picked = "/cities/two"
	local ok, result = run_action({ body = "hello" })
	truthy(ok, "no error: " .. tostring(result))
	truthy(stub.picks ~= nil, "asked")
	equal(stub.picks.title, "Which city?", "the question")
	equal(#stub.picks.items, 2, "both cities")
	equal(stub.picks.items[1].id, "/cities/one", "the first")
	equal(stub.picks.items[2].title, "two", "named after its directory")
	equal(result.city, "/cities/two", "the chosen city")
	local out, dir = run_script(stub.block().options.command[3])
	remove(dir)
	contains(out, "[/cities/two]", "passed on")
end)

test("action: cancelling the city question sends nothing", function()
	stub.pane_cwd = "/work/nowhere"
	stub.format = probe_answer({
		'@@cities|{"cities":[{"name":"one","path":"/cities/one"},{"name":"two","path":"/cities/two"}]}',
	})
	stub.json_value = { cities = {
		{ name = "one", path = "/cities/one" },
		{ name = "two", path = "/cities/two" },
	} }
	stub.picked = nil
	local ok, result = run_action({ body = "hello" })
	truthy(ok, "no error")
	equal(result, nil, "no result")
	equal(#stub.layers, 0, "no pane")
end)

test("action: a machine that does not answer sends without a city", function()
	stub.pane_cwd = "/work/one"
	stub.block_error = "session not found"
	local ok, result = run_action({ body = "hello" })
	truthy(ok, "no error: " .. tostring(result))
	equal(result.city, nil, "no city named")
	equal(#stub.layers, 1, "still sends")
end)

test("action: a subject argument is kept", function()
	stub.pane_cwd = "/work/city"
	local ok, result = run_action({ body = "a long message", subject = "Short" })
	truthy(ok, "no error: " .. tostring(result))
	equal(result.subject, "Short", "subject")
	local out, dir = run_script(stub.block().options.command[3])
	remove(dir)
	contains(out, "[Short]", "the subject in the command")
end)

test("action: without a body it asks, then sends the answer", function()
	stub.pane_cwd = "/work/city"
	stub.answer = "  Status: all green  "
	local ok, result = run_action({})
	truthy(ok, "no error: " .. tostring(result))
	truthy(stub.prompt ~= nil, "asked")
	equal(result.subject, "Status: all green", "the answer is trimmed")
end)

test("action: a cancelled prompt sends nothing", function()
	stub.answer = nil
	local ok, result = run_action({})
	truthy(ok, "no error")
	equal(result, nil, "no result")
	equal(#stub.layers, 0, "no pane")
	equal(#stub.logs, 0, "cancelling is quiet")
end)

test("action: an empty message sends nothing", function()
	local ok, result = run_action({ body = "   " })
	truthy(ok, "no error")
	equal(result, nil, "no result")
	equal(#stub.layers, 0, "no pane")
end)

test("action: a pane that cannot be made is reported", function()
	stub.pane_cwd = "/work"
	stub.layer_error = "session not found"
	local ok, result = run_action({ body = "hello" })
	falsy(ok, "reports an error")
	contains(tostring(result), "session not found", "the reason")
end)

test("action: it works without a pane directory", function()
	stub.pane_cwd = nil
	local ok, result = run_action({ body = "hello" })
	truthy(ok, "no error: " .. tostring(result))
	equal(stub.block().options.cwd, nil, "no directory passed on")
end)

-- Which city -------------------------------------------------------------

test("probe: returns what the block printed, and how it exited", function()
	stub.format = probe_answer({ "@@pane|/work/city" }, 0)
	local answer, err = probe.run({ session_id = "session:1" }, "echo hi")
	equal(err, nil, "no error")
	equal(answer.output, "@@pane|/work/city", "the output")
	equal(answer.status, 0, "the status")
	equal(#stub.blocks, 1, "one block")
	equal(stub.blocks[1].options.cwd, nil, "no directory asked for")
	equal(stub.closed[1], "block:probe", "the block is closed again")
end)

test("probe: a failed command reports its status", function()
	stub.format = probe_answer({ "gc: nope" }, 1)
	local answer = probe.run({ session_id = "session:1" }, "false")
	equal(answer.status, 1, "the status")
	equal(answer.output, "gc: nope", "the output")
end)

test("probe: a garbled end marker is a failure, not success", function()
	stub.format = probe_answer({ "x" }, "?")
	local answer, err = probe.run({ session_id = "session:1" }, "echo hi")
	equal(answer, nil, "no answer")
	contains(err, "exit status", "the reason names the exit status")
	equal(stub.closed[1], "block:probe", "the block is closed again")
end)

test("probe: a real non-zero status is kept", function()
	stub.format = probe_answer({}, 3)
	local answer, err = probe.run({ session_id = "session:1" }, "echo hi")
	equal(err, nil, "no error")
	equal(answer.status, 3, "the status")
end)

test("probe: runs the script in the directory it is given", function()
	stub.format = probe_answer({ "x" })
	probe.run({ session_id = "session:1" }, "echo hi", { cwd = "/work" })
	equal(stub.blocks[1].options.cwd, "/work", "the directory")
	contains(stub.blocks[1].options.command[3], "echo hi", "the script")
end)

test("probe: gives up and closes the block when nothing answers", function()
	stub.format = BEGIN_MARK .. "\nbut no end"
	local answer, err = probe.run({ session_id = "session:1" }, "sleep")
	equal(answer, nil, "no answer")
	contains(err, "did not answer", "the reason")
	equal(stub.closed[1], "block:probe", "the block is closed again")
end)

test("probe: waits with a command every Unix has", function()
	stub.format = probe_answer({ "x" })
	probe.run({ session_id = "session:1" }, "echo hi")
	local argv = stub.execs[1].argv
	equal(argv[1], "/bin/sh", "a shell, not a hard-coded sleep path")
	equal(argv[2], "-c", "run the command")
	equal(argv[3], "sleep 0.05", "the nap")
end)

test("probe: a wait that cannot run is reported, not spun through", function()
	stub.format = probe_answer({ "x" })
	stub.exec_error = "/bin/sleep: not found"
	local answer, err = probe.run({ session_id = "session:1" }, "echo hi")
	equal(answer, nil, "no answer")
	contains(err, "cannot wait between screen reads", "the reason")
	contains(err, "/bin/sleep: not found", "the failure")
	equal(stub.closed[1], "block:probe", "the block is closed again")
end)

test("probe: reports a block that could not be made", function()
	stub.block_error = "session not found"
	local answer, err = probe.run({ session_id = "session:1" }, "echo hi")
	equal(answer, nil, "no answer")
	contains(err, "session not found", "the reason")
end)

test("probe: uses the only session when the context names none", function()
	stub.format = probe_answer({ "x" })
	stub.session_list = { sessions = { { session_id = "session:only", label = "only" } } }
	local answer, err = probe.run({}, "echo hi")
	equal(err, nil, "no error")
	truthy(answer ~= nil, "an answer")
	equal(stub.blocks[1].session_id, "session:only", "the only session")
	equal(stub.attached[1], "session:only", "attached before making a block")
	equal(stub.detached[1], "session:only", "and detached after closing it")
end)

test("probe: detaches when the block cannot be made", function()
	stub.block_error = "session not found"
	stub.session_list = { sessions = { { session_id = "session:only", label = "only" } } }
	local answer, err = probe.run({}, "echo hi")
	equal(answer, nil, "no answer")
	contains(err, "session not found", "the reason")
	equal(stub.attached[1], "session:only", "attached first")
	equal(stub.detached[1], "session:only", "and detached again")
end)

test("probe: names the missing session when several are listed", function()
	stub.session_list = {
		sessions = {
			{ session_id = "session:one", label = "one" },
			{ session_id = "session:two", label = "two" },
		},
	}
	local answer, err = probe.run({}, "echo hi")
	equal(answer, nil, "no answer")
	contains(err, "no session to probe in", "the absence")
	contains(err, "choose one with -s", "and how to choose")
	contains(err, "one, two", "the sessions to choose from")
	equal(#stub.blocks, 0, "no block was made")
end)

test("probe: no session at all is the same plain absence", function()
	stub.session_list = { sessions = {} }
	local answer, err = probe.run({}, "echo hi")
	equal(answer, nil, "no answer")
	equal(err, "no session to probe in", "the absence")
	equal(#stub.blocks, 0, "no block was made")
end)

test("machine: reads the name, the pane's city, and gc's JSON city list", function()
	stub.json_value = { cities = {
		{ name = "a", path = "/a" },
		{ name = "b", path = "/b" },
		{ name = "a", path = "/a" },
	} }
	local answer = machine.parse(
		'@@host|Mac-Mini\n@@pane|/work/city\n@@cities|'
			.. '{"cities":[{"name":"a","path":"/a"},{"name":"b","path":"/b"},{"name":"a","path":"/a"}]}'
	)
	equal(answer.host, "Mac-Mini", "the machine's name")
	equal(answer.city, "/work/city", "the city the pane is in")
	same(answer.cities, { "/a", "/b" }, "the listed cities, without repeats")
end)

test("machine: a two-city table becomes both city paths", function()
	stub.json_value = { cities = {
		{ name = "Shady_Sands", path = "/home/admin/Shady_Sands" },
		{ name = "New_Vegas", path = "/home/admin/New_Vegas" },
	} }
	local answer = machine.parse(
		'@@host|m\n@@cities|'
			.. '{"cities":[{"name":"Shady_Sands","path":"/home/admin/Shady_Sands"},'
			.. '{"name":"New_Vegas","path":"/home/admin/New_Vegas"}],"ok":true}'
	)
	same(answer.cities, { "/home/admin/Shady_Sands", "/home/admin/New_Vegas" }, "both paths")
end)

test("machine: an unreadable city list leaves no cities", function()
	local answer = machine.parse("@@host|m\n@@cities|NAME         PATH")
	equal(answer.host, "m", "the rest of the answer still reads")
	equal(#answer.cities, 0, "no cities to offer")
end)

test("machine: an empty answer has nothing", function()
	local answer = machine.parse("")
	equal(answer.host, nil, "no name")
	equal(answer.city, nil, "no pane city")
	equal(#answer.cities, 0, "no cities")
end)

local CITY_JSON = '{"cities":[{"name":"one","path":"/cities/one"},{"name":"two","path":"/cities/two"}],"ok":true}'

test("machine: asks for its name, the pane's city, and gc's JSON list", function()
	local dir = scratch()
	install(dir .. "/bin", "hostname", "#!/bin/sh\nprintf 'test-machine\\n'\n")
	-- The table is what `gc cities` prints for a person; the script must read
	-- the JSON reply, where a path may hold spaces and no column is padded.
	install(dir .. "/bin", "gc", table.concat({
		"#!/bin/sh",
		'case " $* " in',
		'\t*" cities --json "*) printf \'%s\\n\' ' .. text.quote(CITY_JSON) .. ' ;;',
		'\t*" cities "*) printf "NAME         PATH\\none           /cities/one\\ntwo           /cities/two\\n" ;;',
		"\t*) exit 9 ;;",
		"esac",
	}, "\n") .. "\n")
	write_file(dir .. "/city.toml", "")
	stub.format = probe_answer({})
	machine.ask(config.resolve(nil), { session_id = "session:1" }, { cwd = dir .. "/work" })
	local out = run_wrapped(stub.blocks[1].options.command[3], {
		dir = dir,
		path = dir .. "/bin:/usr/bin:/bin",
		workdir = "work",
	})
	remove(dir)
	local rows = assert(codec.read(out))
	equal(
		rows.output,
		"@@host|test-machine\n@@pane|" .. dir .. "\n@@cities|" .. CITY_JSON,
		"the rows"
	)
	equal(rows.status, 0, "the status")
end)

test("machine: a city list wrapped across rows is recovered", function()
	stub.json_value = { cities = { { path = "/srv/very-long/Gas City" } } }
	local answer = machine.parse('@@cities|{"cities":[{"path":"/srv/very-long/\nGas City"}]}')
	equal(stub.json_text, '{"cities":[{"path":"/srv/very-long/Gas City"}]}', "the joined JSON")
	same(answer.cities, { "/srv/very-long/Gas City" }, "the wrapped JSON rejoined")
end)

test("machine: reads a city path with a space in it", function()
	stub.json_value = { cities = { { path = "/srv/Gas City" } } }
	local answer = machine.parse('@@cities|{"cities":[{"path":"/srv/Gas City"}]}')
	equal(answer.cities[1], "/srv/Gas City", "the space is kept")
end)

test("machine: the city list is parsed without splitting on spaces", function()
	local dir = scratch()
	install(dir .. "/bin", "hostname", "#!/bin/sh\nprintf 'm\\n'\n")
	install(dir .. "/bin", "gc", table.concat({
		"#!/bin/sh",
		'case " $* " in *" cities "*) printf \'%s\\n\' ' .. text.quote('{"cities":[{"path":"/srv/Gas City"},{"path":"/cities/two"}]}') .. ' ;; *) exit 9 ;; esac',
	}, "\n") .. "\n")
	stub.format = probe_answer({})
	stub.json_value = { cities = {
		{ path = "/srv/Gas City" },
		{ path = "/cities/two" },
	} }
	machine.ask(config.resolve(nil), { session_id = "session:1" }, { cwd = dir .. "/work" })
	local out = run_wrapped(stub.blocks[1].options.command[3], {
		dir = dir,
		path = dir .. "/bin:/usr/bin:/bin",
		workdir = "work",
	})
	remove(dir)
	local answer = machine.parse(assert(codec.read(out)).output)
	same(answer.cities, { "/srv/Gas City", "/cities/two" }, "whole paths, spaces kept")
end)

test("machine: a missing gc still prints its facts", function()
	local dir = scratch()
	-- gc_bin skips PATH and the fallback places, so the host's gc cannot answer.
	local settings = config.resolve(nil)
	settings.gc_bin = dir .. "/nothing/gc"
	install(dir .. "/bin", "hostname", "#!/bin/sh\nprintf 'm\\n'\n")
	write_file(dir .. "/city.toml", "")
	stub.format = probe_answer({})
	machine.ask(settings, { session_id = "session:1" }, { cwd = dir .. "/work" })
	local out = run_wrapped(stub.blocks[1].options.command[3], {
		dir = dir,
		workdir = "work",
	})
	remove(dir)
	contains(out, "gc is not on this machine", "the message reaches the people")
	local rows = assert(codec.read(out))
	local answer = machine.parse(rows.output)
	equal(answer.host, "m", "the name")
	equal(answer.city, dir, "the pane's city")
	equal(#answer.cities, 0, "no cities while gc is missing")
	equal(rows.status, 0, "and the script finished")
end)

-- Rigs -------------------------------------------------------------------

local RIG_JSON = '{"city_name":"one","rigs":[{"name":"alpha","path":"/work/alpha","suspended":false},{"name":"beta","path":"/work/beta","suspended":true,"hq":true}]}'

test("rigs: reads the city and the rigs out of the answer", function()
	stub.json_value = { rigs = {
		{ name = "alpha", path = "/work/alpha", suspended = false },
		{ name = "beta", path = "/work/beta", suspended = true, hq = true },
	} }
	local answer = rigs.parse("@@city|/cities/one\nrigs|" .. RIG_JSON)

	equal(stub.json_text, RIG_JSON, "the JSON is read back exactly")
	equal(answer.city, "/cities/one", "the city")
	equal(#answer.rigs, 2, "two rigs")
	equal(answer.rigs[1].name, "alpha", "the first")
	equal(answer.rigs[1].suspended, false, "running")
	equal(answer.rigs[2].suspended, true, "suspended")
	equal(answer.rigs[2].hq, true, "and the HQ")
end)

test("rigs: the JSON is joined back up across the rows of the screen", function()
	stub.json_value = { rigs = {} }
	rigs.parse("@@city|-\nrigs|{\"rigs\":[\n{\"name\":\"alpha\"}\n]}")
	equal(stub.json_text, '{"rigs":[{"name":"alpha"}]}', "no newlines left")
end)

test("rigs: a city path wrapped across rows is recovered", function()
	stub.json_value = { rigs = {} }
	local answer = rigs.parse("@@city|/srv/very-long/\nGas City\nrigs|{}")
	equal(answer.city, "/srv/very-long/Gas City", "the wrapped rows are joined")
end)

test("rigs: a city of - means the pane was in none", function()
	stub.json_value = { rigs = {} }
	local answer = rigs.parse("@@city|-\nrigs|{}")
	equal(answer.city, nil, "no city")
	equal(#answer.rigs, 0, "no rigs")
end)

test("rigs: an unreadable list is reported", function()
	stub.json_error = "text is not valid JSON"
	local answer, err = rigs.parse("@@city|/c\nrigs|nonsense")
	equal(answer, nil, "no answer")
	contains(err, "not valid JSON", "the reason")
end)

test("rigs: the commands name each rig", function()
	local commands = rigs.commands("suspend", { "alpha", "beta" })
	same(commands[1], { "rig", "suspend", "alpha" }, "the first")
	same(commands[2], { "rig", "suspend", "beta" }, "the second")
end)

test("rigs: asks the pane's machine, from the pane's directory", function()
	local dir = scratch()
	install(dir .. "/bin", "gc", table.concat({
		"#!/bin/sh",
		'case " $* " in *" rig list --json "*) printf \'{"rigs":[]}\\n\' ;; *) exit 9 ;; esac',
	}, "\n") .. "\n")
	write_file(dir .. "/city.toml", "")
	local settings = config.resolve(nil)
	settings.gc_bin = dir .. "/bin/gc"
	stub.format = probe_answer({})
	rigs.find(settings, { session_id = "session:1" }, { cwd = dir .. "/work" })
	local out = run_wrapped(stub.blocks[1].options.command[3], {
		dir = dir,
		workdir = "work",
	})
	remove(dir)
	local rows = assert(codec.read(out))
	equal(rows.status, 0, "gc's list was read")
	contains(rows.output, "@@city|" .. dir .. "\n", "the pane's directory")
	contains(rows.output, '@@rigs|{"rigs":[]}', "gc's list on one line")
end)

-- Suspending and resuming rigs -------------------------------------------

local function run_rig(kind, args)
	actions.register(app_with({}))
	return pcall(
		stub.actions["gascity_rigs_" .. kind].run,
		{ block_id = "block:1", session_id = "session:1" },
		args or {}
	)
end

test("rigs: suspending offers every rig, by name and state", function()
	stub.pane_cwd = "/work/alpha"
	-- Two hidden blocks answer in turn: the one that lists the rigs, then the
	-- one that does the work.
	stub.format = {
		probe_answer({ "@@city|/cities/one", "@@rigs|" .. RIG_JSON }, 0),
		probe_answer({ "suspended: alpha, beta" }, 0),
	}
	stub.json_value = { rigs = {
		{ name = "alpha", path = "/work/alpha", suspended = false },
		{ name = "beta", path = "/work/beta", suspended = true, hq = true },
	} }
	stub.picked = { "alpha", "beta" }

	local ok, result = run_rig("suspend")
	truthy(ok, "no error: " .. tostring(result))
	truthy(stub.picks ~= nil, "asked")
	equal(stub.picks.title, "Suspend which rigs?", "the question")
	equal(stub.picks.multiple, true, "several can be ticked")
	equal(stub.picks.confirm, "Suspend", "the label")
	equal(stub.picks.items[1].title, "alpha", "the first rig")
	equal(stub.picks.items[1].detail, "running", "its state")
	equal(stub.picks.items[2].detail, "suspended, HQ", "and the second's")

	for _, item in ipairs(stub.picks.items) do
		truthy(REX_ICONS[item.icon], "a known Rex icon: " .. tostring(item.icon))
		equal(item.icon, "clock", "the suspend icon")
	end

	equal(result.city, "/cities/one", "the city it listed")
	equal(result.output, "suspended: alpha, beta", "what gc printed")
	equal(#stub.layers, 0, "no pane on the screen")
	equal(stub.closed[#stub.closed], "block:probe", "the hidden block is closed")

	local run_block = stub.blocks[2]
	contains(
		run_block.options.command[3],
		'--city "$city" \'rig\' \'suspend\' \'alpha\' && "$gc" --city "$city" \'rig\' \'suspend\' \'beta\'',
		"both rigs, in that city"
	)
	equal(run_block.options.cwd, "/work/alpha", "runs in the pane's directory")
	equal(run_block.label, "gascity-probe", "a hidden block")
end)

test("rigs: resuming says resume", function()
	stub.pane_cwd = "/work/alpha"
	stub.format = {
		probe_answer({ "@@city|/cities/one", "@@rigs|" .. RIG_JSON }, 0),
		probe_answer({ "resumed" }, 0),
	}
	stub.json_value = { rigs = { { name = "beta", path = "/work/beta", suspended = true } } }
	stub.picked = { "beta" }

	local ok = run_rig("resume")
	truthy(ok, "no error")
	equal(stub.picks.title, "Resume which rigs?", "the question")
	for _, item in ipairs(stub.picks.items) do
		truthy(REX_ICONS[item.icon], "a known Rex icon: " .. tostring(item.icon))
		equal(item.icon, "plus", "the resume icon")
	end
	contains(stub.blocks[2].options.command[3], "'rig' 'resume' 'beta'", "resume, not suspend")
end)

test("rigs: one rig can be picked and sent on its own", function()
	stub.pane_cwd = "/work/alpha"
	stub.format = {
		probe_answer({ "@@city|/cities/one", "@@rigs|" .. RIG_JSON }, 0),
		probe_answer({ "ok" }, 0),
	}
	stub.json_value = { rigs = { { name = "alpha", path = "/work/alpha" } } }
	stub.picked = { "alpha" }

	run_rig("suspend")
	falsy(stub.blocks[2].options.command[3]:find(" && ", 1, true), "no chain for one rig")
end)

test("rigs: ticking nothing sends nothing", function()
	stub.pane_cwd = "/work/alpha"
	stub.format = probe_answer({ "@@city|/cities/one", "@@rigs|" .. RIG_JSON })
	stub.json_value = { rigs = { { name = "alpha" } } }
	stub.picked = {}

	local ok, result = run_rig("suspend")
	truthy(ok, "no error")
	equal(result, nil, "no result")
	equal(#stub.layers, 0, "no pane")
	equal(#stub.blocks, 1, "only the probe ran")
end)

test("rigs: cancelling sends nothing", function()
	stub.pane_cwd = "/work/alpha"
	stub.format = probe_answer({ "@@city|/cities/one", "@@rigs|" .. RIG_JSON })
	stub.json_value = { rigs = { { name = "alpha" } } }
	stub.picked = nil

	local ok, result = run_rig("suspend")
	truthy(ok, "no error")
	equal(result, nil, "no result")
	equal(#stub.layers, 0, "no pane")
end)

test("rigs: a city with no rigs is reported", function()
	stub.pane_cwd = "/work/alpha"
	stub.format = probe_answer({ "@@city|/cities/one", "@@rigs|{}" })
	stub.json_value = { rigs = {} }

	local ok, result = run_rig("suspend")
	falsy(ok, "reports an error")
	contains(tostring(result), "no rigs listed in /cities/one", "the reason")
end)

test("rigs: a machine that does not answer is reported", function()
	stub.pane_cwd = "/work/alpha"
	stub.block_error = "session not found"

	local ok, result = run_rig("suspend")
	falsy(ok, "reports an error")
	contains(tostring(result), "session not found", "the reason")
end)

test("rigs: named rigs skip the question and the probe", function()
	stub.pane_cwd = "/work/alpha"
	stub.format = probe_answer({ "suspended: alpha, beta" }, 0)
	local ok, result = run_rig("suspend", { rigs = "alpha, beta" })
	truthy(ok, "no error: " .. tostring(result))
	equal(stub.picks, nil, "did not ask")
	equal(#stub.blocks, 1, "one block, for the work itself")
	same(result.rigs, { "alpha", "beta" }, "both rigs")
	equal(result.city, nil, "no city named, so gc walks up")
	contains(
		stub.blocks[1].options.command[3],
		"\'rig\' \'suspend\' \'alpha\' && \"$gc\" \'rig\' \'suspend\' \'beta\'",
		"both, in order"
	)
end)

-- The server's Lua VM panics when gmatch iterates a temporary string and the
-- loop body allocates. A long list of names must split without that crash, so
-- named_rigs binds the list to a local first.
test("rigs: many named rigs survive allocation during iteration", function()
	local names = {}
	for i = 1, 200 do
		names[#names + 1] = "rig-" .. i
	end
	stub.format = probe_answer({ "suspended" }, 0)
	local ok, result = run_rig("suspend", { rigs = table.concat(names, ",") })
	truthy(ok, "no error: " .. tostring(result))
	equal(#result.rigs, 200, "every rig split")
	equal(result.rigs[1], "rig-1", "the first")
	equal(result.rigs[200], "rig-200", "and the last")
end)

test("rigs: a named city is used with named rigs", function()
	stub.pane_cwd = "/work/alpha"
	stub.format = probe_answer({ "resumed" }, 0)
	run_rig("resume", { rigs = "alpha", city = "/cities/two" })
	local started = os.time()
	local out, dir = run_script(stub.blocks[1].options.command[3])
	remove(dir)
	truthy(os.time() - started < 10, "the wrapped probe does not wait out its sleep")
	local rows = assert(codec.read(out))
	equal(rows.output, "[--city]\n[/cities/two]\n[rig]\n[resume]\n[alpha]", "the city and the rig")
	equal(rows.status, 0, "gc succeeded")
end)

test("rigs: gc failing is the action's error, in full", function()
	stub.pane_cwd = "/work/alpha"
	stub.format = probe_answer({ "gc rig suspend: no such rig alpha", "second line" }, 1)
	local ok, result = run_rig("suspend", { rigs = "alpha" })
	falsy(ok, "reports an error")
	equal(result, "gc rig suspend: no such rig alpha\nsecond line", "the whole error")
	truthy(stub.logged("error", "second line"), "the whole output is logged")
end)

test("rigs: a silent failure still reports the exit status", function()
	stub.pane_cwd = "/work/alpha"
	stub.format = probe_answer({}, 2)
	local ok, result = run_rig("suspend", { rigs = "alpha" })
	falsy(ok, "reports an error")
	contains(tostring(result), "status 2", "names the exit status")
end)

test("rigs: a command that never answers is reported", function()
	stub.pane_cwd = "/work/alpha"
	stub.format = "<<gascity-begin>>\nnothing yet"
	local ok, result = run_rig("suspend", { rigs = "alpha" })
	falsy(ok, "reports an error")
	contains(tostring(result), "did not answer", "the reason")
	equal(stub.closed[1], "block:probe", "the hidden block is closed anyway")
end)

-- Opening a rig -----------------------------------------------------------

local function run_open(args)
	actions.register(app_with({}))
	return pcall(
		stub.actions.gascity_rigs_open.run,
		{ block_id = "block:1", session_id = "session:1" },
		args or {}
	)
end

local function rigs_fixture(rigs)
	stub.pane_cwd = "/work/alpha"
	stub.format = probe_answer({ "@@city|/cities/one", "@@rigs|{}" }, 0)
	stub.json_value = { rigs = rigs }
end

test("rigs open: the picker lists the rigs and the pane gets the path", function()
	rigs_fixture({
		{ name = "alpha", path = "/work/alpha" },
		{ name = "beta", path = "/work/beta" },
	})
	stub.picked = "alpha"

	local ok, result = run_open()
	truthy(ok, "no error: " .. tostring(result))
	equal(stub.picks.title, "Open which rig?", "the question")
	equal(stub.picks.multiple, nil, "one rig at a time")
	equal(stub.picks.confirm, "Open", "the label")
	equal(stub.picks.items[1].subtitle, "/work/alpha", "the rig's path")

	local split = stub.splits[#stub.splits]
	equal(split.session_id, "session:1", "the pane's session")
	local block = split.layout.block
	equal(block.flavor, "com.superlogical.terminal.shell", "a terminal")
	equal(block.label, "gascity:alpha", "the label")
	equal(block.options.cwd, "/work/alpha", "the directory")
	equal(block.options.command, nil, "an interactive shell")
	equal(result.cwd, "/work/alpha", "the result names the path")
end)

test("rigs open: rig= skips the picker", function()
	rigs_fixture({
		{ name = "alpha", path = "/work/alpha" },
		{ name = "beta", path = "/work/beta" },
	})
	stub.picked = nil

	local ok, result = run_open({ rig = "beta" })
	truthy(ok, "no error: " .. tostring(result))
	equal(stub.pick_count, 0, "no question")
	equal(result.cwd, "/work/beta", "the rig's path")
end)

test("rigs open: an unknown name is an error and opens nothing", function()
	rigs_fixture({ { name = "alpha", path = "/work/alpha" } })
	local ok, result = run_open({ rig = "gamma" })
	falsy(ok, "reports an error")
	contains(tostring(result), "no rig named gamma", "the reason")
	equal(#stub.blocks, 1, "only the rig list was asked for")
end)

test("rigs open: no rigs is an error", function()
	rigs_fixture({})
	local ok, result = run_open()
	falsy(ok, "reports an error")
	contains(tostring(result), "no rigs listed", "the reason")
	equal(#stub.blocks, 1, "only the rig list was asked for")
end)

test("rigs open: a rig with no path is not offered", function()
	rigs_fixture({ { name = "alpha" }, { name = "beta", path = "/work/beta" } })
	stub.picked = "beta"
	local ok = run_open()
	truthy(ok, "no error")
	equal(#stub.picks.items, 1, "only the rig with a path")
	equal(stub.picks.items[1].title, "beta", "the one with a path")

	local ok_named, result = run_open({ rig = "alpha" })
	falsy(ok_named, "an unopenable rig is an error")
	contains(tostring(result), "has no path", "the reason")
end)

test("rigs open: no rig has a path, so no picker", function()
	rigs_fixture({ { name = "alpha" }, { name = "beta" } })
	local ok, result = run_open()
	falsy(ok, "reports an error")
	contains(tostring(result), "has a path", "the reason")
	equal(stub.pick_count, 0, "no question")
	equal(#stub.splits, 0, "nothing opened")
end)

test("rigs open: cancel is quiet", function()
	rigs_fixture({ { name = "alpha", path = "/work/alpha" } })
	stub.picked = nil
	local ok, result = run_open()
	truthy(ok, "no error: " .. tostring(result))
	equal(result, nil, "nothing opened")
	equal(#stub.logs, 0, "nothing logged")
	equal(#stub.blocks, 1, "only the rig list was asked for")
end)

test("rigs open: a tilde path is passed through", function()
	rigs_fixture({ { name = "alpha", path = "~/src/alpha" } })
	stub.picked = "alpha"
	local ok = run_open()
	truthy(ok, "no error")
	equal(stub.splits[#stub.splits].layout.block.options.cwd, "~/src/alpha", "byte for byte")
end)

test("rigs open: a picker failure that is not a cancel is logged", function()
	rigs_fixture({ { name = "alpha", path = "/work/alpha" } })
	stub.picked = nil
	stub.pick_why = "no ui"
	local ok, result = run_open()
	truthy(ok, "no error: " .. tostring(result))
	equal(result, nil, "nothing opened")
	truthy(stub.logged("warn", "gascity_rigs_open"), "the failure is logged")
end)

-- The status update -------------------------------------------------------

test("status: both live spellings of the pack's source match", function()
	truthy(status.is_this_pack("https://github.com/docbobo/rex-gascity//pack"), "//pack")
	truthy(status.is_this_pack("https://github.com/docbobo/rex-gascity//pack/"), "trailing slash")
	truthy(status.is_this_pack("https://github.com/docbobo/rex-gascity.git//pack"), ".git")
	truthy(status.is_this_pack("https://github.com/docbobo/rex-gascity/tree/main/pack"), "/tree/main/pack")
	truthy(status.is_this_pack("https://github.com/docbobo/rex-gascity/tree/main//pack"), "a doubled slash before pack")
	truthy(status.is_this_pack("https://github.com//docbobo/rex-gascity.git/tree/main//pack"), "repeated slashes with .git and tree")
	truthy(status.is_this_pack("github.com/docbobo/rex-gascity/tree/v2026.11.06/pack"), "no scheme, a tag")
	falsy(status.is_this_pack("https://github.com/gastownhall/gascity-packs/tree/main/gascity"), "another pack")
	falsy(status.is_this_pack("https://github.com/docbobo/rex-gascity//ui"), "another directory")
	falsy(status.is_this_pack("https://github.com/docbobo/rex-gascity-fork//pack"), "another repository")
	falsy(status.is_this_pack(nil), "no source")
end)

test("status: the override wins, then the first matching key in sorted order", function()
	local rex_pack = "https://github.com/docbobo/rex-gascity//pack"
	local other = "https://github.com/gastownhall/gascity-packs/tree/main/gascity"
	equal(status.binding({}, "mine"), "mine", "the override needs no import")
	equal(status.binding({ { key = "rex", source = rex_pack } }, nil), "rex", "one match")
	equal(
		status.binding({
			{ key = "zz", source = "https://github.com/docbobo/rex-gascity/tree/main/pack" },
			{ key = "aa", source = rex_pack },
		}, nil),
		"aa",
		"two matches"
	)
	equal(status.binding({ { key = "gc", source = other } }, nil), nil, "no match")
	equal(status.binding({ { key = "rex", source = rex_pack } }, ""), "rex", "an empty override is no override")
end)

test("status: the mail names the template, the command, and its target", function()
	local body = status.body("rex", "/tmp/rex.sock", "s1", "text")
	contains(body, "gc 'rex' status-update --template", "the template command")
	contains(
		body,
		"gc 'rex' status-update --server '/tmp/rex.sock' --session 's1' --display 'text'",
		"the command"
	)
end)

test("status: every value in the mail arrives as one word", function()
	local body = status.body("my pack;x", "/tmp/a b.sock", "s 1'x", "te'xt")
	local line = body:match("\n%s*(gc [^\n]*%-%-display [^\n]*)$")
	truthy(line, "the command line")
	local words = sh("set -- " .. line .. "; for w; do printf '[%s]\\n' \"$w\"; done")
	equal(
		words,
		"[gc]\n[my pack;x]\n[status-update]\n[--server]\n[/tmp/a b.sock]\n[--session]\n[s 1'x]\n[--display]\n[te'xt]\n",
		"the words"
	)
end)

test("status: the answer is read across wrapped rows", function()
	local found = status.parse(table.concat({
		"@@city|/cities/alp",
		"ha",
		"@@server|unix:///Users/me/Library/Application%2520Sup",
		"port/rex/server.sock",
		"@@config|0",
		"@@import|rex|https://github.com/docbobo/rex-ga",
		"scity//pack",
		"@@import|gc|https://github.com/gastownhall/gascity-packs/tree/main/gascity",
	}, "\n"))
	equal(found.city, "/cities/alpha", "the city")
	equal(found.server, "unix:///Users/me/Library/Application%20Support/rex/server.sock", "the server")
	equal(found.config_status, 0, "the lookup status")
	equal(#found.imports, 2, "two imports")
	equal(found.imports[1].key, "rex", "the first key")
	equal(found.imports[1].source, "https://github.com/docbobo/rex-gascity//pack", "its source")
	falsy(found.gc_missing, "gc was there")
end)

test("status: an import key that wraps into a field name keeps its source", function()
	local key = string.rep("a", 71) .. "city"
	local source = "https://github.com/docbobo/rex-gascity//pack"
	local found = status.parse(table.concat({
		"@@city|/cities/alpha",
		"@@server|unix:///tmp/rex.sock",
		"@@config|0",
		"@@import|" .. string.rep("a", 71),
		"city|" .. source,
	}, "\n"))
	equal(#found.imports, 1, "one import, not a city row")
	equal(found.imports[1].key, key, "the key keeps its wrapped tail")
	equal(found.imports[1].source, source, "the source is its own value")
	equal(status.binding(found.imports, nil), key, "the binding is found")
	equal(found.city, "/cities/alpha", "the city is not the import source")
end)

test("status: an empty server line is no server", function()
	local found = status.parse("@@city|-\n@@server|\n@@config|0")
	equal(found.city, nil, "no city")
	equal(found.server, nil, "no server")
end)

test("status: the reason the server could not be verified is read back", function()
	local found = status.parse("@@server|\n@@server_error|rex -S /tmp/x.sock failed (exit 3): no session")
	equal(found.server, nil, "no server")
	equal(found.server_error, "rex -S /tmp/x.sock failed (exit 3): no session", "the reason")
end)

-- A scratch directory with a fake gc and a fake rex in it.
--
-- The fake gc prints the fixture for `config show --json`, or fails like a
-- broken city.toml when FAKE_GC_FAIL is set. The fake rex succeeds only for
-- a read-only check (--autostart=false) of session s1. Its `home --json`
-- reports /tmp/home.sock on this machine by default; FAKE_REX_HOME switches
-- it to a remote endpoint (remote), no endpoint (none), or a failure (fail).
-- Its `whoami --json` names /tmp/discovered.sock, the legacy fallback.
local function probe_tools()
	local dir = text.trim(sh('mktemp -d "${TMPDIR:-/tmp}/gascity-status-test.XXXXXX"'))
	write_file(dir .. "/gc", table.concat({
		"#!/bin/sh",
		'printf "%s\\n" "$*" > gc.args',
		'case " $* " in *" config show --json "*) ;; *) exit 9 ;; esac',
		'if [ -n "${FAKE_GC_FAIL:-}" ]; then printf "bad city.toml\\nline two\\n" >&2; exit 1; fi',
		'cat "$FIXTURE"',
	}, "\n") .. "\n")
	write_file(dir .. "/rex", table.concat({
		"#!/bin/sh",
		'printf "%s\\n" "$*" >> rex.args',
		'case " $* " in *" --autostart=false "*) ;; *) exit 8 ;; esac',
		'case " $* " in *" home --json "*)',
		'\tcase "${FAKE_REX_HOME:-local}" in',
		'\t\tlocal) printf \'{\\n  "home": {"endpoint": "/tmp/home.sock", "this_machine": true}\\n}\\n\'; exit 0 ;;',
		'\t\tremote) printf \'{\\n  "home": {"endpoint": "/tmp/remote.sock", "this_machine": false}\\n}\\n\'; exit 0 ;;',
		'\t\tnone) printf \'{\\n  "home": {}\\n}\\n\'; exit 0 ;;',
		'\t\tfail) printf \'home unavailable\\n\' >&2; exit 4 ;;',
		'\tesac ;;',
		'esac',
		'case " $* " in *" whoami --json "*) printf \'{\\n  "endpoint": "/tmp/discovered.sock",\\n  "pid": 1\\n}\\n\'; exit 0 ;; esac',
		'case " $* " in *" session.list_blocks "*) ;; *) exit 3 ;; esac',
		'case " $* " in *" -s s1 "*) exit 0 ;; esac',
		"exit 3",
	}, "\n") .. "\n")
	sh("chmod +x " .. text.quote(dir .. "/gc") .. " " .. text.quote(dir .. "/rex"))
	return dir
end

-- Runs a probe script the way the hidden block does: /bin/sh, in `dir`, with
-- `dir` first on PATH and only the environment named in `env`. A last line
-- shows whether the script ran to its end.
-- The fixture by its absolute path, since the probe runs in another directory.
local function fixture_path(name)
	local path = fixture .. "/" .. name
	if path:sub(1, 1) ~= "/" then
		path = text.trim(sh("pwd")) .. "/" .. path
	end
	return path
end

-- A PATH with the utilities the probe runs and no rex, for the test that a
-- missing rex is reported. The normal PATH includes /usr/bin:/bin, where a
-- host rex would make a removed fixture look present.
local function tools_only_path(dir)
	local tools = dir .. "/tools"
	sh("mkdir -p " .. text.quote(tools))
	for _, name in ipairs({ "awk", "cat", "mktemp", "rm", "tr" }) do
		local resolved = text.trim(sh("command -v " .. name .. " 2>/dev/null || true"))
		if resolved ~= "" then
			sh("ln -sf " .. text.quote(resolved) .. " " .. text.quote(tools .. "/" .. name))
		end
	end
	return dir .. ":" .. tools
end

local function run_probe(script, dir, env, path)
	-- codec.wrap puts the shell escape function before every probe. The hidden
	-- block wraps too, so the direct run here does the same.
	write_file(dir .. "/probe.sh", codec.SHELL_ESCAPE .. "\n" .. script .. "\nprintf 'END\\n'\n")
	return sh(
		"cd " .. text.quote(dir) .. " && env -i HOME=\"$HOME\" PATH=" .. text.quote(path or (dir .. ":/usr/bin:/bin"))
			.. " FIXTURE=" .. text.quote(fixture_path("config-show.json"))
			.. " " .. (env or "")
			.. " /bin/sh probe.sh 2>/dev/null"
	)
end

test("status: the probe lists only the top-level imports", function()
	local dir = probe_tools()
	local output = run_probe(status.script(config.resolve(nil), "/cities/named", "s1"), dir)
	local args = sh("cat " .. text.quote(dir .. "/gc.args"))
	remove(dir)
	equal(args, "--city /cities/named config show --json\n", "the named city is passed to gc")
	contains(output, "@@city|/cities/alpha\n", "the city gc read")
	contains(output, "@@config|0\n", "the lookup succeeded")
	contains(output, "@@import|gc|https://github.com/gastownhall/gascity-packs/tree/main/gascity\n", "gc")
	contains(output, "@@import|rex|https://github.com/docbobo/rex-gascity//pack\n", "rex")
	falsy(output:find("rig-rex", 1, true), "no rig-level import")
	falsy(output:find("roles", 1, true), "no default rig import")
	local _, count = output:gsub("@@import|", "")
	equal(count, 2, "two imports")
	contains(output, "END", "the script ran to its end")
end)

test("status: without a named city, gc finds it from the pane's directory", function()
	local script = status.script(config.resolve(nil), nil, "s1")
	local dir = probe_tools()
	local output = run_probe(script, dir)
	local args = sh("cat " .. text.quote(dir .. "/gc.args"))
	remove(dir)
	equal(args, "config show --json\n", "gc gets no --city")
	contains(output, "@@city|/cities/alpha\n", "the city gc found")
end)

test("status: the probe verifies the server without starting one", function()
	local script = status.script(config.resolve(nil), "/cities/alpha", "s1")

	local dir = probe_tools()
	local owned = run_probe(script, dir, "REX_SERVER=/tmp/other.sock")
	local foreign = run_probe(status.script(config.resolve(nil), "/cities/alpha", "s2"), dir, "REX_SERVER=/tmp/other.sock")
	local unset = run_probe(script, dir)
	remove(dir)
	contains(owned, "@@server|/tmp/other.sock\n", "the server that owns s1")
	falsy(owned:find("@@server_error|", 1, true), "no reason when the server answers")
	contains(foreign, "@@server|\n", "a server that does not own s2")
	contains(foreign, "@@server_error|", "a server that did not answer is a reason")
	contains(foreign, "/tmp/other.sock", "the reason names the address")
	contains(foreign, "exit 3", "and the CLI's exit status")
	contains(foreign, "rex home endpoint", "the home attempt is named")
	contains(foreign, "whoami endpoint", "the whoami attempt is named")
	contains(unset, "@@server|/tmp/home.sock\n", "without REX_SERVER, rex home reports the endpoint that owns s1")
	falsy(unset:find("@@server_error|", 1, true), "and needs no reason")
end)

test("status: REX_SERVER is the first server candidate", function()
	local dir = probe_tools()
	local output = run_probe(status.script(config.resolve(nil), "/cities/alpha", "s1"), dir, "REX_SERVER=/tmp/other.sock")
	local calls = sh("cat " .. text.quote(dir .. "/rex.args"))
	remove(dir)
	contains(output, "@@server|/tmp/other.sock\n", "REX_SERVER owns the session")
	falsy(output:find("@@server_error|", 1, true), "no reason")
	falsy(calls:find("home --json", 1, true), "home is not asked when REX_SERVER answers")
	falsy(calls:find("whoami --json", 1, true), "whoami is not asked either")
end)

test("status: without REX_SERVER, a home endpoint on this machine is used", function()
	local dir = probe_tools()
	local output = run_probe(status.script(config.resolve(nil), "/cities/alpha", "s1"), dir, "FAKE_REX_HOME=local")
	local calls = sh("cat " .. text.quote(dir .. "/rex.args"))
	remove(dir)
	contains(output, "@@server|/tmp/home.sock\n", "home.endpoint owns the session")
	falsy(output:find("@@server_error|", 1, true), "no reason")
	contains(calls, "home --json", "home was asked")
	falsy(calls:find("whoami --json", 1, true), "whoami was not needed")
end)

test("status: a remote home endpoint falls back to whoami", function()
	local dir = probe_tools()
	local output = run_probe(status.script(config.resolve(nil), "/cities/alpha", "s1"), dir, "FAKE_REX_HOME=remote")
	local calls = sh("cat " .. text.quote(dir .. "/rex.args"))
	remove(dir)
	contains(output, "@@server|/tmp/discovered.sock\n", "whoami's endpoint owns the session")
	falsy(output:find("@@server|/tmp/remote.sock", 1, true), "the remote home endpoint is not used")
	falsy(output:find("@@server_error|", 1, true), "no reason once whoami answers")
	contains(calls, "home --json", "home was asked")
	contains(calls, "whoami --json", "and whoami was the fallback")
end)

test("status: no rex at all is a reason that names the search", function()
	local dir = probe_tools()
	sh("rm " .. text.quote(dir .. "/rex"))
	local output = run_probe(status.script(config.resolve(nil), "/cities/alpha", "s1"), dir, nil, tools_only_path(dir))
	remove(dir)
	contains(output, "@@server|\n", "no server")
	contains(output, "@@server_error|no rex on PATH and none in REX_BIN_DIR", "the search is named")
	contains(output, "END", "the script ran to its end")
end)

test("status: a discovered endpoint that does not own the session is a reason", function()
	local dir = probe_tools()
	local output = run_probe(status.script(config.resolve(nil), "/cities/alpha", "s2"), dir)
	remove(dir)
	contains(output, "@@server|\n", "no server")
	contains(output, "@@server_error|", "the reason row")
	contains(output, "/tmp/home.sock", "the home endpoint")
	contains(output, "exit 3", "and the CLI's exit status")
	contains(output, "END", "the script ran to its end")
end)

test("status: a failed config show reports its status and stderr", function()
	local dir = probe_tools()
	local output = run_probe(status.script(config.resolve(nil), "/cities/alpha", "s1"), dir, "FAKE_GC_FAIL=1")
	remove(dir)
	contains(output, "@@config|1\n", "the status")
	contains(output, "@@error|bad city.toml line two", "stderr on one line")
	falsy(output:find("@@import|", 1, true), "no imports")
	contains(output, "END", "the script ran to its end")
end)

test("status: no gc says so and still reaches the end", function()
	local dir = probe_tools()
	local settings = config.resolve(nil)
	settings.gc_bin = "/nowhere/gc"
	local output = run_probe(status.script(settings, "/cities/alpha", "s1"), dir)
	remove(dir)
	contains(output, "@@gc|missing\n", "gc is missing")
	falsy(output:find("@@config|", 1, true), "no lookup")
	contains(output, "END", "the script ran to its end")
end)

test("status: pack_binding skips the import lookup, not the server check or the gc check", function()
	local settings = config.resolve(nil)
	settings.pack_binding = "mine"
	local script = status.script(settings, nil, "s1")

	local dir = probe_tools()
	local found = run_probe(script, dir, "REX_SERVER=/tmp/other.sock")
	settings.gc_bin = "/nowhere/gc"
	local missing = run_probe(status.script(settings, nil, "s1"), dir, "REX_SERVER=/tmp/other.sock")
	remove(dir)
	falsy(found:find("@@gc|", 1, true), "gc is there")
	falsy(found:find("@@config|", 1, true), "no status row from the city lookup")
	falsy(found:find("@@error|", 1, true), "no error row from the city lookup")
	falsy(found:find("@@import|", 1, true), "no import lookup")
	contains(found, "@@city|/cities/alpha\n", "the city is still resolved")
	contains(missing, "@@server|/tmp/other.sock\n", "the server is still checked")
	contains(missing, "@@gc|missing\n", "a missing gc is still reported")
	falsy(missing:find("@@config|", 1, true), "no lookup without gc")
	contains(missing, "END", "the script ran to its end")
end)

test("status: the lookup keeps its files in a private directory and removes it", function()
	local script = status.script(config.resolve(nil), "/cities/alpha", "s1")

	local dir = probe_tools()
	sh("mkdir " .. text.quote(dir .. "/tmp"))
	local tmpdir = "TMPDIR=" .. text.quote(dir .. "/tmp")
	local passed = run_probe(script, dir, tmpdir)
	local left_after_pass = sh("ls -A " .. text.quote(dir .. "/tmp"))
	local failed = run_probe(script, dir, tmpdir .. " FAKE_GC_FAIL=1")
	local left_after_fail = sh("ls -A " .. text.quote(dir .. "/tmp"))
	local no_dir = run_probe(script, dir, "TMPDIR=" .. text.quote(dir .. "/missing"))
	remove(dir)
	contains(passed, "@@config|0\n", "the lookup ran")
	equal(left_after_pass, "", "nothing left after a lookup that passed")
	contains(failed, "@@error|bad city.toml line two", "stderr was read from the private directory")
	equal(left_after_fail, "", "nothing left after a lookup that failed")
	contains(no_dir, "@@config|1\n", "no directory is a failed lookup")
	contains(no_dir, "@@error|cannot make a temporary directory\n", "and says why")
	falsy(no_dir:find("@@import|", 1, true), "no imports")
	contains(no_dir, "END", "the script ran to its end")
end)

test("status: a value that holds the probe's end marker survives", function()
	local server = "unix:///tmp/a<<gascity-end.sock"
	local dir = probe_tools()
	local output = run_probe(
		status.script(config.resolve(nil), "/cities/alpha", "s1"),
		dir,
		"REX_SERVER=" .. text.quote(server)
	)
	remove(dir)

	-- The terminal shows the writer's rows between the probe's markers.
	stub.format = probe_answer({ output })
	local answer = assert(probe.run({ session_id = "s1" }, "true"))
	local found = status.parse(answer.output)
	equal(found.server, server, "the whole server comes back")
	equal(#found.imports, 2, "the imports after it survive")
end)

-- Writes a `gc config show --json` answer into the scratch directory and
-- returns its path, so a probe can run against a value the checked-in
-- fixture does not hold.
local function probe_fixture(dir, json)
	local path = dir .. "/fixture.json"
	write_file(path, json)
	return path
end

test("status: an import key that holds a pipe keeps its own value", function()
	local dir = probe_tools()
	local path = probe_fixture(
		dir,
		'{"city_path":"/cities/alpha","config":{"Imports":{"custom|name":{"Source":"https://github.com/docbobo/rex-gascity//pack"}}}}'
	)
	local output = run_probe(
		status.script(config.resolve(nil), "/cities/alpha", "s1"),
		dir,
		"FIXTURE=" .. text.quote(path)
	)
	remove(dir)
	local found = status.parse((output:gsub("END\n$", "")))
	equal(#found.imports, 1, "one import")
	equal(found.imports[1].key, "custom|name", "the key comes back whole")
	equal(found.imports[1].source, "https://github.com/docbobo/rex-gascity//pack", "the source is its own value")
	equal(status.binding(found.imports, nil), "custom|name", "the binding is found")
end)

test("status: a JSON escape in a value is decoded", function()
	local dir = probe_tools()
	local path = probe_fixture(
		dir,
		'{"city_path":"/cities/city\\"literal\\u003cb","config":{"Imports":{"rex":{"Source":"https://github.com/docbobo/rex-gascity//pack"}}}}'
	)
	local output = run_probe(
		status.script(config.resolve(nil), "/cities/alpha", "s1"),
		dir,
		"FIXTURE=" .. text.quote(path)
	)
	remove(dir)
	local found = status.parse(output)
	equal(found.city, '/cities/city"literal<b', "the quote and the code point come back")
	equal(#found.imports, 1, "the import is still read")
	equal(found.imports[1].key, "rex", "its key")
end)

test("status: rex is found in REX_BIN_DIR when it is not on PATH", function()
	local dir = probe_tools()
	sh("rm " .. text.quote(dir .. "/rex"))
	local bin = dir .. "/bin dir"
	sh("mkdir " .. text.quote(bin))
	write_file(bin .. "/rex", "#!/bin/sh\ncase \" $* \" in *\" -s s1 \"*) exit 0 ;; esac\nexit 3\n")
	sh("chmod +x " .. text.quote(bin .. "/rex"))
	local script = status.script(config.resolve(nil), "/cities/alpha", "s1")
	local found = run_probe(script, dir, "REX_SERVER=/tmp/other.sock REX_BIN_DIR=" .. text.quote(bin))
	local absent = run_probe(script, dir, "REX_SERVER=/tmp/other.sock", tools_only_path(dir))
	remove(dir)
	contains(found, "@@server|/tmp/other.sock\n", "the fallback finds rex")
	contains(absent, "@@server|\n", "no rex anywhere is no server")
	contains(absent, "no rex on PATH and none in REX_BIN_DIR", "and says that no rex was found")
	contains(absent, "/tmp/other.sock", "the reason names the address")
	contains(absent, "END", "the script ran to its end")
end)

test("status: the app's rex is used before a rex on PATH", function()
	local dir = probe_tools()
	-- An older rex on PATH, as an install without the app's binary leaves it.
	write_file(dir .. "/rex", "#!/bin/sh\nprintf 'unknown flag: --autostart\\n' >&2\nexit 2\n")
	sh("chmod +x " .. text.quote(dir .. "/rex"))
	local bin = dir .. "/bin dir"
	sh("mkdir " .. text.quote(bin))
	write_file(bin .. "/rex", "#!/bin/sh\ncase \" $* \" in *\" -s s1 \"*) exit 0 ;; esac\nexit 3\n")
	sh("chmod +x " .. text.quote(bin .. "/rex"))
	local script = status.script(config.resolve(nil), "/cities/alpha", "s1")
	local app = run_probe(script, dir, "REX_SERVER=/tmp/other.sock REX_BIN_DIR=" .. text.quote(bin))
	local path_only = run_probe(script, dir, "REX_SERVER=/tmp/other.sock")
	remove(dir)
	contains(app, "@@server|/tmp/other.sock\n", "the app's rex answers")
	contains(path_only, "@@server|\n", "a rex on PATH that fails is no server")
	contains(path_only, "unknown flag: --autostart", "the CLI's reason is named")
	contains(path_only, "/tmp/other.sock", "the address is named")
end)

test("status: a session the server does not list names the CLI reason", function()
	local dir = probe_tools()
	local output = run_probe(status.script(config.resolve(nil), "/cities/alpha", "s2"), dir, "REX_SERVER=/tmp/other.sock")
	remove(dir)
	contains(output, "@@server|\n", "no server")
	contains(output, "@@server_error|", "the reason row")
	contains(output, "/tmp/other.sock", "the address")
	contains(output, "exit 3", "the exit status")
	contains(output, "END", "the script ran to its end")
end)

test("status: a percent, a tab, a newline, and a carriage return survive", function()
	local dir = probe_tools()
	local path = probe_fixture(
		dir,
		'{"city_path":"/cities/a\\tb","config":{"Imports":{"rex":{"Source":"https://github.com/docbobo/rex-gascity//pack"}}}}'
	)
	local server = "unix:///tmp/a%0Ab\nc\rd\te"
	local output = run_probe(
		status.script(config.resolve(nil), "/cities/alpha", "s1"),
		dir,
		"FIXTURE=" .. text.quote(path) .. " REX_SERVER=" .. text.quote(server)
	)
	remove(dir)
	local found = status.parse((output:gsub("END\n$", "")))
	equal(found.city, "/cities/a\tb", "a tab from the JSON comes back")
	equal(found.server, server, "the percent, newline, tab, and carriage return come back")
end)

test("status: the filter round-trips every escaped character", function()
	local dir = probe_tools()
	local city = "a%b@c<d|e\tf\ng\rh"
	local path = probe_fixture(
		dir,
		'{"city_path":"a%b@c\\u003cd|e\\tf\\ng\\rh","config":{"Imports":{"rex":{"Source":"https://github.com/docbobo/rex-gascity//pack"}}}}'
	)
	local output = run_probe(
		status.script(config.resolve(nil), "/cities/alpha", "s1"),
		dir,
		"FIXTURE=" .. text.quote(path)
	)
	remove(dir)
	local body = (output:gsub("END\n$", ""))
	local found = status.parse(body)
	equal(found.city, city, "the city round-trips every escaped character")
	local rows = assert(codec.rows(body, { "city" }, { marker_only = true }))
	equal(codec.value(rows[1]), city, "the raw row decodes byte-for-byte")
end)

test("status: the filter's encoder matches codec's awk encoder", function()
	local dir = probe_tools()
	local city = "a/b%c@d<e|f\tg\nh\ri"
	local path = probe_fixture(
		dir,
		'{"city_path":"a/b%c@d\\u003ce|f\\tg\\nh\\ri","config":{"Imports":{"rex":{"Source":"https://github.com/docbobo/rex-gascity//pack"}}}}'
	)
	local output = run_probe(
		status.script(config.resolve(nil), "/cities/alpha", "s1"),
		dir,
		"FIXTURE=" .. text.quote(path)
	)
	remove(dir)
	local actual = output:match("@@city|([^\n]*)")
	falsy(actual == nil, "the filter printed a city row")
	local expected_out = run_wrapped(codec.wrap(codec.emit("city", text.quote(city))))
	local expected = expected_out:match("@@city|([^\n]*)")
	falsy(expected == nil, "the shell encoder printed a city row")
	equal(actual, expected, "the filter's bytes match codec.AWK_ENCODE's bytes")
end)

test("status: a filter that fails is a probe error, not an empty lookup", function()
	local script = status.script(config.resolve(nil), "/cities/alpha", "s1")
	local dir = probe_tools()
	write_file(dir .. "/awk", "#!/bin/sh\necho 'awk: boom' >&2\nexit 2\n")
	sh("chmod +x " .. text.quote(dir .. "/awk"))
	sh("mkdir " .. text.quote(dir .. "/tmp"))
	local output = run_probe(script, dir, "TMPDIR=" .. text.quote(dir .. "/tmp"))
	local left = sh("ls -A " .. text.quote(dir .. "/tmp"))
	remove(dir)
	contains(output, "@@config|0\n", "the lookup itself succeeded")
	contains(output, "@@error|the config filter failed", "the filter failure has its own error")
	falsy(output:find("@@import|", 1, true), "no imports")
	contains(output, "END", "the script ran to its end")
	equal(left, "", "the private directory was removed")
end)

test("status: ask returns the filter error and no answer", function()
	stub.format = probe_answer({ "@@config|0", "@@error|the config filter failed" })
	local answer, why = status.ask(config.resolve(nil), { session_id = "s1" }, {})
	equal(answer, nil, "no answer")
	equal(why, "the config filter failed", "the reason")
end)

test("status: a wrapped import source may hold the row separator", function()
	local found = status.parse(table.concat({
		"@@config|0",
		"@@import|rex|https://github.com/docbobo/rex-gascity/tree/release%40%40sta",
		"ble/pack",
	}, "\n"))
	equal(#found.imports, 1, "one import")
	equal(
		found.imports[1].source,
		"https://github.com/docbobo/rex-gascity/tree/release@@stable/pack",
		"the @ signs come back"
	)
	equal(status.binding(found.imports, nil), "rex", "the binding is found")
end)

test("status: a percent sign in a value is not read as an escape", function()
	local found = status.parse("@@server|unix:///tmp/a%2540.sock")
	equal(found.server, "unix:///tmp/a%40.sock", "the percent comes back")
end)

test("status: a value may hold the probe's end marker", function()
	local found = status.parse(
		"@@server|unix:///tmp/a%3C%3Cgascity-end.sock\n@@import|rex|https://github.com/docbobo/rex-gascity//pack"
	)
	equal(found.server, "unix:///tmp/a<<gascity-end.sock", "the < signs come back")
	equal(status.binding(found.imports, nil), "rex", "the next row is read")
end)

-- The status update action -------------------------------------------------

local REX_PACK = "https://github.com/docbobo/rex-gascity//pack"

-- Runs the action with a spy in place of send.message. Returns ok, the result,
-- and the messages it sent.
local function run_status(args, settings)
	local sent = {}
	local app = app_with({
		send = {
			message = function(_, _, message)
				sent[#sent + 1] = message
				return "layer:1", nil, message.subject
			end,
		},
	})
	for key, value in pairs(settings or {}) do
		app.config[key] = value
	end
	actions.register(app)
	local ok, result = pcall(
		stub.actions.gascity_status_update.run,
		{ block_id = "block:1", session_id = "s1" },
		args or {}
	)
	return ok, result, sent
end

test("status action: it is registered with a title, an icon, and optional arguments", function()
	run_status({})
	local definition = stub.actions.gascity_status_update
	truthy(definition, "registered")
	equal(definition.title, "Gas City: Ask the Mayor for a Status Update…", "title")
	equal(definition.args.city, "string?", "city")
	equal(definition.args.display, "string?", "display")
end)

test("status action: without a city argument it asks and uses the chosen city", function()
	stub.pane_cwd = "/work/nowhere"
	stub.format = {
		probe_answer({ '@@cities|{"cities":[{"name":"one","path":"/cities/one"},{"name":"two","path":"/cities/two"}]}' }),
		probe_answer({ "@@city|/cities/two", "@@server|/tmp/rex.sock", "@@config|0", "@@import|rex|" .. REX_PACK }),
	}
	stub.json_value = { cities = {
		{ name = "one", path = "/cities/one" },
		{ name = "two", path = "/cities/two" },
	} }
	stub.picked = "/cities/two"
	local ok, result, sent = run_status({})
	truthy(ok, "no error: " .. tostring(result))
	truthy(stub.picks ~= nil, "asked")
	equal(stub.picks.title, "Which city?", "the question")
	equal(#stub.picks.items, 2, "both cities")
	equal(result.city, "/cities/two", "the chosen city")
	contains(stub.blocks[2].options.command[3], "city='/cities/two'", "the probe checks the chosen city")
	equal(sent[1].city, "/cities/two", "the mail names the chosen city")
end)

test("status action: it mails the mayor the command, the session, the server, and the display", function()
	stub.format = probe_answer({ "@@city|/cities/alpha", "@@server|/tmp/rex.sock", "@@config|0", "@@import|rex|" .. REX_PACK })
	local ok, result, sent = run_status({ city = "/cities/alpha" })
	truthy(ok, "no error: " .. tostring(result))
	equal(#sent, 1, "one mail")
	equal(sent[1].subject, "Status update requested", "the subject")
	equal(sent[1].city, "/cities/alpha", "the city")
	contains(sent[1].body, "gc 'rex' status-update --template", "the template")
	contains(sent[1].body, "--server '/tmp/rex.sock' --session 's1' --display 'text'", "the target")
	equal(result.binding, "rex", "binding")
	equal(result.server, "/tmp/rex.sock", "server")
	equal(result.session_id, "s1", "session")
	equal(result.display, "text", "display")
	equal(#stub.layers, 0, "the action opens no pane of its own")
	contains(stub.blocks[1].options.command[3], "-s 's1'", "the probe checks this session")
end)

test("status action: a non-default server is the one named", function()
	stub.format = probe_answer({ "@@city|/cities/alpha", "@@server|/tmp/other.sock", "@@config|0", "@@import|rex|" .. REX_PACK })
	local ok, result, sent = run_status({ city = "/cities/alpha" })
	truthy(ok, "no error: " .. tostring(result))
	contains(sent[1].body, "--server '/tmp/other.sock'", "the other server")
end)

test("status action: the display comes from the argument, then the setting", function()
	stub.format = probe_answer({ "@@city|-", "@@server|S", "@@config|0", "@@import|rex|" .. REX_PACK })
	local _, _, sent = run_status({ city = "/c", display = "markdown" }, { status_display = "other" })
	contains(sent[1].body, "--display 'markdown'", "the argument")
	stub.reset()
	stub.format = probe_answer({ "@@city|-", "@@server|S", "@@config|0", "@@import|rex|" .. REX_PACK })
	_, _, sent = run_status({ city = "/c" }, { status_display = "other" })
	contains(sent[1].body, "--display 'other'", "the setting")
end)

test("status action: pack_binding names the binding with no import", function()
	stub.format = probe_answer({ "@@city|-", "@@server|S" })
	local ok, result, sent = run_status({ city = "/c" }, { pack_binding = "mine" })
	truthy(ok, "no error: " .. tostring(result))
	contains(sent[1].body, "gc 'mine' status-update", "the override")
	local script = stub.blocks[1].options.command[3]
	contains(script, "grep '^@@city|'", "the city-only lookup")
	falsy(script:find("@@config|", 1, true), "no import lookup")
end)

test("status action: pack_binding does not skip the gc check, and no mail goes", function()
	stub.format = probe_answer({ "@@server|/tmp/rex.sock", "@@gc|missing" })
	local ok, err, sent = run_status({ city = "/c" }, { pack_binding = "mine" })
	falsy(ok, "an error")
	contains(err, "gc is not on this machine", "the gc.guard message")
	equal(#sent, 0, "no mail")
	contains(stub.blocks[1].options.command[3], "has_gc", "the probe checks gc")
end)

test("status action: a city without the pack is told how to fix it, and no mail goes", function()
	stub.format = probe_answer({
		"@@city|/cities/alpha",
		"@@server|S",
		"@@config|0",
		"@@import|gc|https://github.com/gastownhall/gascity-packs/tree/main/gascity",
	})
	local ok, err, sent = run_status({ city = "alpha" }, { file = "/home/me/.config/rex/gascity.lua" })
	falsy(ok, "an error")
	equal(
		err,
		"alpha does not import the rex-gascity pack. Import it (docs/rex-runtime-pack.md), or set pack_binding in /home/me/.config/rex/gascity.lua",
		"the error"
	)
	equal(#sent, 0, "no mail")
end)

test("status action: a failed config show is named as that, and no mail goes", function()
	stub.format = probe_answer({ "@@city|/cities/alpha", "@@server|S", "@@config|1", "@@error|bad city.toml" })
	local ok, err, sent = run_status({ city = "alpha" })
	falsy(ok, "an error")
	equal(err, "gc config show failed for alpha (exit 1): bad city.toml", "the error")
	equal(#sent, 0, "no mail")
end)

test("status action: no gc on the machine is named, and no mail goes", function()
	stub.format = probe_answer({ "@@city|/cities/alpha", "@@server|S", "@@gc|missing" })
	local ok, err, sent = run_status({ city = "alpha" })
	falsy(ok, "an error")
	contains(err, "gc is not on this machine", "the gc.guard message")
	equal(#sent, 0, "no mail")
end)

test("status action: an unverified server is an error, and no mail goes", function()
	stub.format = probe_answer({ "@@city|/cities/alpha", "@@server|", "@@config|0", "@@import|rex|" .. REX_PACK })
	local ok, err, sent = run_status({ city = "alpha" })
	falsy(ok, "an error")
	equal(err, "could not find the Rex server that owns session s1", "the error")
	equal(#sent, 0, "no mail")
end)

test("status action: an unverified server names the CLI reason and the address", function()
	stub.format = probe_answer({
		"@@city|/cities/alpha",
		"@@server|",
		"@@server_error|rex -S /tmp/other.sock api call session.list_blocks failed (exit 3): no such session",
		"@@config|0",
		"@@import|rex|" .. REX_PACK,
	})
	local ok, err, sent = run_status({ city = "alpha" })
	falsy(ok, "an error")
	contains(err, "could not find the Rex server that owns session s1", "the session")
	contains(err, "/tmp/other.sock", "the address")
	contains(err, "exit 3", "the CLI's exit status")
	contains(err, "no such session", "the CLI's reason")
	equal(#sent, 0, "no mail")
end)

test("status action: a machine that does not answer is an error, and no mail goes", function()
	stub.format = "nothing yet"
	local ok, err, sent = run_status({ city = "alpha" })
	falsy(ok, "an error")
	equal(err, "the machine did not answer in time", "the probe's reason")
	equal(#sent, 0, "no mail")
end)

-- The dashboard action -----------------------------------------------------

-- Runs the action against the stub. Returns ok and the result or error.
local function run_dashboard(settings)
	local app = app_with({})
	for key, value in pairs(settings or {}) do
		app.config[key] = value
	end
	actions.register(app)
	return pcall(
		stub.actions.gascity_dashboard.run,
		{ block_id = "block:1", session_id = "s1" }
	)
end

test("dashboard action: it is registered with a title, an icon, and no arguments", function()
	actions.register(app_with({}))
	local definition = stub.actions.gascity_dashboard
	truthy(definition, "registered")
	equal(definition.title, "Gas City: Open the Workstream Dashboard", "title")
	truthy(definition.keywords and definition.keywords:find("dashboard", 1, true) ~= nil, "keywords")
	falsy(definition.args, "no arguments")

	stub.picked = nil
	pcall(stub.actions.gascity_menu.run, { block_id = "block:1", session_id = "s1" })
	truthy(stub.picks ~= nil, "the menu lists it")
	local item
	for _, entry in ipairs(stub.picks.items) do
		if entry.title == "Open the Workstream Dashboard" then
			item = entry
		end
	end
	truthy(item, "the menu entry")
	truthy(REX_ICONS[item.icon], "a known Rex icon: " .. tostring(item.icon))
end)

test("dashboard action: the split uses the pane directory, the terminal flavor, and a kept-open command", function()
	stub.pane_cwd = "/work/alpha"
	stub.format = probe_answer({ "@@city|/cities/one", "@@config|0", "@@import|rex|" .. REX_PACK })
	local ok, result = run_dashboard()
	truthy(ok, "no error: " .. tostring(result))
	equal(result.cwd, "/work/alpha", "cwd")
	equal(result.binding, "rex", "binding")
	equal(result.block_id, "block:probe", "block")
	equal(#stub.splits, 1, "one split")
	local split = stub.splits[1]
	equal(split.session_id, "s1", "the action's session")
	equal(split.anchor_id, "block:1", "anchored to the action's block")
	equal(split.focus, true, "focused")
	local block = split.layout.block
	equal(block.flavor, "com.superlogical.terminal.shell", "flavor")
	equal(block.options.cwd, "/work/alpha", "the pane's directory")
	equal(block.options.command[1], "/bin/sh", "the shell doing the work")
	equal(block.options.command[2], "-c", "the shell runs a script")
	contains(block.options.command[3], "'rex' 'dashboard'", "the command")
	equal(block.options.exit.on_completion, false, "the pane stays open")
	truthy(stub.logged("info", "dashboard"), "one info line")
end)

test("dashboard action: a foreign import key is the binding", function()
	stub.pane_cwd = "/work/alpha"
	stub.format = probe_answer({ "@@city|/cities/one", "@@config|0", "@@import|gascity|" .. REX_PACK })
	local ok, result = run_dashboard()
	truthy(ok, "no error: " .. tostring(result))
	equal(result.binding, "gascity", "binding")
	contains(stub.splits[1].layout.block.options.command[3], "'gascity' 'dashboard'", "the command")
end)

test("dashboard action: pack_binding wins over the imports and skips the lookup", function()
	stub.pane_cwd = "/work/alpha"
	stub.format = probe_answer({ "@@city|/cities/one" })
	local ok, result = run_dashboard({ pack_binding = "mine" })
	truthy(ok, "no error: " .. tostring(result))
	equal(result.binding, "mine", "binding")
	contains(stub.splits[1].layout.block.options.command[3], "'mine' 'dashboard'", "the command")
	local script = stub.blocks[1].options.command[3]
	contains(script, "grep '^@@city|'", "the city-only lookup")
	falsy(script:find("@@config|", 1, true), "no import lookup")
end)

test("dashboard action: a missing gc is the gc.MISSING error and no split", function()
	stub.pane_cwd = "/work/alpha"
	stub.format = probe_answer({ "@@gc|missing" })
	local ok, err = run_dashboard()
	falsy(ok, "an error")
	contains(err, "gc is not on this machine", "the gc.guard message")
	equal(#stub.splits, 0, "no split")
end)

test("dashboard action: a city without the pack names the import and pack_binding", function()
	stub.pane_cwd = "/work/alpha"
	stub.format = probe_answer({
		"@@city|/cities/one",
		"@@config|0",
		"@@import|gc|https://github.com/gastownhall/gascity-packs/tree/main/gascity",
	})
	local ok, err = run_dashboard({ file = "/home/me/.config/rex/gascity.lua" })
	falsy(ok, "an error")
	equal(
		err,
		"/cities/one does not import the rex-gascity pack. Import it (docs/rex-runtime-pack.md), or set pack_binding in /home/me/.config/rex/gascity.lua",
		"the error"
	)
	contains(err, "pack_binding", "the setting")
	equal(#stub.splits, 0, "no split")
end)

test("dashboard action: a directory in no city is one error that names it and no split", function()
	stub.pane_cwd = "/work/nowhere"
	stub.format = probe_answer({ "@@config|1", "@@error|no city.toml found" })
	local ok, err = run_dashboard()
	falsy(ok, "an error")
	contains(err, "/work/nowhere", "the pane's directory")
	contains(err, "no Gas City city or rig contains", "the message")
	equal(#stub.splits, 0, "no split")
end)

test("dashboard action: it never asks which rig", function()
	stub.pane_cwd = "/work/alpha"
	stub.format = probe_answer({ "@@city|/cities/one", "@@config|0", "@@import|rex|" .. REX_PACK })
	local ok, result = run_dashboard()
	truthy(ok, "no error: " .. tostring(result))
	equal(stub.pick_count, 0, "no picker")
	equal(stub.picks, nil, "no picker question")
	equal(result.rig, nil, "no rig in the result")
end)

test("dashboard action: a nonzero dashboard exit stays in the kept-open pane", function()
	stub.pane_cwd = "/work/alpha"
	stub.format = probe_answer({ "@@city|/cities/one", "@@config|0", "@@import|rex|" .. REX_PACK })
	local ok = run_dashboard()
	truthy(ok, "no error")
	equal(#stub.layers, 0, "no floating pane")
	equal(stub.splits[1].layout.block.options.exit.on_completion, false, "the block stays open")
end)

-- The Gas City menu ------------------------------------------------------

local function run_menu(choice, ctx)
	actions.register(app_with({}))
	stub.picked = choice
	return pcall(
		stub.actions.gascity_menu.run,
		ctx or { block_id = "block:1", session_id = "session:1" }
	)
end

test("menu: it lists the Gas City commands and nothing else", function()
	stub.pane_cwd = "/work"
	stub.answer = nil
	run_menu(nil)

	truthy(stub.picks ~= nil, "asked")
	equal(stub.picks.title, "Gas City", "the title")
	equal(#stub.picks.items, 8, "eight commands")
	equal(stub.picks.items[1].title, "Message the Mayor…", "the first")
	equal(stub.picks.items[2].title, "Ask the Mayor for a Status Update…", "the second")
	equal(stub.picks.items[3].title, "Suspend a Rig…", "the third")
	equal(stub.picks.items[4].title, "Resume a Rig…", "the fourth")
	equal(stub.picks.items[5].title, "Open a Rig…", "the fifth")
	equal(stub.picks.items[6].title, "Open the Workstream Dashboard", "the sixth")
	equal(stub.picks.items[7].title, "Where This Runs…", "the seventh")
	equal(stub.picks.items[8].title, "Stop City…", "the catalogued action")
	equal(stub.picks.items[8].icon, "server", "stop uses the server")
	truthy(stub.picks.items[1].subtitle ~= nil, "each says what it does")
	equal(stub.picks.items[2].icon, "document", "the status update uses the document")
	equal(stub.picks.items[3].icon, "clock", "suspend uses the clock")
	equal(stub.picks.items[4].icon, "plus", "resume uses the plus")
	truthy(stub.picks.items[3].icon ~= stub.picks.items[4].icon, "and they differ")
	for _, item in ipairs(stub.picks.items) do
		truthy(REX_ICONS[item.icon], "a known Rex icon: " .. tostring(item.icon))
	end
end)

test("menu: choosing a command runs it, questions and all", function()
	stub.pane_cwd = "/work/city"
	stub.answer = "Build is green"
	local ok, result = run_menu("mail_mayor")
	truthy(ok, "no error: " .. tostring(result))
	equal(stub.prompt.title, "Message the mayor", "the message question came from the command")
	equal(result.subject, "Build is green", "and it sent")
	equal(#stub.layers, 1, "one pane")
end)

test("menu: a rig command reaches its own picker", function()
	stub.pane_cwd = "/work/alpha"
	stub.format = probe_answer({ "@@city|/cities/one", "@@rigs|{}" }, 0)
	stub.json_value = { rigs = { { name = "alpha", path = "/work/alpha" } } }
	local ok, result = run_menu("rigs_suspend")
	truthy(ok, "no error: " .. tostring(result))
	-- the first pick was the menu, the second the rigs
	equal(stub.picks.title, "Suspend which rigs?", "the rig question")
	equal(result, nil, "and nothing was ticked")
end)

test("menu: the rig open command reaches its own picker", function()
	stub.pane_cwd = "/work/alpha"
	stub.format = probe_answer({ "@@city|/cities/one", "@@rigs|{}" }, 0)
	stub.json_value = { rigs = { { name = "alpha", path = "/work/alpha" } } }
	run_menu("rigs_open")
	-- the first pick was the menu, the second the rigs
	equal(stub.picks.title, "Open which rig?", "the rig question")
end)

test("doctor: the report is a pane with icons and colour", function()
	stub.pane_cwd = "/work"
	stub.format = probe_answer({ "@@city|-", "@@rigs|{}" })
	local ok, result = run_menu("doctor", {
		block_id = "block:1",
		session_id = "session:1",
		origin = "palette",
	})
	truthy(ok, "no error: " .. tostring(result))
	truthy(result.output ~= nil, "the text still comes back for the CLI")
	equal(stub.pick_count, 1, "only the menu was asked")

	equal(#stub.layers, 1, "a pane")
	equal(stub.layers[1].focus, true, "which takes the focus")
	local block = stub.block()
	equal(block.label, "gascity-report", "its label")
	equal(block.options.exit.on_completion, false, "it stays up")

	local out, dir = run_fragment(block.options.command[3])
	remove(dir)
	contains(out, "\27[", "escape sequences")
	contains(out, "Gas City", "the heading")
	contains(out, "test-machine", "the report")
	contains(out, "Close this pane", "and how to close it")
	equal(out:sub(-11), "__status=0\n", "the pane script ran to its end")
end)

test("doctor: run without a person, it opens nothing", function()
	stub.pane_cwd = "/work"
	stub.format = probe_answer({ "@@city|-", "@@rigs|{}" })
	local ok, result = run_menu("doctor", {
		block_id = "block:1",
		session_id = "session:1",
		origin = "api",
	})
	truthy(ok, "no error: " .. tostring(result))
	equal(stub.pick_count, 1, "only the menu was asked")
	equal(#stub.layers, 0, "no pane")
	truthy(result.output ~= nil, "the text is the result")
end)

test("doctor: without a session, asks the only one on the target host", function()
	stub.pane_cwd = "/work"
	stub.session_list = { sessions = { { session_id = "session:only", label = "only" } } }
	stub.format = probe_answer({ "@@host|remote", "@@pane|/work", "@@city|-" })
	local ok, result = run_menu("doctor", { origin = "api" })
	truthy(ok, "no error: " .. tostring(result))
	contains(result.output, "remote  (the session's machine)", "the pane-owning host")
	contains(result.output, "test-machine  (this action)", "this action's host")
	equal(stub.blocks[1].session_id, "session:only", "the only session")
end)

test("doctor: without a session and several listed, says so plainly", function()
	stub.pane_cwd = "/work"
	stub.session_list = {
		sessions = {
			{ session_id = "session:one", label = "one" },
			{ session_id = "session:two", label = "two" },
		},
	}
	local ok, result = run_menu("doctor", { origin = "api" })
	truthy(ok, "no error: " .. tostring(result))
	contains(result.output, "no session to probe in", "the absence")
	contains(result.output, "choose one with -s", "and how to choose")
	equal(#stub.blocks, 0, "no block was made")
end)

test("menu: cancelling runs nothing", function()
	stub.pane_cwd = "/work"
	local ok, result = run_menu(nil)
	truthy(ok, "no error")
	equal(result, nil, "no result")
	equal(#stub.layers, 0, "no pane")
	equal(#stub.logs, 0, "cancelling is quiet")
end)

-- Without the prompt API, an older server ---------------------------------

test("prompt without rex.ui logs once and does not crash", function()
	actions.register(app_with({}))
	stub.pane_cwd = "/work/city"
	rex.ui = nil
	stub.logs = {}

	local ok, result = pcall(
		stub.actions.gascity_menu.run,
		{ block_id = "block:1", session_id = "session:1" }
	)
	truthy(ok, "the menu does not crash: " .. tostring(result))
	equal(result, nil, "the menu sends nothing")
	equal(warns(), 1, "one warning for the menu try")
	truthy(
		stub.logged("warn", "rex.ui.pick needs control API revision 17. This server is older"),
		"names the prompt and the revision"
	)

	stub.logs = {}
	ok, result = pcall(
		stub.actions.gascity_mail_mayor.run,
		{ block_id = "block:1", session_id = "session:1" },
		{}
	)
	truthy(ok, "the mail action does not crash: " .. tostring(result))
	equal(result, nil, "the mail action sends nothing")
	equal(warns(), 1, "one warning for the mail try")
	truthy(
		stub.logged("warn", "rex.ui.input needs control API revision 17. This server is older"),
		"names the input prompt and the revision"
	)
	equal(#stub.execs, 0, "no side effect ran")
	equal(#stub.layers, 0, "no pane was made")
end)

test("prompt with a partial rex.ui degrades the same way", function()
	actions.register(app_with({}))
	local saved = rex.ui
	rex.ui = {}
	stub.logs = {}

	local ok, result = pcall(
		stub.actions.gascity_menu.run,
		{ block_id = "block:1", session_id = "session:1" }
	)
	rex.ui = saved
	truthy(ok, "no crash: " .. tostring(result))
	equal(result, nil, "nothing sent")
	equal(warns(), 1, "one warning")
	truthy(stub.logged("warn", "revision 17"), "names the revision")
	equal(#stub.layers, 0, "no pane")
end)


-- The report's look ------------------------------------------------------

local function some_facts()
	local settings = config.resolve(nil)
	settings.city = nil
	stub.pane_cwd = "/work"
	stub.format = probe_answer({ "@@city|-", "@@rigs|{}" })
	return report.facts(app_with({}), "block:1", { origin = "palette" })
end

test("report: the terminal form has an icon for every fact", function()
	local printed = report.terminal(some_facts())
	for _, icon in ipairs({ "💻", "📁", "📄", "📺", "🔗", "🔧", "📨" }) do
		contains(printed, icon, "an icon")
	end
end)

test("report: the terminal form colours the heading and labels", function()
	local printed = report.terminal(some_facts())
	contains(printed, "\27[1;38;5;81mGas City\27[0m", "the heading is bold and coloured")
	contains(printed, "\27[38;5;109m", "labels are coloured")
	contains(printed, "where this runs", "and there is a subtitle")
end)

test("report: the terminal form aligns the values under one column", function()
	local facts = some_facts()
	local printed = report.terminal(facts)

	local width = 0
	for _, fact in ipairs(facts) do
		width = math.max(width, #fact.label)
	end

	-- Every label is padded to the widest, so the values start together.
	for _, fact in ipairs(facts) do
		contains(
			printed,
			fact.label .. string.rep(" ", width - #fact.label),
			"the label " .. fact.label .. " is padded"
		)
	end
end)

test("report: the terminal form can warn in colour", function()
	local facts = {
		{ label = "directory", value = "the pane reported none", icon = "📂", severity = "trouble" },
		{ label = "gc", value = "found on PATH", icon = "🔧", severity = "normal" },
		{ label = "checkout", value = "/nowhere (missing)", icon = "📁", severity = "normal" },
	}
	local printed = report.terminal(facts)
	contains(printed, "\27[38;5;203mthe pane reported none", "the trouble is coloured")
	falsy(printed:find("\27[38;5;203mfound on PATH", 1, true), "the rest is not")
	falsy(printed:find("\27[38;5;203m/nowhere (missing)", 1, true), "user text does not colour")
end)

test("report: presentation follows the fact, not its prose", function()
	local facts = {
		{ label = "directory", value = "/home/u/missing/city", icon = "📂", severity = "normal" },
		{ label = "directory", value = "the pane reported none", icon = "📂", severity = "trouble" },
		{ label = "cache", value = "warm", icon = "📦", severity = "normal" },
	}
	local printed = report.terminal(facts)
	falsy(
		printed:find(ansi.color(203, "/home/u/missing/city"), 1, true),
		"normal text with the word missing is not coloured"
	)
	contains(printed, ansi.color(203, "the pane reported none"), "the trouble fact is coloured")
	contains(printed, "📂", "the icon comes from the fact")
	contains(printed, "📦", "each fact keeps its own icon")
	for _, fact in ipairs(some_facts()) do
		truthy(fact.icon ~= nil and fact.icon ~= "", "every fact has an icon")
		truthy(
			fact.severity == "normal" or fact.severity == "trouble",
			"every fact has a severity"
		)
	end
end)

test("report: a footer is included when asked for", function()
	local printed = report.terminal(some_facts(), { footer = "Close this pane when you are done." })
	contains(printed, "\27[38;5;240mClose this pane", "the footer, dimmed")
end)

-- The report -------------------------------------------------------------

test("report: names the machine, checkout, settings, and pane", function()
	stub.pane_cwd = "/work"
	stub.format = probe_answer({ "@@host|other-machine" })
	local app = app_with({})
	local output = report.build(app, "block:1", { origin = "palette", client_id = "client:1" })

	contains(output, "test-machine", "host")
	contains(output, "/repo", "checkout")
	contains(output, app.config.file, "settings file")
	contains(output, "/work", "pane directory")
	contains(output, "on another machine", "says the pane is not here")
	contains(output, "palette, as a client", "where it ran from")
	contains(output, "none listed by gc", "says no cities are listed")
end)

test("report: lists the cities the pane's machine offers", function()
	stub.pane_cwd = "/work/nowhere"
	stub.format = probe_answer({
		'@@cities|{"cities":[{"name":"one","path":"/cities/one"},{"name":"two","path":"/cities/two"}]}',
	})
	stub.json_value = { cities = {
		{ name = "one", path = "/cities/one" },
		{ name = "two", path = "/cities/two" },
	} }
	local output = report.build(app_with({}), "block:1", nil)
	contains(output, "none above the pane", "no pane city")
	contains(output, "/cities/one, /cities/two", "both cities")
end)

test("report: says when the pane's machine does not answer", function()
	stub.pane_cwd = "/work"
	stub.block_error = "session not found"
	local output = report.build(app_with({}), "block:1", nil)
	contains(output, "did not answer", "says so")
end)

test("report: names both machines when they differ", function()
	stub.pane_cwd = "/work"
	stub.format = probe_answer({ "@@host|Mac-Mini", "@@pane|/work/city" })
	local output = report.build(app_with({}), "block:1", nil)
	contains(output, "runs on", "the machine running the action")
	contains(output, "(the session's machine)", "and the one with the panes")
	contains(output, "Mac-Mini", "named")
end)

test("report: says when both are the same machine", function()
	stub.pane_cwd = "/work"
	stub.format = probe_answer({ "@@host|test-machine", "@@pane|/work/city" })
	local output = report.build(app_with({}), "block:1", nil)
	contains(output, "(the same machine)", "one machine, said once")
end)

test("report: says when the pane is on this machine", function()
	stub.pane_cwd = fixture .. "/city/rig"
	stub.format = probe_answer({ "@@host|test-machine" })
	local output = report.build(app_with({}), "block:1", nil)
	contains(output, "on this machine", "says the pane is here")
end)

test("report: a readable path on another machine is not on this machine", function()
	stub.pane_cwd = fixture .. "/city/rig"
	stub.format = probe_answer({ "@@host|other-machine" })
	local output = report.build(app_with({}), "block:1", nil)
	contains(output, "on another machine", "the pane's machine is not this one")
	falsy(output:find("on this machine", 1, true), "never claims the local machine")
end)

test("report: says when the settings file is missing", function()
	local app = app_with({ config = config.resolve(fixture .. "/nope.lua") })
	contains(report.build(app, "block:1", nil), "(missing)", "says it is missing")
end)

-- The entry point --------------------------------------------------------

test("entry: init.lua registers the actions and the binding", function()
	local ok, err = pcall(dofile, root .. "/init.lua")
	truthy(ok, "loads: " .. tostring(err))
	truthy(stub.actions.gascity_mail_mayor ~= nil, "registers the message action")
	truthy(stub.actions.gascity_doctor ~= nil, "registers the report action")
	truthy(stub.actions.gascity_status_update ~= nil, "registers the status update action")
	equal(stub.binds["ctrl+b>g"], "gascity_menu", "binds the key to the menu")
end)

-- Stopping a city --------------------------------------------------------

local function exec_ok(stdout)
	return { code = 0, stdout = stdout or "", stderr = "", ok = true }
end

local function exec_error(code, stderr)
	return { code = code, stdout = "", stderr = stderr or "", ok = false }
end

-- Queues the backend's replies, in call order. Each item is
-- { result = <exec result>, json = <decoded value>, json_error = <text> }.
local function queue(...)
	local items = { ... }
	local index = 0
	stub.exec_respond = function(argv)
		index = index + 1
		local item = items[index]
		if item == nil then
			error("unexpected call " .. tostring(index) .. ": " .. table.concat(argv, " "))
		end
		stub.json_value = item.json
		stub.json_error = item.json_error
		return item.result
	end
end

-- Mirrors actions.lua's prompt gate, so a test can decide what the server
-- has. The extension itself never indexes rex.ui outside that gate.
local function ask(kind, opts)
	local ui = rex.ui
	local fn = type(ui) == "table" and ui[kind] or nil
	if type(fn) ~= "function" then
		return nil, "unsupported"
	end
	return fn(opts)
end

local function refuse()
	return nil, "unsupported"
end

local function whereami_reply(name, root)
	return { city = { name = name, root = root }, pane = { cwd = "/pane", uid = 1000 } }
end

local function stop_reply(output)
	return { ok = true, output = output }
end

local function protocol_reply()
	return { pack = "rex-gascity-runtime", protocols = { 1 } }
end

test("catalogue: the snapshot declares pack and protocol", function()
	equal(catalogue.pack, "rex-gascity-runtime", "pack")
	equal(catalogue.protocol, 1, "protocol")
	equal(#catalogue.actions, 1, "one action in this slice")
	equal(catalogue.actions[1].id, "stop_city", "the action id")
end)

test("stop city: extension load registers gascity_stop_city and runs no gc", function()
	actions.register(app_with({}))
	truthy(stub.actions.gascity_stop_city, "registered")
	equal(#stub.execs, 0, "no gc call at load")
	equal(stub.actions.gascity_stop_city.title, "Gas City: Stop City…", "title")
end)

test("stop city: the registered action is an exec action with a Rex icon", function()
	local entry = catalogue.actions[1]
	equal(entry.surface, "exec", "surface")
	truthy(REX_ICONS[entry.icon], "icon is in Rex's closed set")
	falsy(entry.program, "names no program")
	falsy(entry.argv, "carries no argv")
	equal(entry.args and #entry.args, 1, "declares the optional city")
	equal(entry.args[1].name, "city", "the argument's name")
	equal(entry.args[1].type, "string", "the argument's type")
	falsy(entry.args[1].required, "optional, so the picker stays reachable")

	actions.register(app_with({}))
	local definition = stub.actions.gascity_stop_city
	equal(type(definition.run), "function", "has a run")
	equal(definition.args and definition.args.city, "string?", "the optional Rex argument")
end)

test("client: argv carries the pane directory and city as arguments", function()
	local cwd = "/tmp/a pane/with 'quote'"
	local city = "/tmp/city 'one'"
	local argv = client.words(cwd, city, { "protocol", "--json" })
	equal(argv[1], "/bin/sh", "shell")
	equal(
		argv[3],
		'cd "$1" && city=$2 && shift 2 && exec gc --city "$city" rex ui "$@"',
		"the fixed wrapper"
	)
	equal(argv[4], "sh", "the wrapper's name")
	equal(argv[5], cwd, "the directory is one word")
	equal(argv[6], city, "the city is one word")
	equal(argv[7], "protocol", "the subword")
	equal(argv[8], "--json", "the flag")

	local plain = client.words("/tmp/pane", nil, { "protocol" })
	equal(plain[3], 'cd "$1" && shift && exec gc rex ui "$@"', "the no-city wrapper")
	equal(plain[5], "/tmp/pane", "the directory")
	equal(plain[6], "protocol", "the subword follows")
end)

test("client: a foreign pack is refused before dispatch", function()
	queue({ result = exec_ok(""), json = { pack = "someone-else", protocols = { 1 } } })
	local ok, err = client.protocol("/tmp/pane", "/tmp/city")
	falsy(ok, "refused")
	contains(err, "rex-gascity-runtime", "names the pack this UI talks to")
	contains(err, "someone-else", "names the pack the city reports")
end)

test("client: a missing protocol is refused with both numbers named", function()
	queue({ result = exec_ok(""), json = { pack = "rex-gascity-runtime", protocols = { 2 } } })
	local ok, err = client.protocol("/tmp/pane", "/tmp/city")
	falsy(ok, "refused")
	contains(err, "speaks ui protocol 1", "the protocol this UI speaks")
	contains(err, "[2]", "the protocol the pack speaks")
end)

test("client: a non-JSON reply is reported at the boundary", function()
	queue({ result = exec_ok("not json"), json = nil, json_error = "unexpected character" })
	local ok, err = client.protocol("/tmp/pane", "/tmp/city")
	falsy(ok, "refused")
	contains(err, "gc rex ui protocol", "names the step")
	contains(err, "not JSON", "says it is not JSON")
	contains(err, "unexpected character", "keeps the decoder's reason")
end)

test("client: a nonzero protocol exit names the failed step", function()
	queue({ result = exec_error(2, "pack command not found") })
	local ok, err = client.protocol("/tmp/pane", "/tmp/city")
	falsy(ok, "failed")
	contains(err, "gc rex ui protocol", "names the step")
	contains(err, "exit 2", "names the exit code")
	contains(err, "pack command not found", "keeps stderr")
end)

test("stop city: the pane city is pinned and its name and root shown", function()
	stub.pane_cwd = "/work/city/rig"
	queue(
		{ result = exec_ok(""), json = whereami_reply("Alpha", "/work/city") },
		{ result = exec_ok(""), json = protocol_reply() },
		{ result = exec_ok(""), json = whereami_reply("Alpha", "/work/city") },
		{ result = exec_ok(""), json = stop_reply("stopped /work/city") }
	)
	stub.picked = "/work/city"
	local result, err = stopcity.run(app_with({}), { block_id = "block:1" }, {}, ask)
	truthy(result, "stopped: " .. tostring(err))
	equal(result.output, "stopped /work/city", "the backend's output")
	equal(stub.picks.items[1].title, "Alpha", "the name")
	equal(stub.picks.items[1].subtitle, "/work/city", "the root")
	equal(stub.picks.confirm, "Stop city", "the confirm button")
	same(
		stub.execs[4].argv,
		client.words("/work/city", "/work/city", { "run", "stop_city", "--json" }),
		"dispatched to the pinned root"
	)
end)

test("stop city: a pane outside a city offers gc cities and dispatches nothing until one is chosen", function()
	stub.pane_cwd = "/work/out"
	queue(
		{
			result = exec_error(
				1,
				"gc-runtime-rex: ui whereami: GC_CITY_PATH is not set; run through gc so the city is selected"
			),
		},
		{
			result = exec_ok(""),
			json = { cities = { { name = "Alpha", path = "/cities/a" }, { name = "Beta", path = "/cities/b" } } },
		}
	)
	stub.picked = nil
	stub.pick_why = "cancelled"
	local result = stopcity.run(app_with({}), { block_id = "block:1" }, {}, ask)
	truthy(result, "a result saying nothing happened")
	equal(#stub.execs, 2, "whereami and gc cities, and no dispatch")
	equal(stub.picks.items[2].title, "Beta", "the listed cities")
	equal(stub.picks.items[2].subtitle, "/cities/b", "with their roots")
end)

test("stop city: an invalid explicit city is refused, not replaced", function()
	stub.pane_cwd = "/work/out"
	queue({ result = exec_error(1, 'gc: unknown city "/cities/nope"') })
	local result, err = stopcity.run(app_with({}), { block_id = "block:1" }, { city = "/cities/nope" }, ask)
	falsy(result, "refused")
	contains(err, "/cities/nope", "names the city")
	equal(#stub.execs, 1, "no fallback and no dispatch")
	equal(stub.picks, nil, "did not offer another city")
end)

test("stop city: cancelling the city picker dispatches nothing", function()
	stub.pane_cwd = "/work/out"
	queue(
		{ result = exec_error(1, "GC_CITY_PATH is not set") },
		{ result = exec_ok(""), json = { cities = { { name = "Alpha", path = "/cities/a" } } } }
	)
	stub.picked = nil
	stub.pick_why = "cancelled"
	local result = stopcity.run(app_with({}), { block_id = "block:1" }, {}, ask)
	truthy(result, "a result")
	equal(#stub.execs, 2, "no dispatch")
	truthy(stub.picks, "the picker was shown")
end)

test("stop city: confirmation dispatches the pinned root exactly once", function()
	stub.pane_cwd = "/work/rig"
	queue(
		{ result = exec_ok(""), json = whereami_reply("Beta", "/cities/b") },
		{ result = exec_ok(""), json = protocol_reply() },
		{ result = exec_ok(""), json = whereami_reply("Beta", "/cities/b") },
		{ result = exec_ok(""), json = stop_reply("stopped /cities/b") }
	)
	stub.picked = "/cities/b"
	local result, err = stopcity.run(app_with({}), { block_id = "block:1" }, { city = "/cities/b" }, ask)
	truthy(result, "stopped: " .. tostring(err))
	equal(#stub.execs, 4, "one protocol call, one identity recheck and one dispatch")
	same(
		stub.execs[4].argv,
		client.words("/cities/b", "/cities/b", { "run", "stop_city", "--json" }),
		"the pinned root"
	)
end)

test("stop city: a foreign backend is refused before any stop_city call", function()
	stub.pane_cwd = "/work/rig"
	queue(
		{ result = exec_ok(""), json = whereami_reply("Alpha", "/cities/a") },
		{ result = exec_ok(""), json = { pack = "someone-else", protocols = { 1 } } }
	)
	local result, err = stopcity.run(app_with({}), { block_id = "block:1" }, { city = "/cities/a" }, ask)
	falsy(result, "refused")
	contains(err, "refused before stopping anything", "says it stopped nothing")
	contains(err, "someone-else", "names the foreign pack")
	equal(#stub.execs, 2, "no dispatch")
	equal(stub.picks, nil, "no confirmation shown")
end)

test("stop city: cancel makes zero stop_city calls", function()
	stub.pane_cwd = "/work/rig"
	queue(
		{ result = exec_ok(""), json = whereami_reply("Alpha", "/cities/a") },
		{ result = exec_ok(""), json = protocol_reply() }
	)
	stub.picked = nil
	stub.pick_why = "cancelled"
	local result = stopcity.run(app_with({}), { block_id = "block:1" }, { city = "/cities/a" }, ask)
	truthy(result, "a result")
	contains(result.output, "not stopped", "says it was not stopped")
	equal(#stub.execs, 2, "no dispatch")
end)

test("stop city: an unavailable prompt makes zero stop_city calls and says why", function()
	stub.pane_cwd = "/work/rig"
	queue(
		{ result = exec_ok(""), json = whereami_reply("Alpha", "/cities/a") },
		{ result = exec_ok(""), json = protocol_reply() }
	)
	local result, err = stopcity.run(app_with({}), { block_id = "block:1" }, { city = "/cities/a" }, refuse)
	falsy(result, "not a success")
	contains(err, "control API revision 17", "says what is missing")
	contains(err, "nothing was stopped", "says the city is untouched")
	equal(#stub.execs, 2, "no dispatch")
end)

test("stop city: a failed stop is reported as a failure, not success", function()
	stub.pane_cwd = "/work/rig"
	queue(
		{ result = exec_ok(""), json = whereami_reply("Alpha", "/cities/a") },
		{ result = exec_ok(""), json = protocol_reply() },
		{ result = exec_ok(""), json = whereami_reply("Alpha", "/cities/a") },
		{
			result = exec_error(1, ""),
			json = {
				ok = false,
				error = "gc stop /cities/a: exit status 5: nope",
				data = { exit_code = 5 },
			},
		}
	)
	stub.picked = "/cities/a"
	local result, err = stopcity.run(app_with({}), { block_id = "block:1" }, { city = "/cities/a" }, ask)
	falsy(result, "not a success")
	contains(err, "gc stop /cities/a", "the backend's failure")
	contains(err, "gc exit 5", "keeps gc's code as data")
end)

test("stop city: a failed stop is not retried", function()
	stub.pane_cwd = "/work/rig"
	queue(
		{ result = exec_ok(""), json = whereami_reply("Alpha", "/cities/a") },
		{ result = exec_ok(""), json = protocol_reply() },
		{ result = exec_ok(""), json = whereami_reply("Alpha", "/cities/a") },
		{ result = exec_error(1, ""), json = { ok = false, error = "gc stop failed" } }
	)
	stub.picked = "/cities/a"
	stopcity.run(app_with({}), { block_id = "block:1" }, { city = "/cities/a" }, ask)
	equal(#stub.execs, 4, "one dispatch, no retry")
end)

test("stop city: the confirmation warns that a registered city is unregistered", function()
	stub.pane_cwd = "/work/rig"
	queue(
		{ result = exec_ok(""), json = whereami_reply("Alpha", "/cities/a") },
		{ result = exec_ok(""), json = protocol_reply() },
		{ result = exec_ok(""), json = whereami_reply("Alpha", "/cities/a") },
		{ result = exec_ok(""), json = stop_reply("stopped") }
	)
	stub.picked = "/cities/a"
	stopcity.run(app_with({}), { block_id = "block:1" }, { city = "/cities/a" }, ask)
	contains(stub.picks.items[1].detail, "unregistered and will not start again", "the supervisor warning")
	contains(stub.picks.confirm, "Stop city", "the destructive confirm")
end)


test("stop city: a picker failure that is not a dismissal is reported, not called cancellation", function()
	stub.pane_cwd = "/work/out"
	queue(
		{ result = exec_error(1, "GC_CITY_PATH is not set") },
		{ result = exec_ok(""), json = { cities = { { name = "Alpha", path = "/cities/a" } } } }
	)
	stub.picked = nil
	stub.pick_why = "busy"
	local result, err = stopcity.run(app_with({}), { block_id = "block:1" }, {}, ask)
	falsy(result, "not a cancellation result")
	contains(err, "busy", "keeps the picker's reason")
	equal(#stub.execs, 2, "no dispatch")
end)

test("stop city: choosing Beta in the picker pins Beta's root for the check and the stop", function()
	stub.pane_cwd = "/work/out"
	queue(
		{ result = exec_error(1, "GC_CITY_PATH is not set") },
		{
			result = exec_ok(""),
			json = { cities = { { name = "Alpha", path = "/cities/a" }, { name = "Beta", path = "/cities/b" } } },
		},
		{ result = exec_ok(""), json = whereami_reply("Beta", "/cities/b") },
		{ result = exec_ok(""), json = protocol_reply() },
		{ result = exec_ok(""), json = whereami_reply("Beta", "/cities/b") },
		{ result = exec_ok(""), json = stop_reply("stopped /cities/b") }
	)
	stub.pick_answers = { "/cities/b", "/cities/b" }
	local result, err = stopcity.run(app_with({}), { block_id = "block:1" }, {}, ask)
	truthy(result, "stopped: " .. tostring(err))
	equal(stub.pick_count, 2, "the city picker and the confirmation")
	equal(stub.picks.items[1].title, "Beta", "the confirmation names the chosen city")
	same(
		stub.execs[4].argv,
		client.words("/cities/b", "/cities/b", { "protocol", "--json" }),
		"the protocol check used Beta's root"
	)
	same(
		stub.execs[6].argv,
		client.words("/cities/b", "/cities/b", { "run", "stop_city", "--json" }),
		"the single stop used Beta's root"
	)
end)

test("stop city: a city replaced at the confirmed root is refused before dispatch", function()
	stub.pane_cwd = "/work/rig"
	queue(
		{ result = exec_ok(""), json = whereami_reply("Alpha", "/cities/a") },
		{ result = exec_ok(""), json = protocol_reply() },
		{ result = exec_ok(""), json = whereami_reply("Impostor", "/cities/a") }
	)
	stub.picked = "/cities/a"
	local result, err = stopcity.run(app_with({}), { block_id = "block:1" }, { city = "/cities/a" }, ask)
	falsy(result, "refused")
	contains(err, "Alpha", "names the confirmed city")
	contains(err, "Impostor", "names the city now at the root")
	equal(#stub.execs, 3, "no dispatch")
end)

test("stop city: a recheck that cannot read the city refuses before dispatch", function()
	stub.pane_cwd = "/work/rig"
	queue(
		{ result = exec_ok(""), json = whereami_reply("Alpha", "/cities/a") },
		{ result = exec_ok(""), json = protocol_reply() },
		{ result = exec_error(1, "gc: no city at /cities/a") }
	)
	stub.picked = "/cities/a"
	local result, err = stopcity.run(app_with({}), { block_id = "block:1" }, { city = "/cities/a" }, ask)
	falsy(result, "refused")
	contains(err, "Alpha", "names the confirmed city")
	contains(err, "/cities/a", "names the root")
	equal(#stub.execs, 3, "no dispatch")
end)

test("stop city: a failed stop is raised from the action callback, not dropped", function()
	stub.pane_cwd = "/work/rig"
	queue(
		{ result = exec_ok(""), json = whereami_reply("Alpha", "/cities/a") },
		{ result = exec_ok(""), json = protocol_reply() },
		{ result = exec_ok(""), json = whereami_reply("Alpha", "/cities/a") },
		{ result = exec_error(1, ""), json = { ok = false, error = "gc stop /cities/a: nope" } }
	)
	stub.picked = "/cities/a"
	actions.register(app_with({}))
	local definition = stub.actions.gascity_stop_city
	local ok, raised = pcall(definition.run, { block_id = "block:1" }, { city = "/cities/a" })
	falsy(ok, "raised instead of returning a nil result")
	contains(tostring(raised), "gc stop /cities/a", "keeps the backend's message")
end)

test("stop city: cancellation still returns a result table from the action callback", function()
	stub.pane_cwd = "/work/rig"
	queue(
		{ result = exec_ok(""), json = whereami_reply("Alpha", "/cities/a") },
		{ result = exec_ok(""), json = protocol_reply() }
	)
	stub.picked = nil
	stub.pick_why = "cancelled"
	actions.register(app_with({}))
	local definition = stub.actions.gascity_stop_city
	local ok, result = pcall(definition.run, { block_id = "block:1" }, { city = "/cities/a" })
	truthy(ok, "returned instead of raising")
	contains(result.output, "not stopped", "says it was not stopped")
end)

-- Result -----------------------------------------------------------------

print("")
if failures > 0 then
	print(string.format("%d of %d checks failed", failures, checks))
	os.exit(1)
end
print(string.format("%d checks passed", checks))
