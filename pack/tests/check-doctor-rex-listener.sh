#!/bin/sh
# Guard for the listener doctor row: pack/doctor/rex-listener, and the provider
# command it wraps (`gc-runtime-rex listener --doctor [--dry-run|--fix]`).
#
# The three verdict classes the row promises are driven through the real binary
# over a scratch state base:
#   1. a city that never needed a listener: no fault, exit 0;
#   2. a city with a heartbeat but no pid: a fault, exit 1;
#   3. --fix drops that city's sidecars, keeps state.json, and a second run is
#      clean (idempotent).
#
# Usage: sh pack/tests/check-doctor-rex-listener.sh
# Needs go; skips with exit 0 when the toolchain is absent.
set -eu

repo=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd -P)
work=$(mktemp -d "${TMPDIR:-/tmp}/check-doctor-rex-listener.XXXXXX")
trap 'rm -rf "$work"' EXIT HUP INT TERM

fail() {
  echo "check-doctor-rex-listener: $1" >&2
  exit 1
}

command -v go >/dev/null 2>&1 || {
  echo "check-doctor-rex-listener: skip: go is not on PATH"
  exit 0
}

bin=$work/gc-runtime-rex
go -C "$repo/provider" build -o "$bin" ./cmd/gc-runtime-rex || fail "go build failed"

# The scripts themselves must stay runnable; the provider answers, the scripts
# only resolve it.
for script in run.sh fix.sh; do
  [ -x "$repo/pack/doctor/rex-listener/$script" ] || fail "pack/doctor/rex-listener/$script is not executable"
done

base=$work/state
mkdir -p "$base/unused" "$base/wedged/listener"
# A city dir is one with a format marker; the walk skips a bare directory.
printf '2\n' >"$base/unused/format-version"
printf '2\n' >"$base/wedged/format-version"
printf '{"schema":"rex.listener.state.v1","build_id":"b","published_at":"2020-01-01T00:00:00Z"}\n' >"$base/wedged/state.json"
: >"$base/wedged/listener/heartbeat"
: >"$base/wedged/listener/listener.log"
printf 'pid=999999\nbuild_id=b\nstart_ticks=1\n' >"$base/wedged/listener/listener.pid"

export GC_REX_STATE_DIR=$base

check_out=$work/check.out
if "$bin" listener --doctor --dry-run >"$check_out" 2>&1; then
  fail "a heartbeat with no live pid must exit 1"
else
  [ $? -eq 1 ] || fail "a fault must exit 1"
fi
grep -q "city unused:" "$check_out" || fail "the unused city is not reported"
grep -q "city wedged:" "$check_out" || fail "the wedged city is not reported"
grep -q "1 city listener(s) need attention" "$check_out" || fail "the verdict line is missing"
[ -f "$base/wedged/listener/heartbeat" ] || fail "a dry run removed a file"

fix_out=$work/fix.out
"$bin" listener --doctor --fix >"$fix_out" 2>&1 || fail "the fix must exit 0"
grep -q "were cleared of stale sidecars" "$fix_out" || fail "the fix verdict line is missing"
for name in listener.pid heartbeat listener.log; do
  [ ! -e "$base/wedged/listener/$name" ] || fail "--fix left $name"
done
[ -f "$base/wedged/state.json" ] || fail "--fix removed state.json"

"$bin" listener --doctor >"$work/second.out" 2>&1 || fail "the second run must exit 0"
grep -q "every city listener is consistent" "$work/second.out" || fail "the second run is not clean"

echo "check-doctor-rex-listener: ok"
