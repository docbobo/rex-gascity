package provider

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// writeCityTabRules writes content as <city root>/rex.toml and returns the
// city root.
func writeCityTabRules(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, tabRulesFileName), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func mustLoadTabRules(t *testing.T, cityRoot string) tabRules {
	t.Helper()
	rules, err := loadTabRules(cityRoot)
	if err != nil {
		t.Fatalf("loadTabRules(%q): %v", cityRoot, err)
	}
	return rules
}

// TestTabRulesDefaults pins the embedded defaults: with no city file they
// reproduce the TestLaunchIdentity labels, except the ADR-0053 empty-GC_RIG
// case, which takes the town tab for new starts.
func TestTabRulesDefaults(t *testing.T) {
	rules := mustLoadTabRules(t, t.TempDir())
	tests := []struct {
		name     string
		sess     SessionName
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
			name:     "rig name without GC_RIG takes the town tab",
			sess:     "Indigo--dog-1",
			env:      map[string]string{},
			city:     "my-city",
			wantTab:  "[city] my-city",
			wantTown: true,
		},
		{
			name:     "short pool name",
			sess:     "gc__short-mc-wisp-cccc",
			env:      map[string]string{"GC_RIG": "rex-gascity", "GC_TEMPLATE": "rex-gascity/gc.short", "GC_AGENT": "mc-wisp-cccc", "GC_SESSION_NAME": "gc__short-mc-wisp-cccc", "GC_SESSION_ID": "mc-ccc"},
			city:     "my-city",
			wantTab:  "[rig] rex-gascity",
			wantTown: false,
		},
		{
			name:     "pre-GC_TEMPLATE alias",
			sess:     "rig--agent",
			env:      map[string]string{"GC_RIG": "rig", "GC_ALIAS": "agent-2", "GC_SESSION_NAME": "rig--agent"},
			city:     "my-city",
			wantTab:  "[rig] rig",
			wantTown: false,
		},
		{
			name:     "city fallback",
			sess:     "mayor",
			env:      map[string]string{},
			city:     "",
			wantTab:  "[city] Gas City",
			wantTown: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotTab, gotTown, err := rules.evaluate(tt.env, string(tt.sess), tt.city)
			if err != nil {
				t.Fatalf("evaluate() error: %v", err)
			}
			if gotTab != tt.wantTab {
				t.Errorf("evaluate() tab = %q, want %q", gotTab, tt.wantTab)
			}
			if gotTown != tt.wantTown {
				t.Errorf("evaluate() town = %v, want %v", gotTown, tt.wantTown)
			}
		})
	}
}

func TestTabRulesCityFile(t *testing.T) {
	tests := []struct {
		name     string
		file     string
		env      map[string]string
		sess     string
		city     string
		wantTab  string
		wantTown bool
	}{
		{
			name:     "city rule selects a tab",
			file:     "[[tab_rule]]\nmatch.env.GC_TEMPLATE = '/crew$'\ntab = 'crew'\n",
			env:      map[string]string{"GC_TEMPLATE": "/a/crew", "GC_RIG": "rex-gascity"},
			sess:     "rex-gascity--crew-1",
			city:     "my-city",
			wantTab:  "crew",
			wantTown: false,
		},
		{
			name:     "unmatched rule falls through to defaults",
			file:     "[[tab_rule]]\nmatch.env.GC_TEMPLATE = '/crew$'\ntab = 'crew'\n",
			env:      map[string]string{"GC_TEMPLATE": "/a/pool", "GC_RIG": "rex-gascity"},
			sess:     "rex-gascity--pool-1",
			city:     "my-city",
			wantTab:  "[rig] rex-gascity",
			wantTown: false,
		},
		{
			name:     "city catch-all renames and is the town tab",
			file:     "[[tab_rule]]\ntab = '[city] HQ'\n",
			env:      map[string]string{},
			sess:     "mayor",
			city:     "my-city",
			wantTab:  "[city] HQ",
			wantTown: true,
		},
		{
			name:     "empty match table is a catch-all",
			file:     "[[tab_rule]]\nmatch = {}\ntab = '[city] HQ'\n",
			env:      map[string]string{},
			sess:     "mayor",
			city:     "my-city",
			wantTab:  "[city] HQ",
			wantTown: true,
		},
		{
			name:     "first match wins",
			file:     "[[tab_rule]]\nmatch.name = '^mayor$'\ntab = 'one'\n[[tab_rule]]\nmatch.name = '.*'\ntab = 'two'\n",
			env:      map[string]string{},
			sess:     "mayor",
			city:     "my-city",
			wantTab:  "one",
			wantTown: false,
		},
		{
			name:     "empty render skips to the next rule",
			file:     "[[tab_rule]]\nmatch.name = '^mayor$'\ntab = '{env.GC_REX_TAB}'\n[[tab_rule]]\ntab = 'two'\n",
			env:      map[string]string{},
			sess:     "mayor",
			city:     "my-city",
			wantTab:  "two",
			wantTown: true,
		},
		{
			name:     "empty render skips to the defaults",
			file:     "[[tab_rule]]\nmatch.name = '^mayor$'\ntab = '{env.GC_REX_TAB}'\n",
			env:      map[string]string{},
			sess:     "mayor",
			city:     "my-city",
			wantTab:  "[city] my-city",
			wantTown: true,
		},
		{
			name:     "match.name holds only for its session",
			file:     "[[tab_rule]]\nmatch.name = '^mayor$'\ntab = 'mayor-tab'\n",
			env:      map[string]string{},
			sess:     "dev-1",
			city:     "my-city",
			wantTab:  "[city] my-city",
			wantTown: true,
		},
		{
			name:     "match.name matches its session",
			file:     "[[tab_rule]]\nmatch.name = '^mayor$'\ntab = 'mayor-tab'\n",
			env:      map[string]string{},
			sess:     "mayor",
			city:     "my-city",
			wantTab:  "mayor-tab",
			wantTown: false,
		},
		{
			name:     "match.city uses the Gas City fallback",
			file:     "[[tab_rule]]\nmatch.city = '^Gas City$'\ntab = 'got-{city}'\n",
			env:      map[string]string{},
			sess:     "mayor",
			city:     "",
			wantTab:  "got-Gas City",
			wantTown: false,
		},
		{
			name:     "match.city matches the resolved city",
			file:     "[[tab_rule]]\nmatch.city = '^my-city$'\ntab = 'named-city'\n",
			env:      map[string]string{},
			sess:     "mayor",
			city:     "my-city",
			wantTab:  "named-city",
			wantTown: false,
		},
		{
			name:     "template placeholders",
			file:     "[[tab_rule]]\ntab = '{name}/{city}/{env.GC_REX_TAB}'\n",
			env:      map[string]string{"GC_REX_TAB": "crew"},
			sess:     "mayor",
			city:     "my-city",
			wantTab:  "mayor/my-city/crew",
			wantTown: true,
		},
		{
			name:     "unset env placeholder renders empty",
			file:     "[[tab_rule]]\ntab = 'x{env.GC_UNSET}'\n",
			env:      map[string]string{},
			sess:     "mayor",
			city:     "my-city",
			wantTab:  "x",
			wantTown: true,
		},
		{
			name:     "unset env equals empty",
			file:     "[[tab_rule]]\nmatch.env.GC_FOO = '^$'\ntab = 'foo-empty'\n",
			env:      nil,
			sess:     "mayor",
			city:     "my-city",
			wantTab:  "foo-empty",
			wantTown: false,
		},
		{
			name:     "empty env value matches empty regexp",
			file:     "[[tab_rule]]\nmatch.env.GC_FOO = '^$'\ntab = 'foo-empty'\n",
			env:      map[string]string{"GC_FOO": ""},
			sess:     "mayor",
			city:     "my-city",
			wantTab:  "foo-empty",
			wantTown: false,
		},
		{
			name:     "non-empty env value does not match empty regexp",
			file:     "[[tab_rule]]\nmatch.env.GC_FOO = '^$'\ntab = 'foo-empty'\n",
			env:      map[string]string{"GC_FOO": "set"},
			sess:     "mayor",
			city:     "my-city",
			wantTab:  "[city] my-city",
			wantTown: true,
		},
		{
			name:     "all conditions must hold",
			file:     "[[tab_rule]]\nmatch.name = '^mayor$'\nmatch.env.GC_REX_TAB = '^crew$'\nmatch.city = '^my-city$'\ntab = 'crew'\n",
			env:      map[string]string{"GC_REX_TAB": "crew"},
			sess:     "mayor",
			city:     "my-city",
			wantTab:  "crew",
			wantTown: false,
		},
		{
			name:     "one failing condition skips the rule",
			file:     "[[tab_rule]]\nmatch.name = '^mayor$'\nmatch.env.GC_REX_TAB = '^crew$'\ntab = 'crew'\n",
			env:      map[string]string{"GC_REX_TAB": "pool"},
			sess:     "mayor",
			city:     "my-city",
			wantTab:  "[city] my-city",
			wantTown: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rules := mustLoadTabRules(t, writeCityTabRules(t, tt.file))
			gotTab, gotTown, err := rules.evaluate(tt.env, tt.sess, tt.city)
			if err != nil {
				t.Fatalf("evaluate() error: %v", err)
			}
			if gotTab != tt.wantTab {
				t.Errorf("evaluate() tab = %q, want %q", gotTab, tt.wantTab)
			}
			if gotTown != tt.wantTown {
				t.Errorf("evaluate() town = %v, want %v", gotTown, tt.wantTown)
			}
		})
	}
}

func TestTabRulesClampsLongRender(t *testing.T) {
	const content = "[[tab_rule]]\ntab = '{env.GC_LONG}'\n"
	rules := mustLoadTabRules(t, writeCityTabRules(t, content))

	for _, tc := range []struct {
		name string
		long string
	}{
		{"ascii", strings.Repeat("a", 200)},
		{"multibyte", strings.Repeat("é", 200)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _, err := rules.evaluate(map[string]string{"GC_LONG": tc.long}, "mayor", "my-city")
			if err != nil {
				t.Fatalf("evaluate() error: %v", err)
			}
			if want := clampRexLabel(tc.long); got != want {
				t.Errorf("evaluate() tab = %q, want %q", got, want)
			}
			if n := utf8.RuneCountInString(got); n != maxRexLabel {
				t.Errorf("clamped label has %d runes, want %d", n, maxRexLabel)
			}
			if !strings.HasSuffix(got, "…") {
				t.Errorf("clamped label %q does not end with the ellipsis", got)
			}
		})
	}
}

func TestTabRulesLoadErrors(t *testing.T) {
	tests := []struct {
		name    string
		file    string
		wantErr string
	}{
		{"bad toml", "[[tab_rule]\ntab = 'x'\n", "parse"},
		{"unknown top-level key", "bogus = 1\n", "unknown key"},
		{"unknown rule key", "[[tab_rule]]\ntab = 'x'\nbogus = 1\n", "unknown key"},
		{"unknown match key", "[[tab_rule]]\nmatch.bogus = 'x'\ntab = 'x'\n", "unknown key"},
		{"wrong tab_rule type", "tab_rule = 'x'\n", "parse"},
		{"missing tab", "[[tab_rule]]\nmatch.name = 'x'\n", "missing tab"},
		{"bad name regexp", "[[tab_rule]]\nmatch.name = '[('\ntab = 'x'\n", "match.name"},
		{"bad city regexp", "[[tab_rule]]\nmatch.city = '[('\ntab = 'x'\n", "match.city"},
		{"bad env regexp", "[[tab_rule]]\nmatch.env.GC_X = '[('\ntab = 'x'\n", "match.env.GC_X"},
		{"disallowed env match key", "[[tab_rule]]\nmatch.env.HOME = '.+'\ntab = 'x'\n", "GC_"},
		{"instance token match key", "[[tab_rule]]\nmatch.env.GC_INSTANCE_TOKEN = '.+'\ntab = 'x'\n", "GC_INSTANCE_TOKEN"},
		{"disallowed placeholder key", "[[tab_rule]]\ntab = '{env.HOME}'\n", "GC_"},
		{"instance token placeholder", "[[tab_rule]]\ntab = '{env.GC_INSTANCE_TOKEN}'\n", "GC_INSTANCE_TOKEN"},
		{"unknown placeholder", "[[tab_rule]]\ntab = '{rig}'\n", "unknown placeholder"},
		{"empty placeholder", "[[tab_rule]]\ntab = '{}'\n", "unknown placeholder"},
		{"malformed env placeholder", "[[tab_rule]]\ntab = '{env.}'\n", "GC_"},
		{"nested placeholder", "[[tab_rule]]\ntab = '{env.{name}}'\n", "malformed placeholder"},
		{"unclosed placeholder", "[[tab_rule]]\ntab = '{name'\n", "unclosed placeholder"},
		{"rule after catch-all", "[[tab_rule]]\ntab = 'town'\n[[tab_rule]]\nmatch.name = 'x'\ntab = 'late'\n", "after catch-all"},
		{"rule after empty-match catch-all", "[[tab_rule]]\nmatch = {}\ntab = 'town'\n[[tab_rule]]\nmatch.name = 'x'\ntab = 'late'\n", "after catch-all"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := loadTabRules(writeCityTabRules(t, tt.file))
			if err == nil {
				t.Fatalf("loadTabRules() succeeded, want error containing %q", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("loadTabRules() error = %q, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestTabRulesLoadMissingAndReadError(t *testing.T) {
	rules, err := loadTabRules(t.TempDir())
	if err != nil {
		t.Fatalf("loadTabRules(missing) error: %v", err)
	}
	if got, _, _ := rules.evaluate(map[string]string{"GC_RIG": "rex"}, "rex--a", "my-city"); got != "[rig] rex" {
		t.Errorf("missing file tab = %q, want %q", got, "[rig] rex")
	}

	// A directory named rex.toml is a read error, not a missing file.
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, tabRulesFileName), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := loadTabRules(dir); err == nil {
		t.Fatal("loadTabRules(directory rex.toml) succeeded, want read error")
	}

	// No city root means no city rules; only the embedded defaults apply.
	rules, err = loadTabRules("")
	if err != nil {
		t.Fatalf("loadTabRules of empty root: %v", err)
	}
	if got, _, _ := rules.evaluate(nil, "mayor", "my-city"); got != "[city] my-city" {
		t.Errorf("no city root tab = %q, want %q", got, "[city] my-city")
	}
}

func TestTabRulesCityRoot(t *testing.T) {
	tests := []struct {
		name       string
		processEnv map[string]string
		startEnv   map[string]string
		want       string
	}{
		{"process env wins", map[string]string{"GC_EXEC_CITY_PATH": "/proc"}, map[string]string{"GC_CITY_PATH": "/start"}, "/proc"},
		{"start env fallback", nil, map[string]string{"GC_CITY_PATH": "/start"}, "/start"},
		{"neither set", nil, nil, ""},
		{"empty process env falls through", map[string]string{"GC_EXEC_CITY_PATH": ""}, map[string]string{"GC_CITY_PATH": "/start"}, "/start"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tabRulesCityRoot(tt.processEnv, tt.startEnv); got != tt.want {
				t.Errorf("tabRulesCityRoot() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestStartTabRules(t *testing.T) {
	processCity := writeCityTabRules(t, "[[tab_rule]]\ntab = 'from-process'\n")
	startCity := writeCityTabRules(t, "[[tab_rule]]\ntab = 'from-start'\n")

	t.Run("process city wins", func(t *testing.T) {
		rules, err := startTabRules(map[string]string{"GC_EXEC_CITY_PATH": processCity}, map[string]string{"GC_CITY_PATH": startCity})
		if err != nil {
			t.Fatalf("startTabRules() error: %v", err)
		}
		if got, _, _ := rules.evaluate(nil, "mayor", "my-city"); got != "from-process" {
			t.Errorf("tab = %q, want %q", got, "from-process")
		}
	})

	t.Run("start env fallback", func(t *testing.T) {
		rules, err := startTabRules(nil, map[string]string{"GC_CITY_PATH": startCity})
		if err != nil {
			t.Fatalf("startTabRules() error: %v", err)
		}
		if got, _, _ := rules.evaluate(nil, "mayor", "my-city"); got != "from-start" {
			t.Errorf("tab = %q, want %q", got, "from-start")
		}
	})

	t.Run("missing file is not an error", func(t *testing.T) {
		rules, err := startTabRules(map[string]string{"GC_EXEC_CITY_PATH": t.TempDir()}, nil)
		if err != nil {
			t.Fatalf("startTabRules() error: %v", err)
		}
		if got, _, _ := rules.evaluate(nil, "mayor", "my-city"); got != "[city] my-city" {
			t.Errorf("tab = %q, want %q", got, "[city] my-city")
		}
	})
	t.Run("reads the file fresh on every start", func(t *testing.T) {
		dir := writeCityTabRules(t, "[[tab_rule]]\ntab = 'one'\n")
		rules, err := startTabRules(map[string]string{"GC_EXEC_CITY_PATH": dir}, nil)
		if err != nil {
			t.Fatalf("startTabRules() error: %v", err)
		}
		if got, _, _ := rules.evaluate(nil, "mayor", "my-city"); got != "one" {
			t.Errorf("tab = %q, want %q", got, "one")
		}
		if err := os.WriteFile(filepath.Join(dir, tabRulesFileName), []byte("[[tab_rule]]\ntab = 'two'\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		rules, err = startTabRules(map[string]string{"GC_EXEC_CITY_PATH": dir}, nil)
		if err != nil {
			t.Fatalf("startTabRules() after edit error: %v", err)
		}
		if got, _, _ := rules.evaluate(nil, "mayor", "my-city"); got != "two" {
			t.Errorf("tab after edit = %q, want %q", got, "two")
		}
	})

	t.Run("bad file falls back to defaults with error", func(t *testing.T) {
		bad := writeCityTabRules(t, "bogus = 1\n")
		rules, err := startTabRules(map[string]string{"GC_EXEC_CITY_PATH": bad}, nil)
		if err == nil {
			t.Fatal("startTabRules(bad) error = nil, want load error")
		}
		gotTab, gotTown, evalErr := rules.evaluate(map[string]string{"GC_RIG": "rex"}, "rex--a", "my-city")
		if evalErr != nil {
			t.Fatalf("evaluate() error: %v", evalErr)
		}
		if gotTab != "[rig] rex" || gotTown {
			t.Errorf("fallback = %q town=%v, want %q town=false", gotTab, gotTown, "[rig] rex")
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
			name:  "env placeholder crosses a newline",
			toml:  "[[tab_rule]]\ntab = \"tab-{env.GC_TAB}\"\n",
			label: "tab-one\ntwo",
			city:  "acme",
			sess:  "acme--worker",
			want:  true,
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
			name:  "clamped literal label is produced",
			toml:  "[[tab_rule]]\ntab = \"" + strings.Repeat("x", 200) + "\"\n",
			label: strings.Repeat("x", 127) + "\u2026",
			city:  "acme",
			sess:  "acme--worker",
			want:  true,
		},
		{
			name:  "clamped literal rejects a label with another tail",
			toml:  "[[tab_rule]]\ntab = \"" + strings.Repeat("x", 200) + "\"\n",
			label: strings.Repeat("x", 127) + "!",
			city:  "acme",
			sess:  "acme--worker",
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
			rules := mustLoadTabRules(t, writeCityTabRules(t, tc.toml))
			if got := rules.canProduce(tc.label, tc.city, tc.sess); got != tc.want {
				t.Errorf("canProduce(%q, %q, %q) = %v, want %v", tc.label, tc.city, tc.sess, got, tc.want)
			}
		})
	}
}
