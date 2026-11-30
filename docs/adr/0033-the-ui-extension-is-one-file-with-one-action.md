# 0033. The UI extension is one file with one action

- Status: Superseded by ADR-0034
- Date: 2026-11-29

## Context

The extension was a loader `ui/init.lua` plus 24 Lua modules under
`ui/lua/gascity/`: `actions.lua` registered `gascity_mail_mayor`,
`gascity_sendm`, `gascity_doctor`, `gascity_rigs` and the status action, and
`codec.lua`, `status.lua`, `client.lua`, `mail.lua`, `send.lua`, `rigs.lua`,
`run.lua`, `report.lua`, `probe.lua` and `machine.lua` carried the rest.

Commit `f031470` removed that tree. The commits after it built one file,
`ui/init.lua`, that registers one action, `gascity_control_center`. The Control
Center lists the rigs of the city the session runs in and runs `gc` commands in
a floating pane of the session's own server. ADR-0001 framed the status action's
row format; that action no longer exists.

`ui/AGENTS.md` is the code guide, `ui/version` keys the cache, and
`ui/types/rex.lua` holds editor type definitions. `ui/install.sh` installs the
`ui/` tree into `<cache>/<version>/ui/` and edits only `init.lua` (ADR-0019).

## Decision

`ui/init.lua` is the whole extension. It registers `gascity_control_center` and
nothing else. The `ui/version` file equals `[pack] version` and names the cache
directory the installer stages.

The doctor check and the installer keep reading a cache tree whose actions come
from `lua/gascity/*.lua`. That shape only exists on a machine that installed the
multi-file extension at an older version; the reader is retired when a
`gc doctor --check rex-gascity-runtime:rex-ui --fix` repoints the stub at the
pack's version.

## Consequences

- The extension has one action and no settings file. `gascity_mail_mayor`,
  `gascity_sendm`, `gascity_doctor`, `gascity_rigs` and the status action are
  gone. `gc <binding> status-update` remains a provider command; the Control
  Center lists the city's commands and runs it there.
- The installer stages one tree and the release asset carries it. No build step
  turns a bundle into the extension.
- Detection matches any `gascity_*` action, so it does not depend on the action's
  name.

## Alternatives rejected

- **Keep the multi-file tree.** It was removed deliberately. The Control Center
  is one screen of one file, and the modules that served the removed actions had
  no caller left.
- **Keep the removed actions as thin wrappers.** Each one had its own probe,
  codec and renderer; keeping the wrappers keeps that machinery alive for no
  user-visible feature.
- **A build step that bundles the modules into one file.** ADR-0019 already
  rejected a bundle that "needs a build step for no user-visible gain". The one
  file is written by hand, so no build step exists.
