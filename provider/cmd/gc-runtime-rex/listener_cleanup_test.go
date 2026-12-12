package main

import (
	"os"
	"os/exec"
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
			script := filepath.Join(packDir, "doctor", "rex-listener", "cleanup.sh")
			want := "sh '" + strings.ReplaceAll(script, "'", `'\''`) + "'"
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

// TestListenerCleanupHintPreservesWhitespace proves the configured directory is
// named exactly as the runtime exported it. Trimming decides only whether the
// variable is blank; it must not rewrite the path the hint names.
func TestListenerCleanupHintPreservesWhitespace(t *testing.T) {
	t.Setenv("GC_REX_PACK_DIR", "")
	t.Setenv("GC_PACK_DIR", "/tmp/rex ")
	script := filepath.Join("/tmp/rex ", "doctor", "rex-listener", "cleanup.sh")
	want := "sh '" + strings.ReplaceAll(script, "'", `'\''`) + "'"
	if got := listenerCleanupHint(); got != want {
		t.Fatalf("listenerCleanupHint() = %q, want %q", got, want)
	}
}

// TestListenerCleanupHintTreatsWhitespaceOnlyAsUnset proves a blank-looking
// value still falls through to the provider's own fix form.
func TestListenerCleanupHintTreatsWhitespaceOnlyAsUnset(t *testing.T) {
	t.Setenv("GC_REX_PACK_DIR", "")
	t.Setenv("GC_PACK_DIR", " \t ")
	if got, want := listenerCleanupHint(), "gc-runtime-rex listener --doctor --fix"; got != want {
		t.Fatalf("listenerCleanupHint() = %q, want %q", got, want)
	}
}

// TestListenerCleanupHintQuotesPackPath proves the hint survives a pack root
// with a space and an embedded single quote: the shell must see the script path
// as one argument, not split it at the space.
func TestListenerCleanupHintQuotesPackPath(t *testing.T) {
	t.Setenv("GC_REX_PACK_DIR", "")
	t.Setenv("GC_PACK_DIR", "")
	packDir := filepath.Join(t.TempDir(), "rex pack's dir")
	scriptDir := filepath.Join(packDir, "doctor", "rex-listener")
	if err := os.MkdirAll(scriptDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(%q): %v", scriptDir, err)
	}
	script := filepath.Join(scriptDir, "cleanup.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf ran\n"), 0o755); err != nil {
		t.Fatalf("WriteFile(%q): %v", script, err)
	}
	t.Setenv("GC_REX_PACK_DIR", packDir)
	out, err := exec.Command("sh", "-c", listenerCleanupHint()).CombinedOutput()
	if err != nil {
		t.Fatalf("running the hint %q: %v (output %q)", listenerCleanupHint(), err, out)
	}
	if string(out) != "ran" {
		t.Fatalf("running the hint %q printed %q, want the cleanup script to run", listenerCleanupHint(), out)
	}
}
