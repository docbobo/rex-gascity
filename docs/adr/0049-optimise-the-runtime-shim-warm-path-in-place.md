# 0049. Optimise the runtime shim warm path in place

- Status: Accepted
- Date: 2026-12-13

## Context

`pack/pack.toml:7-8` names `bin/gc-runtime-rex` as the rex runtime command. The
separator makes gc run the shipped file relative to the pack dir, so every
provider operation goes through this shell script: one `GC_NO_API=1 gc session
list` over 7 sessions exec'd it 35 times on 2026-12-13. On a cache hit the
script does no network I/O and ends in `exec "$binary" "$@"` against a 1-2 ms
cached binary, but before that exec it spawned four external processes:

- `dirname` to find its own directory (`pack/bin/gc-runtime-rex:13`);
- `awk` to read `[pack] version` (`pack/bin/gc-runtime-rex:18-26`);
- `uname -s` and `uname -m` for the platform cache key
  (`pack/bin/_lib.sh:38-51`).

Warm calls measured 7-10 ms, so the shim added roughly 5-8 ms of pure overhead
per provider op.

## Decision

We keep the self-installing, pack-relative shim as the runtime entry point and
optimise its warm path in place with POSIX shell builtins:

- the script directory comes from parameter expansion (`${0%/*}`), with the
  `command -v` builtin resolving a bare `$0`;
- `[pack] version` is read by a builtin-only `gc_pack_version` in
  `pack/bin/_lib.sh`, which the shim now shares with the doctor scripts;
- `gc_runtime_platform` splits one `uname -sm` result instead of spawning
  `uname -s` and `uname -m`.

`gc_pack_toml_value` stays awk-based for `gc_runtime_command` and the doctor's
arbitrary-section reads; only the per-op path is builtin-only. The shim's
contract is unchanged: the same stdout RPP channel, the same stderr cause
lines, the same exit codes, the same 25 s first-use bound, the same cache
layout and version key, and `[pack] version` in `pack.toml` stays the single
source of truth. `pack/tests/check-runtime-shim.sh` makes the spawn budget
deterministic (zero `dirname`, zero `awk`, exactly one `uname -sm` on a warm
call) and pins the new version reader's output against the old awk extractor
for every `pack.toml` shape the pack has written, including the no-spawn
property.

This change adds no persisted format, so no `gc doctor --fix` migration is
required.

## Consequences

One `uname -sm` remains on the warm path; the other three spawns are gone, and
a warm `protocol` call measures about 4 ms instead of 7-10 ms. The doctor
scripts share the builtin reader, so an editor of `_lib.sh` must keep it in step
with `install.sh:37-43`; the equivalence table in
`pack/tests/check-runtime-shim.sh` fails if it drifts. A bare `$0` now resolves
through PATH, or fails with a `gc-runtime-rex:` cause instead of silently using
the caller's cwd. The cold install path, `install.sh`, the cache layout and gc's
deadlines are untouched.

## Alternatives rejected

- **Delete the shim and point `[runtimes.rex] command` at a cached binary.** gc
  resolves the command before any cache can be warmed, and the version-keyed
  cache path cannot be computed without reading `pack.toml`. The shim is that
  reader; deleting it would move a 25 s network install into gc's own startup.
- **Install a launcher on PATH.** The pack-relative command is how gc keeps
  ownership of its own runtime and its cache key. A PATH launcher invites
  version skew and PATH shadowing (which `install.sh` already warns about).
- **Cache the platform token under the cache root.** A persisted derived file
  needs invalidation, and the warm path is read-only. One `uname -sm` is
  cheaper than a file read plus staleness rules, and it cannot go stale when
  the host is upgraded or emulated.
- **Generate `pack/bin/version`.** It duplicates the single source of truth in
  `pack.toml`, needs a build step and a sync check, and a stale generated file
  is a release risk.
