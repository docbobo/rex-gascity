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
mkdir -p "$pack/commands/hello-world" "$pack/commands/status-update" \
	"$pack/commands/repo/sync" "$pack/commands/noted" "$pack/commands/quoted" \
	"$pack/commands/dangling"

printf '#!/bin/sh\n' >"$pack/commands/hello-world/run.sh"
printf 'description = "Print a greeting."\n' >"$pack/commands/hello-world/command.toml"
printf 'title = "Hello World"\nicon = "terminal"\n' >"$pack/commands/hello-world/ui.toml"

printf '#!/bin/sh\n' >"$pack/commands/status-update/run.sh"
printf 'description = "Update status."\n' >"$pack/commands/status-update/command.toml"

printf '#!/bin/sh\n' >"$pack/commands/repo/sync/run.sh"
printf 'title = "Sync"\n' >"$pack/commands/repo/sync/ui.toml"

# An inline comment is not part of the value, and a ui.toml description wins
# over the one in command.toml.
printf '#!/bin/sh\n' >"$pack/commands/noted/run.sh"
printf 'description = "From command.toml"\n' >"$pack/commands/noted/command.toml"
printf 'title = "Noted #1" # the comment stays out\nicon = "gear"\ndescription = "From ui.toml"\n' \
	>"$pack/commands/noted/ui.toml"

# An escaped quotation mark is part of the value, not its end.
printf '#!/bin/sh\n' >"$pack/commands/quoted/run.sh"
printf 'title = "Say \\"hi\\""\n' >"$pack/commands/quoted/ui.toml"

# A title that is there but is not a plain TOML string takes no directory
# fallback: the file stated a title, so the directory name is not one.
printf '#!/bin/sh\n' >"$pack/commands/dangling/run.sh"
printf 'description = "From command.toml"\n' >"$pack/commands/dangling/command.toml"
printf 'title = """Multi line"""\n' >"$pack/commands/dangling/ui.toml"

got=$(GC_PACK_DIR="$pack" sh "$run")

python3 - "$got" <<'PY' || fail "discovery output did not match the expected shape"
import json, sys
data = json.loads(sys.argv[1])
assert data["ok"] is True, data
by_id = {c["id"]: c for c in data["commands"]}
assert set(by_id) == {
    "hello-world", "repo-sync", "noted", "quoted", "dangling"
}, by_id

hello = by_id["hello-world"]
assert hello["title"] == "Hello World", hello
assert hello["icon"] == "terminal", hello
assert hello["description"] == "Print a greeting.", hello
assert hello["words"] == ["hello-world"], hello

sync = by_id["repo-sync"]
assert sync["title"] == "Sync", sync
assert sync["words"] == ["repo", "sync"], sync
assert sync["icon"] == "terminal", sync
assert sync["description"] == "", sync

noted = by_id["noted"]
assert noted["title"] == "Noted #1", noted
assert noted["icon"] == "gear", noted
assert noted["description"] == "From ui.toml", noted

quoted = by_id["quoted"]
assert quoted["title"] == 'Say "hi"', quoted
assert quoted["icon"] == "terminal", quoted

# Present but unparsable: no directory-derived title, but command.toml still
# carries the description.
dangling = by_id["dangling"]
assert dangling["title"] == "", dangling
assert dangling["description"] == "From command.toml", dangling
PY

# A pack directory with spaces keeps every path whole.
spaced="$work/pack with spaces"
mkdir -p "$spaced/commands/repo/sync"
printf '#!/bin/sh\n' >"$spaced/commands/repo/sync/run.sh"
printf 'title = "Sync"\n' >"$spaced/commands/repo/sync/ui.toml"

got=$(GC_PACK_DIR="$spaced" sh "$run")

python3 - "$got" <<'PY' || fail "a pack directory with spaces lost a path"
import json, sys
data = json.loads(sys.argv[1])
by_id = {c["id"]: c for c in data["commands"]}
assert set(by_id) == {"repo-sync"}, by_id
assert by_id["repo-sync"]["words"] == ["repo", "sync"], by_id["repo-sync"]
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
