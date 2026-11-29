-- The shell fragments the extension writes, in one place.
--
-- Each fragment is POSIX sh, like the scripts that embed it. One home means a
-- test can run the same text a pane runs, instead of comparing strings.

local shell = require("gascity.shell")

local M = {}

-- The lines that walk up from the working directory to the city. The rule
-- lives in `gascity.shell`; this name is what the scripts already call.
function M.walk_up_city(variable)
	return shell.city_walk(variable)
end

-- Reads rows back as one line, since the answer is read off the screen, where
-- a long line is broken into rows.
function M.one_line_json()
	return "tr -d '\\n'"
end

return M
