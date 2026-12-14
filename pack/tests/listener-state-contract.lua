-- Gas City listener: the shared contract test for the state file.
--
-- The Go parser in provider/internal/listenerstate and the Lua codec in
-- pack/listener/state.lua are both supposed to read the same document. This
-- script is the drift test: it decodes the committed fixture, re-encodes what
-- it decoded, and compares key sets, value kinds and values against the
-- original. A rename or a type change on either side fails here. It also
-- pins the string escapes: `\uXXXX` decodes to UTF-8, and an escape that
-- names no Unicode scalar value is rejected.
--
-- It is plain Lua 5.1 and calls no rex.* API. Run it under `rex do`, a bare
-- lua5.1, or `check-listener-state.sh`. One line per assertion group; the
-- first mismatch exits non-zero.

local source = (debug.getinfo(1, "S").source or ""):gsub("^@", "")
local repo = source:match("^(.*)/pack/tests/[^/]+$")
	or (arg and arg[1])
	or os.getenv("GC_REPO_ROOT")
	or "."
if repo == "" or repo == "." then
	io.stderr:write("listener-state-contract: cannot locate the repository root\n")
	os.exit(1)
end

package.path = repo .. "/pack/listener/?.lua;" .. package.path
local state = assert(require("state"))

local function fail(message)
	io.stderr:write("listener-state-contract: " .. message .. "\n")
	os.exit(1)
end

local function pass(group)
	print("listener-state-contract: " .. group)
end

local function read(path, mode)
	local f, err = io.open(path, mode or "rb")
	if f == nil then
		fail("cannot open " .. path .. ": " .. tostring(err))
	end
	local data = f:read("*a")
	f:close()
	return data
end

local fixture = repo .. "/testdata/listener-state/state.v2.json"
local document = read(fixture)

local state_value, decode_err = state.decode(document)
if state_value == nil then
	fail("decode of the fixture failed: " .. tostring(decode_err))
end
pass("decodes the committed fixture")

if state_value.schema ~= "rex.listener.state.v2" then
	fail("schema is " .. tostring(state_value.schema))
end
if state_value.build_id ~= "2026.12.02+669e4ae" then
	fail("build_id is " .. tostring(state_value.build_id))
end
if state_value.published_at ~= "2026-12-08T10:22:31.412Z" then
	fail("published_at is " .. tostring(state_value.published_at))
end
pass("envelope: schema, build_id and published_at")

local session_count = 0
for _ in pairs(state_value.sessions) do
	session_count = session_count + 1
end
if session_count ~= 2 then
	fail("expected 2 sessions, got " .. session_count)
end
local city = state_value.sessions["rex-s-0001"]
if city == nil then
	fail("session rex-s-0001 is missing")
end
if city.label ~= "[city] Shady Sands" or city.revision ~= 7 then
	fail("session rex-s-0001 label/revision: " .. tostring(city.label) .. "/" .. tostring(city.revision))
end
if city.active_window_id ~= "rex-w-0001" or #city.windows ~= 1 then
	fail("session rex-s-0001 active_window_id/windows")
end
if not state.is_array(city.clients) or #city.clients ~= 0 then
	fail("session rex-s-0001 clients must be a non-nil empty array")
end
if city.windows[1].layers[1].blocks[1].creator_name ~= "mayor" then
	fail("session rex-s-0001 first layer block creator_name")
end
local other = state_value.sessions["rex-s-0002"]
if other == nil or #other.windows ~= 2 then
	fail("session rex-s-0002 must carry two windows")
end
if other.active_window_id ~= other.windows[2].window_id then
	fail("session rex-s-0002 active_window_id is not one of its windows")
end
if not state.is_array(other.clients) or #other.clients ~= 2 then
	fail("session rex-s-0002 clients must be a two-element array")
end
if other.clients[1].client_id ~= "rex-c-0001" or other.clients[1].kind ~= "app" then
	fail("session rex-s-0002 first client values")
end
if other.clients[2].client_id ~= "rex-c-0002" or other.clients[2].kind ~= "cli" then
	fail("session rex-s-0002 second client values")
end
pass("sessions: two, the second with two windows")

local block_count = 0
for _ in pairs(state_value.blocks) do
	block_count = block_count + 1
end
if block_count ~= 3 then
	fail("expected 3 blocks, got " .. block_count)
end
pass("blocks: three entries")

local a = state_value.blocks["rex-b-0001"]
if a == nil or not state.is_null(a.process.foreground) then
	fail("block rex-b-0001 must have a null foreground")
end
if not state.is_array(a.process.ancestors) or #a.process.ancestors ~= 0 then
	fail("block rex-b-0001 must have an empty ancestors array")
end
if not state.is_null(a.process.last_exit) or not state.is_null(a.process.child) then
	fail("block rex-b-0001 child/last_exit must be null")
end
if not state.is_null(a.program_status) then
	fail("block rex-b-0001 program_status must be null")
end
pass("block A: null foreground, empty ancestors, null program_status")

local b = state_value.blocks["rex-b-0002"]
if b == nil or not state.is_array(b.process.ancestors) or #b.process.ancestors ~= 2 then
	fail("block rex-b-0002 must have a two-element ancestors array")
end
if b.process.ancestors[1].pid ~= 4000 or b.process.ancestors[2].argv0 ~= "sh" then
	fail("block rex-b-0002 ancestors values")
end
if b.process.last_exit == nil or b.process.last_exit.exit_code ~= 137 then
	fail("block rex-b-0002 last_exit.exit_code")
end
if b.process.child.pid ~= 4101 or b.process.foreground.name ~= "pi" then
	fail("block rex-b-0002 child/foreground values")
end
if type(b.program_status) ~= "table" or not state.is_array(b.program_status.records) or #b.program_status.records ~= 0 then
	fail("block rex-b-0002 program_status must carry an empty records array")
end
pass("block B: ancestors, last_exit and an empty program_status read")

local c = state_value.blocks["rex-b-0003"]
if c == nil or c.process.foreground == nil or c.process.foreground.pid ~= 4200 then
	fail("block rex-b-0003 must have a populated foreground")
end
if not state.is_array(c.process.ancestors) or #c.process.ancestors ~= 0 then
	fail("block rex-b-0003 must have an empty ancestors array")
end
if type(c.program_status) ~= "table" or #c.program_status.records ~= 2 then
	fail("block rex-b-0003 program_status must carry two records")
end
if c.program_status.records[1].state ~= "working" or c.program_status.records[1].kind ~= "" then
	fail("block rex-b-0003 first record values")
end
if c.program_status.records[1].updated_at ~= "2026-12-08T10:22:30Z" then
	fail("block rex-b-0003 first record updated_at")
end
if not state.is_null(c.program_status.records[2].updated_at) then
	fail("block rex-b-0003 second record updated_at must be null")
end
pass("block C: populated foreground, empty ancestors and program-status records")

-- R11 (docs/listener-state.md): the fixture is the projected form of a
-- block.method process snapshot, not that response copied whole. A dropped
-- field (user_id, user, invoked_path, cwd, script) or an already-absent
-- ancestors would make the committed fixture a document no correct writer
-- could publish, and the Lua writer inherits this shape from the fixture.
local function keys_of(value, label)
	if type(value) ~= "table" then
		fail(label .. " is not an object")
	end
	local keys = {}
	for key in pairs(value) do
		keys[#keys + 1] = key
	end
	table.sort(keys)
	return keys
end

local function same_keys(value, expected, label)
	local keys = keys_of(value, label)
	local got = table.concat(keys, ",")
	local want = table.concat(expected, ",")
	if got ~= want then
		fail(label .. " has keys {" .. got .. "}, want {" .. want .. "}")
	end
end

local session_keys = { "active_window_id", "clients", "label", "read_at", "revision", "windows" }
local client_keys = { "client_id", "kind" }
local block_keys = { "process", "program_status", "read_at" }
local program_status_keys = { "read_at", "records" }
local program_status_record_keys = { "id", "kind", "state", "updated_at" }
local process_keys = { "ancestors", "child", "foreground", "home", "last_exit" }
local process_info_keys = { "argv0", "name", "path", "pid" }
for id, session in pairs(state_value.sessions) do
	same_keys(session, session_keys, "session " .. id)
	if not state.is_null(session.clients) then
		for index, client in ipairs(session.clients) do
			same_keys(client, client_keys, "session " .. id .. " clients[" .. index .. "]")
		end
	end
end
for id, block in pairs(state_value.blocks) do
	same_keys(block, block_keys, "block " .. id)
	if not state.is_null(block.program_status) then
		same_keys(block.program_status, program_status_keys, "block " .. id .. " program_status")
		for index, record in ipairs(block.program_status.records) do
			same_keys(record, program_status_record_keys, "block " .. id .. " program_status.records[" .. index .. "]")
		end
	end
	same_keys(block.process, process_keys, "block " .. id .. " process")
	for _, slot in ipairs({ "child", "foreground" }) do
		if not state.is_null(block.process[slot]) then
			same_keys(block.process[slot], process_info_keys, "block " .. id .. " " .. slot)
		end
	end
	for index, info in ipairs(block.process.ancestors) do
		same_keys(info, process_info_keys, "block " .. id .. " ancestors[" .. index .. "]")
	end
end
pass("contract keys: session clients, block program_status and four-field processes")

local encoded = state.encode(state_value)
local prefix = '{"schema":"rex.listener.state.v2","build_id":"2026.12.02+669e4ae"'
if encoded:sub(1, #prefix) ~= prefix then
	fail("encode does not begin with the envelope in contract order: " .. encoded:sub(1, 80))
end
if encoded:find('"revision":7,', 1, true) == nil then
	fail("encode must emit revision as an integer with no decimal point")
end
if encoded:find('"revision":7.0', 1, true) ~= nil then
	fail("encode emitted a decimal revision")
end
pass("encode: envelope order and integer revision")

local round_trip, round_err = state.decode(encoded)
if round_trip == nil then
	fail("encode output does not decode: " .. tostring(round_err))
end

local function kind(value)
	if value == state.null then
		return "null"
	end
	local t = type(value)
	if t == "table" then
		return state.is_array(value) and "array" or "object"
	end
	return t
end

local function compare(a, b, path)
	local ka, kb = kind(a), kind(b)
	if ka ~= kb then
		fail(path .. ": kind " .. ka .. " became " .. kb)
	end
	if ka == "object" then
		local count_a, count_b = 0, 0
		for key in pairs(a) do
			count_a = count_a + 1
			if b[key] == nil then
				fail(path .. ": key " .. tostring(key) .. " disappeared")
			end
			compare(a[key], b[key], path .. "." .. tostring(key))
		end
		for _ in pairs(b) do
			count_b = count_b + 1
		end
		if count_a ~= count_b then
			fail(path .. ": key count " .. count_a .. " became " .. count_b)
		end
	elseif ka == "array" then
		if #a ~= #b then
			fail(path .. ": element count " .. #a .. " became " .. #b)
		end
		for index = 1, #a do
			compare(a[index], b[index], path .. "[" .. index .. "]")
		end
	elseif a ~= b then
		fail(path .. ": value " .. tostring(a) .. " became " .. tostring(b))
	end
end

compare(state_value, round_trip, "state")
pass("re-encode: same keys, kinds and values")

-- A `\uXXXX` escape names a Unicode scalar value, not a byte. The contract
-- does not restrict strings to ASCII, so the codec decodes the escape to its
-- UTF-8 bytes and rejects an escape that names no scalar value (a lone
-- surrogate, a truncated unit, a non-hex digit) instead of inventing a byte.
local function decode_schema(escaped)
	local decoded, decode_error = state.decode('{"schema":"' .. escaped .. '"}')
	if decoded == nil then
		return nil, decode_error
	end
	return decoded.schema
end

local values = {
	{ escape = "\\u4e2d", expect = "\228\184\173", name = "U+4E2D" },
	{ escape = "\\u00e9", expect = "\195\169", name = "U+00E9" },
	{ escape = "\\u0041", expect = "A", name = "U+0041 (ASCII)" },
	{ escape = "\\ud83d\\ude00", expect = "\240\159\152\128", name = "U+1F600 (surrogate pair)" },
}
for _, case in ipairs(values) do
	local got = decode_schema(case.escape)
	if got ~= case.expect then
		fail("decode " .. case.escape .. " must yield the UTF-8 bytes of " .. case.name)
	end
end
pass("decode: \\u escapes become UTF-8, including a surrogate pair")

local key_holder = state.decode('{"schema":"v1","\\u4e2d":"\228\184\173"}')
if key_holder == nil or key_holder["\228\184\173"] ~= "\228\184\173" then
	fail("a \\u escape in a key must decode to UTF-8 like a value")
end
pass("decode: a \\u escape in an object key becomes UTF-8")

local invalid = {
	{ escape = "\\ud83d", name = "a lone high surrogate" },
	{ escape = "\\ude00", name = "a lone low surrogate" },
	{ escape = "\\ud83dx", name = "a high surrogate followed by text" },
	{ escape = "\\ud83d\\u0041", name = "a high surrogate followed by a non-surrogate" },
	{ escape = "\\u12g4", name = "a non-hex digit" },
	{ escape = "\\u12", name = "a truncated unit" },
}
for _, case in ipairs(invalid) do
	local got, decode_error = decode_schema(case.escape)
	if got ~= nil or decode_error == nil then
		fail("decode must reject " .. case.name .. " (" .. case.escape .. ")")
	end
end
pass("decode: rejects a lone surrogate, a non-hex digit and a truncated unit")

local unicode_document = '{"schema":"rex.listener.state.v1","build_id":"b","published_at":"t","sessions":{"s-1":{"label":"\\u4e2d\\u00e9"}},"blocks":{}}'
local unicode_value, unicode_error = state.decode(unicode_document)
if unicode_value == nil then
	fail("decode of a document with escapes failed: " .. tostring(unicode_error))
end
if unicode_value.sessions["s-1"].label ~= "\228\184\173\195\169" then
	fail("a decoded label must be the UTF-8 value, got " .. tostring(unicode_value.sessions["s-1"].label))
end
local unicode_encoded = state.encode(unicode_value)
local unicode_back, unicode_back_error = state.decode(unicode_encoded)
if unicode_back == nil then
	fail("re-encoding a decoded label must decode again: " .. tostring(unicode_back_error))
end
if unicode_back.sessions["s-1"].label ~= "\228\184\173\195\169" then
	fail("a label with escapes must round-trip as its UTF-8 value, got " .. tostring(unicode_back.sessions["s-1"].label))
end
pass("re-encode: a label decoded from escapes keeps its UTF-8 value")

-- The Lua codec is a JSON codec, not the acceptance point: the Go reader in
-- provider/internal/listenerstate decides what a reader accepts. This small
-- shape check mirrors the parts of that rule the fixture exercises, so the Lua
-- side cannot quietly accept a document the reader rejects. It is test code,
-- not a second reader.
local function unknown_key(value, allowed, where)
	for key in pairs(value) do
		local known = false
		for _, name in ipairs(allowed) do
			if key == name then
				known = true
			end
		end
		if not known then
			return where .. " has unknown key " .. tostring(key)
		end
	end
	return nil
end

local function validate_v2(value)
	if type(value) ~= "table" or value == state.null or state.is_array(value) then
		return "document is not an object"
	end
	local envelope_keys = { "schema", "build_id", "published_at", "sessions", "blocks" }
	for _, key in ipairs(envelope_keys) do
		if value[key] == nil then
			return "missing envelope key " .. key
		end
	end
	local err = unknown_key(value, envelope_keys, "envelope")
	if err ~= nil then
		return err
	end
	if value.schema ~= "rex.listener.state.v2" then
		return "schema is " .. tostring(value.schema)
	end
	for id, session in pairs(value.sessions) do
		if type(session) ~= "table" or session == state.null or state.is_array(session) then
			return "session " .. id .. " is not an object"
		end
		local session_keys = { "label", "revision", "read_at", "active_window_id", "clients", "windows" }
		for _, key in ipairs(session_keys) do
			if session[key] == nil then
				return "session " .. id .. " is missing " .. key
			end
		end
		local err = unknown_key(session, session_keys, "session " .. id)
		if err ~= nil then
			return err
		end
		if not state.is_null(session.clients) then
			if not state.is_array(session.clients) then
				return "session " .. id .. " clients is not an array"
			end
			for index, client in ipairs(session.clients) do
				if type(client) ~= "table" or client.client_id == nil or client.kind == nil then
					return "session " .. id .. " client[" .. index .. "] is malformed"
				end
				local err = unknown_key(client, { "client_id", "kind" }, "session " .. id .. " client[" .. index .. "]")
				if err ~= nil then
					return err
				end
			end
		end
	end
	for id, block in pairs(value.blocks) do
		if type(block) ~= "table" or block == state.null or state.is_array(block) then
			return "block " .. id .. " is not an object"
		end
		local block_keys = { "read_at", "process", "program_status" }
		for _, key in ipairs(block_keys) do
			if block[key] == nil then
				return "block " .. id .. " is missing " .. key
			end
		end
		local err = unknown_key(block, block_keys, "block " .. id)
		if err ~= nil then
			return err
		end
		if not state.is_null(block.program_status) then
			if type(block.program_status) ~= "table" or block.program_status.read_at == nil then
				return "block " .. id .. " program_status is malformed"
			end
			local err = unknown_key(block.program_status, { "read_at", "records" }, "block " .. id .. " program_status")
			if err ~= nil then
				return err
			end
			if not state.is_array(block.program_status.records) then
				return "block " .. id .. " program_status.records is not an array"
			end
			for index, record in ipairs(block.program_status.records) do
				if type(record) ~= "table" or record.id == nil or record.state == nil or record.kind == nil or record.updated_at == nil then
					return "block " .. id .. " program_status.records[" .. index .. "] is malformed"
				end
				local err = unknown_key(record, { "id", "state", "kind", "updated_at" }, "block " .. id .. " program_status.records[" .. index .. "]")
				if err ~= nil then
					return err
				end
			end
		end
	end
	return nil
end

local shape_err = validate_v2(state_value)
if shape_err ~= nil then
	fail("the v2 fixture does not satisfy the v2 shape: " .. shape_err)
end
pass("v2 shape: required clients and program_status keys are present")

local v1_text = read(repo .. "/testdata/listener-state/state.v1.json")
local v1_value, v1_err = state.decode(v1_text)
if v1_value == nil then
	fail("decode of the retained v1 fixture failed: " .. tostring(v1_err))
end
if validate_v2(v1_value) == nil then
	fail("a v1 document must not satisfy the v2 shape")
end
pass("v1 document is rejected by the v2 shape")

local function mutated(mutate)
	local copy_value, copy_err = state.decode(document)
	if copy_value == nil then
		fail("decode of the fixture for a mutation failed: " .. tostring(copy_err))
	end
	mutate(copy_value)
	return copy_value
end

local unknown = mutated(function(value)
	value.sessions["rex-s-0001"].extra = 1
end)
if validate_v2(unknown) == nil then
	fail("an unknown key must not satisfy the v2 shape")
end
pass("unknown field is rejected")

local missing = mutated(function(value)
	value.sessions["rex-s-0001"].clients = nil
end)
if validate_v2(missing) == nil then
	fail("a missing clients key must not satisfy the v2 shape")
end
local missing_status = mutated(function(value)
	value.blocks["rex-b-0001"].program_status = nil
end)
if validate_v2(missing_status) == nil then
	fail("a missing program_status key must not satisfy the v2 shape")
end
pass("missing required fields are rejected")

local null_records = mutated(function(value)
	value.blocks["rex-b-0002"].program_status.records = state.null
end)
if validate_v2(null_records) == nil then
	fail("a null records list must not satisfy the v2 shape")
end
pass("a null records list is rejected")

local torn = document:sub(1, math.floor(#document / 2))
local torn_value, torn_err = state.decode(torn)
if torn_value ~= nil or torn_err == nil then
	fail("a torn document must return nil and an error")
end
pass("rejects a torn document")

local trailing_value, trailing_err = state.decode('{"schema":"rex.listener.state.v1"} {}')
if trailing_value ~= nil or trailing_err == nil then
	fail("trailing data must return nil and an error")
end
pass("rejects trailing data")

-- RFC 8259 section 6 number grammar. `tonumber` does not enforce it: on Lua
-- 5.4 it accepts "01" and "1.", so the codec has to validate the shape
-- itself. The accepted forms are the ones the Go reader (encoding/json)
-- already reads.
local accepted = {
	'{"n":0}',
	'{"n":-0}',
	'{"n":1}',
	'{"n":-1}',
	'{"n":0.5}',
	'{"n":10.25}',
	'{"n":1e2}',
	'{"n":1E+2}',
	'{"n":1e-2}',
	'{"n":-1.5e3}',
	'{"n":1234567890123}',
	'{"n":0.0001}',
	'{"n":1.0e0}',
}
for _, text in ipairs(accepted) do
	local value, accept_err = state.decode(text)
	if value == nil then
		fail("must accept the JSON number in " .. text .. ": " .. tostring(accept_err))
	end
end
local hundred = state.decode('{"n":1e2}')
if hundred == nil or hundred.n ~= 100 then
	fail("1e2 must decode to 100")
end
local scaled = state.decode('{"n":-1.5e3}')
if scaled == nil or scaled.n ~= -1500 then
	fail("-1.5e3 must decode to -1500")
end
pass("numbers: accepts the JSON grammar")

local rejected = {
	'{"n":01}',
	'{"n":00}',
	'{"n":-01}',
	'{"n":1.}',
	'{"n":.5}',
	'{"n":+1}',
	'{"n":-}',
	'{"n":1e}',
	'{"n":1e+}',
	'{"n":1e-}',
	'{"n":1e1.5}',
	'{"n":1..2}',
	'{"n":--1}',
	'{"n":1.2.3}',
}
for _, text in ipairs(rejected) do
	local value, reject_err = state.decode(text)
	if value ~= nil then
		fail("must reject the non-JSON number in " .. text)
	end
	if type(reject_err) ~= "string" then
		fail("rejection of " .. text .. " must carry an error message")
	end
end
pass("numbers: rejects leading zeros and incomplete fractions/exponents")

local null_value, null_err = state.decode("null")
if null_value ~= nil or null_err == nil then
	fail("a bare null document must return nil and an error")
end
pass("rejects a null document root")

local empty_object_value, empty_object_err = state.decode("{}")
if empty_object_value == nil or empty_object_err ~= nil then
	fail("an empty object document must decode to a table")
end
pass("accepts an empty object document")

-- Kept from the non-finite-number fix (#365): num() normalizes the literal
-- before tonumber, so the stub covers the normalized forms it passes.
-- On Lua 5.4 an overflowing numeral is not nil: tonumber("1e999") is
-- math.huge. A decoder that returns it accepts a document the encoder then
-- refuses to write. Simulate the 5.4 result so the assertion holds on every
-- interpreter the check runs under.
local real_tonumber = tonumber
local overflow = {
	["1e999"] = math.huge,
	["-1e999"] = -math.huge,
	["1.0e999"] = math.huge,
	["-1.0e999"] = -math.huge,
}
_G.tonumber = function(s)
	if overflow[s] ~= nil then
		return overflow[s]
	end
	return real_tonumber(s)
end
for _, literal in ipairs({ "1e999", "-1e999" }) do
	local value, err = state.decode('{"n":' .. literal .. '}')
	if value ~= nil or err == nil then
		_G.tonumber = real_tonumber
		fail("a non-finite decoded number (" .. literal .. ") must return nil and an error")
	end
end
_G.tonumber = real_tonumber
pass("rejects a non-finite number")

os.exit(0)
