# 0029. Pre-tag labels get one explicit migration, not a second grammar

- Status: Accepted
- Date: 2026-11-29

## Context

ADR-0022 put a bracketed kind tag on every Rex label the provider writes:
`[city] <city>`, `[rig] <rig>`, `[<agent>] (<identity>)`. Cities that ran a
build from before that change still carry the old spellings: the session label
`gc:<city>`, the tab label `Rig: <rig>`, and untagged pane labels
`<agent> (<identity>)`. A city can also hold its state under a directory name
that predates the pin (`default`, or the city name a caller inferred from its
cwd), because `stateBase` and `SessionLabels` in
`provider/internal/provider/statedir.go` still read those spellings.

Both spellings work today: the provider reads either, so a pre-tag city keeps
starting. That is why the old forms can sit there indefinitely, invisible until
someone compares a Rex label to what the code writes.

The pre-tag readers are compatibility debt. `AGENTS.md` says a compatibility
path is only justified while someone named still speaks the old shape, and this
pack has one user whose city can be restarted, which rewrites every label in
the current form.

## Decision

We add one explicit, one-time conversion instead of a permanent second
grammar:

- The provider answers `doctor --check pretag-labels` (read-only) and
  `doctor --fix pretag-labels` (applies). The fix merges a fallback state
  directory into the city's pinned one, renames the pre-tag live session, tab
  and pane labels, and rewrites each binding record to the tagged spellings.
  It then records the state/format generation in `<state base>/format`, so the
  conversion leaves a marker a later build can read instead of re-inferring.
- `pack/doctor/rex-pretag-labels/` runs the check and reports remaining
  pre-tag state as a warning (exit 1); `gc doctor --fix` runs the fix. Both
  scripts only resolve the provider and pass the mode through, so the behavior
  lives in one binary and is covered by the provider's tests.
- The check is a warning, not an error, because a pre-tag label renders oddly
  and nothing else breaks. Nothing converts automatically: renaming live labels
  is not something a background start should do.
- A record converts all-or-nothing. When Rex is unreachable, the fix merges
  the state directory, leaves every record and live label untouched, and
  reports the manual step. A record whose live window is gone is reported, not
  rewritten.

The read-side acceptance of the pre-tag labels stays until the migration is the
only path. This ADR decides that the old spellings are converted, not that they
are read forever.

## Consequences

- After `gc doctor --fix` the city writes and reads only the tagged labels, and
  a restart keeps them. A second run of the fix finds nothing to do.
- `gc doctor` gains a row that is red on a city that has not been migrated. It
  stays red with no Rex server, naming the reachable-state half as done.
- A conversion cannot be undone. An operator who wants the old labels back must
  relabel by hand; nothing in the pack writes them again.
- Deleting the pre-tag readers from `statedir.go` and the Rex label lookups is
  now a follow-up that a restart makes safe, not a behavior change that needs
  its own migration.

## Alternatives rejected

- **Read both grammars forever.** This is what the code does today. It keeps
  the city working but never converges: two shapes to test, two shapes to
  reason about, and the old one only exists because of a build nobody runs.
- **Convert on the next session start.** A start already writes tagged labels
  for the session it opens, but it cannot rename another city's live labels or
  rewrite records it does not touch, and a failing start would leave a partial
  conversion. A doctor run is the place a one-time, all-or-nothing change
  belongs.
- **Fail the city until it is migrated.** A pre-tag label is cosmetic. Making
  it fatal would stop a working city over a display string.
- **Convert the state directory before checking Rex.** A merge is safe with no
  server, but renaming a record before its live labels move would leave the two
  disagreeing, and the next start would rename the live label again from a
  record that no longer matches. The conversion merges the directory first, then reads
  Rex, and only rewrites a record when the live and stored values agree.
- **Delete the pre-tag readers in the same change.** Tried in the unmerged
  `drop-pretag-labels` work (gcrex-02jau1s, commit 966c583 on its branch): the
  old shape disappears as behavior but a city that still has pre-tag state has
  no way to convert it, so its labels go unread. Convert first; the deletion
  follows a restart, and this ADR makes it a follow-up rather than a migration.
