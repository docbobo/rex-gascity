# 0035. The UI modules import downward only

- Status: Accepted
- Date: 2026-11-30

## Context

ADR-0034 moved the Control Center body out of the file Rex loads, and
`ui/rex/lua/gascity.lua` was still about a thousand lines mixing three things:

- **Wire.** Pure string work that never touches Rex: `GC_PLACES`, `sh_quote`,
  `marked_script`, `gc_script`, `gc_pane_script`, `b64_decode`, `read_answer`.
- **Executor.** Session routing and the probe block: `session_server`, `probe`,
  `run_marked`, `on_session`, `gc`.
- **Presentation.** Binding and rig parsing, the Control Center model, the
  pickers, `run_command` and `setup`.

That cost twice. The wire helpers are the tested seam, but the only way to
reach them was to load the whole plugin chunk and append a synthetic `return`
list, so a syntax error or a stray `rex.` read in presentation code broke tests
of functions that never touch Rex. And the executor had no port: `probe` was
driven by splicing a hand-built `srv` table into the global `rex`, so "a
nonzero exit is an error, never output" and "the `gc` error names the
positional words" were asserted nowhere.

ADR-0034 fixed two layers and `pack/tests/check-ui-layers.sh` enforced them,
but nothing stopped the new modules from importing upward. The planner's own
warning was that without a rule the split would quietly grow a cycle.

## Decision

The extension is a module tree under `ui/rex/lua/` with one-way imports:

- `gascity.lua` — the plugin module and the presentation. It ends in
  `return { setup = setup }` and registers exactly one action,
  `gascity_control_center`. It requires all three modules.
- `gascity/wire.lua` — the pure wire helpers and their constants. It requires
  nothing and contains no `rex.` token.
- `gascity/kernel/exec.lua` — `session_server`, `probe`, `run_marked` and the
  probe constants. It requires only `gascity.wire`.
- `gascity/kernel/gc.lua` — `on_session` and `gc`. It requires `gascity.wire`
  and `gascity.kernel.exec`, never the plugin.

Imports go downward only: `gascity.lua` → `kernel.gc` → `kernel.exec` →
`wire`. `pack/tests/check-ui-layers.sh` rule 6 enforces that as a static text
scan; it does not execute the modules. The check plants one violation per rule
(an upward require, the plugin imported from a kernel module, a `rex.` token in
`wire.lua`) and keeps `kernel/gc.lua` requiring `kernel/exec.lua` green.

The plugin resolves its own directory and installs a `require` loader that
maps every `gascity.*` name to that directory's files by literal path, so
`require` caches each module in `package.loaded` as usual; it never inserts
that directory into `package.path` (Lua splits `package.path` at `;`, so an
install directory containing one would miss its modules). The shim loads the
plugin with `loadfile` and never touches the search path; a driver that
`require`s the plugin already has it. Doing the resolution in the plugin makes
both loaders work without teaching `ui/init.lua` the module layout.

The tested seam is the module itself. `pack/tests/check-ui-probe.sh` requires
`gascity.wire` for the wire functions and loads the plugin chunk only for
`run_command` and `control_center`; the probe is driven from
`gascity.kernel.exec`. The executor contract is pinned by
`pack/tests/check-ui-exec.sh` against `pack/tests/ui-fake-exec.lua`, an
in-memory twin injected at
`package.loaded["gascity.kernel.exec"]`. No Rex server, live UI or Lua test
framework is needed.

This moves code; it does not rewrite it. Strings, markers, the `--city`
quoting order, the 50 × 0.05 s poll budget and the exit-status semantics are
unchanged, so there is no user-visible behavior change.

## Consequences

- Adding a module means adding it to the release asset list
  (`pack/tests/check-release.sh`) and to the tree `ui/AGENTS.md` names.
  `ui/install.sh` needs no change: `stage_tree` copies the whole `ui/` tree.
- A compatibility reader is untouched. The guarded shim, its fallback action
  and the old installed tree shape keep working; ADR-0034 already named the
  doctor migration (`gc doctor --check rex-gascity-runtime:rex-ui --fix`) that
  repoints an old install at the current tree.
- No on-disk shape changed, so this change adds no `gc doctor --fix` check and
  no `Breaking:` line.
- The layers check is a tripwire on `require` text and `rex.` tokens, not a
  proof: a module reached by `dofile` or a computed name is outside it.

## Alternatives rejected

- **Keep one module.** Rejected: it keeps the tested wire helpers behind the
  whole plugin chunk, so presentation syntax errors and stray Rex reads still
  break their tests, and the executor still has no port to test against.
- **Inject a global `rex` into every test.** Rejected: it is what the probe
  test already did for the executor, and it fakes the host instead of stating
  the contract. The twin is injected at the module's own port.
- **A Lua test framework.** Rejected, as in ADR-0034: it adds a dependency for
  no user-visible change, and the pack's checks run with a bare interpreter
  (or skip with a notice), which is what the release gate needs.
- **A build-time bundle.** Rejected, as in ADR-0019: it adds a toolchain and
  regenerates the file whose error ADR-0034 isolated.
- **Have `ui/init.lua` add `rex/lua` to `package.path`.** Rejected: a driver
  that `require`s the plugin never runs the shim, so the plugin must resolve
  its own modules, and the shim stays agnostic of the module layout.

## References

- ADR-0019, ADR-0034.
- `ui/rex/lua/gascity.lua`, `ui/rex/lua/gascity/wire.lua`,
  `ui/rex/lua/gascity/kernel/exec.lua`, `ui/rex/lua/gascity/kernel/gc.lua`,
  `ui/init.lua`.
- `pack/tests/check-ui-exec.sh`, `pack/tests/ui-fake-exec.lua`,
  `pack/tests/check-ui-probe.sh`, `pack/tests/check-ui-layers.sh`,
  `pack/tests/check-release.sh`.
