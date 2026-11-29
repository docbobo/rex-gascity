#!/bin/sh
# gc doctor --fix for rex-gascity-runtime:rex-pretag-labels.
#
# Converts the pre-tag labels and state-dir spellings once: the provider
# renames the live session, tab and pane labels, rewrites each binding record
# to match, merges a fallback state directory into the city's pinned one, and
# records the state/format generation. This script only resolves the binary
# and passes the fix through, so one behavior lives in one place.
#
# A cold provider cache is warmed through the rex-binary fix, which owns the
# cache path and its network guards. Exit 0 when nothing pre-tag remains, 1
# with the remaining manual steps on stderr, 2 when the provider cannot be
# resolved or the state cannot be read.
set -eu
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)
. "$script_dir/provider.sh"
resolve_pretag_provider fix
exec "$pretag_provider" doctor --fix pretag-labels
