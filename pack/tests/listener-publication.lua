-- Gas City listener: direct tests for pack/listener/publication.lua.
--
-- The publication module owns document projection, dirty-set draining and the
-- atomic state.json publish. This test loads it with no rex host at all: the
-- reads are canned functions, the clock is fixed, the warn sink records, and
-- the publish target is a scratch directory. The fake-host driver
-- (pack/tests/listener-script.lua) stays the end-to-end integration proof.
--
-- It is plain Lua 5.1. Run it under a bare lua5.1, under rex do, or through
-- pack/tests/check-listener-state.sh, which creates the scratch directories
-- and exports GC_LISTENER_PUBLICATION_TMP. One line per assertion group; the
-- first mismatch exits non-zero.

local source = (debug.getinfo(1, "S").source or ""):gsub("^@", "")
local repo = source:match("^(.*)/pack/tests/[^/]+$")
	or (arg and arg[1])
	or os.getenv("GC_REPO_ROOT")
	or "."
if repo == "" or repo == "." then
	io.stderr:write("listener-publication: cannot locate the repository root\n")
	os.exit(1)
end

local tmp = os.getenv("GC_LISTENER_PUBLICATION_TMP")
if tmp == nil or tmp == "" then
	io.stderr:write("listener-publication: set GC_LISTENER_PUBLICATION_TMP to a writable directory\n")
	os.exit(1)
end

package.path = repo .. "/pack/listener/?.lua;" .. package.path
local state = assert(require("state"))
local publication = assert(dofile(repo .. "/pack/listener/publication.lua"))

local function fail(message)
	io.stderr:write("listener-publication: " .. message .. "\n")
	os.exit(1)
end

local function pass(group)
	print("listener-publication: " .. group)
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

local function read(path)
	local f, err = io.open(path, "rb")
	if f == nil then
		fail("cannot open " .. path .. ": " .. tostring(err))
	end
	local data = f:read("*a")
	f:close()
	return data
end

-- ---------------------------------------------------------------------------
-- Projection policy.

do
	local read_at = "2026-12-17T06:00:00.000Z"
	local view = {
		label = "city",
		revision = 3,
		windows = {
			{
				window_id = "win-1",
				layers = {
					{
						blocks = {
							{ block_id = "b1" },
							{
								block_id = "b2",
								flavor = "terminal",
								label = "shell",
								owner = "gascity",
								creator_name = "com.superlogical.terminal",
								host_id = "host-1",
								extra = "dropped",
							},
						},
					},
				},
			},
			{
				label = "second",
				layers = {},
			},
		},
		clients = { { client_id = "ignored" } },
		extra = "dropped",
	}
	local entry = publication.session_entry(view, read_at)
	expect("session_entry keys", keys(entry), "active_window_id,clients,label,read_at,revision,windows")
	expect("session_entry label", entry.label, "city")
	expect("session_entry revision", entry.revision, 3)
	expect("session_entry read_at", entry.read_at, read_at)
	expect("session_entry active_window_id", entry.active_window_id, state.null)
	expect("session_entry clients", entry.clients, state.null)
	if not state.is_array(entry.windows) then
		fail("session_entry windows must be an array")
	end
	expect("session_entry window count", #entry.windows, 2)
	local first = entry.windows[1]
	expect("session_entry window keys", keys(first), "focused_block_id,label,layers,window_id")
	expect("session_entry window id", first.window_id, "win-1")
	expect("session_entry window label is null", first.label, state.null)
	expect("session_entry focused_block_id is null", first.focused_block_id, state.null)
	if not state.is_array(first.layers) then
		fail("session_entry layers must be an array")
	end
	local layer = first.layers[1]
	expect("session_entry layer keys", keys(layer), "blocks")
	if not state.is_array(layer.blocks) then
		fail("session_entry blocks must be an array")
	end
	local bare = layer.blocks[1]
	expect("session_entry bare block keys", keys(bare), "block_id,creator_name,flavor,host_id,label,owner")
	expect("session_entry bare block block_id", bare.block_id, "b1")
	expect("session_entry bare block flavor", bare.flavor, state.null)
	expect("session_entry bare block label", bare.label, "")
	expect("session_entry bare block owner", bare.owner, "")
	expect("session_entry bare block creator_name", bare.creator_name, "")
	expect("session_entry bare block host_id", bare.host_id, "")
	local full = layer.blocks[2]
	expect("session_entry full block keys", keys(full), "block_id,creator_name,flavor,host_id,label,owner")
	expect("session_entry full block flavor", full.flavor, "terminal")
	expect("session_entry full block label", full.label, "shell")
	expect("session_entry full block owner", full.owner, "gascity")
	expect("session_entry full block creator_name", full.creator_name, "com.superlogical.terminal")
	expect("session_entry full block host_id", full.host_id, "host-1")
	local second = entry.windows[2]
	expect("session_entry second window window_id", second.window_id, state.null)
	expect("session_entry second window label", second.label, "second")
	if not state.is_array(second.layers) or #second.layers ~= 0 then
		fail("session_entry empty layers must be an empty array")
	end
	pass("publication: session_entry block strings default to \"\" and refs to null")
end

do
	expect("project_clients nil reply", publication.project_clients(nil), nil)
	expect("project_clients missing clients", publication.project_clients({}), nil)
	expect("project_clients non-table reply", publication.project_clients("nope"), nil)
	expect("project_clients non-table element", publication.project_clients({ clients = { "bad" } }), nil)
	local empty = publication.project_clients({ clients = {} })
	if empty == nil or not state.is_array(empty) or #empty ~= 0 then
		fail("project_clients empty reply must be an empty array")
	end
	local clients = publication.project_clients({
		clients = {
			{ client_id = "c1", info = { kind = "app" }, extra = "dropped" },
			{ info = { kind = "peer" } },
			{ client_id = "c3" },
			{ client_id = "c4", info = "not-a-table" },
		},
	})
	if clients == nil or not state.is_array(clients) then
		fail("project_clients projected value must be an array")
	end
	expect("project_clients count", #clients, 4)
	expect("project_clients first keys", keys(clients[1]), "client_id,kind")
	expect("project_clients first id", clients[1].client_id, "c1")
	expect("project_clients first kind", clients[1].kind, "app")
	expect("project_clients default id", clients[2].client_id, state.null)
	expect("project_clients second kind", clients[2].kind, "peer")
	expect("project_clients default kind", clients[3].kind, "")
	expect("project_clients non-table info kind", clients[4].kind, "")
	pass("publication: project_clients distinguishes null from []")
end

do
	local read_at = "2026-12-17T06:00:00.000Z"
	expect("project_program_status nil reply", publication.project_program_status(nil, read_at), nil)
	expect("project_program_status missing records", publication.project_program_status({}, read_at), nil)
	expect("project_program_status non-table reply", publication.project_program_status("nope", read_at), nil)
	expect("project_program_status non-table record", publication.project_program_status({ records = { "bad" } }, read_at), nil)
	local empty = publication.project_program_status({ records = {} }, read_at)
	if empty == nil then
		fail("project_program_status empty records must not be nil")
	end
	expect("project_program_status empty keys", keys(empty), "read_at,records")
	expect("project_program_status read_at", empty.read_at, read_at)
	if not state.is_array(empty.records) or #empty.records ~= 0 then
		fail("project_program_status empty records must be an empty array")
	end
	local status = publication.project_program_status({
		records = {
			{ id = "r1", state = "idle", kind = "question", updated_at = "2026-12-08T10:00:00Z", extra = "dropped" },
			{ id = "r2", state = "working" },
			{ id = "r3", state = "blocked", kind = "x", updated_at = "" },
		},
	}, read_at)
	if status == nil or not state.is_array(status.records) then
		fail("project_program_status records must be an array")
	end
	expect("project_program_status count", #status.records, 3)
	expect("project_program_status first keys", keys(status.records[1]), "id,kind,state,updated_at")
	expect("project_program_status first updated_at", status.records[1].updated_at, "2026-12-08T10:00:00Z")
	expect("project_program_status omitted updated_at", status.records[2].updated_at, state.null)
	expect("project_program_status default kind", status.records[2].kind, "")
	expect("project_program_status empty updated_at", status.records[3].updated_at, state.null)
	pass("publication: project_program_status distinguishes null from records: []")
end

do
	local projected = publication.project_process({
		pid = 42,
		name = "bash",
		argv0 = "bash",
		path = "/bin/bash",
		user_id = 1000,
		user = "shady",
		invoked_path = "/x",
		cwd = "/tmp",
		script = "s",
	})
	expect("project_process keys", keys(projected), "argv0,name,path,pid")
	expect("project_process pid", projected.pid, 42)
	expect("project_process name", projected.name, "bash")
	expect("project_process argv0", projected.argv0, "bash")
	expect("project_process path", projected.path, "/bin/bash")
	local defaults = publication.project_process({})
	expect("project_process default pid", defaults.pid, 0)
	expect("project_process default name", defaults.name, "")
	expect("project_process default argv0", defaults.argv0, "")
	expect("project_process default path", defaults.path, "")
	expect("project_process nil is null", publication.project_process(nil), state.null)
	expect("home_string blank", publication.home_string("   "), "")
	expect("home_string nil", publication.home_string(nil), "")
	expect("home_string non-string", publication.home_string(7), "")
	expect("home_string value", publication.home_string("/home/shady"), "/home/shady")
	expect("process_entry nil is null", publication.process_entry(nil), state.null)
	local entry = publication.process_entry({
		child = { pid = 1, name = "bash", argv0 = "bash", path = "/bin/bash", cwd = "/gone" },
		foreground = nil,
		ancestors = {
			{ pid = 2, name = "rex", argv0 = "rex", path = "/usr/bin/rex", user = "shady" },
		},
		last_exit = { exit_code = 0 },
		home = "  ",
		user_id = 1,
	})
	expect("process_entry keys", keys(entry), "ancestors,child,foreground,home,last_exit")
	expect("process_entry child keys", keys(entry.child), "argv0,name,path,pid")
	expect("process_entry child pid", entry.child.pid, 1)
	expect("process_entry foreground is null", entry.foreground, state.null)
	if not state.is_array(entry.ancestors) or #entry.ancestors ~= 1 then
		fail("process_entry ancestors must be a one-element array")
	end
	expect("process_entry ancestor keys", keys(entry.ancestors[1]), "argv0,name,path,pid")
	expect("process_entry ancestor name", entry.ancestors[1].name, "rex")
	expect("process_entry last_exit", entry.last_exit.exit_code, 0)
	expect("process_entry blank home", entry.home, "")
	local bare = publication.process_entry({})
	expect("process_entry bare child", bare.child, state.null)
	expect("process_entry bare foreground", bare.foreground, state.null)
	if not state.is_array(bare.ancestors) or #bare.ancestors ~= 0 then
		fail("process_entry bare ancestors must be an empty array")
	end
	expect("process_entry bare last_exit", bare.last_exit, state.null)
	expect("process_entry bare home", bare.home, "")
	pass("publication: process projection keeps four keys and defaults")
end

do
	local function status(records, read_at)
		return publication.project_program_status({ records = records }, read_at or "t1")
	end
	local record = { id = "r1", state = "idle", kind = "q", updated_at = "2026-12-08T10:00:00Z" }
	local a = status({ record })
	local b = status({ record })
	expect("same_program_status equal", publication.same_program_status(a, b), true)
	expect("same_program_status same reference", publication.same_program_status(a, a), true)
	expect("same_program_status read_at", publication.same_program_status(a, status({ record }, "t2")), false)
	expect("same_program_status count", publication.same_program_status(a, status({ record, record })), false)
	expect(
		"same_program_status id",
		publication.same_program_status(
			a,
			status({ { id = "r2", state = "idle", kind = "q", updated_at = "2026-12-08T10:00:00Z" } })
		),
		false
	)
	expect(
		"same_program_status state",
		publication.same_program_status(
			a,
			status({ { id = "r1", state = "busy", kind = "q", updated_at = "2026-12-08T10:00:00Z" } })
		),
		false
	)
	expect(
		"same_program_status kind",
		publication.same_program_status(
			a,
			status({ { id = "r1", state = "idle", kind = "x", updated_at = "2026-12-08T10:00:00Z" } })
		),
		false
	)
	expect(
		"same_program_status updated_at value",
		publication.same_program_status(
			a,
			status({ { id = "r1", state = "idle", kind = "q", updated_at = "2026-12-08T10:00:01Z" } })
		),
		false
	)
	local with_null = status({ { id = "r1", state = "idle", kind = "q" } })
	local with_null_too = status({ { id = "r1", state = "idle", kind = "q", updated_at = "" } })
	expect("same_program_status null updated_at equal", publication.same_program_status(with_null, with_null_too), true)
	expect("same_program_status null vs value", publication.same_program_status(a, with_null), false)
	expect("same_program_status null sentinel equal", publication.same_program_status(state.null, state.null), true)
	expect("same_program_status null vs table", publication.same_program_status(state.null, a), false)
	expect("same_program_status table vs null", publication.same_program_status(a, state.null), false)
	pass("publication: same_program_status compares fields and null updated_at")
end

do
	expect("block_gone not_found", publication.block_gone("not_found"), true)
	expect("block_gone code=not_found", publication.block_gone("rpc error: code=not_found"), true)
	expect("block_gone bare code", publication.block_gone("code=not_found"), true)
	expect("block_gone session_not_found", publication.block_gone("session_not_found"), false)
	expect("block_gone session_not_found with code", publication.block_gone("session_not_found: code=not_found"), false)
	expect("block_gone transport", publication.block_gone("connection refused"), false)
	expect("block_gone suffix", publication.block_gone("not_found_today"), false)
	expect("block_gone nil", publication.block_gone(nil), false)
	expect("block_gone non-string", publication.block_gone({ code = "not_found" }), false)
	pass("publication: block_gone is definitive only for not_found")
end


-- ---------------------------------------------------------------------------
-- Refresh, drain and publication policy.

local function new_host(options)
	options = options or {}
	local host = {
		calls = {},
		warns = {},
		publishes = 0,
		clock = options.clock or "2026-12-17T06:00:00.000Z",
		directory = options.directory or (tmp .. "/listener"),
		session_id = options.session_id or "rex-s-0001",
		build_id = options.build_id or "2026.12.17+test",
		views = options.views or {},
		view_error = options.view_error or "session_not_found",
		clients = options.clients or {},
		client_error = options.client_error,
		processes = options.processes or {},
		process_errors = options.process_errors or {},
		process_missing_error = options.process_missing_error or "not_found",
		program_statuses = options.program_statuses or {},
		program_status_errors = options.program_status_errors or {},
	}
	function host.now()
		return host.clock
	end
	function host.warn(message)
		host.warns[#host.warns + 1] = message
	end
	function host.read_session()
		host.calls[#host.calls + 1] = { method = "session.view", session_id = host.session_id }
		local view = host.views[host.session_id]
		if view == nil then
			return nil, host.view_error
		end
		return copy(view), nil
	end
	function host.read_clients()
		host.calls[#host.calls + 1] = { method = "session.list_clients", session_id = host.session_id }
		if host.client_error ~= nil then
			return nil, host.client_error
		end
		return { clients = copy(host.clients) }, nil
	end
	function host.read_process(block_id)
		host.calls[#host.calls + 1] = { method = "block.process", block_id = block_id }
		local injected = host.process_errors[block_id]
		if injected ~= nil then
			return nil, injected
		end
		local snapshot = host.processes[block_id]
		if snapshot == nil then
			return nil, host.process_missing_error
		end
		return copy(snapshot), nil
	end
	function host.read_program_status(block_id)
		host.calls[#host.calls + 1] = { method = "block.program_status", block_id = block_id }
		local injected = host.program_status_errors[block_id]
		if injected ~= nil then
			return nil, injected
		end
		return { records = copy(host.program_statuses[block_id] or {}) }, nil
	end
	function host.count(method)
		local total = 0
		for _, call in ipairs(host.calls) do
			if call.method == method then
				total = total + 1
			end
		end
		return total
	end
	function host.block_order(method)
		local ids = {}
		for _, call in ipairs(host.calls) do
			if call.method == method then
				ids[#ids + 1] = call.block_id
			end
		end
		return table.concat(ids, ",")
	end
	function host.reset()
		host.calls = {}
		host.warns = {}
		host.publishes = 0
	end
	function host.start()
		local pub = publication.new({
			session_id = host.session_id,
			build_id = host.build_id,
			directory = host.directory,
			now = host.now,
			read_session = host.read_session,
			read_clients = host.read_clients,
			read_process = host.read_process,
			read_program_status = host.read_program_status,
			warn = host.warn,
		})
		local real_publish = pub.publish
		pub.publish = function(self)
			host.publishes = host.publishes + 1
			return real_publish(self)
		end
		return pub
	end
	return host
end

local function make_block_ref(id)
	return {
		block_id = id,
		flavor = "terminal",
		label = id,
		owner = "gascity",
		creator_name = "com.superlogical.terminal",
		host_id = "host-1",
	}
end

local function make_view(revision, block_ids)
	local refs = {}
	for index, id in ipairs(block_ids) do
		refs[index] = make_block_ref(id)
	end
	return {
		label = "city",
		revision = revision,
		active_window_id = "win-1",
		windows = {
			{
				window_id = "win-1",
				label = "main",
				focused_block_id = block_ids[1],
				layers = { { blocks = refs } },
			},
		},
	}
end

local function make_process(pid)
	return {
		child = { pid = pid, name = "bash", argv0 = "bash", path = "/bin/bash" },
		foreground = { pid = pid + 1, name = "agent", argv0 = "agent", path = "/usr/bin/agent" },
		ancestors = {},
		home = "/home/shady",
	}
end

local function seed_fixture(options)
	options = options or {}
	local host = new_host(options)
	host.views[host.session_id] = host.views[host.session_id] or make_view(1, { "b1", "b2" })
	host.processes.b1 = host.processes.b1 or make_process(100)
	host.processes.b2 = host.processes.b2 or make_process(200)
	return host
end

local function published(host)
	local document, err = state.decode(read(host.directory .. "/state.json"))
	if document == nil then
		fail("published document does not decode: " .. tostring(err))
	end
	return document
end

do
	local host = seed_fixture({
		clients = { { client_id = "c1", info = { kind = "app" } } },
	})
	local pub = host.start()
	if not pub:tick() then
		fail("session drain: seed tick did not publish")
	end
	host.reset()
	if pub:mark_session({ session_id = "other-session", revision = 2 }) then
		fail("session drain: a foreign session mark requested the timer")
	end
	if pub:drain() then
		fail("session drain: a foreign session mark published")
	end
	expect("session drain foreign reads", #host.calls, 0)
	expect("session drain foreign publishes", host.publishes, 0)

	host.views[host.session_id] = make_view(2, { "b2" })
	host.clients = {
		{ client_id = "c2", info = { kind = "cli" } },
		{ client_id = "c3", info = { kind = "app" } },
	}
	if not pub:mark_session({ session_id = host.session_id, revision = 2 }) then
		fail("session drain: own session mark did not request the timer")
	end
	if not pub:drain() then
		fail("session drain: drain did not publish")
	end
	expect("session drain publishes", host.publishes, 1)
	expect("session drain session reads", host.count("session.view"), 1)
	expect("session drain client reads", host.count("session.list_clients"), 1)
	expect("session drain block reads", host.count("block.process"), 0)
	local document = pub:document()
	expect("session drain revision", document.sessions[host.session_id].revision, 2)
	expect("session drain clients", #document.sessions[host.session_id].clients, 2)
	expect("session drain second client kind", document.sessions[host.session_id].clients[2].kind, "app")
	expect("session drain removed block", document.blocks.b1, nil)
	if document.blocks.b2 == nil then
		fail("session drain dropped a block still in the view")
	end
	local encoded = published(host)
	expect("session drain published revision", encoded.sessions[host.session_id].revision, 2)
	expect("session drain published clients", #encoded.sessions[host.session_id].clients, 2)
	expect("session drain published blocks", keys(encoded.blocks), "b2")
	if pub:drain() then
		fail("session drain: an empty drain published")
	end
	expect("session drain empty publishes", host.publishes, 1)
	pass("publication: session drain rereads and rereads clients, drops removed blocks, publishes once")
end

do
	local host = seed_fixture()
	host.views[host.session_id] = make_view(1, { "b1", "b2", "b3" })
	host.processes.b3 = make_process(300)
	local pub = host.start()
	if not pub:tick() then
		fail("block drain: seed tick did not publish")
	end
	host.reset()

	host.processes.b1 = make_process(101)
	host.processes.b2 = make_process(202)
	host.processes.b3 = make_process(303)
	if not pub:mark_blocks({ block_id = "b3" }) then
		fail("block drain: mark_blocks did not request the timer")
	end
	if not pub:mark_blocks({ block_id = "b1" }) then
		fail("block drain: mark_blocks b1 did not request the timer")
	end
	pub:mark_blocks({ block_id = "b2" })
	pub:mark_blocks({ block_id = "b1" })
	if not pub:drain() then
		fail("block drain: drain did not publish")
	end
	expect("block drain publishes", host.publishes, 1)
	expect("block drain order", host.block_order("block.process"), "b1,b2,b3")
	expect("block drain process reads", host.count("block.process"), 3)
	expect("block drain b1 pid", pub:document().blocks.b1.process.child.pid, 101)
	expect("block drain b2 pid", pub:document().blocks.b2.process.child.pid, 202)
	expect("block drain b3 pid", pub:document().blocks.b3.process.child.pid, 303)

	-- A transient process error keeps the previous entry, warns once and does
	-- not publish.
	host.reset()
	local before = copy(pub:document().blocks.b1)
	host.process_errors.b1 = "connection refused: transport failure"
	pub:mark_blocks({ block_id = "b1" })
	if pub:drain() then
		fail("block drain: a transient failure published")
	end
	expect("block drain transient publishes", host.publishes, 0)
	expect("block drain transient warns", #host.warns, 1)
	expect(
		"block drain transient warn text",
		host.warns[1],
		"listener: block process b1 failed: connection refused: transport failure"
	)
	expect("block drain transient read_at", pub:document().blocks.b1.read_at, before.read_at)
	expect("block drain transient pid", pub:document().blocks.b1.process.child.pid, 101)

	-- A definitive not_found drops the entry and publishes the removal.
	host.reset()
	host.process_errors.b1 = nil
	host.processes.b1 = nil
	pub:mark_blocks({ block_id = "b1" })
	if not pub:drain() then
		fail("block drain: a definitive not_found did not publish")
	end
	expect("block drain gone publishes", host.publishes, 1)
	expect("block drain gone entry", pub:document().blocks.b1, nil)
	expect("block drain gone warns", #host.warns, 0)
	expect("block drain gone published", keys(published(host).blocks), "b2,b3")

	-- A block mark with no block_id marks every known block.
	host.reset()
	host.processes.b2 = make_process(212)
	host.processes.b3 = make_process(313)
	if not pub:mark_blocks({}) then
		fail("block drain: mark_blocks all did not request the timer")
	end
	if not pub:drain() then
		fail("block drain: mark_blocks all did not publish")
	end
	expect("block drain all order", host.block_order("block.process"), "b1,b2,b3")
	expect("block drain all pid", pub:document().blocks.b3.process.child.pid, 313)
	pass("publication: block drain reads sorted dirty blocks once and keeps a transient failure")
end

do
	local host = seed_fixture({
		program_statuses = {
			b1 = { { id = "r1", state = "idle", kind = "", updated_at = "2026-12-08T10:00:00Z" } },
			b2 = { { id = "r2", state = "working", kind = "", updated_at = "2026-12-08T10:00:01Z" } },
		},
	})
	local pub = host.start()
	if not pub:tick() then
		fail("program status drain: seed tick did not publish")
	end
	host.reset()

	if pub:mark_program_status({ block_id = "missing" }) then
		fail("program status drain: an unknown block mark requested the timer")
	end
	if pub:mark_program_status(nil) then
		fail("program status drain: a nil event mark requested the timer")
	end
	if pub:drain() then
		fail("program status drain: an ignored mark published")
	end
	expect("program status drain ignored reads", #host.calls, 0)

	-- An unchanged re-read inside the same clock second is not a change.
	pub:mark_program_status({ block_id = "b1" })
	if pub:drain() then
		fail("program status drain: an unchanged re-read published")
	end
	expect("program status drain unchanged reads", host.count("block.program_status"), 1)
	expect("program status drain unchanged publishes", host.publishes, 0)
	expect("program status drain unchanged warns", #host.warns, 0)

	-- A removal and a later change in the same window coalesce into one read.
	host.reset()
	host.program_statuses.b1 = {
		{ id = "r3", state = "blocked", kind = "question", updated_at = "2026-12-08T10:00:02Z" },
	}
	pub:mark_program_status({ block_id = "b1" })
	pub:mark_program_status({ block_id = "b1" })
	if not pub:drain() then
		fail("program status drain: a changed re-read did not publish")
	end
	expect("program status drain changed reads", host.count("block.program_status"), 1)
	expect("program status drain changed publishes", host.publishes, 1)
	local document = pub:document()
	expect("program status drain changed state", document.blocks.b1.program_status.records[1].state, "blocked")
	expect("program status drain changed kind", document.blocks.b1.program_status.records[1].kind, "question")
	expect("program status drain b2 untouched", published(host).blocks.b2.program_status.records[1].state, "working")

	-- A removal resolving to an empty records array is a change.
	host.reset()
	host.program_statuses.b1 = {}
	pub:mark_program_status({ block_id = "b1" })
	if not pub:drain() then
		fail("program status drain: an empty removal did not publish")
	end
	expect("program status drain removal reads", host.count("block.program_status"), 1)
	expect("program status drain removal publishes", host.publishes, 1)
	local removed = pub:document().blocks.b1.program_status
	if not state.is_array(removed.records) or #removed.records ~= 0 then
		fail("program status drain removal did not record an empty records array")
	end
	pass("publication: program-status removal and change coalesce into one read and publish only on change")
end

do
	local host = seed_fixture({
		clients = { { client_id = "c1", info = { kind = "app" } } },
		program_statuses = {
			b1 = { { id = "r1", state = "idle", kind = "", updated_at = "2026-12-08T10:00:00Z" } },
		},
	})
	local pub = host.start()
	if not pub:tick() then
		fail("tick: the first tick did not publish")
	end
	expect("tick first publishes", host.publishes, 1)
	expect("tick first session reads", host.count("session.view"), 1)
	expect("tick first client reads", host.count("session.list_clients"), 1)
	expect("tick first process reads", host.count("block.process"), 2)
	expect("tick first program-status reads", host.count("block.program_status"), 2)
	local seeded = pub:document()
	expect("tick first sessions", keys(seeded.sessions), host.session_id)
	expect("tick first blocks", keys(seeded.blocks), "b1,b2")

	host.reset()
	if not pub:tick() then
		fail("tick: a later tick did not publish")
	end
	expect("tick later publishes", host.publishes, 1)
	expect("tick later client reads", host.count("session.list_clients"), 1)
	expect("tick later session reads", host.count("session.view"), 0)
	expect("tick later process reads", host.count("block.process"), 0)
	expect("tick later program-status reads", host.count("block.program_status"), 0)
	host.clients = {
		{ client_id = "c1", info = { kind = "app" } },
		{ client_id = "c2", info = { kind = "cli" } },
	}
	host.reset()
	if not pub:tick() then
		fail("tick: a changed-client tick did not publish")
	end
	expect("tick changed publishes", host.publishes, 1)
	expect("tick changed clients", #pub:document().sessions[host.session_id].clients, 2)
	expect("tick changed published clients", #published(host).sessions[host.session_id].clients, 2)
	expect("tick changed client reads", host.count("session.list_clients"), 1)
	expect("tick changed program-status reads", host.count("block.program_status"), 0)

	-- A failed seed publishes nothing and retries on the next tick.
	local retry = seed_fixture()
	retry.views = {}
	os.remove(retry.directory .. "/state.json")
	local retry_pub = retry.start()
	if retry_pub:tick() then
		fail("tick: a failed seed published")
	end
	expect("tick failed seed publishes", retry.publishes, 0)
	expect("tick failed seed warns", #retry.warns, 1)
	expect("tick failed seed warn text", retry.warns[1], "listener: session.view failed: session_not_found")
	local missing = io.open(retry.directory .. "/state.json", "rb")
	if missing ~= nil then
		missing:close()
		fail("tick: a failed seed wrote a state file")
	end
	retry.views[retry.session_id] = make_view(4, { "b1" })
	retry.reset()
	if not retry_pub:tick() then
		fail("tick: the retried seed did not publish")
	end
	expect("tick retried publishes", retry.publishes, 1)
	expect("tick retried session reads", retry.count("session.view"), 1)
	expect("tick retried sessions", keys(published(retry).sessions), retry.session_id)
	pass("publication: first tick seeds and publishes, later ticks poll clients only and always republish; failed seed publishes nothing and retries")
end

do
	local host = seed_fixture()
	local pub = host.start()
	expect("publish direct result", pub:publish(), true)
	expect("publish direct count", host.publishes, 1)
	local leftover = io.open(host.directory .. "/state.json.tmp", "rb")
	if leftover ~= nil then
		leftover:close()
		fail("publish left a state.json.tmp behind")
	end
	local document = published(host)
	expect("publish schema", document.schema, "rex.listener.state.v2")
	expect("publish build id", document.build_id, host.build_id)

	local frozen = tmp .. "/frozen/listener"
	local frozen_host = new_host({ directory = frozen })
	local frozen_pub = frozen_host.start()
	local ok, result = pcall(function()
		return frozen_pub:publish()
	end)
	if not ok then
		fail("publish raised on a failed write: " .. tostring(result))
	end
	expect("publish frozen result", result, false)
	expect("publish frozen warns", #frozen_host.warns, 1)
	if frozen_host.warns[1] == nil or not frozen_host.warns[1]:find("listener: publish failed: ", 1, true) then
		fail("publish frozen warn text: " .. tostring(frozen_host.warns[1]))
	end
	local absent = io.open(frozen .. "/state.json", "rb")
	if absent ~= nil then
		absent:close()
		fail("a failed publish created a state file")
	end
	local keep = io.open(frozen .. "/state.json.tmp/keep", "rb")
	if keep == nil then
		fail("the frozen state.json.tmp directory was removed")
	end
	keep:close()
	pass("publication: publish is atomic and a failed publish cleans up and warns")
end

print("listener-publication: done")
