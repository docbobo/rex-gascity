# 0051. Worktree reaping proves shipped work by content and merged-PR evidence

- Status: Proposed
- Date: 2026-12-17

## Context

Per-bead worktrees live under the git-ignored `worktrees/` directory. Every
lane here lands by rebase or squash merge, so a closed bead's worktree HEAD is
almost never an ancestor of `origin/main`, and `git cherry` reports the
commits as unmerged once a squash rewrote them. A closed bead alone is not
proof either: `gcrex-ssjrw0d.1`-`.4` are closed and unpublished. The
housekeeping on 2026-12-13 could remove only the 119 worktrees that were
ancestor-provable or named by a merged PR with the same head branch; more than
100 closed-bead worktrees stayed behind, and `gcrex-p2edf0j.1` was in
`main` under a different sha.

`scripts/worktree-reaper.sh` is the supported reaper. For every worktree under
`<repo>/worktrees/` it resolves the bead (by worktree name or
`metadata.work_dir`), requires a clean, unlocked worktree whose bead is
closed, and removes it only when the work is proven shipped:

- `ancestor`: HEAD is an ancestor of `origin/main`.
- `cherry`: every commit is patch-equivalent to one on `origin/main` (rebase).
- `content`: every path changed between the merge base and HEAD has the same
  blob on `origin/main` (squash).
- `pr-branch:#N`, `pr-bead:#N`, `pr-recorded:#N`: a merged PR names the
  worktree branch or the bead's recorded `gc.work_branch`/`gc.branch`, its
  head branch names the bead id, or the bead's recorded
  `gc.pr_url`/`pr_url` is merged.

Bead descriptions, notes and close reasons are not scanned for PR numbers: a
bead description can cite a review PR (for example the parent CodeRabbit PR)
that merged other work. Everything else is listed as kept with its reason
(`unproven`, `dirty`, `bead-open`, `no-bead`, `locked`, ...). Dry-run is
the default; `--apply` removes the proven ones with `git worktree remove`
and never forces a dirty tree.

## Decision

A worktree is shipped-proven by any one of the five evidence modes above, and
the reaper removes only clean, closed-bead, shipped-proven worktrees under
`<repo>/worktrees/`. PR evidence is the merged PR list read once from
`gh`; when `gh` is absent or fails, the reaper still removes only the
git-provable subset and lists the rest.

## Consequences

- Squash- and rebase-merged lanes are reaped without checking commit ancestry,
  and an unpublished closed lane (closed bead, unique content, no merged PR)
  is kept.
- A merged PR with the same headRefName proves the branch's work even when the
  local worktree HEAD diverged from the PR's final head (the worker rebased or
  review edited the wording before merge). That is the `gcrex-p2edf0j.1` case.
- The reaper reads `gc bd list --json --all --brief` and one
  `gh pr list --state merged` call (capped at 1000; the script warns when the
  cap is hit).
- Local branches are left in place; only the worktree is removed.
- `pack/tests/check-worktree-reaper.sh` runs the fixture repo in
  `make verify`.

## Alternatives rejected

- **Remove every worktree whose bead is closed.** Closed does not mean
  shipped: `gcrex-ssjrw0d.1`-`.4` are closed and unpublished, and the #359
  publish gap is exactly that case.
- **Rely on `git merge-base --is-ancestor` and `git cherry` alone.** Every
  lane here lands by rebase or squash; the 2026-12-13 housekeeping left 100+
  closed-bead worktrees standing for that reason.
- **Match PR numbers cited anywhere in the bead text.** A child bead's
  description cites the parent review PR (`gcrex-p2edf0j.1` cites #391 while
  its own PR is #396), and a closed PR is not merged. Only metadata PR URLs are
  read, and the merged-PR list decides.
- **Force-remove dirty worktrees or delete their branches.** A dirty tree may
  hold the only copy of unfinished work, and the branch is a cheap record of
  the lane.
- **Force the removal when `git worktree remove` refuses.** A refusal is
  reported as `remove-failed` and exits non-zero so the operator looks at it
  instead of losing files.
