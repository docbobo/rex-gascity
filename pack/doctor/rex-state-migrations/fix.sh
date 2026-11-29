#!/bin/sh
# gc doctor --fix for rex-gascity-runtime:rex-state-migrations.
#
# The provider advances each city's state version one ordered step at a time:
# merge a fallback state dir into the pinned one, then rewrite pre-tag label
# spellings in binding records and live Rex panes. This script only resolves
# the binary and passes the fix through, so one behavior lives in one place.
#
# A cold provider cache is warmed through the rex-binary fix, which owns the
# cache path and its network guards. Exit 0 when every city is at the current
# state version, 1 with the cities still behind or the manual steps on stderr,
# 2 when the provider cannot be resolved or the state cannot be read.
set -eu
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)
. "$script_dir/provider.sh"
resolve_migration_provider fix
exec "$migration_provider" migrate --doctor
