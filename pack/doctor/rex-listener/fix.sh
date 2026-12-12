#!/bin/sh
# gc doctor fix rex-gascity-runtime:rex-listener.
#
# Same row as run.sh, on the fix path: the provider reports each city and
# removes the listener sidecars (pid file, heartbeat, log) only where no live
# listener is recorded and no readable, fresh document was published.
# state.json is never removed, no process is ever signalled, and a second run
# removes nothing.
#
# gc only reads this exit code as 0 (fix succeeded) or non-zero (fix failed),
# so the mapping run.sh documents — the provider's fault (1) and read error (2)
# both become gc's error (2) — is applied here too, for a caller who runs the
# fix script by hand.
set -eu
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)
. "$script_dir/provider.sh"
resolve_listener_provider fix

rc=0
"$listener_provider" listener --doctor --fix "$@" || rc=$?

case $rc in
0) exit 0 ;;
*) exit 2 ;;
esac
