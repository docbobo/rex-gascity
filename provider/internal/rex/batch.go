package rex

import (
	"context"
	"errors"
	"fmt"
)

// ErrBatchRead marks one read inside a batch that Rex answered with an error,
// or whose reply did not decode. It is opaque on purpose: inside a script Rex
// reports a failed call only as an untyped string, and nothing branches on
// that text. It never matches ErrNotFound or ErrUnavailable. A caller that
// needs a classified error repeats the read as a single call.
var ErrBatchRead = errors.New("rex: batched read failed")

// ReadKind names one read-only Rex read. The zero value names no read.
type ReadKind int

const (
	// ReadKindSessionView is session.view for one session.
	ReadKindSessionView ReadKind = iota + 1
	// ReadKindClients is session.list_clients for one session.
	ReadKindClients
)

// Valid reports whether k names a read.
func (k ReadKind) Valid() bool {
	return k == ReadKindSessionView || k == ReadKindClients
}

// String is the short name tests and logs use: "view" or "clients".
func (k ReadKind) String() string {
	switch k {
	case ReadKindSessionView:
		return "view"
	case ReadKindClients:
		return "clients"
	default:
		return fmt.Sprintf("ReadKind(%d)", int(k))
	}
}

// Read is one typed, read-only Rex read. Its fields are unexported, so a valid
// Read comes only from ReadSessionView or ReadClients: no caller can name a
// method string, and the set of reads is closed and read-only by construction.
// Implementations in other packages dispatch on Kind and SessionID.
type Read struct {
	kind ReadKind
	sid  SessionID
}

// ReadSessionView reads sid's session.view.
func ReadSessionView(sid SessionID) Read { return Read{kind: ReadKindSessionView, sid: sid} }

// ReadClients reads sid's session.list_clients.
func ReadClients(sid SessionID) Read { return Read{kind: ReadKindClients, sid: sid} }

// Kind is the read's kind; the zero Read has an invalid kind.
func (r Read) Kind() ReadKind { return r.kind }

// SessionID is the session the read addresses.
func (r Read) SessionID() SessionID { return r.sid }

// ReadResult is one read's answer. For a nil Err, the field for the read's
// kind holds the decoded value (View for a view, Clients for a client list).
// For a non-nil Err the value fields are zero and must not be read.
type ReadResult struct {
	View    SessionView
	Clients []ClientInfo
	Err     error
}

// BatchReader is an optional capability of a Client: it runs several reads in
// one Rex invocation. Results are in read order, one per read. The error is
// non-nil only when the whole invocation failed (spawn, non-zero exit,
// undecodable envelope, or an invalid Read); then there are no results. A
// per-read failure is that result's Err, wrapping ErrBatchRead. It is not part
// of Client, which stays one method per Rex operation (ADR-0043).
type BatchReader interface {
	ReadBatch(ctx context.Context, reads []Read) ([]ReadResult, error)
}

// BatchScript is the one Lua script a BatchReader runs through
// `rex do -e <script> --args <json> --json`. It holds no policy and no
// identifier: the calls arrive as --args JSON,
// {"calls":[{"method":"…","args":{…}}, …]}. cli.Client and the fake rex
// binary both read it from here, so there is exactly one copy.
const BatchScript = `local out = {}
for i, c in ipairs(rex.args.calls) do
  local r, e = rex.call(c.method, c.args)
  if r ~= nil then out[i] = { ok = r } else out[i] = { err = tostring(e) } end
end
return { results = out }
`
