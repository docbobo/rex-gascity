package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/docbobo/rex-gascity/internal/rex"
)

var _ rex.BatchReader = (*Client)(nil)

// batchCall is one entry of the --args calls list rex.BatchScript runs.
type batchCall struct {
	Method string         `json:"method"`
	Args   map[string]any `json:"args"`
}

// Slice-typed positions of the two replies. Lua has one table type, so `rex
// do` returns an empty array there as {} (docs/REX-CONTRACT.md §8.1). "*" steps
// into every element of an array.
var (
	viewSlices    = [][]string{{"windows"}, {"windows", "*", "layers"}, {"windows", "*", "layers", "*", "blocks"}}
	clientSlices  = [][]string{{"clients"}}
	processSlices = [][]string{{"ancestors"}}
	statusSlices  = [][]string{{"records"}}
)

// ReadBatch runs reads in one `rex do -e <rex.BatchScript> --args <json>
// --json` invocation through run, so -S, the context deadline and the 3/4
// exit-code mapping apply as for a single call. A non-nil error is a failure
// of the whole invocation; a per-read failure is that result's Err, wrapping
// rex.ErrBatchRead, and is never classified from Rex's error text.
func (c *Client) ReadBatch(ctx context.Context, reads []rex.Read) ([]rex.ReadResult, error) {
	if len(reads) == 0 {
		return nil, nil
	}
	calls := make([]batchCall, len(reads))
	for i, r := range reads {
		method, args, err := readCall(r)
		if err != nil {
			return nil, fmt.Errorf("read %d: %w", i, err)
		}
		calls[i] = batchCall{Method: method, Args: args}
	}
	payload, err := json.Marshal(map[string]any{"calls": calls})
	if err != nil {
		return nil, fmt.Errorf("marshal rex do args: %w", err)
	}
	raw, err := c.run(ctx, "do", "-e", rex.BatchScript, "--args", string(payload), "--json")
	if err != nil {
		return nil, err
	}
	entries, err := batchEntries(raw, len(reads))
	if err != nil {
		return nil, fmt.Errorf("decode rex do reply: %w", err)
	}
	results := make([]rex.ReadResult, len(reads))
	for i, r := range reads {
		results[i] = batchResult(r, entries[i])
	}
	return results, nil
}

// readCall is the method and arguments for one read: the same builders the
// single-call methods use.
func readCall(r rex.Read) (string, map[string]any, error) {
	switch r.Kind() {
	case rex.ReadKindSessionView:
		method, args := sessionViewCall(r.SessionID())
		return method, args, nil
	case rex.ReadKindClients:
		method, args := listClientsCall(r.SessionID())
		return method, args, nil
	case rex.ReadKindBlockProcess:
		method, args := blockMethodCall(r.SessionID(), r.BlockID(), "process")
		return method, args, nil
	case rex.ReadKindProgramStatus:
		method, args := blockMethodCall(r.SessionID(), r.BlockID(), "program_status")
		return method, args, nil
	default:
		return "", nil, fmt.Errorf("invalid read kind %v", r.Kind())
	}
}

// batchEntries checks the outer envelope: a JSON object whose results member
// is an array with one entry per read.
func batchEntries(raw []byte, n int) ([]json.RawMessage, error) {
	var env map[string]json.RawMessage
	if err := json.Unmarshal(raw, &env); err != nil || env == nil {
		return nil, errors.New("reply is not a JSON object")
	}
	results, ok := env["results"]
	if !ok {
		return nil, errors.New("reply has no results")
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(results, &entries); err != nil || entries == nil {
		return nil, errors.New("results is not an array")
	}
	if len(entries) != n {
		return nil, fmt.Errorf("results has %d entries, want %d", len(entries), n)
	}
	return entries, nil
}

// batchResult turns one entry into a ReadResult. ReadBatch rejected every
// invalid kind before the process started, so r is one of the four reads.
func batchResult(r rex.Read, entry json.RawMessage) rex.ReadResult {
	ok, members, err := batchArm(entry)
	if err != nil {
		return failedRead(r, err)
	}
	switch r.Kind() {
	case rex.ReadKindSessionView:
		view, err := decodeBatchedView(ok, members)
		if err != nil {
			return failedRead(r, err)
		}
		return rex.ReadResult{View: view}
	case rex.ReadKindClients:
		clients, err := decodeBatchedClients(ok, members)
		if err != nil {
			return failedRead(r, err)
		}
		return rex.ReadResult{Clients: clients}
	case rex.ReadKindBlockProcess:
		info, err := decodeBatchedProcess(ok)
		if err != nil {
			return failedRead(r, err)
		}
		return rex.ReadResult{Process: info}
	case rex.ReadKindProgramStatus:
		status, err := decodeBatchedProgramStatus(ok)
		if err != nil {
			return failedRead(r, err)
		}
		return rex.ReadResult{Status: status}
	default:
		return failedRead(r, errors.New("unsupported read kind"))
	}
}

// failedRead is an opaque per-read failure. %v, not %w: nothing below
// ErrBatchRead may be matched.
func failedRead(r rex.Read, err error) rex.ReadResult {
	return rex.ReadResult{Err: fmt.Errorf("%w: %v %s: %v", rex.ErrBatchRead, r.Kind(), r.SessionID(), err)}
}

// batchArm checks one entry before anything is unmarshalled into a reply
// struct (unmarshalling null or {} into today's structs succeeds without
// populating them). An entry is usable only with exactly one arm: "ok" holding
// a JSON object, or "err" holding a string. It returns the ok object's bytes
// and members, or the entry's error.
func batchArm(entry json.RawMessage) (json.RawMessage, map[string]json.RawMessage, error) {
	var arms map[string]json.RawMessage
	if err := json.Unmarshal(entry, &arms); err != nil || arms == nil {
		return nil, nil, errors.New("result entry is not an object")
	}
	okRaw, hasOK := arms["ok"]
	errRaw, hasErr := arms["err"]
	switch {
	case hasOK && hasErr:
		return nil, nil, errors.New("result entry has both ok and err")
	case hasErr:
		var msg string
		if !isJSONString(errRaw) || json.Unmarshal(errRaw, &msg) != nil {
			return nil, nil, errors.New("result entry err is not a string")
		}
		return nil, nil, errors.New(msg) // Rex's own text: kept for logs, never parsed
	case hasOK:
		var members map[string]json.RawMessage
		if json.Unmarshal(okRaw, &members) != nil || members == nil {
			return nil, nil, errors.New("result entry ok is not an object")
		}
		return okRaw, members, nil
	default:
		return nil, nil, errors.New("result entry has neither ok nor err")
	}
}

func isJSONString(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) > 0 && t[0] == '"'
}

// decodeBatchedView requires a non-empty string session_id (an empty session's
// view may omit windows, so windows is not required), then decodes with the
// single call's decoder after the empty-array rewrite.
func decodeBatchedView(ok json.RawMessage, members map[string]json.RawMessage) (rex.SessionView, error) {
	var sid string
	raw, has := members["session_id"]
	if !has || !isJSONString(raw) || json.Unmarshal(raw, &sid) != nil || sid == "" {
		return rex.SessionView{}, errors.New("view reply has no session_id")
	}
	fixed, err := emptyObjectsAsArrays(ok, viewSlices)
	if err != nil {
		return rex.SessionView{}, err
	}
	return decodeSessionView(fixed)
}

// decodeBatchedClients requires a clients member that is an array or {} (the
// empty-array form): a wrong-shaped reply must not become an empty, successful
// client list.
func decodeBatchedClients(ok json.RawMessage, members map[string]json.RawMessage) ([]rex.ClientInfo, error) {
	raw, has := members["clients"]
	t := bytes.TrimSpace(raw)
	if !has || len(t) == 0 || (t[0] != '[' && t[0] != '{') {
		return nil, errors.New("client list reply has no clients array")
	}
	fixed, err := emptyObjectsAsArrays(ok, clientSlices)
	if err != nil {
		return nil, err
	}
	return decodeClients(fixed)
}

// decodeBatchedProcess rewrites an empty ancestors table to an empty slice and
// decodes with the single call's converter. Every object is a usable reply, as
// it is for the single call: a pane reported with no process information is
// "running, nothing known", never a decode error.
func decodeBatchedProcess(ok json.RawMessage) (rex.ProcessInfo, error) {
	fixed, err := emptyObjectsAsArrays(ok, processSlices)
	if err != nil {
		return rex.ProcessInfo{}, err
	}
	var reply blockProcessReply
	if err := json.Unmarshal(fixed, &reply); err != nil {
		return rex.ProcessInfo{}, err
	}
	return reply.info(), nil
}

// decodeBatchedProgramStatus rewrites an empty records table to an empty slice
// and decodes with the single call's converter, including its updated_at
// parse: a record the single call rejects is a per-read failure, not a status.
func decodeBatchedProgramStatus(ok json.RawMessage) (rex.ProgramStatus, error) {
	fixed, err := emptyObjectsAsArrays(ok, statusSlices)
	if err != nil {
		return rex.ProgramStatus{}, err
	}
	var reply programStatusReply
	if err := json.Unmarshal(fixed, &reply); err != nil {
		return rex.ProgramStatus{}, err
	}
	return reply.status()
}

// emptyObjectsAsArrays rewrites {} to [] at each listed slice position of a
// batched ok object and re-encodes it. Only an empty object is rewritten: a
// non-empty object at a slice position stays and fails the shared decoder.
// Numbers stay json.Number, so an int64 revision survives the round trip.
// The single-call path never runs this.
func emptyObjectsAsArrays(ok json.RawMessage, paths [][]string) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(ok))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	for _, p := range paths {
		v = arraysAt(v, p)
	}
	return json.Marshal(v)
}

// arraysAt applies the rewrite along one path.
func arraysAt(v any, path []string) any {
	if len(path) == 0 {
		return v
	}
	if path[0] == "*" {
		if arr, ok := v.([]any); ok {
			for i := range arr {
				arr[i] = arraysAt(arr[i], path[1:])
			}
		}
		return v
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return v
	}
	child, has := obj[path[0]]
	if !has {
		return v
	}
	if len(path) == 1 {
		if m, isObj := child.(map[string]any); isObj && len(m) == 0 {
			obj[path[0]] = []any{}
		}
		return v
	}
	obj[path[0]] = arraysAt(child, path[1:])
	return v
}
