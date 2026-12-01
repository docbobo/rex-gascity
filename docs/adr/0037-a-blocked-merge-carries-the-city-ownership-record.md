# 0037. A blocked merge carries the city ownership record

- Status: Accepted
- Date: 2026-12-01

## Context

The merge step of the per-city migration (ADR-0030) drains a fallback state
dir that names one city into the city's pinned dir. The city's ownership record
`<state-dir>/rex-server.json` (ADR-0026, ADR-0031) is a regular file beside the
stores, so `mergeStateDir` in `provider/internal/provider/migrate.go` reported
it as an entry it does not know: *"state dir … holds \"rex-server.json\"; move
or delete it by hand"*. Every city whose supervisor had written the record
therefore had a merge that could never finish.

The manual advice was worse than the block. The record is the only thing that
settles the address of the city's own Rex server: `provider.CityServerAddress`
reads it, then reads a fallback source that names only this city. While the
source record exists the endpoint still resolves through that source. Following
the advice deletes it, and the retry then merges the remaining state with no
record anywhere: `CityServerAddress` answers `Recorded=false`, the live-label
step falls through to the shared server, and a city-owned server is read as if
it were the shared one — the failure ADR-0031 exists to prevent, now reached by
obeying the migration.

## Decision

`mergeStateDir` carries the source's ownership record into the destination
first, before the unknown-entry check can block the merge. The record already
names the server: instance id, pid and endpoint are copied unchanged, and only
`state_dir` is rewritten to the destination, because that is the one field the
move invalidates. `rex-server.json` is no longer an unknown entry; the source
copy is retired only when the merge completes, and `carryServerRecord` reports
a record it cannot carry (unreadable, or naming another state dir) as manual
work that leaves the source attributable. The same check applies to a
destination record: one that decodes but names another dir is not usable
ownership, because `ServerAddressIn` refuses it, so it blocks the merge and
keeps the source record instead of being read as the canonical copy.

The carried record is the merge's, not the supervisor's: `writeServerRecordFile`
exists for this one caller and writes only fields read from a record the
supervisor wrote. No record, no pid and no endpoint is invented.

## Consequences

- A blocked merge no longer costs the city its endpoint. The operator's next
  run reads the pinned dir, and the manual step no longer asks for the record.
- A completed merge leaves the record at the city's canonical dir with
  `state_dir` naming it, so `server-stop` and the live-label step read it
  there instead of through a fallback source that has just been removed.
- A city whose source record cannot be carried keeps the merge blocked with a
  message naming that record. That is the same shape as the other obstructions:
  the version stays, the source stays, and a retry reports it again.
- The named tests are `TestMigrateMergeCarriesOwnershipRecord`,
  `TestMigrateBlockedMergeKeepsOwnershipRecord` (block, repair, retry with the
  source record deleted),
  `TestMigrateMergeReportsUnreadableOwnershipRecord` and
  `TestMigrateMergeReportsForeignDestinationOwnershipRecord` in
  `provider/internal/provider/migrate_test.go`.

## Alternatives rejected

- **Report the record as an obstruction and tell the operator to move it.** That
  is the bug: the instruction deletes the only copy that settled the endpoint,
  and the retry merges a city that now reads the shared server. It also makes
  every recorded city's merge a permanent manual step.
- **Keep the source record in place and leave address resolution to the
  fallback-source scan.** It settles the address only while the source dir
  exists with exactly this city's records. The merge removes the dir, and a
  partial merge then depends on an operator not editing or deleting the file the
  step named. Carrying the record makes the surviving state the authority.
- **Copy the record verbatim, leaving `state_dir` at the source.** The record
  would be unreadable as ownership at the path it sits on:
  `ServerAddressIn` refuses a record that names another dir, so the city would
  keep `Recorded=true, Known=false` and the live-label step would stay pending
  for a server it can name.
- **Accept any destination record that decodes as the canonical copy.** A
  record that names another state dir still decodes, but `ServerAddressIn`
  refuses it, so accepting it retires the readable source and completes the
  merge with no server the city can resolve — the same lost endpoint the
  carry exists to prevent, reached from the destination side.
- **Write the record when the destination has none, only after a successful
  merge.** The blocked merge is the case that loses the endpoint, so writing
  at the end fixes nothing.
- **Have the merge create a record from the source's endpoint.** A record is a
  claim of ownership (ADR-0026). Copying an existing one is carrying that claim
  to the state it describes; synthesising one would assert a server nobody
  recorded.
