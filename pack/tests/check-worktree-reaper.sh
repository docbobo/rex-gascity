#!/bin/sh
# Fixture test for scripts/worktree-reaper.sh. It builds a throwaway repository
# with one worktree per proof mode and per keep reason, stubs gc and gh from
# files, and checks the dry-run plan, the JSON output without gh evidence, and
# that --apply removes only the proven clean worktrees.
#
# Usage: sh pack/tests/check-worktree-reaper.sh
# Skips with exit 0 when jq or git is not on PATH.
set -eu

repo=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
reaper=$repo/scripts/worktree-reaper.sh

command -v jq >/dev/null 2>&1 || {
  echo "check-worktree-reaper: skip: jq is not on PATH"
  exit 0
}
command -v git >/dev/null 2>&1 || {
  echo "check-worktree-reaper: skip: git is not on PATH"
  exit 0
}
[ -f "$reaper" ] || {
  echo "check-worktree-reaper: missing $reaper" >&2
  exit 1
}

fail() {
  echo "check-worktree-reaper: $*" >&2
  exit 1
}

tmp=$(mktemp -d "${TMPDIR:-/tmp}/check-worktree-reaper.XXXXXX")
trap 'rm -rf "$tmp"' EXIT INT TERM
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null GIT_TERMINAL_PROMPT=0

git_() {
  git -c user.name=check -c user.email=check@example.invalid -c commit.gpgsign=false "$@"
}
commit() {
  git_ -C "$1" add -A
  git_ -C "$1" commit -q -m "$2"
}

work=$tmp/repo
mkdir -p "$work"
git_ -C "$work" init -q -b main
git_ -C "$work" remote add origin https://github.com/acme/widgets.git

printf 'worktrees/\n' >"$work/.gitignore"
printf 'base\n' >"$work/base.txt"
printf 'doc1 old\n' >"$work/doc1.md"
printf 'doc2 old\n' >"$work/doc2.md"
printf 'f old\n' >"$work/f.txt"
printf 'g old\n' >"$work/g.txt"
printf 'h old\n' >"$work/h.txt"
commit "$work" base
base=$(git -C "$work" rev-parse HEAD)
git_ -C "$work" update-ref refs/remotes/origin/main "$base"

add_wt() { # add_wt NAME BRANCH
  git_ -C "$work" worktree add -q -b "$2" "$work/worktrees/$1" "$base"
}

# ancestor: worktree sits at the base commit, bead closed.
add_wt gcrex-anc gcrex-anc/branch

# bead-open: same placement, bead still open.
add_wt gcrex-open gcrex-open/branch

# dirty: same placement, bead closed, untracked file in the worktree.
add_wt gcrex-dirty gcrex-dirty/branch
printf 'leftover\n' >"$work/worktrees/gcrex-dirty/untracked.txt"

# no-bead: same placement, no bead record for the name.
add_wt nobead ad-hoc/branch

# locked: same placement, bead closed, worktree locked.
add_wt gcrex-locked gcrex-locked/branch
git_ -C "$work" worktree lock "$work/worktrees/gcrex-locked"

# bead resolved through metadata.work_dir rather than the worktree name.
add_wt ad-hoc-dir ad-hoc-dir/branch

# outside the repo worktrees/ directory: must never be considered.
git_ -C "$work" worktree add -q -b gcrex-outside/branch "$tmp/outside" "$base"

# cherry: the worktree commit is cherry-picked onto main under a new sha.
add_wt gcrex-cherry gcrex-cherry/branch
printf 'cherry new\n' >"$work/worktrees/gcrex-cherry/doc1.md"
commit "$work/worktrees/gcrex-cherry" 'cherry change'
git_ -C "$work" cherry-pick "$(git -C "$work/worktrees/gcrex-cherry" rev-parse HEAD)" >/dev/null
git_ -C "$work" commit -q --amend -m "cherry change landed"

# content: two worktree commits, landed on main as one squash commit.
add_wt gcrex-content gcrex-content/branch
printf 'doc2 new\n' >"$work/worktrees/gcrex-content/doc2.md"
commit "$work/worktrees/gcrex-content" 'content one'
printf 'f new\n' >"$work/worktrees/gcrex-content/f.txt"
commit "$work/worktrees/gcrex-content" 'content two'
git_ -C "$work" diff --no-renames "$base" "$(git -C "$work/worktrees/gcrex-content" rev-parse HEAD)" | git_ -C "$work" apply
commit "$work" 'squash content'

# pr-branch: unmerged commit on a branch with a merged PR of the same name.
add_wt gcrex-prbranch gcrex-prbranch/branch
printf 'prbranch new\n' >"$work/worktrees/gcrex-prbranch/h.txt"
commit "$work/worktrees/gcrex-prbranch" 'prbranch change'
prbranch_sha=$(git -C "$work/worktrees/gcrex-prbranch" rev-parse HEAD)

# pr-bead: detached worktree whose bead id appears in a merged PR head branch.
git_ -C "$work" worktree add -q -b gcrex-prbead/work "$tmp/scratch-prbead" "$base"
printf 'prbead new\n' >"$tmp/scratch-prbead/g.txt"
commit "$tmp/scratch-prbead" 'prbead change'
prbead_sha=$(git -C "$tmp/scratch-prbead" rev-parse HEAD)
git_ -C "$work" worktree add -q --detach "$work/worktrees/gcrex-prbead" "$prbead_sha"
git_ -C "$work" worktree remove "$tmp/scratch-prbead"
git_ -C "$work" branch -q -D gcrex-prbead/work

# pr-recorded: the bead metadata records a merged PR URL; the branch is generic.
add_wt gcrex-prurl generic/branch
printf 'prurl new\n' >"$work/worktrees/gcrex-prurl/u.txt"
commit "$work/worktrees/gcrex-prurl" 'prurl change'
prurl_sha=$(git -C "$work/worktrees/gcrex-prurl" rev-parse HEAD)

# unproven: closed bead, unmerged commit, no merged PR evidence.
add_wt gcrex-unproven gcrex-unproven/branch
printf 'unproven new\n' >"$work/worktrees/gcrex-unproven/z.txt"
commit "$work/worktrees/gcrex-unproven" 'unproven change'

# cited-closed: bead records a PR URL that never merged.
add_wt gcrex-cited-closed gcrex-cited-closed/branch
printf 'cited new\n' >"$work/worktrees/gcrex-cited-closed/cited.txt"
commit "$work/worktrees/gcrex-cited-closed" 'cited change'

git_ -C "$work" update-ref refs/remotes/origin/main main
work_real=$(CDPATH= cd -- "$work" && pwd -P)

cat >"$tmp/beads.json" <<EOF
[
 {"id":"gcrex-anc","status":"closed","metadata":{}},
 {"id":"gcrex-open","status":"open","metadata":{}},
 {"id":"gcrex-dirty","status":"closed","metadata":{}},
 {"id":"gcrex-locked","status":"closed","metadata":{}},
 {"id":"gcrex-cherry","status":"closed","metadata":{}},
 {"id":"gcrex-content","status":"closed","metadata":{}},
 {"id":"gcrex-prbranch","status":"closed","metadata":{}},
 {"id":"gcrex-prbead","status":"closed","metadata":{}},
 {"id":"gcrex-prurl","status":"closed","metadata":{"gc.pr_url":"https://github.com/acme/widgets/pull/103"}},
 {"id":"gcrex-unproven","status":"closed","metadata":{}},
 {"id":"gcrex-cited-closed","status":"closed","metadata":{"gc.pr_url":"https://github.com/acme/widgets/pull/104"}},
 {"id":"gcrex-bydir","status":"closed","metadata":{"work_dir":"$work_real/worktrees/ad-hoc-dir"}},
 {"id":"gcrex-outside","status":"closed","metadata":{}}
]
EOF

cat >"$tmp/prs.json" <<EOF
[
 {"number":101,"headRefName":"gcrex-prbranch/branch","headRefOid":"$prbranch_sha"},
 {"number":102,"headRefName":"fix/gcrex-prbead-thing","headRefOid":"$prbead_sha"},
 {"number":103,"headRefName":"other/branch","headRefOid":"$prurl_sha"}
]
EOF

bin=$tmp/bin
mkdir -p "$bin"
printf '#!/bin/sh\ncat "$FIXTURE_BEADS"\n' >"$bin/gc"
printf '#!/bin/sh\ncat "$FIXTURE_PRS"\n' >"$bin/gh"
chmod +x "$bin/gc" "$bin/gh"
FIXTURE_BEADS=$tmp/beads.json
FIXTURE_PRS=$tmp/prs.json
export FIXTURE_BEADS FIXTURE_PRS
PATH=$bin:$PATH
export PATH

expect_row() { # expect_row OUTPUT ACTION WORKTREE BEAD LABEL
  got=$(printf '%s\n' "$1" | awk -v w="$3" '$2 == w { print $1 "|" $3 "|" $4 }')
  want="$2|$4|$5"
  [ "$got" = "$want" ] || fail "row for $3: want $want, got ${got:-<missing>}"
}

out=$(sh "$reaper" --repo "$work") || fail "dry run failed"
expect_row "$out" would-remove worktrees/gcrex-anc gcrex-anc ancestor
expect_row "$out" would-remove worktrees/gcrex-cherry gcrex-cherry cherry
expect_row "$out" would-remove worktrees/gcrex-content gcrex-content content
expect_row "$out" would-remove worktrees/gcrex-prbranch gcrex-prbranch 'pr-branch:#101'
expect_row "$out" would-remove worktrees/gcrex-prbead gcrex-prbead 'pr-bead:#102'
expect_row "$out" would-remove worktrees/gcrex-prurl gcrex-prurl 'pr-recorded:#103'
expect_row "$out" would-remove worktrees/ad-hoc-dir gcrex-bydir ancestor
expect_row "$out" keep worktrees/gcrex-unproven gcrex-unproven unproven
expect_row "$out" keep worktrees/gcrex-open gcrex-open bead-open:open
expect_row "$out" keep worktrees/gcrex-dirty gcrex-dirty dirty
expect_row "$out" keep worktrees/nobead - no-bead
expect_row "$out" keep worktrees/gcrex-locked gcrex-locked locked
expect_row "$out" keep worktrees/gcrex-cited-closed gcrex-cited-closed unproven
printf '%s\n' "$out" | grep -q 'gcrex-outside' && fail "considered a worktree outside worktrees/"
[ -d "$work/worktrees/gcrex-anc" ] || fail "dry run removed gcrex-anc"

jout=$(sh "$reaper" --repo "$work" --json --no-gh) || fail "json --no-gh run failed"
printf '%s' "$jout" | jq -e 'type == "array"' >/dev/null || fail "json output is not an array"
printf '%s' "$jout" | jq -e '.[] | select(.worktree == "worktrees/gcrex-anc" and .action == "would-remove" and .proof == "ancestor")' >/dev/null ||
  fail "json --no-gh lost the ancestor proof"
printf '%s' "$jout" | jq -e '.[] | select(.worktree == "worktrees/gcrex-prbranch" and .action == "keep" and .reason == "unproven")' >/dev/null ||
  fail "json --no-gh kept PR evidence"

aout=$(sh "$reaper" --repo "$work" --apply) || fail "apply run failed"
for n in gcrex-anc gcrex-cherry gcrex-content gcrex-prbranch gcrex-prbead gcrex-prurl ad-hoc-dir; do
  [ -d "$work/worktrees/$n" ] && fail "--apply did not remove $n"
  printf '%s\n' "$aout" | grep -q "^removed.*worktrees/$n " || fail "--apply did not report removed for $n"
done
for n in gcrex-unproven gcrex-open gcrex-dirty gcrex-locked nobead gcrex-cited-closed; do
  [ -d "$work/worktrees/$n" ] || fail "--apply removed $n"
done
[ -d "$tmp/outside" ] || fail "--apply removed the worktree outside worktrees/"

echo "check-worktree-reaper: ok"
