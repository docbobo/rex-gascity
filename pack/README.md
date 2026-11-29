# The rex runtime pack

The operator quickstart is in
[`docs/rex-runtime-pack.md`](../docs/rex-runtime-pack.md). It covers import,
install, auth, upgrades, the source checkout, the release flow, and
troubleshooting.

This directory holds the pack payload and its tooling: `pack.toml`,
`install.sh`, `release.sh`, `commands/`, `doctor/`, and `tests/`.
`commands/status-update/` is `gc <binding> status-update`, which shows the
mayor's status update in a floating Rex pane. `commands/status-update-v2/` is
`gc <binding> status-update-v2`, which asks the mayor in mail, waits for the
reply, then shows it in the window it was run from until `q` is pressed (it
reflows on resize). `commands/dashboard/` is
`gc <binding> dashboard`, which draws a rig's workstreams and their bead graph
in the terminal; it needs `python3` on `PATH`.
