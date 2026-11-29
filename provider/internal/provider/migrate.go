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
// returns without error, one step at a time, so a run that dies resumes at the
// next step instead of re-doing work or skipping it. A city whose Rex server is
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
// where it was and is retried on the next run. NeedsRex marks a step that reads
// or writes the city's live Rex server, so a city whose endpoint cannot be
// determined defers it instead of probing another server.
type MigrationStep struct {
	Version  int
	Name     string
	Run      func(ctx context.Context, p *Provider) (StepResult, error)
	NeedsRex bool
}

// StepResult reports what one step touched or could not finish.
type StepResult struct {
	// Touched names the artifacts the step changed.
	Touched []string
	// Manual names work the step will not do for the operator.
	Manual []string
	// Retry asks the runner to leave the marker at the previous version: the
	// step could not finish, so a later run must plan it again. A retryable
	// step is idempotent, so re-running it is safe. The step still ran, so it
	// is reported with its Touched and Manual entries.
	Retry bool
}

// migrationSteps is the one ordered table. Step N runs only for a city whose
// recorded version is below N; it may depend on the shape the previous step
// produced, so the runner never skips a version.
var migrationSteps = []MigrationStep{
	{Version: 1, Name: "merge-fallback-state", Run: stepMergeFallbackState},
	{Version: 2, Name: "tagged-labels", Run: stepTaggedLabels, NeedsRex: true},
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
	Manual  []string `json:"manual,omitempty"`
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
	// Steps names the steps that ran, or that would run in a dry run.
	Steps []CityStep `json:"steps,omitempty"`
	// Manual names work this run leaves to the operator.
	Manual []string `json:"manual,omitempty"`
	// Deferred is the step a city stopped short of because its live Rex server
	// was unreachable or its endpoint could not be determined. The marker stays
	// before that step.
	Deferred string `json:"deferred,omitempty"`
	// Blocked is the step a city stopped short of because the step reported
	// manual work. The marker stays before that step, so the step runs again,
	// and reports the same manual work, on the next run.
	Blocked string `json:"blocked,omitempty"`
	// Err is a hard failure that stopped this city. Other cities keep going.
	Err string `json:"err,omitempty"`
}

// MigrationReport is one migrate run's answer.
type MigrationReport struct {
	DryRun bool            `json:"dry_run"`
	Cities []CityMigration `json:"cities"`
}

// Pending reports whether a run still has work the operator must act on. In a
// dry run the planned steps count, because nothing was applied. A real run's
// Steps are the steps it completed, so only manual or deferred work is left.
func (r MigrationReport) Pending() bool {
	for _, c := range r.Cities {
		if len(c.Manual) > 0 || c.Deferred != "" {
			return true
		}
		if r.DryRun && len(c.Steps) > 0 {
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
// independently. newClient builds the Rex client for one city and its state
// dir; ok is false when the city's endpoint cannot be determined, which defers
// every step that needs Rex instead of reading a different server. A per-city
// failure is reported in the city's entry, not returned: one stalled city must
// not hold the others back. That includes a city dir whose bindings cannot be
// inspected: the walk reports it as a failed city instead of letting it
// disappear from the report. An unreadable base is returned as an error.
func MigrateCities(ctx context.Context, newClient func(city, dir string) (rex.Client, bool), opts MigrateOptions) (MigrationReport, error) {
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
	dirs, unreadable, err := cityStateDirs(base)
	if err != nil {
		return MigrationReport{}, err
	}

	rep := MigrationReport{DryRun: opts.DryRun, Cities: make([]CityMigration, 0, len(dirs)+len(unreadable))}
	rep.Cities = append(rep.Cities, unreadable...)
	for _, dir := range dirs {
		cm, err := migrateCity(ctx, newClient, dir, opts)
		if err != nil {
			// A city's own marker is unreadable: record it on that city and
			// keep walking, so one broken marker never hides the others. The
			// report still fails (Failed), so the CLI exits 2.
			cm.Err = err.Error()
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
// It returns the city dirs worth walking and a report entry for every city dir
// whose state could not be read, so a walk that cannot inspect a city says so
// instead of reporting an empty run.
func cityStateDirs(base string) ([]string, []CityMigration, error) {
	entries, err := os.ReadDir(base)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("migrate: read state base %s: %w", base, err)
	}
	seen := map[string]bool{}
	var dirs []string
	var unreadable []CityMigration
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
		reportCity := city
		if owner := fallbackOwner(dir, city); owner != "" {
			canonical = filepath.Join(base, safeName(owner))
			reportCity = owner
		}
		if seen[canonical] {
			continue
		}
		if name != "default" {
			// A fallback source dir is not the canonical dir, so state in
			// either one keeps the city. Read the canonical dir first: a
			// marker or binding there settles it without touching the
			// source. Only an unreadable dir with no state found so far is
			// a failure, because that is when the city would disappear.
			hasState := false
			var readErr error
			for _, checkDir := range []string{canonical, dir} {
				ok, err := cityDirHasState(checkDir)
				if err != nil {
					readErr = fmt.Errorf("read bindings in %s: %v", checkDir, err)
					break
				}
				if ok {
					hasState = true
					break
				}
			}
			if readErr != nil {
				seen[canonical] = true
				unreadable = append(unreadable, CityMigration{
					City: reportCity,
					Dir:  canonical,
					Err:  readErr.Error(),
				})
				continue
			}
			if !hasState {
				continue
			}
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
	return dirs, unreadable, nil
}

// fallbackOwner names the city a state dir belongs to when the dir is a
// fallback source instead of that city's pinned directory. Binding records are
// the ownership evidence: a dir whose records all name one other city is a
// source for that city, so the walk resolves the pinned dir and never records a
// version marker in the source. A dir with no records, mixed cities, or an
// unnamed record stays its own entry for the operator to split.
func fallbackOwner(dir, decoded string) string {
	if decoded == "default" {
		if derived := effectiveCity(dir, "default"); derived != "default" {
			return derived
		}
		return ""
	}
	names, unnamed, err := stateDirCityNames(dir)
	if err != nil || unnamed > 0 || len(names) != 1 {
		return ""
	}
	for city := range names {
		if city != decoded {
			return city
		}
	}
	return ""
}

// cityDirHasState reports whether dir already holds city state worth walking:
// a version marker or at least one binding record. A missing bindings dir is
// absence, and an empty one holds no state; any other read error is returned
// so the walk can report it against the city rather than treating the city as
// absent.
func cityDirHasState(dir string) (bool, error) {
	if fileExists(cityVersionPath(dir)) {
		return true, nil
	}
	entries, err := os.ReadDir(filepath.Join(dir, "bindings"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return len(entries) > 0, nil
}

// hasFallbackSource reports whether a sibling dir holds binding records naming
// this city. Such a source must reach the merge step even when the city's own
// marker is already past it: the marker says nothing about work left in a
// fallback dir that was never walked.
func hasFallbackSource(dir, city string) bool {
	base := filepath.Dir(dir)
	entries, err := os.ReadDir(base)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		src := filepath.Join(base, entry.Name())
		if filepath.Clean(src) == filepath.Clean(dir) {
			continue
		}
		names, _, err := stateDirCityNames(src)
		if err != nil {
			continue
		}
		if names[city] {
			return true
		}
	}
	return false
}

// foreignCityNames returns the other cities a state dir's records name. An
// empty result means the dir does not claim to belong to another city; an
// ambiguous dir (mixed cities or an unnamed record) still lists its foreign
// owners, so the walk can leave its records and marker alone.
func foreignCityNames(dir, decoded string) []string {
	names, _, err := stateDirCityNames(dir)
	if err != nil {
		return nil
	}
	var out []string
	for city := range names {
		if city != decoded {
			out = append(out, city)
		}
	}
	sort.Strings(out)
	return out
}

// fallbackCycle follows a dir's fallback ownership. It returns the owners in
// the chain when that chain loops back to a dir it already visited, and nil
// when the chain ends at a city that owns itself or at an absent dir. A cycle
// has no destination to merge into, so the walk must report the split instead
// of skipping both dirs silently.
func fallbackCycle(dir, decoded string) []string {
	base := filepath.Dir(dir)
	seen := map[string]bool{}
	var chain []string
	for curDir, curName := dir, decoded; ; {
		if seen[curDir] {
			return chain
		}
		seen[curDir] = true
		owner := fallbackOwner(curDir, curName)
		if owner == "" {
			return nil
		}
		chain = append(chain, owner)
		curDir, curName = filepath.Join(base, safeName(owner)), owner
	}
}

// migrateCity runs the step table for one city. It always returns a report
// entry; an error means that city's own marker could not be read, which the
// caller records on the entry so the remaining cities still run.
func migrateCity(ctx context.Context, newClient func(city, dir string) (rex.Client, bool), dir string, opts MigrateOptions) (CityMigration, error) {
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

	// A dir that is a fallback source for another city's pinned dir must not be
	// walked as its own city: writing a marker here would make the pinned city's
	// merge refuse as a two-marker conflict after the operator clears whatever
	// blocked it. The merge step in the pinned city consumes this source.
	if fallbackOwner(dir, decoded) != "" {
		if cycle := fallbackCycle(dir, decoded); len(cycle) > 0 {
			cm.Manual = append(cm.Manual, fmt.Sprintf(
				"state dir %s is in a fallback-ownership cycle (%s); split those dirs by hand before migrating %q",
				dir, strings.Join(cycle, ", "), city))
		}
		return cm, nil
	}
	// An ambiguous source (mixed cities, or a foreign record plus an unnamed
	// one) has no single owner to map onto, so report it here and leave its
	// records and marker untouched. Its destination's merge reports the same
	// source when that city is walked.
	if others := foreignCityNames(dir, decoded); len(others) > 0 {
		cm.Manual = append(cm.Manual, fmt.Sprintf(
			"state dir %s holds binding records for %s; split it by hand before migrating %q",
			dir, strings.Join(others, ", "), city))
		return cm, nil
	}

	start := from
	if opts.From > start {
		start = opts.From
	}
	// A fallback source carries no marker, so its records may predate any step.
	// Replay the whole table instead of trusting this city's marker. From is an
	// exclusive lower boundary, so From=1 still means "start after step 1".
	replay := opts.From < migrationSteps[0].Version && hasFallbackSource(dir, city)
	if replay {
		start = 0
	}
	planned := plannedSteps(start, opts.To)
	if opts.DryRun {
		// Only a dry run reports planned steps. A real run's Steps is set from
		// what it applied, so a run that stops before the first step (a failed
		// checkpoint) must not claim the rest.
		cm.Steps = make([]CityStep, 0, len(planned))
		for _, step := range planned {
			cm.Steps = append(cm.Steps, CityStep{Version: step.Version, Name: step.Name})
		}
		return cm, nil
	}

	// The merge consumes the source before its step returns, so a crash between
	// that and the version write would leave this city's old marker (2) with no
	// source left to reveal the pending tag conversion. Lower the marker first:
	// a retry then plans the tagged-labels step even though the source is gone.
	if replay && from > migrationSteps[0].Version {
		checkpoint := migrationSteps[0].Version
		if err := writeCityVersion(dir, checkpoint); err != nil {
			cm.Err = fmt.Sprintf("record version %d: %v", checkpoint, err)
			return cm, nil
		}
		cm.To = checkpoint
	}

	client, clientOK := newClient(city, dir)
	provOpts := make([]Option, 0, len(opts.ProviderOptions)+1)
	provOpts = append(provOpts, WithNamespace(NewNamespaceForDirs(dir)))
	provOpts = append(provOpts, opts.ProviderOptions...)
	p := New(city, client, provOpts...)
	// The per-city provider has no process city pin (a doctor run carries no
	// gc per-op env), so its town tab is the city it is migrating. A town-level
	// record then gains "[city] <city>" instead of the unpinned fallback.
	p.townTab = townTabName(city)

	applied := make([]CityStep, 0, len(planned))
	for _, step := range planned {
		if step.NeedsRex && !clientOK {
			// The city owns a server whose address is not recorded. Probing the
			// shared server would report its healthy live labels as stale, so the
			// step stays pending until the address is recorded.
			cm.Deferred = step.Name
			break
		}
		res, err := step.Run(ctx, p)
		if err != nil {
			// A step that stops still reports the manual work and any store it
			// already transferred. Keep that in the report while the version
			// stays put; a Rex-unavailable label step that changed nothing adds
			// no step.
			if len(res.Touched) > 0 || len(res.Manual) > 0 {
				applied = append(applied, CityStep{
					Version: step.Version,
					Name:    step.Name,
					Touched: res.Touched,
					Manual:  res.Manual,
				})
				cm.Manual = append(cm.Manual, res.Manual...)
			}
			if errors.Is(err, rex.ErrUnavailable) {
				cm.Deferred = step.Name
			} else {
				cm.Err = err.Error()
			}
			break
		}
		if len(res.Manual) > 0 {
			// Manual work leaves the city before this step's marker: the
			// record the step could not convert stays readable in its old
			// shape and the step retries, instead of the runner recording a
			// conversion it did not make and skipping the step for good. A
			// step may still have renamed something before it stopped, so
			// report what it touched.
			cm.Blocked = step.Name
			cm.Manual = append(cm.Manual, res.Manual...)
			applied = append(applied, CityStep{
				Version: step.Version,
				Name:    step.Name,
				Touched: res.Touched,
				Manual:  res.Manual,
			})
			break
		}
		if res.Retry {
			// The step could not finish, so it stays planned for the next run.
			applied = append(applied, CityStep{
				Version: step.Version,
				Name:    step.Name,
				Touched: res.Touched,
				Manual:  res.Manual,
			})
			cm.Manual = append(cm.Manual, res.Manual...)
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
			Manual:  res.Manual,
		})
		cm.Manual = append(cm.Manual, res.Manual...)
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
// one city never claims another city's records. One recognized city is not
// proof that an unlabeled record belongs to it, so a source that holds any
// record with no city label is reported for manual work instead. The
// destination keeps its own version and the source's marker is discarded with
// the source, leaving one surviving marker.
func stepMergeFallbackState(_ context.Context, p *Provider) (StepResult, error) {
	var res StepResult
	// refuse records a manual item and returns it as the step's error: a
	// refusal that needs a person must leave the city's version where it was,
	// so the merge runs again once the operator has split the source.
	refuse := func(msg string) error {
		res.Manual = append(res.Manual, msg)
		return fmt.Errorf("migrate: %s", strings.Join(res.Manual, "; "))
	}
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
		names, unnamed, err := stateDirCityNames(src)
		if err != nil {
			res.Manual = append(res.Manual, fmt.Sprintf("state dir %s: %v", src, err))
			continue
		}
		if !names[p.city] {
			continue
		}
		if len(names) > 1 {
			err := refuse(fmt.Sprintf(
				"state dir %s holds records for more than one city; split it by hand before migrating %q", src, p.city))
			return res, err
		}
		if unnamed > 0 {
			err := refuse(fmt.Sprintf(
				"state dir %s holds %d binding record(s) with no city label; split it by hand before migrating %q", src, unnamed, p.city))
			return res, err
		}
		// A marker this build cannot read says nothing about the source's
		// generation, so never move its records or discard it: a merge here
		// would silently erase the very state the operator has to repair. Check
		// this before the two-marker rule, which assumes both markers readable.
		if _, err := readCityVersion(src); err != nil {
			res.Manual = append(res.Manual, fmt.Sprintf(
				"state dir %s: %v; this source is untouched, though other sources may already have changed the destination, so fix or remove this source's marker by hand, then run the migration again", src, err))
			// Leave the destination at the version before this step so the merge
			// is planned again after the marker is repaired.
			res.Retry = true
			continue
		}
		if canonicalMarked && fileExists(cityVersionPath(src)) {
			err := refuse(fmt.Sprintf(
				"state dirs %s and %s both carry a version and both name city %q; merge them by hand", src, canonical, p.city))
			return res, err
		}
		res.Touched = append(res.Touched, src)
		manual, done, blocked := mergeStateDir(src, canonical)
		res.Manual = append(res.Manual, manual...)
		if !done {
			// Keep the city's version before this step. An entry the operator
			// must move is manual work, not a state-read failure; a store that
			// failed to transfer is a hard error. Both keep the records in the
			// source so a retry can finish it.
			if blocked {
				res.Retry = true
				return res, nil
			}
			err := refuse(fmt.Sprintf(
				"state dir %s was not fully merged into %s; its binding records stay in the source so a retry can finish it", src, canonical))
			return res, err
		}
	}
	return res, nil
}

// stateDirCityNames returns the set of cities a state dir's binding records
// name, and how many records name none. A record with no parseable city label
// contributes only to the unnamed count: the merge must refuse to guess whose
// record it is.
func stateDirCityNames(dir string) (map[string]bool, int, error) {
	records, err := NewFileStore(filepath.Join(dir, "bindings")).List()
	if err != nil {
		return nil, 0, err
	}
	names := make(map[string]bool, len(records))
	unnamed := 0
	for _, rec := range records {
		if city, ok := cityOfSessionLabel(rec.SessionLabel); ok && city != "" {
			names[city] = true
			continue
		}
		unnamed++
	}
	return names, unnamed, nil
}

// mergeStateDir moves the sidecar stores of a fallback state dir from into to.
// A name that exists in both is retired from the source: the canonical copy in
// the destination wins, and leaving the source entry behind would make a
// finished merge look pending on every later run. The source's own version
// marker is discarded, never copied: the destination keeps its version. The
// directories the merge empties are removed, so a second run finds nothing.
//
// The binding records are the ownership evidence: they are what names the city
// a source belongs to. They move last, and only after every other store has
// transferred, so a partial move never strands a store in a source that can no
// longer be attributed to to. done is false when a store could not transfer;
// the caller must then keep the city's version before this step so a retry
// reads the retained records and finishes the merge. blocked is true when the
// source holds an entry only a person can move, which is manual work rather
// than a state-read failure.
func mergeStateDir(from, to string) (manual []string, done, blocked bool) {
	entries, err := os.ReadDir(from)
	if err != nil {
		return []string{fmt.Sprintf("state dir %s: %v", from, err)}, false, false
	}
	// An entry the merge does not know is a manual step. Report it before
	// moving anything: the binding records stay in the source, so a retry can
	// still attribute the source to this city and report the entry again until
	// the operator removes it.
	for _, entry := range entries {
		name := entry.Name()
		if name == stateVersionFile || name == "bindings" {
			continue
		}
		if !entry.IsDir() || (name != "activity" && name != "meta") {
			return []string{fmt.Sprintf("state dir %s holds %q; move or delete it by hand", from, name)}, false, true
		}
	}
	done = true
	bindings := false
	for _, entry := range entries {
		name := entry.Name()
		if name == stateVersionFile {
			continue
		}
		if name == "bindings" {
			bindings = true
			continue
		}
		left, moveManual := moveStoreDir(from, to, name)
		manual = append(manual, moveManual...)
		if left {
			done = false
		}
	}
	if !done {
		return manual, false, false
	}
	if bindings {
		left, moveManual := moveStoreDir(from, to, "bindings")
		manual = append(manual, moveManual...)
		if left {
			return manual, false, false
		}
	}
	// Every store transferred: drop the source's marker so the source does not
	// survive as a second marker.
	if err := os.Remove(cityVersionPath(from)); err != nil && !errors.Is(err, os.ErrNotExist) {
		manual = append(manual, fmt.Sprintf("state dir %s: remove version marker: %v", from, err))
	}
	removeEmptyDir(from)
	return manual, true, false
}

// moveStoreDir moves every file of from/name into to/name, creating the
// destination store. left is true when a file could neither be moved, retired
// nor found in the destination, so the store did not fully transfer. A name in
// both is a collision: the destination copy wins and the source copy is
// retired; because the destination already holds that record, the store's data
// is transferred even when the source entry could not be removed. A directory
// where a record file must go is an obstruction, not a canonical copy: it
// leaves the store incomplete.
func moveStoreDir(from, to, name string) (left bool, manual []string) {
	src := filepath.Join(from, name)
	dst := filepath.Join(to, name)
	// A destination store that is a link may name the source store itself, and
	// its leaf files then read as regular copies reached through the link. The
	// merge must not retire a shared file, so a linked (or otherwise aliased)
	// store dir is an obstruction before any collision is processed.
	if info, err := os.Lstat(dst); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return true, []string{fmt.Sprintf("state dir %s: %s is a symbolic link; replace it with a real directory by hand before the merge", to, name)}
		}
		if !info.IsDir() {
			return true, []string{fmt.Sprintf("state dir %s: %s is not a directory; move it by hand before the merge", to, name)}
		}
		if sinfo, serr := os.Stat(src); serr == nil {
			if dinfo, derr := os.Stat(dst); derr == nil && os.SameFile(sinfo, dinfo) {
				return true, []string{fmt.Sprintf("state dir %s: %s and %s are the same store; separate them by hand before the merge", from, src, dst)}
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return true, []string{fmt.Sprintf("state dir %s: %v", to, err)}
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return true, []string{fmt.Sprintf("state dir %s: %v", from, err)}
	}
	files, err := os.ReadDir(src)
	if err != nil {
		return true, []string{fmt.Sprintf("state dir %s: %v", src, err)}
	}
	for _, file := range files {
		s, d := filepath.Join(src, file.Name()), filepath.Join(dst, file.Name())
		if info, err := os.Lstat(d); err == nil {
			target, serr := os.Stat(d)
			if info.Mode()&os.ModeSymlink != 0 {
				// A link is not a copy: the merge cannot tell what it points at,
				// and it may point at the very source file a canonical-copy win
				// would retire.
				manual = append(manual, fmt.Sprintf("%s/%s is a symbolic link in %s; replace it with a regular file by hand before the merge", name, file.Name(), to))
				left = true
				continue
			}
			if !info.Mode().IsRegular() || serr != nil || !target.Mode().IsRegular() {
				manual = append(manual, fmt.Sprintf("%s/%s is not a regular file in %s; move it by hand before the merge", name, file.Name(), to))
				left = true
				continue
			}
			// The destination copy wins only when it decodes. A zero-byte or
			// truncated record opens successfully, and retiring the source for
			// it would complete the merge with no usable record for the name.
			if derr := destinationDecodes(name, d); derr != nil {
				manual = append(manual, fmt.Sprintf("%s/%s in %s cannot be decoded; keep the source copy and fix it by hand: %v", name, file.Name(), to, derr))
				left = true
				continue
			}
			// The destination copy is canonical, so the merge has already decided
			// this record. Retire the source entry instead of leaving it behind:
			// a leftover source file keeps the source dir alive, so every later
			// run re-finds it as a fallback source, lowers the marker and replays
			// the merge and the Rex-backed tag step for a city that already
			// finished. An obstruction above still keeps its source for retry.
			if rerr := os.Remove(s); rerr != nil {
				manual = append(manual, fmt.Sprintf("%s/%s exists in both %s and %s; the canonical copy wins but the source copy could not be removed: %v", name, file.Name(), from, to, rerr))
				left = true
			}
			continue
		}
		if err := os.Rename(s, d); err != nil {
			manual = append(manual, fmt.Sprintf("state dir %s: %v", from, err))
			left = true
		}
	}
	removeEmptyDir(src)
	return left, manual
}

// destinationDecodes reports whether the destination record at path holds a
// usable record of the named store. The merge treats a same-name destination as
// canonical only when it can use it: a file that opens but does not decode, or
// decodes to an empty record (a bare null or {}), would make the retired source
// the only usable copy, so the merge keeps the source and reports the
// obstruction instead. The required field is each store's identity: a binding
// must name its session, window and bound pane and its session label, and must
// match its filename, an
// activity record names the pane incarnation it measured, and a metadata entry
// is never a plain file.
func destinationDecodes(store, path string) error {
	switch store {
	case "bindings":
		var rec bindingRecord
		if err := decodeRecord(path, &rec); err != nil {
			return err
		}
		if rec.Name == "" {
			return fmt.Errorf("record names no session")
		}
		if rec.SessionID == "" || rec.WindowID == "" || rec.BlockID == "" {
			return fmt.Errorf("record names no bound session, window and pane")
		}
		if rec.SessionLabel == "" {
			// The Binder refuses a record with no session label, so it would
			// never use this copy and the source may hold the only usable one.
			return fmt.Errorf("record names no session label")
		}
		if got, want := filepath.Base(path), nameKey(rec.Name)+".json"; got != want {
			return fmt.Errorf("record names %q but the file is %s", rec.Name, got)
		}
		return nil
	case "activity":
		var rec activityRecord
		if err := decodeRecord(path, &rec); err != nil {
			return err
		}
		if rec.Identity == "" {
			return fmt.Errorf("record names no pane identity")
		}
		return nil
	case "meta":
		// A metadata entry lives in a directory keyed by session name, in a
		// file whose name hashes that name and the key. Without the session
		// name this step cannot tell a valid entry from a foreign one, and a
		// regular file where the session directory belongs is not the store's
		// layout at all: refuse it rather than retire the source for it.
		return fmt.Errorf("a metadata entry is a session-keyed directory, not a file")
	}
	return fmt.Errorf("unknown store %q", store)
}

// decodeRecord decodes one record at path and reports a file that is absent.
func decodeRecord(path string, v any) error {
	ok, err := readJSON(path, v)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("record is missing")
	}
	return nil
}

// stepTaggedLabels rewrites the pre-tag label spellings ADR-0022 replaced: the
// "gc:<city>" session label, the "Rig: <rig>" tab label and an untagged pane
// label, in the live Rex objects and in each binding record. A record is
// all-or-nothing: its live labels are renamed first, then the record, because
// Binding.acceptsTabLabel compares the record to the live label and rewriting
// the record alone would stop it resolving. A record whose live window is gone
// is reported, not invented. A live pane is retagged only when its label names
// the record's session or is exactly the label the record stores; a pane that
// names another session is reported as manual, because copying its label into
// the record would make the Binder accept a pane it rejects. Rex unavailable
// stops the step before any record is rewritten, so the city keeps the version
// before this step and resumes.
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
		anyRecordNeeds := false
		for _, rec := range recs {
			if _, _, _, needs := p.pretagRecordNeeds(rec); needs {
				anyRecordNeeds = true
				break
			}
		}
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

		view, err := p.client.SessionView(ctx, sid)
		if err != nil {
			if errors.Is(err, rex.ErrUnavailable) {
				return res, fmt.Errorf("migrate: read live labels for session %s: %w", sid, err)
			}
			if !anyRecordNeeds && errors.Is(err, rex.ErrNotFound) {
				// Every record already carries the tag grammar and Rex confirms
				// the session is gone, so the record needs no rewrite. Skip it
				// instead of reporting manual work forever. Any other read
				// failure stays visible: a failed inspection is not a migration.
				continue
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

			block, ok := findBlockIn(view, rec.WindowID, rec.BlockID)
			switch {
			case !ok:
				res.Manual = append(res.Manual, fmt.Sprintf(
					"record %q names pane %s in tab %s, which live session %s does not have there; the record is stale", rec.Name, rec.BlockID, rec.WindowID, sid))
				liveOK = false
			default:
				canon, legacy := pretagPaneLabel(block.Label)
				switch {
				case legacy && !paneNamesRecord(rec, block.Label):
					// Untagging the live label would copy another session's
					// identity into this record and make the Binder accept a
					// pane it currently rejects.
					res.Manual = append(res.Manual, fmt.Sprintf(
						"record %q names pane %s labelled %q, which does not name %q; relabel it by hand",
						rec.Name, rec.BlockID, block.Label, rec.Name))
					liveOK = false
				case legacy:
					canonicalPane = canon
					if err := p.client.SetBlockLabel(ctx, sid, rec.BlockID, canon); err != nil {
						return res, fmt.Errorf("migrate: rename pane %s to %q: %w", rec.BlockID, canon, err)
					}
					res.Touched = append(res.Touched, "pane label: "+string(rec.BlockID))
				case canonicalPane != "" && block.Label != canonicalPane:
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

// paneNamesRecord reports whether the live pane label is the record's pane:
// it names the record's session (its name or an alias) or is exactly the label
// the record already stores. A live label that names another session is the
// mismatch the Binder rejects, and retagging it would turn that mismatch into
// an exact match.
func paneNamesRecord(rec Binding, label string) bool {
	if label == rec.PaneLabel || identityMatch(rec.Name, label) {
		return true
	}
	for _, alias := range rec.Aliases {
		if identityMatch(alias, label) {
			return true
		}
	}
	return false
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

// findBlockIn returns the block id inside the given window. A block with that
// id in another window is not the record's pane: the record names its tab, so
// a pane elsewhere must not be renamed or claimed for it.
func findBlockIn(view rex.SessionView, wid rex.WindowID, id rex.BlockID) (rex.Block, bool) {
	for _, w := range view.Windows {
		if w.ID != wid {
			continue
		}
		for _, b := range w.Blocks {
			if b.ID == id {
				return b, true
			}
		}
	}
	return rex.Block{}, false
}
