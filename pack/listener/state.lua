-- Gas City listener: the codec for the per-city listener's state file.
--
-- The listener writes `D/listener/state.json` (ADR-0043). This module is the
-- Lua side of that contract: `decode` accepts one document or rejects it
-- whole, and `encode` emits the same shape with a fixed key order. It is the
-- twin of `provider/internal/listenerstate`, and both are tested against
-- `testdata/listener-state/state.v2.json`.
--
-- It is plain Lua 5.1 and calls no `rex.*` API, so it runs under the `rex do`
-- host, a bare lua5.1, or a test driver. JSON null decodes to `M.null` (a
-- sentinel, because nil cannot survive a table) and JSON arrays carry
-- `M.array_mt`, so an empty array re-encodes as `[]` and not `{}`. The module
-- formats no dates: timestamps pass through as the strings it was given,
-- because the listener owns the clock.

local M = {}

M.SCHEMA_V1 = "rex.listener.state.v1"
M.SCHEMA_V2 = "rex.listener.state.v2"

-- M.null is the decoded form of JSON null. Compare with `== M.null`.
M.null = setmetatable({}, { __tostring = function() return "null" end })

-- M.array_mt marks a decoded JSON array. Empty arrays need it: `{}` cannot
-- distinguish `[]` from `{}` on the way back out.
M.array_mt = { __jsontype = "array" }

function M.is_null(value)
	return value == M.null
end

function M.is_array(value)
	return type(value) == "table" and getmetatable(value) == M.array_mt
end

local function array(values)
	return setmetatable(values or {}, M.array_mt)
end

local function err(message)
	return nil, "listener-state: " .. message
end

-- utf8_char(cp) -> the UTF-8 bytes for one Unicode scalar value. Lua 5.1 has
-- no utf8 library and no string.pack, so the escape decoder builds the bytes.
local function utf8_char(cp)
	if cp < 0x80 then
		return string.char(cp)
	elseif cp < 0x800 then
		return string.char(0xc0 + math.floor(cp / 0x40), 0x80 + cp % 0x40)
	elseif cp < 0x10000 then
		return string.char(
			0xe0 + math.floor(cp / 0x1000),
			0x80 + math.floor(cp / 0x40) % 0x40,
			0x80 + cp % 0x40
		)
	end
	return string.char(
		0xf0 + math.floor(cp / 0x40000),
		0x80 + math.floor(cp / 0x1000) % 0x40,
		0x80 + math.floor(cp / 0x40) % 0x40,
		0x80 + cp % 0x40
	)
end

-- hex_unit(text, at) -> code, or nil when the four bytes after the `\u` at
-- `at` are not four hex digits. It validates the digits itself, because
-- tonumber(s, 16) accepts a sign and whitespace, so a malformed unit must not
-- reach it.
local function hex_unit(text, at)
	local hex = text:sub(at + 2, at + 5)
	if #hex ~= 4 or hex:find("%X") then
		return nil
	end
	return tonumber(hex, 16)
end

-- decode(text) -> value, err. Returns nil, err for any invalid document; it
-- never returns the part it read first.
function M.decode(text)
	if type(text) ~= "string" then
		return err("document is not a string")
	end
	local i = 1
	local n = #text

	local function bad(message)
		error("listener-state: " .. message .. " at byte " .. i, 0)
	end

	local function skip()
		while true do
			local _, stop = text:find("^[ \t\r\n]+", i)
			if stop == nil then
				return
			end
			i = stop + 1
		end
	end

	local function str()
		if text:sub(i, i) ~= '"' then
			bad("expected a string")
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
					-- A \uXXXX escape names a Unicode scalar value. Decode it to
					-- UTF-8: the contract does not restrict strings to ASCII.
					local code = hex_unit(text, i)
					if code == nil then
						bad("bad unicode escape")
					end
					if code >= 0xdc00 and code <= 0xdfff then
						bad("lone low surrogate in a unicode escape")
					end
					if code >= 0xd800 and code <= 0xdbff then
						-- A high surrogate is only a scalar value paired with the
						-- low surrogate that follows it.
						if text:sub(i + 6, i + 7) ~= "\\u" then
							bad("high surrogate without a low surrogate")
						end
						local low = hex_unit(text, i + 6)
						if low == nil or low < 0xdc00 or low > 0xdfff then
							bad("high surrogate without a low surrogate")
						end
						code = 0x10000 + (code - 0xd800) * 0x400 + (low - 0xdc00)
						i = i + 6
					end
					out[#out + 1] = utf8_char(code)
					i = i + 6
				else
					local map = {
						['"'] = '"',
						["\\"] = "\\",
						["/"] = "/",
						b = "\b",
						f = "\f",
						n = "\n",
						r = "\r",
						t = "\t",
					}
					local value = map[e]
					if value == nil then
						bad("bad escape \\" .. e)
					end
					out[#out + 1] = value
					i = i + 2
				end
			elseif c:byte() < 0x20 then
				bad("control character in string")
			else
				out[#out + 1] = c
				i = i + 1
			end
		end
	end

	-- num() reads one RFC 8259 section 6 number (R2 of the contract). The
	-- grammar is checked here instead of left to tonumber, which does not
	-- enforce it: Lua 5.4 accepts "01" and "1.", and the Lua 5.1 that rex
	-- runs here rejects an exponent with no fraction ("1e2"). The token is
	-- therefore validated, then normalized to a form every host reads.
	local function num()
		local start = i
		local negative = false
		if text:sub(i, i) == "-" then
			negative = true
			i = i + 1
		end
		local int = text:match("^%d+", i)
		if int == nil then
			i = start
			bad("unexpected character " .. text:sub(start, start))
		end
		if #int > 1 and int:sub(1, 1) == "0" then
			local token = text:sub(start, i + #int - 1)
			i = start
			bad("leading zero in number " .. token)
		end
		i = i + #int
		local frac = ""
		if text:sub(i, i) == "." then
			local digits = text:match("^%d+", i + 1)
			if digits == nil then
				i = start
				bad("a fraction needs at least one digit")
			end
			frac = digits
			i = i + 1 + #digits
		end
		local exp = ""
		local mark = text:sub(i, i)
		if mark == "e" or mark == "E" then
			local digits = text:match("^[+-]?%d+", i + 1)
			if digits == nil then
				i = start
				bad("an exponent needs at least one digit")
			end
			exp = "e" .. digits
			i = i + 1 + #digits
		end
		local token = text:sub(start, i - 1)
		local mantissa = int .. "." .. (frac ~= "" and frac or "0")
		local parsed = tonumber((negative and "-" or "") .. mantissa .. exp)
		if parsed == nil then
			i = start
			bad("bad number " .. token)
		end
		if parsed ~= parsed or parsed == math.huge or parsed == -math.huge then
			i = start
			bad("number is out of range " .. token)
		end
		return parsed
	end

	local value
	value = function()
		skip()
		if i > n then
			bad("unexpected end of document")
		end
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
					bad("expected a colon after key " .. key)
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
					bad("expected , or } in an object")
				end
			end
		elseif c == "[" then
			i = i + 1
			local list = array()
			skip()
			if text:sub(i, i) == "]" then
				i = i + 1
				return list
			end
			while true do
				list[#list + 1] = value()
				skip()
				local d = text:sub(i, i)
				if d == "," then
					i = i + 1
				elseif d == "]" then
					i = i + 1
					return list
				else
					bad("expected , or ] in an array")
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
			return M.null
		end
		return num()
	end

	local ok, result = pcall(value)
	if not ok then
		return nil, tostring(result)
	end
	skip()
	if i <= n then
		return err("trailing data at byte " .. i)
	end
	if type(result) ~= "table" or result == M.null or M.is_array(result) then
		return err("document is not an object")
	end
	return result
end

local function quote(s)
	local out = s:gsub('[%c"\\]', function(c)
		local map = {
			['"'] = '\\"',
			["\\"] = "\\\\",
			["\b"] = "\\b",
			["\f"] = "\\f",
			["\n"] = "\\n",
			["\r"] = "\\r",
			["\t"] = "\\t",
		}
		return map[c] or string.format("\\u%04x", c:byte())
	end)
	return '"' .. out .. '"'
end

local function number(v)
	if v ~= v or v == math.huge or v == -math.huge then
		error("listener-state: number is not finite", 0)
	end
	if v == math.floor(v) and math.abs(v) < 9007199254740992 then
		return string.format("%d", v)
	end
	return string.format("%.17g", v)
end

local encode_value

-- object_keys is the order encode emits. The envelope has one fixed order per
-- the contract; every other object is a map, so its keys are sorted.
local envelope_order = { "schema", "build_id", "published_at", "sessions", "blocks" }

local function sorted_keys(t)
	local keys = {}
	for key in pairs(t) do
		keys[#keys + 1] = key
	end
	table.sort(keys, function(a, b)
		return tostring(a) < tostring(b)
	end)
	return keys
end

local function encode_object(t, order)
	local parts = {}
	for _, key in ipairs(order or sorted_keys(t)) do
		local value = t[key]
		if value == nil then
			error("listener-state: object is missing key " .. tostring(key), 0)
		end
		parts[#parts + 1] = quote(tostring(key)) .. ":" .. encode_value(value)
	end
	return "{" .. table.concat(parts, ",") .. "}"
end

local function encode_array(list)
	local parts = {}
	for index = 1, #list do
		parts[#parts + 1] = encode_value(list[index])
	end
	return "[" .. table.concat(parts, ",") .. "]"
end

encode_value = function(v)
	if v == M.null then
		return "null"
	elseif type(v) == "nil" then
		return "null"
	elseif type(v) == "boolean" then
		return v and "true" or "false"
	elseif type(v) == "number" then
		return number(v)
	elseif type(v) == "string" then
		return quote(v)
	elseif type(v) == "table" then
		if M.is_array(v) then
			return encode_array(v)
		end
		return encode_object(v)
	end
	error("listener-state: cannot encode a " .. type(v), 0)
end

-- encode(state) -> string. Emits the envelope in contract order, map keys
-- sorted, an integer revision with no decimal point, and timestamps untouched.
function M.encode(state)
	if type(state) ~= "table" then
		error("listener-state: state is not a table", 0)
	end
	return encode_object(state, envelope_order)
end

-- encode_pretty(state) is encode with two-space indentation, for a fixture or
-- a human reading the published file.
function M.encode_pretty(state, indent)
	indent = indent or "  "
	local function emit(v, depth)
		if type(v) ~= "table" or v == M.null then
			return encode_value(v)
		end
		local pad = string.rep(indent, depth + 1)
		local close = string.rep(indent, depth)
		if M.is_array(v) then
			if #v == 0 then
				return "[]"
			end
			local parts = {}
			for index = 1, #v do
				parts[#parts + 1] = pad .. emit(v[index], depth + 1)
			end
			return "[\n" .. table.concat(parts, ",\n") .. "\n" .. close .. "]"
		end
		local keys = depth == 0 and envelope_order or sorted_keys(v)
		if #keys == 0 then
			return "{}"
		end
		local parts = {}
		for _, key in ipairs(keys) do
			parts[#parts + 1] = pad .. quote(tostring(key)) .. ": " .. emit(v[key], depth + 1)
		end
		return "{\n" .. table.concat(parts, ",\n") .. "\n" .. close .. "}"
	end
	return emit(state, 0) .. "\n"
end

return M
