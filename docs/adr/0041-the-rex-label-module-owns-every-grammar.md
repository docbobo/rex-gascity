# 0041. The Rex label module owns every grammar

- Status: Accepted
- Date: 2026-12-01

## Context

One **Rex label** concept, three levels and five grammars, spread over four
files:

- `provider/internal/provider/label.go` declared the tag constants and
  `legacyRigTabPrefix`, and owned only the pane grammar (`newPaneParts`,
  `splitPaneLabel`);
- `provider/internal/provider/sessionname.go` owned the session grammar
  (`rexSessionLabel`, `legacySessionLabel`, `cityOfSessionLabel`,
  `sameCityLabel`) and the town tab;
- `provider/internal/provider/launch_identity.go` rendered the tab shapes
  (`tabLabel`, `legacyRigTabFor`, `legacyTabLabelFor`);
- `provider/internal/provider/migrate.go` re-derived all of them to retag
  stored bindings (`preTagCity`, `pretagTabLabel`, `pretagPaneLabel`).

Answering "what does this label name" was a four-file walk, and the same
branches — the `[rig] ` tag, the `Rig: ` prefix, `__town`, the bare pin, the
tagged/untagged pane forms — were written twice: once for live resolution and
once for stored records. ADR-0022 requires both to keep reading the old shapes
forever, so the duplication could not be deleted. It could only be collapsed
into one implementation with the grammar as an input.

## Decision

`provider/internal/provider/label.go` is the label module. It holds `label`,
`labelKind`, `labelGrammar`, `renderLabel`, `parseLabel`, `parseLabelGrammar`
and `sameLabel`, with the grammar as a parameter:

- `renderLabel(l label)` writes a session, tab or pane label under `l.Grammar`;
- `parseLabel(kind, s)` tries every grammar the pack has written for that kind
  and records which one matched;
- `parseLabelGrammar(kind, g, s)` reads one grammar exactly, so "what did the
  old build write" is a parameter, not a memory;
- `sameLabel(kind, a, b)` folds two spellings of one object (`[city] c` and
  `gc:c`).

The live resolver (`rexSessionLabel`, `legacySessionLabel`,
`cityOfSessionLabel`, `sameCityLabel`, `townTabLabel`, `tabLabel`,
`legacyRigTabFor`, `legacyTabLabelFor`, `identityMatch`) and the migration
reader (`pretagRecordNeeds`, `tabFromStored`, `paneFromStored`) call the same
functions. The four files keep their public functions, so callers change not at
all; what collapses is the duplicated branch work.

The versioned retag step stays where it is. This change moves the migration
*reader* behind the module and adds no migration step.

## Consequences

- Every historical shape stays readable by the same call for a live window and
  a stored record: `[city] c`, `gc:c`, `[rig] r`, `Rig: r`, `__town`, the bare
  pin, the bare rig, `[agent] (name)`, `[agent] (#bead) #id`, `agent (name)`,
  the escaped `(\#seat)` suffix, and a clamped tab (ADR-0022). The round-trip
  table in `label_grammar_test.go` is the proof.
- Clamping is per form, as before: a session label is never clamped, a tab is
  clamped to `maxRexLabel`, and a pane keeps its shortening ladder in the
  writer that fits it. The `#<id>` tail stays display-only.
- The grammar constants (`legacyRigTabPrefix`, `legacyTownTab`,
  `townTabFallback`, the tag characters) are package-private and stated once.
- The migration stays idempotent and resumable per step (ADR-0030);
  `migrate_test.go` runs the same records twice and converts nothing the second
  time.
- Follow-up named by this ADR: retiring the pre-tag reader is a later
  `gc doctor --fix` check that rewrites the stored record into the current
  spelling. That migration is not part of this change, and the reader stays
  until it exists.

## Alternatives rejected

- **Keep the four files and the duplicated branches.** They drift: the same
  grammar was fixed twice, and ADR-0022 guarantees the second copy can never be
  deleted. Keeping both makes the next grammar change a four-file edit with two
  independent proofs.
- **Drop the legacy rungs and relabel every window.** ADR-0022 already rejects
  it: the provider does not own those windows, and a relabel is an unrelated
  action against a running session.
- **Move the retag step under `gc doctor --fix` in this change.** A migration
  that also changes its own trigger cannot be verified by "run it twice". The
  doctor retirement needs this module proven stable first; it lands as its own
  later change whose reader is this module.
- **Put the label module in a new package.** Both the resolver and the
  migration need `*Provider` and `SessionName`, so a new package would only add
  an import cycle or a projection layer for string grammar with no external
  dependency.
- **Let the migration keep its own helpers and call `renderLabel` only.**
  Two parsers is exactly the drift this ADR removes; the reader must use
  `parseLabelGrammar` so the spellings have one owner.
