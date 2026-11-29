#!/bin/sh
# Every row of pack/doctor/rex-pretag-labels/run.sh and fix.sh.
#
# The scripts are driven with a fake provider binary: the check and the fix
# reach the migration only through the provider's `pretag-migrate` op, so a
# script that answers that op the way the real provider does exercises the
# whole shell contract — warning versus error, --dry-run versus real, and the
# refusal to report success while a record still needs a person.
#
# The provider's own conversion is covered by the Go test
# provider/internal/provider/pretagmigrate_test.go.
set -eu

repo=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd -P)
work=$(mktemp -d "${TMPDIR:-/tmp}/check-pretag-labels.XXXXXX")
trap 'rm -rf "$work"' EXIT HUP INT TERM

tree=$work/pack
mkdir -p "$tree/bin" "$tree/doctor"
cp "$repo/pack/pack.toml" "$tree/pack.toml"
cp -R "$repo/pack/doctor/rex-pretag-labels" "$tree/doctor/rex-pretag-labels"
cp "$repo/pack/doctor/rex-binary" -R "$tree/doctor/rex-binary"

tools=$work/tools
mkdir -p "$tools"

# A fake provider that answers `pretag-migrate`. Its state is a directory with
# a `legacy` file; converting moves that file to `canonical` and reports the
# four positions. FAKE_PRETAG_REX=unavailable reports Rex as unreachable and
# refuses to convert, exactly like the real op.
cat > "$tools/provider" <<'EOF'
#!/bin/sh
[ -n "${FAKE_PRETAG_LOG:-}" ] && echo "$*" >> "$FAKE_PRETAG_LOG"
[ "${1:-}" = pretag-migrate ] || { echo "fake provider: unsupported op ${1:-}" >&2; exit 1; }
dry=fix
[ "${2:-}" = --dry-run ] && dry=check
state=${FAKE_PRETAG_STATE:?FAKE_PRETAG_STATE unset}
rex=${FAKE_PRETAG_REX:-ok}
pending=false
arrays=''
if [ -f "$state/legacy" ]; then
  pending=true
  arrays=',"sessions":["session:x"],"windows":["window:acme"],"blocks":["block:1"],"records":["acme--worker"]'
fi
if [ "$dry" = fix ] && [ "$pending" = true ] && [ "$rex" = ok ]; then
  mv "$state/legacy" "$state/canonical"
  pending=false
fi
printf '{"mode":"%s","rex":"%s","pending":%s,"dirs":[],"manual":[]%s}\n' \
  "$dry" "$rex" "$pending" "$arrays"
EOF
chmod +x "$tools/provider"

# Point the doctor scripts at the fake provider, with an absolute command (the
# scripts use an absolute command as given, without the shim cache lookup).
awk -v cmd="$tools/provider" '
  /^\[runtimes.rex\][[:space:]]*$/ { in_rex = 1; print; next }
  /^\[/ { in_rex = 0 }
  in_rex && /^command[[:space:]]*=/ { print "command = \"" cmd "\""; next }
  { print }
' "$repo/pack/pack.toml" > "$tree/pack.toml"

fail=0
expect_exit() { # expect_exit <want> <label> <command...>
  want=$1 label=$2
  shift 2
  status=0
  "$@" >"$work/out" 2>"$work/err" || status=$?
  if [ "$status" -ne "$want" ]; then
    echo "FAIL: $label: exit $status, want $want" >&2
    echo "--- stdout" >&2; cat "$work/out" >&2
    echo "--- stderr" >&2; cat "$work/err" >&2
    fail=1
    return 1
  fi
  return 0
}

contains() { # contains <label> <file> <text>
  if ! grep -qF -- "$3" "$2"; then
    echo "FAIL: $1: missing in $2: $3" >&2
    echo "--- $2" >&2; cat "$2" >&2
    fail=1
  fi
}

absent() { # absent <label> <file> <text>
  if grep -qF -- "$3" "$2"; then
    echo "FAIL: $1: unexpectedly present in $2: $3" >&2
    echo "--- $2" >&2; cat "$2" >&2
    fail=1
  fi
}

state=$work/state
mkdir -p "$state"
export FAKE_PRETAG_STATE=$state
export FAKE_PRETAG_LOG=$work/provider.log
: >"$FAKE_PRETAG_LOG"
unset FAKE_PRETAG_REX || true

check=$tree/doctor/rex-pretag-labels/run.sh
fix=$tree/doctor/rex-pretag-labels/fix.sh

# --- row: nothing pre-tag stays quiet ---------------------------------------
expect_exit 0 "check with clean state" sh "$check"
contains "clean check" "$work/out" "no pre-tag labels or state directories remain"

# --- row: the check warns, and never renames -------------------------------
printf 'gc:acme\n' >"$state/legacy"
: >"$FAKE_PRETAG_LOG"
expect_exit 1 "check with pre-tag state" sh "$check"
contains "check message" "$work/out" "pre-tag labels remain in the Rex session"
contains "check remediation" "$work/out" "gc doctor --fix"
[ -f "$state/legacy" ] || { echo "FAIL: check removed the legacy state" >&2; fail=1; }
if ! grep -qx 'pretag-migrate --dry-run' "$FAKE_PRETAG_LOG"; then
  echo "FAIL: check did not ask for a dry run; provider calls:" >&2
  cat "$FAKE_PRETAG_LOG" >&2
  fail=1
fi

# --- row: the fix converts once, and reports what it converted --------------
expect_exit 0 "fix with pre-tag state" sh "$fix"
contains "fix summary" "$work/out" "converted pre-tag labels and state directories:"
contains "fix session id" "$work/out" "session:x"
[ -f "$state/canonical" ] || { echo "FAIL: fix did not convert the state" >&2; fail=1; }
[ ! -f "$state/legacy" ] || { echo "FAIL: fix left the legacy state behind" >&2; fail=1; }
absent "fix summary" "$work/out" "nothing pre-tag remained"

# --- row: a second fix has nothing to do -----------------------------------
expect_exit 0 "second fix" sh "$fix"
contains "second fix" "$work/out" "nothing pre-tag remained"

# --- row: the check clears after the fix -----------------------------------
expect_exit 0 "check after fix" sh "$check"
contains "check after fix" "$work/out" "no pre-tag labels or state directories remain"

# --- row: Rex unreachable is a warning, and the fix refuses to lie ----------
rm -f "$state/canonical"
printf 'gc:acme\n' >"$state/legacy"
export FAKE_PRETAG_REX=unavailable
expect_exit 1 "check with Rex down" sh "$check"
contains "Rex down check" "$work/out" "the Rex server is unreachable"
absent "Rex down check" "$work/out" "pre-tag labels remain in the Rex session"
expect_exit 1 "fix with Rex down" sh "$fix"
contains "Rex down fix" "$work/err" "the Rex server is unreachable"
[ -f "$state/legacy" ] || { echo "FAIL: fix converted without Rex" >&2; fail=1; }
[ ! -f "$state/canonical" ] || { echo "FAIL: fix reported a conversion without Rex" >&2; fail=1; }
unset FAKE_PRETAG_REX

# --- row: an uninstalled provider is an error, not a silent pass ------------
mv "$tools/provider" "$tools/provider.hidden"
expect_exit 2 "check without a provider" sh "$check"
contains "no provider" "$work/out" "not executable"
mv "$tools/provider.hidden" "$tools/provider"

if [ "$fail" -ne 0 ]; then
  exit 1
fi
echo "check-pretag-labels: ok"
