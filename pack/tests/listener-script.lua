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

-- Publication counting: the listener writes state.json.tmp and renames it, so
-- every publish opens that path exactly once. Counting the opens is the only
-- way to tell a publish from an unchanged file inside one virtual second. The
-- heartbeat opens are counted too, so a case can prove the type check ran
-- before the read: a non-regular entry must never be opened.
local active_host = nil
local heartbeat_path = tmp .. "/heartbeat"
local real_open = io.open
io.open = function(path, mode, ...)
	if active_host ~= nil and type(path) == "string" then
		if path:match("/state%.json%.tmp$") then
			active_host.publishes = active_host.publishes + 1
		elseif path == heartbeat_path then
			active_host.heartbeat_opens = active_host.heartbeat_opens + 1
		end
	end
	return real_open(path, mode, ...)
end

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
		heartbeat_opens = 0,
		timers = {},
		stopped = nil,
		views = options.views or {},
		processes = options.processes or {},
		clients = options.clients or {},
		program_statuses = options.program_statuses or {},
		dirs = options.dirs or {},
		heartbeat_mtime = options.heartbeat_mtime,
		heartbeat_regular = options.heartbeat_regular,
		stat_style = options.stat_style,
		block_errors = options.block_errors or {},
		program_status_errors = options.program_status_errors or {},
		client_error = options.client_error,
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
		fn(context or {}, { origin = "script" })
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
		if method == "session.list_clients" then
			if host.client_error ~= nil then
				return nil, host.client_error
			end
			return { clients = copy(host.clients) }
		end
		return nil, "unknown method " .. tostring(method)
	end

	function host.block_call(creator, method, args)
		host.calls[#host.calls + 1] = {
			method = "block." .. tostring(method),
			creator = creator,
			args = args,
		}
		if method == "program_status" then
			local block_id = args and args.block_id
			local injected = host.program_status_errors[block_id]
			if injected ~= nil then
				return nil, injected
			end
			return { records = copy(host.program_statuses[block_id] or {}) }
		end
		if method ~= "process" then
			return nil, "unknown block method " .. tostring(method)
		end
		local injected = host.block_errors[args and args.block_id]
		if injected ~= nil then
			return nil, injected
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
		if argv[1] == "test" and argv[2] == "-f" then
			-- The provider writes a regular file unless a case says otherwise.
			local regular = host.heartbeat_mtime ~= nil and host.heartbeat_regular ~= false
			return { code = regular and 0 or 1, stdout = "", stderr = "" }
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

	-- Install the fake as the global the listener calls. `activate` puts this
	-- host back when a later host has replaced the global.
	host.api = {
		on = host.on,
		after = host.after,
		every = host.every,
		call = host.call,
		block = { call = host.block_call },
		log = host.log,
		stop = host.stop,
		exec = host.exec,
	}
	_G.rex = host.api
	return host
end

local function activate(host)
	_G.rex = host.api
	active_host = host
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
	activate(host)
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

-- (v) The `rex do` chunk contract: `rex do` encodes the chunk's return value as
-- JSON, so a chunk that returns a table containing functions fails with
-- "cannot encode Lua function as JSON" and exits right after its first publish.
-- `require` (the driver's own path) returns the module; running the file as a
-- chunk must return nothing. Regression: the file ended with `return M` on both
-- paths, which killed the listener immediately after it published.
do
	local real_rex = _G.rex
	local real_stderr = io.stderr
	local stopped = nil
	io.stderr = {
		write = function() end,
	}
	_G.rex = {
		stop = function(code)
			stopped = code
		end,
		on = function() end,
		after = function() end,
		every = function() end,
		call = function()
			return nil, "unused"
		end,
		block = {
			call = function()
				return nil, "unused"
			end,
		},
		log = function() end,
		exec = function()
			return { code = 1, stdout = "", stderr = "" }
		end,
	}
	local ok, returned = pcall(function()
		local chunk = assert(loadfile(repo .. "/pack/listener/listener.lua"))
		return chunk()
	end)
	_G.rex = real_rex
	io.stderr = real_stderr
	if not ok then
		fail("the listener chunk errored: " .. tostring(returned))
	end
	if returned ~= nil then
		fail(
			"the listener chunk returned a "
				.. type(returned)
				.. ", want nothing: `rex do` encodes the return value and a table of functions is not JSON"
		)
	end
	if stopped ~= 2 then
		fail("the listener chunk did not stop(2) on the missing configuration; got " .. tostring(stopped))
	end
	pass("chunk: the `rex do` run returns nothing")
end

local function handler_names(host)
	local names = {}
	for name in pairs(host.handlers) do
		names[#names + 1] = name
	end
	table.sort(names)
	return table.concat(names, ",")
end

local function make_block(id, label)
	return {
		block_id = id,
		flavor = "terminal",
		label = label,
		owner = "gascity",
		creator_name = "com.superlogical.terminal",
		host_id = "host-shady",
	}
end

local function make_window(id, label, blocks)
	return {
		window_id = id,
		label = label,
		focused_block_id = blocks[1].block_id,
		layers = { { blocks = blocks } },
	}
end

local function make_view(revision, windows)
	return {
		session_id = "rex-s-0001",
		label = "[city] Shady Sands",
		revision = revision,
		active_window_id = windows[1].window_id,
		windows = windows,
	}
end

local function make_process(overrides)
	local process = { child = nil, foreground = nil, ancestors = {}, last_exit = nil, home = "/home/shady" }
	for name, value in pairs(overrides or {}) do
		process[name] = value
	end
	return process
end

local unowned_block = make_block("b4", "unowned")
unowned_block.owner = nil

local seed_windows = {
	make_window("win-1", "main", {
		make_block("b1", "shell"),
		make_block("b2", "logs"),
		unowned_block,
	}),
}
seed_windows[1].focused_block_id = "b4"
local seed_views = {
	["rex-s-0001"] = make_view(7, seed_windows),
	["rex-s-0002"] = make_view(9, { make_window("win-9", "other", { make_block("b9", "other") }) }),
}
local seed_processes = {
	b1 = make_process(),
	b2 = make_process({ child = { command = { "sleep", "1" } }, foreground = "sleep" }),
	b4 = make_process(),
}
local seed_options = { views = seed_views, processes = seed_processes, dirs = { [tmp] = true } }

host = start(config, seed_options)

-- (a) The handler set: the three documented events, and not progress_report,
-- which carries terminal output and would restart the timer on every screen
-- repaint.
do
	expect("handlers", handler_names(host), "session_view_changed,terminal.child_exited,terminal.process_changed,terminal.program_status_changed,terminal.program_status_removed")
	pass("handlers: session, process and program-status events")
end

local document = snapshot(host, config)
expect("envelope keys", keys(document), "blocks,build_id,published_at,schema,sessions")
expect("envelope schema", document.schema, "rex.listener.state.v2")
expect("envelope build id", document.build_id, config.build_id)
pass("envelope: five keys, schema and build id")

-- (b) Seed: one read of the configured session, the four optional block-ref
-- strings as "" where absent (null is not a string to the Go reader), and an
-- array-shaped windows list that survives the
-- codec as an array rather than an empty-map object.
do
	expect("seed publishes", host.publishes, 1)
	expect("seed session keys", keys(document.sessions), "rex-s-0001")
	local entry = document.sessions["rex-s-0001"]
	expect("seed label", entry.label, "[city] Shady Sands")
	expect("seed revision", entry.revision, 7)
	expect("seed active window", entry.active_window_id, "win-1")
	expect("seed window count", #entry.windows, 1)
	expect("seed window id", entry.windows[1].window_id, "win-1")
	local ref = entry.windows[1].layers[1].blocks[1]
	expect("seed block ref keys", keys(ref), "block_id,creator_name,flavor,host_id,label,owner")
	expect("seed block id", ref.block_id, "b1")
	expect("seed block label", ref.label, "shell")
	local unowned_ref = entry.windows[1].layers[1].blocks[3]
	expect("seed unowned owner is an empty string", unowned_ref.owner, "")
	expect("seed session reads", counts(host, "session.view"), 1)
	expect("seed read session", host.calls[1].args.session_id, config.session)
	expect("seed session keys", keys(entry), "active_window_id,clients,label,read_at,revision,windows")
	if not state.is_array(entry.clients) or #entry.clients ~= 0 then
		fail("seed clients: got a non-empty or non-array value, want []")
	end
	expect("seed client reads", counts(host, "session.list_clients"), 1)
	expect("seed process reads", counts(host, "block.process"), 2)
	expect("seed program-status reads", counts(host, "block.program_status"), 2)
	expect("seed block entry keys", keys(document.blocks.b1), "process,program_status,read_at")
	expect("seed program status", #document.blocks.b1.program_status.records, 0)
	local text = read(state_path(config))
	if not text:match('"windows":%[') then
		fail("seed windows encoded as an object, want an array")
	end
	pass("seed: one session read, nullable refs, array windows")
end

-- (c) Coalescing: sixty events in one 50 ms window cause one re-read and one
-- publish. Six separate publishes would mean the timer restarted per event.
do
	seed_views["rex-s-0001"] = make_view(8, { make_window("win-1", "renamed", { make_block("b1", "shell"), make_block("b2", "logs") }) })
	clear_calls(host)
	host.publishes = 0
	for _ = 1, 60 do
		host.fire("session_view_changed", { session_id = "rex-s-0001", revision = 8 })
	end
	expect("coalesce publishes before the timer", host.publishes, 0)
	advance(host, 0.05)
	expect("coalesce session reads", counts(host, "session.view"), 1)
	expect("coalesce publishes", host.publishes, 1)
	document = snapshot(host, config)
	expect("coalesce applied the latest view", document.sessions["rex-s-0001"].windows[1].label, "renamed")
	pass("coalescing: sixty events, one read, one publish")
end

-- The configured session is the only one read: an event for another session
-- must not dirty anything.
do
	activate(host)
	clear_calls(host)
	host.publishes = 0
	host.fire("session_view_changed", { session_id = "rex-s-0002", revision = 3 })
	advance(host, 0.05)
	expect("foreign event reads", counts(host, "session.view"), 0)
	expect("foreign event publishes", host.publishes, 0)
	pass("scope: only the configured session is read")
end

-- (e) A removed window disappears from the document on the next re-read.
do
	seed_views["rex-s-0001"] = make_view(9, {
		make_window("win-2", "only", { make_block("b3", "replacement") }),
	})
	activate(host)
	clear_calls(host)
	host.publishes = 0
	host.fire("session_view_changed", { session_id = "rex-s-0001", revision = 9 })
	advance(host, 0.05)
	document = snapshot(host, config)
	local entry = document.sessions["rex-s-0001"]
	expect("removal window count", #entry.windows, 1)
	expect("removal window id", entry.windows[1].window_id, "win-2")
	expect("removal active window", entry.active_window_id, "win-2")
	pass("removal: a closed window disappears on re-read")
end

-- (d) Process capture: the writer projects Rex's process object down to
-- exactly pid, name, argv0 and path, a child and a foreground are objects, and
-- home stays a string (blank becomes ""). An unprojected snapshot (user_id,
-- user, invoked_path, cwd, script, command) must fail the key assertions.
local capture_views = {
	["rex-s-0001"] = make_view(3, {
		make_window("win-1", "main", {
			make_block("b1", "shell"),
			make_block("b2", "logs"),
			make_block("b3", "help"),
		}),
	}),
}
local process_info_keys = "argv0,name,path,pid"
local capture_processes = {
	b1 = make_process({
		child = {
			command = { "vim", "notes.md" }, pid = 41, name = "vim", argv0 = "vim",
			path = "/usr/bin/vim", user_id = 1000, user = "shady",
			invoked_path = "/usr/bin/vim", cwd = "/home/shady", script = "/tmp/notes.md",
		},
		foreground = {
			command = { "vim", "notes.md" }, pgid = 41, pid = 40, name = "vim", argv0 = "vim",
			path = "/usr/bin/vim", user_id = 1000, user = "shady",
			invoked_path = "/usr/bin/vim", cwd = "/home/shady",
		},
		ancestors = {
			{
				command = { "-bash" }, pid = 39, name = "bash", argv0 = "-bash",
				path = "/bin/bash", user_id = 1000, user = "shady",
				invoked_path = "/bin/bash", cwd = "/home/shady",
			},
			{
				command = { "ssh", "host" }, pid = 38, name = "ssh", argv0 = "ssh",
				path = "/usr/bin/ssh", user_id = 1000, user = "shady",
				invoked_path = "/usr/bin/ssh", cwd = "/home/shady",
			},
		},
	}),
	b2 = make_process({
		last_exit = { exit_code = 3, error = "signal: killed" },
	}),
	b3 = make_process({ home = "   " }),
}
local capture_host = start(config, {
	views = capture_views,
	processes = capture_processes,
	dirs = { [tmp] = true },
})
do
	local captured, captured_text = snapshot(capture_host, config)
	expect("capture block keys", keys(captured.blocks), "b1,b2,b3")
	local one = captured.blocks.b1.process
	expect("capture process keys", keys(one), "ancestors,child,foreground,home,last_exit")
	expect("capture child keys", keys(one.child), process_info_keys)
	expect("capture child pid", one.child.pid, 41)
	expect("capture child name", one.child.name, "vim")
	expect("capture child argv0", one.child.argv0, "vim")
	expect("capture child path", one.child.path, "/usr/bin/vim")
	expect("capture foreground keys", keys(one.foreground), process_info_keys)
	expect("capture foreground pid", one.foreground.pid, 40)
	expect("capture ancestor count", #one.ancestors, 2)
	for index, ancestor in ipairs(one.ancestors) do
		expect("capture ancestor " .. index .. " keys", keys(ancestor), process_info_keys)
	end
	expect("capture ancestor argv0", one.ancestors[2].argv0, "ssh")
	expect("capture ancestor path", one.ancestors[2].path, "/usr/bin/ssh")
	expect("capture home", one.home, "/home/shady")
	expect("capture last exit", captured.blocks.b2.process.last_exit.exit_code, 3)
	expect("capture blank home", captured.blocks.b3.process.home, "")
	expect("capture blank home ancestors", #captured.blocks.b3.process.ancestors, 0)
	expect("capture block reads", counts(capture_host, "block.process"), 3)
	expect("capture publish", capture_host.publishes, 1)
	local capture_path = os.getenv("GC_LISTENER_CAPTURE")
	if capture_path ~= nil and capture_path ~= "" then
		local out = assert(io.open(capture_path, "wb"))
		out:write(captured_text)
		out:close()
	end
	pass("capture: projected process objects, string home")
end

-- (f) One block's event re-reads that block and nothing else.
do
	capture_processes.b2 = make_process({ foreground = {
		command = { "tail", "-f", "log" }, pid = 50, name = "tail", argv0 = "tail",
		path = "/usr/bin/tail", user_id = 1000, user = "shady", invoked_path = "/usr/bin/tail",
		cwd = "/home/shady",
	} })
	clear_calls(capture_host)
	capture_host.publishes = 0
	capture_host.fire("terminal.process_changed", { block_id = "b2" })
	advance(capture_host, 0.05)
	expect("block event reads", counts(capture_host, "block.process"), 1)
	expect("block event read id", capture_host.calls[1].args.block_id, "b2")
	expect("block event session reads", counts(capture_host, "session.view"), 0)
	expect("block event publishes", capture_host.publishes, 1)
	local captured = snapshot(capture_host, config)
	expect("block event applied", captured.blocks.b2.process.foreground.argv0, "tail")
	expect("block event keys", keys(captured.blocks.b2.process.foreground), process_info_keys)
	pass("blocks: one event, one block re-read, one publish")
end

-- (g) An unchanged answer still publishes once; nothing is applied as a delta.
do
	clear_calls(capture_host)
	capture_host.publishes = 0
	capture_host.fire("terminal.child_exited", { block_id = "b1" })
	advance(capture_host, 0.05)
	expect("child exit reads", counts(capture_host, "block.process"), 1)
	expect("child exit publishes", capture_host.publishes, 1)
	pass("blocks: child_exited re-reads its block")
end

-- (h) The tick republishes unchanged state, so a reader can tell a live
-- listener from a stopped one without any other signal.
local function heartbeat_host(options)
	options.views = options.views or { ["rex-s-0001"] = make_view(1, { seed_windows[1] }) }
	options.dirs = { [tmp] = true }
	return start(config, options)
end

do
	local tick_host = heartbeat_host({ heartbeat_mtime = clock })
	local first = snapshot(tick_host, config).published_at
	clear_calls(tick_host)
	tick_host.publishes = 0
	advance(tick_host, 1.5)
	expect("tick publishes", tick_host.publishes, 1)
	local second = snapshot(tick_host, config).published_at
	if first == second then
		fail("tick did not advance published_at")
	end
	expect("tick keeps running", tick_host.stopped, nil)
	pass("tick: republishes unchanged state and advances published_at")
end

-- (i) A stale heartbeat ends the run with exit 0 and does not publish again.
do
	local tick_host = heartbeat_host({ heartbeat_mtime = clock - 31 })
	snapshot(tick_host, config)
	local before = snapshot(tick_host, config).published_at
	tick_host.publishes = 0
	advance(tick_host, 1.5)
	expect("stale heartbeat stop", tick_host.stopped, 0)
	expect("stale heartbeat publish", tick_host.publishes, 0)
	expect("stale heartbeat published_at", snapshot(tick_host, config).published_at, before)
	local warnings = 0
	for _, line in ipairs(tick_host.logs) do
		if line:find("heartbeat", 1, true) then
			warnings = warnings + 1
		end
	end
	expect("stale heartbeat warnings", warnings, 1)
	pass("heartbeat: staleness exits 0 without publishing")
end

-- (j) A heartbeat the host cannot read is stale by contract: one warning line,
-- exit 0, and no publish after it.
do
	local tick_host = heartbeat_host({})
	local before = snapshot(tick_host, config).published_at
	tick_host.publishes = 0
	advance(tick_host, 3)
	expect("missing heartbeat stop", tick_host.stopped, 0)
	expect("missing heartbeat publish", tick_host.publishes, 0)
	expect("missing heartbeat published_at", snapshot(tick_host, config).published_at, before)
	local warnings = 0
	for _, line in ipairs(tick_host.logs) do
		if line:find("heartbeat", 1, true) then
			warnings = warnings + 1
		end
	end
	expect("missing heartbeat warnings", warnings, 1)
	pass("heartbeat: a missing heartbeat exits 0 after one warning")
end

-- (l) BSD stat spells mtime differently; the fallback must read it.
do
	local tick_host = heartbeat_host({ heartbeat_mtime = clock, stat_style = "bsd" })
	advance(tick_host, 1.5)
	expect("bsd stat stop", tick_host.stopped, nil)
	local used_fallback = false
	for _, argv in ipairs(tick_host.execs or {}) do
		if argv[1] == "stat" and argv[2] == "-f" then
			used_fallback = true
		end
	end
	expect("bsd stat fallback", used_fallback, true)
	pass("heartbeat: BSD stat spelling is read")
end

-- (n) The tick stays aligned to its own interval: an event-driven publish
-- does not postpone it.
do
	local tick_host = heartbeat_host({ heartbeat_mtime = clock })
	tick_host.publishes = 0
	tick_host.fire("session_view_changed", { session_id = "rex-s-0001", revision = 2 })
	advance(tick_host, 0.05)
	expect("aligned event publish", tick_host.publishes, 1)
	advance(tick_host, 1.45)
	expect("aligned tick publish", tick_host.publishes, 2)
	pass("tick: event publishes do not move the tick")
end

-- (o) A failed seed publishes nothing; the next tick retries and publishes the
-- complete document once the view is available.
do
	os.remove(state_path(config))
	local retry_host = start(config, {
		views = {},
		heartbeat_mtime = clock,
		dirs = { [tmp] = true },
	})
	retry_host.publishes = 0
	advance(retry_host, 1.5)
	local missing = io.open(state_path(config), "rb")
	if missing ~= nil then
		missing:close()
		fail("a failed seed published an empty document")
	end
	expect("failed seed publishes nothing", retry_host.publishes, 0)
	retry_host.views["rex-s-0001"] = make_view(4, { seed_windows[1] })
	advance(retry_host, 1.5)
	expect("recovered seed publishes", retry_host.publishes, 1)
	local document = snapshot(retry_host, config)
	expect("recovered seed session keys", keys(document.sessions), "rex-s-0001")
	expect("recovered seed stopped", retry_host.stopped, nil)
	pass("seed: a failed seed retries without publishing an empty document")
end

-- (m) A publish that cannot write its temporary file leaves no file behind,
-- logs a warning and keeps the run alive.
do
	local frozen = tmp .. "/frozen"
	local frozen_config = {
		session = config.session,
		state_dir = frozen,
		heartbeat = frozen .. "/heartbeat",
		build_id = config.build_id,
		tick_ms = config.tick_ms,
		stale_after = config.stale_after,
	}
	local frozen_host = start(frozen_config, {
		views = { ["rex-s-0001"] = make_view(1, { seed_windows[1] }) },
		processes = seed_processes,
		heartbeat_mtime = clock,
		dirs = { [frozen] = true },
	})
	frozen_host.fire("session_view_changed", { session_id = "rex-s-0001", revision = 2 })
	advance(frozen_host, 3)
	expect("blocked publish stops", frozen_host.stopped, nil)
	local exists = io.open(frozen .. "/listener/state.json", "rb")
	if exists ~= nil then
		exists:close()
		fail("a blocked publish created a state file")
	end
	local warned = false
	for _, line in ipairs(frozen_host.logs) do
		if line:find("publish failed", 1, true) then
			warned = true
		end
	end
	expect("blocked publish warned", warned, true)
	pass("publish: a failed publish warns and keeps the run alive")
end

-- (k) The document the listener writes has the same key sets as the committed
-- fixture: a schema change in either one has to change this case.
local function first_entry(t)
	local names = {}
	for name in pairs(t) do
		names[#names + 1] = name
	end
	table.sort(names)
	return t[names[1]]
end

-- A view and process set that earlier cases have not rewritten.
local function fresh_options()
	return {
		views = {
			["rex-s-0001"] = make_view(7, {
				make_window("win-1", "main", { make_block("b1", "shell"), make_block("b2", "logs") }),
			}),
		},
		processes = { b1 = make_process(), b2 = make_process() },
		heartbeat_mtime = clock,
		dirs = { [tmp] = true },
	}
end

do
	local fixture = assert(state.decode(read(repo .. "/testdata/listener-state/state.v2.json")))
	local shape_host = start(config, fresh_options())
	local doc = snapshot(shape_host, config)
	expect("fixture envelope keys", keys(doc), keys(fixture))
	local session = doc.sessions["rex-s-0001"]
	local fixture_session = fixture.sessions["rex-s-0001"]
	if session == nil or fixture_session == nil then
		fail("fixture comparison: the configured session is missing on one side")
	end
	expect("fixture session keys", keys(session), keys(fixture_session))
	expect("fixture window keys", keys(session.windows[1]), keys(fixture_session.windows[1]))
	expect("fixture layer keys", keys(session.windows[1].layers[1]), keys(fixture_session.windows[1].layers[1]))
	expect("fixture block ref keys", keys(session.windows[1].layers[1].blocks[1]), keys(fixture_session.windows[1].layers[1].blocks[1]))
	local entry = doc.blocks.b1
	local fixture_entry = fixture.blocks["rex-b-0003"]
	expect("fixture block keys", keys(entry), keys(fixture_entry))
	expect("fixture process keys", keys(entry.process), keys(fixture_entry.process))
	expect("fixture program_status keys", keys(entry.program_status), keys(fixture_entry.program_status))
	pass("fixture: envelope, session and block key sets match state.v2.json")
end

-- (p) A publish is a rename: the temporary file is gone afterwards, after the
-- seed publish and after a tick publish.
do
	local tmp_path = config.state_dir .. "/listener/state.json.tmp"
	local shape_host = start(config, fresh_options())
	local function no_temp(label)
		local leftover = io.open(tmp_path, "rb")
		if leftover ~= nil then
			leftover:close()
			fail(label .. " left state.json.tmp behind")
		end
	end
	no_temp("the seed publish")
	shape_host.heartbeat_mtime = clock
	advance(shape_host, 1.5)
	no_temp("a tick publish")
	pass("publish: no state.json.tmp survives a publish")
end

-- (q) Once the run ends the last document stays as it was: it still decodes
-- and published_at does not move, even though the wall clock moves on.
do
	local frozen_config = {
		session = config.session,
		state_dir = config.state_dir,
		heartbeat = config.heartbeat,
		build_id = config.build_id,
		tick_ms = config.tick_ms,
		stale_after = config.stale_after,
	}
	local stop_host = start(frozen_config, fresh_options())
	local before_text = read(state_path(frozen_config))
	local before = snapshot(stop_host, frozen_config).published_at
	-- The provider stops touching the heartbeat, so the next tick ends the run.
	stop_host.heartbeat_mtime = clock - 31
	advance(stop_host, 1.5)
	expect("stopped exit code", stop_host.stopped, 0)
	advance(stop_host, 60)
	local after, after_text = snapshot(stop_host, frozen_config)
	expect("stopped published_at", after.published_at, before)
	if after_text ~= before_text then
		fail("a stopped listener rewrote the document")
	end
	pass("stop: a stopped listener leaves the last document untouched")
end

-- ---------------------------------------------------------------------------
-- The heartbeat body names the provider's build id (BR-2, BR-3).

local function write_heartbeat(body)
	local file, err = io.open(config.heartbeat, "wb")
	if file == nil then
		fail("cannot write the heartbeat: " .. tostring(err))
	end
	file:write(body)
	file:close()
end

local function count_logs(host, needle)
	local total = 0
	for _, line in ipairs(host.logs) do
		if line:find(needle, 1, true) then
			total = total + 1
		end
	end
	return total
end

-- (u) A body naming this build keeps the listener running and publishing.
do
	write_heartbeat(config.build_id .. "\n")
	local tick_host = heartbeat_host({ heartbeat_mtime = os.time() })
	tick_host.publishes = 0
	advance(tick_host, 1.5)
	expect("same-id body stop", tick_host.stopped, nil)
	expect("same-id body publishes", tick_host.publishes, 1)
	os.remove(config.heartbeat)
	pass("heartbeat: a same-id body keeps publishing")
end

-- (v) A body naming another build exits 0 after one warning and freezes the
-- last document (BR-2).
do
	write_heartbeat("2026.12.09+foreign\n")
	local tick_host = heartbeat_host({ heartbeat_mtime = os.time() })
	local before = snapshot(tick_host, config).published_at
	tick_host.publishes = 0
	advance(tick_host, 1.5)
	expect("foreign-id body stop", tick_host.stopped, 0)
	expect("foreign-id body publishes", tick_host.publishes, 0)
	expect("foreign-id body published_at", snapshot(tick_host, config).published_at, before)
	expect("foreign-id body warnings", count_logs(tick_host, "build"), 1)
	os.remove(config.heartbeat)
	pass("heartbeat: a foreign build id exits 0 with one warning")
end

-- (w) An empty body is not an identity claim (BR-3).
do
	write_heartbeat("\n")
	local tick_host = heartbeat_host({ heartbeat_mtime = os.time() })
	tick_host.publishes = 0
	advance(tick_host, 1.5)
	expect("empty body stop", tick_host.stopped, nil)
	expect("empty body publishes", tick_host.publishes, 1)
	os.remove(config.heartbeat)
	pass("heartbeat: an empty body keeps the listener up")
end

-- (x) A body that is not a build id is not an identity claim (BR-3).
do
	write_heartbeat("garbage\n")
	local tick_host = heartbeat_host({ heartbeat_mtime = os.time() })
	tick_host.publishes = 0
	advance(tick_host, 1.5)
	expect("unparseable body stop", tick_host.stopped, nil)
	expect("unparseable body publishes", tick_host.publishes, 1)
	os.remove(config.heartbeat)
	pass("heartbeat: an unparseable body keeps the listener up")
end

-- (z) A heartbeat that is not a regular file is not read: a FIFO with no
-- writer would block io.open and stall the tick, so the type is checked first
-- and the entry is no claim.
do
	write_heartbeat("2026.12.09+foreign\n")
	local tick_host = heartbeat_host({ heartbeat_mtime = os.time(), heartbeat_regular = false })
	tick_host.publishes = 0
	tick_host.heartbeat_opens = 0
	advance(tick_host, 1.5)
	expect("non-regular heartbeat stop", tick_host.stopped, nil)
	expect("non-regular heartbeat publishes", tick_host.publishes, 1)
	expect("non-regular heartbeat opens", tick_host.heartbeat_opens, 0)
	expect("non-regular heartbeat body warning", count_logs(tick_host, "build"), 0)
	local checked_type = false
	for _, argv in ipairs(tick_host.execs or {}) do
		if argv[1] == "test" and argv[2] == "-f" and argv[3] == config.heartbeat then
			checked_type = true
		end
	end
	expect("non-regular heartbeat type check", checked_type, true)
	os.remove(config.heartbeat)
	pass("heartbeat: a non-regular entry is not read and keeps the listener up")
end

-- (y) The mtime staleness rule keeps its priority over a foreign body.
do
	write_heartbeat("2026.12.09+foreign\n")
	local tick_host = heartbeat_host({ heartbeat_mtime = os.time() - 31 })
	tick_host.publishes = 0
	advance(tick_host, 1.5)
	expect("stale foreign stop", tick_host.stopped, 0)
	expect("stale foreign publishes", tick_host.publishes, 0)
	expect("stale foreign stale warning", count_logs(tick_host, "stale"), 1)
	expect("stale foreign body warning", count_logs(tick_host, "names build"), 0)
	os.remove(config.heartbeat)
	pass("heartbeat: staleness still wins over a foreign body")
end

-- ---------------------------------------------------------------------------
-- Writer publishes a definitively gone block (AC-1, AC-3): a storm in one
-- coalesced batch, a definitive not_found, and a transient failure.

-- expect_process_info compares one projected process object with the fake live
-- snapshot. The writer projects exactly pid, name, argv0 and path; an absent
-- object is state.null.
local function expect_process_info(label, got, want)
	if want == nil then
		expect(label, got, state.null)
		return
	end
	if got == state.null or type(got) ~= "table" then
		fail(label .. ": got no process object, want one")
	end
	for _, field in ipairs({ "pid", "name", "argv0", "path" }) do
		local value = want[field]
		if value == nil then
			value = ({ pid = 0, name = "", argv0 = "", path = "" })[field]
		end
		expect(label .. "." .. field, got[field], value)
	end
end

-- expect_block compares a published block entry with the fake live process for
-- that block. A nil fake process means the block is definitively gone and the
-- document must have no entry.
local function expect_block(label, entry, live)
	if live == nil then
		if entry ~= nil then
			fail(label .. ": the document still lists a gone block")
		end
		return
	end
	if entry == nil then
		fail(label .. ": the document lost a live block")
	end
	local process = entry.process
	if process == state.null or type(process) ~= "table" then
		fail(label .. ": the published process is not an object")
	end
	expect_process_info(label .. " child", process.child, live.child)
	expect_process_info(label .. " foreground", process.foreground, live.foreground)
	local ancestors = live.ancestors or {}
	expect(label .. " ancestors", #process.ancestors, #ancestors)
	for index = 1, #ancestors do
		expect_process_info(label .. " ancestor " .. index, process.ancestors[index], ancestors[index])
	end
	if live.last_exit == nil then
		expect(label .. " last_exit", process.last_exit, state.null)
	else
		expect(label .. " last_exit code", process.last_exit.exit_code, live.last_exit.exit_code)
	end
end

-- (g2) A 50-block storm: every dirty block is re-read once in one batch and the
-- published document equals the fake live state. A subset carries last_exit and
-- another subset is gone from the process answer while its block stays in the
-- view, so the entry is removed without the session view changing.
do
	local storm_refs = {}
	local storm_processes = {}
	for index = 1, 50 do
		local block_id = string.format("s%02d", index)
		storm_refs[index] = make_block(block_id, "storm-" .. index)
		storm_processes[block_id] = make_process({
			child = { pid = 1000 + index, name = "bash", argv0 = "bash", path = "/bin/bash" },
			foreground = { pid = 2000 + index, name = "agent", argv0 = "claude", path = "/usr/bin/claude" },
			ancestors = { { pid = 900, name = "rex", argv0 = "rex", path = "/usr/bin/rex" } },
		})
	end
	local storm_views = {
		["rex-s-0001"] = make_view(21, { make_window("win-storm", "storm", storm_refs) }),
	}
	local storm_host = start(config, {
		views = storm_views,
		processes = storm_processes,
		heartbeat_mtime = os.time(),
		dirs = { [tmp] = true },
	})
	expect("storm seed block reads", counts(storm_host, "block.process"), 50)
	clear_calls(storm_host)
	storm_host.publishes = 0
	for index = 1, 50 do
		local block_id = string.format("s%02d", index)
		if index <= 10 then
			storm_processes[block_id] = make_process({
				child = { pid = 1100 + index, name = "bash", argv0 = "bash", path = "/bin/bash" },
				foreground = { pid = 2100 + index, name = "agent", argv0 = "claude", path = "/usr/bin/claude" },
				ancestors = { { pid = 900, name = "rex", argv0 = "rex", path = "/usr/bin/rex" } },
				last_exit = { exit_code = index, error = "exit status " .. index },
			})
			storm_host.fire("terminal.process_changed", { block_id = block_id })
		elseif index <= 15 then
			storm_processes[block_id] = nil
			storm_host.fire("terminal.child_exited", { block_id = block_id })
		else
			storm_processes[block_id] = make_process({
				child = { pid = 1100 + index, name = "bash", argv0 = "bash", path = "/bin/bash" },
				foreground = { pid = 3100 + index, name = "tail", argv0 = "tail", path = "/usr/bin/tail" },
				ancestors = { { pid = 901, name = "rex", argv0 = "rex", path = "/usr/bin/rex" } },
			})
			storm_host.fire("terminal.process_changed", { block_id = block_id })
		end
	end
	advance(storm_host, 0.05)
	expect("storm publishes", storm_host.publishes, 1)
	expect("storm block reads", counts(storm_host, "block.process"), 50)
	local storm_document = snapshot(storm_host, config)
	expect("storm session views", counts(storm_host, "session.view"), 0)
	local storm_view_blocks = storm_document.sessions["rex-s-0001"].windows[1].layers[1].blocks
	expect("storm view block count", #storm_view_blocks, 50)
	for index = 1, 50 do
		local block_id = string.format("s%02d", index)
		expect_block("storm " .. block_id, storm_document.blocks[block_id], storm_processes[block_id])
	end
	-- A quiet tick republishes without another block read; only published_at
	-- may move.
	clear_calls(storm_host)
	advance(storm_host, 1.5)
	expect("storm quiet tick block reads", counts(storm_host, "block.process"), 0)
	expect("storm quiet tick publishes", storm_host.publishes, 2)
	local quiet_document = snapshot(storm_host, config)
	expect("storm quiet tick block ids", keys(quiet_document.blocks), keys(storm_document.blocks))
	for index = 1, 50 do
		local block_id = string.format("s%02d", index)
		expect_block("storm quiet " .. block_id, quiet_document.blocks[block_id], storm_processes[block_id])
	end
	pass("storm: 50 blocks, one batch, one publish, document equals the fake live state")
end

-- (g3) A definitive not_found removes the block entry in the same batch, while
-- the block stays in the session view, so the removal came from the process
-- answer and not from read_session.
do
	local gone_views = {
		["rex-s-0001"] = make_view(31, {
			make_window("win-gone", "gone", { make_block("g1", "gone") }),
		}),
	}
	local gone_processes = {
		g1 = make_process({
			child = { pid = 7001, name = "bash", argv0 = "bash", path = "/bin/bash" },
		}),
	}
	local gone_host = start(config, {
		views = gone_views,
		processes = gone_processes,
		heartbeat_mtime = os.time(),
		dirs = { [tmp] = true },
	})
	local seeded = snapshot(gone_host, config)
	if seeded.blocks.g1 == nil then
		fail("gone: the seed did not store the block entry")
	end
	gone_processes.g1 = nil
	clear_calls(gone_host)
	gone_host.publishes = 0
	gone_host.fire("terminal.child_exited", { block_id = "g1" })
	advance(gone_host, 0.05)
	local gone_document = snapshot(gone_host, config)
	expect("gone entry", gone_document.blocks.g1, nil)
	expect("gone publishes", gone_host.publishes, 1)
	expect("gone block reads", counts(gone_host, "block.process"), 1)
	expect("gone session reads", counts(gone_host, "session.view"), 0)
	local view_blocks = gone_document.sessions["rex-s-0001"].windows[1].layers[1].blocks
	expect("gone view count", #view_blocks, 1)
	expect("gone view block", view_blocks[1].block_id, "g1")
	pass("gone: a definitive not_found removes the entry and publishes in the same batch")
end

-- (g4) A transport-like failure is transient: the previous entry and its
-- read_at survive, exactly one warn is logged, and nothing is published. Once
-- the read works again, the next event updates and publishes.
do
	local transient_views = {
		["rex-s-0001"] = make_view(41, {
			make_window("win-transient", "transient", { make_block("t1", "transient") }),
		}),
	}
	local transient_processes = {
		t1 = make_process({
			foreground = { pid = 8001, name = "bash", argv0 = "bash", path = "/bin/bash" },
		}),
	}
	local transient_host = start(config, {
		views = transient_views,
		processes = transient_processes,
		heartbeat_mtime = os.time(),
		dirs = { [tmp] = true },
	})
	local seeded = snapshot(transient_host, config)
	if seeded.blocks.t1 == nil then
		fail("transient: the seed did not store the block entry")
	end
	local before_read_at = seeded.blocks.t1.read_at
	transient_host.block_errors.t1 = "connection refused: transport failure"
	clear_calls(transient_host)
	transient_host.publishes = 0
	transient_host.logs = {}
	transient_host.fire("terminal.process_changed", { block_id = "t1" })
	advance(transient_host, 0.05)
	local transient_document = snapshot(transient_host, config)
	if transient_document.blocks.t1 == nil then
		fail("transient: the previous entry was dropped")
	end
	expect("transient read_at", transient_document.blocks.t1.read_at, before_read_at)
	expect("transient process", transient_document.blocks.t1.process.foreground.pid, 8001)
	expect("transient publishes", transient_host.publishes, 0)
	expect("transient warns", count_logs(transient_host, "block process t1 failed"), 1)
	transient_host.block_errors.t1 = nil
	transient_processes.t1 = make_process({
		foreground = { pid = 8002, name = "tail", argv0 = "tail", path = "/usr/bin/tail" },
	})
	transient_host.logs = {}
	transient_host.fire("terminal.process_changed", { block_id = "t1" })
	advance(transient_host, 0.05)
	transient_document = snapshot(transient_host, config)
	expect("transient recovered publishes", transient_host.publishes, 1)
	expect("transient recovered pid", transient_document.blocks.t1.process.foreground.pid, 8002)
	expect("transient recovered warns", count_logs(transient_host, "block process t1 failed"), 0)
	pass("transient: a non-not_found error keeps the entry, warns once, and retries")
end


-- ---------------------------------------------------------------------------
-- v2: clients and program status (REQ-004, REQ-005, REQ-006, REQ-012).

-- status_host is one session with two blocks, canned clients and canned
-- program-status records, so a case can vary exactly one read.
local function status_host_with(options)
	options = options or {}
	options.views = options.views or {
		["rex-s-0001"] = make_view(60, {
			make_window("win-status", "status", { make_block("b1", "shell"), make_block("b2", "logs") }),
		}),
	}
	options.processes = options.processes or { b1 = make_process(), b2 = make_process() }
	options.dirs = { [tmp] = true }
	return start(config, options)
end

-- (aa) A program-status event re-reads exactly its own block; a removal also
-- re-reads it, so Rex's current state decides the records published, and no
-- other block's entry moves.
do
	local host = status_host_with({
		clients = { { client_id = "c1", info = { kind = "app" } } },
		program_statuses = {
			b1 = { { id = "r-1", state = "idle", kind = "", updated_at = "2026-12-08T10:00:00Z" } },
			b2 = { { id = "r-2", state = "working", kind = "", updated_at = "2026-12-08T10:00:01Z" } },
		},
	})
	local seeded = snapshot(host, config)
	expect("status seed client reads", counts(host, "session.list_clients"), 1)
	expect("status seed program reads", counts(host, "block.program_status"), 2)
	expect("status seed b1 state", seeded.blocks.b1.program_status.records[1].state, "idle")
	expect("status seed b2 state", seeded.blocks.b2.program_status.records[1].state, "working")
	expect("status seed clients", #seeded.sessions["rex-s-0001"].clients, 1)

	clear_calls(host)
	host.publishes = 0
	host.program_statuses.b1 = { { id = "r-3", state = "blocked", kind = "question", updated_at = "2026-12-08T10:00:02Z" } }
	host.fire("terminal.program_status_changed", { block_id = "b1" })
	advance(host, 0.05)
	expect("status event program reads", counts(host, "block.program_status"), 1)
	expect("status event program block", host.calls[1].args.block_id, "b1")
	expect("status event process reads", counts(host, "block.process"), 0)
	expect("status event session reads", counts(host, "session.view"), 0)
	expect("status event publishes", host.publishes, 1)
	local document = snapshot(host, config)
	expect("status event b1 state", document.blocks.b1.program_status.records[1].state, "blocked")
	expect("status event b1 kind", document.blocks.b1.program_status.records[1].kind, "question")
	expect("status event b2 unchanged", document.blocks.b2.program_status.records[1].state, "working")
	local b2_read_at = document.blocks.b2.read_at

	clear_calls(host)
	host.publishes = 0
	host.program_statuses.b1 = {}
	host.fire("terminal.program_status_removed", { block_id = "b1" })
	advance(host, 0.05)
	expect("removal program reads", counts(host, "block.program_status"), 1)
	expect("removal program block", host.calls[1].args.block_id, "b1")
	expect("removal process reads", counts(host, "block.process"), 0)
	expect("removal publishes", host.publishes, 1)
	document = snapshot(host, config)
	if not state.is_array(document.blocks.b1.program_status.records) or #document.blocks.b1.program_status.records ~= 0 then
		fail("removal did not publish an empty records array")
	end
	expect("removal b2 state", document.blocks.b2.program_status.records[1].state, "working")
	expect("removal b2 read_at", document.blocks.b2.read_at, b2_read_at)
	pass("program status: an event re-reads one block, a removal resolves against Rex")
end

-- (aa2) A removal and a later change for the same block before the drain
-- coalesce into one Rex read, and the drain publishes the current state. Rex
-- events are hints with no ordering guarantee, so a change can follow a
-- removal inside one 50 ms window.
do
	local host = status_host_with({
		program_statuses = {
			b1 = { { id = "r-1", state = "idle", kind = "", updated_at = "2026-12-08T10:00:00Z" } },
		},
	})
	snapshot(host, config)
	clear_calls(host)
	host.publishes = 0
	host.fire("terminal.program_status_removed", { block_id = "b1" })
	host.program_statuses.b1 = { { id = "r-2", state = "working", kind = "", updated_at = "2026-12-08T10:00:03Z" } }
	host.fire("terminal.program_status_changed", { block_id = "b1" })
	advance(host, 0.05)
	expect("removal-then-change reads", counts(host, "block.program_status"), 1)
	expect("removal-then-change publishes", host.publishes, 1)
	local document = snapshot(host, config)
	expect("removal-then-change state", document.blocks.b1.program_status.records[1].state, "working")
	pass("program status: a change after a removal before the drain wins")
end

-- (ab) A tick polls clients once, carries a changed list in that publish, leaves
-- an unchanged list alone, and never polls program status.
do
	local host = status_host_with({
		clients = { { client_id = "c1", info = { kind = "app" } } },
		program_statuses = { b1 = { { id = "r-1", state = "idle", kind = "", updated_at = "2026-12-08T10:00:00Z" } } },
		heartbeat_mtime = os.time(),
	})
	local seeded = snapshot(host, config)
	expect("tick clients seed", #seeded.sessions["rex-s-0001"].clients, 1)
	clear_calls(host)
	host.publishes = 0
	advance(host, 1.5)
	expect("tick client polls", counts(host, "session.list_clients"), 1)
	expect("tick program polls", counts(host, "block.program_status"), 0)
	expect("tick session reads", counts(host, "session.view"), 0)
	expect("tick publishes", host.publishes, 1)
	local unchanged = snapshot(host, config)
	expect("tick unchanged clients", #unchanged.sessions["rex-s-0001"].clients, 1)

	host.clients = { { client_id = "c1", info = { kind = "app" } }, { client_id = "c2", info = { kind = "cli" } } }
	clear_calls(host)
	host.publishes = 0
	advance(host, 1.5)
	expect("changed tick client polls", counts(host, "session.list_clients"), 1)
	expect("changed tick program polls", counts(host, "block.program_status"), 0)
	expect("changed tick publishes", host.publishes, 1)
	local changed = snapshot(host, config)
	expect("changed tick client count", #changed.sessions["rex-s-0001"].clients, 2)
	expect("changed tick second kind", changed.sessions["rex-s-0001"].clients[2].kind, "cli")
	pass("tick: one client poll, a change publishes, no program-status poll")
end

-- (ac) A failed clients read publishes null, never []; a failed program-status
-- read publishes null, never records: [].
do
	local host = status_host_with({
		clients = { { client_id = "c1", info = { kind = "app" } } },
		program_statuses = { b1 = { { id = "r-1", state = "idle", kind = "", updated_at = "2026-12-08T10:00:00Z" } } },
		heartbeat_mtime = os.time(),
	})
	local seeded = snapshot(host, config)
	expect("failure seed clients", #seeded.sessions["rex-s-0001"].clients, 1)

	host.client_error = "connection refused: transport failure"
	host.logs = {}
	host.publishes = 0
	advance(host, 1.5)
	local document = snapshot(host, config)
	expect("failed clients", document.sessions["rex-s-0001"].clients, state.null)
	expect("failed clients warn", count_logs(host, "session.list_clients failed"), 1)
	expect("failed clients publish", host.publishes, 1)

	host.client_error = nil
	host.program_status_errors.b1 = "connection refused: transport failure"
	host.logs = {}
	clear_calls(host)
	host.publishes = 0
	host.fire("terminal.program_status_changed", { block_id = "b1" })
	advance(host, 0.05)
	document = snapshot(host, config)
	expect("failed program status", document.blocks.b1.program_status, state.null)
	expect("failed program status warn", count_logs(host, "block program_status b1 failed"), 1)
	expect("failed program status publishes", host.publishes, 1)
	clear_calls(host)
	host.publishes = 0
	host.fire("terminal.program_status_removed", { block_id = "b1" })
	advance(host, 0.05)
	expect("failed removal program reads", counts(host, "block.program_status"), 1)
	expect("failed removal status", snapshot(host, config).blocks.b1.program_status, state.null)
	expect("failed removal publishes", host.publishes, 0)
	pass("failure: a failed read publishes null, never an empty value")
end

-- (ad) A program-status event for a block the view does not hold is ignored:
-- it schedules no read and publishes nothing.
do
	local host = status_host_with({ heartbeat_mtime = os.time() })
	clear_calls(host)
	host.publishes = 0
	host.fire("terminal.program_status_changed", { block_id = "missing" })
	advance(host, 0.05)
	expect("foreign status event reads", counts(host, "block.program_status"), 0)
	expect("foreign status event publishes", host.publishes, 0)
	pass("program status: an event for an unknown block is ignored")
end

os.time = real_time
print("listener-script: done")
