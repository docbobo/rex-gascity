# Shared by run.sh: resolve the provider binary that carries the tab-rules
# doctor. Sets `tab_rules_provider`.
#
# All tab-rules behavior lives in the binary (`gc-runtime-rex tab-rules --doctor
# [--city <path>]`); this file only decides which binary to run. The pack.toml
# parse and the command-to-path rules come from bin/_lib.sh, so there is one
# copy of each. A pack-relative command resolves through the version cache,
# which is warmed by the rex-binary fix — that fix owns the cache path and its
# network guards.

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)
pack_dir=$(CDPATH= cd -- "$script_dir/../.." && pwd -P)

tab_rules_die() {
  echo "rex-tab-rules: $1" >&2
  exit 2
}

[ -r "$pack_dir/bin/_lib.sh" ] || tab_rules_die "bin/_lib.sh is missing from the pack; repair the pack first"
. "$pack_dir/bin/_lib.sh"

# resolve_tab_rules_provider: the check is read-only, so a cold cache is never
# warmed here; it only reports that the rex-binary fix is the way to warm it.
resolve_tab_rules_provider() {
  _command=$(gc_runtime_command "$pack_dir")
  [ -n "$_command" ] || _command=gc-runtime-rex
  case "$_command" in
    /*)
      tab_rules_provider=$_command
      ;;
    */*)
      _version=$(gc_pack_version "$pack_dir")
      [ -n "$_version" ] || tab_rules_die "pack.toml declares no [pack] version, so the provider cache path cannot be computed; repair the pack first"
      _bin_dir=$(gc_runtime_bin_dir "$_version") || tab_rules_die "no provider binary resolves for this platform and pack version $_version"
      tab_rules_provider=$_bin_dir/gc-runtime-rex
      if [ ! -x "$tab_rules_provider" ]; then
        tab_rules_die "the provider is not installed at $tab_rules_provider; run \`gc doctor --fix\` once to install it"
      fi
      ;;
    *)
      tab_rules_provider=$(gc_provider_path "$pack_dir" "$_command") || tab_rules_provider=
      ;;
  esac
  [ -n "$tab_rules_provider" ] || tab_rules_die "\`$_command\` is not on PATH; install the provider (for example \`sh $pack_dir/install.sh\`)"
  [ -x "$tab_rules_provider" ] || tab_rules_die "$tab_rules_provider is not executable; reinstall the provider"
}
