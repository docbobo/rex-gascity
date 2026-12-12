#!/bin/sh
# Explicit listener-sidecar cleanup, run directly instead of through gc's fix
# gate.
#
# `gc doctor --fix` runs this row's check first and dispatches fix.sh only when
# the check returns non-OK (gascity internal/doctor/doctor.go:121). A stopped
# city -- the only city a cleanup targets -- is OK and exits 0, so that gate
# never reaches the removal, and an operator who follows the runbook leaves the
# sidecars in place. This script runs the same bounded removal directly:
#
#   sh pack/doctor/rex-listener/cleanup.sh
#
# It removes listener.pid, heartbeat and listener.log only where no verified
# live listener is recorded and no fresh document was published. state.json is
# never removed, no process is ever signalled, and a second run removes nothing.
set -eu
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)
. "$script_dir/provider.sh"
resolve_listener_provider fix
exec "$listener_provider" listener --doctor --fix
