# 0028. Pre-tag Rex labels are not read

- Status: Accepted
- Date: 2026-11-29

## Context

ADR-0022 moved every generated label to a bracketed kind tag (`[city] <city>`,
`[rig] <rig>`, `[<agent>] (<identity>)`) and kept the pre-tag spellings accepted
on read: session `gc:<city>`, tab `Rig: <rig>` / `__town` / bare rig, pane
`<agent> (#<bead id>)`. That acceptance lived in `internal/provider/binding.go`,
`internal/provider/sessionname.go`, `internal/provider/launch_identity.go` and
the `start` tab-selection path: a record with no stored tab label, or a scan
that found no derived label, fell back to the old spellings.

Nothing needs those paths, and the pack has essentially one user. We expect a
city restart to recreate sessions, tabs and panes in the current format, but the
pinned gc source reading for that restart is `unverified` here (see
"Verification of the restart claim"), so this ADR does not state the restart
behavior as fact. The fallbacks cost
more than they save: they let `start` split a pre-tag `Rig: <rig>` window, let a
record without a tab label settle on a bare or legacy tab, and force every
reader to keep a second grammar for each level. They also let a stale record
revive against an object that only shares the old spelling.

## Decision

We read only the current labels. Discovery, resolution, `start`, `IsRunning`
and `Stop` accept `[city] <city>`, `[rig] <rig>`, `[city] <pin>`, and the
tagged pane forms `[<agent>] (<identity>)` / `[<agent>] (#<bead id>) #<id>`.
A bare pane label is accepted only as the expected label supplied by a record or
a start-env hint; it never names a session by itself. `start` joins only
`[rig] <GC_RIG>` (or the derived `[rig] <rig>` / town label); a window labelled
`Rig: <rig>` is a different tab, so a start opens the canonical tab instead of
splitting it.

An upgrade therefore does not adopt panes or tabs written by a build before
GCREX-72. The release note says `Breaking: restart the city`.

This supersedes the pre-tag read clause of ADR-0022; the bracketed tag decision
itself stands.

## Verification of the restart claim

What a restart does with the tabs of a stopped city, from the two sources this
repo requires:

- **Pinned gc v1.5.1 checkout — `unverified`.** The source was absent on this
  machine: `GASCITY_SRC` is unset, the default `/Volumes/Sources/gascity` does
  not exist, and only the packaged `gc edge-20261124` binary is installed, with
  no Go source in the Nix store. So the source-side reading of
  `internal/runtime/exec/`, `internal/runtime/protocol.go` and
  `docs/reference/exec-session-provider.md` is missing, not settled.
- **Executable check — passed.** `pack/tests/conformance.sh --binary
  /tmp/gc-runtime-rex` exited 0 against `gc edge-20261124`: `ok: true`,
  `passed: 51`, `failed: 0`, `skipped: 24`, `v2_ready: true`,
  `v2_failed: []`.

The two sources do not disagree; one is missing. The ADR therefore does not
claim that a restart relabels or removes a pre-tag tab. It claims only what the
provider code does: `stop` closes the city-owned blocks, Rex removes a tab when
its last pane closes, and the provider never relabels or destroys a tab it did
not create. A pre-tag tab that survives with panes stays a foreign object the
provider does not join; a restart writes the current labels alongside it.

## Consequences

- A pre-tag city is not migrated: its live panes sit in tabs the provider no
  longer joins, and the fix is to restart the city so the current format is
  rewritten. That is the intended behavior, not a regression.
- Label grammars drop to one per level, so `acceptsTabLabel`,
  `identityMatch`, `tabFor`, `tabCandidates` and the `start` tab choice have no
  legacy branch to test or maintain.
- The surviving split is the one the deletion leaves: `internal/provider/label.go`
  builds every tagged label and holds the pane identity grammar,
  `internal/provider/identity.go`'s `identityMatch` is the one tagged-pane
  reader, `Binding.acceptsTabLabel` is the one tab reader,
  `internal/provider/sessionname.go` keeps name parsing, and
  `internal/provider/launch_identity.go` keeps start-env reads. Nothing is
  merged merely to reduce a count; only the compatibility rungs are gone.
- `internal/provider/identity.go` still matches a pane by its tagged
  parenthesised identity only; the bare-label path stays restricted to a
  recorded or hinted label.

## Alternatives rejected

- Keep accepting the pre-tag labels indefinitely: the project restarts caches,
  session state and on-disk data, so the only consumer of the old shape is a
  build we no longer run. The compatibility code is a review finding, not a
  feature.
- Migrate on read (relabel the live window or session): the provider does not
  own a human's Rex window and a relabel is an unrelated action against a
  running session; ADR-0022 rejected this too.
- Accept the old tab label only when no derived label exists: that is the
  fallback this ADR deletes; it still lets a start split `Rig: <rig>` and a
  stale record settle on the wrong tab.
- Match a bare pane label by session name: another session's rigless pane can
  carry the same bare label (`worker`), so a bare label must come from a record
  or a start-env hint.
