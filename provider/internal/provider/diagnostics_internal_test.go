package provider

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/docbobo/rex-gascity/internal/rex/faketest"
)

// The shared writer owns the suffix join and the name sanitize, so every
// artifact keeps the byte-identical filename it had before the refactor.
func TestDiagnosticWritesEachArtifactName(t *testing.T) {
	tests := []struct {
		name   string
		suffix string
	}{
		{"drain", ".json"},
		{"nudge unconfirmed", "-nudge-unconfirmed.json"},
		{"nudge draft gate", "-nudge-draft-gate.json"},
		{"startup timing", "-startup-timing.json"},
	}
	payload := struct {
		Field string `json:"field"`
	}{Field: "value"}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			state := t.TempDir()
			p := New("acme", faketest.New(), WithNamespace(NewNamespaceForDirs(state)))

			p.diagnostic(Binding{Name: "Indigo:dog-1"}, tt.suffix, payload)

			dir := filepath.Join(state, "diagnostics")
			want := filepath.Join(dir, "Indigo_dog-1"+tt.suffix)
			if _, err := os.Stat(want); err != nil {
				t.Fatalf("diagnostic %q missing: %v", want, err)
			}
			unsanitized := filepath.Join(dir, "Indigo:dog-1"+tt.suffix)
			if _, err := os.Stat(unsanitized); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("unsanitized path %q exists or stat failed with %v, want fs.ErrNotExist", unsanitized, err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatalf("read diagnostics dir: %v", err)
			}
			if len(entries) != 1 {
				t.Fatalf("diagnostics dir holds %d entries, want exactly one: %v", len(entries), entries)
			}
		})
	}
}

// An empty canonical dir writes nothing for any caller, not just the shared
// writer: each caller's own condition must not bypass the check or fall back
// to a relative path.
func TestDiagnosticEmptyCanonicalDirWritesNothing(t *testing.T) {
	t.Chdir(t.TempDir())
	p := New("acme", faketest.New(), WithRunner(fakeGit(0)))
	if got := p.ns.CanonicalDir(); got != "" {
		t.Fatalf("CanonicalDir() = %q, want empty", got)
	}
	b := Binding{Name: "Indigo:dog-1", WorkDir: t.TempDir()}

	assertNoDiagnostics := func(t *testing.T, after string) {
		t.Helper()
		if _, err := os.Stat("diagnostics"); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("diagnostics dir exists after %s, want none", after)
		}
	}

	p.writeDrainDiagnostic(context.Background(), b)
	assertNoDiagnostics(t, "writeDrainDiagnostic")

	p.writeNudgeDiagnostic(b, "hello", NudgeReport{State: "idle"})
	assertNoDiagnostics(t, "writeNudgeDiagnostic")

	p.recordDraftGate(b, "unreadable screen")
	assertNoDiagnostics(t, "recordDraftGate")

	p.writeStartupTimingDiagnostic(b, startupTiming{})
	assertNoDiagnostics(t, "writeStartupTimingDiagnostic")
}

// A failed write is swallowed: diagnostics are best effort and never change
// the start, delivery or stop result.
func TestDiagnosticIgnoresWriteError(t *testing.T) {
	state := t.TempDir()
	blocker := filepath.Join(state, "diagnostics")
	if err := os.WriteFile(blocker, []byte("not a dir"), 0o644); err != nil {
		t.Fatalf("create blocking file: %v", err)
	}
	p := New("acme", faketest.New(), WithNamespace(NewNamespaceForDirs(state)))

	p.diagnostic(Binding{Name: "Indigo:dog-1"}, ".json", struct{}{})

	info, err := os.Stat(blocker)
	if err != nil {
		t.Fatalf("stat blocking file after diagnostic: %v", err)
	}
	if info.IsDir() {
		t.Fatalf("%q became a directory, want the write to have failed and been swallowed", blocker)
	}
}
