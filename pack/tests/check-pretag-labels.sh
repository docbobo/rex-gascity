#!/bin/sh
# The pack side of rex-gascity-runtime:rex-pretag-labels: run.sh and fix.sh
# resolve the provider and pass `doctor --check|--fix pretag-labels` through,
# exit code included. The conversion itself is Go and is covered by
# provider/cmd/gc-runtime-rex/doctor_check_test.go and doctor_fix_test.go,
# which drive this same binary against a fake Rex server and a fake state dir.
#
# Here the provider is a stub, so a wrong flag, a swallowed exit code or a
# shell that tried to own the behavior fails.
set -eu

repo=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd -P)
work=$(mktemp -d "${TMPDIR:-/tmp}/check-pretag-labels.XXXXXX")
trap 'rm -rf "$work"' EXIT HUP INT TERM

tree=$work/pack
mkdir -p "$tree/bin" "$tree/doctor"
cp "$repo/pack/pack.toml" "$tree/pack.toml"
cp "$repo/pack/bin/_lib.sh" "$tree/bin/_lib.sh"
cp -R "$repo/pack/doctor/rex-pretag-labels" "$tree/doctor/rex-pretag-labels"
cp -R "$repo/pack/doctor/rex-binary" "$tree/doctor/rex-binary"

tools=$work/tools
mkdir -p "$tools"

# A stub provider: records its argv and answers the doctor mode with
# FAKE_DOCTOR_EXIT and FAKE_DOCTOR_OUT, like the real row.
cat > "$tools/provider" <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >> "${FAKE_DOCTOR_LOG:?}"
printf '%s\n' "${FAKE_DOCTOR_OUT:-}"
exit "${FAKE_DOCTOR_EXIT:-0}"
EOF
chmod +x "$tools/provider"
export FAKE_DOCTOR_LOG=$work/calls.log
: > "$FAKE_DOCTOR_LOG"

# An absolute command in [runtimes.rex] is used as given.
awk -v cmd="$tools/provider" '
  /^\[runtimes.rex\][[:space:]]*$/ { in_rex = 1; print; next }
  /^\[/ { in_rex = 0 }
  in_rex && /^command[[:space:]]*=/ { print "command = \"" cmd "\""; next }
  { print }
' "$repo/pack/pack.toml" > "$tree/pack.toml"
pack_version=$(sed -n 's/^version[[:space:]]*=[[:space:]]*"\(.*\)"/\1/p' "$repo/pack/pack.toml")

check=$tree/doctor/rex-pretag-labels/run.sh
fix=$tree/doctor/rex-pretag-labels/fix.sh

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
last_call() { tail -n 1 "$FAKE_DOCTOR_LOG"; }

# --- row: the check passes --check and its verdict through -----------------
: > "$FAKE_DOCTOR_LOG"
FAKE_DOCTOR_OUT="no pre-tag labels or state directories remain" expect_exit 0 "check clean" sh "$check"
contains "check clean output" "$work/out" "no pre-tag labels or state directories remain"
[ "$(last_call)" = "doctor --check pretag-labels" ] || {
  echo "FAIL: check called the provider as: $(last_call)" >&2
  fail=1
}

# --- row: a warning stays a warning (never swallowed into 0) ---------------
: > "$FAKE_DOCTOR_LOG"
FAKE_DOCTOR_EXIT=1 FAKE_DOCTOR_OUT="pre-tag labels remain in the Rex session" \
  expect_exit 1 "check warning" sh "$check"
contains "check warning output" "$work/out" "pre-tag labels remain in the Rex session"

# --- row: the fix passes --fix and its verdict through ---------------------
: > "$FAKE_DOCTOR_LOG"
FAKE_DOCTOR_OUT="converted the pre-tag labels and state directories" expect_exit 0 "fix" sh "$fix"
[ "$(last_call)" = "doctor --fix pretag-labels" ] || {
  echo "FAIL: fix called the provider as: $(last_call)" >&2
  fail=1
}
contains "fix output" "$work/out" "converted the pre-tag labels and state directories"

# --- row: `gc doctor --check <row> --fix` takes the fix path --------------
: > "$FAKE_DOCTOR_LOG"
FAKE_DOCTOR_OUT="converted the pre-tag labels and state directories" expect_exit 0 "check --fix" sh "$check" --fix
[ "$(last_call)" = "doctor --fix pretag-labels" ] || {
  echo "FAIL: check --fix called the provider as: $(last_call)" >&2
  fail=1
}

# --- row: an error stays an error -----------------------------------------
FAKE_DOCTOR_EXIT=2 expect_exit 2 "fix error" sh "$fix"

# --- row: a missing provider is exit 2, not a silent pass ------------------
mv "$tools/provider" "$tools/provider.hidden"
FAKE_DOCTOR_EXIT=0 expect_exit 2 "check without a provider" sh "$check"
contains "no provider" "$work/err" "not executable"
mv "$tools/provider.hidden" "$tools/provider"

# --- row: a pack-relative command resolves through the version cache, and a
# cold cache is warmed by the rex-binary fix (check mode never installs) ----
cat > "$tree/doctor/rex-binary/fix.sh" <<'EOF'
#!/bin/sh
mkdir -p "$STUB_CACHE_DIR"
cp "$STUB_PROVIDER" "$STUB_CACHE_DIR/gc-runtime-rex"
chmod +x "$STUB_CACHE_DIR/gc-runtime-rex"
EOF
export STUB_PROVIDER=$tools/provider
export XDG_CACHE_HOME=$work/cache
os=$(uname -s | tr '[:upper:]' '[:lower:]')
arch=$(uname -m)
case "$arch" in x86_64|amd64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; esac
export STUB_CACHE_DIR=$XDG_CACHE_HOME/rex-gascity/$pack_version/$os-$arch
unset GC_RUNTIME_CACHE_DIR || true
sed -i.bak "s|^command[[:space:]]*=.*|command = \"bin/gc-runtime-rex\"|" "$tree/pack.toml"

: > "$FAKE_DOCTOR_LOG"
FAKE_DOCTOR_OUT="the provider is not installed" expect_exit 2 "check with a cold cache" sh "$check"
contains "cold cache check" "$work/err" "run \`gc doctor --fix\` once to install it"
if [ -f "$STUB_CACHE_DIR/gc-runtime-rex" ]; then
  echo "FAIL: the check installed the provider" >&2
  fail=1
fi

: > "$FAKE_DOCTOR_LOG"
FAKE_DOCTOR_OUT="nothing pre-tag remained" expect_exit 0 "fix with a cold cache" sh "$fix"
[ -x "$STUB_CACHE_DIR/gc-runtime-rex" ] || { echo "FAIL: the fix did not warm the cache" >&2; fail=1; }
[ "$(last_call)" = "doctor --fix pretag-labels" ] || {
  echo "FAIL: warmed fix called the provider as: $(last_call)" >&2
  fail=1
}

if [ "$fail" -ne 0 ]; then
  exit 1
fi
echo "check-pretag-labels: ok"
