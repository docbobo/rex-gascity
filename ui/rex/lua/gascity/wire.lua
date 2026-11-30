-- Gas City UI wire helpers.
--
-- The pure half of the plugin: the marked script a probe block runs, the POSIX
-- sh quoting, and the reader that pulls the block's answer back out of a
-- rendered screen. Nothing here touches `rex`, so this module loads on its own;
-- the executor (`gascity.kernel.exec`) and the presentation (`gascity.lua`)
-- both require it.

local BEGIN_MARK = "<<gascity-begin>>"
local END_MARK = "<<gascity-end"

-- A newline, without putting an escape in the Lua source that a reader of
-- this file could mistake for layout.
local NL = string.char(10)

---The marked output a probe block printed.
---@class GascityProbeAnswer
---@field output string
---@field status integer

-- Where gc might be when the machine's PATH misses it.
local GC_PLACES = {
	"/run/current-system/sw/bin/gc",
	"/etc/profiles/per-user/$USER/bin/gc",
	"$HOME/.nix-profile/bin/gc",
	"$HOME/.local/bin/gc",
	"$HOME/go/bin/gc",
}

-- sh_quote wraps a value as a single-quoted POSIX sh word, so a path or an id
-- with spaces or quotes reaches the command whole.
---@param value string
---@return string
local function sh_quote(value)
	return "'" .. tostring(value):gsub("'", "'\\''") .. "'"
end

-- marked_script is the sh a probe block runs: `body`, printed between the two
-- markers as base64. Encoding keeps the block's own newlines: a terminal wraps
-- a long line, so raw output would come back with newlines a reader cannot
-- tell from real ones, merging two JSONL records into one. The body runs in a
-- subshell, so an `exit` inside it (a missing command, say) still reaches the
-- markers, and the end marker carries its status. The block then waits to be
-- closed: Rex keeps a block that still has a program in it, so the answer is
-- there to read.
---@param body string[]
---@return string
local function marked_script(body)
	local lines = {
		"if ! command -v base64 >/dev/null 2>&1; then",
		'echo "base64 is not on this machine" >&2',
		"exit 127",
		"fi",
		'tmp=$(mktemp "${TMPDIR:-/tmp}/gascity-probe.XXXXXX") || exit 1',
		"echo '" .. BEGIN_MARK .. "'",
		"(",
	}
	for _, line in ipairs(body) do
		lines[#lines + 1] = line
	end
	-- Encode stdout alone. Diagnostics on stderr (a `grep` on an unreadable
	-- binding, say) can still exit zero, and a block gives them the same
	-- screen as stdout: leaving them in would let read_answer decode them with
	-- the answer. The body's status still reports a failure.
	lines[#lines + 1] = ') > "$tmp" 2>/dev/null'
	lines[#lines + 1] = "status=$?"
	lines[#lines + 1] = "base64 < \"$tmp\" | tr -d '\\n'"
	lines[#lines + 1] = "printf '\\n'"
	lines[#lines + 1] = 'rm -f "$tmp"'
	lines[#lines + 1] = 'echo "' .. END_MARK .. ' $status>>"'
	lines[#lines + 1] = "sleep 30"
	return table.concat(lines, NL)
end

-- gc_script finds gc and runs it with the already-quoted `words`. The lookup
-- is part of the body, so a machine without gc reports 127 through the end
-- marker instead of exiting the block before it prints one.
---@param words string[]
---@return string
local function gc_script(words)
	local places = {}
	for _, place in ipairs(GC_PLACES) do
		places[#places + 1] = '"' .. place .. '"'
	end
	return marked_script({
		"gc=gc",
		"if ! command -v gc >/dev/null 2>&1; then",
		"for p in " .. table.concat(places, " ") .. "; do",
		'if [ -x "$p" ]; then gc="$p"; break; fi',
		"done",
		"fi",
		'if ! command -v "$gc" >/dev/null 2>&1; then',
		'echo "gc is not on this machine" >&2',
		"exit 127",
		"fi",
		'"$gc" ' .. table.concat(words, " "),
	})
end

-- gc_pane_script finds gc and runs it with the already-quoted `words`, leaving
-- the command's own output in the pane (no probe markers).
---@param words string[]
---@return string
local function gc_pane_script(words)
	local places = {}
	for _, place in ipairs(GC_PLACES) do
		places[#places + 1] = '"' .. place .. '"'
	end
	return table.concat({
		"gc=gc",
		"if ! command -v gc >/dev/null 2>&1; then",
		"for p in " .. table.concat(places, " ") .. "; do",
		'if [ -x "$p" ]; then gc="$p"; break; fi',
		"done",
		"fi",
		'if ! command -v "$gc" >/dev/null 2>&1; then',
		'echo "gc is not on this machine" >&2',
		"exit 127",
		"fi",
		'exec "$gc" ' .. table.concat(words, " "),
	}, NL)
end

-- gc_city_pane_script is the pane script for a `gc rex` command discovered for
-- the city at `city_root`: the city is named before `words`, so a pane that
-- inherits a GC city variable cannot target a different city than the one the
-- command was discovered for.
---@param city_root string
---@param words string[]
---@return string
local function gc_city_pane_script(city_root, words)
	local quoted = { sh_quote("--city"), sh_quote(city_root) }
	for _, word in ipairs(words or {}) do
		quoted[#quoted + 1] = sh_quote(word)
	end
	return gc_pane_script(quoted)
end

-- The base64 alphabet, for decoding a probe block's answer.
local B64_ALPHABET = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
local B64_VALUE = {}
for i = 1, #B64_ALPHABET do
	B64_VALUE[B64_ALPHABET:sub(i, i)] = i - 1
end

-- b64_decode restores the bytes a probe block printed as base64.
---@param text string
---@return string? decoded, string? err
local function b64_decode(text)
	local out = {}
	local bits, nbits = 0, 0
	for i = 1, #text do
		local ch = text:sub(i, i)
		if ch == "=" then
			break
		end
		local value = B64_VALUE[ch]
		if value == nil then
			return nil, "the machine's answer is not base64"
		end
		bits = bits * 64 + value
		nbits = nbits + 6
		if nbits >= 8 then
			nbits = nbits - 8
			out[#out + 1] = string.char(math.floor(bits / 2 ^ nbits) % 256)
			bits = bits % 2 ^ nbits
		end
	end
	return table.concat(out)
end

-- read_answer pulls the marked output out of a rendered screen. The block
-- prints its output as base64, so a wrapped line is whitespace to drop rather
-- than a newline lost from the record: decoding restores the output exactly,
-- with its JSONL records still separate. Returns nil while the end marker is
-- missing.
---@param screen string
---@return GascityProbeAnswer? answer, string? err
local function read_answer(screen)
	local first = screen:find(BEGIN_MARK, 1, true)
	if first == nil then
		return nil
	end
	local last = screen:find(END_MARK, first, true)
	if last == nil then
		return nil
	end
	local status = screen:sub(last + #END_MARK):match("^%s*(%-?%d+)>>")
	if status == nil then
		return nil, "the machine's answer ended without a readable exit status"
	end
	local encoded = screen:sub(first + #BEGIN_MARK, last - 1)
	encoded = encoded:gsub("[^%w%+/=]", "")
	local output, err = b64_decode(encoded)
	if output == nil then
		return nil, err
	end
	return { output = output, status = tonumber(status) }
end

return {
	BEGIN_MARK = BEGIN_MARK,
	END_MARK = END_MARK,
	NL = NL,
	GC_PLACES = GC_PLACES,
	sh_quote = sh_quote,
	marked_script = marked_script,
	gc_script = gc_script,
	gc_pane_script = gc_pane_script,
	gc_city_pane_script = gc_city_pane_script,
	b64_decode = b64_decode,
	read_answer = read_answer,
}
