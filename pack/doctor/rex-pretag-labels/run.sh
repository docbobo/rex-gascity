#!/bin/sh
# gc doctor check rex-gascity-runtime:rex-pretag-labels.
#
# The provider reports (and `--fix` converts) the labels and state-dir
# spellings older builds wrote. This script only resolves the binary and
# passes the check through, so one behavior lives in one place.
#
# `gc doctor --check <row> --fix` passes --fix to this script, so it takes the
# fix path too; gc may also call fix.sh directly. Exit 0 when nothing pre-tag
# remains, 1 when it does (a warning: a pre-tag label renders oddly, nothing
# else breaks), 2 when the provider cannot be resolved or the state cannot be
# read.
set -eu
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)
. "$script_dir/provider.sh"
mode=check
for arg in "$@"; do
  [ "$arg" = "--fix" ] && mode=fix
done
resolve_pretag_provider "$mode"
exec "$pretag_provider" "doctor" "--$mode" pretag-labels
