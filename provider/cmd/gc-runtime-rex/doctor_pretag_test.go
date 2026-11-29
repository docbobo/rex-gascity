package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/docbobo/rex-gascity/internal/provider"
	"github.com/docbobo/rex-gascity/internal/rex"
	"github.com/docbobo/rex-gascity/internal/rex/faketest"
)

// pretagCLI seeds a city that still carries every pre-tag form and returns the
// state dir's binding store plus a fake Rex server holding the matching live
// labels.
func pretagCLI(t *testing.T) (string, *faketest.Fake) {
	t.Helper()
	base := t.TempDir()
	t.Setenv("GC_REX_STATE_DIR", base)
	t.Setenv("GC_EXEC_CITY_NAME", "acme")
	t.Setenv("GC_CITY", "acme")
	dir := filepath.Join(base, "acme")
	rec := provider.Binding{
		Name:         "acme--worker",
		SessionID:    "session:x",
		SessionLabel: "gc:acme",
		WindowID:     "window:acme",
		BlockID:      "block:1",
		TabLabel:     "Rig: acme",
		PaneLabel:    "worker (acme--worker)",
	}
	if err := provider.NewFileStore(filepath.Join(dir, "bindings")).Write(rec.Name, rec); err != nil {
		t.Fatalf("seed record: %v", err)
	}
	fake := faketest.New()
	fake.Sessions = []rex.Session{{ID: "session:x", Label: "gc:acme"}}
	fake.Views = map[rex.SessionID]rex.SessionView{
		"session:x": {
			SessionID: "session:x",
			Label:     "gc:acme",
			Windows: []rex.Window{{
				ID:    "window:acme",
				Label: "Rig: acme",
				Blocks: []rex.Block{{
					ID:    "block:1",
					Label: "worker (acme--worker)",
				}},
			}},
		},
	}
	return dir, fake
}

// TestDoctorPretagLabels drives the CLI seam the pack scripts call: the flag
// and row name parse, a pre-tag city warns (exit 1) without being changed, the
// fix converts it (exit 0), a second run is clean, and a misuse is exit 2.
func TestDoctorPretagLabels(t *testing.T) {
	dir, fake := pretagCLI(t)
	store := provider.NewFileStore(filepath.Join(dir, "bindings"))
	d := deps{newClient: func() rex.Client { return fake }}

	run := func(args ...string) (int, string, string) {
		t.Helper()
		var out, errb bytes.Buffer
		code := runDoctor(context.Background(), args, &out, &errb, d)
		return code, out.String(), errb.String()
	}

	code, out, errOut := run("--check", "pretag-labels")
	if code != exitFail {
		t.Fatalf("check exit = %d, want %d\nstdout:\n%s\nstderr:\n%s", code, exitFail, out, errOut)
	}
	if !strings.Contains(out, "pre-tag labels remain") || !strings.Contains(out, "run `gc doctor --fix`") {
		t.Errorf("check stdout does not report the pending conversion:\n%s", out)
	}
	if rec, ok, err := store.Read("acme--worker"); err != nil {
		t.Fatalf("read record after check: %v", err)
	} else if !ok {
		t.Fatal("check dropped the record")
	} else if rec.SessionLabel != "gc:acme" || rec.TabLabel != "Rig: acme" {
		t.Errorf("check changed the record: %+v", rec)
	}

	code, out, errOut = run("--fix", "pretag-labels")
	if code != exitOK {
		t.Fatalf("fix exit = %d, want %d\nstdout:\n%s\nstderr:\n%s", code, exitOK, out, errOut)
	}
	if !strings.Contains(out, "converted the pre-tag labels") {
		t.Errorf("fix stdout does not report the conversion:\n%s", out)
	}
	rec, ok, err := store.Read("acme--worker")
	if err != nil {
		t.Fatalf("read record after fix: %v", err)
	}
	if !ok {
		t.Fatal("fix dropped the record")
	}
	if rec.SessionLabel != "[city] acme" || rec.TabLabel != "[rig] acme" || rec.PaneLabel != "[worker] (acme--worker)" {
		t.Errorf("fix left the record pre-tag: %+v", rec)
	}
	if got := fake.Sessions[0].Label; got != "[city] acme" {
		t.Errorf("live session label = %q, want %q", got, "[city] acme")
	}

	code, out, errOut = run("--check", "pretag-labels")
	if code != exitOK {
		t.Fatalf("second check exit = %d, want %d\nstdout:\n%s\nstderr:\n%s", code, exitOK, out, errOut)
	}
	if !strings.Contains(out, "no pre-tag labels or state directories remain") {
		t.Errorf("second check stdout:\n%s", out)
	}

	for _, args := range [][]string{{"--check", "other"}, {"pretag-labels"}, {"--fix"}, {"--check", "pretag-labels", "extra"}} {
		code, _, _ = run(args...)
		if code != exitUnknown {
			t.Errorf("run%v exit = %d, want %d", args, code, exitUnknown)
		}
	}
}

// TestDoctorPretagLabelsUnpinnedCity pins the real doctor path: a pack check
// script runs without gc's per-op city env, so the provider's city falls back
// to "default". The conversion must still name the city from the pre-tag
// labels it finds, not rewrite the session and records to "[city] default".
func TestDoctorPretagLabelsUnpinnedCity(t *testing.T) {
	base := t.TempDir()
	t.Setenv("GC_REX_STATE_DIR", base)
	t.Setenv("GC_EXEC_CITY_NAME", "")
	t.Setenv("GC_REX_CITY", "")
	t.Setenv("GC_CITY", "")
	t.Setenv("GC_CITY_PATH", "")
	dir := filepath.Join(base, "default")
	rec := provider.Binding{
		Name:         "acme--worker",
		SessionID:    "session:x",
		SessionLabel: "[city] Shady_Sands",
		WindowID:     "window:acme",
		BlockID:      "block:1",
		TabLabel:     "[rig] acme",
		PaneLabel:    "[worker] (acme--worker)",
	}
	store := provider.NewFileStore(filepath.Join(dir, "bindings"))
	if err := store.Write(rec.Name, rec); err != nil {
		t.Fatalf("seed record: %v", err)
	}
	fake := faketest.New()
	fake.Sessions = []rex.Session{{ID: "session:x", Label: "gc:Shady_Sands"}}
	fake.Views = map[rex.SessionID]rex.SessionView{
		"session:x": {
			SessionID: "session:x",
			Label:     "gc:Shady_Sands",
			Windows: []rex.Window{{
				ID:    "window:acme",
				Label: "[rig] acme",
				Blocks: []rex.Block{{
					ID:    "block:1",
					Label: "[worker] (acme--worker)",
				}},
			}},
		},
	}
	d := deps{newClient: func() rex.Client { return fake }}

	var out, errb bytes.Buffer
	if code := runDoctor(context.Background(), []string{"--check", "pretag-labels"}, &out, &errb, d); code != exitFail {
		t.Fatalf("check exit = %d, want %d\nstdout:\n%s\nstderr:\n%s", code, exitFail, out.String(), errb.String())
	}
	if !strings.Contains(out.String(), "session label: session:x") {
		t.Errorf("check does not report the live session:\n%s", out.String())
	}
	if strings.Contains(out.String(), "[city] default") || strings.Contains(out.String(), "binding record:") {
		t.Errorf("check names the wrong city or rewrites an already-tagged record:\n%s", out.String())
	}

	out.Reset()
	if code := runDoctor(context.Background(), []string{"--fix", "pretag-labels"}, &out, &errb, d); code != exitOK {
		t.Fatalf("fix exit = %d, want %d\nstdout:\n%s\nstderr:\n%s", code, exitOK, out.String(), errb.String())
	}
	if got := fake.Sessions[0].Label; got != "[city] Shady_Sands" {
		t.Errorf("live session label = %q, want [city] Shady_Sands", got)
	}
	if got, ok, err := store.Read(rec.Name); err != nil || !ok || got.SessionLabel != "[city] Shady_Sands" {
		t.Errorf("record = %+v ok=%v err=%v, want [city] Shady_Sands", got, ok, err)
	}
}
