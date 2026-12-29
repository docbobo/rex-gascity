#!/bin/sh
# Fixture matrix for the tab-rules doctor row: pack/doctor/rex-tab-rules and the
# provider command it wraps (`gc-runtime-rex tab-rules --doctor [--city <path>]`).
#
# The matrix builds the real provider and drives rex.toml fixtures through the
# provider command and run.sh: absent file clean, valid file clean, catch-all
# alone clean, bad file reporting the shared loader error and exiting 2, a rule
# without GC_RIG before the catch-all warning and exiting 1. It then swaps in a
# stub provider to pin the row's argv, exit-code passthrough, provider
# resolution failure and the read-only cold-cache path, and finally runs the row
# through `gc doctor --check` when gc is available to prove the loader accepts a
# row without fix.sh.
#
# Usage: sh pack/tests/check-doctor-rex-tab-rules.sh
# Needs go; skips with exit 0 when the toolchain is absent.
set -eu

repo=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd -P)
work=$(mktemp -d "${TMPDIR:-/tmp}/check-doctor-rex-tab-rules.XXXXXX")
trap 'rm -rf "$work"' EXIT HUP INT TERM

fail() {
  echo "check-doctor-rex-tab-rules: $1" >&2
  exit 1
}

command -v go >/dev/null 2>&1 || {
  echo "check-doctor-rex-tab-rules: skip: go is not on PATH"
  exit 0
}

row=$repo/pack/doctor/rex-tab-rules
[ -x "$row/run.sh" ] || fail "pack/doctor/rex-tab-rules/run.sh is not executable"
[ -r "$row/provider.sh" ] || fail "pack/doctor/rex-tab-rules/provider.sh is missing"
[ -r "$row/doctor.toml" ] || fail "pack/doctor/rex-tab-rules/doctor.toml is missing"

build=$work/gc-runtime-rex
go -C "$repo/provider" build -o "$build" ./cmd/gc-runtime-rex || fail "go build failed"

assert_contains() { # file literal description
  if ! grep -Fq -- "$2" "$1"; then
    echo "check-doctor-rex-tab-rules: missing $3" >&2
    echo "  wanted: $2" >&2
    sed 's/^/  /' "$1" >&2
    fail "$3"
  fi
}

assert_absent() { # file literal description
  if grep -Fq -- "$2" "$1"; then
    echo "check-doctor-rex-tab-rules: unexpected $3" >&2
    echo "  found: $2" >&2
    sed 's/^/  /' "$1" >&2
    fail "$3"
  fi
}

expect_status() { # want label command...
  want=$1 label=$2
  shift 2
  status=0
  "$@" >"$work/out" 2>"$work/err" || status=$?
  if [ "$status" -ne "$want" ]; then
    echo "FAIL: $label: exit $status, want $want" >&2
    echo "--- stdout" >&2
    cat "$work/out" >&2
    echo "--- stderr" >&2
    cat "$work/err" >&2
    fail "$label"
  fi
}

# --- rex.toml fixtures ------------------------------------------------------

absent=$work/absent
mkdir -p "$absent"

valid=$work/valid
mkdir -p "$valid"
cat >"$valid/rex.toml" <<'EOF'
[[tab_rule]]
match.env.GC_RIG = '.+'
tab = "[rig] {env.GC_RIG}"

[[tab_rule]]
tab = "[city] {city}"
EOF

catchall=$work/catchall
mkdir -p "$catchall"
cat >"$catchall/rex.toml" <<'EOF'
[[tab_rule]]
tab = "[city] HQ"
EOF

warn=$work/warn
mkdir -p "$warn"
cat >"$warn/rex.toml" <<'EOF'
[[tab_rule]]
match.name = 'crew-.*'
tab = "crew"

[[tab_rule]]
tab = "[city] {city}"
EOF

bad=$work/bad
mkdir -p "$bad"
cat >"$bad/rex.toml" <<'EOF'
[[tab_rule]]
match.env.GC_RIG = '('
tab = "[rig] {env.GC_RIG}"
EOF

after=$work/after
mkdir -p "$after"
cat >"$after/rex.toml" <<'EOF'
[[tab_rule]]
tab = "[city] HQ"

[[tab_rule]]
match.env.GC_RIG = '.+'
tab = "[rig] {env.GC_RIG}"
EOF

# --- the provider command's verdicts ---------------------------------------

run_provider() { # want label args...
  want=$1 label=$2
  shift 2
  expect_status "$want" "$label" env GC_EXEC_CITY_PATH= GC_CITY_PATH= "$build" "$@"
}

run_provider 0 "absent file clean" tab-rules --doctor --city "$absent"
assert_contains "$work/out" "rex-tab-rules:" "absent file finding prefix"
assert_contains "$work/out" "absent" "absent file clean verdict"

run_provider 0 "valid file clean" tab-rules --doctor --city "$valid"
assert_contains "$work/out" "rex-tab-rules:" "valid file finding prefix"
assert_absent "$work/out" "captures town starts" "valid file has no town-capture warning"

run_provider 0 "catch-all alone clean" tab-rules --doctor --city "$catchall"
assert_absent "$work/out" "captures town starts" "catch-all alone must not warn"

run_provider 1 "rule without GC_RIG warns" tab-rules --doctor --city "$warn"
assert_contains "$work/out" "rex-tab-rules:" "warning finding prefix"
assert_contains "$work/out" "tab_rule 1" "warning names the rule"
assert_contains "$work/out" "captures town starts" "warning names town starts"

run_provider 2 "bad regex exits 2" tab-rules --doctor --city "$bad"
assert_contains "$work/out" "rex-tab-rules: " "load error finding prefix"
assert_contains "$work/out" "error parsing regexp" "load error carries the shared loader text"

run_provider 2 "rule after catch-all exits 2" tab-rules --doctor --city "$after"
assert_contains "$work/out" "tab_rule 2: rule after catch-all" "load error names the rule after catch-all"

# --- run.sh resolves the provider and preserves the exit codes --------------

# A copy of the pack whose runtime command is the freshly built binary, so the
# row resolves it without a Rex install or the version cache.
realpack=$work/realpack
cp -R "$repo/pack" "$realpack"
awk -v cmd="$build" '
  /^\[runtimes.rex\][[:space:]]*$/ { in_rex = 1; print; next }
  /^\[/ { in_rex = 0 }
  in_rex && /^command[[:space:]]*=.*/ { print "command = \"" cmd "\""; next }
  { print }
' "$repo/pack/pack.toml" >"$realpack/pack.toml"
realcheck=$realpack/doctor/rex-tab-rules/run.sh

run_check() { # want label city dir
  want=$1 label=$2 dir=$3
  expect_status "$want" "$label" env GC_EXEC_CITY_PATH= GC_CITY_PATH="$dir" sh "$realcheck"
}

run_check 0 "row absent file clean" "$absent"
assert_contains "$work/out" "rex-tab-rules:" "row clean finding prefix"

run_check 1 "row warning stays 1" "$warn"
assert_contains "$work/out" "captures town starts" "row warning output"

run_check 2 "row load error stays 2" "$bad"
assert_contains "$work/out" "error parsing regexp" "row error output"

expect_status 1 "row --city passthrough" env GC_EXEC_CITY_PATH= GC_CITY_PATH= sh "$realcheck" --city "$warn"
assert_contains "$work/out" "captures town starts" "row --city warning output"

# --- the row's argv and exit-code passthrough with a stub provider ----------

tree=$work/pack
mkdir -p "$tree/bin" "$tree/doctor"
cp "$repo/pack/pack.toml" "$tree/pack.toml"
cp "$repo/pack/bin/_lib.sh" "$tree/bin/_lib.sh"
cp -R "$repo/pack/doctor/rex-tab-rules" "$tree/doctor/rex-tab-rules"
cp -R "$repo/pack/doctor/rex-binary" "$tree/doctor/rex-binary"

tools=$work/tools
mkdir -p "$tools"

cat >"$tools/provider" <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >> "${FAKE_DOCTOR_LOG:?}"
printf '%s\n' "${FAKE_DOCTOR_OUT:-}"
exit "${FAKE_DOCTOR_EXIT:-0}"
EOF
chmod +x "$tools/provider"
export FAKE_DOCTOR_LOG=$work/calls.log
: >"$FAKE_DOCTOR_LOG"

# An absolute command in [runtimes.rex] is used as given.
awk -v cmd="$tools/provider" '
  /^\[runtimes.rex\][[:space:]]*$/ { in_rex = 1; print; next }
  /^\[/ { in_rex = 0 }
  in_rex && /^command[[:space:]]*=/ { print "command = \"" cmd "\""; next }
  { print }
' "$repo/pack/pack.toml" >"$tree/pack.toml"

check=$tree/doctor/rex-tab-rules/run.sh
last_call() { tail -n 1 "$FAKE_DOCTOR_LOG"; }

: >"$FAKE_DOCTOR_LOG"
FAKE_DOCTOR_OUT="rex-tab-rules: rex.toml is valid; no town-capture rule" \
  expect_status 0 "stub clean" sh "$check"
[ "$(last_call)" = "tab-rules --doctor" ] || fail "row called the provider as: $(last_call)"
assert_contains "$work/out" "rex-tab-rules: rex.toml is valid" "stub clean output"

: >"$FAKE_DOCTOR_LOG"
FAKE_DOCTOR_EXIT=1 FAKE_DOCTOR_OUT="rex-tab-rules: tab_rule 1: no match.env.GC_RIG condition; this rule captures town starts (start still applies it)" \
  expect_status 1 "stub warning" sh "$check"
[ "$(last_call)" = "tab-rules --doctor" ] || fail "row called the provider as: $(last_call)"
assert_contains "$work/out" "captures town starts" "stub warning output"

: >"$FAKE_DOCTOR_LOG"
FAKE_DOCTOR_EXIT=2 FAKE_DOCTOR_OUT="rex-tab-rules: parse: bad toml" \
  expect_status 2 "stub error" sh "$check"
[ "$(last_call)" = "tab-rules --doctor" ] || fail "row called the provider as: $(last_call)"
assert_contains "$work/out" "rex-tab-rules: parse: bad toml" "stub error output"

# --- resolution failures and the read-only cold-cache path -----------------

export XDG_CACHE_HOME=$work/cache
unset GC_RUNTIME_CACHE_DIR || true
sed -i.bak 's|^command[[:space:]]*=.*|command = "bin/gc-runtime-rex"|' "$tree/pack.toml"
: >"$FAKE_DOCTOR_LOG"
expect_status 2 "cold cache check" sh "$check"
if grep -Fq "tab-rules --doctor" "$FAKE_DOCTOR_LOG"; then
  fail "the cold-cache check ran a provider that was not installed"
fi
assert_contains "$work/err" "run \`gc doctor --fix\` once to install it" "cold cache check hint"
if find "$work/cache" -type f -name gc-runtime-rex 2>/dev/null | grep -q .; then
  fail "the read-only check installed the provider into the cache"
fi

sed -i.bak 's|^command[[:space:]]*=.*|command = "no-such-tab-rules-provider"|' "$tree/pack.toml"
expect_status 2 "missing provider on PATH" sh "$check"
assert_contains "$work/err" "not on PATH" "missing provider cause"

nonexec=$work/not-executable
printf '#!/bin/sh\nexit 0\n' >"$nonexec"
chmod 644 "$nonexec"
awk -v cmd="$nonexec" '
  /^\[runtimes.rex\][[:space:]]*$/ { in_rex = 1; print; next }
  /^\[/ { in_rex = 0 }
  in_rex && /^command[[:space:]]*=.*/ { print "command = \"" cmd "\""; next }
  { print }
' "$repo/pack/pack.toml" >"$tree/pack.toml"
expect_status 2 "non-executable provider" sh "$check"
assert_contains "$work/err" "not executable" "non-executable provider cause"

# --- gc doctor --check entrypoint accepts the row without fix.sh -----------

gc_bin=${GC_BIN:-gc}
if command -v "$gc_bin" >/dev/null 2>&1; then
  gcpack=$work/gcpack
  cp -R "$repo/pack" "$gcpack"
  awk -v cmd="$build" '
    /^\[runtimes.rex\][[:space:]]*$/ { in_rex = 1; print; next }
    /^\[/ { in_rex = 0 }
    in_rex && /^command[[:space:]]*=.*/ { print "command = \"" cmd "\""; next }
    { print }
  ' "$repo/pack/pack.toml" >"$gcpack/pack.toml"

  city=$work/gccity
  mkdir -p "$city"
  printf '[workspace]\nname = "tab-rules-doctor"\nincludes = ["%s"]\n' "$gcpack" >"$city/city.toml"

  cp "$valid/rex.toml" "$city/rex.toml"
  rc=0
  GC_EXEC_CITY_PATH= "$gc_bin" doctor --check rex-gascity-runtime:rex-tab-rules --city "$city" -v >"$work/gc-clean.out" 2>&1 || rc=$?
  [ "$rc" -eq 0 ] || {
    cat "$work/gc-clean.out" >&2
    fail "gc doctor on a clean rex.toml exited $rc, want 0"
  }
  grep -Fq "rex-gascity-runtime:rex-tab-rules" "$work/gc-clean.out" || {
    cat "$work/gc-clean.out" >&2
    fail "gc doctor did not run the rex-tab-rules row"
  }

  cp "$bad/rex.toml" "$city/rex.toml"
  rc=0
  GC_EXEC_CITY_PATH= "$gc_bin" doctor --check rex-gascity-runtime:rex-tab-rules --city "$city" -v >"$work/gc-bad.out" 2>&1 || rc=$?
  [ "$rc" -ne 0 ] || {
    cat "$work/gc-bad.out" >&2
    fail "gc doctor on a bad rex.toml exited 0"
  }
  grep -Fq "error parsing regexp" "$work/gc-bad.out" || {
    cat "$work/gc-bad.out" >&2
    fail "gc doctor did not report the shared loader error"
  }
else
  echo "check-doctor-rex-tab-rules: skip gc doctor entrypoint: gc is not on PATH"
fi

echo "check-doctor-rex-tab-rules: ok"
