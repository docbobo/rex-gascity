-- Gas City UI: the functions that talk to Rex itself.
--
-- `prompt`, `client_views_session`, `select_window`, `open_tab`, `open_float`
-- and `choose` are the plugin's whole Rex surface: they read `rex.ui`,
-- `rex.log`, `rex.layout` and the session's server, and nothing else. The
-- module sits beside the plugin and above the read and kernel layers, so no
-- other module imports it.
--
-- The executor port supplies `session_server`: opening a tab or a float has to
-- reach the server that owns the session, the same routing the probe uses.

local exec = require("gascity.kernel.exec")
local session_server = exec.session_server

-- The prompt API landed in control API revision 17. An older server has no
-- rex.ui, or a rex.ui without the function. That is "unsupported", not a crash
-- and not an error: the caller returns without sending anything.
local function prompt(kind, opts)
	local ui = rex.ui
	local fn = type(ui) == "table" and ui[kind] or nil
	if type(fn) ~= "function" then
		rex.log(
			"warn",
			"rex.ui." .. kind .. " needs control API revision 17. This server is older"
		)
		return nil, "unsupported"
	end
	return fn(opts)
end

-- gc's provider launches its own panes with (provider/internal/launch/launch.go).
local terminal_flavor = "com.superlogical.terminal.shell"

-- client_views_session reports whether a client is attached to `session_id`.
---@param client table
---@param session_id string
---@return boolean
local function client_views_session(client, session_id)
	local ids = client.session_ids
	if type(ids) ~= "table" then
		return false
	end
	for _, id in ipairs(ids) do
		if id == session_id then
			return true
		end
	end
	return false
end

-- select_window asks the Rex app attached to `session_id` to show `window_id`.
-- Focusing on the server (new_window's own focus, or session.focus_block) does
-- not move the app's view, so the app has to run its own action; client.perform
-- reaches it on whichever server owns the session.
---@param srv table
---@param session_id string
---@param window_id string
local function select_window(srv, session_id, window_id)
	local listing, err = srv.call("client.list", {})
	if listing == nil then
		rex.log("warn", "gascity: list clients: " .. tostring(err))
		return
	end
	for _, client in ipairs(listing.clients or {}) do
		local info = client.info or {}
		if info.kind == "app" and client_views_session(client, session_id) then
			local ok, result, perr = pcall(srv.call, "client.perform", {
				client_id = client.client_id,
				action = "session.select",
				session_id = session_id,
				args = { session_id = session_id, window_id = window_id },
			})
			if not ok then
				rex.log("warn", "gascity: select window: " .. tostring(result))
			elseif result == nil then
				rex.log("warn", "gascity: select window: " .. tostring(perr))
			end
		end
	end
end

---The arguments `open_tab` takes: a directory, and a command to run in it.
---@class GascityTabSpec
---@field command? string[]
---@field cwd? string

---The arguments `open_float` takes: the script to run and its directory.
---@class GascityFloatSpec
---@field script string
---@field cwd? string

-- open_tab opens a terminal tab in the session the action ran for, in `spec`'s
-- directory and running `spec.command`, and returns the new block's id. A new
-- window becomes the active tab in Rex, so its shell takes focus, which a split
-- on the current tab does not reliably.
---@param ctx RexContext
---@param spec GascityTabSpec
---@return string?
local function open_tab(ctx, spec)
	---@type RexTerminalOptions
	local opts = {}
	if spec.command then
		opts.command = spec.command
	end
	if spec.cwd then
		opts.cwd = spec.cwd
	end

	local layout = rex.layout.block({
		flavor = terminal_flavor,
		options = opts,
	})

	local session_id = ctx and ctx.session_id
	if session_id == nil or session_id == "" then
		rex.log("error", "gascity: open tab: no session to open it in")
		return nil
	end

	-- The session may live on another server, reached the same way the probe
	-- reaches it: attach its stream, then call through it.
	local srv = session_server(ctx)
	srv.call("session.attach", { session_id = session_id })

	local result, err = srv.session.new_window({
		session_id = session_id,
		layout = layout,
	})
	if result == nil then
		rex.log("error", "gascity: open tab: " .. tostring(err))
		return nil
	end

	-- The new window is active on the server; ask the app to show it too.
	if result.window_id ~= nil then
		select_window(srv, session_id, result.window_id)
	end

	local ids = result.block_ids
	return ids and ids[1]
end

-- open_float opens a floating pane over the session's current view and runs
-- `spec.script` in it, returning the new block's id. The pane stays open
-- when the command exits (exit.on_completion = false), so its output is
-- readable.
---@param ctx RexContext
---@param spec GascityFloatSpec
---@return string?
local function open_float(ctx, spec)
	local session_id = ctx and ctx.session_id
	if session_id == nil or session_id == "" then
		rex.log("error", "gascity: open float: no session to open it in")
		return nil
	end

	---@type RexTerminalOptions
	local opts = {
		shell = "none",
		command = { "/bin/sh", "-c", spec.script },
		exit = { on_completion = false },
	}
	if spec.cwd then
		opts.cwd = spec.cwd
	end

	local layout = rex.layout.block({
		flavor = terminal_flavor,
		options = opts,
	})

	local srv = session_server(ctx)
	srv.call("session.attach", { session_id = session_id })

	local result, err = srv.session.new_layer({
		session_id = session_id,
		layout = layout,
		bounds = { 0.08, 0.16, 0.84, 0.56 },
		focus = true,
	})
	if result == nil then
		rex.log("error", "gascity: open float: " .. tostring(err))
		return nil
	end

	local ids = result.block_ids
	return ids and ids[1]
end

-- choose shows `items` under `title` and returns the picked one, or nil on
-- cancel or an unsupported prompt.
---@generic T: GascityPickItem
---@param items T[]
---@param placeholder string
---@param title string
---@return T?
local function choose(items, placeholder, title)
	local by_id = {}
	---@type RexUIPickItem[]
	local pick_items = {}
	for _, item in ipairs(items) do
		by_id[item.id] = item
		pick_items[#pick_items + 1] = {
			id = item.id,
			title = item.title,
			subtitle = item.subtitle,
			icon = item.icon,
		}
	end

	local picked, why = prompt("pick", {
		title = title,
		placeholder = placeholder,
		confirm = "Open",
		items = pick_items,
	})
	if picked == nil then
		if why ~= "cancelled" and why ~= "unsupported" then
			rex.log("warn", "gascity_control_center: " .. tostring(why or "no answer"))
		end
		return nil
	end
	return by_id[picked]
end

return {
	prompt = prompt,
	client_views_session = client_views_session,
	select_window = select_window,
	open_tab = open_tab,
	open_float = open_float,
	choose = choose,
}
