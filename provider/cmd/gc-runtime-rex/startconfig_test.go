package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/docbobo/rex-gascity/internal/provider"
)

// TestStartPersistsProcessNamesAsIdentity pins GCREX-107 with the switch
// retired (GCREX-111): a start's process_names reach the metadata sidecar as
// GT_PROCESS_NAMES, the value observe.v1's liveness reads from the box's own
// record. gc sends the names as a start-config field, not in env, on a
// non-fresh start (gc v1.5.1 internal/runtime/exec/json.go:32).
func TestStartPersistsProcessNamesAsIdentity(t *testing.T) {
	h, _ := newHarness(t)
	h.must(`{"command":"sleep 300","process_names":["pi"," node ",""]}`, "start", dog)
	r := h.must("", "get-meta", dog, "GT_PROCESS_NAMES")
	if r.stdout != "pi,node" {
		t.Errorf("GT_PROCESS_NAMES = %q, want %q", r.stdout, "pi,node")
	}
}

// TestStartEnvProcessNamesWinOverTheConfigField keeps gc's fresh-start contract:
// when env already carries GT_PROCESS_NAMES, the start-config field must not
// replace it (gc v1.5.1 internal/runtime/exec/observe.go:355-362).
func TestStartEnvProcessNamesWinOverTheConfigField(t *testing.T) {
	h, _ := newHarness(t)
	h.must(`{"command":"sleep 300","process_names":["pi"],"env":{"GT_PROCESS_NAMES":"from-env"}}`, "start", dog)
	r := h.must("", "get-meta", dog, "GT_PROCESS_NAMES")
	if r.stdout != "from-env" {
		t.Errorf("GT_PROCESS_NAMES = %q, want from-env", r.stdout)
	}
}

// TestStartRunsSessionSetupAndWarnsSessionLive pins GCREX-56 AC2 through the
// dispatcher: session_setup runs, and a non-empty session_live writes its
// SESSION_LIVE_SKIPPED warning to stderr on an otherwise successful start.
func TestStartRunsSessionSetupAndWarnsSessionLive(t *testing.T) {
	h, _ := newHarness(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "setup.txt")
	cfg := fmt.Sprintf(`{"command":"sleep 300","work_dir":%q,"session_setup":["printf done > %s"],"session_live":["set -g status"]}`, dir, out)
	r := h.must(cfg, "start", dog)
	if r.stdout != "" {
		t.Errorf("start stdout = %q, want empty", r.stdout)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("session_setup did not run: %v", err)
	}
	if strings.TrimSpace(string(data)) != "done" {
		t.Errorf("session_setup output = %q, want done", data)
	}
	if !strings.Contains(r.stderr, "session_live is not applied") {
		t.Errorf("stderr = %q, want the SESSION_LIVE_SKIPPED warning", r.stderr)
	}
}

// TestStartStagesOverlayDirThroughDispatcher pins GCREX-56 AC2 end to end: an
// overlay_dir's per-provider subtree reaches the work dir before the launch.
func TestStartStagesOverlayDirThroughDispatcher(t *testing.T) {
	h, _ := newHarness(t)
	overlay := t.TempDir()
	if err := os.MkdirAll(filepath.Join(overlay, "per-provider", "pi"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(overlay, "per-provider", "pi", "hook.js"), []byte("override"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	workDir := filepath.Join(t.TempDir(), "work")
	cfg := fmt.Sprintf(`{"command":"sleep 300","work_dir":%q,"env":{"GC_PROVIDER":"pi"},"overlay_dir":%q}`, workDir, overlay)
	h.must(cfg, "start", dog)
	data, err := os.ReadFile(filepath.Join(workDir, "hook.js"))
	if err != nil {
		t.Fatalf("per-provider overlay not staged: %v", err)
	}
	if string(data) != "override" {
		t.Errorf("staged override = %q, want override", data)
	}
}

// startConfigParityFixture sets every startConfig field to a non-zero value,
// so a field dropped between the stdin JSON and the provider call shows up as
// a zero provider.Config field.
const startConfigParityFixture = `{
	"work_dir": "/tmp/parity-wd",
	"command": "sleep 300",
	"env": {"K": "V"},
	"process_names": ["pi"],
	"pre_start": ["true"],
	"nudge": "hello",
	"lifecycle": "one_shot",
	"pack_overlay_dirs": ["/tmp/parity-pack"],
	"session_setup": ["true"],
	"session_setup_script": "true",
	"session_live": ["set -g status"],
	"overlay_dir": "/tmp/parity-overlay",
	"copy_files": [{"src": "/tmp/parity-a", "rel_dst": "b"}],
	"fresh_only": true,
	"ready_prompt_prefix": "READY",
	"ready_delay_ms": 250
}`

// startConfigAllowlist are the startConfig fields that deliberately have no
// provider.Config field of the same name: process_names feeds seedProcessNames
// (it becomes env GT_PROCESS_NAMES), and command becomes Argv through
// launch.CommandArgv.
var startConfigAllowlist = map[string]bool{
	"process_names": true,
	"command":       true,
}

// TestStartConfigParity proves startConfig and provider.Config stay in sync
// (REQ-004). It runs opStart with a fully populated start config and checks
// both directions: every provider.Config field is non-zero, and every
// startConfig field reaches a provider.Config field unless it is on the
// allowlist. A new field on either side fails with its name.
func TestStartConfigParity(t *testing.T) {
	rec := &recordingProvider{}
	if err := opStart(context.Background(), rec, []string{"s"}, strings.NewReader(startConfigParityFixture), io.Discard); err != nil {
		t.Fatalf("opStart: %v", err)
	}
	if len(rec.calls) != 1 || rec.calls[0].method != "StartNew" {
		t.Fatalf("recorded calls = %q, want one StartNew call", rec.methods())
	}
	cfg, ok := rec.calls[0].args[1].(provider.Config)
	if !ok {
		t.Fatalf("StartNew config argument is %T, want provider.Config", rec.calls[0].args[1])
	}

	pv := reflect.ValueOf(cfg)
	reached := make(map[string]bool, pv.NumField())
	for i := 0; i < pv.NumField(); i++ {
		name := pv.Type().Field(i).Name
		reached[name] = true
		if pv.Field(i).IsZero() {
			t.Errorf("provider.Config.%s is zero: startConfig has no source for it", name)
		}
	}

	st := reflect.TypeOf(startConfig{})
	for i := 0; i < st.NumField(); i++ {
		f := st.Field(i)
		tag := strings.Split(f.Tag.Get("json"), ",")[0]
		if startConfigAllowlist[tag] {
			continue
		}
		if !reached[f.Name] {
			t.Errorf("startConfig.%s (json %q) reaches no provider.Config field", f.Name, tag)
		}
	}
}

// TestStartPayloadTabRuleTemplateValues decodes a real gc start payload and
// proves the GC_TEMPLATE values gc sends for a crew session and a pool session
// match city tab rules (REQ-015). The template values are those observed in
// this city's live sessions: rex-gascity/gc.implementation-worker (crew) and
// bd.dog (pool).
func TestStartPayloadTabRuleTemplateValues(t *testing.T) {
	t.Setenv("GC_EXEC_CITY_PATH", "")
	city := t.TempDir()
	rules := "[[tab_rule]]\nmatch.env.GC_TEMPLATE = '^rex-gascity/gc[.]implementation-worker$'\ntab = 'crew'\n" +
		"[[tab_rule]]\nmatch.env.GC_TEMPLATE = '^bd[.]dog$'\ntab = 'pool'\n"
	if err := os.WriteFile(filepath.Join(city, "rex.toml"), []byte(rules), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		env     string
		wantTab string
	}{
		{
			name:    "rex-gascity--gc.implementation-worker-3",
			wantTab: "crew",
			env: fmt.Sprintf(`{
				"GC_RIG": "rex-gascity",
				"GC_TEMPLATE": "rex-gascity/gc.implementation-worker",
				"GC_ALIAS": "rex-gascity/gc.implementation-worker",
				"GC_AGENT": "rex-gascity/gc.implementation-worker",
				"GC_SESSION_NAME": "rex-gascity--gc.implementation-worker-3",
				"GC_SESSION_ID": "mc-wisp-crew",
				"GC_CITY_PATH": %q
			}`, city),
		},
		{
			name:    "bd.dog-1",
			wantTab: "pool",
			env: fmt.Sprintf(`{
				"GC_RIG": "",
				"GC_TEMPLATE": "bd.dog",
				"GC_ALIAS": "",
				"GC_AGENT": "mc-wisp-pool",
				"GC_SESSION_NAME": "bd.dog-1",
				"GC_SESSION_ID": "mc-wisp-pool",
				"GC_CITY_PATH": %q
			}`, city),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, fake := newHarness(t)
			payload := fmt.Sprintf(`{"command":"sleep 300","env":%s}`, tt.env)
			h.must(payload, "start", tt.name)
			if len(fake.CreatedWindows) != 1 {
				t.Fatalf("created windows = %d, want 1", len(fake.CreatedWindows))
			}
			if got := fake.CreatedWindows[0].Label; got != tt.wantTab {
				t.Errorf("started tab = %q, want %q", got, tt.wantTab)
			}
		})
	}
}
