// Package cityscope answers which city a process is bound to and where that
// city's state lives. It is the one owner of the env→city rule, the state-dir
// naming rule, the canonical-dir/pin choice, the accepted session-label set,
// and the on-disk fallback-source discovery the migration walk uses.
//
// The package reads its inputs through two narrow edges so a test can drive
// them without a state store or a Rex server: Env (the environment) and
// Records (the ownership evidence a binding store carries). It imports
// nothing from the provider.
package cityscope

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Env is the environment the city scope resolves from. It is a value, not the
// process environment, so a caller (or a test) states exactly what it sees.
type Env struct {
	ExecCityName string // GC_EXEC_CITY_NAME
	ExecCityPath string // GC_EXEC_CITY_PATH
	RexCity      string // GC_REX_CITY
	CityPath     string // GC_CITY_PATH
	City         string // GC_CITY

	ExecStateDir string // GC_EXEC_STATE_DIR
	RexStateDir  string // GC_REX_STATE_DIR
	XDGStateHome string // XDG_STATE_HOME
	Home         string // resolved home directory
	HomeErr      error  // why Home is empty, when the lookup failed
}

// EnvFromOS reads the process environment. The home directory is resolved the
// way the state base needs it: os.UserHomeDir, with its error kept so Base
// reports the same failure the process would have seen before the move.
func EnvFromOS() Env {
	home, homeErr := os.UserHomeDir()
	return Env{
		ExecCityName: os.Getenv("GC_EXEC_CITY_NAME"),
		ExecCityPath: os.Getenv("GC_EXEC_CITY_PATH"),
		RexCity:      os.Getenv("GC_REX_CITY"),
		CityPath:     os.Getenv("GC_CITY_PATH"),
		City:         os.Getenv("GC_CITY"),
		ExecStateDir: os.Getenv("GC_EXEC_STATE_DIR"),
		RexStateDir:  os.Getenv("GC_REX_STATE_DIR"),
		XDGStateHome: os.Getenv("XDG_STATE_HOME"),
		Home:         home,
		HomeErr:      homeErr,
	}
}

// Base returns the directory whose entries are the per-city state dirs.
// GC_EXEC_STATE_DIR is gc's per-op state root and takes precedence; it must be
// absolute, so a relative value is an error rather than a root resolved
// against the caller's cwd. GC_REX_STATE_DIR is the provider's own override and
// fallback. Without either, the base is $XDG_STATE_HOME/rex-gascity, or
// ~/.local/state/rex-gascity.
func (e Env) Base() (string, error) {
	if e.ExecStateDir != "" {
		if !filepath.IsAbs(e.ExecStateDir) {
			return "", fmt.Errorf("provider: GC_EXEC_STATE_DIR %q is not absolute", e.ExecStateDir)
		}
		return e.ExecStateDir, nil
	}
	if e.RexStateDir != "" {
		return e.RexStateDir, nil
	}
	base := e.XDGStateHome
	if base == "" {
		if e.Home == "" {
			if e.HomeErr != nil {
				return "", e.HomeErr
			}
			return "", errors.New("provider: cannot resolve state dir: no home directory")
		}
		base = filepath.Join(e.Home, ".local", "state")
	}
	return filepath.Join(base, "rex-gascity"), nil
}

// Labels is the Rex label grammar for city sessions: the canonical and the
// legacy spelling. The set rule (canonical first, then legacy) lives here; the
// spellings are the caller's, because the tag grammar is shared with rig,
// agent and block labels.
type Labels struct {
	Canonical func(city string) string
	Legacy    func(city string) string
}

// Set returns the accepted session labels for cities: every canonical label
// first, then every legacy label, deduplicated in order with empty entries
// dropped. The first label is canonical for a new session; the legacy labels
// keep a session written by an older provider reachable.
func (l Labels) Set(cities []string) []string {
	out := make([]string, 0, 2*len(cities))
	seen := map[string]bool{}
	add := func(label string) {
		if label == "" || seen[label] {
			return
		}
		seen[label] = true
		out = append(out, label)
	}
	for _, city := range cities {
		add(l.Canonical(city))
	}
	for _, city := range cities {
		add(l.Legacy(city))
	}
	return out
}

// Scope is the city a process or a state base resolves to: the canonical city,
// the state dirs to read (canonical first), the fallback sources a merge must
// drain, and the accepted session labels.
type Scope struct {
	city      string
	canonical string
	dirs      []string
	fallback  []string
	labels    []string
	unread    []Unreadable
}

// City returns the canonical city: the pin when the caller is pinned, else
// "default".
func (s Scope) City() string { return s.city }

// CanonicalDir returns the state dir that takes writes and the lock, or ""
// when the scope has no state dir.
func (s Scope) CanonicalDir() string { return s.canonical }

// Dirs returns the state dirs to read, canonical first. The caller must not
// modify it.
func (s Scope) Dirs() []string { return s.dirs }

// FallbackSources returns the state dirs whose records belong to another city,
// so a merge must drain them into their canonical dir instead of walking them
// as a city of their own.
func (s Scope) FallbackSources() []string { return s.fallback }

// Labels returns the accepted Rex session labels, canonical first. The caller
// must not modify it.
func (s Scope) Labels() []string { return s.labels }

// Unreadable returns the city dirs a disk walk could not read, so the caller
// reports them instead of treating those cities as absent.
func (s Scope) Unreadable() []Unreadable { return s.unread }

// Resolve answers the scope for one caller. A pinned caller
// (GC_EXEC_CITY_NAME, else basename(GC_EXEC_CITY_PATH), else GC_REX_CITY) keeps
// exactly its pin, so two cities never cross-resolve. An unpinned caller cannot
// be told which pin wrote a binding, so the sibling city namespaces a pinned
// controller wrote under are appended after the canonical candidates.
func Resolve(env Env, labels Labels) (Scope, error) {
	base, err := env.Base()
	if err != nil {
		return Scope{}, err
	}
	_, pinned := PinnedCity(env)
	cities := Candidates(env)
	if !pinned {
		cities = append(cities, Siblings(base, cities)...)
	}
	return newScope(base, CityFromEnv(env), cities, labels), nil
}

// ResolveCities answers the scope for an explicit ordered city list (canonical
// first) without consulting the pin or discovering siblings. The canonical city
// is the first entry, so the caller that already chose its order states it once.
func ResolveCities(env Env, cities []string, labels Labels) (Scope, error) {
	base, err := env.Base()
	if err != nil {
		return Scope{}, err
	}
	city := ""
	if len(cities) > 0 {
		city = cities[0]
	}
	return newScope(base, city, cities, labels), nil
}

// newScope is the one place that turns ordered city names into the state dirs
// and labels a Scope carries, so Resolve, ResolveCities and FromDisk cannot
// disagree about the order or the label set.
func newScope(base, city string, cities []string, labels Labels) Scope {
	dirs := make([]string, 0, len(cities))
	for _, c := range cities {
		dirs = append(dirs, StateDir(base, c))
	}
	scope := Scope{city: city, dirs: dirs, labels: labels.Set(cities)}
	if len(dirs) > 0 {
		scope.canonical = dirs[0]
	}
	return scope
}

// StateDir returns the per-city state directory under base.
func StateDir(base, city string) string {
	return filepath.Join(base, safeName(city))
}

// safeName maps a city name to a single path element. It percent-encodes the
// name as a byte string: [a-z0-9-] stay as is and every other byte
// (including uppercase letters, '_', '.', path separators, '%' and UTF-8
// continuation bytes) becomes %XX with uppercase hex. The mapping is
// injective, so distinct cities never share a directory. The output holds
// only lowercase letters, digits, '-' and %XX escapes, so two outputs that
// differ only by letter case come from the same name: the mapping stays
// injective on case-insensitive filesystems too ("Acme" is "%41cme"). Dots
// and separators are always encoded, so the result is never "." or "..". An
// empty name becomes "%00".
func safeName(s string) string {
	if s == "" {
		return "%00"
	}
	const hexdigits = "0123456789ABCDEF"
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-':
			sb.WriteByte(c)
		default:
			sb.WriteByte('%')
			sb.WriteByte(hexdigits[c>>4])
			sb.WriteByte(hexdigits[c&15])
		}
	}
	return sb.String()
}

// decodeSafeName reverses safeName's percent encoding. It only accepts the
// bytes safeName emits (lowercase letters, digits, '-' and uppercase %XX
// escapes) so a directory name that safeName would never produce is rejected.
func decodeSafeName(s string) (string, bool) {
	if s == "" {
		return "", false
	}
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '%' {
			if i+2 >= len(s) {
				return "", false
			}
			hi, ok := hexVal(s[i+1])
			if !ok {
				return "", false
			}
			lo, ok := hexVal(s[i+2])
			if !ok {
				return "", false
			}
			out = append(out, hi<<4|lo)
			i += 2
			continue
		}
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-':
			out = append(out, c)
		default:
			return "", false
		}
	}
	return string(out), true
}

// hasControl reports whether s contains a C0 control byte. safeName encodes
// the empty city as %00, which decodes to NUL; no real namespace has one, so
// discovery drops it.
func hasControl(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 {
			return true
		}
	}
	return false
}

func hexVal(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	default:
		return 0, false
	}
}

// cityNameFromPath names a city by the last component of the path gc serves it
// from. gc's contract uses absolute paths, which filepath.Clean keeps under a
// named directory; an empty base (the naked root) or one that is only dots
// names nothing, so it yields "" and the caller falls through to the next
// source rather than pinning a namespace like "." or "/".
func cityNameFromPath(path string) string {
	name := filepath.Base(filepath.Clean(path))
	switch name {
	case "", ".", "..", string(filepath.Separator):
		return ""
	}
	return name
}

// cityPin returns the explicit city a caller is bound to, or "" when it is
// unpinned. gc's per-op city contract takes precedence: GC_EXEC_CITY_NAME is
// the city's name, and a caller that carries only GC_EXEC_CITY_PATH is named by
// that path's last component. GC_REX_CITY is the provider's own pin for callers
// that run the script without gc, kept as the fallback.
//
// The pin is a city NAME, never a path. Using the raw GC_EXEC_CITY_PATH as the
// pin made the Rex session label gc:<absolute path> and split a city's sidecar
// state into a second, path-encoded namespace the moment gc started setting the
// variable (GCREX-40's review flagged the label; gc edge made it real).
func cityPin(env Env) string {
	if env.ExecCityName != "" {
		return env.ExecCityName
	}
	if v := cityNameFromPath(env.ExecCityPath); v != "" {
		return v
	}
	return env.RexCity
}

// PinnedCity returns the env's explicit city pin and whether one is set.
// CityFromEnv substitutes "default" when unpinned; a caller that has to decide
// whether a value belongs to one named city (for example a GC_REX_SERVER
// override) needs the pin itself and this reports it.
func PinnedCity(env Env) (string, bool) {
	pin := cityPin(env)
	return pin, pin != ""
}

// CityFromEnv returns the canonical city namespace for env. A pinned caller
// keeps exactly its pin; without one the namespace is the fixed "default".
//
// RPP v0 carries no city, and the exec runtime provider passes the caller's
// env through unchanged, so different gc callers on one city see a different
// environment: the launchd controller carries no GC_CITY*, while session and
// nudge-poller processes carry GC_CITY_PATH. Resolving the store from
// GC_CITY_PATH/GC_CITY therefore made the provider disagree with itself
// depending on the caller (GCREX-17): start wrote one namespace and the
// nudge poller read another. GC_CITY_PATH/GC_CITY are incidental (the start
// config carries them but the runtime contract does not), so they do not
// select the canonical store. gc's GC_EXEC_CITY_NAME/GC_EXEC_CITY_PATH are its
// own city key and do select it; set GC_REX_CITY to isolate cities that share
// one Rex server when running the script outside gc.
func CityFromEnv(env Env) string {
	if v := cityPin(env); v != "" {
		return v
	}
	return "default"
}

// Siblings returns the city namespaces that have a state dir under base,
// excluding the names in exclude. It lets an unpinned lookup (no city pin)
// discover the pin a sibling controller wrote under: the caller and the
// controller share one machine state base, and the city name is recoverable
// from the directory name because safeName is injective. Only a name that
// re-encodes to the directory name is trusted, so a stray or hand-made
// directory never becomes a lookup namespace. The result is sorted for a
// stable, documented precedence; an unreadable base yields no siblings.
func Siblings(base string, exclude []string) []string {
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil
	}
	seen := make(map[string]bool, len(exclude))
	for _, city := range exclude {
		seen[city] = true
	}
	var out []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		city, ok := decodeSafeName(name)
		if !ok || safeName(city) != name || seen[city] || hasControl(city) {
			continue
		}
		seen[city] = true
		out = append(out, city)
	}
	sort.Strings(out)
	return out
}

// Candidates returns the ordered, deduplicated namespaces a lookup should read
// across, canonical first. A pin (GC_EXEC_CITY_NAME, then
// basename(GC_EXEC_CITY_PATH), then GC_REX_CITY) is the only candidate, so two
// cities pinned to different values never cross-resolve. Otherwise the
// canonical "default" comes first, followed by the incidental
// basename(GC_CITY_PATH) and GC_CITY, where a record written by an earlier
// version (or an older caller) may still live.
func Candidates(env Env) []string {
	if v := cityPin(env); v != "" {
		return []string{v}
	}
	var out []string
	seen := map[string]bool{}
	add := func(v string) {
		if v == "" || seen[v] {
			return
		}
		seen[v] = true
		out = append(out, v)
	}
	add("default")
	if env.CityPath != "" {
		add(filepath.Base(env.CityPath))
	}
	add(env.City)
	return out
}
