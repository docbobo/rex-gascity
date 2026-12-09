## Scope

`provider/internal/provider/` is the runtime provider. It implements RPP v0 for gc —
sessions, panes, state, meta, identity, overlays — and drives the `rex` CLI
through `provider/internal/rex`. The repo-wide rules in the root `AGENTS.md` apply here;
this file adds only local invariants.

## Claims need two sources

The root rule ("Verifying claims") is strictest in this package. Before a change
to provider behavior lands, check it against both:

- The pinned gc checkout (`$GASCITY_SRC`, default `/Volumes/Sources/gascity`,
  tag `v1.5.1`): `internal/runtime/exec/`, `internal/runtime/protocol.go`,
  `docs/reference/exec-session-provider.md`.
- The executable checks: `make conformance` (`gc runtime conformance`) and the
  provider tests, unit and fake-backed e2e (`make test`).

Adding or changing a provider method means updating `docs/rex-provider.md`
(behavior, limits) and, when the op table or a handshake token changes,
`docs/REX-CONTRACT.md` §9, in the same change. The behavior lands with the test
that pins it; conformance must stay green. ADR-0011 records why the herdr-core
parity docs were retired.

## Invariants

- `provider/internal/provider/namespace.go` is the one place that states the
  canonical-first dir/label rule for city state and Rex session labels. New
  namespace behavior starts there.
- `provider/internal/provider/overlay.go` stages pack overlays (`runtimeMirrorDir =
  ".gc"`, `perProviderDir = "per-provider"`). Overlay files are managed
  exceptions — see the root "Overlay changes need approval" rule. Do not add or
  edit one without Boris's written approval.
- The provider answers `unknown`, never `dead`, when it cannot be sure of agent
  liveness (`agentsnapshot.go`).
- `readObservationViews` is the one constructor a read-only observation calls
  (`listenerviews.go`); a mutating path constructs `newOpViews(p.client)` so its
  reads stay live (ADR-0044). A new read op picks its memo deliberately, and a
  new mutating caller of `is-running` uses `isRunningLive`.

## Tests

- The provider e2e suites run against the in-repo fake `rex`
  (`provider/internal/rex/fakerex`). Run them with `make test-e2e`; `make test` includes
  them because the fake is the default when `REX_E2E` is unset.
- `REX_E2E=1` (or `REX_E2E=live`) selects the live server and is the escape
  hatch, not the normal path.
- A behavior change lands with the named test that fails without it. See the
  root "Test-driven development" rule.
