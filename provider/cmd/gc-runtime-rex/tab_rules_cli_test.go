package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeRexToml(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "rex.toml"), []byte(content), 0o644); err != nil {
		t.Fatalf("write rex.toml: %v", err)
	}
}

func runTabRulesCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := runTabRules(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

// TestTabRulesDoctorCLIAbsentFileClean pins the absent-file verdict: no
// rex.toml is clean (exit 0), not a warning, and the finding carries the
// rex-tab-rules prefix.
func TestTabRulesDoctorCLIAbsentFileClean(t *testing.T) {
	code, stdout, stderr := runTabRulesCLI(t, "--doctor", "--city", t.TempDir())
	if code != exitOK {
		t.Fatalf("exit = %d, want %d; stdout=%q stderr=%q", code, exitOK, stdout, stderr)
	}
	if !strings.Contains(stdout, "rex-tab-rules:") {
		t.Errorf("stdout %q does not carry the rex-tab-rules prefix", stdout)
	}
	if !strings.Contains(stdout, "absent") {
		t.Errorf("stdout %q does not say the file is absent", stdout)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
}

// TestTabRulesDoctorCLIValidFileClean pins the clean verdicts: a valid file
// whose rules all carry a match.env.GC_RIG condition, and a catch-all alone,
// both exit 0 without a town-capture warning.
func TestTabRulesDoctorCLIValidFileClean(t *testing.T) {
	cases := []struct {
		name string
		file string
	}{
		{
			name: "rig rule then catch-all",
			file: "[[tab_rule]]\nmatch.env.GC_RIG = '.+'\ntab = \"[rig] {env.GC_RIG}\"\n\n[[tab_rule]]\ntab = \"[city] {city}\"\n",
		},
		{
			name: "catch-all alone",
			file: "[[tab_rule]]\ntab = \"[city] HQ\"\n",
		},
		{
			name: "name rule with GC_RIG condition",
			file: "[[tab_rule]]\nmatch.name = 'crew-.*'\nmatch.env.GC_RIG = '.+'\ntab = \"crew\"\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeRexToml(t, dir, tc.file)
			code, stdout, stderr := runTabRulesCLI(t, "--doctor", "--city", dir)
			if code != exitOK {
				t.Fatalf("exit = %d, want %d; stdout=%q stderr=%q", code, exitOK, stdout, stderr)
			}
			if !strings.Contains(stdout, "rex-tab-rules:") {
				t.Errorf("stdout %q does not carry the rex-tab-rules prefix", stdout)
			}
			if strings.Contains(stdout, "captures town starts") {
				t.Errorf("stdout %q warns about a town-capture rule", stdout)
			}
		})
	}
}

// TestTabRulesDoctorCLITownCaptureWarning pins the advisory warning: a city
// rule ahead of the catch-all with no match.env.GC_RIG condition captures town
// starts, so the doctor exits 1 and names the rule; a rule with a GC_RIG
// condition stays clean.
func TestTabRulesDoctorCLITownCaptureWarning(t *testing.T) {
	dir := t.TempDir()
	writeRexToml(t, dir, ""+
		"[[tab_rule]]\n"+
		"match.name = 'crew-.*'\n"+
		"tab = \"crew\"\n"+
		"\n"+
		"[[tab_rule]]\n"+
		"tab = \"[city] {city}\"\n")
	code, stdout, stderr := runTabRulesCLI(t, "--doctor", "--city", dir)
	if code != exitFail {
		t.Fatalf("exit = %d, want %d (warning); stdout=%q stderr=%q", code, exitFail, stdout, stderr)
	}
	for _, want := range []string{"rex-tab-rules:", "tab_rule 1", "captures town starts"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout %q does not contain %q", stdout, want)
		}
	}
	if !strings.Contains(stdout, "start still applies") {
		t.Errorf("stdout %q does not say start still applies the rule", stdout)
	}
}

// TestTabRulesDoctorCLIWarningNamesSecondRule pins the rule numbering: a clean
// first rule followed by a town-capturing second rule warns about tab_rule 2.
func TestTabRulesDoctorCLIWarningNamesSecondRule(t *testing.T) {
	dir := t.TempDir()
	writeRexToml(t, dir, ""+
		"[[tab_rule]]\n"+
		"match.env.GC_RIG = '.+'\n"+
		"tab = \"[rig] {env.GC_RIG}\"\n"+
		"\n"+
		"[[tab_rule]]\n"+
		"match.name = 'crew-.*'\n"+
		"tab = \"crew\"\n")
	code, stdout, stderr := runTabRulesCLI(t, "--doctor", "--city", dir)
	if code != exitFail {
		t.Fatalf("exit = %d, want %d (warning); stdout=%q stderr=%q", code, exitFail, stdout, stderr)
	}
	if !strings.Contains(stdout, "tab_rule 2") {
		t.Errorf("stdout %q does not name tab_rule 2", stdout)
	}
	if strings.Contains(stdout, "tab_rule 1") {
		t.Errorf("stdout %q wrongly warns about tab_rule 1", stdout)
	}
}

// TestTabRulesDoctorCLILoadError pins the load-error verdict: every shape the
// shared loader rejects exits 2 and prints the loader's own error text behind
// the rex-tab-rules prefix.
func TestTabRulesDoctorCLILoadError(t *testing.T) {
	cases := []struct {
		name string
		file string
		want string
	}{
		{
			name: "bad toml",
			file: "[[tab_rule]\ntab = \"x\"\n",
			want: "parse:",
		},
		{
			name: "bad regex",
			file: "[[tab_rule]]\nmatch.env.GC_RIG = '('\ntab = \"x\"\n",
			want: "invalid regexp",
		},
		{
			name: "disallowed env key",
			file: "[[tab_rule]]\nmatch.env.HOME = 'x'\ntab = \"x\"\n",
			want: "must start with GC_",
		},
		{
			name: "disallowed placeholder",
			file: "[[tab_rule]]\ntab = \"{env.GC_INSTANCE_TOKEN}\"\n",
			want: "never readable",
		},
		{
			name: "rule after catch-all",
			file: "[[tab_rule]]\ntab = \"[city] HQ\"\n\n[[tab_rule]]\nmatch.env.GC_RIG = '.+'\ntab = \"[rig] {env.GC_RIG}\"\n",
			want: "tab_rule 2: rule after catch-all",
		},
		{
			name: "unknown key",
			file: "[[tab_rule]]\ntab = \"x\"\nbogus = true\n",
			want: "unknown key(s): tab_rule.bogus",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeRexToml(t, dir, tc.file)
			code, stdout, stderr := runTabRulesCLI(t, "--doctor", "--city", dir)
			if code != exitUnknown {
				t.Fatalf("exit = %d, want %d (load error); stdout=%q stderr=%q", code, exitUnknown, stdout, stderr)
			}
			if !strings.HasPrefix(stdout, "rex-tab-rules: ") {
				t.Errorf("stdout %q does not start with the rex-tab-rules prefix", stdout)
			}
			if !strings.Contains(stdout, tc.want) {
				t.Errorf("stdout %q does not contain the loader error %q", stdout, tc.want)
			}
		})
	}
}

// TestTabRulesDoctorCLICityRootResolution pins the city-root precedence: --city
// overrides the environment, GC_EXEC_CITY_PATH wins over GC_CITY_PATH, and
// GC_CITY_PATH is the fallback when no start env exists.
func TestTabRulesDoctorCLICityRootResolution(t *testing.T) {
	cleanDir := t.TempDir()
	warnDir := t.TempDir()
	writeRexToml(t, warnDir, "[[tab_rule]]\nmatch.name = 'x'\ntab = \"crew\"\n")

	t.Run("city flag overrides env", func(t *testing.T) {
		t.Setenv("GC_EXEC_CITY_PATH", warnDir)
		t.Setenv("GC_CITY_PATH", warnDir)
		code, stdout, stderr := runTabRulesCLI(t, "--doctor", "--city", cleanDir)
		if code != exitOK {
			t.Fatalf("exit = %d, want %d; stdout=%q stderr=%q", code, exitOK, stdout, stderr)
		}
	})

	t.Run("GC_EXEC_CITY_PATH wins over GC_CITY_PATH", func(t *testing.T) {
		t.Setenv("GC_EXEC_CITY_PATH", warnDir)
		t.Setenv("GC_CITY_PATH", cleanDir)
		code, stdout, stderr := runTabRulesCLI(t, "--doctor")
		if code != exitFail {
			t.Fatalf("exit = %d, want %d; stdout=%q stderr=%q", code, exitFail, stdout, stderr)
		}
	})

	t.Run("GC_CITY_PATH fallback", func(t *testing.T) {
		t.Setenv("GC_EXEC_CITY_PATH", "")
		t.Setenv("GC_CITY_PATH", warnDir)
		code, stdout, stderr := runTabRulesCLI(t, "--doctor")
		if code != exitFail {
			t.Fatalf("exit = %d, want %d; stdout=%q stderr=%q", code, exitFail, stdout, stderr)
		}
	})

	t.Run("no city root is unusable", func(t *testing.T) {
		t.Setenv("GC_EXEC_CITY_PATH", "")
		t.Setenv("GC_CITY_PATH", "")
		code, stdout, stderr := runTabRulesCLI(t, "--doctor")
		if code != exitUnknown {
			t.Fatalf("exit = %d, want %d; stdout=%q stderr=%q", code, exitUnknown, stdout, stderr)
		}
		if !strings.Contains(stdout, "rex-tab-rules:") || !strings.Contains(stdout, "city root") {
			t.Errorf("stdout %q does not name the missing city root", stdout)
		}
	})
}

// TestTabRulesDoctorCLIUnusableCityRoot pins the unusable-root verdict: a
// missing directory and a regular file in place of a city root both exit 2 with
// the cause.
func TestTabRulesDoctorCLIUnusableCityRoot(t *testing.T) {
	t.Run("missing city root", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "missing")
		code, stdout, stderr := runTabRulesCLI(t, "--doctor", "--city", dir)
		if code != exitUnknown {
			t.Fatalf("exit = %d, want %d; stdout=%q stderr=%q", code, exitUnknown, stdout, stderr)
		}
		if !strings.Contains(stdout, "rex-tab-rules:") || !strings.Contains(stdout, "city root") {
			t.Errorf("stdout %q does not report the city root cause", stdout)
		}
	})

	t.Run("city root is a file", func(t *testing.T) {
		dir := t.TempDir()
		file := filepath.Join(dir, "not-a-dir")
		if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
			t.Fatalf("write file: %v", err)
		}
		code, stdout, stderr := runTabRulesCLI(t, "--doctor", "--city", file)
		if code != exitUnknown {
			t.Fatalf("exit = %d, want %d; stdout=%q stderr=%q", code, exitUnknown, stdout, stderr)
		}
		if !strings.Contains(stdout, "not a directory") {
			t.Errorf("stdout %q does not say the city root is not a directory", stdout)
		}
	})
}

// TestTabRulesDoctorCLIUsage pins the argument contract: --doctor is required
// and an unknown or incomplete flag exits 2 with usage on stderr.
func TestTabRulesDoctorCLIUsage(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"missing --doctor", []string{"--city", t.TempDir()}, "--doctor"},
		{"unknown argument", []string{"--doctor", "--bogus"}, "unexpected argument"},
		{"city without path", []string{"--doctor", "--city"}, "--city"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr := runTabRulesCLI(t, tc.args...)
			if code != exitUnknown {
				t.Fatalf("exit = %d, want %d; stdout=%q stderr=%q", code, exitUnknown, stdout, stderr)
			}
			if !strings.Contains(stderr, tc.want) {
				t.Errorf("stderr %q does not contain %q", stderr, tc.want)
			}
			if stdout != "" {
				t.Errorf("stdout = %q, want empty", stdout)
			}
		})
	}
}
