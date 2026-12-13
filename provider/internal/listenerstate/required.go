package listenerstate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"
)

// checkRequiredKeys walks the document's shape and rejects any object that is
// missing a key the contract requires. encoding/json leaves a missing key at
// its zero value, so a decode alone cannot tell `"revision": 0` from an absent
// revision. R2 requires the latter to reject the whole file; this walk is that
// check. Unknown keys are rejected by Parse's DisallowUnknownFields decoder.
//
// The walk also checks the declared scalar types and bounds. A decode alone
// cannot reject `"label": ""`, `"label": null` or `"pid": -1`: the first two
// land on the string zero value and the last is a valid integer. R2 makes each
// of those a whole-file rejection, so the scalar helpers below run while the
// raw value is still distinguishable from a decoded zero value.
func checkRequiredKeys(data []byte) error {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(data, &envelope); err != nil {
		return fmt.Errorf("listenerstate: document is not an object: %w", err)
	}
	if err := requireKeys(envelope, "envelope", "schema", "build_id", "published_at", "sessions", "blocks"); err != nil {
		return err
	}
	if err := requireString(envelope, "envelope", "build_id", true); err != nil {
		return err
	}

	sessions, err := objectEntries(envelope["sessions"])
	if err != nil {
		return fmt.Errorf("listenerstate: sessions: %w", err)
	}
	for id, raw := range sessions {
		where := "session " + id
		obj, err := object(raw, where)
		if err != nil {
			return err
		}
		if err := requireKeys(obj, where, "label", "revision", "read_at", "active_window_id", "clients", "windows"); err != nil {
			return err
		}
		if err := requireString(obj, where, "label", true); err != nil {
			return err
		}
		if err := requireString(obj, where, "active_window_id", true); err != nil {
			return err
		}
		if err := checkClients(obj["clients"], where+" clients"); err != nil {
			return err
		}
		windows, err := arrayEntries(obj["windows"])
		if err != nil {
			return fmt.Errorf("listenerstate: %s windows: %w", where, err)
		}
		for i, raw := range windows {
			if err := checkWindow(raw, fmt.Sprintf("%s window[%d]", where, i)); err != nil {
				return err
			}
		}
	}

	blocks, err := objectEntries(envelope["blocks"])
	if err != nil {
		return fmt.Errorf("listenerstate: blocks: %w", err)
	}
	for id, raw := range blocks {
		where := "block " + id
		obj, err := object(raw, where)
		if err != nil {
			return err
		}
		if err := requireKeys(obj, where, "read_at", "process", "program_status"); err != nil {
			return err
		}
		if err := checkProcess(obj["process"], where+" process"); err != nil {
			return err
		}
		if !isNull(obj["program_status"]) {
			if err := checkProgramStatus(obj["program_status"], where+" program_status"); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkClients walks the session's clients field. The contract makes it a
// required key in one of three states: null (unknown), an array of
// {client_id, kind} objects (a successful read), or [] (a definite "no
// clients"). An object, a null element, or a client without client_id rejects.
func checkClients(raw json.RawMessage, where string) error {
	if isNull(raw) {
		return nil
	}
	clients, err := arrayEntries(raw)
	if err != nil {
		return fmt.Errorf("listenerstate: %s %w", where, err)
	}
	for i, entry := range clients {
		clientWhere := fmt.Sprintf("%s[%d]", where, i)
		client, err := object(entry, clientWhere)
		if err != nil {
			return err
		}
		if err := requireKeys(client, clientWhere, "client_id", "kind"); err != nil {
			return err
		}
		if err := requireString(client, clientWhere, "client_id", true); err != nil {
			return err
		}
		if err := requireString(client, clientWhere, "kind", false); err != nil {
			return err
		}
	}
	return nil
}

// checkProgramStatus walks the block's program_status field. It is required and
// either null (unknown) or {read_at, records}; records is an array, never null,
// so a successful empty read is [] and a failure is the field's null. Every
// record carries exactly id, state, kind and updated_at, where updated_at is an
// RFC 3339 string or null.
func checkProgramStatus(raw json.RawMessage, where string) error {
	obj, err := object(raw, where)
	if err != nil {
		return err
	}
	if err := requireKeys(obj, where, "read_at", "records"); err != nil {
		return err
	}
	if _, err := requireTime(obj, where, "read_at"); err != nil {
		return err
	}
	records, err := arrayEntries(obj["records"])
	if err != nil {
		return fmt.Errorf("listenerstate: %s records %w", where, err)
	}
	for i, entry := range records {
		recordWhere := fmt.Sprintf("%s record[%d]", where, i)
		record, err := object(entry, recordWhere)
		if err != nil {
			return err
		}
		if err := requireKeys(record, recordWhere, "id", "state", "kind", "updated_at"); err != nil {
			return err
		}
		for _, key := range []string{"id", "state", "kind"} {
			if err := requireString(record, recordWhere, key, false); err != nil {
				return err
			}
		}
		if isNull(record["updated_at"]) {
			continue
		}
		if _, err := requireTime(record, recordWhere, "updated_at"); err != nil {
			return err
		}
	}
	return nil
}

func checkWindow(raw json.RawMessage, where string) error {
	obj, err := object(raw, where)
	if err != nil {
		return err
	}
	if err := requireKeys(obj, where, "window_id", "label", "focused_block_id", "layers"); err != nil {
		return err
	}
	for _, key := range []string{"window_id", "label", "focused_block_id"} {
		if err := requireString(obj, where, key, true); err != nil {
			return err
		}
	}
	layers, err := arrayEntries(obj["layers"])
	if err != nil {
		return fmt.Errorf("listenerstate: %s layers: %w", where, err)
	}
	for i, raw := range layers {
		layerWhere := fmt.Sprintf("%s layer[%d]", where, i)
		layer, err := object(raw, layerWhere)
		if err != nil {
			return err
		}
		if err := requireKeys(layer, layerWhere, "blocks"); err != nil {
			return err
		}
		refs, err := arrayEntries(layer["blocks"])
		if err != nil {
			return fmt.Errorf("listenerstate: %s blocks: %w", layerWhere, err)
		}
		for j, raw := range refs {
			refWhere := fmt.Sprintf("%s block[%d]", layerWhere, j)
			ref, err := object(raw, refWhere)
			if err != nil {
				return err
			}
			if err := requireKeys(ref, refWhere, "block_id", "flavor", "label", "owner", "creator_name", "host_id"); err != nil {
				return err
			}
			for _, key := range []string{"block_id", "flavor"} {
				if err := requireString(ref, refWhere, key, true); err != nil {
					return err
				}
			}
			for _, key := range []string{"label", "owner", "creator_name", "host_id"} {
				if err := requireString(ref, refWhere, key, false); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func checkProcess(raw json.RawMessage, where string) error {
	obj, err := object(raw, where)
	if err != nil {
		return err
	}
	if err := requireKeys(obj, where, "child", "foreground", "ancestors", "last_exit", "home"); err != nil {
		return err
	}
	if err := requireString(obj, where, "home", false); err != nil {
		return err
	}
	for _, key := range []string{"child", "foreground"} {
		if isNull(obj[key]) {
			continue
		}
		if err := checkProcInfo(obj[key], where+" "+key); err != nil {
			return err
		}
	}
	ancestors, err := arrayEntries(obj["ancestors"])
	if err != nil {
		return fmt.Errorf("listenerstate: %s ancestors: %w", where, err)
	}
	for i, raw := range ancestors {
		if err := checkProcInfo(raw, fmt.Sprintf("%s ancestors[%d]", where, i)); err != nil {
			return err
		}
	}
	if !isNull(obj["last_exit"]) {
		exitWhere := where + " last_exit"
		exit, err := object(obj["last_exit"], exitWhere)
		if err != nil {
			return err
		}
		if err := requireKeys(exit, exitWhere, "exit_code"); err != nil {
			return err
		}
		if _, err := requireInteger(exit, exitWhere, "exit_code"); err != nil {
			return err
		}
		if err := optionalString(exit, exitWhere, "error"); err != nil {
			return err
		}
	}
	return nil
}

func checkProcInfo(raw json.RawMessage, where string) error {
	obj, err := object(raw, where)
	if err != nil {
		return err
	}
	if err := requireKeys(obj, where, "pid", "name", "argv0", "path"); err != nil {
		return err
	}
	pid, err := requireInteger(obj, where, "pid")
	if err != nil {
		return err
	}
	if pid < 0 {
		return fmt.Errorf("listenerstate: %s.pid = %d, want at least 0", where, pid)
	}
	if err := requireString(obj, where, "name", true); err != nil {
		return err
	}
	for _, key := range []string{"argv0", "path"} {
		if err := requireString(obj, where, key, false); err != nil {
			return err
		}
	}
	return nil
}

// requireString checks that key is present and holds a JSON string. A JSON
// null is not a string: encoding/json decodes it into the empty string without
// an error, so the raw value is inspected first. nonEmpty rejects "" for the
// fields the schema declares with minLength 1.
func requireString(obj map[string]json.RawMessage, where, key string, nonEmpty bool) error {
	raw, ok := obj[key]
	if !ok {
		return fmt.Errorf("listenerstate: %s is missing required key %q", where, key)
	}
	if isNull(raw) {
		return fmt.Errorf("listenerstate: %s.%s is null, want a string", where, key)
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return fmt.Errorf("listenerstate: %s.%s is not a string: %w", where, key, err)
	}
	if nonEmpty && s == "" {
		return fmt.Errorf("listenerstate: %s.%s is empty, want a nonempty string", where, key)
	}
	return nil
}

// optionalString applies requireString's type check to a key the schema does
// not require, leaving an absent key valid.
func optionalString(obj map[string]json.RawMessage, where, key string) error {
	if _, ok := obj[key]; !ok {
		return nil
	}
	return requireString(obj, where, key, false)
}

// requireInteger checks that key is present and holds a JSON integer, and
// returns it. encoding/json decodes a JSON null into an int64 without an error,
// leaving the zero value, so null is rejected explicitly.
func requireInteger(obj map[string]json.RawMessage, where, key string) (int64, error) {
	raw, ok := obj[key]
	if !ok {
		return 0, fmt.Errorf("listenerstate: %s is missing required key %q", where, key)
	}
	if isNull(raw) {
		return 0, fmt.Errorf("listenerstate: %s.%s is null, want an integer", where, key)
	}
	var n int64
	if err := json.Unmarshal(raw, &n); err != nil {
		return 0, fmt.Errorf("listenerstate: %s.%s is not an integer: %w", where, key, err)
	}
	return n, nil
}

// requireTime checks that key is present and holds an RFC 3339 timestamp. A
// null is rejected: only the places that name a nullable time accept one.
func requireTime(obj map[string]json.RawMessage, where, key string) (time.Time, error) {
	raw, ok := obj[key]
	if !ok {
		return time.Time{}, fmt.Errorf("listenerstate: %s is missing required key %q", where, key)
	}
	if isNull(raw) {
		return time.Time{}, fmt.Errorf("listenerstate: %s.%s is null, want an RFC 3339 timestamp", where, key)
	}
	var t time.Time
	if err := json.Unmarshal(raw, &t); err != nil {
		return time.Time{}, fmt.Errorf("listenerstate: %s.%s is not an RFC 3339 timestamp: %w", where, key, err)
	}
	return t, nil
}

func requireKeys(obj map[string]json.RawMessage, where string, keys ...string) error {
	for _, key := range keys {
		if _, ok := obj[key]; !ok {
			return fmt.Errorf("listenerstate: %s is missing required key %q", where, key)
		}
	}
	return nil
}

func object(raw json.RawMessage, where string) (map[string]json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, fmt.Errorf("listenerstate: %s is not an object: %w", where, err)
	}
	if obj == nil {
		return nil, fmt.Errorf("listenerstate: %s is not an object", where)
	}
	return obj, nil
}

func objectEntries(raw json.RawMessage) (map[string]json.RawMessage, error) {
	return object(raw, "value")
}

// arrayEntries decodes one required array field. A JSON null decodes to a nil
// slice, which is rejected: the contract requires an array there, and only []
// is an empty array. A JSON [] decodes to a non-nil empty slice.
func arrayEntries(raw json.RawMessage) ([]json.RawMessage, error) {
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err != nil {
		return nil, fmt.Errorf("is not an array: %w", err)
	}
	if arr == nil {
		return nil, fmt.Errorf("is not an array")
	}
	return arr, nil
}

func isNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}
