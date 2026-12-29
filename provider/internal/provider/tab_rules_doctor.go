package provider

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// TabRulesDoctorOptions configures TabRulesDoctor. CityRoot is the --city
// override; when empty the city root resolves the way start resolves it from
// the provider process environment: GC_EXEC_CITY_PATH, else GC_CITY_PATH.
// ProcessEnv nil reads the process environment.
type TabRulesDoctorOptions struct {
	CityRoot   string
	ProcessEnv map[string]string
}

// TabRulesDoctorReport is the rex-tab-rules doctor's finding set. Err is a
// city-root or load error (the row's exit 2); Warnings are advisory findings
// (the row's exit 1). FilePresent distinguishes an absent rex.toml from a valid
// one for the clean verdict.
type TabRulesDoctorReport struct {
	CityRoot    string
	File        string
	FilePresent bool
	Warnings    []string
	Err         error
}

// TabRulesDoctor resolves the city root, loads rex.toml with the same loader
// the start path uses (so a load error carries the same text), and reports
// every city rule ahead of the catch-all with no match.env.GC_RIG condition:
// such a rule captures town starts, and start still applies it (REQ-008).
func TabRulesDoctor(opts TabRulesDoctorOptions) TabRulesDoctorReport {
	root, err := tabRulesDoctorCityRoot(opts)
	if err != nil {
		return TabRulesDoctorReport{Err: err}
	}
	rep := TabRulesDoctorReport{
		CityRoot: root,
		File:     filepath.Join(root, tabRulesFileName),
	}
	info, err := os.Stat(root)
	if err != nil {
		rep.Err = fmt.Errorf("city root %s: %w", root, err)
		return rep
	}
	if !info.IsDir() {
		rep.Err = fmt.Errorf("city root %s is not a directory", root)
		return rep
	}
	if _, err := os.Stat(rep.File); err == nil {
		rep.FilePresent = true
	}
	rules, err := loadTabRules(root)
	if err != nil {
		rep.Err = err
		return rep
	}
	cityCount := len(rules.rules) - len(embeddedDefaultTabRules)
	for i, rule := range rules.rules[:cityCount] {
		if rule.catchAll {
			continue
		}
		if !rule.hasEnvCondition("GC_RIG") {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf(
				"tab_rule %d: no match.env.GC_RIG condition; this rule captures town starts (start still applies it)", i+1))
		}
	}
	return rep
}

// tabRulesDoctorCityRoot resolves the doctor's city root. The --city override
// wins; otherwise the provider process environment supplies GC_EXEC_CITY_PATH,
// else GC_CITY_PATH (the doctor has no start env).
func tabRulesDoctorCityRoot(opts TabRulesDoctorOptions) (string, error) {
	if opts.CityRoot != "" {
		return opts.CityRoot, nil
	}
	env := opts.ProcessEnv
	if env == nil {
		env = map[string]string{
			"GC_EXEC_CITY_PATH": os.Getenv("GC_EXEC_CITY_PATH"),
			"GC_CITY_PATH":      os.Getenv("GC_CITY_PATH"),
		}
	}
	root := tabRulesCityRoot(env, env)
	if root == "" {
		return "", errors.New("no city root: set GC_EXEC_CITY_PATH or GC_CITY_PATH, or pass --city")
	}
	return root, nil
}

// hasEnvCondition reports whether the rule matches on env key.
func (r tabRule) hasEnvCondition(key string) bool {
	for _, cond := range r.env {
		if cond.key == key {
			return true
		}
	}
	return false
}
