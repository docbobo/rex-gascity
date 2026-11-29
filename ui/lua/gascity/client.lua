-- The only place that talks to the pack's `gc rex ui` backend.
--
-- Every value that leaves or enters here is one argument or one decoded field.
-- The pane directory and the city are positional parameters of a fixed `sh -c`
-- wrapper, so neither can become shell source. The reply is decoded once and
-- its shape checked here, at the boundary; the rest of the tree trusts the
-- values this module returns.

local catalogue = require("gascity.catalogue")
local text = require("gascity.text")

local M = {}

local SHELL = "/bin/sh"

-- The wrapper without a city: gc walks up from the pane's directory.
local NO_CITY = 'cd "$1" && shift && exec gc rex ui "$@"'

-- The wrapper with a pinned city: gc takes the root before the binding and
-- does not walk up from a path.
local WITH_CITY = 'cd "$1" && city=$2 && shift 2 && exec gc --city "$city" rex ui "$@"'

-- The wrapper for core gc, used only to list cities. It never reaches the
-- pack command, because there is no city to build one from.
local CORE = 'cd "$1" && shift && exec gc "$@"'

-- The argv for one call. `words` follow `rex ui` (or `gc` for the core call).
-- A leading `~` is expanded by the caller, not here.
function M.words(cwd, city, words)
	cwd = cwd or city or "/"

	local argv
	if city == nil or city == "" then
		argv = { SHELL, "-c", NO_CITY, "sh", cwd }
	else
		argv = { SHELL, "-c", WITH_CITY, "sh", cwd, city }
	end
	for _, word in ipairs(words or {}) do
		argv[#argv + 1] = tostring(word)
	end
	return argv
end

-- The argv for core `gc <words>`, run from `cwd`.
function M.core_words(cwd, words)
	local argv = { SHELL, "-c", CORE, "sh", cwd or "/" }
	for _, word in ipairs(words or {}) do
		argv[#argv + 1] = tostring(word)
	end
	return argv
end

-- One failed step, naming the step and keeping the backend's stderr.
local function failed(step, result)
	local detail = text.trim(result.stderr or "")
	local message = step .. " failed with exit " .. tostring(result.code)
	if detail ~= "" then
		message = message .. ": " .. detail
	end
	return message
end
M.failed = failed

-- Runs one argv. A process that could not start is its own failure; a nonzero
-- exit is the caller's to interpret. Exit 127 is the wrapper's report of a
-- missing gc, and is named here so every caller says the same thing.
function M.exec_argv(argv, step)
	local result, err = rex.exec(argv)
	if result == nil then
		return nil, step .. " could not run: " .. tostring(err)
	end
	if result.code == 127 then
		return nil, step .. ": gc is not on PATH. Install Gas City, or run through gc."
	end
	return result
end

-- Runs `gc rex ui <words>` in `cwd`, against `city` when one is pinned.
function M.exec(cwd, city, words)
	local step = "gc rex ui " .. tostring((words or {})[1] or "")
	return M.exec_argv(M.words(cwd, city, words), step)
end

-- Decodes one reply. A reply that is not JSON is a boundary failure: the text
-- is not passed on, and the error names the step that produced it.
function M.decode(source, step)
	local value, err = rex.json.decode(source)
	if value == nil then
		return nil, step .. ": reply is not JSON: " .. tostring(err or "no value")
	end
	if type(value) ~= "table" then
		return nil, step .. ": reply is not a JSON object"
	end
	return value
end

-- Checks the backend's pack identity and UI protocol. Returns true, or nil and
-- a message naming both the protocol this tree speaks and what the city's pack
-- reported.
function M.protocol(cwd, city)
	local step = "gc rex ui protocol"
	local result, err = M.exec(cwd, city, { "protocol", "--json" })
	if result == nil then
		return nil, err
	end
	if result.code ~= 0 then
		return nil, failed(step, result)
	end

	local reply, derr = M.decode(result.stdout, step)
	if reply == nil then
		return nil, derr
	end

	if reply.pack ~= catalogue.pack then
		return nil,
			string.format(
				"this UI talks to pack %q; the city's `rex` pack reports %q",
				catalogue.pack,
				tostring(reply.pack)
			)
	end

	local spoken = {}
	if type(reply.protocols) == "table" then
		for _, value in ipairs(reply.protocols) do
			spoken[#spoken + 1] = tostring(value)
			if value == catalogue.protocol then
				return true
			end
		end
	end

	local list = "[" .. table.concat(spoken, ", ") .. "]"
	return nil,
		string.format(
			"this UI speaks ui protocol %d; the city's `rex` pack speaks %s. Update the pack or the UI.",
			catalogue.protocol,
			list
		)
end

-- True when a whereami failure means the pane simply has no city. The backend
-- says so itself; gc's own wording is matched too, because the pack command
-- does not exist until a city is found. gc's exact wording is unverified.
local function cityless(detail)
	local lower = string.lower(detail)
	return detail:find("GC_CITY_PATH is not set", 1, true) ~= nil
		or lower:find("no city", 1, true) ~= nil
		or lower:find("unknown command", 1, true) ~= nil
end

-- The city pin: { name, root }, built from one whereami reply so the name is
-- always read from the root it names. Returns pin, or nil, error and a kind
-- ("no-city", "missing", or nil).
function M.whereami(cwd, city)
	local step = "gc rex ui whereami"
	local result, err = M.exec(cwd, city, { "whereami", "--json" })
	if result == nil then
		return nil, err, "missing"
	end
	if result.code ~= 0 then
		local detail = text.trim(result.stderr or "")
		if cityless(detail) then
			return nil, detail ~= "" and detail or "no city was found for this directory", "no-city"
		end
		return nil, failed(step, result)
	end

	local reply, derr = M.decode(result.stdout, step)
	if reply == nil then
		return nil, derr
	end
	local found = reply.city
	if type(found) ~= "table" then
		return nil, step .. ": reply names no city"
	end
	if type(found.root) ~= "string" or found.root == "" or found.root:sub(1, 1) ~= "/" then
		return nil, step .. ": reply has no absolute city root"
	end
	if type(found.name) ~= "string" or found.name == "" then
		return nil, step .. ": reply has no city name"
	end
	return { name = found.name, root = found.root }
end

-- The cities core gc knows about: a list of { name, path }, or nil and an
-- error. Used only when the pane has no city.
function M.cities(cwd)
	local step = "gc cities"
	local result, err = M.exec_argv(M.core_words(cwd, { "cities", "--json" }), step)
	if result == nil then
		return nil, err
	end
	if result.code ~= 0 then
		return nil, failed(step, result)
	end
	local reply, derr = M.decode(result.stdout, step)
	if reply == nil then
		return nil, derr
	end
	if type(reply.cities) ~= "table" then
		return nil, step .. ": reply lists no cities"
	end
	local list = {}
	for _, entry in ipairs(reply.cities) do
		if type(entry) == "table" and type(entry.path) == "string" and entry.path ~= "" then
			list[#list + 1] = {
				name = type(entry.name) == "string" and entry.name or text.basename(entry.path),
				path = entry.path,
			}
		end
	end
	return list
end

-- Dispatches one action to the pinned root, exactly once. `args` is a table of
-- collected values, each passed as its own `--name value` pair. Returns the
-- success reply, or nil and the failure the backend reported.
function M.run(pin, id, args)
	local step = "gc rex ui run " .. tostring(id)
	local words = { "run", id }

	local names = {}
	for name in pairs(args or {}) do
		names[#names + 1] = name
	end
	table.sort(names)
	for _, name in ipairs(names) do
		words[#words + 1] = "--" .. name
		words[#words + 1] = tostring(args[name])
	end
	words[#words + 1] = "--json"

	local result, err = M.exec(pin.root, pin.root, words)
	if result == nil then
		return nil, err
	end

	local reply, derr = M.decode(result.stdout, step)
	if reply == nil then
		if result.code ~= 0 then
			return nil, failed(step, result)
		end
		return nil, derr
	end

	if reply.ok == true then
		if result.code ~= 0 then
			return nil, failed(step, result)
		end
		if type(reply.output) ~= "string" or reply.output == "" then
			return nil, step .. ": the backend reported success with no output"
		end
		return reply
	end

	local message = step .. " failed"
	if type(reply.error) == "string" and reply.error ~= "" then
		message = reply.error
	end
	if type(reply.data) == "table" and reply.data.exit_code ~= nil then
		message = message .. " (gc exit " .. tostring(reply.data.exit_code) .. ")"
	end
	return nil, message
end

return M
