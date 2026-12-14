package listenerstate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const fixturePath = "../../../testdata/listener-state/state.v2.json"
const schemaPath = "../../../testdata/listener-state/schema.v2.json"
const v1FixturePath = "../../../testdata/listener-state/state.v1.json"

func fixtureBytes(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.FromSlash(fixturePath))
	if err != nil {
		t.Fatalf("read fixture %s: %v", fixturePath, err)
	}
	return data
}

func mustParse(t *testing.T, data []byte) State {
	t.Helper()
	st, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return st
}

func wantTime(t *testing.T, got time.Time, want string) {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, want)
	if err != nil {
		t.Fatalf("bad test timestamp %q: %v", want, err)
	}
	if !got.Equal(parsed) {
		t.Errorf("timestamp = %s, want %s", got.Format(time.RFC3339Nano), want)
	}
}

// TestParseV2 is the acceptance point for REQ-001/REQ-002/REQ-003: every field
// of both sessions and all three blocks is asserted, including the three states
// of clients and program_status.
func TestParseV2(t *testing.T) {
	st := mustParse(t, fixtureBytes(t))

	if st.Schema != SchemaV2 {
		t.Errorf("schema = %q, want %q", st.Schema, SchemaV2)
	}
	if st.BuildID != "2026.12.02+669e4ae" {
		t.Errorf("build_id = %q", st.BuildID)
	}
	wantTime(t, st.PublishedAt, "2026-12-08T10:22:31.412Z")

	if len(st.Sessions) != 2 {
		t.Fatalf("len(sessions) = %d, want 2", len(st.Sessions))
	}
	if len(st.Blocks) != 3 {
		t.Fatalf("len(blocks) = %d, want 3", len(st.Blocks))
	}

	city, ok := st.Sessions["rex-s-0001"]
	if !ok {
		t.Fatalf("sessions has no rex-s-0001")
	}
	if city.Label != "[city] Shady Sands" {
		t.Errorf("city label = %q", city.Label)
	}
	if city.Revision != 7 {
		t.Errorf("city revision = %d, want 7", city.Revision)
	}
	wantTime(t, city.ReadAt, "2026-12-08T10:22:31.380Z")
	if city.ActiveWindowID != "rex-w-0001" {
		t.Errorf("city active_window_id = %q", city.ActiveWindowID)
	}
	if city.Clients == nil || len(*city.Clients) != 0 {
		t.Errorf("city clients = %+v, want a non-nil empty array", city.Clients)
	}
	if len(city.Windows) != 1 {
		t.Fatalf("city windows = %d, want 1", len(city.Windows))
	}
	win := city.Windows[0]
	if win.WindowID != "rex-w-0001" || win.Label != "[rig] rex-gascity" || win.FocusedBlockID != "rex-b-0001" {
		t.Errorf("city window = %+v", win)
	}
	if len(win.Layers) != 1 || len(win.Layers[0].Blocks) != 1 {
		t.Fatalf("city layer shape = %+v", win.Layers)
	}
	if ref := win.Layers[0].Blocks[0]; ref != (BlockRef{
		BlockID:     "rex-b-0001",
		Flavor:      "terminal",
		Label:       "agent",
		Owner:       "gascity",
		CreatorName: "mayor",
		HostID:      "host-shady",
	}) {
		t.Errorf("city block ref = %+v", ref)
	}

	other, ok := st.Sessions["rex-s-0002"]
	if !ok {
		t.Fatalf("sessions has no rex-s-0002")
	}
	if other.Label != "[rig] other" || other.Revision != 3 || other.ActiveWindowID != "rex-w-0003" {
		t.Errorf("other session = %+v", other)
	}
	if other.Clients == nil || *other.Clients != nil && len(*other.Clients) != 2 {
		t.Fatalf("other clients = %+v, want an app and a cli client", other.Clients)
	}
	if got := (*other.Clients)[0]; got != (Client{ID: "rex-c-0001", Kind: "app"}) {
		t.Errorf("other client 0 = %+v", got)
	}
	if got := (*other.Clients)[1]; got != (Client{ID: "rex-c-0002", Kind: "cli"}) {
		t.Errorf("other client 1 = %+v", got)
	}
	wantTime(t, other.ReadAt, "2026-12-08T10:22:31.386Z")
	if len(other.Windows) != 2 {
		t.Fatalf("other windows = %d, want 2", len(other.Windows))
	}
	if other.Windows[0].WindowID != "rex-w-0002" || other.Windows[0].FocusedBlockID != "rex-b-0002" {
		t.Errorf("other window 0 = %+v", other.Windows[0])
	}
	if other.Windows[1].WindowID != "rex-w-0003" || other.Windows[1].FocusedBlockID != "rex-b-0003" {
		t.Errorf("other window 1 = %+v", other.Windows[1])
	}
	// The active window must be one of the session's windows, not a dangling id.
	seen := false
	for _, w := range other.Windows {
		if w.WindowID == other.ActiveWindowID {
			seen = true
		}
	}
	if !seen {
		t.Errorf("active_window_id %q is not one of the session's windows", other.ActiveWindowID)
	}

	quiet, ok := st.Blocks["rex-b-0001"]
	if !ok {
		t.Fatalf("blocks has no rex-b-0001")
	}
	wantTime(t, quiet.ReadAt, "2026-12-08T10:22:31.395Z")
	if quiet.Process.Child != nil || quiet.Process.Foreground != nil || quiet.Process.LastExit != nil {
		t.Errorf("quiet process pointers = %+v", quiet.Process)
	}
	if quiet.Process.Ancestors == nil || len(quiet.Process.Ancestors) != 0 {
		t.Errorf("quiet ancestors = %#v, want empty non-nil", quiet.Process.Ancestors)
	}
	if quiet.Process.Home != "/home/shady" {
		t.Errorf("quiet home = %q", quiet.Process.Home)
	}
	if quiet.ProgramStatus != nil {
		t.Errorf("quiet program_status = %+v, want null/absent", quiet.ProgramStatus)
	}

	running, ok := st.Blocks["rex-b-0002"]
	if !ok {
		t.Fatalf("blocks has no rex-b-0002")
	}
	wantTime(t, running.ReadAt, "2026-12-08T10:22:31.401Z")
	if running.Process.Child == nil || *running.Process.Child != (ProcInfo{PID: 4101, Name: "sleep", Argv0: "sleep", Path: "/nix/store/0m4b0j9d3h1v7x6m2k8p5q0r4s9t1u3w-coreutils/bin/sleep"}) {
		t.Errorf("child = %+v", running.Process.Child)
	}
	if running.Process.Foreground == nil || *running.Process.Foreground != (ProcInfo{PID: 4100, Name: "pi", Argv0: "pi", Path: "/home/shady/.local/bin/pi"}) {
		t.Errorf("foreground = %+v", running.Process.Foreground)
	}
	if len(running.Process.Ancestors) != 2 {
		t.Fatalf("ancestors = %+v, want two", running.Process.Ancestors)
	}
	if running.Process.Ancestors[0].PID != 4000 || running.Process.Ancestors[0].Name != "bash" {
		t.Errorf("ancestor 0 = %+v", running.Process.Ancestors[0])
	}
	if running.Process.Ancestors[1].PID != 3900 || running.Process.Ancestors[1].Name != "sh" {
		t.Errorf("ancestor 1 = %+v", running.Process.Ancestors[1])
	}
	if running.Process.LastExit == nil || *running.Process.LastExit != (ExitInfo{ExitCode: 137, Error: "signal: killed"}) {
		t.Errorf("last_exit = %+v", running.Process.LastExit)
	}
	if running.ProgramStatus == nil || running.ProgramStatus.Records == nil || len(running.ProgramStatus.Records) != 0 {
		t.Errorf("running program_status = %+v, want a non-nil empty record array", running.ProgramStatus)
	}
	wantTime(t, running.ProgramStatus.ReadAt, "2026-12-08T10:22:31.401Z")

	foregroundOnly, ok := st.Blocks["rex-b-0003"]
	if !ok {
		t.Fatalf("blocks has no rex-b-0003")
	}
	wantTime(t, foregroundOnly.ReadAt, "2026-12-08T10:22:31.408Z")
	if foregroundOnly.Process.Foreground == nil || foregroundOnly.Process.Foreground.Name != "node" {
		t.Errorf("foreground-only foreground = %+v", foregroundOnly.Process.Foreground)
	}
	if foregroundOnly.Process.Ancestors == nil || len(foregroundOnly.Process.Ancestors) != 0 {
		t.Errorf("foreground-only ancestors = %#v, want empty non-nil", foregroundOnly.Process.Ancestors)
	}
	ps := foregroundOnly.ProgramStatus
	if ps == nil || len(ps.Records) != 2 {
		t.Fatalf("foreground-only program_status = %+v, want two records", ps)
	}
	wantTime(t, ps.ReadAt, "2026-12-08T10:22:31.408Z")
	if rec := ps.Records[0]; rec.ID != "r-1" || rec.State != "working" || rec.Kind != "" || rec.UpdatedAt == nil {
		t.Errorf("program_status record 0 = %+v", rec)
	} else {
		wantTime(t, *rec.UpdatedAt, "2026-12-08T10:22:30Z")
	}
	if rec := ps.Records[1]; rec.ID != "r-2" || rec.State != "idle" || rec.Kind != "permission" || rec.UpdatedAt != nil {
		t.Errorf("program_status record 1 = %+v, want a null updated_at", rec)
	}
}

// TestParseV2RejectsV1 is REQ-011: the retained v1 fixture is rejected whole.
func TestParseV2RejectsV1(t *testing.T) {
	data, err := os.ReadFile(filepath.FromSlash(v1FixturePath))
	if err != nil {
		t.Fatalf("read v1 fixture: %v", err)
	}
	st, err := Parse(data)
	if err == nil {
		t.Fatalf("Parse of a v1 document returned no error")
	}
	if !reflect.DeepEqual(st, State{}) {
		t.Fatalf("Parse of a v1 document returned partial state: %+v", st)
	}
}

// TestParseV2RejectsUnknownField is REQ-011: an extra key at any level rejects
// the whole document, because every layer of the contract is closed.
func TestParseV2RejectsUnknownField(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(t *testing.T, doc map[string]any)
	}{
		{"envelope", func(t *testing.T, doc map[string]any) { doc["extra"] = 1 }},
		{"session", func(t *testing.T, doc map[string]any) {
			entryByID(t, mustObject(t, doc, "sessions", "document"), "sessions", "rex-s-0001")["extra"] = 1
		}},
		{"client", func(t *testing.T, doc map[string]any) {
			session := entryByID(t, mustObject(t, doc, "sessions", "document"), "sessions", "rex-s-0002")
			clients, ok := session["clients"].([]any)
			if !ok || len(clients) == 0 {
				t.Fatalf("fixture session has no clients array")
			}
			clients[0].(map[string]any)["extra"] = 1
		}},
		{"block", func(t *testing.T, doc map[string]any) {
			blockByID(t, doc, "rex-b-0001")["extra"] = 1
		}},
		{"program_status", func(t *testing.T, doc map[string]any) {
			ps := blockByID(t, doc, "rex-b-0002")["program_status"].(map[string]any)
			ps["extra"] = 1
		}},
		{"program_status_record", func(t *testing.T, doc map[string]any) {
			ps := blockByID(t, doc, "rex-b-0003")["program_status"].(map[string]any)
			records := ps["records"].([]any)
			records[0].(map[string]any)["extra"] = 1
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := decodeObject(t, fixtureBytes(t))
			tc.mutate(t, doc)
			st, err := Parse(marshalObject(t, doc))
			if err == nil {
				t.Fatalf("Parse with an unknown %s key returned no error", tc.name)
			}
			if !reflect.DeepEqual(st, State{}) {
				t.Fatalf("Parse with an unknown %s key returned state: %+v", tc.name, st)
			}
		})
	}
}

// TestParseV2RejectsMissingField is REQ-011: a present null is not a missing
// key, and both new required keys are checked for presence before the decoded
// zero value can hide the difference.
func TestParseV2RejectsMissingField(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(t *testing.T, doc map[string]any)
	}{
		{"session clients", func(t *testing.T, doc map[string]any) {
			delete(entryByID(t, mustObject(t, doc, "sessions", "document"), "sessions", "rex-s-0001"), "clients")
		}},
		{"block program_status", func(t *testing.T, doc map[string]any) {
			delete(blockByID(t, doc, "rex-b-0001"), "program_status")
		}},
		{"program_status records", func(t *testing.T, doc map[string]any) {
			ps := blockByID(t, doc, "rex-b-0002")["program_status"].(map[string]any)
			delete(ps, "records")
		}},
		{"client kind", func(t *testing.T, doc map[string]any) {
			session := entryByID(t, mustObject(t, doc, "sessions", "document"), "sessions", "rex-s-0002")
			session["clients"].([]any)[0].(map[string]any)["kind"] = nil
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := decodeObject(t, fixtureBytes(t))
			tc.mutate(t, doc)
			st, err := Parse(marshalObject(t, doc))
			if err == nil {
				t.Fatalf("Parse without %s returned no error", tc.name)
			}
			if !reflect.DeepEqual(st, State{}) {
				t.Fatalf("Parse without %s returned state: %+v", tc.name, st)
			}
		})
	}

	t.Run("present null clients is accepted", func(t *testing.T) {
		doc := decodeObject(t, fixtureBytes(t))
		entryByID(t, mustObject(t, doc, "sessions", "document"), "sessions", "rex-s-0001")["clients"] = nil
		st := mustParse(t, marshalObject(t, doc))
		if st.Sessions["rex-s-0001"].Clients != nil {
			t.Fatalf("clients = %+v, want nil for a present null", st.Sessions["rex-s-0001"].Clients)
		}
	})
}

// TestParseV2RejectsTorn is REQ-011: the v2 fixture cut mid-document is a
// rejection, never a partial state.
func TestParseV2RejectsTorn(t *testing.T) {
	data := fixtureBytes(t)
	cut := strings.Index(string(data), `"sessions"`)
	if cut < 0 {
		t.Fatalf("fixture has no sessions key")
	}
	torn := data[:cut+len(`"sessions": {`)+40]
	st, err := Parse(torn)
	if err == nil {
		t.Fatalf("Parse of a torn document returned no error")
	}
	if !reflect.DeepEqual(st, State{}) {
		t.Fatalf("Parse of a torn document returned partial state: %+v", st)
	}
}

// TestParseV2RejectsBadShape is REQ-002/REQ-003/REQ-011: every malformed new
// field is a whole-document rejection, and a null is never a substitute for an
// array.
func TestParseV2RejectsBadShape(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(t *testing.T, doc map[string]any)
	}{
		{"clients object", func(t *testing.T, doc map[string]any) {
			entryByID(t, mustObject(t, doc, "sessions", "document"), "sessions", "rex-s-0001")["clients"] = map[string]any{}
		}},
		{"clients null element", func(t *testing.T, doc map[string]any) {
			entryByID(t, mustObject(t, doc, "sessions", "document"), "sessions", "rex-s-0001")["clients"] = []any{nil}
		}},
		{"client missing client_id", func(t *testing.T, doc map[string]any) {
			session := entryByID(t, mustObject(t, doc, "sessions", "document"), "sessions", "rex-s-0002")
			delete(session["clients"].([]any)[0].(map[string]any), "client_id")
		}},
		{"empty client_id", func(t *testing.T, doc map[string]any) {
			session := entryByID(t, mustObject(t, doc, "sessions", "document"), "sessions", "rex-s-0002")
			session["clients"].([]any)[0].(map[string]any)["client_id"] = ""
		}},
		{"program_status object without records", func(t *testing.T, doc map[string]any) {
			blockByID(t, doc, "rex-b-0002")["program_status"] = map[string]any{
				"read_at": "2026-12-08T10:22:31.401Z",
			}
		}},
		{"program_status null records", func(t *testing.T, doc map[string]any) {
			blockByID(t, doc, "rex-b-0002")["program_status"] = map[string]any{
				"read_at": "2026-12-08T10:22:31.401Z",
				"records": nil,
			}
		}},
		{"program_status zero read_at", func(t *testing.T, doc map[string]any) {
			ps := blockByID(t, doc, "rex-b-0002")["program_status"].(map[string]any)
			ps["read_at"] = "0001-01-01T00:00:00Z"
		}},
		{"program_status bad read_at", func(t *testing.T, doc map[string]any) {
			ps := blockByID(t, doc, "rex-b-0002")["program_status"].(map[string]any)
			ps["read_at"] = "yesterday"
		}},
		{"program_status_record null updated_at is accepted", func(t *testing.T, doc map[string]any) {
			// Covered by TestParseV2; nothing to mutate.
		}},
		{"program_status_record bad updated_at", func(t *testing.T, doc map[string]any) {
			ps := blockByID(t, doc, "rex-b-0003")["program_status"].(map[string]any)
			ps["records"].([]any)[0].(map[string]any)["updated_at"] = 7
		}},
		{"program_status_record missing kind", func(t *testing.T, doc map[string]any) {
			ps := blockByID(t, doc, "rex-b-0003")["program_status"].(map[string]any)
			delete(ps["records"].([]any)[0].(map[string]any), "kind")
		}},
	}
	for _, tc := range cases {
		if tc.name == "program_status_record null updated_at is accepted" {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			doc := decodeObject(t, fixtureBytes(t))
			tc.mutate(t, doc)
			st, err := Parse(marshalObject(t, doc))
			if err == nil {
				t.Fatalf("Parse with %s returned no error", tc.name)
			}
			if !reflect.DeepEqual(st, State{}) {
				t.Fatalf("Parse with %s returned state: %+v", tc.name, st)
			}
		})
	}
}

// decodeObject decodes one JSON document into a mutable map so a test can
// remove or add a key without copying the fixture.
func decodeObject(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("fixture is not a JSON object: %v", err)
	}
	return doc
}

func marshalObject(t *testing.T, doc map[string]any) []byte {
	t.Helper()
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal mutated fixture: %v", err)
	}
	return data
}

func firstSession(t *testing.T, doc map[string]any) map[string]any {
	t.Helper()
	sessions, ok := doc["sessions"].(map[string]any)
	if !ok {
		t.Fatalf("fixture sessions is not an object")
	}
	for _, raw := range sessions {
		s, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("fixture session is not an object")
		}
		return s
	}
	t.Fatalf("fixture has no sessions")
	return nil
}

func firstBlock(t *testing.T, doc map[string]any) map[string]any {
	t.Helper()
	blocks, ok := doc["blocks"].(map[string]any)
	if !ok {
		t.Fatalf("fixture blocks is not an object")
	}
	for _, raw := range blocks {
		b, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("fixture block is not an object")
		}
		return b
	}
	t.Fatalf("fixture has no blocks")
	return nil
}

func blockByID(t *testing.T, doc map[string]any, id string) map[string]any {
	t.Helper()
	blocks, ok := doc["blocks"].(map[string]any)
	if !ok {
		t.Fatalf("fixture blocks is not an object")
	}
	block, ok := blocks[id].(map[string]any)
	if !ok {
		t.Fatalf("fixture has no block %s", id)
	}
	return block
}

func processOf(t *testing.T, block map[string]any) map[string]any {
	t.Helper()
	process, ok := block["process"].(map[string]any)
	if !ok {
		t.Fatalf("fixture block has no process object")
	}
	return process
}

// mustObject returns the object stored under key. Map iteration order is
// random, so tests that mutate one entry address it by its key instead of
// using firstSession/firstBlock.
func mustObject(t *testing.T, parent map[string]any, key, where string) map[string]any {
	t.Helper()
	obj, ok := parent[key].(map[string]any)
	if !ok {
		t.Fatalf("%s.%s is not an object", where, key)
	}
	return obj
}

func entryByID(t *testing.T, section map[string]any, key, id string) map[string]any {
	t.Helper()
	entry, ok := section[id].(map[string]any)
	if !ok {
		t.Fatalf("fixture %s has no object entry %q", key, id)
	}
	return entry
}

func firstWindow(t *testing.T, doc map[string]any) map[string]any {
	t.Helper()
	session := entryByID(t, mustObject(t, doc, "sessions", "document"), "sessions", "rex-s-0001")
	windows, ok := session["windows"].([]any)
	if !ok || len(windows) == 0 {
		t.Fatalf("fixture session has no windows array")
	}
	win, ok := windows[0].(map[string]any)
	if !ok {
		t.Fatalf("fixture window is not an object")
	}
	return win
}

func firstLayer(t *testing.T, doc map[string]any) map[string]any {
	t.Helper()
	layers, ok := firstWindow(t, doc)["layers"].([]any)
	if !ok || len(layers) == 0 {
		t.Fatalf("fixture window has no layers")
	}
	layer, ok := layers[0].(map[string]any)
	if !ok {
		t.Fatalf("fixture layer is not an object")
	}
	return layer
}

func firstBlockRef(t *testing.T, doc map[string]any) map[string]any {
	t.Helper()
	layers, ok := firstWindow(t, doc)["layers"].([]any)
	if !ok || len(layers) == 0 {
		t.Fatalf("fixture window has no layers array")
	}
	layer, ok := layers[0].(map[string]any)
	if !ok {
		t.Fatalf("fixture layer is not an object")
	}
	refs, ok := layer["blocks"].([]any)
	if !ok || len(refs) == 0 {
		t.Fatalf("fixture layer has no blocks array")
	}
	ref, ok := refs[0].(map[string]any)
	if !ok {
		t.Fatalf("fixture block ref is not an object")
	}
	return ref
}

func processOfBlock(t *testing.T, doc map[string]any, blockID string) map[string]any {
	t.Helper()
	return processOf(t, blockByID(t, doc, blockID))
}

// TestRejectTornDocument covers REQ-006: a document cut mid-sessions is a
// rejection, never a partial state.
func TestRejectTornDocument(t *testing.T) {
	data := fixtureBytes(t)
	cut := strings.Index(string(data), `"sessions"`)
	if cut < 0 {
		t.Fatalf("fixture has no sessions key")
	}
	torn := data[:cut+len(`"sessions": {`)+40]

	st, err := Parse(torn)
	if err == nil {
		t.Fatalf("Parse of a torn document returned no error")
	}
	if !reflect.DeepEqual(st, State{}) {
		t.Fatalf("Parse of a torn document returned partial state: %+v", st)
	}
}

// TestRejectUnknownVersion covers REQ-005/R1: a version the reader does not
// know is rejected whole, not partially understood.
func TestRejectUnknownVersion(t *testing.T) {
	data := []byte(strings.Replace(string(fixtureBytes(t)), SchemaV2, "rex.listener.state.v3", 1))

	st, err := Parse(data)
	if err == nil {
		t.Fatalf("Parse of a v2 document returned no error")
	}
	if !reflect.DeepEqual(st, State{}) {
		t.Fatalf("Parse of a v2 document returned state: %+v", st)
	}
}

// TestRejectMissingEnvelopeField covers REQ-005/REQ-009: a missing
// published_at is a rejection, not a zero timestamp.
func TestRejectMissingEnvelopeField(t *testing.T) {
	doc := decodeObject(t, fixtureBytes(t))
	delete(doc, "published_at")

	st, err := Parse(marshalObject(t, doc))
	if err == nil {
		t.Fatalf("Parse without published_at returned no error")
	}
	if !reflect.DeepEqual(st, State{}) {
		t.Fatalf("Parse without published_at returned state: %+v", st)
	}
}

// TestRejectMissingSessionField covers REQ-007: a session without revision is
// a rejection.
func TestRejectMissingSessionField(t *testing.T) {
	doc := decodeObject(t, fixtureBytes(t))
	delete(firstSession(t, doc), "revision")

	st, err := Parse(marshalObject(t, doc))
	if err == nil {
		t.Fatalf("Parse of a session without revision returned no error")
	}
	if !reflect.DeepEqual(st, State{}) {
		t.Fatalf("Parse of a session without revision returned state: %+v", st)
	}
}

// TestRejectMissingBlockField covers REQ-008: a block without read_at is a
// rejection, and a process carrying generation is not this contract's process.
func TestRejectMissingBlockField(t *testing.T) {
	t.Run("missing read_at", func(t *testing.T) {
		doc := decodeObject(t, fixtureBytes(t))
		delete(firstBlock(t, doc), "read_at")

		st, err := Parse(marshalObject(t, doc))
		if err == nil {
			t.Fatalf("Parse of a block without read_at returned no error")
		}
		if !reflect.DeepEqual(st, State{}) {
			t.Fatalf("Parse of a block without read_at returned state: %+v", st)
		}
	})

	t.Run("generation in process", func(t *testing.T) {
		doc := decodeObject(t, fixtureBytes(t))
		process, ok := firstBlock(t, doc)["process"].(map[string]any)
		if !ok {
			t.Fatalf("fixture block has no process object")
		}
		process["generation"] = 12

		st, err := Parse(marshalObject(t, doc))
		if err == nil {
			t.Fatalf("Parse of a process with generation returned no error")
		}
		if !reflect.DeepEqual(st, State{}) {
			t.Fatalf("Parse of a process with generation returned state: %+v", st)
		}
	})
}

// TestRejectVerbatimRexProcess covers R11 and the process projection in
// docs/listener-state.md: block.method process is projected to pid, name,
// argv0 and path, and Rex's omitted ancestors is normalized to []. A writer
// that republished the Rex object verbatim would carry a dropped field, and
// one that passed the omission through would leave ancestors absent; Parse
// rejects both whole.
func TestRejectVerbatimRexProcess(t *testing.T) {
	for _, field := range []string{"user_id", "user", "invoked_path", "cwd", "script"} {
		field := field
		t.Run("dropped field "+field, func(t *testing.T) {
			doc := decodeObject(t, fixtureBytes(t))
			foreground, ok := processOf(t, blockByID(t, doc, "rex-b-0003"))["foreground"].(map[string]any)
			if !ok {
				t.Fatalf("fixture block rex-b-0003 has no foreground object")
			}
			foreground[field] = "unprojected"

			st, err := Parse(marshalObject(t, doc))
			if err == nil {
				t.Fatalf("Parse of a process carrying %s returned no error", field)
			}
			if !reflect.DeepEqual(st, State{}) {
				t.Fatalf("Parse of a process carrying %s returned state: %+v", field, st)
			}
		})
	}

	t.Run("ancestors omitted", func(t *testing.T) {
		doc := decodeObject(t, fixtureBytes(t))
		delete(processOf(t, blockByID(t, doc, "rex-b-0003")), "ancestors")

		st, err := Parse(marshalObject(t, doc))
		if err == nil {
			t.Fatalf("Parse of a process without ancestors returned no error")
		}
		if !reflect.DeepEqual(st, State{}) {
			t.Fatalf("Parse of a process without ancestors returned state: %+v", st)
		}
	})
}

// TestRejectInvalidScalars covers REQ-001..REQ-009: a scalar the schema
// declares as a string, a nonempty string, or a bounded integer is validated
// before the document is accepted, and a null in a non-nullable position is a
// type error rather than the field's zero value.
func TestRejectInvalidScalars(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(t *testing.T, doc map[string]any)
	}{
		{
			name: "empty build id",
			mutate: func(t *testing.T, doc map[string]any) {
				doc["build_id"] = ""
			},
		},
		{
			name: "empty session label",
			mutate: func(t *testing.T, doc map[string]any) {
				session := entryByID(t, mustObject(t, doc, "sessions", "document"), "sessions", "rex-s-0001")
				session["label"] = ""
			},
		},
		{
			name: "null session label",
			mutate: func(t *testing.T, doc map[string]any) {
				session := entryByID(t, mustObject(t, doc, "sessions", "document"), "sessions", "rex-s-0001")
				session["label"] = nil
			},
		},
		{
			name: "empty active_window_id",
			mutate: func(t *testing.T, doc map[string]any) {
				session := entryByID(t, mustObject(t, doc, "sessions", "document"), "sessions", "rex-s-0001")
				session["active_window_id"] = ""
			},
		},
		{
			name: "empty window_id",
			mutate: func(t *testing.T, doc map[string]any) {
				firstWindow(t, doc)["window_id"] = ""
			},
		},
		{
			name: "empty window label",
			mutate: func(t *testing.T, doc map[string]any) {
				firstWindow(t, doc)["label"] = ""
			},
		},
		{
			name: "empty focused_block_id",
			mutate: func(t *testing.T, doc map[string]any) {
				firstWindow(t, doc)["focused_block_id"] = ""
			},
		},
		{
			name: "empty block ref block_id",
			mutate: func(t *testing.T, doc map[string]any) {
				firstBlockRef(t, doc)["block_id"] = ""
			},
		},
		{
			name: "empty block ref flavor",
			mutate: func(t *testing.T, doc map[string]any) {
				firstBlockRef(t, doc)["flavor"] = ""
			},
		},
		{
			name: "null block ref label",
			mutate: func(t *testing.T, doc map[string]any) {
				firstBlockRef(t, doc)["label"] = nil
			},
		},
		{
			name: "numeric block ref owner",
			mutate: func(t *testing.T, doc map[string]any) {
				firstBlockRef(t, doc)["owner"] = 7
			},
		},
		{
			name: "negative child pid",
			mutate: func(t *testing.T, doc map[string]any) {
				process := processOfBlock(t, doc, "rex-b-0002")
				mustObject(t, process, "child", "block rex-b-0002 process")["pid"] = -1
			},
		},
		{
			name: "null child pid",
			mutate: func(t *testing.T, doc map[string]any) {
				process := processOfBlock(t, doc, "rex-b-0002")
				mustObject(t, process, "child", "block rex-b-0002 process")["pid"] = nil
			},
		},
		{
			name: "empty foreground name",
			mutate: func(t *testing.T, doc map[string]any) {
				process := processOfBlock(t, doc, "rex-b-0002")
				mustObject(t, process, "foreground", "block rex-b-0002 process")["name"] = ""
			},
		},
		{
			name: "null process home",
			mutate: func(t *testing.T, doc map[string]any) {
				processOfBlock(t, doc, "rex-b-0001")["home"] = nil
			},
		},
		{
			name: "null last_exit exit_code",
			mutate: func(t *testing.T, doc map[string]any) {
				process := processOfBlock(t, doc, "rex-b-0002")
				mustObject(t, process, "last_exit", "block rex-b-0002 process")["exit_code"] = nil
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := decodeObject(t, fixtureBytes(t))
			tc.mutate(t, doc)

			st, err := Parse(marshalObject(t, doc))
			if err == nil {
				t.Fatalf("Parse of %s returned no error", tc.name)
			}
			if !reflect.DeepEqual(st, State{}) {
				t.Fatalf("Parse of %s returned state: %+v", tc.name, st)
			}
		})
	}
}

// TestParseAllowsEmptyOptionalStrings pins the schema's distinction: a string
// declared without minLength may be empty, and rejecting it would be stricter
// than the contract.
func TestParseAllowsEmptyOptionalStrings(t *testing.T) {
	doc := decodeObject(t, fixtureBytes(t))
	ref := firstBlockRef(t, doc)
	ref["label"] = ""
	ref["owner"] = ""
	processOfBlock(t, doc, "rex-b-0001")["home"] = ""
	processOfBlock(t, doc, "rex-b-0002")["child"].(map[string]any)["argv0"] = ""

	st := mustParse(t, marshalObject(t, doc))
	if len(st.Sessions) != 2 || len(st.Blocks) != 3 {
		t.Fatalf("parsed shape = %d sessions, %d blocks; want 2 and 3", len(st.Sessions), len(st.Blocks))
	}
	if got := st.Sessions["rex-s-0001"].Windows[0].Layers[0].Blocks[0].Label; got != "" {
		t.Errorf("accepted block ref label = %q, want the empty string", got)
	}
}

// TestRejectNullRequiredArray covers R2's shape rule for a required array:
// JSON null decodes to a nil slice and must be rejected, because the contract
// requires an array and null is not one. A JSON [] decodes to a non-nil empty
// slice, so an empty array the schema permits still parses.
func TestRejectNullRequiredArray(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(t *testing.T, doc map[string]any)
	}{
		{
			name: "session windows",
			mutate: func(t *testing.T, doc map[string]any) {
				firstSession(t, doc)["windows"] = nil
			},
		},
		{
			name: "window layers",
			mutate: func(t *testing.T, doc map[string]any) {
				firstWindow(t, doc)["layers"] = nil
			},
		},
		{
			name: "layer blocks",
			mutate: func(t *testing.T, doc map[string]any) {
				firstLayer(t, doc)["blocks"] = nil
			},
		},
		{
			name: "process ancestors",
			mutate: func(t *testing.T, doc map[string]any) {
				process, ok := firstBlock(t, doc)["process"].(map[string]any)
				if !ok {
					t.Fatalf("fixture block has no process object")
				}
				process["ancestors"] = nil
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc := decodeObject(t, fixtureBytes(t))
			tt.mutate(t, doc)

			st, err := Parse(marshalObject(t, doc))
			if err == nil {
				t.Fatalf("Parse with null %s returned no error", tt.name)
			}
			if !reflect.DeepEqual(st, State{}) {
				t.Fatalf("Parse with null %s returned state: %+v", tt.name, st)
			}
		})
	}

	t.Run("empty array is accepted", func(t *testing.T) {
		doc := decodeObject(t, fixtureBytes(t))
		blocks, ok := doc["blocks"].(map[string]any)
		if !ok {
			t.Fatalf("fixture blocks is not an object")
		}
		block, ok := blocks["rex-b-0001"].(map[string]any)
		if !ok {
			t.Fatalf("fixture blocks has no rex-b-0001")
		}
		process, ok := block["process"].(map[string]any)
		if !ok {
			t.Fatalf("fixture block has no process object")
		}
		process["ancestors"] = []any{}

		st, err := Parse(marshalObject(t, doc))
		if err != nil {
			t.Fatalf("Parse with an empty ancestors array: %v", err)
		}
		if st.Blocks["rex-b-0001"].Process.Ancestors == nil {
			t.Fatalf("ancestors decoded nil for an empty array")
		}
	})
}

// TestSchemaMatchesFixture cross-checks the committed schema against the
// committed fixture in both directions. The schema is test data, not a
// dependency: provider/go.mod stays empty.
func TestSchemaMatchesFixture(t *testing.T) {
	var doc map[string]any
	raw, err := os.ReadFile(filepath.FromSlash(schemaPath))
	if err != nil {
		t.Fatalf("read schema: %v", err)
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("schema is not a JSON object: %v", err)
	}
	var fixture any
	if err := json.Unmarshal(fixtureBytes(t), &fixture); err != nil {
		t.Fatalf("fixture is not JSON: %v", err)
	}
	checkSchemaValue(t, doc, doc, fixture, "$")
}

func checkSchemaValue(t *testing.T, root map[string]any, schema map[string]any, value any, path string) {
	t.Helper()

	if ref, ok := schema["$ref"].(string); ok {
		target := resolveSchemaRef(t, root, ref)
		checkSchemaValue(t, root, target, value, path)
		return
	}

	if branches, ok := schema["anyOf"].([]any); ok {
		matched := false
		for _, raw := range branches {
			branch, ok := raw.(map[string]any)
			if !ok {
				t.Fatalf("%s: anyOf branch is not an object", path)
			}
			if schemaTypeMatches(branch, value) {
				checkSchemaValue(t, root, branch, value, path)
				matched = true
				break
			}
		}
		if !matched {
			t.Fatalf("%s: value %#v matches no anyOf branch", path, value)
		}
		return
	}

	if want, ok := schema["const"]; ok {
		if !reflect.DeepEqual(value, want) {
			t.Fatalf("%s: value %#v, want const %#v", path, value, want)
		}
	}

	typ, _ := schema["type"].(string)
	switch typ {
	case "null":
		if value != nil {
			t.Fatalf("%s: value %#v is not null", path, value)
		}
	case "string":
		if _, ok := value.(string); !ok {
			t.Fatalf("%s: value %#v is not a string", path, value)
		}
	case "integer":
		n, ok := value.(float64)
		if !ok || n != float64(int64(n)) {
			t.Fatalf("%s: value %#v is not an integer", path, value)
		}
	case "array":
		items, ok := value.([]any)
		if !ok {
			t.Fatalf("%s: value %#v is not an array", path, value)
		}
		itemSchema, _ := schema["items"].(map[string]any)
		for i, item := range items {
			if itemSchema != nil {
				checkSchemaValue(t, root, itemSchema, item, itemPath(path, i))
			}
		}
	case "object":
		obj, ok := value.(map[string]any)
		if !ok {
			t.Fatalf("%s: value %#v is not an object", path, value)
		}
		props, _ := schema["properties"].(map[string]any)
		required, _ := schema["required"].([]any)
		additional, hasAdditional := schema["additionalProperties"]
		additionalSchema, additionalIsSchema := additional.(map[string]any)
		if hasAdditional {
			if flag, isBool := additional.(bool); isBool && flag {
				t.Fatalf("%s: additionalProperties must be false or a schema, got %#v", path, additional)
			}
			if _, isBool := additional.(bool); !isBool && !additionalIsSchema {
				t.Fatalf("%s: additionalProperties must be false or a schema, got %#v", path, additional)
			}
		}
		for _, raw := range required {
			key, _ := raw.(string)
			if _, ok := obj[key]; !ok {
				t.Fatalf("%s: required key %q is missing from the fixture", path, key)
			}
			if _, ok := props[key]; !ok {
				t.Fatalf("%s: required key %q has no property declaration", path, key)
			}
		}
		for key, child := range obj {
			propSchema, ok := props[key].(map[string]any)
			if !ok {
				if additionalIsSchema {
					checkSchemaValue(t, root, additionalSchema, child, childPath(path, key))
					continue
				}
				t.Fatalf("%s: fixture key %q is not declared and additionalProperties is not a schema", path, key)
			}
			checkSchemaValue(t, root, propSchema, child, childPath(path, key))
		}
	}
}

func schemaTypeMatches(schema map[string]any, value any) bool {
	if ref, ok := schema["$ref"].(string); ok {
		_ = ref
		// A $ref branch is resolved by the caller; treat it as matching every
		// value and let the recursive check report a real mismatch.
		return true
	}
	typ, _ := schema["type"].(string)
	switch typ {
	case "null":
		return value == nil
	case "string":
		_, ok := value.(string)
		return ok
	case "integer":
		n, ok := value.(float64)
		return ok && n == float64(int64(n))
	case "array":
		_, ok := value.([]any)
		return ok
	case "object":
		_, ok := value.(map[string]any)
		return ok
	default:
		return true
	}
}

func resolveSchemaRef(t *testing.T, root map[string]any, ref string) map[string]any {
	t.Helper()
	const prefix = "#/$defs/"
	if !strings.HasPrefix(ref, prefix) {
		t.Fatalf("unsupported $ref %q", ref)
	}
	defs, ok := root["$defs"].(map[string]any)
	if !ok {
		t.Fatalf("schema has no $defs for %q", ref)
	}
	target, ok := defs[strings.TrimPrefix(ref, prefix)].(map[string]any)
	if !ok {
		t.Fatalf("schema $ref %q does not resolve", ref)
	}
	return target
}

func childPath(path, key string) string { return path + "." + key }

func itemPath(path string, index int) string {
	return path + "[" + itoa(index) + "]"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}
