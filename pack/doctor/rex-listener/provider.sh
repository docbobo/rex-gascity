# Shared by run.sh and fix.sh: resolve the provider binary that carries the
# listener doctor. Sets `listener_provider`.
#
# All listener behavior lives in the binary (`gc-runtime-rex listener --doctor
# [--dry-run|--fix]`); this file only decides which binary to run. The pack.toml
# parse and the command-to-path rules come from bin/_lib.sh, so there is one
# copy of each.

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)
pack_dir=$(CDPATH= cd -- "$script_dir/../.." && pwd -P)

listener_die() {
  echo "rex-listener: $1" >&2
  exit 2
}

[ -r "$pack_dir/bin/_lib.sh" ] || listener_die "bin/_lib.sh is missing from the pack; repair the pack first"
. "$pack_dir/bin/_lib.sh"

# resolve_listener_provider <check|fix>: a fix may warm a cold cache; a check
# only reports that the fix is the way to warm it.
resolve_listener_provider() {
  _mode=$1
  _command=$(gc_runtime_command "$pack_dir")
  [ -n "$_command" ] || _command=gc-runtime-rex
  case "$_command" in
    /*)
      listener_provider=$_command
      ;;
    */*)
      _version=$(gc_pack_version "$pack_dir")
      [ -n "$_version" ] || listener_die "pack.toml declares no [pack] version, so the provider cache path cannot be computed; repair the pack first"
      _bin_dir=$(gc_runtime_bin_dir "$_version") || listener_die "no provider binary resolves for this platform and pack version $_version"
      listener_provider=$_bin_dir/gc-runtime-rex
      if [ ! -x "$listener_provider" ]; then
        if [ "$_mode" = fix ]; then
          sh "$pack_dir/doctor/rex-binary/fix.sh" || listener_die "the provider cache could not be warmed; see the message above"
          [ -x "$listener_provider" ] || listener_die "the provider cache is still empty at $listener_provider"
        else
          listener_die "the provider is not installed at $listener_provider; run \`gc doctor --fix\` once to install it"
        fi
      fi
      ;;
    *)
      listener_provider=$(gc_provider_path "$pack_dir" "$_command") || listener_provider=
      ;;
  esac
  [ -n "$listener_provider" ] || listener_die "\`$_command\` is not on PATH; install the provider (for example \`sh $pack_dir/install.sh\`)"
  [ -x "$listener_provider" ] || listener_die "$listener_provider is not executable; reinstall the provider"
}
