# Architecture decision records

One file per decision a future reader would otherwise re-open: what we chose, why,
and — in `## Alternatives rejected` — what we turned down. That last section is
the point. It is what stops the next architecture review, human or agent, from
proposing the same refactor again.

Not every change needs one. Write an ADR when a decision has a rejected
alternative someone would plausibly propose again. Skip the ones that would only
restate what the code already says.

## Writing one

```sh
make adr TITLE="the pane lock is per session"
```

That writes `docs/adr/NNNN-the-pane-lock-is-per-session.md` from `template.md`
and prints its path. Fill it in, then add its row below.

- Statuses: `Proposed`, `Accepted`, `Superseded by ADR-NNNN`, `Reopened`, `Rejected`.
- Date the decision, not the backfill. Mark `(backfilled)` when the two differ.
- Keep it to about a page. Link the longer standing documents
  (`docs/rex-provider.md`, `docs/REX-CONTRACT.md`) rather than copying them.

An ADR records a decision, not an instruction. The rules an agent must follow
live in the `AGENTS.md` files.

## Index

| # | decision | status |
| --- | --- | --- |
| [0001](0001-ui-status-row-framing.md) | The UI keeps a second row format for the status probe | Superseded by ADR-0033 |
| [0002](0002-liveness-unknown-is-not-dead.md) | A liveness read that fails answers `unknown`, never `dead` | Accepted |
| [0003](0003-retirement-policy-presets.md) | Retirement is configured by named presets, not by policy fields | Accepted |
| [0004](0004-binder-start-env.md) | `Binder` derives its labels from the projected start env | Accepted |
| [0005](0005-route-provider-hooks-through-the-runner-seam.md) | Provider hooks run through the `Runner` seam | Accepted |
| [0006](0006-the-readme-release-block-changes-only-after-a-published-release.md) | The README release block changes only after a published release | Accepted |
| [0007](0007-guard-opspec-method.md) | The `opSpec.method` and `startConfig` copies are guarded by table tests | Accepted |
| [0008](0008-dashboard-json-output-ignores-scope.md) | The dashboard `--json` model ignores `--scope` | Superseded by ADR-0032 |
| [0009](0009-keep-start-welded.md) | `start` stays welded; no `provision` or `exec` until a non-tmux launch half exists | Accepted |
| [0010](0010-provider-policy-modules-are-files-of-provider-methods-with-one-entry-point.md) | Provider policy modules are files of `Provider` methods with one entry point | Accepted |
| [0011](0011-verify-the-provider-against-gc-and-conformance-not-herdr-core-parity.md) | Verify the provider against gc and conformance, not herdr-core parity | Accepted |
| [0012](0012-ship-the-provider-as-an-out-of-tree-pack-runtime-that-drives-the-rex-cli.md) | Ship the provider as an out-of-tree pack runtime that drives the `rex` CLI | Accepted |
| [0013](0013-map-city-to-rex-session-rig-to-tab-agent-to-pane.md) | Map city to Rex session, rig to tab, agent to pane | Accepted |
| [0014](0014-the-provider-never-owns-or-stops-the-shared-rex-server.md) | The provider never owns or stops the shared Rex server | Accepted |
| [0015](0015-seed-session-identity-before-the-blocking-launch.md) | Seed session identity before the blocking launch | Accepted |
| [0016](0016-report-the-wrapped-gc-as-the-agent-process-instead-of-tracking-a-service.md) | Report the wrapped gc as the agent process instead of tracking a service | Accepted |
| [0017](0017-rex-is-the-supported-opt-in-backend-and-tmux-stays-the-default.md) | Rex is the supported opt-in backend and tmux stays the default | Accepted |
| [0018](0018-codeql-runs-advisory-for-go-and-actions.md) | CodeQL runs advisory for Go and Actions | Accepted |
| [0019](0019-the-ui-ships-from-this-repo-through-one-installer-that-edits-only-init-lua.md) | The UI ships from this repo through one installer that edits only `init.lua` | Accepted |
| [0020](0020-keep-fs-host-undeclared.md) | `fs.host` stays undeclared, `locality` stays `local` | Accepted |
| [0021](0021-recover-a-dialog-withheld-seed-inside-start.md) | Recover a dialog-withheld seed inside `start` | Accepted |
| [0022](0022-bracketed-kind-tags-on-rex-labels.md) | Bracketed kind tags on Rex labels | Accepted |
| [0023](0023-one-pane-reading-per-observe.md) | `Observe` takes the box state and agent root from one pane reading | Accepted |
| [0024](0024-one-binding-table-interface-enforces-capabilities-at-build-time.md) | One binding table interface enforces capabilities at build time | Proposed |
| [0025](0025-refuse-a-nudge-onto-an-attached-composer-draft.md) | Refuse a nudge onto an attached pane's live composer draft | Proposed |
| [0026](0026-server-stop-only-behind-a-city-ownership-record.md) | `server-stop` only behind a city ownership record | Accepted |
| [0027](0027-one-go-module-in-provider-driven-by-a-root-makefile.md) | One Go module in `provider/` driven by a root Makefile | Accepted |
| [0028](0028-the-provider-keeps-only-the-port-entry-points.md) | The provider keeps only the port entry points | Accepted |
| [0029](0029-one-op-error-table-in-the-wire-layer.md) | One op error table in the wire layer | Accepted |
| [0030](0030-state-migrates-per-city-through-versioned-steps.md) | State migrates per city through versioned, ordered steps | Accepted |
| [0031](0031-each-citys-migration-reads-its-own-rex-server.md) | Each city's migration reads its own Rex server | Accepted |
| [0032](0032-the-dashboard-command-is-retired.md) | The dashboard command is retired | Accepted |
| [0033](0033-the-ui-extension-is-one-file-with-one-action.md) | The UI extension is one file with one action | Superseded by ADR-0034 |
| [0034](0034-the-ui-extension-is-a-plugin-module-behind-a-guarded-loader.md) | The UI extension is a plugin module behind a guarded loader | Accepted |
| [0035](0035-the-ui-modules-import-downward-only.md) | The UI modules import downward only | Accepted |
| [0036](0036-the-control-center-dispatches-an-op-registry.md) | The Control Center dispatches an op registry, not an effect tag | Accepted |
| [0037](0037-a-blocked-merge-carries-the-city-ownership-record.md) | A blocked merge carries the city ownership record | Accepted |
| [0038](0038-a-bare-program-status-record-does-not-clear-the-startup-delivery-marker.md) | A bare `program_status` record does not clear the startup-delivery marker | Accepted |
| [0039](0039-a-detach-does-not-end-the-composer-draft-gate.md) | A detach does not end the composer-draft gate | Proposed |
| [0040](0040-one-gate-seam-for-the-pre-input-checks.md) | One gate seam for the pre-input checks | Proposed |
| [0041](0041-the-rex-label-module-owns-every-grammar.md) | The Rex label module owns every grammar | Accepted |
| [0042](0042-dedupe-session-views-per-observation.md) | One `SessionView` per addressed session id per observation | Accepted |
| [0043](0043-a-per-city-listener-publishes-rex-state-to-a-file.md) | A per-city listener publishes Rex state to a file | Reopened |
| [0044](0044-the-listener-document-answers-read-only-observations.md) | The listener document answers read-only observations, and only a running reading is reused | Accepted |
| [0045](0045-the-provider-starts-the-listener-on-demand-and-it-exits-when-idle.md) | The provider starts the listener on demand and it exits when idle | Accepted |
| [0046](0046-the-listener-check-maps-a-provider-fault-to-a-blocking-gc-error.md) | The listener check maps a provider fault to a blocking gc error | Accepted |
| [0047](0047-stopped-city-listener-cleanup-is-an-explicit-command-not-a-doctor-fault.md) | Stopped-city listener cleanup is an explicit command, not a doctor fault | Proposed |
| [0048](0048-listener-process-identity-is-a-port.md) | Listener process identity is a port | Accepted |
| [0049](0049-optimise-the-runtime-shim-warm-path-in-place.md) | Optimise the runtime shim warm path in place | Accepted |
| [0050](0050-the-listener-document-carries-clients-and-program-status.md) | The listener document carries clients and program status | Proposed |
| [0051](0051-worktree-reaping-proves-shipped-work-by-content-and-merged-pr-evidence.md) | Worktree reaping proves shipped work by content and merged-PR evidence | Proposed |
| [0052](0052-split-launch.md) | Let gc queue the first turn after startup dialogs | Proposed |
| [0053](0053-tab-rules-place-an-agent-s-pane.md) | Tab rules place an agent's pane; the last rule is the town tab | Proposed |
