#!/bin/sh
# Guard for the listener state file contract. `pack/listener/state.lua` (the
# Lua writer's codec) and `provider/internal/listenerstate` (the Go reader) are
# both tested against `testdata/listener-state/state.v1.json`. This check runs
# the Lua half: decode the fixture, assert its values, re-encode, and compare
# key sets, kinds and values. A rename or a type change on either side fails
# here instead of shipping as silently stale state.
#
# The Lua interpreter is not a runtime dependency of the pack: rex supplies the
# host when it is installed, a bare Lua does in CI (which installs lua5.1), and
# without either this check fails loudly rather than passing unverified.
# GC_SKIP_REX_TESTS=1 is the explicit opt-out.
#
# Usage: sh pack/tests/check-listener-state.sh
set -eu

repo=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd)
contract=$repo/pack/tests/listener-state-contract.lua

[ -f "$repo/pack/listener/state.lua" ] || {
	echo "check-listener-state: pack/listener/state.lua does not exist" >&2
	exit 1
}
[ -f "$contract" ] || {
	echo "check-listener-state: $contract does not exist" >&2
	exit 1
}
[ -f "$repo/testdata/listener-state/state.v1.json" ] || {
	echo "check-listener-state: the listener state fixture does not exist" >&2
	exit 1
}

if command -v rex >/dev/null 2>&1; then
	rex do "$contract" || exit 1
	exit 0
fi

for lua in lua5.1 lua lua5.4 luajit; do
	if command -v "$lua" >/dev/null 2>&1; then
		"$lua" "$contract" || exit 1
		echo "check-listener-state: rex not on PATH; ran the codec under $lua"
		exit 0
	fi
done

if [ "${GC_SKIP_REX_TESTS:-0}" = "1" ]; then
	echo "check-listener-state: skipped; no rex or lua on PATH (GC_SKIP_REX_TESTS=1)"
	exit 0
fi

echo "check-listener-state: neither rex nor lua is on PATH, so the codec could not be verified" >&2
exit 1
