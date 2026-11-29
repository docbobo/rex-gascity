#!/bin/sh
# pack/commands/ui/run.sh against a fake `gc-runtime-rex`.
#
# The fake records its argv (one word per line) and exits with UI_FAKE_EXIT.
# The cases prove run.sh hands every word to `ui` unchanged and passes the exit
# code through, and that the GC_PACK_DIR guard names what is missing.
#
# Usage: sh pack/tests/check-ui-command.sh
# Exits non-zero with a one-line reason on the first failed assertion.
set -eu

repo=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd -P)
cmd=$repo/pack/commands/ui/run.sh
work=$(mktemp -d "${TMPDIR:-/tmp}/check-ui-command.XXXXXX")
trap 'rm -rf "$work"' EXIT HUP INT TERM

fail() {
  echo "check-ui-command: $*" >&2
  exit 1
}

pack=$work/pack
argv=$work/argv
mkdir -p "$pack/bin"
cat > "$pack/bin/gc-runtime-rex" <<'FAKE'
#!/bin/sh
for word in "$@"; do printf '%s\n' "$word"; done > "$UI_FAKE_ARGV"
exit "${UI_FAKE_EXIT:-0}"
FAKE
chmod +x "$pack/bin/gc-runtime-rex"

# run <args...>: runs run.sh with the fake pack. Its status lands in $code,
# stderr in $work/err, stdout in $work/out, and the fake's argv in $argv.
run() {
  rm -f "$argv"
  code=0
  GC_PACK_DIR=$pack UI_FAKE_ARGV=$argv sh "$cmd" "$@" > "$work/out" 2> "$work/err" || code=$?
}

# --- the JSON contract schema ships and is valid JSON ------------------------
# gc declares JSON support for `gc rex ui --json` from this file; without it,
# GC_JSON_CONTRACT_STRICT=1 refuses --json with json_unsupported.
schema=$repo/pack/commands/ui/schemas/result.schema.json
[ -f "$schema" ] || fail "schemas/result.schema.json is missing; gc would refuse --json"
python=$(command -v python3) || fail "python3 not on PATH"
"$python" - "$schema" <<'PY' || fail "schemas/result.schema.json is not valid JSON"
import json, sys
with open(sys.argv[1], encoding="utf-8") as fh:
    json.load(fh)
PY

# --- protocol --json reaches the backend as ui protocol --json --------------

run protocol --json
[ "$code" -eq 0 ] || fail "protocol --json: exit $code, want 0 ($(cat "$work/err"))"
want=$(printf 'ui\nprotocol\n--json')
got=$(cat "$argv" 2>/dev/null || true)
[ "$got" = "$want" ] || fail "protocol --json: argv $(printf '%s' "$got" | tr '\n' ' '), want $(printf '%s' "$want" | tr '\n' ' ')"

# --- the exit code is passed through unchanged -------------------------------

UI_FAKE_EXIT=7 run actions --json
[ "$code" -eq 7 ] || fail "actions --json with backend exit 7: exit $code, want 7"

# --- missing GC_PACK_DIR names the guard, not a bare path --------------------

code=0
env -u GC_PACK_DIR sh "$cmd" protocol > "$work/out" 2> "$work/err" || code=$?
[ "$code" -ne 0 ] || fail "without GC_PACK_DIR: exit 0, want a failure"
grep -qF -- 'GC_PACK_DIR' "$work/err" || fail "without GC_PACK_DIR: stderr lacks GC_PACK_DIR ($(cat "$work/err"))"
