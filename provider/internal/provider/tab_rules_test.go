package provider

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// writeTabRules writes content as rex.toml under a fresh city root and
// returns the root.
func writeTabRules(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "rex.toml"), []byte(content), 0o644); err != nil {
		t.Fatalf("write rex.toml: %v", err)
	}
	return dir
}

func mustLoadTabRules(t *testing.T, cityRoot string) *tabRules {
	t.Helper()
	rules, err := loadTabRules(cityRoot)
	if err != nil {
		t.Fatalf("loadTabRules(%q): %v", cityRoot, err)
	}
	return rules
}

// TestTabRulesDefaults pins the embedded defaults: no rex.toml reproduces
// today's start tab labels, except that a non-town name with no GC_RIG now
// reaches the town tab (ADR-0053).
func TestTabRulesDefaults(t *testing.T) {
	tests := []struct {
		name     string
		sess     string
		env      map[string]string
		city     string
		wantTab  string
		wantTown bool
	}{
		{
			name:     "town name without GC_RIG",
			sess:     "mayor",
			env:      map[string]string{"GC_ALIAS": "mayor", "GC_AGENT": "mayor", "GC_SESSION_NAME": "mayor", "GC_SESSION_ID": "mc-123"},
			city:     "my-city",
			wantTab:  "[city] my-city",
			wantTown: true,
		},
		{
			name:     "town-style wisp name with GC_RIG",
			sess:     "gc__worker-mc-wisp-aaaa",
			env:      map[string]string{"GC_RIG": "rex-gascity", "GC_ALIAS": "gc.worker", "GC_AGENT": "mc-wisp-aaaa", "GC_SESSION_NAME": "gc__worker-mc-wisp-aaaa", "GC_SESSION_ID": "mc-456"},
			city:     "my-city",
			wantTab:  "[rig] rex-gascity",
			wantTown: false,
		},
		{
			name:     "rig name without GC_RIG reaches the town tab",
			sess:     "Indigo--dog-1",
			env:      map[string]string{},
			city:     "my-city",
			wantTab:  "[city] my-city",
			wantTown: true,
		},
		{
			name:     "short pool name with GC_RIG",
			sess:     "gc__short-mc-wisp-cccc",
			env:      map[string]string{"GC_RIG": "rex-gascity", "GC_TEMPLATE": "rex-gascity/gc.short", "GC_AGENT": "mc-wisp-cccc", "GC_SESSION_NAME": "gc__short-mc-wisp-cccc", "GC_SESSION_ID": "mc-ccc"},
			city:     "my-city",
			wantTab:  "[rig] rex-gascity",
			wantTown: false,
		},
		{
			name:     "pre-GC_TEMPLATE alias with GC_RIG",
			sess:     "rig--agent",
			env:      map[string]string{"GC_RIG": "rig", "GC_ALIAS": "agent-2", "GC_SESSION_NAME": "rig--agent"},
			city:     "my-city",
			wantTab:  "[rig] rig",
			wantTown: false,
		},
		{
			name:     "empty city falls back to Gas City",
			sess:     "mayor",
			env:      map[string]string{},
			city:     "",
			wantTab:  "[city] Gas City",
			wantTown: true,
		},
		{
			name:     "GC_RIG wins over the catch-all for a town name",
			sess:     "mayor",
			env:      map[string]string{"GC_RIG": "rex-gascity"},
			city:     "my-city",
			wantTab:  "[rig] rex-gascity",
			wantTown: false,
		},
	}
	rules := mustLoadTabRules(t, t.TempDir())
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotTab, gotTown, err := rules.evaluate(tt.env, tt.sess, tt.city)
			if err != nil {
				t.Fatalf("evaluate: %v", err)
			}
			if gotTab != tt.wantTab {
				t.Errorf("tab = %q, want %q", gotTab, tt.wantTab)
			}
			if gotTown != tt.wantTown {
				t.Errorf("town = %v, want %v", gotTown, tt.wantTown)
			}
		})
	}
}

// TestTabRulesCity table-drives the city rule grammar: order, conditions,
// templates, empty renders and clamping.
func TestTabRulesCity(t *testing.T) {
	long := strings.Repeat("x", 200)
	exact := strings.Repeat("y", maxRexLabel)
	tests := []struct {
		name     string
		rules    string
		sess     string
		env      map[string]string
		city     string
		wantTab  string
		wantTown bool
	}{
		{
			name:     "city catch-all names the town tab",
			rules:    "[[tab_rule]]\ntab = \"[city] HQ\"\n",
			sess:     "mayor",
			env:      map[string]string{},
			city:     "my-city",
			wantTab:  "[city] HQ",
			wantTown: true,
		},
		{
			name:     "city catch-all uses the Gas City fallback",
			rules:    "[[tab_rule]]\ntab = \"[city] HQ\"\n",
			sess:     "worker",
			env:      map[string]string{},
			city:     "",
			wantTab:  "[city] HQ",
			wantTown: true,
		},
		{
			name: "first match wins",
			rules: "[[tab_rule]]\nmatch.env.GC_TEMPLATE = '/crew$'\ntab = \"crew\"\n\n" +
				"[[tab_rule]]\nmatch.env.GC_TEMPLATE = '/crew$'\ntab = \"second\"\n",
			sess:     "acme--crew",
			env:      map[string]string{"GC_TEMPLATE": "acme/crew"},
			city:     "my-city",
			wantTab:  "crew",
			wantTown: false,
		},
		{
			name: "first matching rule that does not match falls through to defaults",
			rules: "[[tab_rule]]\nmatch.env.GC_TEMPLATE = '/crew$'\ntab = \"crew\"\n\n" +
				"[[tab_rule]]\nmatch.env.GC_TEMPLATE = '/crew$'\ntab = \"second\"\n",
			sess:     "acme--pool-1",
			env:      map[string]string{"GC_RIG": "acme", "GC_TEMPLATE": "acme/pool"},
			city:     "my-city",
			wantTab:  "[rig] acme",
			wantTown: false,
		},
		{
			name: "empty render skips to the next rule",
			rules: "[[tab_rule]]\nmatch.env.GC_REX_TAB = '.*'\ntab = \"{env.GC_REX_TAB}\"\n\n" +
				"[[tab_rule]]\nmatch.env.GC_TEMPLATE = '/crew$'\ntab = \"crew\"\n",
			sess:     "acme--crew",
			env:      map[string]string{"GC_TEMPLATE": "acme/crew"},
			city:     "my-city",
			wantTab:  "crew",
			wantTown: false,
		},
		{
			name:     "empty render falls to the catch-all when no later rule matches",
			rules:    "[[tab_rule]]\nmatch.env.GC_REX_TAB = '.*'\ntab = \"{env.GC_REX_TAB}\"\n",
			sess:     "mayor",
			env:      map[string]string{},
			city:     "my-city",
			wantTab:  "[city] my-city",
			wantTown: true,
		},
		{
			name: "non-empty render from the same rule wins",
			rules: "[[tab_rule]]\nmatch.env.GC_REX_TAB = '.*'\ntab = \"{env.GC_REX_TAB}\"\n\n" +
				"[[tab_rule]]\ntab = \"fallback\"\n",
			sess:     "mayor",
			env:      map[string]string{"GC_REX_TAB": "selected"},
			city:     "my-city",
			wantTab:  "selected",
			wantTown: false,
		},
		{
			name:     "unset env equals empty",
			rules:    "[[tab_rule]]\nmatch.env.GC_REX_TAB = '^$'\ntab = \"empty-key\"\n",
			sess:     "mayor",
			env:      map[string]string{},
			city:     "my-city",
			wantTab:  "empty-key",
			wantTown: false,
		},
		{
			name:     "explicit empty env equals unset",
			rules:    "[[tab_rule]]\nmatch.env.GC_REX_TAB = '^$'\ntab = \"empty-key\"\n",
			sess:     "mayor",
			env:      map[string]string{"GC_REX_TAB": ""},
			city:     "my-city",
			wantTab:  "empty-key",
			wantTown: false,
		},
		{
			name:     "non-empty env fails the empty condition and falls through",
			rules:    "[[tab_rule]]\nmatch.env.GC_REX_TAB = '^$'\ntab = \"empty-key\"\n",
			sess:     "mayor",
			env:      map[string]string{"GC_REX_TAB": "set"},
			city:     "my-city",
			wantTab:  "[city] my-city",
			wantTown: true,
		},
		{
			name:     "match.name matches the session name",
			rules:    "[[tab_rule]]\nmatch.name = '^mayor$'\ntab = \"mayor-tab\"\n",
			sess:     "mayor",
			env:      map[string]string{},
			city:     "my-city",
			wantTab:  "mayor-tab",
			wantTown: false,
		},
		{
			name:     "match.name rejects another session",
			rules:    "[[tab_rule]]\nmatch.name = '^mayor$'\ntab = \"mayor-tab\"\n",
			sess:     "worker",
			env:      map[string]string{},
			city:     "my-city",
			wantTab:  "[city] my-city",
			wantTown: true,
		},
		{
			name:     "match.city matches the city name",
			rules:    "[[tab_rule]]\nmatch.city = '^my-city$'\ntab = \"city-only\"\n",
			sess:     "mayor",
			env:      map[string]string{},
			city:     "my-city",
			wantTab:  "city-only",
			wantTown: false,
		},
		{
			name:     "match.city rejects another city",
			rules:    "[[tab_rule]]\nmatch.city = '^my-city$'\ntab = \"city-only\"\n",
			sess:     "mayor",
			env:      map[string]string{},
			city:     "other-city",
			wantTab:  "[city] other-city",
			wantTown: true,
		},
		{
			name:     "match.city uses the Gas City fallback",
			rules:    "[[tab_rule]]\nmatch.city = '^Gas City$'\ntab = \"fallback-tab\"\n",
			sess:     "mayor",
			env:      map[string]string{},
			city:     "",
			wantTab:  "fallback-tab",
			wantTown: false,
		},
		{
			name:     "regexes are unanchored",
			rules:    "[[tab_rule]]\nmatch.env.GC_TEMPLATE = 'crew'\ntab = \"crew\"\n",
			sess:     "acme--crew",
			env:      map[string]string{"GC_TEMPLATE": "acme--crew--worker"},
			city:     "my-city",
			wantTab:  "crew",
			wantTown: false,
		},
		{
			name:     "every condition present must hold",
			rules:    "[[tab_rule]]\nmatch.name = '^acme--crew$'\nmatch.city = '^my-city$'\nmatch.env.GC_TEMPLATE = '/crew$'\ntab = \"crew\"\n",
			sess:     "acme--crew",
			env:      map[string]string{"GC_TEMPLATE": "acme/crew"},
			city:     "my-city",
			wantTab:  "crew",
			wantTown: false,
		},
		{
			name:     "one failing condition skips the rule",
			rules:    "[[tab_rule]]\nmatch.name = '^acme--crew$'\nmatch.city = '^other-city$'\nmatch.env.GC_TEMPLATE = '/crew$'\ntab = \"crew\"\n",
			sess:     "acme--crew",
			env:      map[string]string{"GC_TEMPLATE": "acme/crew"},
			city:     "my-city",
			wantTab:  "[city] my-city",
			wantTown: true,
		},
		{
			name:     "template placeholders",
			rules:    "[[tab_rule]]\nmatch.env.GC_TEMPLATE = '/crew$'\ntab = \"{name}@{city}:{env.GC_TEMPLATE}:{env.GC_MISSING}\"\n",
			sess:     "acme--crew",
			env:      map[string]string{"GC_TEMPLATE": "acme/crew"},
			city:     "my-city",
			wantTab:  "acme--crew@my-city:acme/crew:",
			wantTown: false,
		},
		{
			name:     "template city placeholder uses the fallback",
			rules:    "[[tab_rule]]\ntab = \"{city}/{name}\"\n",
			sess:     "mayor",
			env:      map[string]string{},
			city:     "",
			wantTab:  "Gas City/mayor",
			wantTown: true,
		},
		{
			name:     "long render clamps to 128 runes",
			rules:    "[[tab_rule]]\nmatch.env.GC_REX_TAB = '.+'\ntab = \"{env.GC_REX_TAB}\"\n",
			sess:     "mayor",
			env:      map[string]string{"GC_REX_TAB": long},
			city:     "my-city",
			wantTab:  clampRexLabel(long),
			wantTown: false,
		},
		{
			name:     "render at the limit is unchanged",
			rules:    "[[tab_rule]]\nmatch.env.GC_REX_TAB = '.+'\ntab = \"{env.GC_REX_TAB}\"\n",
			sess:     "mayor",
			env:      map[string]string{"GC_REX_TAB": exact},
			city:     "my-city",
			wantTab:  exact,
			wantTown: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rules := mustLoadTabRules(t, writeTabRules(t, tt.rules))
			gotTab, gotTown, err := rules.evaluate(tt.env, tt.sess, tt.city)
			if err != nil {
				t.Fatalf("evaluate: %v", err)
			}
			if gotTab != tt.wantTab {
				t.Errorf("tab = %q, want %q", gotTab, tt.wantTab)
			}
			if gotTown != tt.wantTown {
				t.Errorf("town = %v, want %v", gotTown, tt.wantTown)
			}
			if n := utf8.RuneCountInString(gotTab); n > maxRexLabel {
				t.Errorf("tab has %d runes, want <= %d", n, maxRexLabel)
			}
		})
	}
}

func TestTabRulesLoadErrors(t *testing.T) {
	tests := []struct {
		name    string
		rules   string
		wantSub string
	}{
		{
			name:  "bad TOML",
			rules: "[[tab_rule]\ntab = \"x\"\n",
		},
		{
			name:    "bad env regexp",
			rules:   "[[tab_rule]]\nmatch.env.GC_RIG = '('\ntab = \"x\"\n",
			wantSub: "regexp",
		},
		{
			name:    "bad name regexp",
			rules:   "[[tab_rule]]\nmatch.name = '['\ntab = \"x\"\n",
			wantSub: "regexp",
		},
		{
			name:    "bad city regexp",
			rules:   "[[tab_rule]]\nmatch.city = '*'\ntab = \"x\"\n",
			wantSub: "regexp",
		},
		{
			name:    "match env key not GC_",
			rules:   "[[tab_rule]]\nmatch.env.SECRET = 'x'\ntab = \"x\"\n",
			wantSub: "GC_",
		},
		{
			name:    "match env key is instance token",
			rules:   "[[tab_rule]]\nmatch.env.GC_INSTANCE_TOKEN = '.+'\ntab = \"x\"\n",
			wantSub: "GC_INSTANCE_TOKEN",
		},
		{
			name:    "placeholder env key not GC_",
			rules:   "[[tab_rule]]\ntab = \"{env.SECRET}\"\n",
			wantSub: "GC_",
		},
		{
			name:    "placeholder env key is instance token",
			rules:   "[[tab_rule]]\ntab = \"{env.GC_INSTANCE_TOKEN}\"\n",
			wantSub: "GC_INSTANCE_TOKEN",
		},
		{
			name:    "unknown placeholder",
			rules:   "[[tab_rule]]\ntab = \"{bogus}\"\n",
			wantSub: "bogus",
		},
		{
			name:    "unclosed placeholder",
			rules:   "[[tab_rule]]\ntab = \"[rig] {name\"\n",
			wantSub: "unclosed",
		},
		{
			name: "rule after catch-all",
			rules: "[[tab_rule]]\ntab = \"catch-all\"\n\n" +
				"[[tab_rule]]\nmatch.name = '^mayor$'\ntab = \"after\"\n",
			wantSub: "catch-all",
		},
		{
			name:    "unknown top-level key",
			rules:   "root = \"x\"\n[[tab_rule]]\ntab = \"x\"\n",
			wantSub: "root",
		},
		{
			name:    "unknown rule key",
			rules:   "[[tab_rule]]\nbogus = \"x\"\ntab = \"x\"\n",
			wantSub: "bogus",
		},
		{
			name:    "unknown match key",
			rules:   "[[tab_rule]]\nmatch.bogus = \"x\"\ntab = \"x\"\n",
			wantSub: "bogus",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := loadTabRules(writeTabRules(t, tt.rules))
			if err == nil {
				t.Fatal("loadTabRules succeeded, want error")
			}
			if tt.wantSub != "" && !strings.Contains(err.Error(), tt.wantSub) {
				t.Errorf("error %q does not contain %q", err, tt.wantSub)
			}
		})
	}
}

func TestTabRulesUnreadableFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "rex.toml"), 0o755); err != nil {
		t.Fatalf("mkdir rex.toml: %v", err)
	}
	if _, err := loadTabRules(dir); err == nil {
		t.Fatal("loadTabRules on a directory succeeded, want error")
	}
}

func TestTabRulesCityRoot(t *testing.T) {
	tests := []struct {
		name       string
		processEnv map[string]string
		startEnv   map[string]string
		want       string
	}{
		{
			name:       "process env city path wins",
			processEnv: map[string]string{"GC_EXEC_CITY_PATH": "/exec/city"},
			startEnv:   map[string]string{"GC_CITY_PATH": "/start/city"},
			want:       "/exec/city",
		},
		{
			name:       "start env city path falls back",
			processEnv: map[string]string{},
			startEnv:   map[string]string{"GC_CITY_PATH": "/start/city"},
			want:       "/start/city",
		},
		{
			name:       "neither env names a city",
			processEnv: map[string]string{},
			startEnv:   map[string]string{},
			want:       "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tabRulesCityRoot(tt.processEnv, tt.startEnv); got != tt.want {
				t.Errorf("tabRulesCityRoot() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestStartTabRules covers the start-facing loader: missing files are silent,
// a bad file falls back to the defaults with an error, and every call reads
// rex.toml fresh.
func TestStartTabRules(t *testing.T) {
	t.Run("missing file is silent", func(t *testing.T) {
		rules, err := startTabRules(map[string]string{"GC_EXEC_CITY_PATH": t.TempDir()}, nil)
		if err != nil {
			t.Fatalf("startTabRules: %v", err)
		}
		tab, town, err := rules.evaluate(map[string]string{}, "mayor", "my-city")
		if err != nil || tab != "[city] my-city" || !town {
			t.Fatalf("evaluate = %q/%v/%v, want default town tab", tab, town, err)
		}
	})

	t.Run("bad file falls back to defaults with error", func(t *testing.T) {
		dir := writeTabRules(t, "[[tab_rule]\ntab = \"x\"\n")
		rules, err := startTabRules(map[string]string{"GC_EXEC_CITY_PATH": dir}, nil)
		if err == nil {
			t.Fatal("startTabRules succeeded on a bad file, want error")
		}
		if rules == nil {
			t.Fatal("startTabRules returned nil rules on a load error")
		}
		for _, tt := range []struct {
			env      map[string]string
			wantTab  string
			wantTown bool
		}{
			{map[string]string{}, "[city] my-city", true},
			{map[string]string{"GC_RIG": "rex-gascity"}, "[rig] rex-gascity", false},
		} {
			tab, town, evalErr := rules.evaluate(tt.env, "mayor", "my-city")
			if evalErr != nil {
				t.Fatalf("evaluate: %v", evalErr)
			}
			if tab != tt.wantTab || town != tt.wantTown {
				t.Errorf("evaluate(%v) = %q/%v, want %q/%v", tt.env, tab, town, tt.wantTab, tt.wantTown)
			}
		}
	})

	t.Run("start env city path is used", func(t *testing.T) {
		dir := writeTabRules(t, "[[tab_rule]]\ntab = \"[city] Start City\"\n")
		rules, err := startTabRules(map[string]string{}, map[string]string{"GC_CITY_PATH": dir})
		if err != nil {
			t.Fatalf("startTabRules: %v", err)
		}
		tab, _, err := rules.evaluate(map[string]string{}, "mayor", "my-city")
		if err != nil || tab != "[city] Start City" {
			t.Fatalf("evaluate = %q/%v, want city rule tab", tab, err)
		}
	})

	t.Run("each start reads rex.toml fresh", func(t *testing.T) {
		dir := writeTabRules(t, "[[tab_rule]]\ntab = \"first\"\n")
		processEnv := map[string]string{"GC_EXEC_CITY_PATH": dir}
		first, err := startTabRules(processEnv, nil)
		if err != nil {
			t.Fatalf("first startTabRules: %v", err)
		}
		if tab, _, _ := first.evaluate(nil, "mayor", "my-city"); tab != "first" {
			t.Fatalf("first tab = %q, want first", tab)
		}
		if err := os.WriteFile(filepath.Join(dir, "rex.toml"), []byte("[[tab_rule]]\ntab = \"second\"\n"), 0o644); err != nil {
			t.Fatalf("rewrite rex.toml: %v", err)
		}
		second, err := startTabRules(processEnv, nil)
		if err != nil {
			t.Fatalf("second startTabRules: %v", err)
		}
		if tab, _, _ := second.evaluate(nil, "mayor", "my-city"); tab != "second" {
			t.Fatalf("second tab = %q, want second", tab)
		}
	})
}

// TestTabRulesCanProduce pins the migration exemption predicate: a label is
// producible when any city rule's or embedded default's tab template matches
// it, ignoring match conditions and escaping literal regex metacharacters.
func TestTabRulesCanProduce(t *testing.T) {
	tests := []struct {
		name  string
		toml  string
		label string
		city  string
		sess  string
		want  bool
	}{
		{
			name:  "literal name and escaped metacharacters",
			toml:  "[[tab_rule]]\ntab = \"[crew] {name} (main)\"\n",
			label: "[crew] acme--worker (main)",
			city:  "acme",
			sess:  "acme--worker",
			want:  true,
		},
		{
			name:  "regex metacharacters in literal do not match themselves unescaped",
			toml:  "[[tab_rule]]\ntab = \"[crew] {name} (main)\"\n",
			label: "[crew] acme--worker main",
			city:  "acme",
			sess:  "acme--worker",
			want:  false,
		},
		{
			name:  "env placeholder is a wildcard",
			toml:  "[[tab_rule]]\ntab = \"tab-{env.GC_TAB}\"\n",
			label: "tab-anything",
			city:  "acme",
			sess:  "acme--worker",
			want:  true,
		},
		{
			name:  "env placeholder matches an empty value",
			toml:  "[[tab_rule]]\ntab = \"tab-{env.GC_TAB}\"\n",
			label: "tab-",
			city:  "acme",
			sess:  "acme--worker",
			want:  true,
		},
		{
			name:  "env placeholder does not cross a newline",
			toml:  "[[tab_rule]]\ntab = \"tab-{env.GC_TAB}\"\n",
			label: "tab-one\ntwo",
			city:  "acme",
			sess:  "acme--worker",
			want:  false,
		},
		{
			name:  "city placeholder uses the resolved city",
			toml:  "[[tab_rule]]\ntab = \"in {city}\"\n",
			label: "in acme",
			city:  "acme",
			sess:  "acme--worker",
			want:  true,
		},
		{
			name:  "city placeholder shares the fallback",
			toml:  "[[tab_rule]]\ntab = \"in {city}\"\n",
			label: "in Gas City",
			city:  "",
			sess:  "mayor",
			want:  true,
		},
		{
			name:  "city placeholder rejects another city",
			toml:  "[[tab_rule]]\ntab = \"in {city}\"\n",
			label: "in other",
			city:  "acme",
			sess:  "acme--worker",
			want:  false,
		},
		{
			name:  "match conditions are ignored",
			toml:  "[[tab_rule]]\nmatch.env.GC_TEMPLATE = 'never'\ntab = \"crew\"\n",
			label: "crew",
			city:  "acme",
			sess:  "acme--worker",
			want:  true,
		},
		{
			name:  "embedded rig default",
			toml:  "",
			label: "[rig] acme",
			city:  "acme",
			sess:  "acme--worker",
			want:  true,
		},
		{
			name:  "embedded town default",
			toml:  "",
			label: "[city] acme",
			city:  "acme",
			sess:  "mayor",
			want:  true,
		},
		{
			name:  "embedded town default rejects another city",
			toml:  "",
			label: "[city] other",
			city:  "acme",
			sess:  "mayor",
			want:  false,
		},
		{
			name:  "empty label is never produced",
			toml:  "[[tab_rule]]\ntab = \"{env.GC_TAB}\"\n",
			label: "",
			city:  "acme",
			sess:  "acme--worker",
			want:  false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rules := mustLoadTabRules(t, writeTabRules(t, tc.toml))
			if got := rules.canProduce(tc.label, tc.city, tc.sess); got != tc.want {
				t.Errorf("canProduce(%q, %q, %q) = %v, want %v", tc.label, tc.city, tc.sess, got, tc.want)
			}
		})
	}
}
