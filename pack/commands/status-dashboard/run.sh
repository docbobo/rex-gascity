#!/bin/sh
# gc <binding> status-dashboard: ask the mayor for a status update, wait for
# the reply, and render it here in the look `status-update` uses in its pane.
#
# The logic lives beside this script as status_dashboard.py. gc passes stdin,
# stdout, and stderr through, so the report lands in the window the command
# was run from. See help.md and status_dashboard.py's docstring.
set -eu

here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
dir=$here
if [ -n "${GC_PACK_DIR:-}" ] && [ -f "$GC_PACK_DIR/commands/status-dashboard/status_dashboard.py" ]; then
	dir=$GC_PACK_DIR/commands/status-dashboard
fi

if ! command -v python3 >/dev/null 2>&1; then
	printf 'status-dashboard: python3 not found on PATH\n' >&2
	exit 127
fi

exec python3 "$dir/status_dashboard.py" "$@"
