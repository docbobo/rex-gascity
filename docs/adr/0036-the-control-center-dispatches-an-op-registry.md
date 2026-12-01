# 0036. The Control Center dispatches an op registry, not an effect tag

- Status: Accepted
- Date: 2026-11-30

## Context

`ui/rex/lua/gascity.lua` built the Control Center from `ACTIONS`, a table of
presentation specs. Each spec carried an `effect` string typed as
`GascityEffect`, and `perform` turned that string back into behavior with an
`if effect == "open_terminal"` branch and a `gc` call whose verb was the effect
name. The Commands entry was not in `ACTIONS` at all: `control_center` appended
it by hand, and `run_command` had its own dispatch branch on `item.command`.
The rendered action therefore carried two unrelated payloads — an `effect` tag
and, for one action, a `command` — and the menu model knew which actions exist
while `perform` separately knew what they do.

That split is what the tests could not reach. "The menu is unchanged" and "this
action runs these `gc` words" lived in different functions, and the only seam
between them was the picker. A change to one could not fail a test of the
other, and the `perform` defect showed the cost: `gc` and the openers both
return `nil` for a successful call with no block id, but `perform` logged every
`nil` output as an error.

## Decision

An action is an op: one module with an identity (`id`, `title`, `subtitle`,
`icon`, optional `empty`), `targets(city)`, and `run(env, item)`.
`ui/rex/lua/gascity/ops/registry.lua` returns the four ops in menu order —
`open_terminal`, `resume_rig`, `suspend_rig`, `run_command` — and is the only
list of actions. `ui/rex/lua/gascity/model/menu.lua` turns a registry and a
`GascityCityView` into menu data without requiring anything from `ops/`.
`ui/rex/lua/gascity/control_center.lua` owns the one `env` constructor and
dispatches `action.op.run(env, item)`; it never calls `rex.action`.

The old dispatch surface is deleted in the same change, so `ACTIONS` and the
registry are never both live: `GascityEffect`, the `effect` field, `ACTIONS`,
`perform`, `run_command`, the `item.command` branch, and the `item.rig` branch
are gone. The pane-script builder moved to
`wire.gc_city_pane_script(city_root, words)` and reaches the command op as
`env.command_script`, so `ops/*` requires nothing outside `model/` while the
`--city`-first quoting stays one tested function.

An op returning `nil` with no error is a success: the surface logs its own
failure, and `control_center.run` reports a non-`nil` error once as
`gascity: <err>`. `empty` is optional: an op without it renders no action when
it has no targets (Commands), while a rig op keeps its placeholder.

## Consequences

- Adding an action is adding an op module and one line in the registry. The
  menu, the dispatch and the tests all read that one list.
- The contract is testable without a picker or a server:
  `pack/tests/check-ui-ops.sh` drives every `targets` and `run` against a
  recording stub `env`, and its menu phase is the moved slice-0
  characterization.
- `pack/tests/check-ui-layers.sh` rule 7 enforces the new invariant:
  `model/*` requires only `model/*`; `ops/*` requires only `model/*` and a
  sibling op and names no `rex.`; `control_center.lua` never calls
  `rex.action`.
- The rendered menu is unchanged: same actions, order, text, icons and
  placeholders, and no new operation. There is no on-disk shape change, so the
  change adds no `gc doctor --fix` check and no `Breaking:` line.
- The new modules join the release asset list and the tree `ui/AGENTS.md`
  names; `ui/install.sh` needs no change because `stage_tree` copies all of
  `ui/`.

## Alternatives rejected

- **Keep the effect tag and validate it.** Rejected: a tag plus a switch is
  the same two-writer design with a check bolted on, and it still cannot carry
  an action's own data (the command) without a second branch.
- **Keep `ACTIONS` as the registry.** Rejected: its entries are presentation
  specs, so dispatch would still be a lookup from a string to behavior rather
  than the op's own `run`, and Commands would still be appended by hand.
- **Let `run_command` require `gascity.wire` directly.** Rejected: REQ-008
  says ops require only `model/*` and act through `env`. Passing
  `env.command_script` keeps that literally true and avoids copying `sh_quote`
  into the op.
- **Let `model/menu.lua` require the registry.** Rejected: the menu builder is
  then not pure, and a menu test would load the whole op tree and its
  dependencies. The registry is an argument.
- **Add a second layer-check script.** Rejected: `check-ui-layers.sh` already
  owns the import invariant and already plants one violation per rule; a
  second check would drift from it.
- **Add `empty` to `run_command`.** Rejected: that would render a Commands
  action with a placeholder where the current UI shows no action, which is a
  visible behavior change.
- **A `run(ctx)` end-to-end test or assertions on the picker.** Rejected, as
  in ADR-0034: it fakes the host and the loop instead of stating the op
  contract. The four actions stay a by-hand check.

## References

- ADR-0033, ADR-0034, ADR-0035.
- `ui/rex/lua/gascity.lua`, `ui/rex/lua/gascity/control_center.lua`,
  `ui/rex/lua/gascity/model/rig.lua`, `ui/rex/lua/gascity/model/menu.lua`,
  `ui/rex/lua/gascity/ops/`, `ui/rex/lua/gascity/wire.lua`.
- `pack/tests/check-ui-ops.sh`, `pack/tests/check-ui-probe.sh`,
  `pack/tests/check-ui-layers.sh`, `pack/tests/check-release.sh`.
