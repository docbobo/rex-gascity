#!/bin/sh
# Reaper for per-bead worktrees under <repo>/worktrees.
#
# For every worktree under <repo>/worktrees/, resolve the bead, require a
# clean, unlocked worktree whose bead is closed, and remove it only when its
# work is proven shipped:
#
#   ancestor        HEAD is an ancestor of the main ref
#   cherry          every commit is patch-equivalent to one on the main ref
#                   (rebase merge)
#   content         every path the worktree changes has the same blob on the
#                   main ref (squash merge landed the same tree)
#   pr-branch:#N    a merged PR names the worktree branch or the bead's
#                   recorded work branch
#   pr-bead:#N      a merged PR head branch names the bead id
#   pr-recorded:#N  the bead's recorded PR URL (gc.pr_url or pr_url) is merged
#
# Unproven, dirty, open-bead and unresolvable worktrees are listed and kept.
# Dry-run by default.
#
#   scripts/worktree-reaper.sh                 # plan for this repo
#   scripts/worktree-reaper.sh --apply         # remove proven-shipped ones
#   scripts/worktree-reaper.sh --json          # machine-readable rows
#   scripts/worktree-reaper.sh --repo DIR      # another checkout
#   scripts/worktree-reaper.sh --no-gh         # git-only proofs
#   scripts/worktree-reaper.sh --main-ref REF  # mainline ref (default origin/main)
#
# Needs git, gc and jq. PR evidence needs gh for the origin repository.
set -eu

usage() {
  cat <<'EOF'
usage: worktree-reaper.sh [--repo DIR] [--apply] [--json] [--no-gh] [--main-ref REF]

Resolve the bead of each worktree under <repo>/worktrees/ and remove only the
clean, closed-bead worktrees whose work is proven shipped. Dry-run by default.

  --repo DIR       repository to inspect (default: this script's checkout)
  --apply          remove the proven-shipped worktrees (default: print the plan)
  --json           print one JSON array instead of the text table
  --no-gh          skip merged-PR evidence from gh
  --main-ref REF   mainline ref proving shipped work (default: origin/main)
EOF
}

repo=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
repo_real=$(CDPATH= cd -- "$repo" && pwd -P)
apply=0
json=0
use_gh=1
main_ref=origin/main

while [ $# -gt 0 ]; do
  case "$1" in
    --repo)
      [ $# -ge 2 ] || { echo "worktree-reaper: --repo needs a directory" >&2; exit 2; }
      repo=$(CDPATH= cd -- "$2" && pwd)
      repo_real=$(CDPATH= cd -- "$repo" && pwd -P)
      shift 2
      ;;
    --apply) apply=1; shift ;;
    --json) json=1; shift ;;
    --no-gh) use_gh=0; shift ;;
    --main-ref)
      [ $# -ge 2 ] || { echo "worktree-reaper: --main-ref needs a ref" >&2; exit 2; }
      main_ref=$2
      shift 2
      ;;
    -h|--help) usage; exit 0 ;;
    *) echo "worktree-reaper: unknown argument: $1" >&2; usage >&2; exit 2 ;;
  esac
done

command -v git >/dev/null 2>&1 || { echo "worktree-reaper: git is not on PATH" >&2; exit 1; }
command -v jq >/dev/null 2>&1 || { echo "worktree-reaper: jq is not on PATH" >&2; exit 1; }
command -v gc >/dev/null 2>&1 || { echo "worktree-reaper: gc is not on PATH (needed to resolve beads)" >&2; exit 1; }
git -C "$repo" rev-parse --verify -q "$main_ref^{commit}" >/dev/null || {
  echo "worktree-reaper: main ref $main_ref is not in $repo; fetch it first" >&2
  exit 1
}

tmpdir=$(mktemp -d "${TMPDIR:-/tmp}/worktree-reaper.XXXXXX")
trap 'rm -rf "$tmpdir"' EXIT INT TERM
tab=$(printf '\t')
beads_file=$tmpdir/beads.json
prs_file=$tmpdir/prs.json
records=$tmpdir/records.tsv
: >"$records"

if ! (cd "$repo" && gc bd list --json --all --brief) >"$beads_file" 2>"$tmpdir/gc.err"; then
  tr '\n' ' ' <"$tmpdir/gc.err" >&2
  echo >&2
  echo "worktree-reaper: gc bd list failed" >&2
  exit 1
fi
jq -e 'type == "array"' "$beads_file" >/dev/null 2>&1 || {
  echo "worktree-reaper: gc bd list did not return a JSON array" >&2
  exit 1
}

printf '[]\n' >"$prs_file"
prs_ready=0
slug=""
if [ "$use_gh" = 1 ]; then
  origin_url=$(git -C "$repo" remote get-url origin 2>/dev/null || true)
  case "$origin_url" in
    https://github.com/*/*) slug=${origin_url#https://github.com/} ;;
    git@github.com:*/*) slug=${origin_url#git@github.com:} ;;
    git://github.com/*/*) slug=${origin_url#git://github.com/} ;;
  esac
  slug=${slug%.git}
  if [ -n "$slug" ] && command -v gh >/dev/null 2>&1; then
    if gh pr list --repo "$slug" --state merged --limit 1000 --json number,headRefName,headRefOid >"$tmpdir/prs.out" 2>"$tmpdir/gh.err"; then
      mv "$tmpdir/prs.out" "$prs_file"
      prs_ready=1
      if [ "$(jq 'length' "$prs_file")" -ge 1000 ]; then
        echo "worktree-reaper: merged PR list is capped at 1000; older merged PRs may be missing" >&2
      fi
    else
      tr '\n' ' ' <"$tmpdir/gh.err" >&2
      echo >&2
      echo "worktree-reaper: gh pr list failed; PR evidence is unavailable" >&2
    fi
  elif [ -z "$slug" ]; then
    echo "worktree-reaper: origin is not a GitHub URL; skipping PR evidence" >&2
  else
    echo "worktree-reaper: gh is not on PATH; skipping PR evidence" >&2
  fi
fi

git -C "$repo" worktree list --porcelain | awk '
  function flush() {
    if (wt != "") printf "%s\t%s\t%d\n", wt, br, locked
    wt = ""; br = ""; locked = 0
  }
  /^worktree / { wt = substr($0, 10) }
  /^branch / { br = substr($0, 8) }
  /^detached/ { br = "" }
  /^locked/ { locked = 1 }
  /^$/ { flush() }
  END { flush() }
' >"$tmpdir/worktrees.tsv"

proof=""
reason=""
detail=""

prove() { # prove WT BRANCH BEAD_ID WORK_BRANCH PR_URL
  proof=""
  wt=$1
  br=$2
  bead_id=$3
  work_branch=$4
  pr_url=$5

  if git -C "$wt" merge-base --is-ancestor HEAD "$main_ref" 2>/dev/null; then
    proof=ancestor
    return
  fi

  cherry=$(git -C "$wt" cherry "$main_ref" HEAD 2>/dev/null || true)
  if [ -n "$cherry" ] && ! printf '%s\n' "$cherry" | grep -q '^+'; then
    proof=cherry
    return
  fi

  base=$(git -C "$wt" merge-base "$main_ref" HEAD 2>/dev/null || true)
  if [ -n "$base" ]; then
    changed=$(git -C "$wt" diff --name-only --no-renames "$base" HEAD 2>/dev/null || true)
    if [ -z "$changed" ]; then
      proof=content
      return
    fi
    allsame=1
    while IFS= read -r p; do
      [ -n "$p" ] || continue
      hb=$(git -C "$wt" rev-parse --verify -q "HEAD:$p" 2>/dev/null || true)
      mb=$(git -C "$wt" rev-parse --verify -q "$main_ref:$p" 2>/dev/null || true)
      if [ "$hb" != "$mb" ]; then
        allsame=0
        break
      fi
    done <<EOF
$changed
EOF
    if [ "$allsame" = 1 ]; then
      proof=content
      return
    fi
  fi

  [ "$prs_ready" = 1 ] || return 0

  pn=""
  case "$pr_url" in
    "https://github.com/$slug/pull/"*)
      pn=${pr_url#"https://github.com/$slug/pull/"}
      pn=${pn%%[!0-9]*}
      ;;
  esac
  bid_re=""
  if [ -n "$bead_id" ]; then
    bid_re=$(jq -rn --arg id "$bead_id" '$id | split("") | map(if test("[.^$*+?()\\[\\]{}|\\\\]") then "\\" + . else . end) | join("")')
  fi
  matches=$(jq -r --arg b "$br" --arg wb "$work_branch" --arg re "$bid_re" --arg pn "$pn" '
    .[]
    | if ($b != "" and .headRefName == $b) then "pr-branch:#\(.number)"
      elif ($wb != "" and .headRefName == $wb) then "pr-branch:#\(.number)"
      elif ($re != "" and ((.headRefName // "") | test($re + "([^0-9A-Za-z]|$)"))) then "pr-bead:#\(.number)"
      elif ($pn != "" and ((.number | tostring) == $pn)) then "pr-recorded:#\(.number)"
      else empty
      end
  ' "$prs_file" 2>/dev/null || true)
  if [ -n "$matches" ]; then
    proof=$(printf '%s\n' "$matches" | sed -n '1p')
  fi
}

while IFS=$tab read -r wt br_ref locked; do
  [ -n "$wt" ] || continue
  wtdir=$(dirname -- "$wt")
  if [ "$wtdir" != "$repo/worktrees" ] && [ "$wtdir" != "$repo_real/worktrees" ]; then
    continue
  fi
  name=$(basename -- "$wt")
  case "$wt" in
    "$repo/worktrees/"*) rel=${wt#"$repo"/} ;;
    "$repo_real/worktrees/"*) rel=${wt#"$repo_real"/} ;;
    *) rel=$wt ;;
  esac
  br=${br_ref#refs/heads/}

  bead_id=""
  bead_status=""
  pr_url=""
  work_branch=""
  if [ -d "$wt" ]; then
    wt_real=$(CDPATH= cd -- "$wt" && pwd -P)
    brec=$(jq -r --arg n "$name" --arg w "$wt" --arg wr "$wt_real" '
      [ .[]
        | select(.id == $n or (((.metadata.work_dir? // "") | tostring) as $d
            | ($d != "" and ($d == $w or $d == $wr)))) ]
      | .[0] // empty
      | [ (.id // ""),
          ((.status // "") | ascii_downcase),
          ((.metadata["gc.pr_url"] // .metadata["pr_url"] // "") | tostring),
          ((.metadata["gc.work_branch"] // .metadata["gc.branch"] // "") | tostring) ]
      | @tsv
    ' "$beads_file")
    if [ -n "$brec" ]; then
      bead_id=$(printf '%s' "$brec" | cut -f1)
      bead_status=$(printf '%s' "$brec" | cut -f2)
      pr_url=$(printf '%s' "$brec" | cut -f3)
      work_branch=$(printf '%s' "$brec" | cut -f4)
    fi
  fi

  action=keep
  reason=""
  detail=""
  proof=""
  if [ "$locked" = 1 ]; then
    reason=locked
  elif [ ! -d "$wt" ]; then
    reason=missing
  elif [ -n "$(git -C "$wt" status --porcelain 2>/dev/null || true)" ]; then
    reason=dirty
  elif [ -z "$bead_id" ]; then
    reason=no-bead
  elif [ "$bead_status" != closed ]; then
    reason="bead-open:${bead_status:-unknown}"
  else
    prove "$wt" "$br" "$bead_id" "$work_branch" "$pr_url"
    if [ -n "$proof" ]; then
      if [ "$apply" = 1 ]; then
        if err=$(git -C "$repo" worktree remove "$wt" 2>&1); then
          action=removed
        else
          reason=remove-failed
          detail=$(printf '%s' "$err" | tr '\t\n' '  ')
        fi
      else
        action=would-remove
      fi
    else
      reason=unproven
    fi
  fi

  printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\n' \
    "$rel" "$bead_id" "$bead_status" "$action" "$reason" "$proof" "$detail" >>"$records"
done <"$tmpdir/worktrees.tsv"

if [ "$json" = 1 ]; then
  jq -R -s 'split("\n") | map(select(length > 0) | split("\t") | {
    worktree: .[0], bead: .[1], bead_status: .[2],
    action: .[3], reason: .[4], proof: .[5], detail: .[6]
  })' "$records"
else
  while IFS= read -r line; do
    [ -n "$line" ] || continue
    rel=$(printf '%s' "$line" | cut -f1 -d "$tab")
    bead_id=$(printf '%s' "$line" | cut -f2 -d "$tab")
    action=$(printf '%s' "$line" | cut -f4 -d "$tab")
    reason=$(printf '%s' "$line" | cut -f5 -d "$tab")
    proof=$(printf '%s' "$line" | cut -f6 -d "$tab")
    detail=$(printf '%s' "$line" | cut -f7 -d "$tab")
    [ -n "$bead_id" ] || bead_id=-
    if [ -n "$proof" ]; then
      label=$proof
    else
      label=$reason
    fi
    [ -z "$detail" ] || label="$label ($detail)"
    printf '%-13s %-38s %-24s %s\n' "$action" "$rel" "$bead_id" "$label"
  done <"$records"
  summary=$(awk -F'\t' '{ c[$4]++ } END { for (k in c) printf "%s=%d ", k, c[k] }' "$records")
  echo "summary: ${summary:-none}"
fi

if awk -F'\t' '$5 == "remove-failed" { found = 1 } END { exit !found }' "$records"; then
  exit 1
fi
exit 0
