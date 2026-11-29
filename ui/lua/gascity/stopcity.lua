-- Stop City…: resolve one city, check the backend, confirm it, dispatch once.
--
-- One immutable `pin` ({ name, root }) is resolved once, shown once, and sent
-- once. There is no second place a root or a name can come from, so the city a
-- person confirmed is the city that is stopped. Cancelling, or a prompt the
-- server does not have, makes zero stop_city calls.

local client = require("gascity.client")
local config = require("gascity.config")
local text = require("gascity.text")

local M = {}

-- Said when the destructive confirmation cannot be shown. A silent
-- "unsupported" would leave a person unsure whether anything happened.
M.UNAVAILABLE = "Stop City… needs a Rex server with control API revision 17 to ask for confirmation; nothing was stopped."

-- Confirmed against the supported gc: stopping a supervisor-registered city
-- also unregisters it, so it does not start again on its own.
M.WARNING = "A supervisor-registered city is also unregistered and will not start again until it is registered again."

-- The prompt API landed in control API revision 17; an older server has no
-- rex.ui. The gate lives in one place, `actions.lua`'s `prompt`, and is passed
-- in as `ask`. Nothing here indexes `rex.ui`.

-- The explicit city argument, then the setting, expanded. nil when neither
-- names one.
local function explicit_city(app, args)
	local city = args and args.city
	if city == nil or text.trim(city) == "" then
		city = app.config.city
	end
	if city == nil or text.trim(city) == "" then
		return nil
	end
	return config.expand(city)
end

-- Resolves the city and pins it. Returns pin, or nil with an error and a kind
-- ("cancelled", "unsupported", or nil).
local function resolve(app, ctx, args, ask)
	local cwd = app.pane.cwd(ctx.block_id)

	local city = explicit_city(app, args)
	if city ~= nil then
		-- An explicit city that gc refuses is an error, never a reason to
		-- look for a different one.
		local pin, err = client.whereami(cwd, city)
		if pin == nil then
			return nil, "Stop City…: " .. err
		end
		return pin
	end

	if cwd == nil then
		return nil,
			"Stop City…: this pane has no directory, so no city can be found. Nothing was stopped."
	end

	local pin, err, why = client.whereami(cwd, nil)
	if pin ~= nil then
		return pin
	end
	if why ~= "no-city" then
		return nil, "Stop City…: " .. err
	end

	-- No city for this directory: offer what core gc lists, and dispatch
	-- nothing until one is chosen.
	local cities, cerr = client.cities(cwd)
	if cities == nil then
		return nil, "Stop City…: " .. cerr
	end
	if #cities == 0 then
		return nil,
			"Stop City…: no Gas City was found for this directory, and gc cities lists none. Nothing was stopped."
	end

	local items = {}
	for _, entry in ipairs(cities) do
		items[#items + 1] = {
			id = entry.path,
			title = entry.name,
			subtitle = entry.path,
			icon = "folder",
		}
	end
	local picked, pwhy = ask("pick", {
		title = "Stop which city?",
		placeholder = "Filter cities",
		confirm = "Choose",
		items = items,
	})
	if picked == nil then
		if pwhy == "unsupported" then
			return nil, nil, "unsupported"
		end
		-- Only a dismissal is a cancellation. A picker that could not be shown
		-- (busy, timeout, no client, failed) says so, as confirmation does.
		if pwhy == "cancelled" or pwhy == "dismissed" then
			return nil, nil, "cancelled"
		end
		return nil,
			"Stop City…: the city picker could not be shown: " .. tostring(pwhy or "no answer")
	end

	local chosen, cerr2 = client.whereami(cwd, picked)
	if chosen == nil then
		return nil, "Stop City…: " .. cerr2
	end
	return chosen
end
M.resolve = resolve

-- Resolves, checks pack identity and protocol, confirms the same pin, and
-- dispatches once. Returns the action result, or nil and a failure that names
-- the step.
function M.run(app, ctx, args, ask)
	if type(ask) ~= "function" then
		return nil, M.UNAVAILABLE
	end
	local pin, err, why = resolve(app, ctx, args, ask)
	if pin == nil then
		if why == "unsupported" then
			return nil, M.UNAVAILABLE
		end
		if why == "cancelled" then
			return { output = "Stop City… was cancelled; nothing was stopped." }
		end
		return nil, err
	end

	local ok, perr = client.protocol(pin.root, pin.root)
	if not ok then
		return nil, "Stop City… refused before stopping anything: " .. perr
	end

	local picked, pwhy = ask("pick", {
		title = "Stop " .. pin.name .. "?",
		confirm = "Stop city",
		items = {
			{
				id = pin.root,
				title = pin.name,
				subtitle = pin.root,
				detail = M.WARNING,
				icon = "server",
			},
		},
	})
	if picked == nil then
		if pwhy == "unsupported" then
			return nil, M.UNAVAILABLE
		end
		if pwhy == "cancelled" or pwhy == "dismissed" then
			return {
				output = "Stop City… was cancelled; " .. pin.name .. " was not stopped.",
			}
		end
		return nil,
			"Stop City…: the confirmation could not be shown: " .. tostring(pwhy or "no answer")
	end

	-- The confirmation showed one name at one root. Read that root again so a
	-- city replaced while the prompt was open cannot be stopped in its place.
	-- A lookup that fails is a refusal, not a reason to dispatch the stop.
	-- The name also travels with the stop and the backend compares it at the
	-- moment of the stop, so a city replaced between this recheck and the
	-- dispatch is refused too.
	local current, cerr = client.whereami(pin.root, pin.root)
	if current == nil then
		return nil,
			"Stop City… refused before stopping anything: could not confirm "
				.. pin.name
				.. " at "
				.. pin.root
				.. ": "
				.. tostring(cerr)
	end
	if current.name ~= pin.name then
		return nil,
			"Stop City… refused before stopping anything: "
				.. pin.name
				.. " was confirmed at "
				.. pin.root
				.. ", but that path now holds "
				.. current.name
				.. "."
	end

	local reply, rerr = client.run(pin, "stop_city", { ["expect-name"] = pin.name })
	if reply == nil then
		return nil, "Stop City…: " .. rerr
	end
	return { output = reply.output or ("stopped " .. pin.name) }
end

return M
