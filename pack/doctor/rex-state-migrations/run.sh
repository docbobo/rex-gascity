#!/bin/sh
# gc doctor check rex-gascity-runtime:rex-state-migrations.
#
# The provider walks every city state dir and reports, per city, the versioned
# steps it still needs. This script only resolves the binary and passes the
# dry run through, so one behavior lives in one place.
#
# `gc doctor --check <row> --fix` passes --fix to this script, so it takes the
# fix path too; gc may also call fix.sh directly. Exit 0 when every city is at
# the current state version, 1 when a city is behind or left a manual step,
# 2 when the provider cannot be resolved or the state cannot be read.
set -eu
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)
. "$script_dir/provider.sh"
mode=check
for arg in "$@"; do
  [ "$arg" = "--fix" ] && mode=fix
done
resolve_migration_provider "$mode"
if [ "$mode" = fix ]; then
  exec "$migration_provider" migrate --doctor
fi
exec "$migration_provider" migrate --doctor --dry-run
