package listenerstate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestReadFileAbsent covers REQ-010/R10: a city state dir with no listener
// subtree is "no listener", not an error.
func TestReadFileAbsent(t *testing.T) {
	dir := t.TempDir()

	st, ok, err := ReadFile(dir)
	if ok {
		t.Fatalf("ReadFile on an absent file returned ok=true, state %+v", st)
	}
	if err != nil {
		t.Fatalf("ReadFile on an absent file returned error %v", err)
	}
	if st.Schema != "" || st.BuildID != "" || st.Sessions != nil || st.Blocks != nil {
		t.Fatalf("ReadFile on an absent file returned state %+v", st)
	}
}

// TestReadFileRejected covers R5/R2 through the file seam: a torn document is
// not served as a partial state.
func TestReadFileRejected(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "listener"), 0o755); err != nil {
		t.Fatalf("mkdir listener: %v", err)
	}
	data := fixtureBytes(t)
	cut := len(data) / 2
	if err := os.WriteFile(Path(dir), data[:cut], 0o644); err != nil {
		t.Fatalf("write torn state: %v", err)
	}

	st, ok, err := ReadFile(dir)
	if ok {
		t.Fatalf("ReadFile on a torn file returned ok=true, state %+v", st)
	}
	if err == nil {
		t.Fatalf("ReadFile on a torn file returned no reason")
	}
	if st.Schema != "" || st.BuildID != "" || st.Sessions != nil || st.Blocks != nil {
		t.Fatalf("ReadFile on a torn file returned state %+v", st)
	}
}

// TestReadFileValid covers the served case through the file seam: a document
// the listener published is returned whole.
func TestReadFileValid(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "listener"), 0o755); err != nil {
		t.Fatalf("mkdir listener: %v", err)
	}
	if err := os.WriteFile(Of(dir).Path(), fixtureBytes(t), 0o644); err != nil {
		t.Fatalf("write state: %v", err)
	}

	st, ok, err := ReadFile(dir)
	if err != nil {
		t.Fatalf("ReadFile on a valid file returned error %v", err)
	}
	if !ok {
		t.Fatalf("ReadFile on a valid file returned ok=false")
	}
	if st.Schema != SchemaV2 {
		t.Fatalf("schema = %q, want %q", st.Schema, SchemaV2)
	}
}

// TestReadFileUnreadable covers the read-failure branch through the file seam:
// a failure other than absence is reported, wrapped with the document path.
func TestReadFileUnreadable(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(Path(dir), 0o755); err != nil {
		t.Fatalf("mkdir document path: %v", err)
	}

	st, ok, err := ReadFile(dir)
	if ok {
		t.Fatalf("ReadFile on an unreadable file returned ok=true, state %+v", st)
	}
	if err == nil {
		t.Fatalf("ReadFile on an unreadable file returned no error")
	}
	if want := "listenerstate: read " + Path(dir) + ":"; !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %q, want it to contain %q", err, want)
	}
}

// TestPath pins the one path the contract names and proves it delegates to
// the layout owner.
func TestPath(t *testing.T) {
	if got, want := Path("/state/city"), filepath.Join("/state/city", "listener", "state.json"); got != want {
		t.Fatalf("Path = %q, want %q", got, want)
	}
	if got, want := Path("/state/city"), Of("/state/city").Path(); got != want {
		t.Fatalf("Path = %q, want Of(stateDir).Path() = %q", got, want)
	}
}
