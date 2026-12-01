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
   renamed to match. A record whose live window is gone is a manual step. So is
   a live pane that is not in the record's window or whose label names a
   different session: retagging it would turn a mismatch the Binder rejects into
   an exact match.

A step's `CanApply` is an ordered set of blockers: Rex reachable, window
resolvable, live label equal to the stored one. When a step cannot apply, the
run records it as a manual step, does not write that city's version, and moves
on to the next city. After a city's steps succeed the runner writes its
`format-version`, so a second run skips it. A step is idempotent.

A partial merge never advances the city's version. `mergeStateDir` moves the
`meta` and `activity` stores first and the `bindings` store last, so a store it
cannot transfer leaves the records that name the city in the source. The step
then returns an error instead of nil: the runner keeps the version, and a retry
re-derives the destination from those records and finishes the merge. The
alternative — moving the binding records first and persisting the association
somewhere else — was rejected (see below).

The walk trusts a directory name only when it round-trips through the state-name
encoding, and skips an empty stray directory: writing a marker into it would
invent state. A legacy `default` directory is not its own canonical when its
records name a city; the pinned `safeName(city)` directory is canonical and
`default` is a source the merge step drains into it.

Ownership is read from a sibling's binding records, so a sibling whose records
cannot be read is not evidence that it belongs to any city. The merge step
skips it and records a non-blocking warning against the city being migrated;
that city still advances. The walk reports the read failure on the sibling's own
entry, and that entry alone is held back. The skip strands nothing: when the
sibling's records become readable and name the city, `HasFallbackSource` replans
the merge even though the city's marker already passed that step. A sibling that
carries a version marker is the exception: a marker is written only after that
dir's own steps ran, so it is a real state dir rather than a stray one. A marker
whose presence cannot even be settled — the stat failed for a reason other than
absence — counts as marked: the failure is not proof that the dir is a stray
one, and reading it as absence is the skip this paragraph rejects. Skipping
it would leave the city marked while the sibling stayed a second marker, and the
two-marker rule would then refuse the merge the run could still have done. The
city therefore stays before the merge step, and the sibling is reported as
manual work until its records are readable or the dir is removed by hand.

The same rule governs the labels step's server address. A sibling whose binding
records cannot be read is not evidence that the city has no ownership record, so
when that sibling also carries an ownership entry the address stays unknown and
the labels step defers: the entry it hides may be the city's only one, and the
shared or pinned-process server would then be the wrong one to read or rewrite.
A sibling with no ownership entry hides nothing that could settle the address,
so it is skipped and a recordless city still takes the shared-server default.
This does not hold the merge: the unreadable sibling is still skipped as above,
and only the Rex-backed step waits for a readable entry.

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
- A merge that cannot finish resumes from the source's retained binding
  records. The city stays below the newest version until the obstruction (a
  destination path that is not a directory, a permission) is cleared. A
  canonical-copy conflict is not such a blocker: the destination copy wins, the
  source entry is retired, and the finished merge leaves no source to be
  re-found as pending work on a later run.
- Each step is covered by a named test that fails without it: the version
  marker, the merge (including both-markers manual), the label step with a
  stalled and a missing window, and the dry run writing nothing.
- The pre-tag readers in `statedir.go` and the Rex label lookups stay until a
  restart makes the migration the only path. Deleting them is a follow-up, and
  this ADR does not decide to read the old spellings forever.

## Alternatives rejected

- **Persist a source-to-destination association file before moving files.**
  A second record of ownership can disagree with the binding records it is
  meant to explain, and it needs its own leak and cleanup rules when a merge
  finishes or an operator edits the source by hand. Keeping the real records
  until the last move has one source of truth and reuses the reader the merge
  already needs. It also closes the reported gap: the merge moved the last
  binding and then stopped, so a retry could no longer name the city.

- **One-shot whole-base conversion with a single `format` marker.** One marker
  cannot name the city that is half-done, and one Rex failure blocks every
  city's merge. This is the design the first attempt used; it was replaced.

- **Hold a city at the version before the merge until every sibling directory
  is readable.** A sibling's records are the only ownership evidence, so an
  unreadable one proves nothing about the city being walked. Blocking on it
  lets one city's unreadable store keep an unrelated city at version 0 for the
  rest of its life, which is the whole-base failure this design replaced. The
  cost of not blocking is a warning and a second pass, not lost state: the
  repaired sibling is re-found as a fallback source and the merge replans.

- **Take the shared-server default whenever a sibling's records cannot be
  read.** That is what the walk did before this decision, and it let a city
  whose only ownership record sat behind an unreadable sibling read and rewrite
  labels on the shared server instead of its own. Ignoring the hidden entry is
  not a smaller failure than deferring: the labels step is idempotent and
  resumable, so a deferred step costs a red doctor row until the entry is
  readable, while a wrong-server write can corrupt state that no retry repairs.

- **Skip a marked sibling like an unmarked one and merge it on a later run.**
  The skip advances the city's marker, so the later run replans the merge from a
  city that is already past it. If the repaired sibling still carries its own
  marker, the two-marker rule refuses that merge: the destination acquired its
  marker while skipping the source, so the two markers do not disagree, yet the
  rule cannot tell that from disk. Holding the city before the merge step while
  the marked sibling is unreadable keeps the two cases apart, and a marked dir
  is a real state dir, so holding for it is not the whole-base stall above.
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
