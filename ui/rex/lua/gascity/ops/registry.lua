-- Gas City UI: the Control Center's ops, in menu order.
--
-- This is the only list of actions. `gascity.model.menu` renders it and
-- `gascity.control_center` dispatches through it, so menu order has exactly one
-- writer and an action's handler is its own `run`.

local open_terminal = require("gascity.ops.open_terminal")
local resume_rig = require("gascity.ops.resume_rig")
local suspend_rig = require("gascity.ops.suspend_rig")
local run_command = require("gascity.ops.run_command")

---@type GascityOp[]
return {
	open_terminal,
	resume_rig,
	suspend_rig,
	run_command,
}
