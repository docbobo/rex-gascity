package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestListenerCleanupHintNamesPackScript proves the dry-run hint points at the
// explicit cleanup entrypoint when the pack root is known, for either variable
// the runtime exports.
func TestListenerCleanupHintNamesPackScript(t *testing.T) {
	for _, env := range []string{"GC_REX_PACK_DIR", "GC_PACK_DIR"} {
		t.Run(env, func(t *testing.T) {
			t.Setenv("GC_REX_PACK_DIR", "")
			t.Setenv("GC_PACK_DIR", "")
			packDir := t.TempDir()
			t.Setenv(env, packDir)
			want := "sh " + filepath.Join(packDir, "doctor", "rex-listener", "cleanup.sh")
			if got := listenerCleanupHint(); got != want {
				t.Fatalf("listenerCleanupHint() = %q, want %q", got, want)
			}
		})
	}
}

// TestListenerCleanupHintFallsBackToProviderCommand proves the hint never names
// the gated `gc doctor --fix`, which a stopped city's OK exit skips.
func TestListenerCleanupHintFallsBackToProviderCommand(t *testing.T) {
	t.Setenv("GC_REX_PACK_DIR", "")
	t.Setenv("GC_PACK_DIR", "")
	got := listenerCleanupHint()
	if got != "gc-runtime-rex listener --doctor --fix" {
		t.Fatalf("listenerCleanupHint() = %q, want the provider fix form", got)
	}
	if strings.Contains(got, "gc doctor --fix") {
		t.Fatalf("hint still points at the gated gc doctor --fix: %q", got)
	}
}
