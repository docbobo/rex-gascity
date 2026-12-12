#!/bin/sh
# gc doctor check rex-gascity-runtime:rex-listener.
#
# The provider spawns the listener on demand and the listener exits itself when
# no session tab was attached for GC_REX_LISTENER_STALE_AFTER seconds. This
# check reports that lifecycle per city: the recorded process and whether it is
# really a listener of this build, the published document and its age, the
# heartbeat, the log, and the one fault when the three disagree.
#
# The provider walks every city state dir (`gc-runtime-rex listener --doctor`)
# and keeps its own exit contract: 0 when every city is running or stopped, 1
# when any city is wedged or wrong-build, and 2 when the state base or a city
# cannot be read. gc's pack protocol is a
# different one: 0 is OK, 1 is an advisory warning, and 2 is an error that
# fails the run. gc runs this script with no arguments and only consults fix.sh
# after a non-OK result, so this script is the adapter between the two: it maps
# the provider's fault (1) and its unreadable-state error (2) onto gc's error
# (2), because a wedged or wrong-build listener is a fault an operator has to
# act on, and lets a pass (0) stay a pass. Without that mapping gc would
# downgrade the wedge to a warning and exit 0. This script also resolves the
# provider before it runs it, and when that fails it reports the cause and
# exits 2 itself; the provider never runs in that case, so the resolution exit
# is the adapter's, not the provider's. See docs/rex-provider.md
# ("Which command exposes which codes").
#
# `gc doctor --check rex-gascity-runtime:rex-listener --fix` invokes fix.sh, not
# this script; a direct caller may pass `--fix` here to take the fix path too.
# `gc doctor --fix` runs this check and dispatches fix.sh only after a non-OK
# result (gascity internal/doctor/doctor.go:121). A stopped city -- the only
# city a cleanup targets -- is OK and exits 0, so the removal never runs through
# that gate; run cleanup.sh directly to drop a stopped city's sidecars. A fix
# only drops the sidecars (pid file, heartbeat, log) of a city with no live
# listener and no readable, fresh document, and never removes state.json.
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

rc=0
if [ "$mode" = fix ]; then
  "$listener_provider" listener --doctor --fix || rc=$?
else
  "$listener_provider" listener --doctor --dry-run || rc=$?
fi

# gc's pack protocol: a pass stays 0, every provider fault is a blocking error.
case $rc in
0) exit 0 ;;
*) exit 2 ;;
esac
