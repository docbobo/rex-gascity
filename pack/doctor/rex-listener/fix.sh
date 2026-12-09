#!/bin/sh
# gc doctor fix rex-gascity-runtime:rex-listener.
#
# Same row as run.sh, on the fix path: the provider reports each city and
# removes the listener sidecars (pid file, heartbeat, log) only where no live
# listener is recorded and no fresh document was published. state.json is never
# removed, no process is ever signalled, and a second run removes nothing.
set -eu
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)
. "$script_dir/provider.sh"
resolve_listener_provider fix
exec "$listener_provider" listener --doctor --fix "$@"
