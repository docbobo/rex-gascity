package provider

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// ADR-0053: a city declares ordered [[tab_rule]] tables in rex.toml beside
// city.toml. This file is the one owner of parsing, validation, template
// rendering and evaluation so start, migration and the doctor subcommand share
// one loader and report one error text.

const (
	// tabRulesFileName is the city-scoped rules file under the city root.
	tabRulesFileName = "rex.toml"
	// tabRulesEnvPrefix is the only start-env key space a rule can read.
	tabRulesEnvPrefix = "GC_"
	// tabRulesForbiddenEnv is never readable by a rule: it carries the claim's
	// instance token, and a tab label is shown in the sidebar.
	tabRulesForbiddenEnv = "GC_INSTANCE_TOKEN"
)

// tabRules is a compiled, ordered city rule set. Evaluation always continues
// into the embedded defaults after the city rules, so a zero tabRules is the
// defaults-only set used when the file is absent or fails to load.
type tabRules struct {
	city []tabRule
}

// tabRule is one compiled [[tab_rule]]. A nil condition is absent; a rule with
// no conditions is the catch-all (the town tab).
type tabRule struct {
	env      map[string]*regexp.Regexp
	name     *regexp.Regexp
	city     *regexp.Regexp
	template tabTemplate
}

func (r tabRule) isCatchAll() bool {
	return len(r.env) == 0 && r.name == nil && r.city == nil
}

// canProduce reports whether any city rule or embedded default can render
// label from its tab template. Match conditions are ignored deliberately and
// conservatively: if any start could have rendered the label under a
// configured rule, the tagged-labels migration must not rename it (REQ-009,
// ADR-0053). An empty label is never produced because a rule whose render is
// empty does not match.
func (r *tabRules) canProduce(label, city, sessionName string) bool {
	if r == nil || label == "" {
		return false
	}
	if city == "" {
		city = townTabFallback
	}
	for _, rule := range r.city {
		if rule.template.labelMatches(label, sessionName, city) {
			return true
		}
	}
	for _, rule := range embeddedTabRuleList {
		if rule.template.labelMatches(label, sessionName, city) {
			return true
		}
	}
	return false
}

// labelMatches reports whether the template can render label for this name
// and city. A template with no {env.<KEY>} placeholder renders one fixed
// label, which start clamps to Rex's label limit, so compare the clamped
// render: a literal longer than the limit is recognised as its first 127
// runes plus the truncation mark. A template with env placeholders matches
// through the wildcard pattern.
func (tpl tabTemplate) labelMatches(label, sessionName, city string) bool {
	for _, part := range tpl.parts {
		if part.kind == tabPartEnv {
			return tpl.labelPattern(sessionName, city).MatchString(label)
		}
	}
	rendered := clampRexLabel(tpl.render(sessionName, city, nil))
	return rendered != "" && rendered == label
}

// labelPattern converts a tab template into the pattern of labels a rule can
// render: literal text, {name} and {city} match their exact text, and each
// allowed {env.<KEY>} is a wildcard that may hold any value, including a
// newline (render copies the env value verbatim). Regex metacharacters in the
// literals are escaped.
func (tpl tabTemplate) labelPattern(sessionName, city string) *regexp.Regexp {
	var sb strings.Builder
	sb.WriteString("^")
	for _, part := range tpl.parts {
		switch part.kind {
		case tabPartLiteral:
			sb.WriteString(regexp.QuoteMeta(part.literal))
		case tabPartName:
			sb.WriteString(regexp.QuoteMeta(sessionName))
		case tabPartCity:
			sb.WriteString(regexp.QuoteMeta(city))
		case tabPartEnv:
			sb.WriteString("(?s:.*)")
		}
	}
	sb.WriteString("$")
	return regexp.MustCompile(sb.String())
}

func (r tabRule) matches(startEnv map[string]string, sessionName, city string) bool {
	for key, re := range r.env {
		if !re.MatchString(startEnv[key]) {
			return false
		}
	}
	if r.name != nil && !r.name.MatchString(sessionName) {
		return false
	}
	if r.city != nil && !r.city.MatchString(city) {
		return false
	}
	return true
}

// embeddedTabRuleList is the two ADR-0053 defaults, defined in Go so they are
// always present and cannot be edited away in the city file. They are compiled
// through the same template and regexp paths as city rules.
var embeddedTabRuleList = []tabRule{
	{
		env:      map[string]*regexp.Regexp{"GC_RIG": regexp.MustCompile(".+")},
		template: mustTabTemplate("[rig] {env.GC_RIG}"),
	},
	{
		template: mustTabTemplate("[city] {city}"),
	},
}

// embeddedTabRules returns the defaults-only rule set.
func embeddedTabRules() tabRules { return tabRules{} }

func mustTabTemplate(s string) tabTemplate {
	tpl, err := parseTabTemplate(s)
	if err != nil {
		panic("embedded tab template: " + err.Error())
	}
	return tpl
}

type tabPlaceholderKind int

const (
	tabPartLiteral tabPlaceholderKind = iota
	tabPartName
	tabPartCity
	tabPartEnv
)

type tabTemplatePart struct {
	kind    tabPlaceholderKind
	literal string
	envKey  string
}

// tabTemplate is a parsed tab value: literal text plus {name}, {city} and
// {env.<KEY>} placeholders.
type tabTemplate struct {
	parts []tabTemplatePart
}

func (t tabTemplate) render(name, city string, env map[string]string) string {
	var b strings.Builder
	for _, p := range t.parts {
		switch p.kind {
		case tabPartName:
			b.WriteString(name)
		case tabPartCity:
			b.WriteString(city)
		case tabPartEnv:
			b.WriteString(env[p.envKey])
		default:
			b.WriteString(p.literal)
		}
	}
	return b.String()
}

// parseTabTemplate validates a template at load time: unknown, malformed or
// unclosed placeholders and disallowed env keys are errors.
func parseTabTemplate(s string) (tabTemplate, error) {
	var out tabTemplate
	var literal strings.Builder
	flush := func() {
		if literal.Len() > 0 {
			out.parts = append(out.parts, tabTemplatePart{kind: tabPartLiteral, literal: literal.String()})
			literal.Reset()
		}
	}
	for i := 0; i < len(s); {
		if s[i] != '{' {
			literal.WriteByte(s[i])
			i++
			continue
		}
		end := strings.IndexByte(s[i+1:], '}')
		if end < 0 {
			return tabTemplate{}, fmt.Errorf("unclosed placeholder %q", s[i:])
		}
		end += i + 1
		body := s[i+1 : end]
		if strings.ContainsRune(body, '{') {
			return tabTemplate{}, fmt.Errorf("malformed placeholder %q", s[i:end+1])
		}
		flush()
		switch {
		case body == "name":
			out.parts = append(out.parts, tabTemplatePart{kind: tabPartName})
		case body == "city":
			out.parts = append(out.parts, tabTemplatePart{kind: tabPartCity})
		case strings.HasPrefix(body, "env."):
			key := strings.TrimPrefix(body, "env.")
			if err := validateTabEnvKey(key); err != nil {
				return tabTemplate{}, fmt.Errorf("placeholder {%s}: %w", body, err)
			}
			out.parts = append(out.parts, tabTemplatePart{kind: tabPartEnv, envKey: key})
		default:
			return tabTemplate{}, fmt.Errorf("unknown placeholder {%s}", body)
		}
		i = end + 1
	}
	flush()
	return out, nil
}

// validateTabEnvKey restricts every env key a rule reads to GC_* keys other
// than GC_INSTANCE_TOKEN.
func validateTabEnvKey(key string) error {
	if key == tabRulesForbiddenEnv {
		return fmt.Errorf("env key %s is not allowed", key)
	}
	if !strings.HasPrefix(key, tabRulesEnvPrefix) {
		return fmt.Errorf("env key %q must start with %s", key, tabRulesEnvPrefix)
	}
	return nil
}

// tabRulesCityRoot resolves the city root: the provider process env's
// GC_EXEC_CITY_PATH, else the start env's GC_CITY_PATH.
func tabRulesCityRoot(processEnv, startEnv map[string]string) string {
	if root := processEnv["GC_EXEC_CITY_PATH"]; root != "" {
		return root
	}
	return startEnv["GC_CITY_PATH"]
}

// startTabRules loads the city's rules for one start and falls back to the
// embedded defaults with the load error on failure. It reads the file fresh on
// every call; nothing is cached across starts (REQ-006).
func startTabRules(processEnv, startEnv map[string]string) (tabRules, error) {
	rules, err := loadTabRules(tabRulesCityRoot(processEnv, startEnv))
	if err != nil {
		return embeddedTabRules(), err
	}
	return rules, nil
}

type rawTabRulesFile struct {
	TabRule []rawTabRule `toml:"tab_rule"`
}

type rawTabRule struct {
	Match *rawTabRuleMatch `toml:"match"`
	Tab   *string          `toml:"tab"`
}

type rawTabRuleMatch struct {
	Name *string           `toml:"name"`
	City *string           `toml:"city"`
	Env  map[string]string `toml:"env"`
}

// loadTabRules reads and compiles <cityRoot>/rex.toml. A missing file yields
// the defaults-only set without an error; any other read error is a load
// error. A city catch-all is valid and shadows the defaults below it.
func loadTabRules(cityRoot string) (tabRules, error) {
	if cityRoot == "" {
		return embeddedTabRules(), nil
	}
	path := filepath.Join(cityRoot, tabRulesFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return embeddedTabRules(), nil
		}
		return tabRules{}, fmt.Errorf("%s: %w", path, err)
	}
	rules, err := parseTabRules(data)
	if err != nil {
		return tabRules{}, err
	}
	return rules, nil
}

func parseTabRules(data []byte) (tabRules, error) {
	var raw rawTabRulesFile
	md, err := toml.Decode(string(data), &raw)
	if err != nil {
		return tabRules{}, fmt.Errorf("parse: %w", err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, len(undecoded))
		for i, key := range undecoded {
			keys[i] = key.String()
		}
		sort.Strings(keys)
		return tabRules{}, fmt.Errorf("unknown key %q", keys[0])
	}
	rules := make([]tabRule, 0, len(raw.TabRule))
	seenCatchAll := false
	for i, rr := range raw.TabRule {
		idx := i + 1
		if seenCatchAll {
			return tabRules{}, fmt.Errorf("tab_rule %d: rule after catch-all", idx)
		}
		rule, err := compileTabRule(idx, rr)
		if err != nil {
			return tabRules{}, err
		}
		if rule.isCatchAll() {
			seenCatchAll = true
		}
		rules = append(rules, rule)
	}
	return tabRules{city: rules}, nil
}

func compileTabRule(idx int, rr rawTabRule) (tabRule, error) {
	if rr.Tab == nil {
		return tabRule{}, fmt.Errorf("tab_rule %d: missing tab", idx)
	}
	tpl, err := parseTabTemplate(*rr.Tab)
	if err != nil {
		return tabRule{}, fmt.Errorf("tab_rule %d: tab: %w", idx, err)
	}
	rule := tabRule{template: tpl}
	if rr.Match == nil {
		return rule, nil
	}
	if rr.Match.Name != nil {
		re, err := regexp.Compile(*rr.Match.Name)
		if err != nil {
			return tabRule{}, fmt.Errorf("tab_rule %d: match.name: %w", idx, err)
		}
		rule.name = re
	}
	if rr.Match.City != nil {
		re, err := regexp.Compile(*rr.Match.City)
		if err != nil {
			return tabRule{}, fmt.Errorf("tab_rule %d: match.city: %w", idx, err)
		}
		rule.city = re
	}
	if len(rr.Match.Env) > 0 {
		keys := make([]string, 0, len(rr.Match.Env))
		for key := range rr.Match.Env {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		rule.env = make(map[string]*regexp.Regexp, len(rr.Match.Env))
		for _, key := range keys {
			if err := validateTabEnvKey(key); err != nil {
				return tabRule{}, fmt.Errorf("tab_rule %d: match.env: %w", idx, err)
			}
			re, err := regexp.Compile(rr.Match.Env[key])
			if err != nil {
				return tabRule{}, fmt.Errorf("tab_rule %d: match.env.%s: %w", idx, key, err)
			}
			rule.env[key] = re
		}
	}
	return rule, nil
}

// evaluate walks the city rules in order, then the embedded defaults. A rule
// matches when every condition holds; a render of "" does not match and
// evaluation continues. The first non-empty render wins, is clamped to Rex's
// label limit after the empty check, and reports town when the winning rule is
// a catch-all. An unset start-env key reads as "".
func (r tabRules) evaluate(startEnv map[string]string, sessionName, city string) (tab string, town bool, err error) {
	if city == "" {
		city = townTabFallback
	}
	for _, rule := range r.city {
		if tab, matched := rule.renderIfMatch(startEnv, sessionName, city); matched {
			return tab, rule.isCatchAll(), nil
		}
	}
	for _, rule := range embeddedTabRuleList {
		if tab, matched := rule.renderIfMatch(startEnv, sessionName, city); matched {
			return tab, rule.isCatchAll(), nil
		}
	}
	return "", false, nil
}

func (r tabRule) renderIfMatch(startEnv map[string]string, sessionName, city string) (string, bool) {
	if !r.matches(startEnv, sessionName, city) {
		return "", false
	}
	rendered := r.template.render(sessionName, city, startEnv)
	if rendered == "" {
		return "", false
	}
	return clampRexLabel(rendered), true
}

// startTab is the tab label evaluated for one start and whether the winning
// rule was the catch-all (the town tab, placed first when it is created).
type startTab struct {
	label string
	town  bool
}

// startTabProcessEnv returns the provider process env keys tab rules read for
// one start. GC_EXEC_CITY_PATH selects the city root; the start env's
// GC_CITY_PATH is the fallback during a start.
func startTabProcessEnv() map[string]string {
	return map[string]string{"GC_EXEC_CITY_PATH": os.Getenv("GC_EXEC_CITY_PATH")}
}

// loadStartTabRules loads the city's tab rules fresh for this start and warns
// once on a load error.
func (p *Provider) loadStartTabRules(name SessionName, env map[string]string) tabRules {
	rules, err := startTabRules(startTabProcessEnv(), env)
	if err != nil {
		p.warnf("start %s: rex.toml: %v; using embedded tab rules", name, err)
	}
	return rules
}

// evaluateStartTab loads the city's tab rules fresh for this start, warns once
// on a load error, and evaluates them with the projected start env, the start
// name and the city name (the town tab label, falling back to Gas City).
func (p *Provider) evaluateStartTab(name SessionName, env map[string]string) startTab {
	return p.evaluateStartTabRules(p.loadStartTabRules(name, env), name, env)
}

// evaluateStartTabRules evaluates an already loaded rule set for one start, so
// the start can evaluate the final env after restoring warm-launch keys from
// metadata without a second load or a second load warning.
func (p *Provider) evaluateStartTabRules(rules tabRules, name SessionName, env map[string]string) startTab {
	city := p.townTab
	if city == "" {
		city = townTabFallback
	}
	label, town, _ := rules.evaluate(env, string(name), city)
	return startTab{label: label, town: town}
}
