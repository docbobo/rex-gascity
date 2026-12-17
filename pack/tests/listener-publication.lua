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

print("listener-publication: done")
