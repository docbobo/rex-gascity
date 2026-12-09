#!/bin/sh
# Live acceptance for the per-city listener (`pack/listener/listener.lua`).
#
# This is the opt-in half of the listener's verification. It needs a running Rex
# server, `jq`, and a scratch session the operator owns, so it is never part of
# `make test` or `pack/tests/verify.sh`. Without the opt-in it prints what it
# needs and exits 0; once it starts it fails non-zero rather than passing
# unverified.
#
# Usage:
#   GC_REX_LISTENER_LIVE=1 REX_SESSION=session:<id> sh pack/tests/listener-live.sh
#
# The session stays the operator's: this script opens windows in it and kills
# only the listener process it started. It never destroys the session.
#
# It covers AC-1..AC-5 (ADR-0043): the listener publishes a document the codec
# accepts, its revision follows a live session.view, a burst of window creates
# reaches the file in one re-read, a SIGKILL freezes published_at instead of
# leaving a torn document, and the file holds exactly the configured session.
set -eu

if [ "${GC_REX_LISTENER_LIVE:-0}" != "1" ]; then
	echo "listener-live: skipped; set GC_REX_LISTENER_LIVE=1 and REX_SESSION=session:<id> to run it"
	exit 0
fi

if [ -z "${REX_SESSION:-}" ]; then
	echo "listener-live: skipped; set REX_SESSION=session:<id> to the scratch session to watch"
	exit 0
fi

for tool in rex jq; do
	if ! command -v "$tool" >/dev/null 2>&1; then
		echo "listener-live: skipped; $tool is not on PATH, so the live check cannot run" >&2
		exit 0
	fi
done

repo=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd)
script=$repo/pack/listener/listener.lua
if [ ! -f "$script" ]; then
	echo "listener-live: $script does not exist" >&2
	exit 1
fi

# The script scopes itself with `rex do -s`; an older rex without that flag
# would silently watch every session, so say so instead of guessing.
if ! rex do --help 2>&1 | grep -q -- '-s, --session'; then
	echo "listener-live: skipped; this rex does not offer 'rex do -s'; see docs/REX-CONTRACT.md" >&2
	exit 0
fi
if ! rex window new --help >/dev/null 2>&1; then
	echo "listener-live: skipped; this rex has no 'rex window new'; see docs/REX-CONTRACT.md" >&2
	exit 0
fi

view() {
	rex api call session.view "$(jq -nc --arg s "$REX_SESSION" '{session_id:$s}')"
}

if ! view >/dev/null 2>&1; then
	echo "listener-live: skipped; no Rex server answered session.view for $REX_SESSION" >&2
	exit 0
fi

state=$(mktemp -d "${TMPDIR:-/tmp}/listener-live.XXXXXX")
heartbeat=$state/listener/heartbeat
document=$state/listener/state.json
mkdir -p "$state/listener"
: > "$heartbeat"
listener_pid=
touch_pid=

cleanup() {
	if [ -n "${listener_pid:-}" ]; then
		kill -9 "$listener_pid" 2>/dev/null || true
	fi
	if [ -n "${touch_pid:-}" ]; then
		kill "$touch_pid" 2>/dev/null || true
	fi
	rm -rf "$state"
}
trap cleanup EXIT HUP INT TERM

fail() {
	echo "listener-live: $*" >&2
	exit 1
}

# The provider touches the heartbeat; here the loop stands in for it.
(
	while :; do
		touch "$heartbeat"
		sleep 2
	done
) &
touch_pid=$!

GC_REX_LISTENER_SESSION=$REX_SESSION \
GC_REX_LISTENER_STATE_DIR=$state \
GC_REX_LISTENER_HEARTBEAT=$heartbeat \
GC_REX_LISTENER_BUILD_ID="live-$(date -u +%Y%m%dT%H%M%SZ)" \
	rex do -s "$REX_SESSION" "$script" >"$state/listener.log" 2>&1 &
listener_pid=$!

wait_for() {
	label=$1
	shift
	i=0
	while [ "$i" -lt 60 ]; do
		if "$@" >/dev/null 2>&1; then
			return 0
		fi
		if ! kill -0 "$listener_pid" 2>/dev/null; then
			cat "$state/listener.log" >&2 || true
			fail "the listener exited while waiting for $label (log: $state/listener.log)"
		fi
		sleep 0.5
		i=$((i + 1))
	done
	return 1
}

json_ok() {
	jq empty "$document"
}

wait_for "the first document" json_ok ||
	fail "no document within 30 s (log: $state/listener.log)"

schema=$(jq -r '.schema' "$document")
[ "$schema" = "rex.listener.state.v1" ] ||
	fail "the document's schema is $schema, want rex.listener.state.v1"

session_count=$(jq -r '.sessions | keys | length' "$document")
[ "$session_count" = "1" ] ||
	fail "the document holds $session_count session(s), want exactly the configured one"
jq -e --arg s "$REX_SESSION" '.sessions[$s] != null' "$document" >/dev/null ||
	fail "the document has no entry for $REX_SESSION"

file_revision() {
	jq -r --arg s "$REX_SESSION" '.sessions[$s].revision // empty' "$document"
}

same_revision() {
	[ "$(file_revision)" = "$1" ]
}

live_revision=$(view | jq -r '.revision')
[ "$live_revision" != "null" ] || fail "session.view did not return a revision"
wait_for "revision $live_revision" same_revision "$live_revision" ||
	fail "the file's revision $(file_revision) never matched the live revision $live_revision"

before=$(file_revision)
for n in 1 2 3; do
	rex window new -s "$REX_SESSION" "listener-live-$n" --focus=false >/dev/null ||
		fail "rex window new failed for window $n"
done
after=$(view | jq -r '.revision')
[ "$after" -gt "$before" ] ||
	fail "the window burst did not bump the live revision ($before -> $after)"
wait_for "the burst" same_revision "$after" ||
	fail "the burst's revision $after never reached the file (still $(file_revision))"

frozen=$(jq -r '.published_at' "$document")
kill -9 "$listener_pid" 2>/dev/null || true
wait "$listener_pid" 2>/dev/null || true
listener_pid=
kill "$touch_pid" 2>/dev/null || true
touch_pid=

sleep 3
json_ok || fail "the document no longer parses after SIGKILL"
now=$(jq -r '.published_at' "$document")
[ "$now" = "$frozen" ] ||
	fail "published_at moved after SIGKILL ($frozen -> $now)"
frozen_count=$(jq -r '.sessions | keys | length' "$document")
[ "$frozen_count" = "1" ] ||
	fail "the frozen document holds $frozen_count session(s), want one"

echo "listener-live: ok; $REX_SESSION revision $after, published_at froze at $frozen after SIGKILL"
