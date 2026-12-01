package cityscope

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// VersionFile is the per-city format marker at the city dir root, beside lock/
// and bindings/. A city without one predates the marker. The provider writes
// the same file, so it reads this constant instead of repeating the name.
const VersionFile = "format-version"

// Records is the ownership evidence a state dir's binding records carry. The
// scope reads ownership only through this edge, so the fallback rule stays
// testable without a state store and the provider keeps the record format.
type Records interface {
	// Names returns the set of cities a state dir's records name, and how many
	// records name none. An error means the dir could not be read.
	Names(dir string) (map[string]bool, int, error)
	// Effective names the city a state dir holds. A non-"default" dir is named
	// by its encoded basename; the legacy "default" dir is named by the session
	// labels its records carry, because the dir alone does not know the pin.
	Effective(dir, decoded string) string
}

// Unreadable is one city dir a disk walk could not read: the city it holds,
// the dir to report, and why. Reporting it keeps one broken city from hiding
// the others.
type Unreadable struct {
	City string
	Dir  string
	Err  string
}

// FromDisk walks base and returns the scope its entries describe: the city
// dirs worth reading (canonical first, the legacy "default" dir last), the
// fallback sources a merge must drain, and the dirs whose state could not be
// read.
//
// A name is trusted only when decodeSafeName round-trips through safeName, so a
// stray or hand-made directory never becomes a city. A dir is a city when it
// carries a version marker or at least one binding record, plus the legacy
// "default" dir which is always inspected because it may hold another city's
// records to merge. An empty stray dir (a leftover fake test city) is left
// alone: writing a marker into it would invent state.
//
// The legacy "default" dir is not its own canonical when its records name a
// city: the pinned dir safeName(city) is canonical, and "default" is a source
// the merge step drains into it.
func FromDisk(base string, rec Records, labels Labels) (Scope, error) {
	entries, err := os.ReadDir(base)
	if errors.Is(err, os.ErrNotExist) {
		return Scope{}, nil
	}
	if err != nil {
		return Scope{}, fmt.Errorf("migrate: read state base %s: %w", base, err)
	}
	var scope Scope
	type cityDir struct {
		dir  string
		city string
	}
	var found []cityDir
	seen := map[string]bool{}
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
		if owner := Owner(dir, city, rec); owner != "" {
			canonical = filepath.Join(base, safeName(owner))
			reportCity = owner
			scope.fallback = append(scope.fallback, dir)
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
				ok, err := HasState(checkDir)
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
				scope.unread = append(scope.unread, Unreadable{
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
		found = append(found, cityDir{dir: canonical, city: reportCity})
	}
	sort.Slice(found, func(i, j int) bool {
		iDefault := filepath.Base(found[i].dir) == "default"
		jDefault := filepath.Base(found[j].dir) == "default"
		if iDefault != jDefault {
			return !iDefault
		}
		return found[i].dir < found[j].dir
	})
	cityNames := make([]string, 0, len(found))
	for _, cd := range found {
		scope.dirs = append(scope.dirs, cd.dir)
		cityNames = append(cityNames, cd.city)
	}
	if len(cityNames) > 0 {
		scope.canonical = scope.dirs[0]
		scope.city = cityNames[0]
	}
	scope.labels = labels.Set(cityNames)
	return scope, nil
}

// DirName returns the city name a state dir's basename encodes, and whether the
// basename is a name safeName could have produced. A caller that already has a
// dir (the migration walk) names its city through this instead of decoding the
// directory itself.
func DirName(dir string) (string, bool) { return decodeSafeName(filepath.Base(dir)) }

// Owner names the city a state dir belongs to when the dir is a fallback source
// instead of that city's pinned directory. Binding records are the ownership
// evidence: a dir whose records all name one other city is a source for that
// city, so the walk resolves the pinned dir and never records a version marker
// in the source. A dir with no records, mixed cities, or an unnamed record
// stays its own entry for the operator to split.
func Owner(dir, decoded string, rec Records) string {
	if decoded == "default" {
		if derived := EffectiveCity(dir, "default", rec); derived != "default" {
			return derived
		}
		return ""
	}
	names, unnamed, err := rec.Names(dir)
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

// EffectiveCity names the city a state dir holds. A non-"default" dir is named
// by its encoded basename; the legacy "default" dir is named by its records.
func EffectiveCity(dir, decoded string, rec Records) string {
	return rec.Effective(dir, decoded)
}

// HasState reports whether dir already holds city state worth walking: a
// version marker or at least one binding record. A missing bindings dir is
// absence, and an empty one holds no state; any other read error is returned
// so the walk can report it against the city rather than treating the city as
// absent. A marker does not short-circuit that read: it says the city exists,
// not that its binding records can be inspected, so a marker-only city is one
// whose bindings dir is missing, never one whose bindings path is unreadable.
func HasState(dir string) (bool, error) {
	marked := fileExists(filepath.Join(dir, VersionFile))
	entries, err := os.ReadDir(filepath.Join(dir, "bindings"))
	if errors.Is(err, os.ErrNotExist) {
		return marked, nil
	}
	if err != nil {
		return false, err
	}
	return marked || len(entries) > 0, nil
}

// HasFallbackSource reports whether a sibling dir holds binding records naming
// this city. Such a source must reach the merge step even when the city's own
// marker is already past it: the marker says nothing about work left in a
// fallback dir that was never walked.
func HasFallbackSource(dir, city string, rec Records) bool {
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
		names, _, err := rec.Names(src)
		if err != nil {
			continue
		}
		if names[city] {
			return true
		}
	}
	return false
}

// ForeignNames returns the other cities a state dir's records name. An empty
// result means the dir does not claim to belong to another city; an ambiguous
// dir (mixed cities or an unnamed record) still lists its foreign owners, so
// the walk can leave its records and marker alone.
func ForeignNames(dir, decoded string, rec Records) []string {
	names, _, err := rec.Names(dir)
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

// Cycle follows a dir's fallback ownership. It returns the owners in the chain
// when that chain loops back to a dir it already visited, and nil when the
// chain ends at a city that owns itself or at an absent dir. A cycle has no
// destination to merge into, so the walk must report the split instead of
// skipping both dirs silently.
func Cycle(dir, decoded string, rec Records) []string {
	base := filepath.Dir(dir)
	seen := map[string]bool{}
	var chain []string
	for curDir, curName := dir, decoded; ; {
		if seen[curDir] {
			return chain
		}
		seen[curDir] = true
		owner := Owner(curDir, curName, rec)
		if owner == "" {
			return nil
		}
		chain = append(chain, owner)
		curDir, curName = filepath.Join(base, safeName(owner)), owner
	}
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
