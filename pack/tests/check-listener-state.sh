#!/bin/sh
# Guard for the listener: the state file contract, the publication policy module
# and the script that writes it.
#
# 1. `pack/listener/state.lua` (the Lua codec) and `provider/internal/listenerstate`
#    (the Go reader) are both tested against `testdata/listener-state/state.v2.json`.
#    The retained `state.v1.json` stays as the rejection input.
#    The contract half decodes the fixture, asserts its values, re-encodes, and
#    compares key sets, kinds and values. A rename or a type change on either side
#    fails here instead of shipping as silently stale state.
# 2. `pack/tests/listener-publication.lua` drives `pack/listener/publication.lua`
#    directly: projection keys and null/empty distinctions, dirty-set draining,
#    tick seed/poll/republish decisions and the atomic publish, with canned reads
#    and a fixed clock and no fake host event loop.
# 3. `pack/tests/listener-script.lua` drives `pack/listener/listener.lua` with a
#    fake `rex` host: handlers, coalescing, seeding, publishing, the tick and the
#    heartbeat exit, all deterministic and with no live server.
# 4. Static adapter assertions: `pack/listener/listener.lua` holds none of the
#    projection, process or read helpers moved to the module, and
#    `pack/listener/publication.lua` makes no `rex.` host call.
#
# The Lua interpreter is not a runtime dependency of the pack: a bare lua5.1 does
# in CI (which installs lua5.1), the `rex do` host supplies Lua 5.1 when Rex is
# installed, and without either this check fails loudly rather than passing
# unverified. GC_SKIP_REX_TESTS=1 is the explicit opt-out, and it says so.
#
# Usage: sh pack/tests/check-listener-state.sh
set -eu

repo=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd)
contract=$repo/pack/tests/listener-state-contract.lua
publication_test=$repo/pack/tests/listener-publication.lua
driver=$repo/pack/tests/listener-script.lua

[ -f "$repo/pack/listener/state.lua" ] || {
	echo "check-listener-state: pack/listener/state.lua does not exist" >&2
	exit 1
}
[ -f "$repo/pack/listener/publication.lua" ] || {
	echo "check-listener-state: pack/listener/publication.lua does not exist" >&2
	exit 1
}
[ -f "$contract" ] || {
	echo "check-listener-state: $contract does not exist" >&2
	exit 1
}
[ -f "$publication_test" ] || {
	echo "check-listener-state: $publication_test does not exist" >&2
	exit 1
}
[ -f "$repo/pack/listener/listener.lua" ] || {
	echo "check-listener-state: pack/listener/listener.lua does not exist" >&2
	exit 1
}
[ -f "$driver" ] || {
	echo "check-listener-state: $driver does not exist" >&2
	exit 1
}
[ -f "$repo/testdata/listener-state/state.v2.json" ] || {
	echo "check-listener-state: the v2 listener state fixture does not exist" >&2
	exit 1
}
[ -f "$repo/testdata/listener-state/state.v1.json" ] || {
	echo "check-listener-state: the retained v1 fixture does not exist" >&2
	exit 1
}

# REQ-002: the host adapter must hold no moved projection/process/read policy,
# and the publication module must not call the host API. POSIX grep only; any
# hit fails with the offending line.
for token in \
	session_entry \
	project_clients \
	project_program_status \
	same_program_status \
	project_process \
	process_entry \
	home_string \
	block_gone \
	read_block; do
	if hit=$(grep -n "$token" "$repo/pack/listener/listener.lua"); then
		printf 'check-listener-state: listener.lua still contains moved policy %s:\n%s\n' "$token" "$hit" >&2
		exit 1
	fi
done
if hit=$(grep -n 'rex\.' "$repo/pack/listener/publication.lua"); then
	printf 'check-listener-state: publication.lua contains a rex. host call:\n%s\n' "$hit" >&2
	exit 1
fi

# The driver publishes with real io/rename, so its scratch state directory and
# the listener/ subtree must exist before it runs.
scratch=$(mktemp -d "${TMPDIR:-/tmp}/listener-script.XXXXXX")
trap 'rm -rf "$scratch"' EXIT HUP INT TERM
mkdir -p "$scratch/listener"
# A state directory whose temporary path is a non-empty directory: the
# listener's publish cannot open it, and its error cleanup cannot remove it,
# which is how the driver exercises a permanently failing publish.
mkdir -p "$scratch/frozen/listener/state.json.tmp"
: > "$scratch/frozen/listener/state.json.tmp/keep"
# The publication module test gets its own scratch tree: a listener/ directory
# for successful publishes and a frozen/listener/ whose state.json.tmp is the
# same non-empty-directory failure case.
mkdir -p "$scratch/publication/listener"
mkdir -p "$scratch/publication/frozen/listener/state.json.tmp"
: > "$scratch/publication/frozen/listener/state.json.tmp/keep"
GC_LISTENER_SCRIPT_TMP=$scratch
GC_LISTENER_PUBLICATION_TMP=$scratch/publication
GC_LISTENER_CAPTURE=$scratch/captured-state.json
export GC_LISTENER_SCRIPT_TMP GC_LISTENER_PUBLICATION_TMP GC_LISTENER_CAPTURE

run_driver() {
	GC_LISTENER_SCRIPT_TMP=$scratch "$@" || exit 1
}

run_publication() {
	GC_LISTENER_PUBLICATION_TMP=$scratch/publication "$@" || exit 1
}

# The contract half runs first: a broken codec makes the rest meaningless.
driver_ran=0
for lua in lua5.1 lua lua5.4 luajit; do
	if command -v "$lua" >/dev/null 2>&1; then
		"$lua" "$contract" || exit 1
		run_publication "$lua" "$publication_test"
		run_driver "$lua" "$driver"
		echo "check-listener-state: ran the codec, the publication module and the driver under $lua"
		driver_ran=1
		break
	fi
done

if [ "$driver_ran" -eq 0 ]; then
	if command -v rex >/dev/null 2>&1; then
		rex do "$contract" || exit 1
		run_publication rex do "$publication_test"
		run_driver rex do "$driver"
		echo "check-listener-state: ran the codec, the publication module and the driver under rex do"
		driver_ran=1
	fi
fi

# The driver saves the document it published after the projection assertions.
# Parse it with the real Go reader when Go is available, so the writer and the
# reader are checked against each other rather than only against the fixture.
if [ "$driver_ran" -eq 1 ]; then
	if [ -f "$GC_LISTENER_CAPTURE" ] && command -v go >/dev/null 2>&1; then
		(cd "$repo/provider" && go test ./internal/listenerstate \
			-run '^TestCapturedDocument$' -count=1) || exit 1
		echo "check-listener-state: captured document passed listenerstate.Parse"
	elif [ ! -f "$GC_LISTENER_CAPTURE" ]; then
		echo "check-listener-state: the listener driver did not capture a document" >&2
		exit 1
	fi
fi

if [ "$driver_ran" -eq 0 ]; then
	if [ "${GC_SKIP_REX_TESTS:-0}" = "1" ]; then
		echo "check-listener-state: skipped; no rex or lua on PATH (GC_SKIP_REX_TESTS=1)"
		exit 0
	fi
	echo "check-listener-state: neither rex nor lua is on PATH, so the listener could not be verified" >&2
	exit 1
fi
