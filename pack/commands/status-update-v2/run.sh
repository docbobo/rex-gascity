#!/bin/sh
# gc <binding> status-update-v2: ask the mayor for a status update, wait for
# the reply, and render it here in the look `status-update` uses in its pane.
#
# The logic lives beside this script as status_update_v2.py. gc passes stdin,
# stdout, and stderr through, so the report lands in the window the command
# was run from. See help.md and status_update_v2.py's docstring.
set -eu

here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
dir=$here
if [ -n "${GC_PACK_DIR:-}" ] && [ -f "$GC_PACK_DIR/commands/status-update-v2/status_update_v2.py" ]; then
	dir=$GC_PACK_DIR/commands/status-update-v2
fi

if ! command -v python3 >/dev/null 2>&1; then
	printf 'status-update-v2: python3 not found on PATH\n' >&2
	exit 127
fi

exec python3 "$dir/status_update_v2.py" "$@"
