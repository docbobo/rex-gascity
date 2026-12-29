#!/bin/sh
# gc doctor check rex-gascity-runtime:rex-tab-rules.
#
# The provider loads the city's rex.toml with the same loader start uses
# (`gc-runtime-rex tab-rules --doctor`) and prints findings prefixed
# `rex-tab-rules:`. This script only resolves the binary and passes the doctor
# mode through, so one behavior lives in one place.
#
# The check is read-only: nothing it reports is auto-fixable, because a bad
# rex.toml belongs to the operator. There is no fix.sh.
#
# Exit 0 clean (absent file, or a valid file with no town-capture rule), 1
# warning when a rule ahead of the catch-all has no match.env.GC_RIG condition
# and so captures town starts (start still applies it), 2 when rex.toml fails to
# load with the same loader error start warns about, or the city root cannot be
# read or the provider cannot be resolved.
set -eu
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)
. "$script_dir/provider.sh"
resolve_tab_rules_provider
exec "$tab_rules_provider" tab-rules --doctor "$@"
