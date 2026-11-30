#!/bin/sh
# Every row of pack/doctor/rex-ui/run.sh, and what --fix can and cannot repair.
#
# The check is driven through a fake `rex`: `rex config check --json` is the one
# probe the check makes, and the fake answers it the way the real CLI does —
# loading the config in the ambient REX_CONFIG, reporting each action's
# `source`, and failing when the file does not load.
set -eu

repo=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd -P)
work=$(mktemp -d "${TMPDIR:-/tmp}/check-doctor-rex-ui.XXXXXX")
trap 'rm -rf "$work"' EXIT HUP INT TERM

version=$(
  awk -F'"' '
    /^[[:space:]]*\[pack\][[:space:]]*$/ { in_pack = 1; next }
    /^[[:space:]]*\[/ { in_pack = 0 }
    in_pack && /^[[:space:]]*version[[:space:]]*=/ { print $2; exit }
  ' "$repo/pack/pack.toml"
)
[ -n "$version" ] || { echo "check-doctor-rex-ui: cannot read [pack] version" >&2; exit 1; }

# A checkout: the pack with the extension beside it, exactly as fix.sh looks for it.
tree=$work/tree
mkdir -p "$tree/pack/doctor" "$tree/pack/bin"
cp "$repo/pack/pack.toml" "$tree/pack/pack.toml"
cp "$repo/pack/bin/_lib.sh" "$tree/pack/bin/_lib.sh"
cp -R "$repo/pack/doctor/rex-ui" "$tree/pack/doctor/rex-ui"
cp -R "$repo/ui" "$tree/ui"

# A pack with no checkout beside it, for the fetch path of fix.sh.
tree2=$work/tree2
mkdir -p "$tree2/pack/doctor" "$tree2/pack/bin"
cp "$repo/pack/pack.toml" "$tree2/pack/pack.toml"
cp "$repo/pack/bin/_lib.sh" "$tree2/pack/bin/_lib.sh"
cp -R "$repo/pack/doctor/rex-ui" "$tree2/pack/doctor/rex-ui"

tools=$work/tools
mkdir -p "$tools"

# The scripts under test get a PATH with the tools they need and no rex, so a
# developer's own install cannot answer for them. A distribution keeps those
# tools in /usr/bin; a Nix profile keeps them somewhere else, so mirror the
# running PATH into one directory, skipping rex. The fake-rex directory is put
# first, so it still wins for rex and for the commands it fakes.
tool_bin=$work/toolbin
mkdir -p "$tool_bin"
_old_ifs=$IFS
IFS=:
for _dir in $PATH; do
  [ -d "$_dir" ] || continue
  for _exe in "$_dir"/*; do
    [ -f "$_exe" ] && [ -x "$_exe" ] || continue
    _name=${_exe##*/}
    case $_name in rex|rex-*) continue ;; esac
    [ -e "$tool_bin/$_name" ] && continue
    ln -s "$_exe" "$tool_bin/$_name" 2>/dev/null || true
  done
done
IFS=$_old_ifs
tool_path=$tool_bin:/usr/bin:/bin:/usr/sbin:/sbin

# Fake rex: answers `config check` (the check's one probe) and the two calls
# the installer's reload tail makes: `actions [--json]` and `config reload`.
# A state file flips the action list from stale to loaded; REX_FAKE_NO_SERVER
# makes `actions` fail, as with no server; REX_FAKE_RELOAD_FAIL makes the
# reload fail.
cat > "$tools/rex" <<'EOF'
#!/bin/sh
[ -n "${REX_CALL_LOG:-}" ] && echo "$*" >> "$REX_CALL_LOG"
sub=$1; shift
if [ "$sub" = actions ]; then
  [ -z "${REX_FAKE_NO_SERVER:-}" ] || { echo "rex: no server" >&2; exit 2; }
  name=core_ping
  if [ -n "${REX_FAKE_ACTIONS_STATE:-}" ] && [ -f "$REX_FAKE_ACTIONS_STATE" ]; then
    name=gascity_control_center
  fi
  if [ "${1:-}" = --json ]; then
    printf '{"actions":[{"name":"%s"}]}\n' "$name"
  else
    printf '%s\n' "$name"
  fi
  exit 0
fi
[ "$sub" = config ] || exit 2
if [ "${1:-}" = reload ]; then
  [ -z "${REX_FAKE_RELOAD_FAIL:-}" ] || { echo "rex: reload failed" >&2; exit 1; }
  [ -z "${REX_FAKE_ACTIONS_STATE:-}" ] || printf '%s\n' loaded > "$REX_FAKE_ACTIONS_STATE"
  exit 0
fi
[ "${1:-}" = check ] || exit 2
shift
json=0
cfg=
for arg in "$@"; do
  case "$arg" in
    --json) json=1 ;;
    -*) ;;
    *) cfg=$arg ;;
  esac
done
[ -n "$cfg" ] || cfg=${REX_CONFIG:-}
[ -n "$cfg" ] || { echo "rex: no config file to check" >&2; exit 1; }
[ -e "$cfg" ] || { echo "rex: $cfg does not exist" >&2; exit 1; }
if grep -qF -- 'FAKE-REX-BROKEN' "$cfg"; then
  echo "rex: $cfg:1: unexpected symbol near '!'" >&2
  exit 1
fi
root=
if grep -qF -- '>>> rex-gascity-ui' "$cfg"; then
  stub=${REX_GASCITY_UI:-$(dirname -- "$cfg")/gascity-ui.lua}
  root=$(sed -n 's/.*local root = os.getenv("REX_GASCITY_ROOT") or "\(.*\)".*/\1/p' "$stub" | head -n 1)
  [ -n "$root" ] || root=${REX_GASCITY_ROOT:-}
fi
if [ -n "$root" ]; then
  # The action's source says which file registered it. A current tree reports
  # the plugin under rex/lua; a tree carrying `.fake-load-failed` reports the
  # shim's fallback from init.lua; a tree written by the multi-file extension
  # reports lua/gascity/*.lua. REX_FAKE_SOURCE overrides all three, for a row of
  # the shared live-source fixture.
  src=$root/rex/lua/gascity.lua:296
  if [ -n "${REX_FAKE_SOURCE:-}" ]; then
    src=$REX_FAKE_SOURCE
  elif [ -e "$root/.fake-load-failed" ]; then
    src=$root/init.lua:296
  elif [ -e "$root/lua/gascity/actions.lua" ]; then
    src=$root/lua/gascity/actions.lua:296
  fi
  if [ "$json" = 1 ]; then
    printf '{"actions":[{"name":"gascity_control_center","kind":"lua","source":"%s"}]}\n' "$src"
  else
    printf '%s  gascity_control_center\n' "$src"
  fi
else
  if [ "$json" = 1 ]; then
    printf '{"actions":[{"name":"core_ping","kind":"lua","source":"%s:12"}]}\n' "$cfg"
  else
    printf '%s:12  core_ping\n' "$cfg"
  fi
fi
EOF
chmod +x "$tools/rex"

# Fake curl: serves the fixture release. fix.sh fetches checksums.txt first.
cat > "$tools/curl" <<'EOF'
#!/bin/sh
dest=
url=
while [ "$#" -gt 0 ]; do
  case "$1" in
    -o) shift; dest=$1 ;;
    -*) ;;
    *) url=$1 ;;
  esac
  shift
done
[ -n "$dest" ] && [ -n "$url" ] || exit 2
[ -z "${FAKE_CURL_FAIL:-}" ] || { echo "curl: (22) The requested URL returned error: 404" >&2; exit 22; }
src=${FAKE_RELEASES:-}/$(printf '%s' "$url" | sed -n 's#.*/releases/download/##p')
[ -f "$src" ] || { echo "curl: (22) HTTP 404 for $url" >&2; exit 22; }
cp "$src" "$dest"
EOF
chmod +x "$tools/curl"

# Fake gh: serves the same fixture release, so a curl failure can fall back to
# the authenticated download the private-release docs describe.
cat > "$tools/gh" <<'EOF'
#!/bin/sh
[ "${1:-}" = release ] && [ "${2:-}" = download ] || exit 2
tag=$3
shift 3
dir=
pats=
while [ "$#" -gt 0 ]; do
  case "$1" in
    -R) shift 2 ;;
    -p) pats="$pats $2"; shift 2 ;;
    --dir) dir=$2; shift 2 ;;
    --clobber) shift ;;
    *) shift ;;
  esac
done
[ -n "$dir" ] || exit 2
printf '%s\n' "$*" >> "$(dirname "${FAKE_RELEASES:?}")/gh-calls"
src=${FAKE_RELEASES:?}/$tag
for p in $pats; do
  [ -f "$src/$p" ] || { echo "gh: no asset $p in $tag" >&2; exit 1; }
  cp "$src/$p" "$dir/$p" || exit 1
done
EOF
chmod +x "$tools/gh"

# The release that fix.sh fetches: the extension tree, the way release.yml
# publishes it, beside one checksums.txt.
releases=$work/releases/v$version
mkdir -p "$releases"
tar -czf "$releases/gascity-ui.tar.gz" -C "$repo" ui
if command -v sha256sum >/dev/null 2>&1; then
  sum=$(sha256sum "$releases/gascity-ui.tar.gz" | cut -d' ' -f1)
else
  sum=$(shasum -a 256 "$releases/gascity-ui.tar.gz" | cut -d' ' -f1)
fi
printf '%s  gascity-ui.tar.gz\n' "$sum" > "$releases/checksums.txt"

case_no=0
home=
cfg=
stub=
installed=
check_out=

new_case() {
  case_no=$((case_no + 1))
  home=$work/case-$case_no-home
  mkdir -p "$home/.config/rex"
  cfg=$home/.config/rex/init.lua
  stub=$home/.config/rex/gascity-ui.lua
  installed=$home/.cache/rex-gascity/$version/ui
  mkdir -p "$home/.cache/rex-gascity/$version"
  [ -e "$installed" ] || mkdir -p "$installed"
  printf '%s\n' "$version" > "$installed/version"
  rm -f "$home/rex-calls"
  rm -f "$work/rex-actions-state"
}

# A stub and a reference block written the way ui/install.sh writes them.
write_reference() { # write_reference <root>
  {
    printf '%s\n' '-- >>> rex-gascity-ui (managed; do not edit this block)'
    printf '%s\n' 'dofile((os.getenv("REX_GASCITY_UI") or (os.getenv("XDG_CONFIG_HOME") or ((os.getenv("HOME") or "") .. "/.config")) .. "/rex/gascity-ui.lua"))'
    printf '%s\n' '-- <<< rex-gascity-ui'
  } >> "$cfg"
  {
    printf '%s\n' '-- >>> rex-gascity-ui (managed; do not edit this file)'
    printf 'local root = os.getenv("REX_GASCITY_ROOT") or "%s"\n' "$1"
    printf '%s\n' 'package.path = root .. "/lua/?.lua;" .. root .. "/lua/?/init.lua;" .. package.path'
    printf '%s\n' 'require("gascity").setup()'
    printf '%s\n' '-- <<< rex-gascity-ui'
  } > "$stub"
}

# The runs use `env -i`: this machine exports XDG_CACHE_HOME and
# XDG_CONFIG_HOME, and both outrank HOME in the pack's cache helper, so
# without a clean environment every case would read the developer's own cache.
run_check() { # run_check [pack-tree]
  check_status=0
  check_out=
  set +e
  check_out=$(env -i HOME="$home" PATH="$tools:$tool_path" TMPDIR="$work" \
    XDG_CACHE_HOME="$home/.cache" XDG_CONFIG_HOME="$home/.config" \
    REX_CONFIG="$cfg" REX_GASCITY_UI="$stub" REX_CALL_LOG="$home/rex-calls" \
    ${REX_FAKE_SOURCE:+REX_FAKE_SOURCE="$REX_FAKE_SOURCE"} \
    sh "${1:-$tree}/pack/doctor/rex-ui/run.sh" 2>&1)
  check_status=$?
  set -e
}

run_fix() { # run_fix [pack-tree] [extra argument]
  fix_status=0
  fix_out=
  set +e
  fix_out=$(env -i HOME="$home" PATH="$tools:$tool_path" TMPDIR="$work" \
    XDG_CACHE_HOME="$home/.cache" XDG_CONFIG_HOME="$home/.config" \
    REX_CONFIG="$cfg" REX_GASCITY_UI="$stub" REX_CALL_LOG="$home/rex-calls" \
    FAKE_RELEASES="$work/releases" GC_RUNTIME_CACHE_DIR="$home/.cache/rex-gascity" \
    ${FAKE_CURL_FAIL:+FAKE_CURL_FAIL="$FAKE_CURL_FAIL"} \
    ${REX_FAKE_NO_SERVER:+REX_FAKE_NO_SERVER="$REX_FAKE_NO_SERVER"} \
    ${REX_FAKE_RELOAD_FAIL:+REX_FAKE_RELOAD_FAIL="$REX_FAKE_RELOAD_FAIL"} \
    REX_FAKE_ACTIONS_STATE="$work/rex-actions-state" \
    sh "${1:-$tree}/pack/doctor/rex-ui/fix.sh" ${2:-} 2>&1)
  fix_status=$?
  set -e
}

fail() {
  echo "check-doctor-rex-ui: case $case_no: $1" >&2
  printf '%s\n' '--- check output ---' >&2
  printf '%s\n' "$check_out" >&2
  [ -z "${fix_out:-}" ] || { printf '%s\n' '--- fix output ---' >&2; printf '%s\n' "$fix_out" >&2; }
  exit 1
}

expect_status() {
  [ "$check_status" -eq "$1" ] || fail "expected the check to exit $1, got $check_status"
}

expect_fix_status() {
  [ "$fix_status" -eq "$1" ] || fail "expected the fix to exit $1, got $fix_status"
}

expect_out() {
  case "$check_out" in
    *"$1"*) ;;
    *) fail "the check output does not contain: $1" ;;
  esac
}

expect_no_out() {
  case "$check_out" in
    *"$1"*) fail "the check output should not contain: $1" ;;
  esac
}

expect_fix_out() {
  case "$fix_out" in
    *"$1"*) ;;
    *) fail "the fix output does not contain: $1" ;;
  esac
}

# --- the shared live-source table ------------------------------------------
# The same rows the installer suite runs, through this check's own matcher. The
# function is lifted out of run.sh so the rows exercise the shipped code.

live_sources=$repo/pack/tests/fixtures/rex-ui-live-sources.tsv
[ -f "$live_sources" ] || fail "missing $live_sources"
matcher=$(sed -n '/^classify_live_source() {/,/^}/p' "$tree/pack/doctor/rex-ui/run.sh")
[ -n "$matcher" ] || fail "pack/doctor/rex-ui/run.sh has no classify_live_source function"

matcher_root=$work/live-root
mkdir -p "$matcher_root"
tab=$(printf '\t')
rows=0
while IFS=$tab read -r label source want_kind want_root; do
  case $label in ''|'#'*) continue ;; esac
  rows=$((rows + 1))
  src=$(printf '%s' "$source" | sed "s|<root>|$matcher_root|g")
  got=$(sh -c "$matcher
classify_live_source \"\$1\"
printf '%s|%s\n' \"\$live_kind\" \"\$live_root\"" sh "$src")
  case $want_kind in
    reject)
      [ "$got" = '|' ] ||
        fail "live source '$label' ($src) classified as '$got'; a reject must classify to no kind and no root"
      # A source the check cannot classify is not a loaded extension: the stub
      # is installed but the config does not load it.
      new_case
      printf '%s\n' '-- my rex config' > "$cfg"
      write_reference "$installed"
      REX_FAKE_SOURCE=$src
      run_check
      REX_FAKE_SOURCE=
      expect_status 1
      expect_out "does not load it"
      expect_no_out "failed to load"
      ;;
    *)
      want_root=$(printf '%s' "$want_root" | sed "s|<root>|$matcher_root|g")
      [ "$got" = "$want_kind|$want_root" ] ||
        fail "live source '$label' ($src) classified as '$got', expected '$want_kind|$want_root'"
      ;;
  esac
done < "$live_sources"
[ "$rows" -gt 0 ] || fail "the live-source fixture has no rows"

# 1. A machine with nothing installed: a warning, not an error, and the probe is
#    never asked about a config that does not exist yet.
new_case
run_check
expect_status 1
expect_out "the Gas City UI is not installed"
expect_out "gc doctor --check rex-gascity-runtime:rex-ui --fix"
[ ! -e "$home/rex-calls" ] || fail "the check probed a config file that does not exist"

# 2. The stub is there but the config does not load it, and the config can be
#    written: the fix is offered.
new_case
printf '%s\n' '-- my rex config' > "$cfg"
printf '%s\n' '-- >>> rex-gascity-ui (managed; do not edit this file)' > "$stub"
run_check
expect_status 1
expect_out "does not load it"
expect_out "--fix"
expect_no_out "cannot be written"

# 3. The same, with a config the account cannot write: the check prints the line
#    to add where that file is generated instead of a fix it cannot run.
new_case
printf '%s\n' '-- generated, do not edit' > "$cfg"
chmod 0444 "$cfg"
printf '%s\n' '-- >>> rex-gascity-ui (managed; do not edit this file)' > "$stub"
run_check
expect_status 1
expect_out "cannot be written by this account"
expect_out 'dofile((os.getenv("REX_GASCITY_UI")'
chmod 0644 "$cfg"

# 4. Loaded from the installed copy at this pack's version: the pass.
new_case
printf '%s\n' '-- my rex config' > "$cfg"
write_reference "$installed"
run_check
expect_status 0
expect_out "loaded from the installed copy"
expect_out "$installed"
expect_out "version $version"

# 5. Loaded from another version of the same pack: a warning that names both.
new_case
printf '%s\n' '-- my rex config' > "$cfg"
other=$home/.cache/rex-gascity/0.0.1/ui
mkdir -p "$other"
printf '%s\n' '0.0.1' > "$other/version"
write_reference "$other"
run_check
expect_status 1
expect_out "version 0.0.1"
expect_out "ships $version"

# 6. Loaded from somewhere else entirely (a development checkout): a warning, and
#    the check names both paths without touching anything.
new_case
printf '%s\n' '-- my rex config' > "$cfg"
printf '%s\n' '-- >>> rex-gascity-ui (managed; do not edit this block)' >> "$cfg"
printf '%s\n' 'dofile("/home/someone/checkout/ui/init.lua")' >> "$cfg"
printf '%s\n' '-- <<< rex-gascity-ui' >> "$cfg"
{
  printf '%s\n' '-- >>> rex-gascity-ui (managed; do not edit this file)'
  printf 'local root = os.getenv("REX_GASCITY_ROOT") or "%s"\n' "$home/checkout/ui"
  printf '%s\n' '-- <<< rex-gascity-ui'
} > "$stub"
mkdir -p "$home/checkout/ui"
before=$(cat "$cfg")
run_check
expect_status 1
expect_out "another copy"
expect_out "$installed"
[ "$before" = "$(cat "$cfg")" ] || fail "the check rewrote the config"

# 7. A config that does not load: an error, because nothing can be repaired by
#    writing into a broken file.
new_case
printf '%s\n' '-- FAKE-REX-BROKEN' > "$cfg"
run_check
expect_status 2
expect_out "does not load"
expect_out "Fix that complaint first"

# 8. No rex on PATH: an error, not a silent pass.
new_case
printf '%s\n' '-- my rex config' > "$cfg"
norex=$work/no-rex
mkdir -p "$norex"
check_status=0
set +e
check_out=$(env -i HOME="$home" PATH="$norex:$tool_path" TMPDIR="$work" \
  XDG_CACHE_HOME="$home/.cache" XDG_CONFIG_HOME="$home/.config" \
  REX_CONFIG="$cfg" REX_GASCITY_UI="$stub" GC_REX_BIN=rex \
  sh "$tree/pack/doctor/rex-ui/run.sh" 2>&1)
check_status=$?
set -e
expect_status 2
expect_out "not on PATH"

# 9. --fix from a checkout installs and wires the extension: the check passes
#    afterwards.
new_case
printf '%s\n' '-- my rex config' > "$cfg"
run_fix
expect_fix_status 0
[ -f "$stub" ] || fail "the fix did not write the stub"
grep -qF -- '>>> rex-gascity-ui (managed; do not edit this block)' "$cfg" \
  || fail "the fix did not add the reference block"
run_check
expect_status 0
expect_out "loaded from the installed copy"

# 10. The one the fix cannot repair: an unwritable config. The fix exits 0 after
#     printing the line to add, and the check keeps warning.
new_case
printf '%s\n' '-- generated, do not edit' > "$cfg"
chmod 0444 "$cfg"
run_fix
expect_fix_status 0
expect_fix_out "is not writable"
expect_fix_out 'dofile((os.getenv("REX_GASCITY_UI")'
run_check
expect_status 1
expect_out "does not load it"
chmod 0644 "$cfg"

# 11. --fix on a pack with no checkout beside it fetches the release asset,
#     verifies it against checksums.txt, and leaves the pack directory clean.
new_case
printf '%s\n' '-- my rex config' > "$cfg"
before=$(find "$tree2/pack" -type f | sort)
run_fix "$tree2"
expect_fix_status 0
after=$(find "$tree2/pack" -type f | sort)
[ "$before" = "$after" ] || fail "the fix wrote into the pack directory"
grep -qF -- '>>> rex-gascity-ui (managed; do not edit this block)' "$cfg" \
  || fail "the fetched fix did not add the reference block"
run_check
expect_status 0
expect_out "loaded from the installed copy"

# 12. A release asset that does not match checksums.txt is refused, and nothing
#     is written.
new_case
printf '%s\n' '-- my rex config' > "$cfg"
cp "$work/releases/v$version/gascity-ui.tar.gz" "$work/releases/v$version/gascity-ui.tar.gz.good"
printf '%s\n' '0000000000000000000000000000000000000000000000000000000000000000  gascity-ui.tar.gz' > "$work/releases/v$version/checksums.txt"
run_fix "$tree2"
expect_fix_status 1
case "$fix_out" in
  *"does not match checksums.txt"*) ;;
  *) fail "the fix did not refuse the mismatched asset" ;;
esac
[ ! -e "$stub" ] || fail "the fix wrote the stub from an unverified asset"
mv "$work/releases/v$version/gascity-ui.tar.gz.good" "$work/releases/v$version/gascity-ui.tar.gz"
printf '%s  gascity-ui.tar.gz\n' "$sum" > "$work/releases/v$version/checksums.txt"

# 13. curl is installed but cannot download a private release: the fix falls
#     back to gh, verifies the checksum, and adds the reference block.
new_case
printf '%s\n' '-- my rex config' > "$cfg"
FAKE_CURL_FAIL=1
run_fix "$tree2"
FAKE_CURL_FAIL=
expect_fix_status 0
grep -qF -- '>>> rex-gascity-ui (managed; do not edit this block)' "$cfg" \
  || fail "the gh fallback did not add the reference block"
[ -s "$work/gh-calls" ] || fail "the fix never tried gh after curl failed"

# 14. A running server has a stale action list: the fix reloads once and says
#     so, instead of only printing the manual note.
new_case
printf '%s\n' '-- my rex config' > "$cfg"
run_fix
expect_fix_status 0
grep -qF -- 'config reload' "$home/rex-calls" || fail "the fix did not reload the running server"
expect_fix_out "the running server now sees the extension"
case "$fix_out" in
  *"run 'rex config reload'"*) fail "the fix printed the manual note after a successful reload" ;;
esac

# 15. The reload fails: the manual note is the fallback and the fix still exits
#     0. The install verdict stays on `rex config check`.
new_case
printf '%s\n' '-- my rex config' > "$cfg"
REX_FAKE_RELOAD_FAIL=1
run_fix
REX_FAKE_RELOAD_FAIL=
expect_fix_status 0
expect_fix_out "run 'rex config reload' so a running server picks the extension up"

# 16. No running server: no reload is attempted and no reload note is printed.
new_case
printf '%s\n' '-- my rex config' > "$cfg"
REX_FAKE_NO_SERVER=1
run_fix
REX_FAKE_NO_SERVER=
expect_fix_status 0
! grep -qF -- 'config reload' "$home/rex-calls" || fail "the fix reloaded with no running server"
case "$fix_out" in
  *"rex config reload"*) fail "the fix printed a reload note with no running server" ;;
esac

# 17. The shim's fallback at the current version: installed but failed to load,
#     and the fix reinstalls through ui/install.sh, the single writer.
new_case
printf '%s\n' '-- my rex config' > "$cfg"
run_fix
expect_fix_status 0
: > "$installed/.fake-load-failed"
run_check
expect_status 1
expect_out "installed but failed to load"
expect_out "--fix"
run_fix
expect_fix_status 0
[ -e "$installed/.fake-load-failed" ] && fail "the fix did not replace the failing tree"
run_check
expect_status 0
expect_out "loaded from the installed copy"

# 18. An older version directory keeps the version-mismatch warning even when
#     its plugin failed to load: the version directory decides, not the kind.
new_case
printf '%s\n' '-- my rex config' > "$cfg"
other=$home/.cache/rex-gascity/0.0.1/ui
mkdir -p "$other"
printf '%s\n' '0.0.1' > "$other/version"
write_reference "$other"
: > "$other/.fake-load-failed"
run_check
expect_status 1
expect_out "version 0.0.1"
expect_out "ships $version"
expect_no_out "failed to load"

# 19. A legacy multi-file tree at the installed version stays a readable old
#     shape, not a failure.
new_case
printf '%s\n' '-- my rex config' > "$cfg"
write_reference "$installed"
mkdir -p "$installed/lua/gascity"
: > "$installed/lua/gascity/actions.lua"
run_check
expect_status 0
expect_out "loaded from the installed copy"

echo "check-doctor-rex-ui: ok ($case_no cases)"
