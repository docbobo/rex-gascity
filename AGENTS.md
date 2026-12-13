## General

Before editing any file, read it first. Before modifying a function, find every caller. Research before you edit.

## Finding things in code

Prefer structural search over text search. Pick the tool by the shape of the
question, not by habit. Never use `grep`/`fgrep`; use `rg` for text.

| Question | Tool |
| --- | --- |
| "Where does this word/string/file live?" | `rg` |
| "What is this file called?" | `fd` |
| "What is the tree shape to depth N?" | `fd -d N -E .git`, not `find` |
| "What is in this directory, with sizes and modes?" | `ls -la` (or `fd -d 1 -x ls -ld`) |
| "Every place this field is read or written?" | `semgrep` |
| "Which branches/guards touch this condition?" | `semgrep` |
| "Only inside this function/type, and not in tests?" | `semgrep` |
| "Every assignment, call, or declaration of this shape?" | `ast-grep` |
| "Where is this type/function/field declared?" | `ast-grep` |
| "When did this behaviour change, and why?" | `git log -S`, `git show` |
| "What is in this binary?" | `strings -a` |
| "What is in this JSON, or how do I transform it?" | `jq` |
| "How does this 80-line function work?" | `sed -n 'A,Bp'` after locating it |

The code is Go under `provider/`, Lua under `ui/`, shell under `pack/` and
`scripts/`, and Markdown/YAML under `docs/` and `pack/`. Check a tool before
relying on it (`command -v rg fd ast-grep semgrep jq`). Where one is missing,
fall back to `rg` and say so in the task notes.

## `rg` — discovery and free text

Use it when you do not yet know the syntax you are looking for, and for
material with no AST: Markdown, YAML, JSON, README tables, error strings,
generated files, `.git` history via `git log -S`.

- Exclude tests early: `--glob '!*_test.go'`.
- `rg` skips hidden and git-ignored paths during traversal. The code lives in
  the visible trees, so a plain `rg` finds it. What it misses is config and
  state under dot directories (`.gc/`, `.githooks/`, `.github/`, `.agents/`).
  Naming the path explicitly works (`rg pattern .gc`), and so does `--hidden` —
  not `--no-ignore`, since a hidden path may still be tracked (`.githooks/` is,
  `.gc/state/` is not). A hit whose only occurrences are under `.gc/artifacts/`
  is historical output, not source.

## `fd` — names and tree shape

`fd` is the default for "what is this called" and "what is the shape of this
tree". It hides hidden paths by default, as `rg` does, so an unqualified
`fd -e go` finds all 223 Go files and skips the config under `.githooks/` and
`.github/`. Add `-H` when the config matters.

- `fd -d 2 -E .git` replaces `find . -maxdepth 2 -not -path './.git*'`.
- `fd` prints names only, never metadata. For sizes, modes and mtimes use
  `ls -la`; for a whole level in one shot, `fd -d 1 -x ls -ld`.
- Keep `find` for expressions `fd` cannot express: `-newer`, `-perm`,
  `-empty`, and compound `-and`/`-or` predicates.

## `ast-grep` — fast, exact node shapes

Best for declarations and statement-level shapes; roughly 10x faster than
semgrep on a tree this size.

```sh
ast-grep run -p '$X.Sections = $Y' -l go --globs '!*_test.go' provider
ast-grep run -p 'type $T struct { $$$F }' -l go provider
ast-grep run -p 'func ($R *$T) $N($$$A) { $$$B }' -l go provider
ast-grep run -p 'func $N($$$A) $R { $$$B }' -l go provider   # with a return value
```

Limits, all of which fail silently with zero matches:

- Patterns are parsed as statements. Bare expressions (`$S.field`,
  `Key: $V`) are ERROR nodes; match the enclosing statement or use a rule
  file with `kind:`.
- Signatures need the shape: a pattern without `$R` misses every function
  that returns something, and one with `$R` misses void functions.
- Calls need their receiver: `$X.$M($$$A)`, not `$M($$$A)`.
- Field access is `field_identifier`, not `identifier`; a rule on
  `kind: identifier` will not see `s.field`.
- `--globs`, not `--glob`. `-A/-B/-C` give surrounding lines; `--json`
  gives exact ranges for a follow-up `sed`.

## `semgrep` — use sites and scoping

Best for "everywhere this field appears" and for multi-clause questions;
it matches expressions anywhere, including inside `else if`, call arguments
and assignments.

```sh
semgrep scan -e '$S.$FIELD' --lang go --exclude '*_test.go' provider
semgrep scan -e '$X.$METHOD(...)' --lang go --exclude '*_test.go' provider
```

Scope with rule files:

```yaml
rules:
  - id: setter
    languages: [go]
    message: sets the state root
    severity: INFO
    patterns:
      - pattern-inside: |
          func ($R *$T) $N(...) { ... }
      - pattern: $S.$FIELD = $V
```

Limits:

- `metavariable-regex` is a **full match**: use `.*name.*`, not `name`.
- Rule files require `message:` and `severity:`.
- Function patterns need the right variant: `func $N(...) $R { ... }` for
  plain functions, `func ($R *$T) $N(...) { ... }` for methods.
- It cannot match struct field declarations with `-e`; use `ast-grep`.
- It obeys `.semgrepignore` and skips files >1 MB — check the scan summary
  before trusting a zero result.
- Slower than `ast-grep`, and it can report the same line twice; dedupe.
- No docs, YAML or binaries.

## `jq` — JSON

Use `jq` to read, filter or transform JSON: session records, `gc` output,
`.gc/` state, test fixtures. Do not use a Python one-liner to parse or edit
JSON. `jq` starts in milliseconds, keeps the pipeline in the shell, and fails
on malformed JSON instead of quietly producing a value of the wrong shape.

- Pretty-print: `jq . file.json`; compact: `jq -c . file.json`.
- One field: `jq -r '.session' file.json`.
- Filter records: `jq -c '.[] | select(.status == "ready")' file.json`.
- JSON Lines: `jq -c .` reads one record per line; `jq -s` slurps into an
  array.
- Editing in place: write to a temp file and `mv` it, as with any filter.

## Reading code

Locate first, then read only the range: `semgrep`/`ast-grep` for the line
number, `sed -n 'A,Bp'` for the body, `-A/-B/-C` when a few lines suffice.
Do not `cat` a 2000-line file to find one function.

## Cross-check

Both structural tools return success with zero findings when a pattern is
subtly wrong. Treat an empty or surprisingly small result as a bug in the
query: rerun with `rg` or a looser pattern before believing it.

## Parallel tool execution

When the questions are independent, ask them at once. One tool call per
`rg`/`fd`/`semgrep` invocation spends a whole turn per query; a single
`codemode` script runs them together and hands the model one filtered result.

Use `codemode` for this, not repeated direct calls:

```js
const queries = [
  "fd -d 2 -E .git",
  "rg -n 'SessionLabels' --glob 'provider/**/*.go' --glob '!*_test.go'",
  "rg -n 'SessionLabels' --glob '!provider/**'",
];
const results = await Promise.all(queries.map((command) => tools.bash({ command })));
return results.map((text, i) => ({
  query: queries[i],
  hits: text.replace(/(?:^|\n)\[(?:exit \d+|killed after)[^\n]*\]$/, "").trim().split("\n").filter(Boolean).slice(0, 5),
}));
```

- Keep the `queries` array and the results in one order, so result `i` belongs
  to query `i`; zip them back together instead of returning bare output.
- Here `bash` resolves to the command's text, ending in a `[exit N, Xs]` line
  (or `[killed after Ns timeout]`). A command that fails still resolves with
  the error text and a non-zero exit: strip the tail before splitting lines,
  and read it to tell "no matches" from "the command broke". PiG's own `bash`
  tool instead resolves to `{ output, exit_code, ... }`; adapt if this rig
  ever drops its own.
- Filter inside the script. Trim, dedupe, or keep only the first few matches,
  so the model sees a summary rather than every hit. `max_output_tokens` trims
  long output but does not make it useful.
- `Promise.all` rejects on the first call that fails, and the rest are
  cancelled. For tools that reject rather than return an error — `read` on a
  missing file, MCP calls with `isError` — use `Promise.allSettled` and report
  each rejection's `message`.
- Parallelize only independent work. A pattern chosen from an earlier result
  stays sequential; follow-up `sed -n 'A,Bp'` reads over ranges you already
  have can go together in a second script.

The saving is turns: five searches in one script cost one turn and one result,
where five separate calls cost five.

## Diagnose from runtime state first

"Research before you edit" covers a change. "Why does it still do X" is
different: the source says what it intends, and only the running build and the
state it reads say what it does. Answer from runtime state, then source.

- Which binary runs. `pack/bin/gc-runtime-rex:45-46` cache-hits
  `~/.cache/rex-gascity/<pack version>/<os>-<arch>/gc-runtime-rex` and `exec`s
  it. A rebuild that does not bump `[pack] version` in `pack/pack.toml` is a
  no-op. Compare the cached binary's mtime and `git describe` against the commit
  that changed the behavior.
- Which UI runs. `~/.config/rex/gascity-ui.lua` pins a version root under that
  same cache. Rebuilding the repo does not reinstall it; `ui/install.sh` does.
- Which state is read. `provider/internal/provider/statedir.go:18` `stateBase`
  picks the state root, and `:283` `SessionLabels` decides the accepted label
  set. A tab a pre-tag build wrote still resolves instead of being renamed, so
  a stale label is a persisted record, not a rendering bug.

### One reconnaissance turn

Before the first question-specific search: one turn, one call. A single `bash`
with `;` and `===` markers beats a script.

```sh
ls; git log --oneline -12
cat AGENTS.md; cat <area>/AGENTS.md          # the area the symptom names
ls -la ~/.cache/rex-gascity/*/
cat ~/.config/rex/init.lua ~/.config/rex/gascity-ui.lua
ps -o lstart=,args= -p "$(pgrep -f rex-server | head -1)"
```

### Stop searching at five

Five consecutive searches that do not discriminate between two named hypotheses
mean the search is wrong, not slow. Stop, write the hypotheses down, run a state
check. An `rg` whose only hits are under `.gc/artifacts/` is a stop signal, not a
partial answer.

Name the mechanism before the first search: label rendering, label storage, or
binary version. When the user's word for the symptom ("old syntax for display")
matches no symbol, that is the finding — check runtime state instead of searching
for their word.

## Subsystem notes

The rules in this file are repo-wide. Each subsystem also has a nested
`AGENTS.md` with the local invariants and the docs it depends on. Pi loads a
nested context file only when the working directory is inside that subtree, so
read the file before you touch that area:

- `provider/internal/provider/AGENTS.md` — RPP v0 runtime semantics: sessions,
  panes, state, meta, overlays.
- `provider/internal/rex/AGENTS.md` — the `rex` CLI client and the fake the e2e
  suites drive.
- `ui/AGENTS.md` — the Gas City UI Rex extension: its tests, its version
  rule, and the single installer.

## Compatibility debt is a finding

City state is persisted. A restart relabels nothing and rewrites nothing, so an
old-format window, label or record survives a restart in its old format. A
compatibility path is therefore real work, not neutral scaffolding: it is how
an existing record keeps being read until a migration converts it. It is a
review finding only when no migration names who retires it.

Look for: fallback parsers for old fields, version shims, "tolerate missing
field" defaults that exist for old files, dual-read/dual-write, and downgrade
paths.

Keep reading the old shape. Convert it once through a `gc doctor` check's
`--fix` step (run as `gc doctor --fix`), which rewrites the record into the
current format in place. A migration that only reads state written by a
previous build is not a substitute for the reader; it is how the reader is
retired. When a compatibility path has no such migration, flag it as
`compat-debt:` with the old shape, the file:line, and the doctor check that
will convert it. Implementers must not add such paths "just in case".

## Autonomous runs

Agents may work this repo with no person at the keyboard. These rules define
what such a run may decide alone. They also define how it asks for a decision
it cannot make.

### Authority order

1. The task brief sets the work. That is the bead body, the issue, or the PR
   description.
2. This file sets the limits.
3. A task brief cannot grant an exception to a limit here.
4. When the two conflict, the limit wins.

On a conflict, record it in the task notes and do the part the limit allows. Do
not resolve the conflict by guessing what a person would want.

### Asking for a decision

A chat prompt may have no reader. Do not end a run on a question and wait.

When a decision needs a person:

- Do every part that does not need the decision.
- Write the decision, the options, and your recommendation in the task notes.
- Set the task to blocked, or close it with `work_outcome=blocked` and the
  reason.
- Send one mail to the mayor with the task id and a link to the notes.
- Stop. Do not retry in a loop. Do not pick an option that a limit forbids.

A missing tool, a missing credential, or a failing network call is not
permission to skip a check. Say what you could not verify.

### Done in an autonomous run

Done means three things. The change is committed. Every check you can run
passes. The task notes carry the evidence.

Merging is not yours unless the brief says so. Tagging and publishing are never
yours.

Never merge with admin rights, with a bypassed rule, or with a required check
skipped. Never disable branch protection to make a merge possible.

A pending re-review is not an approval. When the verdict is CHANGES_REQUESTED,
the merge waits for a new verdict from that reviewer. A reply to a review
comment does not change a verdict.

## Overlay changes need approval

Every file under an `overlay` directory MUST be approved by Boris before it
lands. This covers this pack's `pack/overlay/`, any `pack_overlay_dirs` entry a
city configures, and their `per-provider/<provider>` subtrees.

Adding, editing, moving, or deleting one of those files needs that approval. So
does adding an overlay directory itself.

An overlay is a patched copy of a file someone else owns. The runtime stages it
over its managed file. It drifts when that managed file changes. It can also
defeat the runtime's own preserve/upgrade check. A pinned version marker in the
overlay stops the runtime from reverting it.

An overlay is a managed exception, not a normal edit. The default answer is an
upstream fix in the owner's repo. An overlay needs a reason that fix cannot
wait.

In an autonomous run: prepare the diff on a branch. Write the managed file, the
reason, and why upstream cannot carry the fix in the task notes. Then stop at
blocked as described above.

Record `Overlay-Approved-By: <who>, <date>` in the commit message only when a
person wrote that approval in the task notes. Never infer approval from a task
brief.

## Verifying claims

Every claim about the Rex provider, RPP v0, or gc behavior needs two sources.
Check it before it lands in code, docs, task notes, or a review. The provider
sources are listed in `provider/internal/provider/AGENTS.md`.

- Cite file and line (gc source) or test name and run (conformance, provider
  tests) for each claim.
- When the two disagree, report the conflict instead of picking one. In an
  autonomous run, repeat both readings in the task notes and in the PR body.
- Label a claim `unverified` when neither source settles it. Do not round it up
  to fact.

When a source is absent (CI, a sandbox, a machine with no gc checkout), do not
block on the read. Mark the claim `unverified`. Say which source was missing.
Then continue. The PR reviewer sees the gap.

## Recording decisions

A decision that has a rejected alternative someone would plausibly propose
again gets an ADR in `docs/adr/`. Keep its `## Alternatives rejected`
section: that is what stops the next review, human or agent, from re-opening
it. Write the ADR in the same PR as the decision. `make adr TITLE="..."`
writes the next one from the template.

Say in the task notes why a decision does not need one. Do not write an ADR
that only restates what the code does.

`docs/` holds reference docs, `docs/adr/`, and `docs/arch/` only. Every doc
in `docs/` and `docs/arch/` is listed in `docs/README.md`. Plans, specs and
research notes live in the task notes, the workflow artifact root, or an issue.

`docs/arch/` holds architecture docs: the target shape of a subsystem, its
diagrams, the facts it was verified against, and the decisions it rests on.
It has no subdirectories. An architecture doc is not a plan: it names no
steps, owners or dates. Each decision in it becomes an ADR when the work is
scheduled. When a formula offers to mirror
a spec into `docs/superpowers/specs/`, keep it under the artifact root. When the
work lands, its decisions go to ADRs and the reference docs absorb the
behavior. `pack/tests/check-doc-links.sh` enforces the layout and the index.

## Legacy formats migrate once, they are not dropped

City state is persisted: a restart relabels nothing and rewrites nothing, so an
old-format label, state dir or record survives a restart in its old format.
Keep reading every shape this pack has written. A change that renames or
reshapes one keeps the reader for the old shape and adds a one-time migration.

- The migration surface is `gc doctor --fix`: a `gc doctor` check reads the old
  record and rewrites it into the current format in place. It is idempotent and
  reports what it converted.
- Put a `Breaking:` line in the PR body that names what the old format becomes
  and the doctor check that migrates it, so the change reaches the release
  notes. Do not tell operators to restart; a restart converts nothing.
- Do not treat an existing legacy path (legacy rungs, fallback dirs, old-format
  readers) as a deletion candidate. Delete it only in the change that proves a
  migration has converted every record the city holds.
- ADR-0022
  (`docs/adr/0022-bracketed-kind-tags-on-rex-labels.md`) already rejects "drop
  the legacy rungs and relabel every live window": the provider does not own
  those windows, and a relabel is an unrelated action against a running
  session. Keep its reader.
- When an ADR records a compatibility decision, keep it until a migration
  retires it; a superseding ADR must name that migration.

## Test-driven development

Work test-first. For a bug, write the test that reproduces the bug before the
fix. Watch it go red. Then write the fix and watch it go green. For a feature,
write one test at the chosen seam. Then write enough code to pass it. Then take
the next slice. Do not write all tests up front.

Every bug fix and behavior change lands with the test that proves it. Proof
means a named test that fails without the change and passes with it. Cite that
test in the task notes, commit, or PR. `make test` must pass before the work is
called done.

The test targets are capped: `GOMEMLIMIT=4GiB`, `ulimit -v 6000000` and
`go test -timeout 10m`. A bare `go test` on the provider package measured
9.5 GB RSS on this host (gcrex-xmcy5tf), so a run from an agent uses
`make test` or repeats the same three numbers. Do not raise them to make a test
pass; find what grows.

An existing test may be the proof when it already fails for the bug. Name it.

The provider and rex e2e suites run against the in-repo fake `rex`, so they
need no Rex install. The fake's coverage and the live-server escape hatch are
in `provider/internal/provider/AGENTS.md` and `provider/internal/rex/AGENTS.md`.

Docs, comments, formatting, and script wiring do not need a new test when the
behavior does not change. Say "no behavior change" in the notes. Name the check
that covers it: `pack/tests/verify.sh`, `actionlint`, or `shellcheck`.

When the environment cannot run the test (no rex binary, no gc on PATH), say so
in the notes and make CI run it. Do not write a test that cannot fail.

## Git hooks

Commit hooks are versioned in `.githooks/`. Enable them once per clone:

```sh
make hooks
```

That sets `core.hooksPath=.githooks`. The `pre-commit` hook runs
`golangci-lint` on the Go files staged for commit. It blocks the commit on
findings. In a fresh clone or CI sandbox, run `make hooks` before the first
commit. A git worktree shares the repo config, so it usually needs no second
run.

Do not bypass a hook with `--no-verify` to get past a finding. Fix the finding.
Use `--no-verify` only when the hook itself is broken. Record why in the task
notes.

`provider/.golangci.yml` pins the enabled linters (errcheck, govet,
ineffassign, staticcheck, unused) and the exclusion policy. Run the whole
module by hand from `provider/`:

```sh
cd provider && golangci-lint run ./...
```

## Build workflows

Pick the entrypoint from the artifact that already exists. Do not rerun an
approved upstream stage. A continuation entrypoint starts at its own stage and
hands off downstream.

- Idea only: `build-basic`, or `superpowers-build` for the Superpowers skills.
- Requirements written: `build-from-requirements`.
- Requirements approved: `build-from-plan`.
- Plan approved: `build-from-decompose`.
- Implementation convoy ready: `build-from-convoy`, or `implement` for a
  convoy-only drain.
- Implementation evidence ready: `build-from-review`.
- One bead: plain `gc sling`. A convoy of beads: `implement`.
- GitHub issue: `github-issue-fix`. Diff or PR: `review` or
  `github-pr-review`.

Launch only cataloged formulas. The `*-base`, `*-item`, `planning-base`,
`decomposition-base`, `fix-convoy`, and `superpowers-implementation` entries
are internal contracts. A parent formula selects them.

### Always publish

Every finished task ends with a pushed branch and an open PR. A local commit or
worktree does not count as delivery.

Build launches always pass:

    --var push=true --var open_pr=true

Plain `gc sling` work has no publish stage. The worker pushes its branch and
opens the PR before closing the bead. Record the PR URL in the bead.

If the push or PR fails, do not close the bead. Record the failure in the bead
and report it blocked.
