# 0026. server-stop only behind a city ownership record

- Status: Accepted
- Date: 2026-11-28

## Context

RPP has a `server-stop` op for a runtime that owns the server its boxes run
under (`gc` `server-lifecycle`). ADR-0014 refused to register it: the provider
used to talk to the user's shared Rex server, and stopping that server would
kill the user's own work. `GC_REX_SERVER` now lets a city address a server of
its own, but the address alone does not prove ownership: it can be stale, it
can be unset, and it can point at the shared server.

Stage 3 of the city-owned-server plan (`docs/REX-CONTRACT.md` D3, bead
`gcrex-ijj2z`) makes `server-stop` implementable only for a server the city
owns. Rex saves its sessions on `SIGTERM` or `rex server stop`; either is a
clean stop, while `SIGKILL` loses the last state flush.

## Decision

We register `server-stop` and stop only a server named by the city's ownership
record. The record is `<city-state-dir>/rex-server.json`, written by whatever
starts a server for the city, with `state_dir`, `instance_id`, and `pid`
(`internal/provider/serverrecord.go`). `Provider.ServerStop`:

1. Refuses with `ErrNoServerRecord` when the file is absent. The dispatcher
   maps that to exit 2, the same refusal the op gave while unregistered, so a
   city on the shared server never signals anything.
2. Fails on a malformed record, a record whose `state_dir` is not the city's
   canonical state dir, or a `pid` that is not live in the host process table.
   A gone pid is a failure, never a success and never a signal to a pid the
   host may have recycled.
3. Sends the recorded pid `SIGTERM`, Rex's clean session-save stop. It passes
   through the `prochost.Host` seam, so tests record the signal without a live
   server.

The provider never writes the record; the city supervisor does. The
`server-lifecycle` handshake token stays undeclared until that supervision
lands. A declared token makes gc run `server-stop` on every `gc stop`,
including a city on the shared server, where the no-record refusal would be a
teardown failure (and the conformance server group would fail on it).

## Consequences

A city with a record can stop its own server; a city without one keeps today's
behavior exactly. The record alone does not make gc stop anything at teardown:
`server-lifecycle` stays undeclared, so `server-stop` requires an explicit
invocation until then. Automatic supervision of an owned server — gc stopping it
as part of `gc stop` — depends on enabling that supervision and declaring the
capability. The provider trusts the record's pid as the ownership fact:
`instance_id` is recorded for diagnosis and is not verified against the
process, so a stale record must be removed by its writer. The record is read on
every `server-stop`; no cached ownership state exists. A second stop after the
server exited fails as gone rather than exiting 0, matching the bead's
acceptance contract.

Proof: `TestServerStopRefusesWithoutRecord` and
`TestServerStopReportsGoneServer` (`internal/provider/serverrecord_test.go`) and
`TestServerStopWithoutRecordExitsUnknown`, `TestServerStopStopsRecordedServer`,
`TestServerStopReportsGoneServer` (`cmd/gc-runtime-rex/server_stop_test.go`).

## Alternatives rejected

- **`rex -S <addr> server stop` as the stop path.** The address is ambient
  configuration, not proof of ownership. Unset or stale `GC_REX_SERVER` would
  stop the shared server, the exact failure ADR-0014 exists to prevent. The
  record's pid is the ownership fact; `SIGTERM` is the same clean stop.
- **Exit 0 when no record exists.** It matches the current gc doc's "nothing to
  do" reading, but it would tell gc a server is gone when the shared server is
  still running, and it contradicts the bead's refusal contract. The op stays
  undeclared, so gc does not call it without a record.
- **Declare `server-lifecycle` now.** gc would call `server-stop` on every city
  stop, including shared-server cities, and the conformance server group has no
  ownership record to satisfy the op. The declaration belongs with the
  supervision change that writes records.
- **Signal the pid without a liveness read.** A stale record would kill an
  unrelated process that inherited the pid. Checking the host table first turns
  that into a named failure.
- **`SIGKILL`.** It skips Rex's session save and loses the last state flush.
