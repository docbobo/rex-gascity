package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/docbobo/rex-gascity/internal/rex"
	"github.com/docbobo/rex-gascity/internal/rex/fakerex/fakestate"
)

// doCmd serves `rex do -e <script> --args <json> --json` for exactly one
// script, rex.BatchScript, so a drifted script fails loudly (exit 2) instead of
// being emulated. Each call runs through the same fault and method code as
// `api call`, and the reply looks like real Rex's after Lua: one entry per
// call, {"ok":…} or {"err":"<string>"}, empty arrays as {} and nulls dropped.
// A FaultUnreachable on any call fails the whole invocation with exit 4; what
// real Rex does for a server lost mid-script is unverified
// (docs/REX-CONTRACT.md §8.1).
func doCmd(dir string, args []string, stdout io.Writer) error {
	if len(args) != 5 || args[0] != "-e" || args[2] != "--args" || args[4] != "--json" {
		return fmt.Errorf("%w: usage: do -e <script> --args <json> --json", fakestate.ErrBadRequest)
	}
	if args[1] != rex.BatchScript {
		return fmt.Errorf("%w: fake rex: unsupported script", fakestate.ErrBadRequest)
	}
	var in struct {
		Calls []struct {
			Method string         `json:"method"`
			Args   map[string]any `json:"args"`
		} `json:"calls"`
	}
	if err := json.Unmarshal([]byte(args[3]), &in); err != nil {
		return fmt.Errorf("%w: invalid --args JSON: %v", fakestate.ErrBadRequest, err)
	}
	results := make([]any, 0, len(in.Calls))
	for i, c := range in.Calls {
		reply, err := scriptCall(dir, c.Method, c.Args)
		if errors.Is(err, errUnreachable) {
			return err
		}
		if err != nil {
			results = append(results, map[string]any{"err": streamError(i, err)})
			continue
		}
		results = append(results, map[string]any{"ok": reply})
	}
	out, err := luaShape(map[string]any{"results": results})
	if err != nil {
		return err
	}
	return printJSON(stdout, out)
}

// scriptCall is one rex.call inside the script: the `api call` path without
// the printing, so per-method faults apply inside a batch.
func scriptCall(dir, method string, args map[string]any) (any, error) {
	if args == nil {
		args = map[string]any{}
	}
	if !knownMethod(method) {
		return nil, fmt.Errorf("%w: no such method %q", fakestate.ErrNotFound, method)
	}
	// Rex rejects the nil UUID with a 400 inside a script but with a 404
	// through `api call`; only this path sees the script form
	// (docs/REX-CONTRACT.md §8.1).
	if str(args, "session_id") == nilSessionID {
		return nil, fmt.Errorf("%w: session_id is required", fakestate.ErrBadRequest)
	}
	key := method
	if key == "block.method" {
		key += "." + str(args, "method")
	}
	reply, garbled, err := applyFault(dir, key, func() (any, error) { return call(dir, method, args) })
	if err != nil {
		return nil, err
	}
	if garbled {
		return "garbled reply", nil // a non-object ok: the client must reject it
	}
	if reply == nil {
		return map[string]any{}, nil
	}
	return reply, nil
}

// streamError renders a failed call the way rex.call reports it inside a
// script: an untyped string the provider never parses.
func streamError(i int, err error) string {
	status, code := 500, "internal_error"
	switch {
	case errors.Is(err, fakestate.ErrNotFound):
		status, code = 404, "not_found"
	case errors.Is(err, fakestate.ErrBadRequest):
		status, code = 400, "bad_request"
	}
	return fmt.Sprintf("stream response %q failed: %v (status=%d code=%s)", fmt.Sprintf("control-%d", i+1), err, status, code)
}

// luaShape round-trips v the way a value passes through Lua: an empty array
// becomes {} (one table type) and a null member disappears (no null).
func luaShape(v any) (any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var generic any
	if err := dec.Decode(&generic); err != nil {
		return nil, err
	}
	return luaValue(generic), nil
}

func luaValue(v any) any {
	switch t := v.(type) {
	case []any:
		if len(t) == 0 {
			return map[string]any{}
		}
		for i := range t {
			t[i] = luaValue(t[i])
		}
		return t
	case map[string]any:
		for k, x := range t {
			if x == nil {
				delete(t, k)
				continue
			}
			t[k] = luaValue(x)
		}
		return t
	default:
		return v
	}
}

// nilSessionID is the all-zero UUID. Real ids are never nil; Rex answers it
// with a 400 inside a script and a 404 through `api call`.
const nilSessionID = "session:00000000-0000-0000-0000-000000000000"
