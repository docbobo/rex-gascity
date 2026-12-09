#!/bin/sh
# Guard for the spawn wiring that does not need a live Rex: the shim's pack-root
# export (plan unit 7, D8) and the doctor row's resolution and argument
# passthrough (plan unit 6).
#
#   1. `pack/bin/gc-runtime-rex` exports GC_REX_PACK_DIR as its own pack root on
#      a cache hit, and that root names an existing listener/listener.lua, so the
#      provider can resolve the script without a second path rule.
#   2. `pack/doctor/rex-listener/run.sh` exits 2 with a remedy-naming message
#      when the provider is not installed in the cache.
#   3. The check path passes `--dry-run`, `--fix` passes `--fix`, and fix.sh
#      passes `--fix` too, so the one provider verb owns the rule.
#
# Usage: sh pack/tests/check-listener-spawn.sh
# Self-contained: builds a copy of the pack in a mktemp dir and never writes
# outside it. No Go toolchain, no Rex install.
set -eu

repo=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd -P)
work=$(mktemp -d "${TMPDIR:-/tmp}/check-listener-spawn.XXXXXX")
trap 'rm -rf "$work"' EXIT HUP INT TERM

fail() {
  echo "check-listener-spawn: $1" >&2
  exit 1
}

pack=$work/pack
cache=$work/cache
mkdir -p "$pack/bin" "$pack/doctor/rex-listener" "$pack/listener" "$cache"
cp "$repo/pack/pack.toml" "$pack/pack.toml"
cp "$repo/pack/bin/_lib.sh" "$pack/bin/_lib.sh"
cp "$repo/pack/bin/gc-runtime-rex" "$pack/bin/gc-runtime-rex"
cp "$repo/pack/doctor/rex-listener/provider.sh" "$pack/doctor/rex-listener/provider.sh"
cp "$repo/pack/doctor/rex-listener/run.sh" "$pack/doctor/rex-listener/run.sh"
cp "$repo/pack/doctor/rex-listener/fix.sh" "$pack/doctor/rex-listener/fix.sh"
chmod 755 "$pack/bin/gc-runtime-rex" "$pack/doctor/rex-listener/run.sh" "$pack/doctor/rex-listener/fix.sh"
# An existing script is what the provider has to be able to resolve.
: > "$pack/listener/listener.lua"

version=$(awk -F'"' '
  /^[[:space:]]*\[pack\][[:space:]]*$/ { in_pack = 1; next }
  /^[[:space:]]*\[/ { in_pack = 0 }
  in_pack && /^[[:space:]]*version[[:space:]]*=/ { print $2; exit }
' "$pack/pack.toml")
[ -n "$version" ] || fail "pack.toml declares no [pack] version"

bin_dir=$(. "$pack/bin/_lib.sh"; GC_RUNTIME_CACHE_DIR="$cache" gc_runtime_bin_dir "$version") \
  || fail "the cache path for this platform could not be computed"
cached=$bin_dir/gc-runtime-rex

# --- 1. the shim exports the pack root on a cache hit ----------------------

mkdir -p "$bin_dir"
cat > "$cached" <<'STUB'
#!/bin/sh
# Answers the one question this check asks: the pack root the shim exported,
# plus the two facts the provider needs from it.
printf 'pack=%s\n' "${GC_REX_PACK_DIR:-}"
if [ -n "${GC_REX_PACK_DIR:-}" ] && [ -f "$GC_REX_PACK_DIR/listener/listener.lua" ]; then
  printf 'script=yes\n'
else
  printf 'script=no\n'
fi
STUB
chmod 755 "$cached"

out=$(env -u GC_REX_PACK_DIR GC_RUNTIME_CACHE_DIR="$cache" \
  sh "$pack/bin/gc-runtime-rex" protocol) || fail "the shim failed on a cache hit"
want=$(. "$pack/bin/_lib.sh"; CDPATH='' cd -- "$pack" && pwd -P)
[ "$out" = "pack=$want
script=yes" ] || fail "the shim did not export its pack root with an existing listener script: [$out]"

# --- 2. the doctor row names the missing provider and exits 2 --------------

rm -rf "$cache"
err=$(env GC_RUNTIME_CACHE_DIR="$cache" sh "$pack/doctor/rex-listener/run.sh" 2>&1 >/dev/null) && \
  fail "the doctor row passed with no provider installed"
status=$?
[ "$status" -eq 2 ] || fail "a missing provider must exit 2, got $status"
printf '%s' "$err" | grep -qi 'not installed' \
  || fail "the exit-2 message does not say the provider is not installed: $err"
printf '%s' "$err" | grep -q -- '--fix' \
  || fail "the exit-2 message does not give the --fix remedy: $err"

# --- 3. --fix and --dry-run reach the one provider verb --------------------

mkdir -p "$bin_dir"
cat > "$cached" <<STUB
#!/bin/sh
printf '%s\n' "\$*" >> "$work/argv.log"
STUB
chmod 755 "$cached"
: > "$work/argv.log"

env GC_RUNTIME_CACHE_DIR="$cache" sh "$pack/doctor/rex-listener/run.sh" \
  || fail "the check path failed with a provider installed"
env GC_RUNTIME_CACHE_DIR="$cache" sh "$pack/doctor/rex-listener/run.sh" --fix \
  || fail "the --fix path failed with a provider installed"
env GC_RUNTIME_CACHE_DIR="$cache" sh "$pack/doctor/rex-listener/fix.sh" \
  || fail "fix.sh failed with a provider installed"

grep -qx 'listener --doctor --dry-run' "$work/argv.log" \
  || fail "the check path did not pass --dry-run: $(cat "$work/argv.log")"
[ "$(grep -cx 'listener --doctor --fix' "$work/argv.log")" -eq 2 ] \
  || fail "--fix was not passed by both run.sh and fix.sh: $(cat "$work/argv.log")"

echo "check-listener-spawn: ok"
