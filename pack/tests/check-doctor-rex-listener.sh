#!/bin/sh
# Fixture matrix for the listener doctor row: pack/doctor/rex-listener and the
# provider command it wraps (`gc-runtime-rex listener --doctor [--dry-run|--fix]`).
#
# The test builds the real provider with a stamped deterministic identity,
# points GC_REX_STATE_DIR at a scratch state base, and drives fixture cities
# through the four contract states plus the failure, fix and devel paths. No Rex
# server and no `rex` binary are needed; the only external tools are `go`, the
# shell, and the core file utilities.
#
# Usage: sh pack/tests/check-doctor-rex-listener.sh
# Needs go; skips with exit 0 when the toolchain is absent.
set -eu

repo=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd -P)
work=$(mktemp -d "${TMPDIR:-/tmp}/check-doctor-rex-listener.XXXXXX")
# Canonicalize: when TMPDIR names a symlink, os.Executable() reports the
# physical path, which differs from the symlink spelling mktemp printed.
work=$(CDPATH='' cd -- "$work" && pwd -P)
listener_pids=""
cleanup() {
  for p in $listener_pids; do
    kill "$p" 2>/dev/null || true
  done
  rm -rf "$work"
}
trap cleanup EXIT HUP INT TERM

fail() {
  echo "check-doctor-rex-listener: $1" >&2
  exit 1
}

command -v go >/dev/null 2>&1 || {
  echo "check-doctor-rex-listener: skip: go is not on PATH"
  exit 0
}

unset GC_REX_LISTENER_MAX_AGE GC_REX_LISTENER_STALE_AFTER || true

build=$work/gc-runtime-rex
go -C "$repo/provider" build \
  -ldflags "-X main.buildVersion=2026.12.03 -X main.buildRevision=def5678c -X main.buildModified=false" \
  -o "$build" ./cmd/gc-runtime-rex || fail "go build failed"

devel=$work/gc-runtime-rex-devel
go -C "$repo/provider" build -buildvcs=false -o "$devel" ./cmd/gc-runtime-rex || fail "devel go build failed"

# The devel fixture proves the identity-free path: it must carry no build
# identity. On a clean checkout a plain `go build` stamps vcs.revision and
# vcs.modified, so a devel build could read as a known build and never reach
# the not-applicable note (CodeRabbit on #391). Assert the stamp is absent.
if go version -m "$devel" | grep -q 'vcs\.revision'; then
  fail "devel build carries a VCS stamp; build it with -buildvcs=false"
fi

# The scripts themselves must stay runnable; the provider answers, the scripts
# only resolve it.
for script in run.sh fix.sh cleanup.sh; do
  [ -x "$repo/pack/doctor/rex-listener/$script" ] || fail "pack/doctor/rex-listener/$script is not executable"
done

build_id=2026.12.03+def5678
other_build_id=other+abcdefg

now() {
  date -u +%Y-%m-%dT%H:%M:%SZ
}

new_city() { # city dir
  mkdir -p "$1/listener"
  printf '2\n' >"$1/format-version"
}

# write_doc <city dir> <build id> <published_at>. listenerstate rejects unknown
# keys, so the envelope carries both keyed sections even when empty.
write_doc() {
  printf '{"schema":"rex.listener.state.v1","build_id":"%s","published_at":"%s","sessions":{},"blocks":{}}\n' \
    "$2" "$3" >"$1/listener/state.json"
}

write_pid() { # city dir pid build id start ticks
  printf 'pid=%s\nbuild_id=%s\nstart_ticks=%s\n' "$2" "$3" "$4" >"$1/listener/listener.pid"
}

ensure_listener_script() {
  if [ -x "$work/listener.lua" ]; then
    return 0
  fi
  # A live process whose command line names listener.lua, like the real Lua
  # script. A copied /bin/sleep is not portable (NixOS has no /bin/sleep, and
  # coreutils picks its applet from argv[0]), so the script carries the name.
  printf '#!/bin/sh\ntrap "exit 0" TERM INT\nwhile :; do sleep 1; done\n' >"$work/listener.lua"
  chmod +x "$work/listener.lua"
}

last_listener_pid=""
start_listener() {
  ensure_listener_script
  "$work/listener.lua" &
  last_listener_pid=$!
  listener_pids="$listener_pids $last_listener_pid"
  sleep 0.2
}

dead_pid() {
  sh -c 'exit 0' &
  p=$!
  wait "$p" 2>/dev/null || true
  printf '%s\n' "$p"
}

run() { # binary output expected-status args...
  binary=$1
  out=$2
  want=$3
  shift 3
  rc=0
  # Clear the executable-state override: stateBase() prefers GC_EXEC_STATE_DIR
  # over GC_REX_STATE_DIR, and --fix removes sidecars from the base it reads.
  GC_EXEC_STATE_DIR= GC_REX_STATE_DIR=$state_base "$binary" "$@" >"$out" 2>&1 || rc=$?
  if [ "$rc" -ne "$want" ]; then
    echo "check-doctor-rex-listener: expected exit $want, got $rc: $(basename "$binary") $*" >&2
    sed 's/^/  /' "$out" >&2
    fail "unexpected exit code"
  fi
}

# shell_quote renders one word as the provider's listenerCleanupHint does
# (`shellQuote` in provider/cmd/gc-runtime-rex/main.go): single quotes make
# every byte literal, and an embedded quote closes, escapes and reopens them.
shell_quote() { # word
  printf "'%s'" "$(printf '%s' "$1" | sed "s/'/'\\\\''/g")"
}

assert_contains() { # output literal description
  if ! grep -Fq -- "$2" "$1"; then
    echo "check-doctor-rex-listener: missing $3" >&2
    echo "  wanted: $2" >&2
    sed 's/^/  /' "$1" >&2
    fail "$3"
  fi
}

assert_absent() { # output literal description
  if grep -Fq -- "$2" "$1"; then
    echo "check-doctor-rex-listener: unexpected $3" >&2
    echo "  found: $2" >&2
    sed 's/^/  /' "$1" >&2
    fail "$3"
  fi
}

assert_count() { # output literal expected description
  n=$(grep -Fc -- "$2" "$1" || true)
  if [ "$n" -ne "$3" ]; then
    echo "check-doctor-rex-listener: expected $3 occurrence(s) of $2, got $n ($4)" >&2
    sed 's/^/  /' "$1" >&2
    fail "$4"
  fi
}

city_row() { # output city
  grep -F "city $2: " "$1" | head -n 1
}

row_age() { # output city 1|2
  city_row "$1" "$2" | tr ' ' '\n' | sed -n 's/^age=//p' | sed -n "$3p"
}

assert_fresh_age() { # age description
  case $1 in
  *ms) return 0 ;;
  *h* | *m*) fail "$2 age $1 is outside the freshness window" ;;
  esac
  secs=${1%s}
  awk -v s="$secs" 'BEGIN { exit !(s >= 0 && s <= 3) }' || fail "$2 age $1 exceeds 3s"
}

assert_old_age() { # age description
  case $1 in
  *h* | *m*) : ;;
  *) fail "$2 age $1 does not look stale" ;;
  esac
}

# --- running: live listener, fresh current document, fresh heartbeat ---------
state_base=$work/state-running
city=$state_base/running
new_city "$city"
start_listener
live_pid=$last_listener_pid
stamp=$(now)
write_doc "$city" "$build_id" "$stamp"
write_pid "$city" "$live_pid" "$build_id" 0
printf '%s\n' "$build_id" >"$city/listener/heartbeat"
: >"$city/listener/listener.log"

run "$build" "$work/running.out" 0 listener --doctor
assert_contains "$work/running.out" "city running: state=running" "running row"
assert_count "$work/running.out" "state=running" 1 "running state token"
assert_contains "$work/running.out" "build_id=$build_id" "running build id"
assert_contains "$work/running.out" "pid_path=$city/listener/listener.pid" "running pid record path"
assert_contains "$work/running.out" "verified=true" "running pid verified"
assert_contains "$work/running.out" "document=$city/listener/state.json" "running document path"
assert_contains "$work/running.out" "log=$city/listener/listener.log" "running log path"
doc_age=$(row_age "$work/running.out" running 1)
hb_age=$(row_age "$work/running.out" running 2)
[ -n "$doc_age" ] || fail "running document age is missing"
assert_fresh_age "$doc_age" "running document"
assert_fresh_age "$hb_age" "running heartbeat"

# --- stopped: empty city, dead pid with a stale document, heartbeat only -----
state_base=$work/state-stopped
empty_city=$state_base/empty
dead_city=$state_base/dead
hb_city=$state_base/heartbeat-only
new_city "$empty_city"
new_city "$dead_city"
write_doc "$dead_city" "$build_id" 2020-01-01T00:00:00Z
reaped_pid=$(dead_pid)
write_pid "$dead_city" "$reaped_pid" "$build_id" 1
new_city "$hb_city"
printf '%s\n' "$build_id" >"$hb_city/listener/heartbeat"

run "$build" "$work/stopped.out" 0 listener --doctor
assert_contains "$work/stopped.out" "city empty: state=stopped" "empty city row"
assert_contains "$work/stopped.out" "listener not needed yet" "empty city note"
assert_contains "$work/stopped.out" "city dead: state=stopped" "dead-pid city row"
assert_contains "$work/stopped.out" "not a live listener of this build" "dead-pid note"
assert_contains "$work/stopped.out" "pid_path=$dead_city/listener/listener.pid" "dead-pid record path"
assert_contains "$work/stopped.out" "verified=false" "dead-pid unverified"
assert_contains "$work/stopped.out" "document=$dead_city/listener/state.json" "dead-pid document path"
assert_contains "$work/stopped.out" "log=$dead_city/listener/listener.log" "dead-pid log path"
assert_contains "$work/stopped.out" "city heartbeat-only: state=stopped" "heartbeat-only row"
assert_contains "$work/stopped.out" "heartbeat exists but no listener pid is recorded" "heartbeat-only note"
assert_contains "$work/stopped.out" "document=$hb_city/listener/state.json" "heartbeat-only document path"

# --- wedged: stale document and stale heartbeat with a live same-build pid ---
state_base=$work/state-wedged
stale_city=$state_base/stale-document
hb_stale_city=$state_base/stale-heartbeat
new_city "$stale_city"
new_city "$hb_stale_city"
start_listener
live_pid=$last_listener_pid
stamp=$(now)
write_doc "$stale_city" "$build_id" 2020-01-01T00:00:00Z
write_pid "$stale_city" "$live_pid" "$build_id" 0
printf '%s\n' "$build_id" >"$stale_city/listener/heartbeat"
: >"$stale_city/listener/listener.log"
write_doc "$hb_stale_city" "$build_id" "$stamp"
write_pid "$hb_stale_city" "$live_pid" "$build_id" 0
printf '%s\n' "$build_id" >"$hb_stale_city/listener/heartbeat"
touch -t 202001010000 "$hb_stale_city/listener/heartbeat"
: >"$hb_stale_city/listener/listener.log"

run "$build" "$work/wedged.out" 1 listener --doctor
assert_contains "$work/wedged.out" "city stale-document: state=wedged" "stale-document row"
assert_contains "$work/wedged.out" "max_age=3s" "stale-document max_age evidence"
assert_contains "$work/wedged.out" "stale_after=10m0s" "stale-document stale_after evidence"
assert_contains "$work/wedged.out" "older than max_age" "stale-document fault"
assert_contains "$work/wedged.out" "log=$stale_city/listener/listener.log" "stale-document log path"
assert_contains "$work/wedged.out" "city stale-heartbeat: state=wedged" "stale-heartbeat row"
assert_contains "$work/wedged.out" "older than stale_after" "stale-heartbeat fault"
assert_contains "$work/wedged.out" "log=$hb_stale_city/listener/listener.log" "stale-heartbeat log path"
assert_fresh_age "$(row_age "$work/wedged.out" stale-heartbeat 1)" "stale-heartbeat document"
assert_old_age "$(row_age "$work/wedged.out" stale-heartbeat 2)" "stale-heartbeat heartbeat"
assert_old_age "$(row_age "$work/wedged.out" stale-document 1)" "stale-document document"
assert_fresh_age "$(row_age "$work/wedged.out" stale-document 2)" "stale-document heartbeat"

# --- wrong-build: live pid with another build, fresh document with one ------
state_base=$work/state-wrong-build
wrong_pid_city=$state_base/wrong-pid
wrong_doc_city=$state_base/wrong-document
new_city "$wrong_pid_city"
new_city "$wrong_doc_city"
start_listener
live_pid=$last_listener_pid
stamp=$(now)
write_doc "$wrong_pid_city" "$build_id" "$stamp"
write_pid "$wrong_pid_city" "$live_pid" "$other_build_id" 0
printf '%s\n' "$build_id" >"$wrong_pid_city/listener/heartbeat"
: >"$wrong_pid_city/listener/listener.log"
write_doc "$wrong_doc_city" "$other_build_id" "$stamp"
: >"$wrong_doc_city/listener/listener.log"

run "$build" "$work/wrong-build.out" 1 listener --doctor
assert_contains "$work/wrong-build.out" "city wrong-pid: state=wrong-build" "wrong-pid row"
assert_contains "$work/wrong-build.out" "build_id=$build_id" "wrong-pid current build"
assert_contains "$work/wrong-build.out" "observed=$other_build_id" "wrong-pid observed build"
assert_contains "$work/wrong-build.out" "document=$wrong_pid_city/listener/state.json" "wrong-pid document path"
assert_contains "$work/wrong-build.out" "log=$wrong_pid_city/listener/listener.log" "wrong-pid log path"
assert_contains "$work/wrong-build.out" "city wrong-document: state=wrong-build" "wrong-document row"
assert_contains "$work/wrong-build.out" "observed=$other_build_id" "wrong-document observed build"
assert_contains "$work/wrong-build.out" "document=$wrong_doc_city/listener/state.json" "wrong-document path"
assert_contains "$work/wrong-build.out" "log=$wrong_doc_city/listener/listener.log" "wrong-document log path"

# --- missing/unreadable document with a live same-build pid: wedged, not 2 ---
state_base=$work/state-document-error
missing_city=$state_base/missing-document
unreadable_city=$state_base/unreadable-document
new_city "$missing_city"
new_city "$unreadable_city"
start_listener
live_pid=$last_listener_pid
write_pid "$missing_city" "$live_pid" "$build_id" 0
printf '%s\n' "$build_id" >"$missing_city/listener/heartbeat"
mkdir "$unreadable_city/listener/state.json"
write_pid "$unreadable_city" "$live_pid" "$build_id" 0
printf '%s\n' "$build_id" >"$unreadable_city/listener/heartbeat"

run "$build" "$work/document-error.out" 1 listener --doctor
assert_contains "$work/document-error.out" "city missing-document: state=wedged" "missing-document row"
assert_contains "$work/document-error.out" "no state document has been published" "missing-document fault"
assert_contains "$work/document-error.out" "city unreadable-document: state=wedged" "unreadable-document row"
assert_contains "$work/document-error.out" "the document is unreadable" "unreadable-document fault"
assert_absent "$work/document-error.out" "state=unreadable" "document error leaked as a state"

# --- unreadable state base: exit 2, then the other fixtures still report -----
printf 'not a directory\n' >"$work/state-file"
state_base=$work/state-file
run "$build" "$work/base-error.out" 2 listener --doctor
assert_contains "$work/base-error.out" "$work/state-file" "failing state base path"
assert_contains "$work/base-error.out" "not a directory" "failing state base reason"

state_base=$work/state-running
# Refresh the running fixture: the intervening cases above may have taken longer
# than the three-second freshness bound, which would make the doctor report the
# live city as wedged instead of running.
stamp=$(now)
write_doc "$city" "$build_id" "$stamp"
printf '%s\n' "$build_id" >"$city/listener/heartbeat"
run "$build" "$work/after-base-error.out" 0 listener --doctor
assert_contains "$work/after-base-error.out" "city running:" "fixtures after the unreadable base"

# --- dry run, fix, second fix: bounded sidecar removal only ------------------
state_base=$work/state-fix
debris_city=$state_base/debris
fresh_city=$state_base/fresh-document
fresh_live_city=$state_base/fresh-live
new_city "$debris_city"
new_city "$fresh_city"
new_city "$fresh_live_city"
write_doc "$debris_city" "$build_id" 2020-01-01T00:00:00Z
reaped_pid=$(dead_pid)
write_pid "$debris_city" "$reaped_pid" "$build_id" 1
printf '%s\n' "$build_id" >"$debris_city/listener/heartbeat"
: >"$debris_city/listener/listener.log"
write_doc "$fresh_city" "$build_id" "$(now)"
printf '%s\n' "$build_id" >"$fresh_city/listener/heartbeat"
: >"$fresh_city/listener/listener.log"
start_listener
fresh_live_pid=$last_listener_pid
write_doc "$fresh_live_city" "$build_id" "$(now)"
write_pid "$fresh_live_city" "$fresh_live_pid" "$build_id" 0
printf '%s\n' "$build_id" >"$fresh_live_city/listener/heartbeat"
: >"$fresh_live_city/listener/listener.log"

refresh_fix_fixtures() {
  stamp=$(now)
  write_doc "$fresh_city" "$build_id" "$stamp"
  printf '%s\n' "$build_id" >"$fresh_city/listener/heartbeat"
  write_doc "$fresh_live_city" "$build_id" "$stamp"
  printf '%s\n' "$build_id" >"$fresh_live_city/listener/heartbeat"
}

refresh_fix_fixtures
run "$build" "$work/dry-run.out" 0 listener --doctor --dry-run
assert_contains "$work/dry-run.out" "city debris: state=stopped" "dry-run debris row"
assert_contains "$work/dry-run.out" "would_clear=listener.pid,heartbeat,listener.log" "dry-run cleared set"
assert_contains "$work/dry-run.out" "have stale sidecars a fix would remove" "dry-run verdict"
for name in listener.pid heartbeat listener.log; do
  [ -e "$debris_city/listener/$name" ] || fail "dry run removed $name"
done
[ -f "$fresh_city/listener/state.json" ] || fail "dry run removed the fresh document"
[ -e "$fresh_live_city/listener/listener.pid" ] || fail "dry run removed the live pid"

refresh_fix_fixtures
run "$build" "$work/fix.out" 0 listener --doctor --fix
assert_contains "$work/fix.out" "cleared=listener.pid,heartbeat,listener.log" "fix cleared set"
assert_contains "$work/fix.out" "were cleared of stale sidecars" "fix verdict"
for name in listener.pid heartbeat listener.log; do
  [ ! -e "$debris_city/listener/$name" ] || fail "--fix left debris $name"
done
[ -f "$debris_city/listener/state.json" ] || fail "--fix removed the debris state.json"
[ -f "$fresh_city/listener/state.json" ] || fail "--fix removed the fresh state.json"
[ -e "$fresh_city/listener/heartbeat" ] || fail "--fix removed the fresh heartbeat"
[ -e "$fresh_live_city/listener/listener.pid" ] || fail "--fix removed the live pid"

refresh_fix_fixtures
run "$build" "$work/second-fix.out" 0 listener --doctor --fix
assert_absent "$work/second-fix.out" "cleared=" "second fix removed something"
assert_absent "$work/second-fix.out" "would_clear=" "second fix would remove something"
assert_contains "$work/second-fix.out" "every city listener is consistent" "second fix verdict"
[ -f "$debris_city/listener/state.json" ] || fail "second fix removed the debris state.json"

# --- empty state base --------------------------------------------------------
state_base=$work/state-empty
mkdir -p "$state_base"
run "$build" "$work/empty.out" 0 listener --doctor
assert_contains "$work/empty.out" "no city state to inspect for a listener" "empty state base message"

# --- devel build: stopped with the not-applicable note, never wrong-build ----
state_base=$work/state-devel
devel_live_city=$state_base/devel-live
devel_doc_city=$state_base/devel-document
new_city "$devel_live_city"
new_city "$devel_doc_city"
start_listener
live_pid=$last_listener_pid
stamp=$(now)
write_doc "$devel_live_city" "$other_build_id" "$stamp"
write_pid "$devel_live_city" "$live_pid" "$other_build_id" 0
printf '%s\n' "$other_build_id" >"$devel_live_city/listener/heartbeat"
write_doc "$devel_doc_city" "$other_build_id" "$stamp"

run "$devel" "$work/devel.out" 0 listener --doctor
assert_count "$work/devel.out" "state=stopped" 2 "devel stopped states"
assert_count "$work/devel.out" "provider has no build identity; the listener is not applicable" 3 "devel verdict and notes"
assert_absent "$work/devel.out" "state=wrong-build" "devel wrong-build state"

# --- the documented cleanup entrypoint: cleanup.sh, not gc doctor --fix ------
# gc dispatches a pack's fix.sh only after the check returns non-OK (gascity
# internal/doctor/doctor.go:121), and a stopped city -- the only city a cleanup
# targets -- is OK and exits 0, so `gc doctor --fix` never reaches the removal.
# pack/doctor/rex-listener/cleanup.sh runs the same bounded removal directly.
# It must clean a stopped city that has removable debris and leave a healthy
# city alone, and the dry-run hint must name it.
cache=$work/cleanup-cache
export GC_RUNTIME_CACHE_DIR=$cache
bin_dir=$(
  . "$repo/pack/bin/_lib.sh"
  gc_runtime_bin_dir 2026.12.03
) || fail "cannot resolve the cleanup cache bin dir"
[ -n "$bin_dir" ] || fail "cleanup cache bin dir is empty"
mkdir -p "$bin_dir"
cp "$build" "$bin_dir/gc-runtime-rex"
chmod +x "$bin_dir/gc-runtime-rex"

cleanup_base=$work/state-cleanup
cleanup_debris=$cleanup_base/stopped-debris
cleanup_healthy=$cleanup_base/healthy
new_city "$cleanup_debris"
new_city "$cleanup_healthy"
printf '%s\n' "$build_id" >"$cleanup_debris/listener/heartbeat"
: >"$cleanup_debris/listener/listener.log"

GC_REX_STATE_DIR=$cleanup_base sh "$repo/pack/doctor/rex-listener/cleanup.sh" >"$work/cleanup.out" 2>&1 || {
  sed 's/^/  /' "$work/cleanup.out" >&2
  fail "cleanup.sh failed on a stopped city with debris"
}
assert_contains "$work/cleanup.out" "cleared=heartbeat,listener.log" "cleanup cleared the debris sidecars"
assert_contains "$work/cleanup.out" "were cleared of stale sidecars" "cleanup verdict"
assert_contains "$work/cleanup.out" "city healthy: state=stopped" "cleanup healthy-city row"
[ ! -e "$cleanup_debris/listener/heartbeat" ] || fail "cleanup left the heartbeat"
[ ! -e "$cleanup_debris/listener/listener.log" ] || fail "cleanup left the listener log"
[ ! -f "$cleanup_healthy/listener/state.json" ] || fail "cleanup wrote a state document"

# The dry-run hint names the pack entrypoint; without a pack root it falls back
# to the running provider, by path so a shell without its directory on PATH can
# still run it. Neither is the gated `gc doctor --fix`.
unset GC_REX_PACK_DIR GC_PACK_DIR || true
GC_REX_STATE_DIR=$cleanup_base "$build" listener --doctor --dry-run >"$work/hint-fallback.out" 2>&1 || fail "fallback hint invocation failed"
assert_contains "$work/hint-fallback.out" "$(shell_quote "$build")" "dry-run fallback hint names the running provider"
assert_contains "$work/hint-fallback.out" "listener --doctor --fix" "dry-run fallback hint names the fix form"
assert_absent "$work/hint-fallback.out" 'run `gc-runtime-rex listener' "dry-run fallback hint names a bare provider name"

GC_REX_PACK_DIR=$repo/pack GC_REX_STATE_DIR=$cleanup_base \
  "$build" listener --doctor --dry-run >"$work/hint-pack.out" 2>&1 || fail "pack hint invocation failed"
assert_contains "$work/hint-pack.out" "$(shell_quote "$repo/pack/doctor/rex-listener/cleanup.sh")" "dry-run hint names the cleanup entrypoint"
assert_absent "$work/hint-pack.out" 'run `gc doctor --fix`' "dry-run hint still points at the gated command"

echo "check-doctor-rex-listener: ok"
