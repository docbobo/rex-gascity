#!/bin/sh
# Guard for `gc rex hello-world`.
#
# The control center runs this command in a floating pane, so it must exist,
# be executable, and print a greeting without needing a city.
#
# Usage: sh pack/tests/check-hello-world.sh
# Exits non-zero with a one-line reason on the first failed assertion.
set -eu

repo=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
run=$repo/pack/commands/hello-world/run.sh

fail() {
	echo "check-hello-world: $*" >&2
	exit 1
}

[ -f "$run" ] || fail "pack/commands/hello-world/run.sh does not exist"
[ -x "$run" ] || fail "pack/commands/hello-world/run.sh is not executable"

output=$(sh "$run")
case "$output" in
*"Hello, World!"*) ;;
*) fail "run.sh printed no greeting: $output" ;;
esac

echo "check-hello-world: hello-world prints a greeting"
