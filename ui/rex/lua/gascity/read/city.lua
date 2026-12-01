-- Gas City UI: the city sidecar parser and the query that feeds it.
--
-- `parse_binding` decodes the record a probe block printed, and
-- `read_city_root` asks the session's machine for that record and returns the
-- city root it names. Both are exported so the parser can be tested without a
-- session and the query without the plugin.

local wire = require("gascity.wire")
local gcmod = require("gascity.kernel.gc")

local sh_quote = wire.sh_quote
local on_session = gcmod.on_session

---A sidecar record for one Rex pane, written by the gc provider. Only the
---fields the Control Center reads are named.
---@class GascityBinding
---@field gc_name string
---@field rex_session_id string
---@field rex_session_label string
---@field work_dir string

-- bindings_lines prints the sidecar of the `mayor` binding for session
-- `session_id`. The sidecar is the record that ties a Rex session to a city:
-- `rex_session_label` names the city and `work_dir` is where its agent
-- started. A session with no city has no record, and the block prints nothing.
--
-- This reads the provider's storage directly; asking the provider's binding
-- table instead is provider-side work.
---@param session_id string
---@return string[]
local function bindings_lines(session_id)
	return {
		"base=${GC_EXEC_STATE_DIR:-${GC_REX_STATE_DIR:-${XDG_STATE_HOME:-$HOME/.local/state}/rex-gascity}}",
		"s=" .. sh_quote(session_id),
		"found=",
		'for f in "$base"/*/bindings/*.json; do',
		'[ -f "$f" ] || continue',
		"grep -Eq '\"rex_session_id\"[[:space:]]*:[[:space:]]*\"'\"$s\"'\"' \"$f\" || continue",
		"grep -Eq '\"gc_name\"[[:space:]]*:[[:space:]]*\"mayor\"' \"$f\" || continue",
		'found=$f',
		"break",
		"done",
		'if [ -n "$found" ]; then cat "$found"; fi',
	}
end

-- parse_binding decodes the sidecar a probe block printed. The block prints
-- one pretty-printed object, so it decodes as one record; its newlines reach
-- here because read_answer decodes what the block printed rather than joining
-- the screen's lines. Returns nil when the block printed nothing (a session
-- with no city).
---@param text string
---@return GascityBinding? binding
local function parse_binding(text)
	local trimmed = text:gsub("^%s+", ""):gsub("%s+$", "")
	if trimmed == "" then
		return nil
	end
	local value = rex.json.decode(trimmed)
	if type(value) == "table" and type(value.work_dir) == "string" and value.work_dir ~= "" then
		return value
	end
	return nil
end

-- read_city_root asks the session's machine for the sidecar of its `mayor`
-- and returns the city root the mayor started in, or nil when the session has
-- no city. The mayor is started in the city root, so its work_dir is that
-- root.
---@param ctx RexContext
---@return string? city_root, string? err
local function read_city_root(ctx)
	if ctx == nil or ctx.session_id == nil or ctx.session_id == "" then
		return nil
	end
	local output, err = on_session(ctx, bindings_lines(ctx.session_id))
	if output == nil then
		return nil, "read the session sidecar: " .. tostring(err)
	end
	local binding = parse_binding(output)
	if binding == nil then
		return nil
	end
	return binding.work_dir
end

return {
	parse_binding = parse_binding,
	read_city_root = read_city_root,
}
