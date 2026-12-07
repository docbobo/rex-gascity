package fakerex_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/docbobo/rex-gascity/internal/rex"
	"github.com/docbobo/rex-gascity/internal/rex/fakerex"
)

func batchArgs(t *testing.T, sid rex.SessionID) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"calls": []map[string]any{
		{"method": "session.view", "args": map[string]any{"session_id": string(sid)}},
		{"method": "session.list_clients", "args": map[string]any{"session_id": string(sid)}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

type doReply struct {
	Results []map[string]json.RawMessage `json:"results"`
}

func decodeDo(t *testing.T, stdout string) doReply {
	t.Helper()
	var r doReply
	if err := json.Unmarshal([]byte(stdout), &r); err != nil {
		t.Fatalf("do stdout %q: %v", stdout, err)
	}
	return r
}

// TestDoRunsTheBatchScript: the exact script is accepted and the reply has
// real-Rex fidelity (an empty client array comes back as {}).
func TestDoRunsTheBatchScript(t *testing.T) {
	f := fakerex.New(t)
	_, sid, _ := start(t, f, "dog-1", "/bin/sh", "-c", "sleep 60")

	stdout, stderr, code := f.Exec(t, "do", "-e", rex.BatchScript, "--args", batchArgs(t, sid), "--json")
	if code != 0 {
		t.Fatalf("do = %d %q, want 0", code, stderr)
	}
	r := decodeDo(t, stdout)
	if len(r.Results) != 2 {
		t.Fatalf("results = %d, want 2", len(r.Results))
	}
	if !strings.Contains(string(r.Results[0]["ok"]), `"session_id":"`+string(sid)+`"`) {
		t.Errorf("view entry = %s", r.Results[0]["ok"])
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, r.Results[1]["ok"]); err != nil {
		t.Fatal(err)
	}
	if compact.String() != `{"clients":{}}` {
		t.Errorf("clients entry = %s, want {\"clients\":{}} (Lua's empty array)", compact.String())
	}
}

// TestDoRejectsAnyOtherScript: drift fails loudly with exit 2.
func TestDoRejectsAnyOtherScript(t *testing.T) {
	f := fakerex.New(t)
	_, stderr, code := f.Exec(t, "do", "-e", "return 1", "--args", `{"calls":[]}`, "--json")
	if code != 2 || !strings.Contains(stderr, "fake rex: unsupported script") {
		t.Errorf("do with another script = %d %q, want 2 and the unsupported-script message", code, stderr)
	}
	if _, _, code := f.Exec(t, "do", "-e", rex.BatchScript); code != 2 {
		t.Errorf("do without --args = %d, want 2", code)
	}
}

// TestDoAppliesPerMethodFaults: a scripted fault on one method is that call's
// err entry; the client reads it as an opaque per-read failure.
func TestDoAppliesPerMethodFaults(t *testing.T) {
	f := fakerex.New(t)
	c, sid, _ := start(t, f, "dog-1", "/bin/sh", "-c", "sleep 60")

	f.Fault(t, "session.list_clients", fakerex.FaultError)
	stdout, stderr, code := f.Exec(t, "do", "-e", rex.BatchScript, "--args", batchArgs(t, sid), "--json")
	if code != 0 {
		t.Fatalf("do = %d %q, want 0: a failed call inside a script does not fail the script", code, stderr)
	}
	r := decodeDo(t, stdout)
	if _, ok := r.Results[0]["ok"]; !ok {
		t.Errorf("view entry = %v, want ok", r.Results[0])
	}
	var msg string
	if err := json.Unmarshal(r.Results[1]["err"], &msg); err != nil {
		t.Fatalf("clients entry = %v, want an err string", r.Results[1])
	}
	if !strings.HasPrefix(msg, `stream response "control-2" failed: `) || !strings.HasSuffix(msg, "(status=500 code=internal_error)") {
		t.Errorf("err = %q, want Rex's stream-response shape", msg)
	}

	f.Fault(t, "session.list_clients", fakerex.FaultError)
	res, err := c.ReadBatch(ctx(t), []rex.Read{rex.ReadSessionView(sid), rex.ReadClients(sid)})
	if err != nil {
		t.Fatalf("ReadBatch: %v", err)
	}
	if res[0].Err != nil || res[0].View.SessionID != sid {
		t.Errorf("view result = %+v", res[0])
	}
	if !errors.Is(res[1].Err, rex.ErrBatchRead) {
		t.Errorf("clients Err = %v, want ErrBatchRead", res[1].Err)
	}
}

// TestDoUnreachableFailsTheInvocation: FaultUnreachable on any inner call
// exits 4, which the client maps to ErrUnavailable.
func TestDoUnreachableFailsTheInvocation(t *testing.T) {
	f := fakerex.New(t)
	c, sid, _ := start(t, f, "dog-1", "/bin/sh", "-c", "sleep 60")

	f.Fault(t, "session.list_clients", fakerex.FaultUnreachable)
	if _, stderr, code := f.Exec(t, "do", "-e", rex.BatchScript, "--args", batchArgs(t, sid), "--json"); code != 4 || !strings.Contains(stderr, "no Rex server") {
		t.Errorf("do = %d %q, want 4", code, stderr)
	}
	f.Fault(t, "session.list_clients", fakerex.FaultUnreachable)
	if _, err := c.ReadBatch(ctx(t), []rex.Read{rex.ReadSessionView(sid), rex.ReadClients(sid)}); !errors.Is(err, rex.ErrUnavailable) {
		t.Errorf("ReadBatch err = %v, want ErrUnavailable", err)
	}
}

// TestDoThroughTheClientMatchesSingleReads: the batched view equals the single
// view, and the Lua-shaped empty client list decodes as an empty list.
func TestDoThroughTheClientMatchesSingleReads(t *testing.T) {
	f := fakerex.New(t)
	c, sid, _ := start(t, f, "dog-1", "/bin/sh", "-c", "sleep 60")

	res, err := c.ReadBatch(ctx(t), []rex.Read{rex.ReadSessionView(sid), rex.ReadClients(sid)})
	if err != nil {
		t.Fatalf("ReadBatch: %v", err)
	}
	single, err := c.SessionView(ctx(t), sid)
	if err != nil {
		t.Fatalf("SessionView: %v", err)
	}
	if res[0].Err != nil || !reflect.DeepEqual(res[0].View, single) {
		t.Errorf("batched view = %+v (err %v), want %+v", res[0].View, res[0].Err, single)
	}
	if res[1].Err != nil || res[1].Clients == nil || len(res[1].Clients) != 0 {
		t.Errorf("clients = %#v (err %v), want an empty, non-nil list", res[1].Clients, res[1].Err)
	}
}

// TestDoNilSessionIsBadRequest: Rex answers the nil UUID with a 400
// session_id is required inside a script, while `api call` answers 404. The
// fake must keep the two paths apart (docs/REX-CONTRACT.md §8.1).
func TestDoNilSessionIsBadRequest(t *testing.T) {
	const nilSession = rex.SessionID("session:00000000-0000-0000-0000-000000000000")
	f := fakerex.New(t)
	// Initialise the state so the `api call` below reaches the session lookup
	// instead of answering "no Rex server".
	start(t, f, "nil-1", "/bin/sh", "-c", "sleep 60")

	stdout, stderr, code := f.Exec(t, "do", "-e", rex.BatchScript, "--args", batchArgs(t, nilSession), "--json")
	if code != 0 {
		t.Fatalf("do = %d %q, want 0: a failed read is an err entry", code, stderr)
	}
	r := decodeDo(t, stdout)
	if len(r.Results) != 2 {
		t.Fatalf("results = %d, want 2", len(r.Results))
	}
	for i, name := range []string{"view", "clients"} {
		if _, ok := r.Results[i]["ok"]; ok {
			t.Errorf("%s entry is ok: %s; want an err entry", name, r.Results[i]["ok"])
		}
		errText := string(r.Results[i]["err"])
		if !strings.Contains(errText, "session_id is required") || !strings.Contains(errText, "status=400") {
			t.Errorf("%s err = %q, want a 400 session_id is required", name, errText)
		}
	}

	// The single-call path keeps its own answer: exit 3 is the contract's
	// not-found, where 2 would be the script's bad_request and 4 an
	// unreachable server.
	_, stderr, code = f.Exec(t, "api", "call", "session.view", `{"session_id":"session:00000000-0000-0000-0000-000000000000"}`, "--json")
	if code != 3 {
		t.Errorf("api call nil session = %d %q, want exit 3 (not_found)", code, stderr)
	}
}
