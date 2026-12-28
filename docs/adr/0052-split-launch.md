# 0052. Let gc queue the first turn after startup dialogs

- Status: Proposed
- Date: 2026-12-28

## Context

Issue #463 is the remaining case in ADR-0021: a persistent workspace trust
dialog can outlast the clear window. gc can handle it only after `start`
returns, when the adapter has already withheld the first instruction.

## Decision

Supersede ADR-0009 for controllers that support `proc.launch` alongside
`proc.provision`. Gas City now has a non-tmux launch operation (upstream
8c18b46cb, `internal/runtime/exec/exec.go:600-676` and
`internal/runtime/exec/startup_ladder.go:13-45`). The local work directory
is the prepared box. The two operations receive the config independently;
no new persistent state or background sender is needed. Leave approval to
the controller and operator. Neither operation types a first turn.

## Consequences

The controller owns delivery on the split path. Keep `start` and its dialog
wait for older callers. `TestSplitLaunchLeavesFirstTurnToController` and
`TestSplitLaunchFreshCollisionAndReplacement` exercise the wire operations.

## Alternatives rejected

Waiting longer still blocks gc from handling the dialog. Sending Enter may
select the wrong option. A detached replay could duplicate a submission or
target a replacement pane. None is needed with a controller-owned queue.