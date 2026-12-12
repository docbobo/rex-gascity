package main

import (
	"errors"
	"os"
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
// the gated `gc doctor --fix`, which a stopped city's OK exit skips. It also
// keeps a best-effort provider name when the platform cannot resolve one.
func TestListenerCleanupHintFallsBackToProviderCommand(t *testing.T) {
	t.Setenv("GC_REX_PACK_DIR", "")
	t.Setenv("GC_PACK_DIR", "")
	stubExecutable(t, func() (string, error) { return "", errors.New("no executable") })
	got := listenerCleanupHint()
	if got != "gc-runtime-rex listener --doctor --fix" {
		t.Fatalf("listenerCleanupHint() = %q, want the provider fix form", got)
	}
	if strings.Contains(got, "gc doctor --fix") {
		t.Fatalf("hint still points at the gated gc doctor --fix: %q", got)
	}
}

// TestListenerCleanupHintQuotesTheRunningProvider proves the fallback is one
// pasteable shell word even when the executable's path has spaces and quotes.
func TestListenerCleanupHintQuotesTheRunningProvider(t *testing.T) {
	t.Setenv("GC_REX_PACK_DIR", "")
	t.Setenv("GC_PACK_DIR", "")
	exe := "/opt/rex build/it's/gc-runtime-rex"
	stubExecutable(t, func() (string, error) { return exe, nil })
	want := `'/opt/rex build/it'\''s/gc-runtime-rex' listener --doctor --fix`
	if got := listenerCleanupHint(); got != want {
		t.Fatalf("listenerCleanupHint() = %q, want %q", got, want)
	}
}

// stubExecutable replaces the executable resolver and restores it after the
// test, so the process-wide seam cannot leak into another case.
func stubExecutable(t *testing.T, fn func() (string, error)) {
	t.Helper()
	orig := executablePath
	executablePath = fn
	t.Cleanup(func() { executablePath = orig })
}

// TestListenerCleanupHintNamesTheRunningProvider proves the fallback names the
// executable that is running, not a bare name a shell without its directory on
// PATH cannot find.
func TestListenerCleanupHintNamesTheRunningProvider(t *testing.T) {
	t.Setenv("GC_REX_PACK_DIR", "")
	t.Setenv("GC_PACK_DIR", "")
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	want := "'" + exe + "' listener --doctor --fix"
	if got := listenerCleanupHint(); got != want {
		t.Fatalf("listenerCleanupHint() = %q, want the running executable %q", got, want)
	}
}
