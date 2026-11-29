package provider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/docbobo/rex-gascity/internal/rex"
)

// This file is the versioned state migration. A city records how far it has
// been converted in <city dir>/format-version; a doctor run walks every city
// dir under the state base and runs the ordered steps from that version to
// StateVersion, independently per city. Nothing writes at the base dir itself.
//
// A step is the unit of resumability: the marker advances only after the step
// returns without error and leaves no manual work, one step at a time, so a run
// that dies resumes at the next step instead of re-doing work or skipping it. A
// step that reports manual work has not converted the old shape; writing the
// marker anyway would make the next run skip the step and report the city clean
// while the old shape remains. A city whose Rex server is
// unreachable stops at the step that needs it while its record-only steps stay
// applied, and the other cities keep going.
//
// The ordered steps below convert the pre-tag spellings ADR-0022 introduced.
// ADR-0029 splits the state-dir merge from the live-label rewrite so either can
// be retried on its own. A future format change adds one table entry.

// StateVersion is the newest state format this build writes. A city with no
// marker is version 0, the pre-marker generation.
const StateVersion = 2

// stateVersionFile is the per-city marker at the city dir root, beside lock/
// and bindings/. It is a plain integer, never a meta/ record (those are
// sha256(name) JSON).
const stateVersionFile = "format-version"

// MigrationStep is one ordered, idempotent state conversion. Version is the
// generation the step produces. Run must be safe to call again on a city that
// already carries the shape: it re-checks instead of corrupting, so a crashed
// run can resume. A Run that wraps rex.ErrUnavailable leaves the city's marker
// where it was and is retried on the next run.
type MigrationStep struct {
	Version int
	Name    string
	Run     func(ctx context.Context, p *Provider) (StepResult, error)
}

// StepResult reports what one step touched or could not finish.
type StepResult struct {
	// Touched names the artifacts the step changed.
	Touched []string
	// Manual names work the step will not do for the operator. A step that
	// reports manual work has not converted the old shape: the runner stops the
	// city before this step's marker instead of advancing past it.
	Manual []string
}

// migrationSteps is the one ordered table. Step N runs only for a city whose
// recorded version is below N; it may depend on the shape the previous step
// produced, so the runner never skips a version.
var migrationSteps = []MigrationStep{
	{Version: 1, Name: "merge-fallback-state", Run: stepMergeFallbackState},
	{Version: 2, Name: "tagged-labels", Run: stepTaggedLabels},
}

// MigrateOptions selects planning versus applying and bounds the steps.
type MigrateOptions struct {
	// DryRun plans without touching any city or the marker.
	DryRun bool
	// Doctor asks the caller to render the pack doctor protocol. It has no
	// effect on the migration itself.
	Doctor bool
	// From treats a city as already at least this version (never rewinds a
	// city that is further ahead).
	From int
	// To stops after this version. Zero means StateVersion.
	To int
	// ProviderOptions are applied to every per-city provider built for the run
	// (for example WithWarnings).
	ProviderOptions []Option
}

// CityStep is one step in a city's plan or result.
type CityStep struct {
	Version int      `json:"version"`
	Name    string   `json:"name"`
	Touched []string `json:"touched,omitempty"`
}

// CityMigration is one city's state in a migration report.
type CityMigration struct {
	// City is the city the dir holds. For the legacy "default" dir it is
	// derived from the records' session labels, because the dir name alone does
	// not name the city.
	City string `json:"city"`
	// Dir is the city's state directory.
	Dir string `json:"dir"`
	// From is the version found before this run.
	From int `json:"from"`
	// To is the marker the run reached. In a dry run it equals From.
	To int `json:"to"`
	// Steps names the steps that applied, or that would run in a dry run. A
	// step that reported manual work is not listed: it did not apply, and the
	// marker is still before it.
	Steps []CityStep `json:"steps,omitempty"`
	// Manual names work this run leaves to the operator. A non-empty set stops
	// the city before the step that reported it.
	Manual []string `json:"manual,omitempty"`
	// Deferred is the step a city stopped short of because Rex was
	// unreachable. The marker stays before that step.
	Deferred string `json:"deferred,omitempty"`
	// Blocked is the step a city stopped before because the step reported
	// manual work it will not do (a label collision, a stale window, two
	// state markers). The marker stays before that step, so the next run
	// retries it instead of reporting the city clean.
	Blocked string `json:"blocked,omitempty"`
	// Err is a hard failure that stopped this city. Other cities keep going.
	Err string `json:"err,omitempty"`
}

// MigrationReport is one migrate run's answer.
type MigrationReport struct {
	DryRun bool            `json:"dry_run"`
	Cities []CityMigration `json:"cities"`
}

// Pending reports whether any city still has a step to run or a manual step.
func (r MigrationReport) Pending() bool {
	for _, c := range r.Cities {
		if len(c.Steps) > 0 || len(c.Manual) > 0 || c.Deferred != "" || c.Blocked != "" {
			return true
		}
	}
	return false
}

// Behind reports whether any city stopped below the newest version.
func (r MigrationReport) Behind() bool {
	for _, c := range r.Cities {
		if c.To < StateVersion {
			return true
		}
	}
	return false
}

// Failed reports whether any city hit a hard error.
func (r MigrationReport) Failed() bool {
	for _, c := range r.Cities {
		if c.Err != "" {
			return true
		}
	}
	return false
}

// MigrateCities walks every city dir under the state base and advances each one
// independently. A per-city failure is reported in the city's entry, not
// returned: one stalled city must not hold the others back. An unreadable base
// is returned as an error.
func MigrateCities(ctx context.Context, newClient func(city string) rex.Client, opts MigrateOptions) (MigrationReport, error) {
	if opts.To == 0 {
		opts.To = StateVersion
	}
	if opts.To < 0 || opts.To > StateVersion {
		return MigrationReport{}, fmt.Errorf("migrate: --to %d is outside 0..%d", opts.To, StateVersion)
	}
	if opts.From < 0 || opts.From > StateVersion {
		return MigrationReport{}, fmt.Errorf("migrate: --from %d is outside 0..%d", opts.From, StateVersion)
	}
	if opts.From > opts.To {
		return MigrationReport{}, fmt.Errorf("migrate: --from %d is after --to %d", opts.From, opts.To)
	}

	base, err := stateBase()
	if err != nil {
		return MigrationReport{}, err
	}
	dirs, err := cityStateDirs(base)
	if err != nil {
		return MigrationReport{}, err
	}

	rep := MigrationReport{DryRun: opts.DryRun, Cities: make([]CityMigration, 0, len(dirs))}
	for _, dir := range dirs {
		cm, err := migrateCity(ctx, newClient, dir, opts)
		if err != nil {
			return rep, err
		}
		rep.Cities = append(rep.Cities, cm)
	}
	return rep, nil
}

// cityStateDirs lists the per-city state dirs under base. A name is trusted
// only when decodeSafeName round-trips through safeName, so a stray or
// hand-made directory never becomes a city.
//
// A dir is a city when it carries a version marker or at least one binding
// record, plus the legacy "default" dir which is always inspected because it
// may hold another city's records to merge. An empty stray dir (a leftover
// fake test city) is left alone: writing a marker into it would invent state.
//
// The legacy "default" dir is not its own canonical when its records name a
// city: the pinned dir safeName(city) is canonical, and "default" is a source
// the merge step drains into it. Resolving that here keeps the walk from
// treating "default" as canonical and merging the real city into it.
func cityStateDirs(base string) ([]string, error) {
	entries, err := os.ReadDir(base)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("migrate: read state base %s: %w", base, err)
	}
	seen := map[string]bool{}
	var dirs []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		city, ok := decodeSafeName(name)
		if !ok || safeName(city) != name || hasControl(city) {
			continue
		}
		dir := filepath.Join(base, name)
		canonical := dir
		if name == "default" {
			if derived := effectiveCity(dir, "default"); derived != "default" {
				canonical = filepath.Join(base, safeName(derived))
			}
		}
		if seen[canonical] {
			continue
		}
		if name != "default" && !cityDirHasState(canonical) {
			continue
		}
		seen[canonical] = true
		dirs = append(dirs, canonical)
	}
	sort.Slice(dirs, func(i, j int) bool {
		iDefault := filepath.Base(dirs[i]) == "default"
		jDefault := filepath.Base(dirs[j]) == "default"
		if iDefault != jDefault {
			return !iDefault
		}
		return dirs[i] < dirs[j]
	})
	return dirs, nil
}

// cityDirHasState reports whether dir already holds city state worth walking:
// a version marker or at least one binding record.
func cityDirHasState(dir string) bool {
	if fileExists(cityVersionPath(dir)) {
		return true
	}
	entries, err := os.ReadDir(filepath.Join(dir, "bindings"))
	return err == nil && len(entries) > 0
}

// migrateCity runs the step table for one city. It always returns a report
// entry; only an error reading or writing that city's own marker is returned.
func migrateCity(ctx context.Context, newClient func(city string) rex.Client, dir string, opts MigrateOptions) (CityMigration, error) {
	decoded, ok := decodeSafeName(filepath.Base(dir))
	if !ok {
		decoded = filepath.Base(dir)
	}
	city := effectiveCity(dir, decoded)
	cm := CityMigration{City: city, Dir: dir}
	from, err := readCityVersion(dir)
	if err != nil {
		return cm, err
	}
	cm.From, cm.To = from, from

	start := from
	if opts.From > start {
		start = opts.From
	}
	planned := plannedSteps(start, opts.To)
	cm.Steps = make([]CityStep, 0, len(planned))
	for _, step := range planned {
		cm.Steps = append(cm.Steps, CityStep{Version: step.Version, Name: step.Name})
	}
	if opts.DryRun {
		return cm, nil
	}

	provOpts := make([]Option, 0, len(opts.ProviderOptions)+1)
	provOpts = append(provOpts, WithNamespace(NewNamespaceForDirs(dir)))
	provOpts = append(provOpts, opts.ProviderOptions...)
	p := New(city, newClient(city), provOpts...)
	// The per-city provider has no process city pin (a doctor run carries no
	// gc per-op env), so its town tab is the city it is migrating. A town-level
	// record then gains "[city] <city>" instead of the unpinned fallback.
	p.townTab = townTabName(city)

	applied := make([]CityStep, 0, len(planned))
	for _, step := range planned {
		res, err := step.Run(ctx, p)
		if err != nil {
			if errors.Is(err, rex.ErrUnavailable) {
				cm.Deferred = step.Name
			} else {
				cm.Err = err.Error()
			}
			break
		}
		cm.Manual = append(cm.Manual, res.Manual...)
		// A step that leaves work to the operator has not converted the old
		// shape. Record the manual details and stop the city before the marker,
		// so the next run retries this step instead of skipping it and reporting
		// a clean city whose old shape still remains. Other cities keep going.
		if len(res.Manual) > 0 {
			cm.Blocked = step.Name
			break
		}
		if err := writeCityVersion(dir, step.Version); err != nil {
			cm.Err = fmt.Sprintf("record version %d: %v", step.Version, err)
			break
		}
		cm.To = step.Version
		applied = append(applied, CityStep{
			Version: step.Version,
			Name:    step.Name,
			Touched: res.Touched,
		})
	}
	cm.Steps = applied
	return cm, nil
}

// plannedSteps returns the steps a city at start runs up to to.
func plannedSteps(start, to int) []MigrationStep {
	var out []MigrationStep
	for _, step := range migrationSteps {
		if step.Version > start && step.Version <= to {
			out = append(out, step)
		}
	}
	return out
}

// effectiveCity names the city a state dir holds. A non-"default" dir is named
// by its encoded basename; the legacy "default" dir is named by the session
// labels its records carry, because the dir alone does not know the pin. An
// absent, unreadable or mixed set of labels keeps "default".
func effectiveCity(dir, decoded string) string {
	if decoded != "default" {
		return decoded
	}
	records, err := NewFileStore(filepath.Join(dir, "bindings")).List()
	if err != nil {
		return decoded
	}
	cities := make(map[string]bool)
	for _, rec := range records {
		if city, ok := cityOfSessionLabel(rec.SessionLabel); ok && city != "" {
			cities[city] = true
		}
	}
	if len(cities) == 1 {
		for city := range cities {
			return city
		}
	}
	return decoded
}

// cityVersionPath is the per-city marker path.
func cityVersionPath(dir string) string { return filepath.Join(dir, stateVersionFile) }

// readCityVersion returns a city's recorded version, 0 when the marker is
// absent. A non-numeric marker is an error, not a guess.
func readCityVersion(dir string) (int, error) {
	path := cityVersionPath(dir)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("migrate: read %s: %w", path, err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0, fmt.Errorf("migrate: %s is not a number: %w", path, err)
	}
	return n, nil
}

// writeCityVersion records generation for the city at dir, atomically.
func writeCityVersion(dir string, generation int) error {
	path := cityVersionPath(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, stateVersionFile+".*")
	if err != nil {
		return err
	}
	_, werr := fmt.Fprintf(tmp, "%d\n", generation)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), path)
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
	}
	return werr
}

// stepMergeFallbackState merges a fallback state dir into this city's dir. A
// sibling dir is a source only when every record it holds names this city, so
// one city never claims another city's records. The destination keeps its own
// version and the source's marker is discarded with the source, leaving one
// surviving marker.
func stepMergeFallbackState(_ context.Context, p *Provider) (StepResult, error) {
	var res StepResult
	canonical := p.ns.CanonicalDir()
	if canonical == "" {
		return res, nil
	}
	base := filepath.Dir(canonical)
	entries, err := os.ReadDir(base)
	if errors.Is(err, os.ErrNotExist) {
		return res, nil
	}
	if err != nil {
		return res, fmt.Errorf("migrate: read state base %s: %w", base, err)
	}
	canonicalMarked := fileExists(cityVersionPath(canonical))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		src := filepath.Join(base, entry.Name())
		if filepath.Clean(src) == filepath.Clean(canonical) {
			continue
		}
		names, err := stateDirCityNames(src)
		if err != nil {
			res.Manual = append(res.Manual, fmt.Sprintf("state dir %s: %v", src, err))
			continue
		}
		if !names[p.city] {
			continue
		}
		if len(names) > 1 {
			res.Manual = append(res.Manual, fmt.Sprintf(
				"state dir %s holds records for more than one city; split it by hand before migrating %q", src, p.city))
			continue
		}
		if canonicalMarked && fileExists(cityVersionPath(src)) {
			res.Manual = append(res.Manual, fmt.Sprintf(
				"state dirs %s and %s both carry a version and both name city %q; merge them by hand", src, canonical, p.city))
			continue
		}
		res.Touched = append(res.Touched, src)
		res.Manual = append(res.Manual, mergeStateDir(src, canonical)...)
	}
	return res, nil
}

// stateDirCityNames returns the set of cities a state dir's binding records
// name. A record with no parseable city label contributes nothing.
func stateDirCityNames(dir string) (map[string]bool, error) {
	records, err := NewFileStore(filepath.Join(dir, "bindings")).List()
	if err != nil {
		return nil, err
	}
	names := make(map[string]bool, len(records))
	for _, rec := range records {
		if city, ok := cityOfSessionLabel(rec.SessionLabel); ok && city != "" {
			names[city] = true
		}
	}
	return names, nil
}

// mergeStateDir moves the sidecar stores of a fallback state dir from into to.
// A name that exists in both is left in both and reported: the canonical copy
// wins, and the operator decides about the other. The source's own version
// marker is discarded, never copied: the destination keeps its version. The
// directories the merge empties are removed, so a second run finds nothing.
//
// The merge either applies every move or none. A conflict, an unknown entry or
// a read failure leaves the source untouched, including the binding record that
// names its city, so the next run identifies it again and reports the same
// manual step instead of advancing the marker over a half-merged source.
func mergeStateDir(from, to string) []string {
	entries, err := os.ReadDir(from)
	if err != nil {
		return []string{fmt.Sprintf("state dir %s: %v", from, err)}
	}
	type move struct{ src, dst string }
	var moves, bindingMoves []move
	var manual []string
	for _, entry := range entries {
		name := entry.Name()
		if name == stateVersionFile {
			continue
		}
		if !entry.IsDir() || (name != "bindings" && name != "activity" && name != "meta") {
			manual = append(manual, fmt.Sprintf("state dir %s holds %q; move or delete it by hand", from, name))
			continue
		}
		src := filepath.Join(from, name)
		files, err := os.ReadDir(src)
		if err != nil {
			manual = append(manual, fmt.Sprintf("state dir %s: %v", src, err))
			continue
		}
		for _, file := range files {
			s, d := filepath.Join(src, file.Name()), filepath.Join(to, name, file.Name())
			if _, err := os.Lstat(d); err == nil {
				manual = append(manual, fmt.Sprintf("%s/%s exists in both %s and %s; the canonical copy wins", name, file.Name(), from, to))
				continue
			}
			// The binding records move last: they are how the next run knows
			// which city the source belongs to, so they stay until the end.
			if name == "bindings" {
				bindingMoves = append(bindingMoves, move{src: s, dst: d})
			} else {
				moves = append(moves, move{src: s, dst: d})
			}
		}
	}
	if len(manual) > 0 {
		return manual
	}
	for _, m := range append(moves, bindingMoves...) {
		if err := os.MkdirAll(filepath.Dir(m.dst), 0o755); err != nil {
			return []string{fmt.Sprintf("state dir %s: %v", from, err)}
		}
		if err := os.Rename(m.src, m.dst); err != nil {
			return []string{fmt.Sprintf("state dir %s: %v", from, err)}
		}
	}
	for _, entry := range entries {
		if entry.IsDir() {
			removeEmptyDir(filepath.Join(from, entry.Name()))
		}
	}
	// The source's marker described the source's generation, not the
	// destination's. Drop it so the source does not survive as a second marker.
	if err := os.Remove(cityVersionPath(from)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return []string{fmt.Sprintf("state dir %s: remove version marker: %v", from, err)}
	}
	removeEmptyDir(from)
	return nil
}

// stepTaggedLabels rewrites the pre-tag label spellings ADR-0022 replaced: the
// "gc:<city>" session label, the "Rig: <rig>" tab label and an untagged pane
// label, in the live Rex objects and in each binding record. A record is
// all-or-nothing: its live labels are renamed first, then the record, because
// Binding.acceptsTabLabel compares the record to the live label and rewriting
// the record alone would stop it resolving. A record whose live window is gone
// is reported, not invented. Rex unavailable stops the step before any record
// is rewritten, so the city keeps the version before this step and resumes.
func stepTaggedLabels(ctx context.Context, p *Provider) (StepResult, error) {
	var res StepResult
	records, err := p.bindings.List()
	if err != nil {
		return res, fmt.Errorf("migrate: list binding records: %w", err)
	}
	if len(records) == 0 {
		return res, nil
	}

	sessions, err := p.client.ListSessions(ctx)
	if err != nil {
		return res, fmt.Errorf("migrate: list sessions: %w", err)
	}
	live := make(map[rex.SessionID]string, len(sessions))
	for _, s := range sessions {
		live[s.ID] = s.Label
	}

	bySession := make(map[rex.SessionID][]Binding, len(records))
	var order []rex.SessionID
	for _, rec := range records {
		if _, ok := bySession[rec.SessionID]; !ok {
			order = append(order, rec.SessionID)
		}
		bySession[rec.SessionID] = append(bySession[rec.SessionID], rec)
	}

	for _, sid := range order {
		recs := bySession[sid]
		canonicalSession := rexSessionLabel(p.city)
		renameSession := false
		// The live label names the city under either grammar. Deriving it from
		// the live label keeps a dir that only knows "default" from rewriting
		// the session, and its records, to "[city] default".
		if city, ok := cityOfSessionLabel(live[sid]); ok && city != "" {
			canonicalSession = rexSessionLabel(city)
			renameSession = live[sid] != canonicalSession
		} else {
			// No city in the live label: keep the city a record names rather
			// than the directory's fallback.
			for _, rec := range recs {
				if city, ok := cityOfSessionLabel(rec.SessionLabel); ok && city != "" {
					canonicalSession = rexSessionLabel(city)
					break
				}
			}
		}
		if renameSession {
			collision := ""
			for id, label := range live {
				if id != sid && label == canonicalSession {
					collision = string(id)
				}
			}
			if collision != "" {
				// Leave this session and its records alone: rewriting a record
				// while the live label keeps its pre-tag spelling would stop the
				// record resolving.
				res.Manual = append(res.Manual, fmt.Sprintf(
					"session %s carries the pre-tag label %q, but session %s already carries %q; rename one by hand",
					sid, live[sid], collision, canonicalSession))
				continue
			}
		}

		// Nothing to convert: the session label is already canonical and every
		// record carries the tagged spellings. A session Rex no longer has is
		// then not manual work; reporting it here would hold the city before
		// this marker on every run even though no old shape remains.
		if !renameSession && !p.anyPretagRecord(recs) {
			continue
		}

		view, err := p.client.SessionView(ctx, sid)
		if err != nil {
			if errors.Is(err, rex.ErrUnavailable) {
				return res, fmt.Errorf("migrate: read live labels for session %s: %w", sid, err)
			}
			// A record for a session Rex no longer has is stale, not a reason to
			// stop: the operator gets a precise step.
			res.Manual = append(res.Manual, fmt.Sprintf(
				"record for session %s is stale: %v", sid, err))
			continue
		}

		if renameSession {
			if err := p.client.SetSessionLabel(ctx, sid, canonicalSession); err != nil {
				return res, fmt.Errorf("migrate: rename session %s to %q: %w", sid, canonicalSession, err)
			}
			res.Touched = append(res.Touched, "session label: "+string(sid))
		}

		for _, rec := range recs {
			_, canonicalTab, canonicalPane, needs := p.pretagRecordNeeds(rec)
			if !needs {
				continue
			}
			liveOK := true

			window, ok := findWindow(view, rec.WindowID)
			switch {
			case !ok:
				res.Manual = append(res.Manual, fmt.Sprintf(
					"record %q names tab %s, which live session %s does not have; the record is stale", rec.Name, rec.WindowID, sid))
				liveOK = false
			case window.Label != canonicalTab:
				if pretagTabLabel(rec.Name, window.Label, p.townTab) != canonicalTab {
					res.Manual = append(res.Manual, fmt.Sprintf(
						"record %q names tab %s labelled %q, not the pre-tag form of %q; relabel it by hand",
						rec.Name, rec.WindowID, window.Label, canonicalTab))
					liveOK = false
				} else if err := p.client.SetWindowLabel(ctx, sid, rec.WindowID, canonicalTab); err != nil {
					return res, fmt.Errorf("migrate: rename tab %s to %q: %w", rec.WindowID, canonicalTab, err)
				} else {
					res.Touched = append(res.Touched, "tab label: "+string(rec.WindowID))
				}
			}

			block, ok := findBlock(view, rec.BlockID)
			switch {
			case !ok:
				res.Manual = append(res.Manual, fmt.Sprintf(
					"record %q names pane %s, which live session %s does not have; the record is stale", rec.Name, rec.BlockID, sid))
				liveOK = false
			default:
				if canon, legacy := pretagPaneLabel(block.Label); legacy {
					canonicalPane = canon
					if err := p.client.SetBlockLabel(ctx, sid, rec.BlockID, canon); err != nil {
						return res, fmt.Errorf("migrate: rename pane %s to %q: %w", rec.BlockID, canon, err)
					}
					res.Touched = append(res.Touched, "pane label: "+string(rec.BlockID))
				} else if canonicalPane != "" && block.Label != canonicalPane {
					res.Manual = append(res.Manual, fmt.Sprintf(
						"record %q names pane %s labelled %q, not the pre-tag form of %q; relabel it by hand",
						rec.Name, rec.BlockID, block.Label, canonicalPane))
					liveOK = false
				}
			}

			if !liveOK {
				continue
			}
			if err := p.bindings.Mutate(rec.Name, func(b Binding) Binding {
				b.SessionLabel = canonicalSession
				if b.TabLabel != "" {
					b.TabLabel = canonicalTab
				}
				if b.PaneLabel != "" && canonicalPane != "" {
					b.PaneLabel = canonicalPane
				}
				return b
			}); err != nil {
				return res, fmt.Errorf("migrate: rewrite record %q: %w", rec.Name, err)
			}
			res.Touched = append(res.Touched, "binding record: "+string(rec.Name))
		}
	}
	return res, nil
}

// anyPretagRecord reports whether any of recs still carries a pre-tag spelling
// that the label step must convert.
func (p *Provider) anyPretagRecord(recs []Binding) bool {
	for _, rec := range recs {
		if _, _, _, needs := p.pretagRecordNeeds(rec); needs {
			return true
		}
	}
	return false
}

// pretagRecordNeeds reports whether a binding record still carries a pre-tag
// spelling, and the canonical session, tab and pane labels it should carry. A
// pane label the grammar cannot reconstruct (a bare agent with no identity
// parenthesis) leaves pane empty and does not by itself mark the record.
func (p *Provider) pretagRecordNeeds(rec Binding) (session, tab, pane string, needs bool) {
	// The stored session label names the city under either grammar. Deriving it
	// from the label keeps a dir that only knows "default" from rewriting the
	// record to "[city] default" and mislabelling the city.
	session = rexSessionLabel(p.city)
	sessionNeeds := false
	if city, legacy := preTagCity(rec.SessionLabel); legacy {
		session = rexSessionLabel(city)
		sessionNeeds = true
	} else {
		if city, ok := cityOfSessionLabel(rec.SessionLabel); ok {
			session = rexSessionLabel(city)
		}
		sessionNeeds = rec.SessionLabel != "" && rec.SessionLabel != session
	}
	tab = pretagTabLabel(rec.Name, rec.TabLabel, p.townTab)
	pane, _ = pretagPaneLabel(rec.PaneLabel)
	needs = sessionNeeds ||
		(rec.TabLabel != "" && rec.TabLabel != tab) ||
		(rec.PaneLabel != "" && pane != "" && rec.PaneLabel != pane)
	return session, tab, pane, needs
}

// preTagCity returns the city a pre-tag "gc:<city>" label names.
func preTagCity(label string) (string, bool) {
	if rest, ok := strings.CutPrefix(label, "gc:"); ok && rest != "" {
		return rest, true
	}
	return "", false
}

// pretagTabLabel renders the canonical tab label for a record's stored (or
// live) label. A tagged label is already canonical; "Rig: <rig>" and a bare
// rig name gain their tag; the pre-change town labels ("__town", the bare pin,
// or the fallback) become "[city] <town>".
func pretagTabLabel(name SessionName, stored, town string) string {
	if stored == "" {
		return tabLabel(name, nil, town)
	}
	if strings.HasPrefix(stored, labelTagOpen) {
		return stored
	}
	if rest, ok := strings.CutPrefix(stored, legacyRigTabPrefix); ok {
		return clampRexLabel(taggedLabel(labelRig, rest))
	}
	if stored == legacyTownTab || (name.IsTown() && stored == town) {
		return townTabLabel(town)
	}
	if name.IsTown() {
		// A town-level record's bare label is the pin itself, so it names the
		// town even when the caller is unpinned.
		return townTabLabel(stored)
	}
	return clampRexLabel(taggedLabel(labelRig, stored))
}

// pretagPaneLabel renders the tagged form of an untagged pane label. ok is
// false when the label is already tagged or is not a pane label this grammar
// wrote (a bare agent with no identity parenthesis).
func pretagPaneLabel(stored string) (string, bool) {
	if stored == "" {
		return "", false
	}
	parts, ok := splitPaneLabel(stored)
	if !ok || parts.tagged {
		return "", false
	}
	tagged := newPaneParts(parts.agent, parts.suffix, parts.id)
	if !tagged.tagged {
		return "", false
	}
	return tagged.String(), true
}

func removeEmptyDir(dir string) {
	if rest, err := os.ReadDir(dir); err == nil && len(rest) == 0 {
		_ = os.Remove(dir)
	}
}

func dirExists(dir string) bool {
	info, err := os.Stat(dir)
	return err == nil && info.IsDir()
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func findWindow(view rex.SessionView, id rex.WindowID) (rex.Window, bool) {
	for _, w := range view.Windows {
		if w.ID == id {
			return w, true
		}
	}
	return rex.Window{}, false
}

func findBlock(view rex.SessionView, id rex.BlockID) (rex.Block, bool) {
	for _, w := range view.Windows {
		for _, b := range w.Blocks {
			if b.ID == id {
				return b, true
			}
		}
	}
	return rex.Block{}, false
}
