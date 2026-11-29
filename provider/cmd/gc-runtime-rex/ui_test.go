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
