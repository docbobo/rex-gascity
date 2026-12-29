# 0053. Tab rules place an agent's pane

- Status: Proposed
- Date: 2026-12-28

## Context

ADR-0013 maps one **Rig** to one Rex **Tab**. `tabLabel`
(`provider/internal/provider/launch_identity.go`) hard-codes it in three
branches: the town tab for a town start, `[rig] <GC_RIG>` when gc sends a rig,
otherwise `[rig] ` plus the session name before `--`. No configuration can
change it.

Issue #462 asks to split one rig's agents across tabs, for example long-lived
crew in one tab and pool workers in another. Today the split can only happen by
accident. A renamed rig tab keeps the panes that already have a binding, but
every fresh start opens a second `[rig] <rig>` tab. Moving a pane by hand is
unsafe, because `stillBound` (`binding.go`) requires the pane to stay in the
window its binding records. A moved pane reads as dead and gc starts a
duplicate. The issue proposes one env key, `GC_REX_TAB`, that an agent sets in
its `agent.toml`.

What a fix must work within:

- A tab label is read back only by exact match against the stored binding, or,
  with no binding, by the pane identity in any tab (`findInView`). Nothing
  resolves a pane by what the tab label means.
- A start is the only op with the session's env. `stop`, `is-running` and the
  other ops get gc's process env and the session name, and the env differs
  between the controller, session processes and nudge pollers
  (`docs/REX-CONTRACT.md`, "No city in an RPP invocation").
- gc's `city.toml` and `pack.toml` reject unknown keys as fatal
  (`internal/config/undecoded.go` at gc v1.5.1). `[runtimes.<name>]` takes only
  `command`, `protocol` and `prompt_delivery`. A runtime cannot keep its own
  settings in gc's config.
- gc puts `GC_CITY_PATH` in every start config and gives it to pack doctor
  scripts (`internal/citylayout/runtime.go`, `internal/doctor/pack_checks.go`
  at v1.5.1).

## Decision

**Tab rules** choose a start's tab. A rule is a `[[tab_rule]]` table. Its
`match` conditions are regexes that must all hold, and its `tab` template is the
whole tab label. First match wins.

```toml
# built-in defaults (embedded; the same syntax as a city's rules)
[[tab_rule]]
match.env.GC_RIG = '.+'
tab = "[rig] {env.GC_RIG}"

[[tab_rule]]                     # no match: the catch-all
tab = "[city] {city}"
```

- A city's rules live in `<city root>/rex.toml`. The city root is
  `GC_EXEC_CITY_PATH`, else the start env's `GC_CITY_PATH`. The rules are
  evaluated before the defaults. With no file, only the defaults apply, and
  every tab label is the one written today.
- The rules match on `match.env.<KEY>` (any start-env key; unset and empty are
  the same), `match.name` (the session name) and `match.city` (the city name).
  A template can use `{env.<KEY>}`, `{name}` and `{city}`. `{city}` is the city
  name, or `Gas City` when the process has none. A template can only read
  `GC_*` keys, never `GC_INSTANCE_TOKEN`, so a secret cannot reach the sidebar.
- A rule whose `tab` renders empty does not match.
- **The last rule is the town tab.** A start that reaches the catch-all gets the
  **Town tab**, and only that tab is placed first when it is created. This
  replaces the separate `isTownStart` check at the tab level. A city can end
  `rex.toml` with its own catch-all to rename its town tab. A rule after a
  catch-all is a load error.
- The provider evaluates the rules only in `start`, from a fresh read of
  `rex.toml`, and stores the result in the binding. Every later op uses the
  stored tab. A start that finds no binding also searches every tab for the
  pane identity, so a pane left in a tab an earlier rule chose is still found.
- A file that does not load (bad TOML, a bad regex, a disallowed placeholder, a
  rule after a catch-all) is ignored as a whole. The start uses the defaults
  and writes one warning line. The `rex-tab-rules` doctor check reports the same
  error from the same loader, and warns about a rule with no `GC_RIG`
  condition ahead of the catch-all, since it captures town starts.

A rule-made label is canonical. The tagged-labels migration step does not
rename a stored tab label that the city's rules can produce.

## Consequences

- #462's case is one rule, for example
  `match.env.GC_TEMPLATE = '/crew$'` with `tab = "crew"`. An agent that wants
  to choose its tab itself sets an env key in `agent.toml`, and one rule
  reads it: `match.env.GC_REX_TAB = '.+'` with `tab = "{env.GC_REX_TAB}"`.
- A rule edit moves no running pane. It applies to the next start of each
  agent. A tab is only renamed by restarting the agents in it.
- `{rig}` is `GC_RIG` and nothing else. An agent whose `dir` is not a
  configured rig gets an empty `GC_RIG` from gc but a `<dir>--<agent>`
  session name. Today it lands in a made-up `[rig] <dir>` tab. Under the
  defaults it lands in the town tab. That is a behavior change for new starts
  only, and it corrects a guess: gc says the agent has no rig.
- The pane label's own town form (`paneLabelForAgent`) and the legacy readers
  (`Binding.tabLabel` and `resolveLabels` with no start env) keep the
  name-based rule. They read records and windows older builds wrote, and rules
  never run there.
- The provider takes its first third-party module, a TOML parser. `go.sum`
  appears and Renovate tracks it.
- `unverified`: what gc puts in `GC_TEMPLATE` for crew and pool sessions in a
  live city. The values in `docs/REX-CONTRACT.md` come from one capture. The
  implementation adds a test that decodes a real start payload.

## Alternatives rejected

- **`GC_REX_TAB` alone (#462's patch).** It covers one case, needs every agent
  to opt in through its `agent.toml`, and leaves the town and rig rules
  hard-coded beside it. As a rule over `match.env`, it still works.
- **Rules in `city.toml` or `pack.toml`.** gc v1.5.1 rejects unknown keys as
  fatal, and a runtime declaration has no settings table. This needs an upstream
  gc change first.
- **An account-level file (`~/.config/...`).** A city's tab layout belongs with
  the city, and `GC_CITY_PATH` reaches every start and every doctor check
  without a second scoping key.
- **A separate kind tag field (`tag = "rig"`, `name = ...`).** The tag is only
  ever read by the migration step. One `tab` field makes the defaults ordinary
  text, and a user writes the label they want.
- **A `fixed` or `first` key to protect the town tab.** It is a second ordering
  mechanism beside first-match-wins. Making the catch-all the town tab ties the
  label and the front placement to one match, so a user rule can claim a
  city-scoped agent but cannot make its tab behave like the town tab.
- **A derived `pool` or `agent` match field.** It rebuilds gc's name shape to
  guess facts gc already sends in the env. A rule matches `GC_TEMPLATE`
  instead.
- **Falling back to the session name when `GC_RIG` is empty.** gc sets `GC_RIG`
  exactly when it resolves a rig (`cmd/gc/template_resolve.go:350` at v1.5.1).
  A name prefix with no rig is not a rig.
- **Evaluating rules on every op.** The ops after `start` have no session env,
  and their process env differs by caller. Two callers could compute two tabs
  for one pane.
- **Relabelling live tabs when a rule changes.** The provider does not own the
  windows' arrangement, and ADR-0022 already rejects relabelling a running
  session's windows.
