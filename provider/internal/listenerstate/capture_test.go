package listenerstate

import (
	"os"
	"testing"
)

// TestCapturedDocument parses the document pack/tests/listener-script.lua
// actually published, not just the committed fixture. The driver captures the
// document after its process-projection assertions, so this guard catches a
// writer that emits a shape the fixture describes but Parse rejects.
func TestCapturedDocument(t *testing.T) {
	path := os.Getenv("GC_LISTENER_CAPTURE")
	if path == "" {
		t.Skip("GC_LISTENER_CAPTURE is not set")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read captured document %s: %v", path, err)
	}
	st, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse captured listener document: %v", err)
	}
	if len(st.Blocks) != 3 {
		t.Fatalf("captured document has %d blocks, want 3", len(st.Blocks))
	}
}
