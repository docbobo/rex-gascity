package provider

import (
	"github.com/docbobo/rex-gascity/internal/cityscope"
)

// This file is the provider's edge to the cityscope package, which owns the
// env→city rule, state-dir naming, the canonical-dir/pin choice, the accepted
// session-label set, and fallback-source discovery. The functions here keep the
// provider's published names and hand the question to the module; they hold no
// rule of their own.

// env is the process environment the city scope resolves from.
func env() cityscope.Env { return cityscope.EnvFromOS() }

// cityLabels is the Rex label grammar for city sessions: the canonical
// "[city] <city>" spelling and the legacy "gc:<city>" one. The spellings stay
// here because the tag grammar is shared with rig, agent and block labels; the
// set rule is cityscope's.
var cityLabels = cityscope.Labels{
	Canonical: rexSessionLabel,
	Legacy:    legacySessionLabel,
}

// cityRecords is the binding store as the ownership evidence cityscope reads.
// The record format and the session-label grammar stay in the provider; the
// fallback rule is the module's.
type cityRecords struct{}

func (cityRecords) Names(dir string) (map[string]bool, int, error) {
	return stateDirCityNames(dir)
}

func (cityRecords) Effective(dir, decoded string) string {
	return effectiveCity(dir, decoded)
}

// stateBase returns the directory whose entries are the per-city state dirs.
func stateBase() (string, error) { return env().Base() }

// StateDir returns the per-city state directory that holds the sidecar
// stores.
func StateDir(city string) (string, error) {
	base, err := stateBase()
	if err != nil {
		return "", err
	}
	return cityscope.StateDir(base, city), nil
}

// cityPin returns the explicit city a caller is bound to, or "" when it is
// unpinned.
func cityPin() string {
	pin, _ := cityscope.PinnedCity(env())
	return pin
}

// PinnedCity returns this process's explicit city pin and whether one is set.
func PinnedCity() (string, bool) { return cityscope.PinnedCity(env()) }

// CityFromEnv returns the canonical city namespace for this process.
func CityFromEnv() string { return cityscope.CityFromEnv(env()) }

// SiblingCityNamespaces returns the city namespaces that have a state dir
// beside the caller's, excluding the names in exclude.
func SiblingCityNamespaces(exclude []string) []string {
	base, err := stateBase()
	if err != nil {
		return nil
	}
	return cityscope.Siblings(base, exclude)
}

// CityCandidates returns the ordered, deduplicated namespaces a lookup should
// read across, canonical first.
func CityCandidates() []string { return cityscope.Candidates(env()) }

// StateDirs resolves each city namespace to its per-city state directory, in
// the order given (canonical first). It fails if any directory cannot be
// resolved, so a caller never silently drops a namespace.
func StateDirs(cities []string) ([]string, error) {
	base, err := stateBase()
	if err != nil {
		return nil, err
	}
	dirs := make([]string, 0, len(cities))
	for _, city := range cities {
		dirs = append(dirs, cityscope.StateDir(base, city))
	}
	return dirs, nil
}

// SessionLabels returns the accepted Rex session labels for cities.
func SessionLabels(cities []string) []string { return cityLabels.Set(cities) }
