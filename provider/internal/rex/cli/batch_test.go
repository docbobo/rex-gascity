package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/docbobo/rex-gascity/internal/rex"
	"github.com/docbobo/rex-gascity/internal/rex/cli"
)

const batchSID = rex.SessionID("session:a")

const (
	okView    = `{"session_id":"session:a","label":"gc:acme","active_window_id":"window:1","revision":15000006272,"windows":[{"window_id":"window:1","label":"[rig] Indigo","layers":[{"blocks":[{"block_id":"block:1","label":"dog-1","owner":"c1"}]}]}]}`
	okClients = `{"clients":[{"client_id":"c1","info":{"kind":"app","name":"Rex"}}]}`
)

func viewAndClients() []rex.Read {
	return []rex.Read{rex.ReadSessionView(batchSID), rex.ReadClients(batchSID)}
}

// TestReadBatchArgvAndEnvelope is AC 10 (argv with and without -S, envelope
// decode) and AC 11 (one constant script; identifiers only in --args).
func TestReadBatchArgvAndEnvelope(t *testing.T) {
	for _, server := range []string{"", "unix:///run/gc/acme/rex.sock"} {
		t.Run("server="+server, func(t *testing.T) {
			fake := newFakeRex(t)
			fake.respond(t, "do", `{"results":[{"ok":`+okView+`},{"ok":`+okClients+`}]}`)
			c := &cli.Client{Bin: fake.bin, Server: server}

			res, err := c.ReadBatch(context.Background(), viewAndClients())
			if err != nil {
				t.Fatalf("ReadBatch: %v", err)
			}
			if len(res) != 2 {
				t.Fatalf("results = %d, want 2", len(res))
			}
			v := res[0]
			if v.Err != nil || v.View.SessionID != batchSID || v.View.Revision != 15000006272 || len(v.View.Windows) != 1 || len(v.View.Windows[0].Blocks) != 1 {
				t.Errorf("view result = %+v", v)
			}
			if res[1].Err != nil || !reflect.DeepEqual(res[1].Clients, []rex.ClientInfo{{ID: "c1", Kind: "app", Name: "Rex"}}) {
				t.Errorf("clients result = %+v", res[1])
			}

			calls := fake.calls(t)
			if len(calls) != 1 {
				t.Fatalf("rex invocations = %d, want 1", len(calls))
			}
			argv := calls[0]
			head := []string{"do", "-e"}
			if server != "" {
				head = []string{"-S", server, "do", "-e"}
			}
			if len(argv) < len(head)+3 || !slices.Equal(argv[:len(head)], head) {
				t.Fatalf("argv = %q, want it to start with %q", argv, head)
			}
			script, args := fake.doInput(t)
			if script != rex.BatchScript {
				t.Errorf("script = %q, want rex.BatchScript", script)
			}
			tail := argv[len(argv)-3:]
			if tail[0] != "--args" || tail[1] != args || tail[2] != "--json" {
				t.Errorf("argv tail = %q, want --args <json> --json", tail)
			}
			var payload struct {
				Calls []struct {
					Method string         `json:"method"`
					Args   map[string]any `json:"args"`
				} `json:"calls"`
			}
			if err := json.Unmarshal([]byte(args), &payload); err != nil {
				t.Fatalf("--args %q: %v", args, err)
			}
			if len(payload.Calls) != 2 ||
				payload.Calls[0].Method != "session.view" || payload.Calls[0].Args["session_id"] != string(batchSID) ||
				payload.Calls[1].Method != "session.list_clients" || payload.Calls[1].Args["session_id"] != string(batchSID) {
				t.Errorf("--args calls = %+v", payload.Calls)
			}
			for i, a := range argv {
				if i == len(argv)-2 {
					continue // the --args value
				}
				if strings.Contains(a, string(batchSID)) {
					t.Errorf("argv[%d] = %q carries an identifier outside --args", i, a)
				}
			}
		})
	}
}

// TestReadBatchEmptyObjectIsEmptySliceOnlyWhenEmpty is the REQ-004 table: {}
// at a slice position is an empty slice; a non-empty object or another type is
// still an error.
func TestReadBatchEmptyObjectIsEmptySliceOnlyWhenEmpty(t *testing.T) {
	view, clients := rex.ReadSessionView(batchSID), rex.ReadClients(batchSID)
	cases := []struct {
		name  string
		read  rex.Read
		ok    string
		fails bool
		check func(t *testing.T, r rex.ReadResult)
	}{
		{"windows {}", view, `{"session_id":"session:a","windows":{}}`, false,
			func(t *testing.T, r rex.ReadResult) {
				if len(r.View.Windows) != 0 {
					t.Errorf("windows = %+v, want none", r.View.Windows)
				}
			}},
		{"layers {}", view, `{"session_id":"session:a","windows":[{"window_id":"window:1","layers":{}}]}`, false,
			func(t *testing.T, r rex.ReadResult) {
				if len(r.View.Windows) != 1 || len(r.View.Windows[0].Blocks) != 0 {
					t.Errorf("windows = %+v, want one empty window", r.View.Windows)
				}
			}},
		{"blocks {}", view, `{"session_id":"session:a","windows":[{"window_id":"window:1","layers":[{"blocks":{}}]}]}`, false,
			func(t *testing.T, r rex.ReadResult) {
				if len(r.View.Windows) != 1 || len(r.View.Windows[0].Blocks) != 0 {
					t.Errorf("windows = %+v, want one empty window", r.View.Windows)
				}
			}},
		{"clients {}", clients, `{"clients":{}}`, false,
			func(t *testing.T, r rex.ReadResult) {
				if r.Clients == nil || len(r.Clients) != 0 {
					t.Errorf("clients = %#v, want an empty, non-nil list", r.Clients)
				}
			}},
		{"windows non-empty object", view, `{"session_id":"session:a","windows":{"a":1}}`, true, nil},
		{"layers non-empty object", view, `{"session_id":"session:a","windows":[{"window_id":"window:1","layers":{"a":1}}]}`, true, nil},
		{"blocks non-empty object", view, `{"session_id":"session:a","windows":[{"window_id":"window:1","layers":[{"blocks":{"a":1}}]}]}`, true, nil},
		{"clients non-empty object", clients, `{"clients":{"a":1}}`, true, nil},
		{"windows wrong type", view, `{"session_id":"session:a","windows":"x"}`, true, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeRex(t)
			fake.respond(t, "do", `{"results":[{"ok":`+tc.ok+`}]}`)
			c := &cli.Client{Bin: fake.bin}
			res, err := c.ReadBatch(context.Background(), []rex.Read{tc.read})
			if err != nil {
				t.Fatalf("ReadBatch: %v; a per-read problem is not an invocation error", err)
			}
			r := res[0]
			if tc.fails {
				if !errors.Is(r.Err, rex.ErrBatchRead) {
					t.Errorf("Err = %v, want ErrBatchRead", r.Err)
				}
				return
			}
			if r.Err != nil {
				t.Fatalf("Err = %v, want success", r.Err)
			}
			tc.check(t, r)
		})
	}
}

// TestReadBatchEntryShapes is the AC 10 entry table: only a well-formed arm
// with its kind's payload is a value; every other shape is an opaque per-read
// ErrBatchRead with no value, never an empty successful client list.
func TestReadBatchEntryShapes(t *testing.T) {
	type row struct {
		name  string
		entry string
		ok    bool
	}
	kinds := []struct {
		read  rex.Read
		valid string
		bare  bool // {"ok":{}} is a usable reply for this read
		check func(*testing.T, rex.ReadResult)
		rows  []row
	}{
		{rex.ReadSessionView(batchSID), `{"session_id":"session:a"}`, false, nil, []row{
			{"view with session_id and no windows", `{"ok":{"session_id":"session:a"}}`, true},
			{"empty session_id", `{"ok":{"session_id":""}}`, false},
			{"non-string session_id", `{"ok":{"session_id":7}}`, false},
		}},
		{rex.ReadClients(batchSID), `{"clients":[]}`, false, func(t *testing.T, r rex.ReadResult) {
			if r.Clients == nil || len(r.Clients) != 0 {
				t.Errorf("clients = %#v, want an empty, non-nil list", r.Clients)
			}
		}, []row{
			{"clients {}", `{"ok":{"clients":{}}}`, true},
			{"clients null", `{"ok":{"clients":null}}`, false},
		}},
		// A pane with no process information is "running, nothing known": the
		// single call reads it, so the batch must too (slices 2 and 3).
		{rex.ReadBlockProcess(batchSID, "block:1"), `{"ancestors":[]}`, true, func(t *testing.T, r rex.ReadResult) {
			if r.Process.LastExit != nil || r.Process.Foreground != nil {
				t.Errorf("process = %+v, want no last_exit and no foreground", r.Process)
			}
		}, []row{
			{"only ancestors", `{"ok":{"ancestors":[]}}`, true},
			{"empty ancestors table", `{"ok":{"ancestors":{}}}`, true},
			{"ancestors not a table", `{"ok":{"ancestors":"x"}}`, false},
		}},
		{rex.ReadProgramStatus(batchSID, "block:1"), `{"records":[]}`, true, func(t *testing.T, r rex.ReadResult) {
			if r.Status.Records == nil {
				t.Errorf("records = %#v, want an empty, non-nil list", r.Status.Records)
			}
		}, []row{
			{"only records", `{"ok":{"records":[]}}`, true},
			{"empty records table", `{"ok":{"records":{}}}`, true},
			// The single call rejects these records, so the batch entry is a
			// per-read failure rather than a status built from them.
			{"bad updated_at", `{"ok":{"records":[{"updated_at":"nope"}]}}`, false},
			{"non-string state", `{"ok":{"records":[{"state":7}]}}`, false},
		}},
	}
	for _, k := range kinds {
		rows := append([]row{
			{"no arm", `{}`, false},
			{"ok null", `{"ok":null}`, false},
			{"both arms", `{"ok":` + k.valid + `,"err":"x"}`, false},
			{"ok without payload", `{"ok":{}}`, k.bare},
			{"ok not an object", `{"ok":[1]}`, false},
			{"err not a string", `{"err":42}`, false},
			{"err null", `{"err":null}`, false},
			{"entry not an object", `"x"`, false},
		}, k.rows...)
		for _, tc := range rows {
			t.Run(k.read.Kind().String()+"/"+tc.name, func(t *testing.T) {
				fake := newFakeRex(t)
				fake.respond(t, "do", `{"results":[`+tc.entry+`]}`)
				c := &cli.Client{Bin: fake.bin}
				res, err := c.ReadBatch(context.Background(), []rex.Read{k.read})
				if err != nil {
					t.Fatalf("ReadBatch: %v; want a per-read result", err)
				}
				r := res[0]
				if tc.ok {
					if r.Err != nil {
						t.Errorf("Err = %v, want success", r.Err)
					}
					if k.check != nil {
						k.check(t, r)
					}
					return
				}
				if !errors.Is(r.Err, rex.ErrBatchRead) || errors.Is(r.Err, rex.ErrNotFound) || errors.Is(r.Err, rex.ErrUnavailable) {
					t.Errorf("Err = %v, want only ErrBatchRead", r.Err)
				}
				if r.Clients != nil || r.Process.Foreground != nil || r.Process.LastExit != nil ||
					len(r.Process.Ancestors) != 0 || len(r.Status.Records) != 0 || !reflect.DeepEqual(r.View, rex.SessionView{}) {
					t.Errorf("result = %+v, want no value with an Err", r)
				}
			})
		}
	}
}

// TestReadBatchErrEntryWrapsErrBatchRead: an err entry keeps Rex's text for
// logs and is never a classified error (AC 10).
func TestReadBatchErrEntryWrapsErrBatchRead(t *testing.T) {
	msg := `stream response "control-3" failed: session session:a not found (status=404 code=session_not_found)`
	quoted, _ := json.Marshal(msg)
	fake := newFakeRex(t)
	fake.respond(t, "do", `{"results":[{"err":`+string(quoted)+`},{"ok":`+okClients+`}]}`)
	c := &cli.Client{Bin: fake.bin}

	res, err := c.ReadBatch(context.Background(), viewAndClients())
	if err != nil {
		t.Fatalf("ReadBatch: %v", err)
	}
	e := res[0].Err
	if !errors.Is(e, rex.ErrBatchRead) || errors.Is(e, rex.ErrNotFound) || errors.Is(e, rex.ErrUnavailable) {
		t.Errorf("Err = %v, want only ErrBatchRead", e)
	}
	if e == nil || !strings.Contains(e.Error(), msg) {
		t.Errorf("Err = %v, want Rex's message kept", e)
	}
	if res[1].Err != nil {
		t.Errorf("clients Err = %v, want nil", res[1].Err)
	}
}

// TestReadBatchMalformedEnvelopeFailsTheInvocation: anything but
// {"results":[…one per read…]} is a whole-invocation error (AC 10).
func TestReadBatchMalformedEnvelopeFailsTheInvocation(t *testing.T) {
	for name, body := range map[string]string{
		"empty":                ``,
		"not json":             `garbage`,
		"not an object":        `[1]`,
		"null":                 `null`,
		"no results":           `{"other":[]}`,
		"results not an array": `{"results":{}}`,
		"results null":         `{"results":null}`,
		"wrong length":         `{"results":[{"ok":` + okView + `}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeRex(t)
			fake.respond(t, "do", body)
			c := &cli.Client{Bin: fake.bin}
			res, err := c.ReadBatch(context.Background(), viewAndClients())
			if err == nil || res != nil {
				t.Errorf("ReadBatch = %+v, %v; want nil and an invocation error", res, err)
			}
		})
	}
}

// TestReadBatchExitCodesKeepTheirClass: a non-zero exit goes through run, so
// 3 is ErrNotFound and 4 is ErrUnavailable (AC 10).
func TestReadBatchExitCodesKeepTheirClass(t *testing.T) {
	for _, tc := range []struct {
		code              int
		notFound, unavail bool
	}{{3, true, false}, {4, false, true}, {1, false, false}} {
		fake := newFakeRex(t)
		fake.exitWith(t, "do", tc.code)
		c := &cli.Client{Bin: fake.bin}
		res, err := c.ReadBatch(context.Background(), viewAndClients())
		if err == nil || res != nil {
			t.Fatalf("exit %d: ReadBatch = %+v, %v; want an invocation error", tc.code, res, err)
		}
		if errors.Is(err, rex.ErrNotFound) != tc.notFound || errors.Is(err, rex.ErrUnavailable) != tc.unavail {
			t.Errorf("exit %d: err = %v, want notFound=%v unavailable=%v", tc.code, err, tc.notFound, tc.unavail)
		}
	}
}

// TestReadBatchRejectsZeroReadWithoutAProcess: a caller bug never becomes a
// `rex do` with an empty method, and an empty batch starts nothing (AC 10).
func TestReadBatchRejectsZeroReadWithoutAProcess(t *testing.T) {
	fake := newFakeRex(t)
	c := &cli.Client{Bin: fake.bin}
	if _, err := c.ReadBatch(context.Background(), []rex.Read{rex.ReadSessionView(batchSID), {}}); err == nil {
		t.Error("ReadBatch accepted a zero Read")
	}
	if res, err := c.ReadBatch(context.Background(), nil); err != nil || res != nil {
		t.Errorf("ReadBatch(nil) = %v, %v; want nil, nil", res, err)
	}
	if calls := fake.calls(t); len(calls) != 0 {
		t.Errorf("rex invocations = %d, want 0", len(calls))
	}
}

// TestReadBatchPreCanceledContextStartsNoProcess pins cancellation at the
// batch boundary: an already-canceled context fails the invocation and no
// subprocess starts (a context.WithoutCancel mutant passed every other batch
// test).
func TestReadBatchPreCanceledContextStartsNoProcess(t *testing.T) {
	fake := newFakeRex(t)
	fake.respond(t, "do", `{"results":[{"ok":`+okView+`},{"ok":`+okClients+`}]}`)
	c := &cli.Client{Bin: fake.bin}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	res, err := c.ReadBatch(ctx, viewAndClients())
	if res != nil {
		t.Errorf("ReadBatch results = %+v, want nil", res)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ReadBatch error = %v, want context.Canceled", err)
	}
	if calls := fake.calls(t); len(calls) != 0 {
		t.Fatalf("rex invocations = %d, want 0", len(calls))
	}
}

// TestSingleCallKeepsEmptyObjectStrict is E15: the empty-array rule is
// batch-only; `rex api call` output is decoded exactly as before.
func TestSingleCallKeepsEmptyObjectStrict(t *testing.T) {
	fake := newFakeRex(t)
	fake.respond(t, "session.list_clients", `{"clients":{}}`)
	fake.respond(t, "session.view", `{"session_id":"session:a","windows":{}}`)
	c := &cli.Client{Bin: fake.bin}
	if _, err := c.ListClients(context.Background(), batchSID); err == nil {
		t.Error("ListClients decoded {} as a list")
	}
	if _, err := c.SessionView(context.Background(), batchSID); err == nil {
		t.Error("SessionView decoded windows {} as a list")
	}
}
