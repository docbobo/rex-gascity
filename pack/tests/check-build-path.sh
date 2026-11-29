#!/bin/sh
# Guard for the Makefile's build output path.
#
# A BIN_DIR containing a space must reach `go build -o` as one path. GNU make's
# $(abspath) splits its argument on whitespace, so `BIN_DIR='build output'`
# used to be rewritten into two absolute prefixes. The build then wrote outside
# the requested directory and still exited zero, leaving a caller with a stale
# or missing binary.
#
# This check runs the real Makefile in a scratch tree with a stub `go` that
# records its arguments and creates the `-o` output, so it needs make but not a
# Go toolchain.
#
# Usage: sh pack/tests/check-build-path.sh
# Exits non-zero with a one-line reason on the first failed assertion.
set -eu

repo=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
make=$(command -v make || true)
if [ -z "$make" ]; then
  # pack/tests/verify.sh also runs in a bare checkout. CI has make; a host
  # without it cannot exercise this seam.
  echo "check-build-path: skip: make is not on PATH"
  exit 0
fi

fail() {
  echo "check-build-path: $*" >&2
  exit 1
}

work=$(mktemp -d "${TMPDIR:-/tmp}/check-build-path.XXXXXX")
trap 'rm -rf "$work"' EXIT INT TERM
work=$(CDPATH= cd -- "$work" && pwd)

# A scratch tree keeps both cases out of the real checkout. The Makefile's only
# repo input is pack/pack.toml for the version stamp.
tree=$work/tree
mkdir -p "$tree/pack"
cp "$repo/Makefile" "$tree/Makefile"
cp "$repo/pack/pack.toml" "$tree/pack/pack.toml"

stub=$work/stub
mkdir -p "$stub"
cat > "$stub/go" <<'GO'
#!/bin/sh
# Stub go: record the arguments and create the -o output so the recipe can
# succeed without a toolchain.
out=
prev=
for arg in "$@"; do
  if [ "$prev" = "-o" ]; then out=$arg; fi
  prev=$arg
done
[ -n "$out" ] || { echo "stub go: no -o argument" >&2; exit 2; }
printf '%s\n' "$@" > "$FAKE_GO_ARGS"
dir=${out%/*}
[ "$dir" = "$out" ] && dir=.
mkdir -p "$dir" || exit 1
: > "$out"
GO
chmod +x "$stub/go"

# Absolute BIN_DIR with a space: an absolute override is used as one path.
abs="$work/abs output"
PATH="$stub:$PATH" FAKE_GO_ARGS="$work/abs.args" \
  "$make" -C "$tree" BIN_DIR="$abs" build >/dev/null ||
  fail "make build failed for an absolute BIN_DIR with a space"
[ -f "$abs/gc-runtime-rex" ] ||
  fail "make did not write $abs/gc-runtime-rex"

# Relative BIN_DIR with a space: it resolves against the checkout root.
PATH="$stub:$PATH" FAKE_GO_ARGS="$work/rel.args" \
  "$make" -C "$tree" BIN_DIR='build output' build >/dev/null ||
  fail "make build failed for a relative BIN_DIR with a space"
[ -f "$tree/build output/gc-runtime-rex" ] ||
  fail "make did not write $tree/build output/gc-runtime-rex"

echo "check-build-path: ok"
