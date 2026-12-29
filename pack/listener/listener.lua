-- Gas City listener: watches one Rex session and publishes the state file.
--
-- ADR-0043: one long-lived `rex do` script per city replaces a `rex` process
-- launch with a file read. This script is the writer. It registers handlers for
-- the two kinds of change that matter, marks a session or a block dirty, and a
-- 50 ms timer coalesces the marks into one re-read per dirty target. Nothing is
-- ever applied as a delta: an event is only a hint to re-read.
--
-- It writes `D/listener/state.json` in the `rex.listener.state.v2` format
-- (`docs/listener-state.md`, `pack/listener/publication.lua`), with a temporary
-- file and `os.rename` so a reader never sees a torn document. A 1-2 s tick
-- republishes the in-memory document so `published_at` doubles as a liveness
-- proof, and exits when the provider's heartbeat file goes stale.
--
-- This file is the host adapter: configuration validation, event and timer
-- registration, heartbeat checks and raw reads stay here; presentation and
-- publication policy lives in `pack/listener/publication.lua`.
--
-- Configuration (all four required; the runbook is `docs/listener.md`):
--   GC_REX_LISTENER_SESSION      the one session this city owns
--   GC_REX_LISTENER_STATE_DIR    D, the city state directory
--   GC_REX_LISTENER_HEARTBEAT    the file the provider touches
--   GC_REX_LISTENER_BUILD_ID     this build's identity, stamped verbatim
-- Optional:
--   GC_REX_LISTENER_TICK_MS      republish interval in ms, default 1500,
--                                clamped to [1000, 2000]
--   GC_REX_LISTENER_STALE_AFTER  heartbeat age in seconds, default 30
--
-- The script is plain Lua 5.1 and calls only documented `rex do` host APIs
-- plus os/io. Requiring it (as `pack/tests/listener-script.lua` does) returns
-- the module without running; `rex do pack/listener/listener.lua` runs it.

local M = {}

local function script_root()
	local source = (debug.getinfo(1, "S").source or ""):gsub("^@", "")
	local root = source:match("^(.*)/[^/]+$")
	if root ~= nil and root ~= "" then
		return root
	end
	return (arg and arg[1]) or os.getenv("GC_REPO_ROOT") or "."
end

local here = script_root()
local publication = dofile(here .. "/publication.lua")

local function timestamp()
	return os.date("!%Y-%m-%dT%H:%M:%S", os.time()) .. ".000Z"
end

local function env(name)
	local value = os.getenv(name)
	if value == nil then
		return nil
	end
	return value
end

local function number_or(value, default)
	local parsed = tonumber(value)
	if parsed == nil then
		return default
	end
	return parsed
end

-- M.config_from_env reads the documented variables and applies the documented
-- defaults. It does not validate; M.run does, before any host call.
function M.config_from_env()
	local tick_ms = number_or(env("GC_REX_LISTENER_TICK_MS"), 1500)
	if tick_ms < 1000 then
		tick_ms = 1000
	elseif tick_ms > 2000 then
		tick_ms = 2000
	end
	return {
		session = env("GC_REX_LISTENER_SESSION"),
		state_dir = env("GC_REX_LISTENER_STATE_DIR"),
		heartbeat = env("GC_REX_LISTENER_HEARTBEAT"),
		build_id = env("GC_REX_LISTENER_BUILD_ID"),
		tick_ms = tick_ms,
		stale_after = number_or(env("GC_REX_LISTENER_STALE_AFTER"), 30),
	}
end

local function blank(value)
	return value == nil or type(value) ~= "string" or value:match("^%s*$") ~= nil
end

-- M.run(config) is the whole script. It returns nothing; it keeps running on
-- the host's event loop until rex.stop, or returns after its last host call
-- when the host has no timers.
function M.run(config)
	config = config or M.config_from_env()

	local missing = false
	local required = {
		{ "GC_REX_LISTENER_SESSION", config.session },
		{ "GC_REX_LISTENER_STATE_DIR", config.state_dir },
		{ "GC_REX_LISTENER_HEARTBEAT", config.heartbeat },
		{ "GC_REX_LISTENER_BUILD_ID", config.build_id },
	}
	for _, item in ipairs(required) do
		if blank(item[2]) then
			io.stderr:write("listener: " .. item[1] .. " is required and must not be blank\n")
			missing = true
		end
	end
	if missing then
		rex.stop(2)
		return
	end

	local existing = rex.exec({ "test", "-d", config.state_dir })
	if existing == nil or existing.code ~= 0 then
		io.stderr:write("listener: GC_REX_LISTENER_STATE_DIR " .. config.state_dir .. " is not an existing directory\n")
		rex.stop(2)
		return
	end

	local directory = config.state_dir .. "/listener"
	local made = rex.exec({ "mkdir", "-p", directory })
	if made == nil or made.code ~= 0 then
		io.stderr:write("listener: cannot create " .. directory .. "\n")
		rex.stop(2)
		return
	end

	local pub = publication.new({
		session_id = config.session,
		build_id = config.build_id,
		directory = directory,
		now = timestamp,
		read_session = function()
			return rex.call("session.view", { session_id = config.session })
		end,
		read_clients = function()
			return rex.call("session.list_clients", { session_id = config.session })
		end,
		read_process = function(block_id)
			return rex.block.call("com.superlogical.terminal", "process", { block_id = block_id })
		end,
		read_program_status = function(block_id)
			return rex.block.call("com.superlogical.terminal", "program_status", { block_id = block_id })
		end,
		warn = function(message)
			rex.log("warn", message)
		end,
	})

	-- Handlers only mark a target dirty. The 50 ms timer then re-reads each
	-- dirty target once, whatever the number of events in the window.
	local pending = nil
	local schedule, drain

	schedule = function()
		if pending ~= nil then
			return
		end
		pending = rex.after(0.05, drain)
	end

	drain = function()
		pending = nil
		pub:drain()
	end

	rex.on("session_view_changed", function(event)
		if pub:mark_session(event) then
			schedule()
		end
	end)
	rex.on("terminal.process_changed", function(event)
		if pub:mark_blocks(event) then
			schedule()
		end
	end)
	rex.on("terminal.child_exited", function(event)
		if pub:mark_blocks(event) then
			schedule()
		end
	end)
	rex.on("terminal.program_status_changed", function(event)
		if pub:mark_program_status(event) then
			schedule()
		end
	end)
	rex.on("terminal.program_status_removed", function(event)
		if pub:mark_program_status(event) then
			schedule()
		end
	end)

	-- Heartbeat: the provider touches the file; the listener exits when it stops
	-- being touched. A missing or unreadable file is stale by contract
	-- (`docs/listener.md`, "How it ends"), so the run ends instead of
	-- watching forever. The body names the provider's build id; a different id
	-- is a listener this build must not keep publishing for, and an empty or
	-- unrecognizable body is no claim.
	local heartbeat_body_warned = false
	local function heartbeat_mtime()
		local result = rex.exec({ "stat", "-c", "%Y", config.heartbeat })
		if result == nil or result.code ~= 0 then
			result = rex.exec({ "stat", "-f", "%m", config.heartbeat })
		end
		if result == nil or result.code ~= 0 then
			return nil
		end
		return tonumber((result.stdout or ""):match("^%s*(%-?%d+)"))
	end

	-- heartbeat_body reads the provider's one-line build id, capped so a bogus
	-- file cannot block or grow the read. Only a regular file is read: opening a
	-- FIFO or a device could block the synchronous tick, and the provider only
	-- ever writes a regular file here, so any other entry is no claim. The id
	-- shape is the one the provider writes, `<version>+<revision>`
	-- (provider/internal/provider/listenerbuildid.go), so a bare token such as
	-- "garbage" is not an identity claim.
	local function heartbeat_body()
		local regular = rex.exec({ "test", "-f", config.heartbeat })
		if regular == nil or regular.code ~= 0 then
			return nil
		end
		local file = io.open(config.heartbeat, "rb")
		if file == nil then
			return nil
		end
		local body = file:read(512)
		file:close()
		if type(body) ~= "string" then
			return nil
		end
		local first = body:match("^[^\r\n]*") or ""
		local token = first:match("^%s*(.-)%s*$")
		if token == nil or token == "" or token:match("^%S+%+%S+$") == nil then
			return nil
		end
		return token
	end

	pub:tick()

	rex.every(config.tick_ms / 1000, function()
		local mtime = heartbeat_mtime()
		if mtime == nil then
			rex.log("warn", "listener: the provider heartbeat is missing or unreadable; exiting")
			rex.stop(0)
			return
		end
		if os.time() - mtime > config.stale_after then
			rex.log("warn", "listener: the provider heartbeat is stale; exiting")
			rex.stop(0)
			return
		else
			local body = heartbeat_body()
			if body ~= nil and body ~= config.build_id then
				if not heartbeat_body_warned then
					heartbeat_body_warned = true
					rex.log("warn", "listener: the provider heartbeat names build " .. body .. "; exiting")
				end
				rex.stop(0)
				return
			end
		end
		pub:tick()
	end)
end

-- `rex do` runs this file as a chunk; `require` passes a module name. Only the
-- former starts the listener, so a test can load it and drive M.run directly.
--
-- `rex do` encodes the chunk's return value as JSON, so the chunk must return
-- nothing on the `rex do` path: returning the module would encode its functions
-- (`cannot encode Lua function as JSON`) and kill the listener right after its
-- first publish. `require` still gets M, because its call passes the module
-- name and skips the run.
if ... == nil then
	M.run(M.config_from_env())
	return
end

return M
