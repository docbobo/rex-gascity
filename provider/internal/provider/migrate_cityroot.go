package provider

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// migrationCityRoot resolves the city root whose rex.toml the tagged-labels
// step reads for one city being migrated. A migration walk advances every city
// state dir under the base in one run, so the process environment's one city
// path cannot name them all. gc's supervisor registry ($GC_HOME/cities.toml,
// default ~/.gc/cities.toml) is the machine-wide city-name-to-root map; the
// process city path is the fallback only when it names this city, so one
// city's rules are never applied to another city.
func migrationCityRoot(city string) string {
	if root := registryCityRoot(city); root != "" {
		return root
	}
	e := env()
	pin, _ := PinnedCity()
	for _, candidate := range []string{e.ExecCityPath, e.CityPath} {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		if pin == city || (pin == "" && filepath.Base(filepath.Clean(candidate)) == city) {
			return candidate
		}
	}
	return ""
}

// registryCityRoot reads gc's cities registry and returns the path registered
// for city. A missing, unreadable or malformed registry is no mapping: the
// caller falls back to a process path that names the city, else embedded
// rules.
func registryCityRoot(city string) string {
	home := strings.TrimSpace(os.Getenv("GC_HOME"))
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil || h == "" {
			return ""
		}
		home = filepath.Join(h, ".gc")
	}
	data, err := os.ReadFile(filepath.Join(home, "cities.toml"))
	if err != nil {
		return ""
	}
	var reg struct {
		Cities []struct {
			Path string `toml:"path"`
			Name string `toml:"name"`
		} `toml:"cities"`
	}
	if _, err := toml.Decode(string(data), &reg); err != nil {
		return ""
	}
	for _, entry := range reg.Cities {
		path := strings.TrimSpace(entry.Path)
		if path == "" {
			continue
		}
		name := strings.TrimSpace(entry.Name)
		if name == "" {
			name = filepath.Base(filepath.Clean(path))
		}
		if name == city {
			return path
		}
	}
	return ""
}
