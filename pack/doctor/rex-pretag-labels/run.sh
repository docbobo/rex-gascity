#!/bin/sh
# gc doctor check: nothing still carries a pre-tag label.
#
# Older builds wrote "gc:<city>" session labels, "Rig: <rig>" tab labels and
# untagged "<agent> (<identity>)" pane labels into live Rex state and into the
# binding records under the city state dir, and some also kept that state in a
# fallback directory spelling. The tagged labels ([city] / [rig] / [agent]) are
# canonical now. This check asks the runtime provider what would change, using
# the provider's own `pretag-migrate --dry-run` op, which is also what
# `gc doctor --fix` runs for real.
#
# It is a warning (exit 1), not an error: a pre-tag label renders oddly, but
# the city still works, and the fix is a one-time relabel. It never renames a
# label, rewrites a record, or merges a state dir.
#
# Pack doctor protocol: exit 0 OK, 1 warning, 2 error; the first stdout line
# is the message and later lines are details. Read-only: it probes the *cached*
# provider binary and never execs the self-installing shim, which downloads.
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)
pack_dir=$(CDPATH= cd -- "$script_dir/../.." && pwd -P)
pack_toml=$pack_dir/pack.toml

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

# Resolve the provider. A pack-relative command is the shipped self-installing
# shim: probe its cached binary instead, because exec'ing the shim on a cold
# cache downloads and this check must not. A bare name resolves through PATH; an
# absolute path is used as given.
provider=
shim=
case "$command_name" in
  /*) provider=$command_name ;;
  */*) provider=$pack_dir/$command_name; shim=1 ;;
  *) provider=$(command -v "$command_name" 2>/dev/null || true) ;;
esac

if [ -n "$shim" ]; then
  if [ -z "$declared_version" ]; then
    echo "the pre-tag label check cannot locate the provider cache"
    echo "pack.toml declares no [pack] version, so the shim cache path cannot be computed"
    echo "Restore the pack files (for example \`gc import install\`): this check needs the declared version to find the cached provider."
    exit 2
  fi
  if [ ! -r "$pack_dir/bin/_lib.sh" ]; then
    echo "the pre-tag label check cannot locate the provider cache"
    echo "the shim cache helper \`bin/_lib.sh\` is missing"
    echo "Restore the pack files (for example \`gc import install\`)."
    exit 2
  fi
  . "$pack_dir/bin/_lib.sh"
  if ! bin_dir=$(gc_runtime_bin_dir "$declared_version" 2>/dev/null); then
    echo "the pre-tag label check cannot locate the provider cache"
    echo "no provider binary resolves for this platform and pack version $declared_version"
    echo "Run \`gc doctor --fix\` to install the provider."
    exit 2
  fi
  provider=$bin_dir/gc-runtime-rex
  if [ ! -x "$provider" ]; then
    echo "the rex runtime provider is not installed, so pre-tag labels cannot be checked"
    echo "no cached provider at $provider"
    echo "Run \`gc doctor --fix\` to install it, then run this check again."
    exit 1
  fi
fi

if [ -z "$provider" ]; then
  echo "the rex runtime provider is not installed, so pre-tag labels cannot be checked"
  echo "\`$command_name\` is not on PATH"
  echo "Install the provider (for example \`sh $pack_dir/install.sh\`) or point the pack's runtime command at the shipped shim \`bin/gc-runtime-rex\`."
  exit 2
fi
if [ ! -x "$provider" ]; then
  echo "the rex runtime provider is not executable, so pre-tag labels cannot be checked"
  echo "$provider is not executable"
  echo "Reinstall it with \`gc doctor --fix\` or \`sh $pack_dir/install.sh\`."
  exit 2
fi

report=$("$provider" pretag-migrate --dry-run 2>&1) || {
  echo "the pre-tag label check failed"
  printf '%s\n' "$report"
  echo "The provider could not read the city state. Run \`gc doctor\` for the provider check, or \`git checkout -- pack\` if the pack files were edited."
  exit 2
}

# json_list <key>: the string elements of a one-line JSON array field.
json_list() {
  printf '%s\n' "$report" |
    sed -n "s/.*\"$1\":\[\([^]]*\)\].*/\1/p" |
    tr ',' '\n' | tr -d '"'
}

# The provider's report is one JSON line: {"mode","rex","pending","dirs",
# "sessions","windows","blocks","records","manual"}.
case $report in
  *'"pending":false'*)
    echo "no pre-tag labels or state directories remain"
    echo "sessions, tabs, panes and binding records all carry the tagged labels"
    exit 0
    ;;
  *'"pending":true'*) ;;
  *)
    echo "the pre-tag label check returned an unreadable report"
    printf '%s\n' "$report"
    echo "This is a provider or pack version mismatch. Run \`gc doctor\` for the provider check."
    exit 2
    ;;
esac

detail_lines=
for key in dirs sessions windows blocks records; do
  values=$(json_list "$key")
  [ -n "$values" ] || continue
  detail_lines="$detail_lines$(printf '%s: %s' "$key" "$(printf '%s' "$values" | tr '\n' ' ')")\n"
done

if printf '%s' "$report" | grep -q '"rex":"unavailable"'; then
  echo "pre-tag state remains and the Rex server is unreachable"
  printf '%b' "$detail_lines"
  printf '%s\n' "$report" |
    sed -n 's/.*"manual":\[\(.*\)\].*/\1/p' |
    sed 's/","/\
/g' | sed 's/^"//; s/"$//' | sed '/^$/d'
  echo "Run \`gc doctor --fix\` once Rex is reachable: the state directories can be merged now, but the live labels need Rex, or relabel them by hand in the Rex app."
  exit 1
fi

echo "pre-tag labels remain in the Rex session and in the city's binding records"
printf '%b' "$detail_lines"
printf '%s\n' "$report" |
  sed -n 's/.*"manual":\[\(.*\)\].*/\1/p' |
  sed 's/","/\
/g' | sed 's/^"//; s/"$//' | sed '/^$/d'
echo "Run \`gc doctor --fix --check rex-gascity-runtime:rex-pretag-labels\` to convert them once. A conversion cannot be undone, so it is not automatic."
exit 1
