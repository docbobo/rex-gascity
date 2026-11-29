package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/docbobo/rex-gascity/internal/rex"
)

// updateSnapshot rewrites ui/lua/gascity/catalogue.lua from the backend
// catalogue. `make catalogue` passes it; pack/tests/check-catalogue.sh runs
// TestCatalogueMatchesLuaSnapshot without it and reports the drift.
var updateSnapshot = flag.Bool("update", false, "rewrite ui/lua/gascity/catalogue.lua")

// uiStep runs the dispatcher with a provider factory that panics if the ui
// branch ever builds one. It is the entry point for every ui test.
func uiStep(t *testing.T, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	d := deps{newClient: func() rex.Client { panic("ui must not build a provider client") }}
	code := run(args, strings.NewReader(""), &stdout, &stderr, d)
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// fakeGC writes a `gc` whose argv lands one word per line in argvFile. When
// exitEnv is set in the environment it prints "boom" on stderr and exits with
// that number; otherwise it prints "stopped <root>". markerFile, when set, is
// touched on every call so a test can prove no call happened.
func fakeGC(t *testing.T, argvFile, markerFile string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "gc")
	script := `#!/bin/sh
printf '%s\n' "$@" > "$GC_FAKE_ARGV"
`
	if markerFile != "" {
		script += "printf x > '" + markerFile + "'\n"
	}
	script += `if [ -n "${GC_FAKE_EXIT:-}" ]; then
	printf 'boom\n' >&2
	exit "$GC_FAKE_EXIT"
fi
printf 'stopped %s\n' "$2"
`
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake gc: %v", err)
	}
	t.Setenv("GC_FAKE_ARGV", argvFile)
	return path
}

func TestUIProtocolReportsPackAndProtocol(t *testing.T) {
	r := uiStep(t, "ui", "protocol", "--json")
	if r.code != exitOK {
		t.Fatalf("exit = %d, want 0 (stderr %q)", r.code, r.stderr)
	}
	want := `{"pack":"rex-gascity-runtime","protocols":[1]}` + "\n"
	if r.stdout != want {
		t.Fatalf("stdout = %q, want %q", r.stdout, want)
	}
}

func TestUIActionsListsOnlyStopCity(t *testing.T) {
	r := uiStep(t, "ui", "actions", "--json")
	if r.code != exitOK {
		t.Fatalf("exit = %d, want 0 (stderr %q)", r.code, r.stderr)
	}
	var actions []map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &actions); err != nil {
		t.Fatalf("actions is not JSON: %v (%q)", err, r.stdout)
	}
	if len(actions) != 1 {
		t.Fatalf("actions = %d, want only stop_city: %q", len(actions), r.stdout)
	}
	got := actions[0]
	if got["id"] != "stop_city" {
		t.Errorf("id = %v, want stop_city", got["id"])
	}
	for _, key := range []string{"id", "title", "description", "keywords", "icon", "surface", "args"} {
		if _, ok := got[key]; !ok {
			t.Errorf("action lacks %q: %v", key, got)
		}
	}
	for _, forbidden := range []string{"program", "argv"} {
		if _, ok := got[forbidden]; ok {
			t.Errorf("action carries %q; the catalogue names no program", forbidden)
		}
	}
	if got["surface"] != "exec" {
		t.Errorf("surface = %v, want exec", got["surface"])
	}
	if got["icon"] != "server" {
		t.Errorf("icon = %v, want server", got["icon"])
	}
	args, ok := got["args"].([]any)
	if !ok || len(args) != 0 {
		t.Errorf("args = %#v, want the empty array", got["args"])
	}
}

func TestUIAnswersWithoutAProvider(t *testing.T) {
	for _, args := range [][]string{{"ui", "protocol"}, {"ui", "actions"}} {
		r := uiStep(t, args...)
		if r.code != exitOK {
			t.Errorf("%v: exit = %d, want 0 (stderr %q)", args, r.code, r.stderr)
		}
	}
}

func TestUIUnknownSubwordIsAUsageError(t *testing.T) {
	for _, args := range [][]string{{"ui", "bogus"}, {"ui"}, {"ui", "run", "nope"}} {
		r := uiStep(t, args...)
		if r.code != exitUnknown {
			t.Errorf("%v: exit = %d, want %d", args, r.code, exitUnknown)
		}
		if r.stdout != "" {
			t.Errorf("%v: stdout = %q, want empty", args, r.stdout)
		}
		if !strings.Contains(r.stderr, "gc-runtime-rex: ui:") {
			t.Errorf("%v: stderr = %q, want a usage message", args, r.stderr)
		}
	}
}

func TestUIReservedWordIsNotAnRPPOp(t *testing.T) {
	if _, ok := ops["ui"]; ok {
		t.Fatal("ui is an RPP op; it is a reserved word answered before the op table")
	}
}

func TestCatalogueSurfacesAndIconsAreClosedSets(t *testing.T) {
	c := catalogue()
	if c.Pack != "rex-gascity-runtime" || c.Protocol != 1 {
		t.Errorf("catalogue = %q/protocol %d", c.Pack, c.Protocol)
	}
	if len(c.Actions) == 0 {
		t.Fatal("catalogue is empty")
	}
	for _, a := range c.Actions {
		if !closedSurfaces[a.Surface] {
			t.Errorf("%s: surface %q is not in the closed set", a.ID, a.Surface)
		}
		if !closedIcons[a.Icon] {
			t.Errorf("%s: icon %q is not in the closed set", a.ID, a.Icon)
		}
		for _, field := range []struct{ name, value string }{
			{"id", a.ID}, {"title", a.Title}, {"description", a.Description}, {"keywords", a.Keywords},
		} {
			if strings.TrimSpace(field.value) == "" {
				t.Errorf("%s: %s is empty", a.ID, field.name)
			}
		}
	}
}

func TestLuaStringEscapes(t *testing.T) {
	cases := []struct{ in, want string }{
		{`a"b`, `"a\"b"`},
		{`a\b`, `"a\\b"`},
		{"a\nb", `"a\nb"`},
		{"a\tb", `"a\tb"`},
		{"a\x01b", `"a\001b"`},
		{"café", `"café"`},
	}
	for _, tc := range cases {
		if got := luaString(tc.in); got != tc.want {
			t.Errorf("luaString(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCatalogueMatchesLuaSnapshot(t *testing.T) {
	snapshot := filepath.Join("..", "..", "..", "ui", "lua", "gascity", "catalogue.lua")
	got := renderCatalogueLua(catalogue())
	if *updateSnapshot {
		if err := os.WriteFile(snapshot, []byte(got), 0o644); err != nil {
			t.Fatalf("write snapshot: %v", err)
		}
		return
	}
	want, err := os.ReadFile(snapshot)
	if err != nil {
		t.Fatalf("read snapshot: %v (run `make catalogue`)", err)
	}
	if string(want) != got {
		t.Fatalf("ui/lua/gascity/catalogue.lua is stale; run `make catalogue`")
	}
}

func TestUIWhereamiReportsThePinnedCity(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "city.toml"), []byte("[workspace]\nname = \"rex-verify\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GC_CITY_PATH", root)
	t.Chdir(root)

	r := uiStep(t, "ui", "whereami", "--json")
	if r.code != exitOK {
		t.Fatalf("exit = %d, want 0 (stderr %q)", r.code, r.stderr)
	}
	var got struct {
		City struct {
			Name string `json:"name"`
			Root string `json:"root"`
		} `json:"city"`
		Pane struct {
			Cwd string `json:"cwd"`
			UID int    `json:"uid"`
		} `json:"pane"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &got); err != nil {
		t.Fatalf("whereami is not JSON: %v (%q)", err, r.stdout)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if got.City.Root != root {
		t.Errorf("city.root = %q, want exactly GC_CITY_PATH %q", got.City.Root, root)
	}
	if got.City.Name != "rex-verify" {
		t.Errorf("city.name = %q, want the [workspace] name", got.City.Name)
	}
	if got.Pane.Cwd != cwd {
		t.Errorf("pane.cwd = %q, want %q", got.Pane.Cwd, cwd)
	}
	if got.Pane.UID != os.Getuid() {
		t.Errorf("pane.uid = %d, want %d", got.Pane.UID, os.Getuid())
	}
}

func TestUIWhereamiWithoutGCityPathIsAFailure(t *testing.T) {
	t.Setenv("GC_CITY_PATH", "")
	r := uiStep(t, "ui", "whereami", "--json")
	if r.code != exitFail {
		t.Fatalf("exit = %d, want %d (stdout %q)", r.code, exitFail, r.stdout)
	}
	if r.stdout != "" {
		t.Errorf("stdout = %q, want empty", r.stdout)
	}
	if !strings.Contains(r.stderr, "GC_CITY_PATH") {
		t.Errorf("stderr = %q, want GC_CITY_PATH named", r.stderr)
	}
}

func TestUIRunStopCityUsesTheExactArgv(t *testing.T) {
	root := t.TempDir()
	argvFile := filepath.Join(t.TempDir(), "argv")
	t.Setenv("GC_CITY_PATH", root)
	t.Setenv("GC_BIN", fakeGC(t, argvFile, ""))

	r := uiStep(t, "ui", "run", "stop_city", "--json")
	if r.code != exitOK {
		t.Fatalf("exit = %d, want 0 (stderr %q)", r.code, r.stderr)
	}
	raw, err := os.ReadFile(argvFile)
	if err != nil {
		t.Fatalf("fake gc was not called: %v", err)
	}
	if got, want := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n"), []string{"stop", root}; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("gc argv = %q, want exactly %q (no flags)", got, want)
	}
	var reply struct {
		OK     bool   `json:"ok"`
		Output string `json:"output"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &reply); err != nil {
		t.Fatalf("reply is not JSON: %v (%q)", err, r.stdout)
	}
	if !reply.OK || reply.Output != "stopped "+root {
		t.Errorf("reply = %+v", reply)
	}
}

func TestUIRunStopCityPropagatesAFailure(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GC_CITY_PATH", root)
	t.Setenv("GC_BIN", fakeGC(t, filepath.Join(t.TempDir(), "argv"), ""))
	t.Setenv("GC_FAKE_EXIT", "5")

	r := uiStep(t, "ui", "run", "stop_city", "--json")
	if r.code != exitFail {
		t.Fatalf("exit = %d, want %d; gc's own code must not pass through", r.code, exitFail)
	}
	var reply struct {
		OK    bool           `json:"ok"`
		Error string         `json:"error"`
		Data  map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &reply); err != nil {
		t.Fatalf("reply is not JSON: %v (%q)", err, r.stdout)
	}
	if reply.OK {
		t.Error("failed stop reported ok:true")
	}
	if !strings.Contains(reply.Error, "boom") || !strings.Contains(reply.Error, "gc stop") {
		t.Errorf("error = %q, want gc stop and the stderr text", reply.Error)
	}
	if got, _ := reply.Data["exit_code"].(float64); got != 5 {
		t.Errorf("data.exit_code = %v, want 5", reply.Data["exit_code"])
	}
}

func TestUIProtocolAndActionsMakeNoGCCall(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "called")
	t.Setenv("GC_BIN", fakeGC(t, filepath.Join(t.TempDir(), "argv"), marker))
	for _, args := range [][]string{{"ui", "protocol"}, {"ui", "actions", "--json"}} {
		r := uiStep(t, args...)
		if r.code != exitOK {
			t.Fatalf("%v: exit = %d, want 0 (stderr %q)", args, r.code, r.stderr)
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("protocol/actions called gc (marker %v)", err)
	}
}

// TestWorkspaceNameReadsTOMLSingleQuotedLiteral is the regression for the
// CodeRabbit report on PR #257: a TOML literal string in single quotes is
// valid, but strconv.Unquote treated it as a Go rune literal and failed.
func TestWorkspaceNameReadsTOMLSingleQuotedLiteral(t *testing.T) {
	got := workspaceName("[workspace]\nname = 'Operations'\n")
	if got != "Operations" {
		t.Fatalf("workspaceName = %q, want %q", got, "Operations")
	}
}

func TestWorkspaceNameReadsTOMLStringForms(t *testing.T) {
	tests := []struct {
		label string
		doc   string
		want  string
	}{
		{"double quoted", "[workspace]\nname = \"Operations\"\n", "Operations"},
		{"single quoted", "[workspace]\nname = 'Operations'\n", "Operations"},
		{"basic escapes", "[workspace]\nname = \"Op\\tHub\"\n", "Op\tHub"},
		{"literal keeps backslash", "[workspace]\nname = 'Op\\tHub'\n", `Op\tHub`},
		{"comment after value", "[workspace]\nname = 'Operations' # city\n", "Operations"},
		{"hash inside literal", "[workspace]\nname = 'Op # Hub'\n", "Op # Hub"},
		{"hash inside basic", "[workspace]\nname = \"Op # Hub\"\n", "Op # Hub"},
		{"literal keeps tab", "[workspace]\nname = 'Op\tHub'\n", "Op\tHub"},
		{"literal rejects control", "[workspace]\nname = 'Op\rHub'\n", ""},
		{"literal rejects DEL", "[workspace]\nname = 'Op\x7fHub'\n", ""},
		{"basic rejects DEL", "[workspace]\nname = \"Op\x7fHub\"\n", ""},
		{"literal rejects invalid utf8", "[workspace]\nname = 'Op\xffHub'\n", ""},
		{"basic rejects invalid utf8", "[workspace]\nname = \"Op\xffHub\"\n", ""},
		{"other table", "[session]\nname = 'Operations'\n", ""},
		{"unquoted value", "[workspace]\nname = Operations\n", ""},
		{"unicode escape", "[workspace]\nname = \"Op\\u0041Hub\"\n", "OpAHub"},
		{"max scalar escape", "[workspace]\nname = \"Op\\U0010FFFFHub\"\n", "Op\U0010FFFFHub"},
		{"escape above max scalar", "[workspace]\nname = \"Op\\U00110000Hub\"\n", ""},
		{"surrogate escape", "[workspace]\nname = \"Op\\uD800Hub\"\n", ""},
		{"oversized escape", "[workspace]\nname = \"Op\\UFFFFFFFFHub\"\n", ""},
		{"truncated escape", "[workspace]\nname = \"Op\\u01\"\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.label, func(t *testing.T) {
			if got := workspaceName(tt.doc); got != tt.want {
				t.Errorf("workspaceName = %q, want %q", got, tt.want)
			}
		})
	}
}
