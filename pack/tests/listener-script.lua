-- Gas City listener: the deterministic driver for pack/listener/listener.lua.
--
-- The listener is a `rex do` script: it registers event handlers, coalesces
-- dirty marks, re-reads invalidated state and publishes one JSON document. This
-- driver supplies a fake `rex` host so every one of those steps runs without a
-- live Rex server: handlers are recorded, events are fired by hand, timers use
-- a virtual clock, and `session.view` / `block.method process` answer from
-- canned snapshots.
--
-- It is plain Lua 5.1. `pack/tests/check-listener-state.sh` runs it under a bare
-- lua5.1 (preferred, no server), else `rex do`, else the explicit
-- GC_SKIP_REX_TESTS=1 skip. One line per assertion group; the first mismatch
-- exits non-zero.

local source = (debug.getinfo(1, "S").source or ""):gsub("^@", "")
local repo = source:match("^(.*)/pack/tests/[^/]+$")
	or (arg and arg[1])
	or os.getenv("GC_REPO_ROOT")
	or "."
if repo == "" or repo == "." then
	io.stderr:write("listener-script: cannot locate the repository root\n")
	os.exit(1)
end

-- The listener publishes with real io/rename, so its state directory must
-- exist. The shell wrapper creates it; a direct run says what is missing
-- instead of failing inside a publish.
local tmp = os.getenv("GC_LISTENER_SCRIPT_TMP")
if tmp == nil or tmp == "" then
	io.stderr:write("listener-script: set GC_LISTENER_SCRIPT_TMP to a writable directory\n")
	os.exit(1)
end

package.path = repo .. "/pack/listener/?.lua;" .. package.path

local real_time = os.time
local clock = 1796739143 -- fixed start so two publishes differ on a tick

local function fail(message)
	io.stderr:write("listener-script: " .. message .. "\n")
	os.exit(1)
end

local function pass(group)
	print("listener-script: " .. group)
end

local function read(path)
	local f, err = io.open(path, "rb")
	if f == nil then
		fail("cannot open " .. path .. ": " .. tostring(err))
	end
	local data = f:read("*a")
	f:close()
	return data
end

local function keys(t)
	local list = {}
	for key in pairs(t) do
		list[#list + 1] = key
	end
	table.sort(list)
	return table.concat(list, ",")
end

local function expect(label, got, want)
	if got ~= want then
		fail(label .. ": got [" .. tostring(got) .. "], want [" .. tostring(want) .. "]")
	end
end

-- Deep copy so a fake read cannot hand the listener one mutable table the next
-- read would also see.
local function copy(value)
	if type(value) ~= "table" then
		return value
	end
	local out = {}
	for key, item in pairs(value) do
		out[key] = copy(item)
	end
	return out
end

local state = assert(dofile(repo .. "/pack/listener/state.lua"))
local listener = assert(require("listener"))

local function new_host(options)
	options = options or {}
	local host = {
		handlers = {},
		calls = {},
		logs = {},
		publishes = 0,
		timers = {},
		stopped = nil,
		views = options.views or {},
		processes = options.processes or {},
		dirs = options.dirs or {},
		heartbeat_mtime = options.heartbeat_mtime,
		stat_style = options.stat_style,
	}
	local real_exec = options.exec

	function host.on(event, fn)
		host.handlers[event] = fn
	end

	function host.fire(event, context)
		local fn = host.handlers[event]
		if fn == nil then
			return
		end
		fn({ origin = "script" }, context or {})
	end

	function host.after(seconds, fn)
		local timer = { due = clock + seconds, fn = fn, every = nil }
		host.timers[#host.timers + 1] = timer
		return timer
	end

	function host.every(seconds, fn)
		local timer = { due = clock + seconds, fn = fn, every = seconds }
		host.timers[#host.timers + 1] = timer
		return timer
	end

	function host.call(method, args)
		host.calls[#host.calls + 1] = { method = method, args = args }
		if method == "session.view" then
			local view = host.views[args and args.session_id]
			if view == nil then
				return nil, "session_not_found"
			end
			return copy(view)
		end
		return nil, "unknown method " .. tostring(method)
	end

	function host.block_call(creator, method, args)
		host.calls[#host.calls + 1] = {
			method = "block." .. tostring(method),
			creator = creator,
			args = args,
		}
		if method ~= "process" then
			return nil, "unknown block method " .. tostring(method)
		end
		local snapshot = host.processes[args and args.block_id]
		if snapshot == nil then
			return nil, "not_found"
		end
		return copy(snapshot)
	end

	function host.log(level, message)
		host.logs[#host.logs + 1] = tostring(level) .. ": " .. tostring(message)
	end

	function host.stop(code)
		host.stopped = code or 0
		error({ listener_stop = host.stopped }, 0)
	end

	function host.exec(argv, _)
		host.execs = host.execs or {}
		host.execs[#host.execs + 1] = argv
		if real_exec ~= nil then
			local result = real_exec(argv)
			if result ~= nil then
				return result
			end
		end
		if argv[1] == "mkdir" then
			host.dirs[argv[#argv]] = true
			return { code = 0, stdout = "", stderr = "" }
		end
		if argv[1] == "test" and argv[2] == "-d" then
			return { code = host.dirs[argv[3]] and 0 or 1, stdout = "", stderr = "" }
		end
		if argv[1] == "stat" then
			if host.heartbeat_mtime == nil then
				return { code = 1, stdout = "", stderr = "stat: no such file" }
			end
			-- Pretend the GNU spelling answered first unless a case wants BSD.
			if host.stat_style == "bsd" and argv[2] == "-c" then
				return { code = 1, stdout = "", stderr = "illegal option" }
			end
			return { code = 0, stdout = tostring(host.heartbeat_mtime) .. "\n", stderr = "" }
		end
		return { code = 1, stdout = "", stderr = "unsupported command" }
	end

	-- Install the fake as the global the listener calls.
	_G.rex = {
		on = host.on,
		after = host.after,
		every = host.every,
		call = host.call,
		block = { call = host.block_call },
		log = host.log,
		stop = host.stop,
		exec = host.exec,
	}
	return host
end

-- advance(dt) moves the virtual clock and runs every timer that comes due, in
-- time order, until none remain inside the window. A stop ends the run.
local function advance(host, dt)
	local target = clock + dt
	while true do
		if host.stopped ~= nil then
			clock = target
			return
		end
		local next_timer, next_index
		for index, timer in ipairs(host.timers) do
			if timer.due <= target and (next_timer == nil or timer.due < next_timer.due) then
				next_timer, next_index = timer, index
			end
		end
		if next_timer == nil then
			clock = target
			return
		end
		clock = next_timer.due
		if next_timer.every == nil then
			table.remove(host.timers, next_index)
		else
			next_timer.due = next_timer.due + next_timer.every
		end
		local ok, err = pcall(next_timer.fn, { origin = "timer" })
		if not ok then
			if type(err) == "table" and err.listener_stop ~= nil then
				clock = target
				return
			end
			fail("timer failed: " .. tostring(err))
		end
	end
end

local function start(config, options)
	local host = new_host(options)
	local ok, err = pcall(listener.run, config)
	if not ok then
		if type(err) == "table" and err.listener_stop ~= nil then
			host.stopped = err.listener_stop
		else
			fail("listener.run failed: " .. tostring(err))
		end
	end
	return host
end

local function state_path(config)
	return config.state_dir .. "/listener/state.json"
end

local function snapshot(host, config)
	host.publishes = host.publishes + 1
	local text = read(state_path(config))
	local document, err = state.decode(text)
	if document == nil then
		fail("published document does not decode: " .. tostring(err))
	end
	return document, text
end

local function counts(host, kind)
	local total = 0
	for _, call in ipairs(host.calls) do
		if call.method == kind then
			total = total + 1
		end
	end
	return total
end

local function clear_calls(host)
	host.calls = {}
end

local config = {
	session = "rex-s-0001",
	state_dir = tmp,
	heartbeat = tmp .. "/heartbeat",
	build_id = "2026.12.08+test",
	tick_ms = 1500,
	stale_after = 30,
}

os.time = function()
	return math.floor(clock)
end

local host = new_host({ dirs = { [tmp] = true } })

-- ---------------------------------------------------------------------------
-- Configuration and the envelope skeleton.

do
	local stderr_lines = 0
	local real_stderr = io.stderr
	io.stderr = {
		write = function(_, message)
			stderr_lines = stderr_lines + #tostring(message):gsub("[^\n]", "")
		end,
	}
	local failed = start({}, nil)
	io.stderr = real_stderr
	expect("missing configuration stop code", failed.stopped, 2)
	if stderr_lines < 4 then
		fail("missing configuration wrote " .. stderr_lines .. " stderr line(s), want one per missing value")
	end
	local exists = io.open(state_path(config), "rb")
	if exists ~= nil then
		exists:close()
		fail("missing configuration still wrote a state file")
	end
	pass("missing configuration: one stderr line per value and rex.stop(2)")
end

host = start(config, { dirs = { [tmp] = true } })
local document = snapshot(host, config)
expect("envelope keys", keys(document), "blocks,build_id,published_at,schema,sessions")
expect("envelope schema", document.schema, "rex.listener.state.v1")
expect("envelope build id", document.build_id, config.build_id)
pass("envelope: five keys, schema and build id")

os.time = real_time
print("listener-script: done")
