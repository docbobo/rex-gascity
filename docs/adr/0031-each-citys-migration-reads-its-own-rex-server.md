# 0031. Each city's migration reads its own Rex server

- Status: Accepted
- Date: 2026-11-29

## Context

The per-city migration (ADR-0030) runs a live-label step for every city. A
doctor process carries one `GC_REX_SERVER`, and the provider's `liveDeps`
captures it once. A city whose sessions live on a different city-owned server
was therefore read through the one address the process happened to have: a
healthy session looked missing, and the step reported a stale record instead of
renaming the live label.

`provider/internal/provider/serverrecord.go` already reads the ownership record
a city supervisor leaves at `<city-state-dir>/rex-server.json`; `server-stop`
uses it to name the server's pid. The record did not carry the server's
address, so it could not say which endpoint the city's live state is on.

## Decision

The live-label step resolves each city's endpoint from that city's own ownership
record, through `provider.ServerAddressIn(dir)`:

1. A recorded `endpoint` is the address the client passes to `rex -S`.
2. A city with no ownership record is on the shared server. Only the process's
   pinned city (`provider.PinnedCity`) replaces that default with
   `GC_REX_SERVER`; an unpinned process applies it to no city.
3. A record that exists but does not settle the address — no `endpoint` field
   or a malformed record — sets `Known=false`.
   The step is left pending (`Deferred`) instead of probing another server.

`MigrationStep.NeedsRex` marks the step that reads the live server, so the
runner defers it before constructing a client. The record's `endpoint` field is
optional; a record written before it existed keeps being read and defers the
step until the supervisor writes the field. The doctor check that converts the
city is the existing `rex-gascity-runtime:rex-state-migrations` row
(`gc doctor --fix`), which applies the step once the address is recorded.

## Consequences

- Two cities on separate city-owned servers no longer read each other's
  sessions. Each converts on its own server or waits for its address.
- A city-owned server whose record has no `endpoint` keeps its live-label step
  pending after `gc doctor --fix`. That is a visible warning, not a silent
  wrong read. The writer is the supervision change ADR-0026 already defers.
- The provider reads one more optional field from a persisted record; no
  existing field changes meaning and `server-stop` keeps its state-dir check.

## Alternatives rejected

- **Address every city with the process's `GC_REX_SERVER`.** This is the bug:
  one city's server is read for another, so a healthy session becomes a
  stale-record warning. It also cannot be right for two servers at once.
- **Treat an ownership record without an `endpoint` as the shared server.**
  The city provably owns a server, so the shared server is not its state; the
  step would rewrite the wrong labels. Deferring is the safe reading.
- **Use `rex`'s default socket for every city.** Same as the first alternative
  for any city that owns a server, and it drops `GC_REX_SERVER` for the pinned
  city.
- **Write `endpoint` from the migration.** The migration reads state; the
  record is written by whoever starts the server (ADR-0026). Writing it here
  would invent ownership the provider does not have.
