#!/bin/sh
# ui/lua/gascity/catalogue.lua against the backend's own catalogue.
#
# The Go renderer (`renderCatalogueLua`) is the source and `make catalogue`
# regenerates the snapshot. This runs the same test without -update, so a
# checked-in snapshot that differs from the backend fails here. Nothing calls
# `gc` or a Rex server: the catalogue is static.
#
# Usage: sh pack/tests/check-catalogue.sh
# Exits non-zero with the drift and the remedy on failure.
set -eu

repo=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd -P)

if ! out=$(cd "$repo" && go -C provider test ./cmd/gc-runtime-rex -run '^TestCatalogueMatchesLuaSnapshot$' -count=1 2>&1); then
  printf '%s\n' "$out" >&2
  echo "check-catalogue: ui/lua/gascity/catalogue.lua is stale; run \`make catalogue\`" >&2
  exit 1
fi
