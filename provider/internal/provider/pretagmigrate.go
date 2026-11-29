package provider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/docbobo/rex-gascity/internal/rex"
)

// This file is the one-time migration off the labels and state-dir spellings
// providers wrote before the bracketed kind tags (ADR-0022). It is driven by
// the pack's `pretag-labels` doctor check: `--check` runs the dry run, `--fix`
// applies it. The legacy readers stay in place; they are the safety net while
// a city is unconverted.
//
// A binding record's TabLabel/PaneLabel is compared to the *live* window/block
// label (Binding.acceptsTabLabel, binding.go:94), so rewriting a record alone
// would stop it resolving. The migration is therefore all-or-nothing per
// record: rename the live label first, then rewrite the record. When Rex is
// unreachable nothing is rewritten and the report names the manual step.

// PretagReport is the migration's JSON answer. In check mode every list names
// what would change; in fix mode it names what did. Manual names steps this
// command will not take (a stale record, a label it cannot attribute, a
// duplicate state-dir entry). Format is the state/format marker: the generation
// found before this run, and the generation written after a fix (0 when the
// marker is missing, which is the pre-tag generation).
type PretagReport struct {
	Mode          string   `json:"mode"` // check or fix
	Rex           string   `json:"rex"`  // ok, unavailable
	Format        int      `json:"format"`
	FormatCurrent int      `json:"format_current"`
	Dirs          []string `json:"dirs,omitempty"`
	Records       []string `json:"records,omitempty"`
	Sessions      []string `json:"sessions,omitempty"`
	Windows       []string `json:"windows,omitempty"`
	Blocks        []string `json:"blocks,omitempty"`
	Manual        []string `json:"manual,omitempty"`
}

// Pending reports whether the report names a pre-tag form, a step left to the
// operator, or an unrecorded generation. The marker is a hint, not proof: a
// marker at the current generation does not hide sidecars that still look
// pre-tag. A fix's lists name what it converted, so Pending is not the doctor
// row's verdict after a fix; Remaining is.
func (r PretagReport) Pending() bool {
	return r.Format < r.FormatCurrent || len(r.Dirs) > 0 || len(r.Records) > 0 ||
		len(r.Sessions) > 0 || len(r.Windows) > 0 || len(r.Blocks) > 0 ||
		len(r.Manual) > 0
}

// Remaining reports whether the doctor row still fails after this run: any
// pending item in check mode, and in fix mode only a step left to the operator
// or a generation it could not record, because a fix's lists name what it
// converted.
func (r PretagReport) Remaining() bool {
	if r.Format < r.FormatCurrent || len(r.Manual) > 0 {
		return true
	}
	return r.Mode != "fix" && r.Pending()
}

// Artifacts reports whether this run saw a label, record or directory to
// convert, ignoring the marker. The doctor headline distinguishes the two.
func (r PretagReport) Artifacts() bool {
	return len(r.Dirs) > 0 || len(r.Records) > 0 || len(r.Sessions) > 0 ||
		len(r.Windows) > 0 || len(r.Blocks) > 0
}

// PretagMigrate converts the pre-tag forms this city can safely rewrite and
// reports the rest. It is idempotent: a converted city reports nothing and
// changes nothing on a second run. A missing or older state/format marker does
// not skip the scan; the marker records the generation after a conversion, and
// a city whose sidecars still look pre-tag is migrated again.
func (p *Provider) PretagMigrate(ctx context.Context, dryRun bool) (PretagReport, error) {
	rep := PretagReport{Mode: "check", Rex: "ok", FormatCurrent: CurrentStateFormat}
	if !dryRun {
		rep.Mode = "fix"
	}
	marker, err := readFormatMarker()
	if err != nil {
		return rep, err
	}
	rep.Format = marker

	rep, err = p.pretagConvert(ctx, rep, dryRun)
	if err != nil {
		return rep, err
	}
	if !dryRun {
		if err := writeFormatMarker(CurrentStateFormat); err != nil {
			rep.Manual = appendUnique(rep.Manual, fmt.Sprintf("record the state format: %v", err))
		} else {
			// The report names the generation now on disk, so a successful fix
			// reads clean (and the doctor row exits 0) in the same run.
			rep.Format = CurrentStateFormat
		}
	}
	return rep, nil
}

// CurrentStateFormat is the state/format generation this build writes. 1 is
// the pre-tag generation (no marker at the base); 2 is tagged labels and
// pinned state dirs.
const CurrentStateFormat = 2

// formatMarkerName is the base-level marker beside the per-city dirs, so one
// file records the generation for every city.
const formatMarkerName = "format"

func formatMarkerPath() (string, error) {
	base, err := stateBase()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, formatMarkerName), nil
}

// readFormatMarker returns the recorded generation, 0 when the file is
// missing. An unreadable or non-numeric marker is an error, not a guess.
func readFormatMarker() (int, error) {
	path, err := formatMarkerPath()
	if err != nil {
		return 0, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("pretag-migrate: read format marker %s: %w", path, err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0, fmt.Errorf("pretag-migrate: format marker %s is not a number: %w", path, err)
	}
	return n, nil
}

// writeFormatMarker records generation at <base>/format, atomically.
func writeFormatMarker(generation int) error {
	path, err := formatMarkerPath()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, formatMarkerName+".*")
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

// pretagConvert is PretagMigrate's scan and rewrite, without the marker.
func (p *Provider) pretagConvert(ctx context.Context, rep PretagReport, dryRun bool) (PretagReport, error) {
	dirs := p.ns.Dirs()
	if len(dirs) == 0 {
		resolved, err := StateDirs([]string{p.city})
		if err != nil {
			return rep, err
		}
		dirs = resolved
	}
	canonicalDir := dirs[0]

	// The fallback state dirs are the spellings CityCandidates reads for an
	// unpinned caller (statedir.go:240): "default" and the two incidental city
	// names. With a pin they name the same city, so their records move to the
	// pinned dir. Without a pin there is no canonical dir to move to.
	for _, dir := range p.pretagStateAliases(canonicalDir) {
		if !dirExists(dir) {
			continue
		}
		rep.Dirs = appendUnique(rep.Dirs, dir)
		if dryRun {
			continue
		}
		rep.Manual = append(rep.Manual, mergePretagStateDir(dir, canonicalDir)...)
	}

	records, err := p.bindings.List()
	if err != nil {
		return rep, fmt.Errorf("pretag-migrate: list binding records: %w", err)
	}
	if len(records) == 0 {
		return rep, nil
	}

	sessions, err := p.client.ListSessions(ctx)
	if err != nil {
		if !errors.Is(err, rex.ErrUnavailable) {
			return rep, fmt.Errorf("pretag-migrate: list sessions: %w", err)
		}
		rep.Rex = "unavailable"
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

	unavailable := rep.Rex != "ok"
	for _, sid := range order {
		recs := bySession[sid]
		canonicalSession := rexSessionLabel(p.city)
		renameSession := false
		if !unavailable {
			// The live label names the city under either grammar. An unpinned
			// caller (the doctor runs without gc's per-op city env) falls back to
			// "default", so trusting p.city would rename the session, and rewrite
			// its records, to "[city] default". With a pin, p.city stays
			// authoritative and only the exact legacy spelling is renamed.
			if cityPin() == "" {
				if city, ok := cityOfSessionLabel(live[sid]); ok && city != "" {
					canonicalSession = rexSessionLabel(city)
					renameSession = live[sid] != canonicalSession
				} else {
					// No city in the live label: keep the city a record names
					// rather than the caller's fallback.
					for _, rec := range recs {
						if city, ok := cityOfSessionLabel(rec.SessionLabel); ok && city != "" {
							canonicalSession = rexSessionLabel(city)
							break
						}
					}
				}
			} else if live[sid] == legacySessionLabel(p.city) {
				renameSession = true
			}
			if renameSession {
				for id, label := range live {
					if id != sid && label == canonicalSession {
						rep.Manual = append(rep.Manual, fmt.Sprintf(
							"session %s carries the pre-tag label %q, but session %s already carries %q; rename one by hand",
							sid, live[sid], id, canonicalSession))
						renameSession = false
					}
				}
			}
		}

		var view rex.SessionView
		haveView := false
		if !unavailable {
			v, err := p.client.SessionView(ctx, sid)
			if err != nil {
				rep.Manual = append(rep.Manual, fmt.Sprintf("session %s: read live labels: %v", sid, err))
			} else {
				view, haveView = v, true
			}
		}
		if !haveView {
			for _, rec := range recs {
				if _, _, _, needs := p.pretagRecordNeeds(rec); needs {
					rep.Records = appendUnique(rep.Records, string(rec.Name))
				}
			}
			continue
		}

		if renameSession {
			if dryRun {
				rep.Sessions = appendUnique(rep.Sessions, string(sid))
			} else if err := p.client.SetSessionLabel(ctx, sid, canonicalSession); err != nil {
				rep.Manual = append(rep.Manual, fmt.Sprintf("session %s: rename to %q: %v", sid, canonicalSession, err))
			} else {
				rep.Sessions = appendUnique(rep.Sessions, string(sid))
			}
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
				rep.Manual = append(rep.Manual, fmt.Sprintf(
					"record %q names tab %s, which live session %s does not have; the record is stale", rec.Name, rec.WindowID, sid))
				liveOK = false
			case window.Label != canonicalTab:
				if pretagTabLabel(rec.Name, window.Label, p.townTab) != canonicalTab {
					rep.Manual = append(rep.Manual, fmt.Sprintf(
						"record %q names tab %s labelled %q, not the pre-tag form of %q; relabel it by hand",
						rec.Name, rec.WindowID, window.Label, canonicalTab))
					liveOK = false
				} else if dryRun {
					rep.Windows = appendUnique(rep.Windows, string(rec.WindowID))
				} else if err := p.client.SetWindowLabel(ctx, sid, rec.WindowID, canonicalTab); err != nil {
					rep.Manual = append(rep.Manual, fmt.Sprintf("tab %s: rename to %q: %v", rec.WindowID, canonicalTab, err))
					liveOK = false
				} else {
					rep.Windows = appendUnique(rep.Windows, string(rec.WindowID))
				}
			}

			block, ok := findBlock(view, rec.BlockID)
			switch {
			case !ok:
				rep.Manual = append(rep.Manual, fmt.Sprintf(
					"record %q names pane %s, which live session %s does not have; the record is stale", rec.Name, rec.BlockID, sid))
				liveOK = false
			default:
				if canon, legacy := pretagPaneLabel(block.Label); legacy {
					canonicalPane = canon
					if dryRun {
						rep.Blocks = appendUnique(rep.Blocks, string(rec.BlockID))
					} else if err := p.client.SetBlockLabel(ctx, sid, rec.BlockID, canon); err != nil {
						rep.Manual = append(rep.Manual, fmt.Sprintf("pane %s: rename to %q: %v", rec.BlockID, canon, err))
						liveOK = false
					} else {
						rep.Blocks = appendUnique(rep.Blocks, string(rec.BlockID))
					}
				} else if canonicalPane != "" && block.Label != canonicalPane {
					rep.Manual = append(rep.Manual, fmt.Sprintf(
						"record %q names pane %s labelled %q, not the pre-tag form of %q; relabel it by hand",
						rec.Name, rec.BlockID, block.Label, canonicalPane))
					liveOK = false
				}
			}

			if !liveOK {
				rep.Records = appendUnique(rep.Records, string(rec.Name))
				continue
			}
			if dryRun {
				rep.Records = appendUnique(rep.Records, string(rec.Name))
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
				return rep, fmt.Errorf("pretag-migrate: rewrite record %q: %w", rec.Name, err)
			}
			rep.Records = appendUnique(rep.Records, string(rec.Name))
		}
	}

	if unavailable {
		rep.Manual = appendUnique(rep.Manual,
			"the Rex server is unavailable: live labels were not read and no binding record was rewritten; run `gc doctor --fix` once Rex is reachable")
	}
	return rep, nil
}

// pretagRecordNeeds reports whether a binding record still carries a pre-tag
// spelling, and the canonical session, tab and pane labels it should carry. A
// pane label the grammar cannot reconstruct (a bare agent with no identity
// parenthesis) leaves pane empty and does not by itself mark the record.
func (p *Provider) pretagRecordNeeds(rec Binding) (session, tab, pane string, needs bool) {
	// The stored session label names the city under either grammar. Deriving it
	// from the label keeps an unpinned caller (p.city "default") from rewriting
	// the record to "[city] default" and mislabelling the city.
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

// pretagStateAliases is the fallback dirs that name this city under an older
// spelling: the candidates StateCandidates reads for an unpinned caller. It is
// empty without a city pin, because then no dir is canonical for the city.
func (p *Provider) pretagStateAliases(canonicalDir string) []string {
	if cityPin() == "" {
		return nil
	}
	base, err := stateBase()
	if err != nil {
		return nil
	}
	seen := map[string]bool{safeName(p.city): true}
	var out []string
	add := func(city string) {
		if city == "" {
			return
		}
		encoded := safeName(city)
		if seen[encoded] {
			return
		}
		seen[encoded] = true
		dir := filepath.Join(base, encoded)
		if filepath.Clean(dir) == filepath.Clean(canonicalDir) {
			return
		}
		out = append(out, dir)
	}
	add("default")
	add(cityNameFromPath(os.Getenv("GC_CITY_PATH")))
	add(os.Getenv("GC_CITY"))
	return out
}

// mergePretagStateDir moves the sidecar stores of fallback state dir from into
// the canonical dir to. A name that exists in both is left in both and
// reported: the canonical copy wins, and the operator decides about the other.
// It removes the directories it emptied, so a second run finds nothing.
func mergePretagStateDir(from, to string) []string {
	var manual []string
	entries, err := os.ReadDir(from)
	if err != nil {
		return []string{fmt.Sprintf("state dir %s: %v", from, err)}
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || (name != "bindings" && name != "activity" && name != "meta") {
			manual = append(manual, fmt.Sprintf("state dir %s holds %q; move or delete it by hand", from, name))
			continue
		}
		src := filepath.Join(from, name)
		dst := filepath.Join(to, name)
		if err := os.MkdirAll(dst, 0o755); err != nil {
			manual = append(manual, fmt.Sprintf("state dir %s: %v", from, err))
			continue
		}
		files, err := os.ReadDir(src)
		if err != nil {
			manual = append(manual, fmt.Sprintf("state dir %s: %v", src, err))
			continue
		}
		for _, file := range files {
			s, d := filepath.Join(src, file.Name()), filepath.Join(dst, file.Name())
			if _, err := os.Lstat(d); err == nil {
				manual = append(manual, fmt.Sprintf("%s/%s exists in both %s and %s; the canonical copy wins", name, file.Name(), from, to))
				continue
			}
			if err := os.Rename(s, d); err != nil {
				manual = append(manual, fmt.Sprintf("state dir %s: %v", from, err))
			}
		}
		removeEmptyDir(src)
	}
	removeEmptyDir(from)
	return manual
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

func appendUnique(list []string, value string) []string {
	for _, existing := range list {
		if existing == value {
			return list
		}
	}
	return append(list, value)
}
