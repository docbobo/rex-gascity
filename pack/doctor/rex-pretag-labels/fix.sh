#!/bin/sh
# gc doctor --fix for rex-gascity-runtime:rex-pretag-labels. One-time
# conversion of the labels and state-dir spellings older builds wrote.
#
# The provider's `pretag-migrate` op merges a fallback state directory into the
# city's pinned one, renames the pre-tag session/tab/pane labels in live Rex
# state, and rewrites each binding record to match. It is all-or-nothing per
# record: if Rex cannot be reached, the record is left exactly as it was so a
# retry after Rex comes back can still find it; it is reported, not guessed at.
#
# A cold provider cache is warmed through the rex-binary fix, which owns the
# cache path and its network guards.
#
# Exit 0 when nothing pre-tag remains; non-zero with the remaining manual steps
# on stderr, which gc doctor prints on a failed fix.
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)
pack_dir=$(CDPATH= cd -- "$script_dir/../.." && pwd -P)
pack_toml=$pack_dir/pack.toml

die() {
  echo "rex-pretag-labels fix: $1" >&2
  exit 1
}

command_name=
declared_version=
if [ -r "$pack_toml" ]; then
  command_name=$(
    awk -F'"' '
      /^[[:space:]]*\[runtimes[^]]*rex[^]]*\][[:space:]]*$/ { in_section = 1; next }
      /^[[:space:]]*\[/ { in_section = 0 }
      in_section && /^[[:space:]]*command[[:space:]]*=/ { print $2; exit }
    ' "$pack_toml"
  )
  declared_version=$(
    awk -F'"' '
      /^[[:space:]]*\[pack\][[:space:]]*$/ { in_pack = 1; next }
      /^[[:space:]]*\[/ { in_pack = 0 }
      in_pack && /^[[:space:]]*version[[:space:]]*=/ { print $2; exit }
    ' "$pack_toml"
  )
fi
if [ -z "$command_name" ]; then
  command_name=gc-runtime-rex
fi

provider=
shim=
case "$command_name" in
  /*) provider=$command_name ;;
  */*) provider=$pack_dir/$command_name; shim=1 ;;
  *) provider=$(command -v "$command_name" 2>/dev/null || true) ;;
esac

if [ -n "$shim" ]; then
  [ -n "$declared_version" ] || die "pack.toml declares no [pack] version, so the provider cache path cannot be computed; repair the pack first"
  [ -r "$pack_dir/bin/_lib.sh" ] || die "bin/_lib.sh is missing from the pack; repair the pack first"
  . "$pack_dir/bin/_lib.sh"
  bin_dir=$(gc_runtime_bin_dir "$declared_version") || die "no provider binary resolves for this platform and pack version $declared_version"
  provider=$bin_dir/gc-runtime-rex
  if [ ! -x "$provider" ]; then
    # The rex-binary fix owns warming this cache: it computes the same path and
    # carries the sleep and deadline guards. It prints its own diagnosis.
    sh "$pack_dir/doctor/rex-binary/fix.sh" || die "the provider cache could not be warmed; see the message above"
    [ -x "$provider" ] || die "the provider cache is still empty at $provider"
  fi
fi

[ -n "$provider" ] || die "\`$command_name\` is not on PATH; install the provider (for example \`sh $pack_dir/install.sh\`)"
[ -x "$provider" ] || die "$provider is not executable; reinstall the provider"

report=$("$provider" pretag-migrate 2>&1) || {
  printf '%s\n' "$report" >&2
  die "the provider could not complete the conversion (see above); nothing was left half-renamed"
}

# json_list <key>: the string elements of a one-line JSON array field.
json_list() {
  printf '%s\n' "$report" |
    sed -n "s/.*\"$1\":\[\([^]]*\)\].*/\1/p" |
    tr ',' '\n' | tr -d '"'
}

manual_steps() {
  printf '%s\n' "$report" |
    sed -n 's/.*"manual":\[\(.*\)\].*/\1/p' |
    sed 's/","/\
/g' | sed 's/^"//; s/"$//' | sed '/^$/d'
}

case $report in
  *'"pending":false'*)
    summary=
    for key in dirs sessions windows blocks records; do
      values=$(json_list "$key")
      [ -n "$values" ] || continue
      summary="$summary $key=$(printf '%s' "$values" | tr '\n' ',' | sed 's/,$//')"
    done
    if [ -n "$summary" ]; then
      echo "converted pre-tag labels and state directories:$summary"
    else
      echo "nothing pre-tag remained; no label or record was changed"
    fi
    manual_steps >&2
    exit 0
    ;;
  *'"pending":true'*)
    manual_steps >&2
    if printf '%s' "$report" | grep -q '"rex":"unavailable"'; then
      die "the Rex server is unreachable, so live labels were not renamed and their binding records were left untouched; run this fix again once Rex is reachable"
    fi
    die "some records could not be converted; the manual steps above name what to relabel in the Rex app"
    ;;
  *)
    printf '%s\n' "$report" >&2
    die "the provider returned an unreadable report; this is a provider or pack version mismatch"
    ;;
esac
