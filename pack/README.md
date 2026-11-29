# The rex runtime pack

The operator quickstart is in
[`docs/rex-runtime-pack.md`](../docs/rex-runtime-pack.md). It covers import,
install, auth, upgrades, the source checkout, the release flow, and
troubleshooting.

This directory holds the pack payload and its tooling: `pack.toml`,
`install.sh`, `release.sh`, `commands/`, `doctor/`, and `tests/`.
`commands/status-update/` is `gc <binding> status-update`, which shows the
mayor's status update in a floating Rex pane. `commands/status-dashboard/` is
`gc <binding> status-dashboard`, which asks the mayor in mail, waits for the
reply, then shows it in the window it was run from until `q` is pressed (it
reflows on resize). `commands/dashboard/` is
`gc <binding> dashboard`, which draws a rig's workstreams and their bead graph
in the terminal; it needs `python3` on `PATH`.

A command appears in `gc <binding> discovery` (and so in the Gas City UI's
control center) when its directory holds `run.sh` **and** a `ui.toml`, the way
`commands/hello-world/` does. `ui.toml` sets the menu `title` and `icon`, and
may override `description`; without it the command still runs from the CLI but
stays out of discovery.
