# 0034. The UI extension is a plugin module behind a guarded loader

- Status: Accepted
- Date: 2026-11-30

## Context

ADR-0033 made the extension one file, `ui/init.lua`, and registered
`gascity_control_center` from it. That file is the one Rex loads, so a load
error in it takes the rest of the user's config down with it: Rex skips a bad
call but a syntax error fails the whole load. The Control Center body had grown
to about a thousand lines in that file.

Commit `411cec1` moved the body to `ui/rex/lua/gascity.lua`, a plugin module
that ends in `return { setup = setup }`, and left `ui/init.lua` as the shim Rex
loads. The shim resolves its own directory from `debug.getinfo(1, "S").source`,
prepends `<root>/rex/lua/?.lua` to `package.path`, and `pcall`s
`require("gascity")` plus `setup({})` (`ui/init.lua:16-30`). On failure it
registers a one-item "Gas City UI failed to load" action instead of raising
(`ui/init.lua:36-59`). Commit `b17c1de` taught `ui/install.sh` and the doctor
check the new source layout.

Claiming the split is one issue: ADR-0033's decision is the one-file shape this
change supersedes. The scheduling brief for this change cites ADR-0032 as the
one-file rule, but at this repo ADR-0032 retires `dashboard` and ADR-0033 is the
one-file rule. Neither ADR is renumbered; this one supersedes 0033.

## Decision

The extension has two Lua layers under `ui/`, and both ship from this repo:

- `ui/rex/lua/gascity.lua` is the plugin module and holds the whole body. It
  returns `{ setup = setup }`; Rex calls `setup`, which registers
  `gascity_control_center`.
- `ui/init.lua` is the shim Rex loads. It finds the module, guards the load, and
  registers the fallback action on failure. It holds no Control Center logic.

The split is what buys isolation. The shim is small enough to be obviously
correct, and the plugin can be rewritten without touching the file whose load
error would break the user's config.

The editor follows the split: `.luarc.json` lists `ui/rex/lua/?.lua` in
`runtime.path` (a list of module-search patterns) so LuaLS resolves
`require("gascity")`, `ui/types/amber.lua` declares
`AmberPluginContext`, and `pack/tests/check-ui-layers.sh` fails the release gate
when the layers, the writer, or the editor wiring drift.

`ui/install.sh` remains the only host-side writer (ADR-0019). It stages
`<cache>/<version>/ui/` and writes the config stub plus the marked block. The
doctor's `--fix` shells out to it rather than writing a second installer.

The old cache shape stays readable. `ui/install.sh`'s live-source match and
`pack/doctor/rex-ui/run.sh` still accept a `<root>/init.lua` plus
`<root>/lua/gascity/*.lua` tree, because that is what a machine installed at an
older version has. That shape is retired by the existing migration,
`gc doctor --check rex-gascity-runtime:rex-ui --fix`, which repoints the stub at
the pack's version and stages the current tree. ADR-0033 named that migration;
this ADR keeps it as the one that retires the old reader.

## Consequences

- A broken plugin leaves the rest of the config loaded and offers a
  `gascity_control_center` action that says the UI failed to load. That action
  is guarded on `rex.ui.pick`, so an older server logs instead of raising.
- The installed copy's live source is `<root>/rex/lua/gascity.lua`. A
  `<root>/init.lua` at the installed version is the shim, and reads as
  "installed but failed to load" when the module is missing.
- `ui/AGENTS.md` names the two files and the test seam in the plugin module;
  `rex config check ui/init.lua` remains the by-hand check for the loaded file.
- New Lua logic in the plugin module needs a seam test; the shim's behavior
  (find, guard, fall back) is pinned by `pack/tests/check-ui-loader.sh` and
  `pack/tests/check-ui-layers.sh`.

## Alternatives rejected

- **Keep one file (ADR-0033).** Rejected: the shim is the one file Rex loads, so
  the whole body would still be inside the file whose syntax error takes the
  user's config down. The split is the feature.
- **A build step that bundles the module into `init.lua`.** Rejected, as in
  ADR-0019: it adds a toolchain to the pack for no user-visible change, and it
  reintroduces the one file whose error is unguarded.
- **A second installer path for the doctor's `--fix`.** Rejected, as in
  ADR-0019: two writers drift. The doctor shells out to `ui/install.sh`.
- **Rename the layers into a bundle under `ui/lua/`.** Rejected: `ui/rex/lua/`
  matches the directory the shim puts on `package.path`, and a second path
  would need its own loader rule for no gain.

## References

- ADR-0006, ADR-0019, ADR-0033.
- `ui/init.lua`, `ui/rex/lua/gascity.lua`, `ui/install.sh`,
  `pack/doctor/rex-ui/run.sh`, `.luarc.json`, `ui/types/amber.lua`.
- `pack/tests/check-ui-layers.sh`, `pack/tests/check-ui-loader.sh`,
  `pack/tests/check-ui-probe.sh`.
