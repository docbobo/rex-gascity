// Package listenerstate is the reader side of the per-city listener's state
// file: the versioned document ADR-0043 has the listener publish and the
// provider read instead of launching rex. It is a cache, never a record.
//
// The package is pure data plus the rejection rules: it imports no Rex client,
// no gc package and no provider state, and reads no environment. The caller
// passes the build id and the freshness bound in.
package listenerstate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

// SchemaV1 is the only document version this package describes. Any other
// value is rejected whole (R1).
const SchemaV1 = "rex.listener.state.v1"

// State is one published document: the envelope plus both keyed sections.
type State struct {
	Schema      string             `json:"schema"`
	BuildID     string             `json:"build_id"`
	PublishedAt time.Time          `json:"published_at"`
	Sessions    map[string]Session `json:"sessions"`
	Blocks      map[string]Block   `json:"blocks"`
}

// Session is the structure state of one Rex session, keyed by session_id.
type Session struct {
	Label          string   `json:"label"`
	Revision       int64    `json:"revision"`
	ReadAt         time.Time `json:"read_at"`
	ActiveWindowID string   `json:"active_window_id"`
	Windows        []Window `json:"windows"`
}

// Window is one window in a session view.
type Window struct {
	WindowID       string  `json:"window_id"`
	Label          string  `json:"label"`
	FocusedBlockID string  `json:"focused_block_id"`
	Layers         []Layer `json:"layers"`
}

// Layer is one layer of a window.
type Layer struct {
	Blocks []BlockRef `json:"blocks"`
}

// BlockRef is the session.view entry for one block.
type BlockRef struct {
	BlockID     string `json:"block_id"`
	Flavor      string `json:"flavor"`
	Label       string `json:"label"`
	Owner       string `json:"owner"`
	CreatorName string `json:"creator_name"`
	HostID      string `json:"host_id"`
}

// Block is the process state of one block, keyed by block_id.
type Block struct {
	ReadAt  time.Time `json:"read_at"`
	Process Process   `json:"process"`
}

// Process is the block.method process snapshot, minus generation.
type Process struct {
	Child      *ProcInfo  `json:"child"`
	Foreground *ProcInfo  `json:"foreground"`
	Ancestors  []ProcInfo `json:"ancestors"`
	LastExit   *ExitInfo  `json:"last_exit"`
	Home       string     `json:"home"`
}

// ProcInfo is one process in the snapshot.
type ProcInfo struct {
	PID   int64  `json:"pid"`
	Name  string `json:"name"`
	Argv0 string `json:"argv0"`
	Path  string `json:"path"`
}

// ExitInfo is the last exit a block observed.
type ExitInfo struct {
	ExitCode int64  `json:"exit_code"`
	Error    string `json:"error"`
}

// Parse accepts one document. It is the only acceptance point: a document is
// either rejected whole or returned fully populated (R2).
//
// Rejection order is shape, then version, then identity:
//   - a torn document, an unknown key anywhere, or a missing required key is a
//     shape rejection (R1, R2);
//   - a schema other than SchemaV1 is a version rejection (R1);
//   - an empty build id, an impossible revision, or a zero timestamp is an
//     identity rejection (R4, R7, REQ-009).
//
// Every error path returns State{}, so a caller cannot act on partial state.
func Parse(data []byte) (State, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var st State
	if err := dec.Decode(&st); err != nil {
		return State{}, fmt.Errorf("listenerstate: %w", err)
	}
	if tok, err := dec.Token(); err != io.EOF {
		if err == nil {
			return State{}, fmt.Errorf("listenerstate: trailing token %v after the document", tok)
		}
		return State{}, fmt.Errorf("listenerstate: trailing data after the document: %w", err)
	}
	if err := checkRequiredKeys(data); err != nil {
		return State{}, err
	}
	if st.Schema != SchemaV1 {
		return State{}, fmt.Errorf("listenerstate: unsupported schema %q, want %q", st.Schema, SchemaV1)
	}
	if st.BuildID == "" {
		return State{}, fmt.Errorf("listenerstate: build_id is empty")
	}
	if st.PublishedAt.IsZero() {
		return State{}, fmt.Errorf("listenerstate: published_at is missing or zero")
	}
	if st.Sessions == nil {
		return State{}, fmt.Errorf("listenerstate: sessions is missing")
	}
	if st.Blocks == nil {
		return State{}, fmt.Errorf("listenerstate: blocks is missing")
	}
	for id, session := range st.Sessions {
		if session.Revision <= 0 {
			return State{}, fmt.Errorf("listenerstate: session %q has no positive revision", id)
		}
		if session.ReadAt.IsZero() {
			return State{}, fmt.Errorf("listenerstate: session %q has no read_at", id)
		}
	}
	for id, block := range st.Blocks {
		if block.ReadAt.IsZero() {
			return State{}, fmt.Errorf("listenerstate: block %q has no read_at", id)
		}
	}
	return st, nil
}
