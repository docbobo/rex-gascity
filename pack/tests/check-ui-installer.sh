#!/bin/sh
# Guard for ui/install.sh.
#
# Runs the installer against a fake `rex` that emulates the one thing the
# installer reads: `rex config check --json`, which reports each action's
# `source`. The extension is a plugin under `rex/lua`, so a current tree reports
# the action from `<root>/rex/lua/gascity.lua`. A tree carrying
# `.fake-load-failed` reports `<root>/init.lua` instead: that is the shim's
# fallback, the shape a tree whose plugin raises leaves behind. With
# FAKE_REX_LEGACY_LAYOUT=1 the fake reports the multi-file shape
# (`<root>/lua/gascity/actions.lua`) that a pre-existing cache tree wrote.
# The fake resolves what the config actually loads (the managed block, then the
# stub, then the root the stub names), so detection is tested for real without a
# Rex server or a Lua interpreter. A tree whose files are the legacy multi-file
# shape (`lua/gascity/actions.lua`, no `rex/lua/gascity.lua`) reports it too, and
# FAKE_REX_LEGACY_LAYOUT=1 forces it for a tree that is actually the plugin.
#
# No network: the fetch cases serve a local tarball through a fake curl.
#
# Usage: sh pack/tests/check-ui-installer.sh
# Exits non-zero with a one-line reason on the first failed assertion.
set -eu

repo=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
installer=$repo/ui/install.sh
[ -f "$installer" ] || { echo "check-ui-installer: $installer does not exist" >&2; exit 1; }

version=$(tr -d '[:space:]' < "$repo/ui/version")
[ -n "$version" ] || { echo "check-ui-installer: ui/version is empty" >&2; exit 1; }

fail() {
  echo "check-ui-installer: $*" >&2
  exit 1
}

tmpdir=${TMPDIR:-/tmp}; tmpdir=${tmpdir%/}
work=$(mktemp -d "$tmpdir/check-ui-installer.XXXXXX")
trap 'rm -rf "$work"' EXIT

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
  [ -n "$_dir" ] || continue
  case $_dir in
    /*) ;;
    *) _dir=$(CDPATH='' cd -- "$_dir" 2>/dev/null && pwd) || continue ;;
  esac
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

mkdir -p "$work/tools"

# --- fake rex ---------------------------------------------------------------

cat > "$work/tools/rex" <<'FAKE'
#!/bin/sh
# fake rex: `config check [--json] [PATH]` only, enough for the UI installer.
# It reads the config the way Rex does: the managed block loads the stub, the
# stub names the root, the root's lua/gascity/actions.lua registers the actions.
cfg=${REX_CONFIG:-$HOME/.config/rex/init.lua}
json=
sub=$1
shift
case "$sub" in
  config) ;;
  actions)
    # The installer's post-write hint. A stub server sees nothing.
    printf '%s\n' '{"actions":[{"name":"other","source":"init.lua:1"}]}'
    exit 0 ;;
  version) printf '%s\n' '{"rex_version":"0.1.0"}'; exit 0 ;;
  *) echo "fake rex: unsupported: $sub $*" >&2; exit 2 ;;
esac
[ "${1:-}" = check ] || { echo "fake rex: unsupported: $sub $*" >&2; exit 2; }
shift
for arg in "$@"; do
  case "$arg" in
    --json) json=1 ;;
    -*) ;;
    *) cfg=$arg ;;
  esac
done
[ -f "$cfg" ] || { echo "config $cfg: no such file" >&2; exit 1; }
if grep -q 'FAKE-REX-BROKEN' "$cfg"; then
  echo "$cfg:2: unexpected symbol near ')'" >&2
  exit 1
fi
# A config that loads before the append and fails after it: the installer must
# restore the backup it was given, whatever created it.
if [ -n "${FAKE_REX_FAIL_APPEND:-}" ] &&
   grep -qF -- '-- >>> rex-gascity-ui' "$cfg"; then
  echo "$cfg:7: unexpected symbol near 'end'" >&2
  exit 1
fi

root=
if grep -qF -- '-- >>> rex-gascity-ui' "$cfg"; then
  stub=${REX_GASCITY_UI:-${XDG_CONFIG_HOME:-$HOME/.config}/rex/gascity-ui.lua}
  if [ -f "$stub" ]; then
    root=$(sed -n 's/^local root = os.getenv("REX_GASCITY_ROOT") or "\(.*\)"$/\1/p' "$stub" | head -n 1)
  fi
elif [ -n "${REX_GASCITY_ROOT:-}" ]; then
  root=$REX_GASCITY_ROOT
fi

# A tree that no longer parses: a refresh must restore the previous copy.
if [ -n "$root" ] && [ -f "$root/init.lua" ] &&
   grep -q 'FAKE-REX-BROKEN-TREE' "$root/init.lua" 2>/dev/null; then
  echo "$root/init.lua:1: unexpected symbol near 'end'" >&2
  exit 1
fi

if [ -n "$json" ]; then
  src=
  # JSON-encode a value: a quote or backslash in TMPDIR must not truncate it.
  json_str() { printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g'; }
  if [ -n "${FAKE_REX_SOURCE:-}" ]; then
    # A row of the shared live-source fixture, reported verbatim.
    src=$FAKE_REX_SOURCE
  elif [ -n "$root" ]; then
    if [ -e "$root/.fake-load-failed" ]; then
      src=$root/init.lua:296
    elif [ -n "${FAKE_REX_LEGACY_LAYOUT:-}" ] ||
         { [ ! -f "$root/rex/lua/gascity.lua" ] && [ -f "$root/lua/gascity/actions.lua" ]; }; then
      # The multi-file shape an older build installed. A tree on disk decides
      # it too, so staging the plugin over a legacy tree makes the probe report
      # the plugin, exactly as a real load would.
      src=$root/lua/gascity/actions.lua:296
    else
      src=$root/rex/lua/gascity.lua:296
    fi
  fi
  printf '{"path":"%s","exists":true,"bindings":1,"removals":0,"modes":0,"actions":[\n' "$(json_str "$cfg")"
  if [ -z "$src" ]; then
    printf '{"name":"other","kind":"lua","source":"init.lua:1"}\n'
  else
    printf '{"name":"other","kind":"lua","source":"init.lua:1"},\n'
    printf '{"name":"%s","kind":"lua","source":"%s"}\n' "$(json_str "${FAKE_REX_NAME:-gascity_control_center}")" "$(json_str "$src")"
  fi
  printf ']}\n'
  exit 0
fi
if [ -n "$root" ]; then
  printf '%s: the UI loads from %s\n' "$cfg" "$root"
else
  printf '%s: loads 1 action\n' "$cfg"
fi
FAKE

# fake curl: curl -sSL -o <out> -w <fmt> <url>, serving $FAKE_RELEASES/<tag>/<name>.
cat > "$work/tools/curl" <<'FAKE'
#!/bin/sh
out= url=
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out=$2; shift 2 ;;
    -w|--retry) shift 2 ;;
    -*) shift ;;
    *) url=$1; shift ;;
  esac
done
case "$url" in
  */releases/download/*) ;;
  *) printf '%s' 404; exit 22 ;;
esac
rest=${url#*/releases/download/}
tag=${rest%%/*}
name=${rest#*/}
dir=${FAKE_RELEASES:?}/$tag
[ -f "$dir/$name" ] || { printf '%s' 404; exit 22; }
cp "$dir/$name" "$out" || exit 1
printf '%s' 200
FAKE

chmod 755 "$work/tools/rex" "$work/tools/curl"

# --- fixture release --------------------------------------------------------

releases=$work/releases/v$version
mkdir -p "$releases"
tar -czf "$releases/gascity-ui.tar.gz" -C "$repo" ui || fail "cannot build the fixture tarball"
(
  cd "$releases" || exit 1
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum gascity-ui.tar.gz > checksums.txt
  else
    shasum -a 256 gascity-ui.tar.gz > checksums.txt
  fi
) || fail "cannot checksum the fixture tarball"

# --- harness ----------------------------------------------------------------

case_no=0
new_case() { # new_case <name>
  case_no=$((case_no + 1))
  name=$1
  home=$work/case-$case_no-home
  mkdir -p "$home/.config/rex"
  stub=$home/.config/rex/gascity-ui.lua
  cfg=$home/.config/rex/init.lua
  installed=$home/.cache/rex-gascity/$version/ui
  case_releases=
}

run_install() { # run_install [args...]
  env -i \
    HOME="$home" \
    PATH="$work/tools:$tool_path" \
    TMPDIR="$tmpdir" \
    FAKE_RELEASES="${case_releases:-$work/releases}" \
    ${REX_GASCITY_ROOT:+REX_GASCITY_ROOT="$REX_GASCITY_ROOT"} \
    ${REX_GASCITY_UI:+REX_GASCITY_UI="$REX_GASCITY_UI"} \
    ${FAKE_REX_FAIL_APPEND:+FAKE_REX_FAIL_APPEND="$FAKE_REX_FAIL_APPEND"} \
    ${FAKE_REX_SOURCE:+FAKE_REX_SOURCE="$FAKE_REX_SOURCE"} \
    ${FAKE_REX_NAME:+FAKE_REX_NAME="$FAKE_REX_NAME"} \
    sh "$installer" "$@"
}

run_install_quiet() { run_install "$@" > "$work/out.txt" 2>&1; }

expect_fail() { # expect_fail <args...>
  if run_install_quiet "$@"; then
    cat "$work/out.txt" >&2
    fail "$name: the installer succeeded where it must fail"
  fi
}

expect_ok() {
  run_install_quiet "$@" || { cat "$work/out.txt" >&2; fail "$name: the installer failed"; }
}

count_block() { # count_block <file>
  grep -cF -- '-- >>> rex-gascity-ui' "$1" 2>/dev/null || true
}

snapshot_tree() { # snapshot_tree <dir>: every file and its cksum, sorted
  (
    cd "$1" || exit 1
    find . -type f | sort | while IFS= read -r f; do
      printf '%s ' "$f"
      cksum < "$f"
    done
  )
}

# --- the shared live-source table ------------------------------------------
# Both matchers classify the same shapes, so both suites run the same rows
# through the function each script actually uses. The function is lifted out of
# the installer the way case 12 lifts gc_runtime_cache_root, so the rows
# exercise the shipped code rather than a copy of it.

live_sources=$repo/pack/tests/fixtures/rex-ui-live-sources.tsv
[ -f "$live_sources" ] || fail "missing $live_sources"
matcher=$(sed -n '/^classify_live_source() {/,/^}/p' "$installer")
[ -n "$matcher" ] || fail "ui/install.sh has no classify_live_source function"

matcher_root=$work/live-root
mkdir -p "$matcher_root"
# Substitute <root> literally: a TMPDIR with a sed delimiter (|) must not
# break the program, and & in the path must not be read as a backreference.
expand_root() { # expand_root <text>
  printf '%s' "$1" | awk -v r="$matcher_root" '{
    out = ""; s = $0
    while ((i = index(s, "<root>")) > 0) {
      out = out substr(s, 1, i - 1) r
      s = substr(s, i + 6)
    }
    print out s
  }'
}
tab=$(printf '\t')
rows=0
while IFS=$tab read -r label source want_kind want_root; do
  case $label in ''|'#'*) continue ;; esac
  rows=$((rows + 1))
  src=$(expand_root "$source")
  got=$(sh -c "$matcher
classify_live_source \"\$1\"
printf '%s|%s\n' \"\$live_kind\" \"\$live_root\"" sh "$src")
  case $want_kind in
    reject)
      [ "$got" = '|' ] ||
        fail "live source '$label' ($src) classified as '$got'; a reject must classify to no kind and no root"
      # The installer's own verdict on a source neither matcher understands:
      # refuse it and write nothing.
      new_case "live-source-$label"
      printf '%s\n' '-- existing config' > "$cfg"
      export FAKE_REX_SOURCE=$src
      expect_fail
      unset FAKE_REX_SOURCE
      grep -q 'unexpected source' "$work/out.txt" ||
        fail "$name: an unclassified source was not refused"
      [ -e "$stub" ] && fail "$name: an unclassified source still wrote the stub"
      ;;
    *)
      want_root=$(expand_root "$want_root")
      [ "$got" = "$want_kind|$want_root" ] ||
        fail "live source '$label' ($src) classified as '$got', expected '$want_kind|$want_root'"
      ;;
  esac
done < "$live_sources"
[ "$rows" -gt 0 ] || fail "the live-source fixture has no rows"

# --- case 1: fresh install writes the stub and the block ---------------------

new_case fresh
printf '%s\n' '-- existing config' 'rex.bind("x", function() end)' > "$cfg"
expect_ok
[ -f "$stub" ] || fail "$name: no stub at $stub"
[ -f "$installed/init.lua" ] || fail "$name: no tree at $installed"
[ -f "$installed/version" ] || fail "$name: no version file in the tree"
grep -qF -- '-- >>> rex-gascity-ui' "$cfg" || fail "$name: no block in init.lua"
grep -qF -- '-- <<< rex-gascity-ui' "$cfg" || fail "$name: the block is not closed"
grep -qF 'rex.bind("x", function() end)' "$cfg" || fail "$name: the existing config was not preserved"
# The stub names the installed root, and nothing else writes there.
grep -qF "$installed" "$stub" || fail "$name: the stub does not name $installed"
[ -f "$cfg.rex-gascity-ui.bak" ] || fail "$name: no backup was written"

# --- case 2: a second run changes nothing -----------------------------------

new_case idempotent
printf '%s\n' '-- existing config' > "$cfg"
expect_ok
before_cfg=$(cat "$cfg")
before_stub=$(cat "$stub")
expect_ok
[ "$(cat "$cfg")" = "$before_cfg" ] || fail "$name: the config changed on the second run"
[ "$(cat "$stub")" = "$before_stub" ] || fail "$name: the stub changed on the second run"
[ "$(count_block "$cfg")" = 1 ] || fail "$name: the block appears $(count_block "$cfg") times"

# --- case 3: a block that is already present is left alone -------------------

new_case preexisting-block
printf '%s\n' '-- existing config' '-- >>> rex-gascity-ui (managed; do not edit this block)' '-- <<< rex-gascity-ui' > "$cfg"
expect_ok
[ "$(count_block "$cfg")" = 1 ] || fail "$name: the block was duplicated"

# --- case 4: a read-only init.lua places the stub and reports the line -------

new_case read-only
printf '%s\n' '-- existing config' > "$cfg"
chmod 0444 "$cfg"
expect_ok
chmod 0644 "$cfg"
[ -f "$stub" ] || fail "$name: the stub was not written"
[ "$(count_block "$cfg")" = 0 ] || fail "$name: the read-only config was written"
grep -q 'add one line where that file is generated' "$work/out.txt" ||
  fail "$name: the manual line was not reported"
grep -q 'no other file was touched' "$work/out.txt" || fail "$name: the warning is incomplete"

# --- case 5: a symlinked init.lua is never replaced -------------------------

new_case symlink
real=$home/real-init.lua
printf '%s\n' '-- generated elsewhere' > "$real"
ln -s "$real" "$cfg"
expect_ok
[ -L "$cfg" ] || fail "$name: the symlink was replaced"
if grep -qF -- '-- >>> rex-gascity-ui' "$real"; then
  fail "$name: the symlink target was written"
fi
[ -f "$stub" ] || fail "$name: the stub was not written"
grep -q 'symlink' "$work/out.txt" || fail "$name: the symlink was not named"

# --- case 6: a config from another root is left completely alone ------------

new_case other-root
printf '%s\n' '-- existing config' > "$cfg"
other=$work/case-6-other-copy
mkdir -p "$other/lua/gascity"
REX_GASCITY_ROOT=$other expect_ok
unset REX_GASCITY_ROOT
[ -e "$stub" ] && fail "$name: the stub was written for a foreign load"
[ "$(count_block "$cfg")" = 0 ] || fail "$name: the foreign config was written"
grep -qF "$other" "$work/out.txt" || fail "$name: the live root was not reported"

# --- case 7: a config that does not load is left untouched ------------------

new_case broken-config
printf '%s\n' '-- FAKE-REX-BROKEN' > "$cfg"
expect_fail
[ "$(count_block "$cfg")" = 0 ] || fail "$name: the broken config was written"
[ -e "$stub" ] && fail "$name: the stub was written into a broken config"
grep -q 'does not load' "$work/out.txt" || fail "$name: the complaint was not reported"

# --- case 8: no init.lua at all places the stub and reports the line --------

new_case no-config
expect_ok
[ -f "$stub" ] || fail "$name: the stub was not written"
grep -q 'does not exist' "$work/out.txt" || fail "$name: the missing config was not named"

# --- case 9: uninstall removes the block and the stub, nothing else ---------

new_case uninstall
printf '%s\n' 'rex.bind("keep", function() end)' > "$cfg"
expect_ok
printf '%s\n' '-- gascity settings' > "$home/.config/rex/gascity.lua"
expect_ok --uninstall
[ "$(count_block "$cfg")" = 0 ] || fail "$name: the block survived"
grep -qF 'rex.bind("keep", function() end)' "$cfg" || fail "$name: the rest of the config was lost"
[ -e "$stub" ] && fail "$name: the stub survived"
[ -f "$installed/init.lua" ] || fail "$name: the cache copy was removed"
[ -f "$home/.config/rex/gascity.lua" ] || fail "$name: the settings file was removed"

# --- case 9b: uninstall keeps the stub while the config still loads it ------

new_case uninstall-symlink
real=$home/real-init.lua
printf '%s\n' '-- generated elsewhere' > "$real"
ln -s "$real" "$cfg"
expect_ok
[ -f "$stub" ] || fail "$name: the install wrote no stub"
expect_fail --uninstall
[ -f "$stub" ] || fail "$name: the stub was removed while the symlinked config still loads it"
[ -L "$cfg" ] || fail "$name: the symlink was replaced"
grep -q 'remove the rex-gascity-ui block by hand' "$work/out.txt" ||
  fail "$name: the manual removal steps were not reported"

# --- case 9c: a failed append restores a pre-existing matching backup ------

new_case restore-existing-backup
printf '%s\n' 'rex.bind("keep", function() end)' > "$cfg"
cp "$cfg" "$cfg.rex-gascity-ui.bak"
orig=$(cat "$cfg")
FAKE_REX_FAIL_APPEND=1
expect_fail
FAKE_REX_FAIL_APPEND=
[ "$(count_block "$cfg")" = 0 ] || fail "$name: the block that does not load survived"
[ "$(cat "$cfg")" = "$orig" ] || fail "$name: the config was not restored from the backup"
grep -q 'the backup was restored' "$work/out.txt" ||
  fail "$name: the restore was not reported"

# --- case 9d: a pre-existing matching backup survives a good install -------

new_case existing-backup
printf '%s\n' 'rex.bind("keep", function() end)' > "$cfg"
cp "$cfg" "$cfg.rex-gascity-ui.bak"
orig=$(cat "$cfg")
expect_ok
[ "$(count_block "$cfg")" = 1 ] || fail "$name: no block was added"
[ "$(cat "$cfg.rex-gascity-ui.bak")" = "$orig" ] ||
  fail "$name: the backup no longer holds the pre-install config"

# --- case 10: fetch install, with checksums --------------------------------

new_case fetch
printf '%s\n' '-- existing config' > "$cfg"
expect_ok
[ -f "$installed/init.lua" ] || fail "$name: the fetched tree is missing"
grep -qF -- '-- >>> rex-gascity-ui' "$cfg" || fail "$name: no block after a fetch"
[ -f "$work/tools/curl" ] || fail "the fixture lost its fake curl"
grep -q 'from release v' "$work/out.txt" || fail "$name: the fetch was not reported"

# --- case 11: a sha256 mismatch is refused ---------------------------------

new_case bad-checksum
printf '%s\n' '-- existing config' > "$cfg"
printf '%s\n' '0000000000000000000000000000000000000000000000000000000000000000  gascity-ui.tar.gz' > "$releases/checksums.txt"
expect_fail
printf '%s\n' "$(cat "$releases/checksums.txt")" >/dev/null # keep sh quiet about the next rewrite
(
  cd "$releases" || exit 1
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum gascity-ui.tar.gz > checksums.txt
  else
    shasum -a 256 gascity-ui.tar.gz > checksums.txt
  fi
)
[ -e "$installed" ] && fail "$name: a mismatched download was installed"
[ -e "$stub" ] && fail "$name: a mismatched download wrote the stub"
grep -q 'sha256 mismatch' "$work/out.txt" || fail "$name: the mismatch was not named"

# --- case 12: a tarball copy uses the same cache root as the pack helper -----

new_case mirror
mkdir -p "$work/case-12-unpack"
tar -xzf "$releases/gascity-ui.tar.gz" -C "$work/case-12-unpack" || fail "$name: cannot extract the fixture"
[ -f "$work/case-12-unpack/ui/install.sh" ] || fail "$name: the tarball has no installer"
mkdir -p "$home/.config/rex"
printf '%s\n' '-- existing config' > "$cfg"
env -i HOME="$home" PATH="$work/tools:$tool_path" TMPDIR="$tmpdir" \
  sh "$work/case-12-unpack/ui/install.sh" --from-source > "$work/out.txt" 2>&1 ||
  { cat "$work/out.txt" >&2; fail "$name: the tarball installer failed"; }
[ -f "$home/.cache/rex-gascity/$version/ui/init.lua" ] ||
  fail "$name: the tarball copy did not use the mirrored cache root"
for override in GC_RUNTIME_CACHE_DIR=$work/custom-cache XDG_CACHE_HOME=$work/xdg-cache; do
  key=${override%%=*}; val=${override#*=}
  with_lib=$(env -i HOME="$home" "$key=$val" sh -c ". '$repo/pack/bin/_lib.sh'; gc_runtime_cache_root") ||
    fail "$name: the pack helper failed for $key"
  mirrored=$(env -i HOME="$home" "$key=$val" sh -c "$(sed -n '/^[[:space:]]*gc_runtime_cache_root() {/,/^[[:space:]]*}/p' "$work/case-12-unpack/ui/install.sh"); gc_runtime_cache_root") ||
    fail "$name: the mirrored helper failed for $key"
  [ "$with_lib" = "$mirrored" ] ||
    fail "$name: the mirrored cache root is $mirrored, but the pack helper says $with_lib for $key"
done

# --- case 13: a release whose tree declares another version is refused ------

new_case tarball-version-mismatch
printf '%s\n' '-- existing config' > "$cfg"
alt=$work/releases-alt/v$version
mkdir -p "$alt" "$work/alt-src/ui"
cp -R "$repo/ui/." "$work/alt-src/ui/"
printf '%s\n' '0.0.0' > "$work/alt-src/ui/version"
tar -czf "$alt/gascity-ui.tar.gz" -C "$work/alt-src" ui || fail "$name: cannot build the alternate tarball"
(
  cd "$alt" || exit 1
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum gascity-ui.tar.gz > checksums.txt
  else
    shasum -a 256 gascity-ui.tar.gz > checksums.txt
  fi
) || fail "$name: cannot checksum the alternate tarball"
case_releases=$work/releases-alt
expect_fail
case_releases=
[ -e "$stub" ] && fail "$name: a mismatched release wrote the stub"
[ -e "$installed" ] && fail "$name: a mismatched release was installed"
grep -q 'declares version' "$work/out.txt" || fail "$name: the mismatch was not named"

# --- case 14: --from-source refreshes an already loaded copy --------------

new_case source-refresh
printf '%s\n' '-- existing config' > "$cfg"
expect_ok --from-source
[ -f "$installed/init.lua" ] || fail "$name: the first source install wrote no tree"
touch "$installed/stale-file"
expect_ok --from-source
[ -e "$installed/stale-file" ] && fail "$name: a second --from-source did not refresh the loaded copy"
grep -q 'refreshing it from source' "$work/out.txt" || fail "$name: the refresh was not reported"

# --- case 15: install, uninstall, then install again ----------------------
# The uninstall must leave the config byte-identical to the pre-install copy,
# or the second install finds a differing backup and refuses to run.

new_case reinstall-after-uninstall
printf '%s\n' 'rex.bind("keep", function() end)' > "$cfg"
cp "$cfg" "$work/$name-orig"
expect_ok
expect_ok --uninstall
cmp -s "$cfg" "$work/$name-orig" || fail "$name: uninstall did not restore the pre-install bytes"
expect_ok
[ "$(count_block "$cfg")" = 1 ] || fail "$name: the second install wrote no single block"
grep -qF 'rex.bind("keep", function() end)' "$cfg" || fail "$name: the user config was lost"

# --- case 16: a stub path that is the settings file is refused --------------

new_case stub-is-settings
printf '%s\n' '-- existing config' > "$cfg"
printf '%s\n' 'return { recipient = "mayor" }' > "$home/.config/rex/gascity.lua"
settings_before=$(cat "$home/.config/rex/gascity.lua")
REX_GASCITY_UI=$home/.config/rex/gascity.lua
expect_fail
unset REX_GASCITY_UI
[ "$(cat "$home/.config/rex/gascity.lua")" = "$settings_before" ] ||
  fail "$name: the settings file was overwritten"
grep -q "points at the user's settings" "$work/out.txt" ||
  fail "$name: the settings path was not refused"
[ -e "$stub" ] && fail "$name: a stub was written"

# --- case 17: an existing non-stub file at the stub path is not overwritten --

new_case stub-not-ours
printf '%s\n' '-- existing config' > "$cfg"
printf '%s\n' '-- a user file, not a loader' > "$stub"
stub_before=$(cat "$stub")
expect_fail
[ "$(cat "$stub")" = "$stub_before" ] || fail "$name: the user file was replaced"
grep -q 'is not a rex-gascity-ui stub' "$work/out.txt" ||
  fail "$name: the non-stub file was not refused"

# --- case 18: uninstall keeps the stub when the config loads it by hand -----

new_case uninstall-manual-reference
printf '%s\n' 'rex.bind("keep", function() end)' > "$cfg"
expect_ok
# Replace the managed block with the manual line the installer reports.
printf '%s\n' 'rex.bind("keep", function() end)' \
  'dofile(os.getenv("HOME") .. "/.config/rex/gascity-ui.lua")' > "$cfg"
expect_fail --uninstall
[ -f "$stub" ] || fail "$name: the stub was removed while the config still loads it"
grep -q 'still loads it by hand' "$work/out.txt" ||
  fail "$name: the manual reference was not reported"
grep -qF 'rex.bind("keep", function() end)' "$cfg" ||
  fail "$name: the user config was lost"

# --- case 19: an unclosed block is not rewritten ---------------------------

new_case uninstall-unclosed-block
printf '%s\n' 'rex.bind("keep", function() end)' \
  '-- >>> rex-gascity-ui (managed; do not edit this block)' \
  'rex.bind("after", function() end)' > "$cfg"
orig=$(cat "$cfg")
expect_fail --uninstall
[ "$(cat "$cfg")" = "$orig" ] || fail "$name: the unclosed block was rewritten"
grep -q 'not its end' "$work/out.txt" || fail "$name: the unclosed block was not named"
[ -e "$stub" ] && fail "$name: a stub was written"

# --- case 20: uninstall preserves the config mode --------------------------

new_case uninstall-mode
printf '%s\n' 'rex.bind("keep", function() end)' > "$cfg"
chmod 0600 "$cfg"
expect_ok
chmod 0600 "$cfg"
expect_ok --uninstall
mode=$(stat -c '%a' "$cfg" 2>/dev/null || stat -f '%Lp' "$cfg" 2>/dev/null)
[ "$mode" = "600" ] || fail "$name: the config mode became $mode"

# --- case 21: a broken refresh restores the previous tree -------------------

new_case source-refresh-broken
printf '%s\n' '-- existing config' > "$cfg"
expect_ok
[ -f "$installed/init.lua" ] || fail "$name: no tree after the first install"
good_tree=$(cat "$installed/init.lua")
broken=$work/case-$case_no-broken
mkdir -p "$broken"
cp -R "$repo/ui/." "$broken"
printf '%s\n' '-- FAKE-REX-BROKEN-TREE' >> "$broken/init.lua"
if env -i HOME="$home" PATH="$work/tools:$tool_path" TMPDIR="$tmpdir" \
     FAKE_RELEASES="$work/releases" \
     sh "$broken/install.sh" --from-source > "$work/out.txt" 2>&1; then
  cat "$work/out.txt" >&2
  fail "$name: the broken refresh succeeded"
fi
[ "$(cat "$installed/init.lua")" = "$good_tree" ] ||
  fail "$name: the previous tree was not restored"
grep -q 'previous tree was restored' "$work/out.txt" ||
  fail "$name: the rollback was not reported"

# --- case 22: uninstall leaves a non-stub file at the stub path ------------

new_case uninstall-not-ours
printf '%s\n' 'rex.bind("keep", function() end)' > "$cfg"
printf '%s\n' '-- a user file, not a loader' > "$stub"
stub_before=$(cat "$stub")
expect_fail --uninstall
[ "$(cat "$stub")" = "$stub_before" ] || fail "$name: the user file was removed"
grep -q 'is not a rex-gascity-ui stub' "$work/out.txt" ||
  fail "$name: the non-stub file was not reported"

# --- case 23: the stub keeps the umask's mode ------------------------------

new_case stub-mode
printf '%s\n' '-- existing config' > "$cfg"
expect_ok
expected_mode=$(printf '%o' $(( 0666 & ~0$(umask) )))
mode=$(stat -c '%a' "$stub" 2>/dev/null || stat -f '%Lp' "$stub" 2>/dev/null)
[ "$mode" = "$expected_mode" ] || fail "$name: the stub mode is $mode, expected $expected_mode"

# --- case 24: a legacy cache tree is detected, and a legacy candidate is
# rejected on refresh ---------------------------------------------------------
# The pre-flight reports "refreshing it from source" for the shape the
# multi-file extension wrote. The candidate is then probed like any other, and
# a candidate that still has the legacy shape must not replace a working tree.

new_case legacy-layout
printf '%s\n' '-- existing config' > "$cfg"
expect_ok
if env -i HOME="$home" PATH="$work/tools:$tool_path" TMPDIR="$tmpdir" \
  FAKE_RELEASES="$work/releases" FAKE_REX_LEGACY_LAYOUT=1 \
  sh "$installer" --from-source > "$work/out.txt" 2>&1; then
  cat "$work/out.txt" >&2
  fail "$name: a legacy candidate was accepted on refresh"
fi
grep -q 'refreshing it from source' "$work/out.txt" ||
  fail "$name: the legacy cache layout was not detected as a loaded copy"
grep -q 'previous tree was restored' "$work/out.txt" ||
  fail "$name: the legacy candidate was not rolled back"
[ -f "$installed/rex/lua/gascity.lua" ] ||
  fail "$name: the legacy candidate replaced the working tree"

# --- case 24b: a normal install replaces a legacy tree at the target version
# A tree from before the plugin layout still loads, so detection says "already
# loaded". The already-loaded exit belongs to the plugin: a legacy tree at this
# version must go to staging and validation, or the config keeps the old layout
# forever and the installer reports a finished install.

new_case legacy-normal-install
printf '%s\n' '-- existing config' > "$cfg"
expect_ok
# Swap the installed plugin for the multi-file shape the fake reports as the
# legacy layout, keeping the same version file.
rm -rf "$installed/rex"
mkdir -p "$installed/lua/gascity"
printf '%s\n' '-- legacy actions' > "$installed/lua/gascity/actions.lua"
[ -f "$installed/version" ] || fail "$name: the first install wrote no version file"
expect_ok
[ -f "$installed/rex/lua/gascity.lua" ] ||
  fail "$name: the legacy tree was not replaced by the plugin tree"
[ -e "$installed/lua/gascity/actions.lua" ] &&
  fail "$name: the legacy tree survived the install"
grep -q 'pre-plugin' "$work/out.txt" ||
  fail "$name: the legacy layout was not reported"

# --- case 25: a refresh whose plugin fails to load restores the tree --------
# The shim swallows a plugin error, so a config that still loads is not proof
# that the staged tree works: the probe reports the shim's fallback from
# `<root>/init.lua` instead of the plugin's `<root>/rex/lua/gascity.lua`.

new_case source-refresh-fallback
printf '%s\n' '-- existing config' > "$cfg"
expect_ok --from-source
[ -f "$installed/rex/lua/gascity.lua" ] || fail "$name: the installed tree has no plugin"
good_tree=$(snapshot_tree "$installed")
broken=$work/case-$case_no-broken
mkdir -p "$broken"
cp -R "$repo/ui/." "$broken"
: > "$broken/.fake-load-failed"
if env -i HOME="$home" PATH="$work/tools:$tool_path" TMPDIR="$tmpdir" \
     FAKE_RELEASES="$work/releases" \
     sh "$broken/install.sh" --from-source > "$work/out.txt" 2>&1; then
  cat "$work/out.txt" >&2
  fail "$name: a tree whose plugin fails to load was accepted"
fi
[ "$(snapshot_tree "$installed")" = "$good_tree" ] ||
  fail "$name: the previous tree was not restored"
grep -q 'previous tree was restored' "$work/out.txt" ||
  fail "$name: the rollback was not reported"

# --- case 26: an installed tree whose plugin fails is reinstalled -----------

new_case repair-failed-load
printf '%s\n' '-- existing config' > "$cfg"
expect_ok --from-source
: > "$installed/.fake-load-failed"
expect_ok
[ -e "$installed/.fake-load-failed" ] && fail "$name: the failing tree was not replaced"
[ -f "$installed/rex/lua/gascity.lua" ] || fail "$name: the repair wrote no plugin"
grep -q 'failed to load' "$work/out.txt" || fail "$name: the failing load was not named"
grep -qF -- '-- >>> rex-gascity-ui' "$cfg" || fail "$name: the reference block was lost"

# --- case 27: a fresh install whose plugin fails to load is refused --------
# The append check passes over the shim: init.lua registers the fallback and the
# config loads. The post-append probe must classify the action's source, restore
# the config, and fail instead of reporting a working install.

new_case fresh-plugin-fails
printf '%s\n' '-- existing config' > "$cfg"
before=$(cat "$cfg")
bad_root=$work/case-$case_no
bad_tree=$bad_root/ui
mkdir -p "$bad_tree"
cp -R "$repo/ui/." "$bad_tree"
: > "$bad_tree/.fake-load-failed"
bad_releases=$work/case-$case_no-releases/v$version
mkdir -p "$bad_releases"
tar -czf "$bad_releases/gascity-ui.tar.gz" -C "$bad_root" ui || fail "$name: cannot build the tarball"
(
  cd "$bad_releases" || exit 1
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum gascity-ui.tar.gz > checksums.txt
  else
    shasum -a 256 gascity-ui.tar.gz > checksums.txt
  fi
) || fail "$name: cannot checksum the tarball"
case_releases=$work/case-$case_no-releases
expect_fail
[ "$(cat "$cfg")" = "$before" ] || fail "$name: the original config was not restored"
[ "$(count_block "$cfg")" = 0 ] || fail "$name: the block survived the rollback"
grep -q 'loaded from' "$work/out.txt" || fail "$name: the probe failure was not reported"

# --- case 28: a plugin that registers only another gascity_ action ----------
# The name is not proof: a foreign gascity_ action from the installed root
# must not count as the Control Center, and the staged tree must not remain.

new_case wrong-action
printf '%s\n' '-- existing config' > "$cfg"
before=$(cat "$cfg")
FAKE_REX_NAME=gascity_mail_mayor expect_fail
[ "$(cat "$cfg")" = "$before" ] || fail "$name: the original config was not restored"
[ "$(count_block "$cfg")" = 0 ] || fail "$name: the block survived the rollback"
[ ! -e "$installed/init.lua" ] || fail "$name: the rejected tree was left behind"
grep -q 'instead of' "$work/out.txt" || fail "$name: the wrong action was not reported"

# --- case 29: a config that fails to load after the append restores the tree
# `rex config check` fails, and the staged candidate must not stay behind or
# take the previous tree with it.

new_case config-check-fails
printf '%s\n' '-- existing config' > "$cfg"
expect_ok
# Mark the previous tree so a same-release replacement left in place cannot
# pass as the restored tree.
: > "$installed/previous-tree-marker"
good_tree=$(snapshot_tree "$installed")
# Remove the block and the backup so the next run appends again, and leave the
# tree in place so the run saves it aside before staging the candidate.
printf '%s\n' '-- existing config' > "$cfg"
rm -f "$cfg.rex-gascity-ui.bak"
before=$(cat "$cfg")
FAKE_REX_FAIL_APPEND=1 expect_fail
[ "$(cat "$cfg")" = "$before" ] || fail "$name: the config was not restored"
[ "$(snapshot_tree "$installed")" = "$good_tree" ] || fail "$name: the previous tree was not restored"

# --- case 30: the config-check rollback keeps a fresh install's tree --------
# Nothing was installed before, so there is no previous tree to restore; the
# staged one is removed and the config goes back to its original bytes.

new_case config-check-fails-fresh
printf '%s\n' '-- existing config' > "$cfg"
before=$(cat "$cfg")
FAKE_REX_FAIL_APPEND=1 expect_fail
[ "$(cat "$cfg")" = "$before" ] || fail "$name: the config was not restored"
[ ! -e "$installed/init.lua" ] || fail "$name: the rejected tree was left behind"

echo "check-ui-installer: ok ($case_no cases)"
