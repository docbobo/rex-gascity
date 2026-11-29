#!/bin/sh
# gc <binding> ui: the pack's UI backend for the Rex Lua extension.
#
# Every word after `ui` goes to `gc-runtime-rex ui` unchanged: this script adds
# no argument, parses no flag and rewrites no exit code. `gc` selects the city,
# sets GC_CITY_PATH and GC_PACK_DIR, and passes the script's exit code through.
# See help.md and docs/arch/ui-architecture.md §3.
set -eu

exec "${GC_PACK_DIR:?run through gc so GC_PACK_DIR is set}/bin/gc-runtime-rex" ui "$@"
