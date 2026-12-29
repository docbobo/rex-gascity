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

// tabRulesFileName is the city-scoped rule file under the city root.
const tabRulesFileName = "rex.toml"

const (
	tabRulesEnvPrefix   = "GC_"
	tabRulesSecretEnv   = "GC_INSTANCE_TOKEN"
	defaultRigTabRegexp = `.+`
	defaultRigTab       = "[rig] {env.GC_RIG}"
	defaultTownTab      = "[city] {city}"
)

// tabRules is the compiled, ordered rule set for one city: the city's
// rex.toml rules followed by the embedded defaults. It owns rex.toml parsing,
// validation, template rendering and evaluation so start and the doctor check
// report the same error from the same code (ADR-0053, REQ-001..REQ-005,
// REQ-007, REQ-010).
type tabRules struct {
	rules []tabRule
}

// tabRule is one compiled [[tab_rule]] table. A rule with no conditions is
// the catch-all, which names the town tab and takes first placement.
type tabRule struct {
	env      []tabRuleEnvCondition
	name     *regexp.Regexp
	city     *regexp.Regexp
	tab      tabTemplate
	catchAll bool
}

type tabRuleEnvCondition struct {
	key string
	re  *regexp.Regexp
}

// tabRulesFile is the decoded shape of rex.toml. Pointer fields keep the
// difference between an absent condition and one present with an empty
// pattern: an empty pattern matches everything but is still a condition, so it
// does not make the rule a catch-all.
type tabRulesFile struct {
	TabRule []tabRuleTable `toml:"tab_rule"`
}

type tabRuleTable struct {
	Match *tabRuleMatchTable `toml:"match"`
	Tab   string             `toml:"tab"`
}

type tabRuleMatchTable struct {
	Env  map[string]string `toml:"env"`
	Name *string           `toml:"name"`
	City *string           `toml:"city"`
}

// tabTemplate is a parsed tab label template: literal text plus {name},
// {city} and {env.<KEY>} placeholders.
type tabTemplate struct {
	parts []tabTemplatePart
}

type tabTemplateKind int

const (
	tabTemplateLiteral tabTemplateKind = iota
	tabTemplateName
	tabTemplateCity
	tabTemplateEnv
)

type tabTemplatePart struct {
	kind tabTemplateKind
	text string
}

// embeddedDefaultTabRules is the built-in fallback set, defined in Go beside
// the loader so a city file cannot edit it away. It is the two ADR-0053 rules
// in order: a non-empty GC_RIG goes to its rig tab, and every other start
// reaches the catch-all town tab.
var embeddedDefaultTabRules = newEmbeddedTabRules()

func newEmbeddedTabRules() []tabRule {
	rig := regexp.MustCompile(defaultRigTabRegexp)
	return []tabRule{
		{
			env: []tabRuleEnvCondition{{key: "GC_RIG", re: rig}},
			tab: mustTabTemplate(defaultRigTab),
		},
		{
			tab:      mustTabTemplate(defaultTownTab),
			catchAll: true,
		},
	}
}

func mustTabTemplate(src string) tabTemplate {
	t, err := parseTabTemplate(src)
	if err != nil {
		panic("provider: invalid embedded tab rule template: " + err.Error())
	}
	return t
}

func embeddedTabRules() []tabRule {
	return append([]tabRule(nil), embeddedDefaultTabRules...)
}

// defaultTabRules returns a rule set holding only the embedded defaults.
func defaultTabRules() *tabRules {
	return &tabRules{rules: embeddedTabRules()}
}

// tabRulesCityRoot resolves the city root that holds rex.toml:
// GC_EXEC_CITY_PATH from the provider process environment, else GC_CITY_PATH
// from the projected start environment.
func tabRulesCityRoot(processEnv, startEnv map[string]string) string {
	if root := processEnv["GC_EXEC_CITY_PATH"]; root != "" {
		return root
	}
	return startEnv["GC_CITY_PATH"]
}

// loadTabRules reads and compiles <cityRoot>/rex.toml and appends the embedded
// defaults after the city's rules. A missing file (or no city root) yields
// the defaults and no error. Any other read error, a decode error or a
// validation error returns no rule set and the error, so the caller can ignore
// the file as a whole (REQ-007). Nothing is cached across calls: every call
// reads the file fresh.
func loadTabRules(cityRoot string) (*tabRules, error) {
	if cityRoot == "" {
		return defaultTabRules(), nil
	}
	data, err := os.ReadFile(filepath.Join(cityRoot, tabRulesFileName))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return defaultTabRules(), nil
		}
		return nil, fmt.Errorf("read: %w", err)
	}
	cityRules, err := parseTabRules(data)
	if err != nil {
		return nil, err
	}
	rules := make([]tabRule, 0, len(cityRules)+len(embeddedDefaultTabRules))
	rules = append(rules, cityRules...)
	rules = append(rules, embeddedTabRules()...)
	return &tabRules{rules: rules}, nil
}

// startTabRules is the start-facing loader: it resolves the city root from the
// process and start environments, then loads rex.toml. A load error returns
// the embedded defaults together with the error so start can warn once and
// continue (REQ-006, REQ-007).
func startTabRules(processEnv, startEnv map[string]string) (*tabRules, error) {
	rules, err := loadTabRules(tabRulesCityRoot(processEnv, startEnv))
	if err != nil {
		return defaultTabRules(), err
	}
	return rules, nil
}

// parseTabRules decodes rex.toml bytes into compiled city rules. It rejects
// unknown keys, disallowed env keys, malformed templates, invalid regexes and
// any rule after a catch-all.
func parseTabRules(data []byte) ([]tabRule, error) {
	var file tabRulesFile
	md, err := toml.Decode(string(data), &file)
	if err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, len(undecoded))
		for i, key := range undecoded {
			keys[i] = key.String()
		}
		sort.Strings(keys)
		return nil, fmt.Errorf("unknown key(s): %s", strings.Join(keys, ", "))
	}
	rules := make([]tabRule, 0, len(file.TabRule))
	seenCatchAll := false
	for i, raw := range file.TabRule {
		if seenCatchAll {
			return nil, fmt.Errorf("tab_rule %d: rule after catch-all", i+1)
		}
		rule, err := compileTabRule(raw)
		if err != nil {
			return nil, fmt.Errorf("tab_rule %d: %w", i+1, err)
		}
		seenCatchAll = rule.catchAll
		rules = append(rules, rule)
	}
	return rules, nil
}

func compileTabRule(raw tabRuleTable) (tabRule, error) {
	var rule tabRule
	if raw.Match != nil {
		keys := make([]string, 0, len(raw.Match.Env))
		for key := range raw.Match.Env {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			if !allowedTabEnvKey(key) {
				return tabRule{}, fmt.Errorf("match.env.%s: %s", key, tabEnvKeyError(key))
			}
			re, err := regexp.Compile(raw.Match.Env[key])
			if err != nil {
				return tabRule{}, fmt.Errorf("match.env.%s: invalid regexp %q: %w", key, raw.Match.Env[key], err)
			}
			rule.env = append(rule.env, tabRuleEnvCondition{key: key, re: re})
		}
		if raw.Match.Name != nil {
			re, err := regexp.Compile(*raw.Match.Name)
			if err != nil {
				return tabRule{}, fmt.Errorf("match.name: invalid regexp %q: %w", *raw.Match.Name, err)
			}
			rule.name = re
		}
		if raw.Match.City != nil {
			re, err := regexp.Compile(*raw.Match.City)
			if err != nil {
				return tabRule{}, fmt.Errorf("match.city: invalid regexp %q: %w", *raw.Match.City, err)
			}
			rule.city = re
		}
	}
	tpl, err := parseTabTemplate(raw.Tab)
	if err != nil {
		return tabRule{}, fmt.Errorf("tab: %w", err)
	}
	rule.tab = tpl
	rule.catchAll = len(rule.env) == 0 && rule.name == nil && rule.city == nil
	return rule, nil
}

// allowedTabEnvKey reports whether a rule may read key. Only GC_* keys are
// visible to rules, and GC_INSTANCE_TOKEN is never readable so a secret cannot
// reach a tab label (REQ-003).
func allowedTabEnvKey(key string) bool {
	return strings.HasPrefix(key, tabRulesEnvPrefix) && key != tabRulesSecretEnv
}

func tabEnvKeyError(key string) string {
	if key == tabRulesSecretEnv {
		return fmt.Sprintf("%q is never readable", key)
	}
	return fmt.Sprintf("%q must start with %s", key, tabRulesEnvPrefix)
}

// parseTabTemplate parses literal text plus {name}, {city} and {env.<KEY>}.
// An unknown or unclosed placeholder, or a disallowed env key, is an error.
func parseTabTemplate(src string) (tabTemplate, error) {
	var tpl tabTemplate
	rest := src
	for rest != "" {
		open := strings.IndexByte(rest, '{')
		if open < 0 {
			tpl.parts = append(tpl.parts, tabTemplatePart{kind: tabTemplateLiteral, text: rest})
			break
		}
		if open > 0 {
			tpl.parts = append(tpl.parts, tabTemplatePart{kind: tabTemplateLiteral, text: rest[:open]})
		}
		rest = rest[open+1:]
		close := strings.IndexByte(rest, '}')
		if close < 0 {
			return tabTemplate{}, fmt.Errorf("unclosed placeholder %q", "{"+rest)
		}
		token := rest[:close]
		rest = rest[close+1:]
		switch {
		case token == "name":
			tpl.parts = append(tpl.parts, tabTemplatePart{kind: tabTemplateName})
		case token == "city":
			tpl.parts = append(tpl.parts, tabTemplatePart{kind: tabTemplateCity})
		case strings.HasPrefix(token, "env."):
			key := strings.TrimPrefix(token, "env.")
			if !allowedTabEnvKey(key) {
				return tabTemplate{}, fmt.Errorf("placeholder {%s}: %s", token, tabEnvKeyError(key))
			}
			tpl.parts = append(tpl.parts, tabTemplatePart{kind: tabTemplateEnv, text: key})
		default:
			return tabTemplate{}, fmt.Errorf("unknown placeholder {%s}", token)
		}
	}
	return tpl, nil
}

func (tpl tabTemplate) render(startEnv map[string]string, sessionName, city string) string {
	var sb strings.Builder
	for _, part := range tpl.parts {
		switch part.kind {
		case tabTemplateLiteral:
			sb.WriteString(part.text)
		case tabTemplateName:
			sb.WriteString(sessionName)
		case tabTemplateCity:
			sb.WriteString(city)
		case tabTemplateEnv:
			sb.WriteString(startEnv[part.text])
		}
	}
	return sb.String()
}

// tabCityName is the one resolved city name for match.city and {city}:
// the city passed in, or the "Gas City" fallback when the process has no pin.
func tabCityName(city string) string {
	if city == "" {
		return townTabFallback
	}
	return city
}

// evaluate walks the city rules in order, then the embedded defaults. The
// first rule whose conditions all hold and whose template renders non-empty
// wins (REQ-004). The winning render is clamped to maxRexLabel after the
// empty check. town is true exactly when the winning rule is the catch-all
// (REQ-005).
func (r *tabRules) evaluate(startEnv map[string]string, sessionName, city string) (tab string, town bool, err error) {
	resolvedCity := tabCityName(city)
	if r != nil {
		for _, rule := range r.rules {
			if !rule.matches(startEnv, sessionName, resolvedCity) {
				continue
			}
			rendered := rule.tab.render(startEnv, sessionName, resolvedCity)
			if rendered == "" {
				continue
			}
			return clampRexLabel(rendered), rule.catchAll, nil
		}
	}
	return "", false, errors.New("no tab rule matched")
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
	resolvedCity := tabCityName(city)
	for _, rule := range r.rules {
		if rule.tab.labelPattern(sessionName, resolvedCity).MatchString(label) {
			return true
		}
	}
	return false
}

// labelPattern converts a tab template into the pattern of labels a rule can
// render: literal text, {name} and {city} match their exact text, and each
// allowed {env.<KEY>} is a wildcard that does not cross a newline. Regex
// metacharacters in the literals are escaped.
func (tpl tabTemplate) labelPattern(sessionName, city string) *regexp.Regexp {
	var sb strings.Builder
	sb.WriteString("^")
	for _, part := range tpl.parts {
		switch part.kind {
		case tabTemplateLiteral:
			sb.WriteString(regexp.QuoteMeta(part.text))
		case tabTemplateName:
			sb.WriteString(regexp.QuoteMeta(sessionName))
		case tabTemplateCity:
			sb.WriteString(regexp.QuoteMeta(city))
		case tabTemplateEnv:
			sb.WriteString(".*")
		}
	}
	sb.WriteString("$")
	return regexp.MustCompile(sb.String())
}

func (r tabRule) matches(startEnv map[string]string, sessionName, city string) bool {
	for _, cond := range r.env {
		if !cond.re.MatchString(startEnv[cond.key]) {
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
