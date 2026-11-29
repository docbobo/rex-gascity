# Shared by run.sh and fix.sh: resolve the provider binary that carries the
# migration. Sets `migration_provider`.
#
# All migration behavior lives in the binary (`gc-runtime-rex migrate
# --doctor [--dry-run]`); this file only decides which binary to run. The
# pack.toml parse and the command-to-path rules come from bin/_lib.sh, so there
# is one copy of each. A pack-relative command resolves through the version
# cache, which is warmed by the rex-binary fix — that fix owns the cache path
# and its network guards.

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)
pack_dir=$(CDPATH= cd -- "$script_dir/../.." && pwd -P)

migration_die() {
  echo "rex-state-migrations: $1" >&2
  exit 2
}

[ -r "$pack_dir/bin/_lib.sh" ] || migration_die "bin/_lib.sh is missing from the pack; repair the pack first"
. "$pack_dir/bin/_lib.sh"

# resolve_migration_provider <check|fix>: a fix may warm a cold cache; a check
# only reports that the fix is the way to warm it.
resolve_migration_provider() {
  _mode=$1
  _command=$(gc_runtime_command "$pack_dir")
  [ -n "$_command" ] || _command=gc-runtime-rex
  case "$_command" in
    /*)
      migration_provider=$_command
      ;;
    */*)
      _version=$(gc_pack_version "$pack_dir")
      [ -n "$_version" ] || migration_die "pack.toml declares no [pack] version, so the provider cache path cannot be computed; repair the pack first"
      _bin_dir=$(gc_runtime_bin_dir "$_version") || migration_die "no provider binary resolves for this platform and pack version $_version"
      migration_provider=$_bin_dir/gc-runtime-rex
      if [ ! -x "$migration_provider" ]; then
        if [ "$_mode" = fix ]; then
          sh "$pack_dir/doctor/rex-binary/fix.sh" || migration_die "the provider cache could not be warmed; see the message above"
          [ -x "$migration_provider" ] || migration_die "the provider cache is still empty at $migration_provider"
        else
          migration_die "the provider is not installed at $migration_provider; run \`gc doctor --fix\` once to install it"
        fi
      fi
      ;;
    *)
      migration_provider=$(gc_provider_path "$pack_dir" "$_command") || migration_provider=
      ;;
  esac
  [ -n "$migration_provider" ] || migration_die "\`$_command\` is not on PATH; install the provider (for example \`sh $pack_dir/install.sh\`)"
  [ -x "$migration_provider" ] || migration_die "$migration_provider is not executable; reinstall the provider"
}
