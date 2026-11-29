# 0027. One Go module in provider/ driven by a root Makefile

- Status: Accepted
- Date: 2026-11-29

## Context

The repo ships three deliverables: the provider binary `gc-runtime-rex`, the gc
pack (`pack/`) and the Gas City UI extension (`ui/`). The Go module (`go.mod`,
`cmd/`, `internal/`) sat at the repo root beside repo-wide tooling, so the tree
did not show which files belong to the provider (issue #141).

## Decision

We keep one Go module and move it, with `.golangci.yml`, into `provider/`. The
module path stays `github.com/docbobo/rex-gascity`, so no import changes. The
root `Makefile` stays the single entry point and runs `go -C provider …` with
absolute `-o` paths, so `bin/gc-runtime-rex` and the release `dist/` assets
keep their root locations. CI, the release workflow, the pre-commit hook and
the pack scripts use `go -C provider` or `working-directory: provider`.

## Consequences

- `pack/`, `ui/` and `provider/` read as peer deliverables.
- Go commands run from the root need `go -C provider`. Commands run inside
  `provider/` are unchanged.
- A relative `-o` under `go -C` writes into `provider/`. Every build output
  must be an absolute path.
- Breaking: `go install github.com/docbobo/rex-gascity/cmd/gc-runtime-rex@<ref>`
  no longer builds, because the module root is not the repo root. Install with
  `pack/install.sh`, or `pack/install.sh --from-source` from a checkout. No
  city state changes, so no restart is needed.

## Alternatives rejected

- **`runtime/` as the name**: it collides with gc's own
  `internal/runtime/exec/…`, which the docs cite throughout. "Runtime" stays
  gc's concept, and "provider" is ours (`GLOSSARY.md:3`,
  `docs/rex-provider.md`). The owner chose `provider/` (mail `gcg-184321`).
- **`go/` as the name**: it names a language, while its peers `pack/` and `ui/`
  name deliverables.
- **`gc-runtime-rex/` as the name**: it names one binary, not the module, and
  gives `gc-runtime-rex/cmd/gc-runtime-rex/`.
- **A Makefile inside `provider/` with a delegating root Makefile (approach
  B)**: most targets are not Go-only (`verify`, `adr`, `hooks`, `check`,
  `conformance`, `timings`). They would stay at the root or reach back with
  `../`, so the paths would live in two places.
- **A module per deliverable**: neither `pack/` nor `ui/` has Go to put in
  one.
- **Renaming the module path to `…/rex-gascity/provider`**: it rewrites every
  import and gains nothing for readers. The issue puts it out of scope.
- **Leaving the layout and documenting the asymmetry (approach C)**: the tree
  still does not show which files belong to which deliverable, which is the
  problem #141 states.
