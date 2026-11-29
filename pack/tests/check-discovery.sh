#!/bin/sh
# Guard for `gc rex discovery`.
#
# discovery reads <pack>/commands/ and prints one JSON record listing every
# command that carries a ui.toml. This builds a scratch pack and asserts the
# shape the UI parses: an opt-in command is listed with its title, icon and
# words; a command without ui.toml is not; a nested command's words are its
# path parts.
#
# Usage: sh pack/tests/check-discovery.sh
# Exits non-zero with a one-line reason on the first failed assertion.
set -eu

repo=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
run=$repo/pack/commands/discovery/run.sh

fail() {
	echo "check-discovery: $*" >&2
	exit 1
}

[ -f "$run" ] || fail "pack/commands/discovery/run.sh does not exist"

work=$(mktemp -d "${TMPDIR:-/tmp}/check-discovery.XXXXXX")
trap 'rm -rf "$work"' EXIT

pack=$work/pack
mkdir -p "$pack/commands/hello-world" "$pack/commands/status-update" "$pack/commands/repo/sync"

printf '#!/bin/sh\n' >"$pack/commands/hello-world/run.sh"
printf 'description = "Print a greeting."\n' >"$pack/commands/hello-world/command.toml"
printf 'title = "Hello World"\nicon = "terminal"\n' >"$pack/commands/hello-world/ui.toml"

printf '#!/bin/sh\n' >"$pack/commands/status-update/run.sh"
printf 'description = "Update status."\n' >"$pack/commands/status-update/command.toml"

printf '#!/bin/sh\n' >"$pack/commands/repo/sync/run.sh"
printf 'title = "Sync"\n' >"$pack/commands/repo/sync/ui.toml"

got=$(GC_PACK_DIR="$pack" sh "$run")

python3 - "$got" <<'PY' || fail "discovery output did not match the expected shape"
import json, sys
data = json.loads(sys.argv[1])
assert data["ok"] is True, data
by_id = {c["id"]: c for c in data["commands"]}
assert set(by_id) == {"hello-world", "repo-sync"}, by_id

hello = by_id["hello-world"]
assert hello["title"] == "Hello World", hello
assert hello["icon"] == "terminal", hello
assert hello["description"] == "Print a greeting.", hello
assert hello["words"] == ["hello-world"], hello

sync = by_id["repo-sync"]
assert sync["title"] == "Sync", sync
assert sync["words"] == ["repo", "sync"], sync
assert sync["icon"] == "terminal", sync
PY

# The pack's own commands. hello-world is the reference entry: a directory
# with run.sh, command.toml and ui.toml. status-dashboard follows that model,
# and the v2-suffixed name it replaced must be gone.
got=$(sh "$run")

python3 - "$got" <<'PY' || fail "the pack's own discovery output did not match the expected shape"
import json, sys
data = json.loads(sys.argv[1])
assert data["ok"] is True, data
by_id = {c["id"]: c for c in data["commands"]}

hello = by_id.get("hello-world")
assert hello is not None, sorted(by_id)
assert hello["words"] == ["hello-world"], hello

dash = by_id.get("status-dashboard")
assert dash is not None, sorted(by_id)
assert dash["title"] == "Status Dashboard", dash
assert dash["icon"] == "clock", dash
assert dash["words"] == ["status-dashboard"], dash
assert dash["description"], dash

assert "status-update-v2" not in by_id, sorted(by_id)
PY

echo "check-discovery: discovery lists ui.toml commands with the expected shape"
