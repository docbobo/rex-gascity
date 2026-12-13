package main

import (
	"errors"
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

// TestListenerCleanupHintTreatsWhitespaceOnlyAsUnset proves a blank-looking
// value still falls through to the provider's own fix form.
func TestListenerCleanupHintTreatsWhitespaceOnlyAsUnset(t *testing.T) {
	t.Setenv("GC_REX_PACK_DIR", "")
	t.Setenv("GC_PACK_DIR", " \t ")
	exe := "/opt/rex/gc-runtime-rex"
	stubExecutable(t, func() (string, error) { return exe, nil })
	if got, want := listenerCleanupHint(), "'"+exe+"' listener --doctor --fix"; got != want {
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
	want := "'" + strings.ReplaceAll(exe, "'", `'\''`) + "' listener --doctor --fix"
	if got := listenerCleanupHint(); got != want {
		t.Fatalf("listenerCleanupHint() = %q, want the running executable %q", got, want)
	}
}
