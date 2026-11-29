# 0030. State migrates per city through versioned, ordered steps

- Status: Accepted
- Date: 2026-11-29

## Context

The policy change "migrate legacy formats once instead of dropping them"
(#251) settled that this repository converts an old format once instead of
supporting it forever. It did not say what a migration is made of.

The first attempt at the pre-tag label migration took that as one whole-base
pass with a single `format` marker at the state base:

- One marker cannot say which city is done. A second city added later, or a run
  that stops after merging a directory but before renaming a record, has no
  per-city record of progress.
- The labels step needs Rex. When Rex is unreachable it has to leave the
  records and live labels alone and report a manual step. With one whole-base
  pass, that one failure also holds back the merge for every other city, and
  neither step can be retried on its own.
- The fixes accumulate. A future format change means another condition on the
  same pass, and every condition has to reason about every other one.

## Decision

State is versioned per city at `<state base>/<city>/format-version`, current
version 2. A doctor run walks every city directory it finds and advances each
city independently, one ordered step at a time:

1. **merge fallback state** — `mergeStateDir` merges a fallback directory that
   names the city into the city's pinned directory, removing the source. When
   both carry a version marker they disagree, so it is reported as a manual
   step and the source is left for a person.
2. **tagged labels** — each binding record whose labels are pre-tag is rewritten
   to the tagged spellings and the live session, tab and pane labels are
   renamed to match. A record whose live window is gone is a manual step.

A step's `CanApply` is an ordered set of blockers: Rex reachable, window
resolvable, live label equal to the stored one. When a step cannot apply, the
run records it as a manual step, does not write that city's version, and moves
on to the next city. After a city's steps succeed the runner writes its
`format-version`, so a second run skips it. A step is idempotent.

The walk trusts a directory name only when it round-trips through the state-name
encoding, and skips an empty stray directory: writing a marker into it would
invent state. A fallback directory is not its own canonical when its records
name exactly one city and its name is not that city's pinned spelling: the
legacy `default` directory is the documented case, and a cwd-derived fallback is
the same shape. The pinned `safeName(city)` directory is canonical and the
fallback is a source the merge step drains into it, so the walk schedules the
pinned destination once.

The provider answers `gc-runtime-rex migrate --doctor [--dry-run]`, replacing
`doctor --check|--fix pretag-labels`. The doctor row keeps its role and verdict
(it is a warning while a city is behind) under the stable id
`rex-gascity-runtime:rex-state-migrations`.

The one-shot whole-base `pretagmigrate.go` and its base-level `format` marker
are not carried: the per-city marker is the only progress record.
`pretagStateNames` becomes a package-private helper used by the merge step. It
is not kept as a compatibility shim.

## Consequences

- A stalled Rex server holds back only the cities whose labels step needs it.
  The others reach version 2 in the same run.
- Progress is per city. A city added after a migration starts at the current
  version once it is walked; a half-converted city resumes from its own marker.
- Each step is covered by a named test that fails without it: the version
  marker, the merge (including both-markers manual), the label step with a
  stalled and a missing window, and the dry run writing nothing.
- The pre-tag readers in `statedir.go` and the Rex label lookups stay until a
  restart makes the migration the only path. Deleting them is a follow-up, and
  this ADR does not decide to read the old spellings forever.

## Alternatives rejected

- **One-shot whole-base conversion with a single `format` marker.** One marker
  cannot name the city that is half-done, and one Rex failure blocks every
  city's merge. This is the design the first attempt used; it was replaced.
- **Drop legacy support and read only the tagged spellings (gcrex-02jau1s,
  commit 966c583).** A city that still has pre-tag state has no way to convert,
  so its labels go unread. Convert first; delete the readers after a restart.
- **One step per `gc doctor --fix` invocation.** The operator must run the fix
  twice, and the second run finds a new step to do, so "a second run finds
  nothing left to do" stops being true.
- **A base-level marker plus a per-city done map.** Two sources of truth that
  can disagree; the per-city marker is the map.
- **Convert the labels before the merge.** A record rewritten before its
  directory moves can be re-derived from the wrong place on the next start. The
  steps are ordered merge first, labels second, and a step only starts when the
  prior one wrote the version.
