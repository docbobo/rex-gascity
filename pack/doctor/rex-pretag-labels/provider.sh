# Shared by run.sh and fix.sh: resolve the provider binary that carries the
# migration. Sets `pretag_provider`.
#
# All conversion behavior lives in the binary (`gc-runtime-rex doctor
# --check|--fix pretag-labels`); this file only decides which binary to run.
# A pack-relative command resolves through the version cache, which is warmed
# by the rex-binary fix — that fix owns the cache path and its network guards.

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)
pack_dir=$(CDPATH= cd -- "$script_dir/../.." && pwd -P)
pack_toml=$pack_dir/pack.toml

pretag_die() {
  echo "rex-pretag-labels: $1" >&2
  exit 2
}

pretag_provider=
pretag_command=
pretag_version=
if [ -r "$pack_toml" ]; then
  pretag_command=$(
    awk -F'"' '
      /^[[:space:]]*\[runtimes[^]]*rex[^]]*\][[:space:]]*$/ { in_section = 1; next }
      /^[[:space:]]*\[/ { in_section = 0 }
      in_section && /^[[:space:]]*command[[:space:]]*=/ { print $2; exit }
    ' "$pack_toml"
  )
  pretag_version=$(
    awk -F'"' '
      /^[[:space:]]*\[pack\][[:space:]]*$/ { in_pack = 1; next }
      /^[[:space:]]*\[/ { in_pack = 0 }
      in_pack && /^[[:space:]]*version[[:space:]]*=/ { print $2; exit }
    ' "$pack_toml"
  )
fi
[ -n "$pretag_command" ] || pretag_command=gc-runtime-rex

# resolve_pretag_provider <check|fix>: a fix may warm a cold cache; a check
# only reports that the fix is the way to warm it.
resolve_pretag_provider() {
  _mode=$1
  _shim=
  case "$pretag_command" in
    /*) pretag_provider=$pretag_command ;;
    */*) pretag_provider=$pack_dir/$pretag_command; _shim=1 ;;
    *) pretag_provider=$(command -v "$pretag_command" 2>/dev/null || true) ;;
  esac
  if [ -n "$_shim" ]; then
    [ -n "$pretag_version" ] || pretag_die "pack.toml declares no [pack] version, so the provider cache path cannot be computed; repair the pack first"
    [ -r "$pack_dir/bin/_lib.sh" ] || pretag_die "bin/_lib.sh is missing from the pack; repair the pack first"
    . "$pack_dir/bin/_lib.sh"
    _bin_dir=$(gc_runtime_bin_dir "$pretag_version") || pretag_die "no provider binary resolves for this platform and pack version $pretag_version"
    pretag_provider=$_bin_dir/gc-runtime-rex
    if [ ! -x "$pretag_provider" ]; then
      if [ "$_mode" = fix ]; then
        sh "$pack_dir/doctor/rex-binary/fix.sh" || pretag_die "the provider cache could not be warmed; see the message above"
        [ -x "$pretag_provider" ] || pretag_die "the provider cache is still empty at $pretag_provider"
      else
        pretag_die "the provider is not installed at $pretag_provider; run \`gc doctor --fix\` once to install it"
      fi
    fi
  fi
  [ -n "$pretag_provider" ] || pretag_die "\`$pretag_command\` is not on PATH; install the provider (for example \`sh $pack_dir/install.sh\`)"
  [ -x "$pretag_provider" ] || pretag_die "$pretag_provider is not executable; reinstall the provider"
}
