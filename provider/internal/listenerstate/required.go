package listenerstate

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// checkRequiredKeys walks the document's shape and rejects any object that is
// missing a key the contract requires. encoding/json leaves a missing key at
// its zero value, so a decode alone cannot tell `"revision": 0` from an absent
// revision. R2 requires the latter to reject the whole file; this walk is that
// check. Unknown keys are rejected by Parse's DisallowUnknownFields decoder.
func checkRequiredKeys(data []byte) error {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(data, &envelope); err != nil {
		return fmt.Errorf("listenerstate: document is not an object: %w", err)
	}
	if err := requireKeys(envelope, "envelope", "schema", "build_id", "published_at", "sessions", "blocks"); err != nil {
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
		if err := requireKeys(obj, where, "label", "revision", "read_at", "active_window_id", "windows"); err != nil {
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
		if err := requireKeys(obj, where, "read_at", "process"); err != nil {
			return err
		}
		if err := checkProcess(obj["process"], where+" process"); err != nil {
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
		exit, err := object(obj["last_exit"], where+" last_exit")
		if err != nil {
			return err
		}
		if err := requireKeys(exit, where+" last_exit", "exit_code"); err != nil {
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
	return requireKeys(obj, where, "pid", "name", "argv0", "path")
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

func arrayEntries(raw json.RawMessage) ([]json.RawMessage, error) {
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err != nil {
		return nil, fmt.Errorf("is not an array: %w", err)
	}
	if arr == nil && !isNull(raw) {
		return nil, fmt.Errorf("is not an array")
	}
	return arr, nil
}

func isNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}
