#!/bin/sh
# gc doctor check rex-gascity-runtime:rex-listener.
#
# The provider spawns the listener on demand and the listener exit itself when
# no session tab was attached for GC_REX_LISTENER_STALE_AFTER seconds. This
# check reports that lifecycle per city: the recorded process and whether it is
# really a listener of this build, the published document and its age, the
# heartbeat, the log, and the one fault when the three disagree.
#
# The provider walks every city state dir (`gc-runtime-rex listener --doctor`);
# this script only resolves the binary and passes the dry run through, so one
# behavior lives in one place.
#
# `gc doctor --check rex-gascity-runtime:rex-listener --fix` passes --fix to
# this script, so it takes the fix path too; gc may also call fix.sh directly.
# A fix only drops the sidecars (pid file, heartbeat, log) of a city with no
# live listener and no fresh document, and never removes state.json.
# Exit 0 when every city is consistent or the listener was never needed,
# 1 on a fault, 2 when the provider cannot be resolved or the state cannot be
# read.
set -eu
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)
. "$script_dir/provider.sh"
mode=check
for arg in "$@"; do
  [ "$arg" = "--fix" ] && mode=fix
done
resolve_listener_provider "$mode"
if [ "$mode" = fix ]; then
  exec "$listener_provider" listener --doctor --fix
fi
exec "$listener_provider" listener --doctor --dry-run
