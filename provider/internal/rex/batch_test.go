package rex_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/docbobo/rex-gascity/internal/rex"
)

// TestReadConstructorsCarryKindAndSession pins REQ-001: a Read comes only from
// a constructor, and other packages see its kind and session id through
// read-only accessors.
func TestReadConstructorsCarryKindAndSession(t *testing.T) {
	v := rex.ReadSessionView("session:a")
	if v.Kind() != rex.ReadKindSessionView || v.SessionID() != "session:a" {
		t.Errorf("ReadSessionView = %v %q, want view session:a", v.Kind(), v.SessionID())
	}
	c := rex.ReadClients("session:b")
	if c.Kind() != rex.ReadKindClients || c.SessionID() != "session:b" {
		t.Errorf("ReadClients = %v %q, want clients session:b", c.Kind(), c.SessionID())
	}
}

// TestZeroReadNamesNoRead pins that the zero Read is not a read, so a caller
// bug cannot become a `rex do` with an empty method.
func TestZeroReadNamesNoRead(t *testing.T) {
	var r rex.Read
	if r.Kind().Valid() {
		t.Errorf("zero Read kind %v is valid, want invalid", r.Kind())
	}
	for _, k := range []rex.ReadKind{rex.ReadKindSessionView, rex.ReadKindClients} {
		if !k.Valid() {
			t.Errorf("kind %v is not valid", k)
		}
	}
}

// TestBatchScriptHasNoPolicyOrIdentifiers pins REQ-002: one fixed script that
// loops over --args calls, with no identifier in its source.
func TestBatchScriptHasNoPolicyOrIdentifiers(t *testing.T) {
	for _, want := range []string{
		"for i, c in ipairs(rex.args.calls) do",
		"local r, e = rex.call(c.method, c.args)",
		"out[i] = { ok = r }",
		"out[i] = { err = tostring(e) }",
		"return { results = out }",
	} {
		if !strings.Contains(rex.BatchScript, want) {
			t.Errorf("BatchScript lacks %q", want)
		}
	}
	for _, banned := range []string{"session:", "block:", "window:", "session.view", "session.list_clients"} {
		if strings.Contains(rex.BatchScript, banned) {
			t.Errorf("BatchScript contains %q; methods and ids travel only in --args", banned)
		}
	}
}

// TestErrBatchReadIsNotAClassifiedError pins REQ-005: a per-read failure is
// opaque and never matches the exit-code classes.
func TestErrBatchReadIsNotAClassifiedError(t *testing.T) {
	err := fmt.Errorf("%w: view session:a: boom", rex.ErrBatchRead)
	if !errors.Is(err, rex.ErrBatchRead) {
		t.Errorf("err = %v, want it to wrap ErrBatchRead", err)
	}
	if errors.Is(err, rex.ErrNotFound) || errors.Is(err, rex.ErrUnavailable) {
		t.Errorf("err = %v matches a classified error", err)
	}
}
