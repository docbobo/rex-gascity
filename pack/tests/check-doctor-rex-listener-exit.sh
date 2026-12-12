#!/bin/sh
# The pack-level exit-status mapping for rex-gascity-runtime:rex-listener,
# driven through the real `gc doctor --check` entrypoint.
#
# The provider keeps its own contract (`gc-runtime-rex listener --doctor`):
# 0 healthy, 1 wedged/wrong-build, 2 unreadable. gc's pack protocol reads 1 as
# an advisory warning and fails a run only on 2, so run.sh maps the provider's
# fault (1) onto gc's error (2). A wedged listener must therefore make `gc
# doctor` exit non-zero, not 0.
#
# This builds the real provider, sets up a genuinely wedged city (live
# same-build pid, stale document), an unreadable state base and a healthy one,
# and asserts the exit status both directly from run.sh and through `gc doctor
# --check`. The four-state classifier itself is covered by
# check-doctor-rex-listener.sh; this file covers the adapter and the entrypoint
# gc actually runs.
#
# Usage: sh pack/tests/check-doctor-rex-listener-exit.sh
# Needs go and gc; skips with exit 0 when either is absent (set GC_BIN for a
# gc other than the one on PATH, as conformance.sh does).
set -eu

repo=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd -P)
work=$(mktemp -d "${TMPDIR:-/tmp}/check-doctor-rex-listener-exit.XXXXXX")
listener_pids=""
cleanup() {
  for p in $listener_pids; do
    kill "$p" 2>/dev/null || true
  done
  rm -rf "$work"
}
trap cleanup EXIT HUP INT TERM

fail() {
  echo "check-doctor-rex-listener-exit: $1" >&2
  exit 1
}

command -v go >/dev/null 2>&1 || {
  echo "check-doctor-rex-listener-exit: skip: go is not on PATH"
  exit 0
}
gc=${GC_BIN:-gc}
command -v "$gc" >/dev/null 2>&1 || {
  echo "check-doctor-rex-listener-exit: skip: gc is not on PATH (set GC_BIN)"
  exit 0
}

# A run from inside a Rex session inherits a live server and state root; this
# test must classify its own fixtures. The freshness and idle bounds are
# cleared so the provider applies its defaults.
unset REX_SERVER REX_SESSION REX_BLOCK || true
unset GC_REX_STATE_DIR GC_REX_LISTENER_MAX_AGE GC_REX_LISTENER_STALE_AFTER GC_EXEC_STATE_DIR || true

# --- the real provider, a copied pack pointed at it -------------------------

build=$work/gc-runtime-rex
go -C "$repo/provider" build \
  -ldflags "-X main.buildVersion=2026.12.03 -X main.buildRevision=def5678c -X main.buildModified=false" \
  -o "$build" ./cmd/gc-runtime-rex || fail "go build failed"
build_id=2026.12.03+def5678

# A copy of the pack whose runtime command is this binary, so the pack resolves
# it without a Rex install or the version cache.
pack=$work/pack
cp -R "$repo/pack" "$pack"
awk -v cmd="$build" '
  /^\[runtimes.rex\][[:space:]]*$/ { in_rex = 1; print; next }
  /^\[/ { in_rex = 0 }
  in_rex && /^command[[:space:]]*=/ { print "command = \"" cmd "\""; next }
  { print }
' "$repo/pack/pack.toml" > "$pack/pack.toml"

# A scratch city that includes the pack: gc registers the check from
# <pack name>:<doctor dir> and runs the copy's run.sh.
city=$work/city
mkdir -p "$city"
printf '[workspace]\nname = "rex-listener-exit"\nincludes = ["%s"]\n' "$pack" > "$city/city.toml"

# --- fixtures ---------------------------------------------------------------

# healthy: a state base with no city, so every row is `stopped`/not applicable.
healthy=$work/state-healthy
mkdir -p "$healthy"

# unreadable: a regular file where the state base must be a directory.
printf 'not a directory\n' > "$work/state-file"

# wedged: a live listener of this build with a document far outside the
# freshness window and a fresh heartbeat. The state base holds one city dir.
wedged_base=$work/state-wedged
wedged=$wedged_base/wedged
mkdir -p "$wedged/listener"
printf '2\n' > "$wedged/format-version"
printf '{"schema":"rex.listener.state.v1","build_id":"%s","published_at":"2020-01-01T00:00:00Z","sessions":{},"blocks":{}}\n' \
  "$build_id" > "$wedged/listener/state.json"

# A live process whose command line names listener.lua, like the real script.
# A copied /bin/sleep is not portable (NixOS has no /bin/sleep, and coreutils
# picks its applet from argv[0]), so the script carries the name.
listener=$work/listener.lua
printf '#!/bin/sh\ntrap "exit 0" TERM INT\nwhile :; do sleep 1; done\n' > "$listener"
chmod +x "$listener"
"$listener" &
live_pid=$!
listener_pids="$listener_pids $live_pid"
sleep 0.3

printf 'pid=%s\nbuild_id=%s\nstart_ticks=%s\n' "$live_pid" "$build_id" 0 > "$wedged/listener/listener.pid"
printf '%s\n' "$build_id" > "$wedged/listener/heartbeat"
: > "$wedged/listener/listener.log"

# --- gc doctor --check, the entrypoint an operator runs ---------------------
# The check must be run, and only a healthy base may leave gc doctor at 0.
run_doctor() { # <state base> <out>
  rc=0
  GC_REX_STATE_DIR=$1 "$gc" doctor --check rex-gascity-runtime:rex-listener --city "$city" -v >"$2" 2>&1 || rc=$?
}

run_doctor "$healthy" "$work/doctor-healthy.out"
grep -Fq "rex-gascity-runtime:rex-listener" "$work/doctor-healthy.out" || { cat "$work/doctor-healthy.out" >&2; fail "gc doctor did not run the listener check"; }
[ "$rc" -eq 0 ] || { cat "$work/doctor-healthy.out" >&2; fail "gc doctor on a healthy base exited $rc, want 0"; }

run_doctor "$wedged_base" "$work/doctor-wedged.out"
grep -Fq "state=wedged" "$work/doctor-wedged.out" || { cat "$work/doctor-wedged.out" >&2; fail "gc doctor did not classify the city as wedged"; }
[ "$rc" -ne 0 ] || { cat "$work/doctor-wedged.out" >&2; fail "a wedged listener left gc doctor at exit 0: the provider's fault was downgraded to a warning"; }

run_doctor "$work/state-file" "$work/doctor-unreadable.out"
[ "$rc" -ne 0 ] || { cat "$work/doctor-unreadable.out" >&2; fail "an unreadable state base left gc doctor at exit 0"; }

# --- run.sh, the adapter, directly ------------------------------------------
# This is the mapping in isolation: provider 0 stays 0, provider 1 and 2 both
# become gc's error 2.
check=$pack/doctor/rex-listener/run.sh
run_check() { # <state base> <out>
  rc=0
  GC_REX_STATE_DIR=$1 sh "$check" >"$2" 2>&1 || rc=$?
}

run_check "$healthy" "$work/check-healthy.out"
[ "$rc" -eq 0 ] || { cat "$work/check-healthy.out" >&2; fail "run.sh on a healthy base exited $rc, want 0"; }

run_check "$wedged_base" "$work/check-wedged.out"
[ "$rc" -eq 2 ] || { cat "$work/check-wedged.out" >&2; fail "run.sh on a wedged city exited $rc, want 2 (the provider's fault mapped to gc's error)"; }
grep -Fq "state=wedged" "$work/check-wedged.out" || { cat "$work/check-wedged.out" >&2; fail "run.sh did not report the wedged row"; }

run_check "$work/state-file" "$work/check-unreadable.out"
[ "$rc" -eq 2 ] || { cat "$work/check-unreadable.out" >&2; fail "run.sh on an unreadable base exited $rc, want 2"; }

echo "check-doctor-rex-listener-exit: ok"
