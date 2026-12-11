#!/bin/sh
# Guard for the listener-bench measurement driver
# (`pack/tests/listener-bench.sh`, ADR-0043, issue #360).
#
# The live numbers cannot be reproduced in CI, so this check proves the driver's
# deterministic half: that it refuses without the opt-in, that its percentile /
# median / p95 / max arithmetic over a known TSV is right, that its JSON summary
# carries the contract fields, that the disabled condition exports both reader
# switches, and that the enabled precondition rejects a document whose build id
# or freshness does not match. It needs no Rex server, no `gc`, no network.
#
# Usage: sh pack/tests/check-listener-bench.sh
set -eu

repo=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd)
driver=$repo/pack/tests/listener-bench.sh

[ -f "$driver" ] || {
	echo "check-listener-bench: $driver does not exist" >&2
	exit 1
}

work=$(mktemp -d "${TMPDIR:-/tmp}/check-listener-bench.XXXXXX")
trap 'rm -rf "$work"' EXIT HUP INT TERM

fail() {
	echo "check-listener-bench: $1" >&2
	exit 1
}

# A field out of the driver's compact JSON. The driver emits keys in a fixed
# order with no whitespace, so a single-line match is exact.
json_number() {
	printf '%s' "$1" | sed -n "s/.*\"$2\":\(-\{0,1\}[0-9][0-9.]*\).*/\1/p"
}
json_line() {
	printf '%s\n' "$1" | grep "\"condition\":\"$2\"" || true
}

# --- 1. refusal without the opt-in -----------------------------------------

# Clear any inherited opt-in: with GC_REX_LISTENER_BENCH=1 exported by the
# caller, the driver would enter --latency and fail (or measure) for the wrong
# reason instead of exercising the refusal.
if GC_REX_LISTENER_BENCH=0 sh "$driver" --latency >"$work/out1" 2>"$work/err1"; then
	fail "the driver ran the latency measurement without GC_REX_LISTENER_BENCH=1"
fi
grep -q 'GC_REX_LISTENER_BENCH' "$work/err1" ||
	fail "the refusal does not name GC_REX_LISTENER_BENCH=1: $(cat "$work/err1")"

# --- 2. percentile / median / p95 / max over a fixed TSV -------------------

# disabled: 1..100 -> n=100, median=50.5, p95=95, max=100
# enabled:  3,6,...,300 -> n=100, median=151.5, p95=285, max=300
{
	i=1
	while [ "$i" -le 100 ]; do
		printf 'disabled\t%s\n' "$i"
		i=$((i + 1))
	done
	i=1
	while [ "$i" -le 100 ]; do
		printf 'enabled\t%s\n' "$((i * 3))"
		i=$((i + 1))
	done
} >"$work/latency.tsv"

population='{"sessions":4,"windows":50,"blocks":50}'
summary=$(GC_REX_LISTENER_BENCH=1 GC_REX_LISTENER_BENCH_POPULATION="$population" \
	sh "$driver" --summary <"$work/latency.tsv") ||
	fail "the driver's --summary failed"

disabled=$(json_line "$summary" disabled)
[ -n "$disabled" ] || fail "no disabled summary line in: $summary"
[ "$(json_number "$disabled" n)" = "100" ] || fail "disabled n: $disabled"
[ "$(json_number "$disabled" median_ms)" = "50.5" ] || fail "disabled median: $disabled"
[ "$(json_number "$disabled" p95_ms)" = "95" ] || fail "disabled p95: $disabled"
[ "$(json_number "$disabled" max_ms)" = "100" ] || fail "disabled max: $disabled"
printf '%s' "$disabled" | grep -q "\"population\":$population" ||
	fail "the disabled summary does not carry the population: $disabled"

enabled=$(json_line "$summary" enabled)
[ -n "$enabled" ] || fail "no enabled summary line in: $summary"
[ "$(json_number "$enabled" n)" = "100" ] || fail "enabled n: $enabled"
[ "$(json_number "$enabled" median_ms)" = "151.5" ] || fail "enabled median: $enabled"
[ "$(json_number "$enabled" p95_ms)" = "285" ] || fail "enabled p95: $enabled"
[ "$(json_number "$enabled" max_ms)" = "300" ] || fail "enabled max: $enabled"

[ "$(printf '%s\n' "$summary" | grep -c '"schema":"rex.listener.bench.v1"')" -eq 2 ] ||
	fail "each summary line must carry the schema: $summary"

# --- 2b. the ns summary input is converted to milliseconds -----------------

# The event-latency rows are nanoseconds (`date +%s%N`): 1000000 ns is 1 ms.
{
	printf 'session_view_changed\t1000000\n'
	printf 'session_view_changed\t2000000\n'
	printf 'session_view_changed\t3000000\n'
	printf 'terminal.process_changed\t4000000\n'
	printf 'terminal.process_changed\t8000000\n'
	printf 'terminal.process_changed\t12000000\n'
} >"$work/event-latency-ns.tsv"

nssummary=$(GC_REX_LISTENER_BENCH=1 sh "$driver" --summary-ns <"$work/event-latency-ns.tsv") ||
	fail "the driver's --summary-ns failed"

view=$(json_line "$nssummary" session_view_changed)
[ -n "$view" ] || fail "no session_view_changed summary line in: $nssummary"
[ "$(json_number "$view" n)" = "3" ] || fail "session_view_changed n: $view"
[ "$(json_number "$view" median_ms)" = "2" ] || fail "session_view_changed median: $view"
[ "$(json_number "$view" max_ms)" = "3" ] || fail "session_view_changed max: $view"

proc=$(json_line "$nssummary" terminal.process_changed)
[ -n "$proc" ] || fail "no terminal.process_changed summary line in: $nssummary"
[ "$(json_number "$proc" n)" = "3" ] || fail "terminal.process_changed n: $proc"
[ "$(json_number "$proc" median_ms)" = "8" ] || fail "terminal.process_changed median: $proc"
[ "$(json_number "$proc" max_ms)" = "12" ] || fail "terminal.process_changed max: $proc"

# --- 3. the disabled condition exports both reader switches ----------------

printed=$(GC_REX_LISTENER_BENCH=1 sh "$driver" --print-condition disabled) ||
	fail "the driver's --print-condition disabled failed"
printf '%s\n' "$printed" | grep -qx 'GC_REX_LISTENER_SPAWN=0' ||
	fail "the disabled condition does not export GC_REX_LISTENER_SPAWN=0: [$printed]"
printf '%s\n' "$printed" | grep -qx 'GC_REX_LISTENER_MAX_AGE=0' ||
	fail "the disabled condition does not export GC_REX_LISTENER_MAX_AGE=0: [$printed]"

# --- 4. the enabled precondition rejects a bad document --------------------

now=$(date -u +%Y-%m-%dT%H:%M:%S.000Z)
old=$(date -u -d '2000-01-01T00:00:00Z' +%Y-%m-%dT%H:%M:%S.000Z 2>/dev/null ||
	date -u -j -f '%Y-%m-%dT%H:%M:%SZ' '2000-01-01T00:00:00Z' +%Y-%m-%dT%H:%M:%S.000Z)

mkdoc() { # path build_id published_at
	cat >"$1" <<EOF
{
  "schema": "rex.listener.state.v1",
  "build_id": "$2",
  "published_at": "$3",
  "sessions": {}
}
EOF
}

build='2026.12.03+abcdefg'

# refusal: MAX_AGE=0 paired with no measurement session
if env GC_REX_LISTENER_BENCH=1 GC_REX_LISTENER_MAX_AGE=0 GC_REX_LISTENER_BUILD_ID="$build" \
	sh "$driver" --check-document "$work/good.json" >"$work/out2" 2>"$work/err2"; then
	fail "the driver accepted MAX_AGE=0 with no measurement session"
fi
grep -qiE 'REX_SESSION|MAX_AGE=0' "$work/err2" ||
	fail "the refusal does not name the missing session or the disabled cache: $(cat "$work/err2")"

# a matching, fresh document passes
mkdoc "$work/good.json" "$build" "$now"
env GC_REX_LISTENER_BENCH=1 GC_REX_LISTENER_MAX_AGE=3 REX_SESSION=session:scratch \
	GC_REX_LISTENER_BUILD_ID="$build" sh "$driver" --check-document "$work/good.json" \
	>"$work/out3" 2>"$work/err3" ||
	fail "a matching, fresh document was rejected: $(cat "$work/err3")"

# a wrong build id fails
mkdoc "$work/badbuild.json" '2026.12.03+zzzzzzz' "$now"
if env GC_REX_LISTENER_BENCH=1 GC_REX_LISTENER_MAX_AGE=3 REX_SESSION=session:scratch \
	GC_REX_LISTENER_BUILD_ID="$build" sh "$driver" --check-document "$work/badbuild.json" \
	>"$work/out4" 2>"$work/err4"; then
	fail "a document with the wrong build id was accepted"
fi

# a stale published_at fails
mkdoc "$work/stale.json" "$build" "$old"
if env GC_REX_LISTENER_BENCH=1 GC_REX_LISTENER_MAX_AGE=3 REX_SESSION=session:scratch \
	GC_REX_LISTENER_BUILD_ID="$build" sh "$driver" --check-document "$work/stale.json" \
	>"$work/out5" 2>"$work/err5"; then
	fail "a stale document was accepted"
fi

echo "check-listener-bench: ok"
