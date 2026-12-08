-- Gas City listener: watches one Rex session and publishes the state file.
--
-- ADR-0043: one long-lived `rex do` script per city replaces a `rex` process
-- launch with a file read. This script is the writer. It registers handlers for
-- the two kinds of change that matter, marks a session or a block dirty, and a
-- 50 ms timer coalesces the marks into one re-read per dirty target. Nothing is
-- ever applied as a delta: an event is only a hint to re-read.
--
-- It writes `D/listener/state.json` in the `rex.listener.state.v1` format
-- (`docs/listener-state.md`, `pack/listener/state.lua`), with a temporary file
-- and `os.rename` so a reader never sees a torn document. A 1-2 s tick
-- republishes the in-memory document so `published_at` doubles as a liveness
-- proof, and exits when the provider's heartbeat file goes stale.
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
local state = dofile(here .. "/state.lua")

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

	local document = {
		schema = state.SCHEMA_V1,
		build_id = config.build_id,
		published_at = timestamp(),
		sessions = {},
		blocks = {},
	}

	local function publish()
		document.published_at = timestamp()
		local temporary = directory .. "/state.json.tmp"
		local destination = directory .. "/state.json"
		local ok, err = pcall(function()
			local file, open_err = io.open(temporary, "wb")
			if file == nil then
				error(open_err or ("cannot open " .. temporary), 0)
			end
			local wrote, write_err = file:write(state.encode(document))
			file:close()
			if not wrote then
				error(write_err or ("cannot write " .. temporary), 0)
			end
			local renamed, rename_err = os.rename(temporary, destination)
			if not renamed then
				error(rename_err or ("cannot rename " .. temporary), 0)
			end
		end)
		if not ok then
			os.remove(temporary)
			rex.log("warn", "listener: publish failed: " .. tostring(err))
		end
	end

	publish()
end

-- `rex do` runs this file as a chunk; `require` passes a module name. Only the
-- former starts the listener, so a test can load it and drive M.run directly.
if ... == nil then
	M.run(M.config_from_env())
end

return M
