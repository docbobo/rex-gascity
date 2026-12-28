package main

import (
	"errors"
	"fmt"
	"io"

	"github.com/docbobo/rex-gascity/internal/provider"
	"github.com/docbobo/rex-gascity/internal/rex"
)

// wireContext is the input a row needs to render an op's wire result: the op
// name and, when the op takes one, the session name from its first argument.
type wireContext struct {
	op      string
	session string
}

// emitFunc writes one row's wire result to the op's streams.
type emitFunc func(c wireContext, err error, stdout, stderr io.Writer)

// opErrorRow is one exception to an op's default wire result: an error identity
// (probe plus match) and the code and bytes it selects. The probe doubles as
// the matrix test's input, so a row cannot be declared without a concrete error
// to exercise.
type opErrorRow struct {
	probe error
	match func(error) bool
	code  int
	emit  emitFunc
}

// isRow declares a row selected by errors.Is(target).
func isRow(target error, code int, emit emitFunc) opErrorRow {
	return opErrorRow{
		probe: target,
		match: func(err error) bool { return errors.Is(err, target) },
		code:  code,
		emit:  emit,
	}
}

// asRow declares a row selected by errors.As for T.
func asRow[T error](probe T, code int, emit emitFunc) opErrorRow {
	return opErrorRow{
		probe: probe,
		match: func(err error) bool {
			var target T
			return errors.As(err, &target)
		},
		code: code,
		emit: emit,
	}
}

// inputOutcomeProbe is the representative typed outcome the exit-80 row
// matches. It is the probe the matrix test feeds back through the renderer.
var inputOutcomeProbe = &provider.InputOutcomeError{Outcome: "gone", Detail: "pane gone"}

// inputOutcomeRows is the shared exit-80 row of the four driving input ops.
// The typed outcome is built by inputPolicies, so the table only renders it.
var inputOutcomeRows = []opErrorRow{
	asRow(inputOutcomeProbe, exitInputOutcome, emitInputOutcome),
}

var startRows = []opErrorRow{
	isRow(provider.ErrFreshCollision, exitFreshCollision, emitFormat(func(c wireContext, _ error) string {
		return fmt.Sprintf("session %q already exists (fresh_only)", c.session)
	})),
	isRow(rex.ErrUnavailable, exitTempFail, emitErrorText),
	isRow(provider.ErrAlreadyRunning, exitFail, emitFormat(func(c wireContext, _ error) string {
		return fmt.Sprintf("session %q already running", c.session)
	})),
}

// opErrors declares every non-default wire result per op. A nil entry states
// that the op answers only the default row; the matrix test requires one entry
// per op in ops, so a new op cannot ship without a decision.
var opErrors = map[string][]opErrorRow{
	"start":     startRows,
	"provision": startRows,
	"launch":    startRows,
	"peek": {
		isRow(provider.ErrNoScreen, exitNoScreen, emitFormat(func(c wireContext, _ error) string {
			return fmt.Sprintf("no screen for '%s'", c.session)
		})),
	},
	"server-stop": {
		isRow(provider.ErrNoServerRecord, exitUnknown, emitErrorText),
	},

	// The four driving input ops share the exit-80 row.
	"nudge":            inputOutcomeRows,
	"send-keys":        inputOutcomeRows,
	"interrupt":        inputOutcomeRows,
	"clear-scrollback": inputOutcomeRows,

	// Default-only decisions, stated so a new op cannot be added silently.
	"stop":              nil,
	"attach":            nil,
	"is-running":        nil,
	"process-alive":     nil,
	"list-running":      nil,
	"get-last-activity": nil,
	"idle":              nil,
	"program-status":    nil,
	"is-attached":       nil,
	"set-meta":          nil,
	"get-meta":          nil,
	"remove-meta":       nil,
	"observe":           nil,
	"inventory":         nil,
	"kill-object":       nil,
}

// wireSession is the session name a row interpolates: the op's first argument
// when it takes one, empty otherwise.
func wireSession(rest []string) string {
	if len(rest) == 0 {
		return ""
	}
	return rest[0]
}

// renderOpError applies the op's row table to err: the first matching row wins;
// no match is the default exit 1 with the prefixed error text.
func renderOpError(c wireContext, err error, stdout, stderr io.Writer) int {
	for _, row := range opErrors[c.op] {
		if row.match(err) {
			row.emit(c, err, stdout, stderr)
			return row.code
		}
	}
	fmt.Fprintf(stderr, "gc-runtime-rex: %s: %v\n", c.op, err)
	return exitFail
}

// emitErrorText renders the error's own text under the op prefix.
func emitErrorText(c wireContext, err error, _ io.Writer, stderr io.Writer) {
	fmt.Fprintf(stderr, "gc-runtime-rex: %s: %v\n", c.op, err)
}

// emitFormat renders a row-specific message under the op prefix.
func emitFormat(format func(c wireContext, err error) string) emitFunc {
	return func(c wireContext, err error, _ io.Writer, stderr io.Writer) {
		fmt.Fprintf(stderr, "gc-runtime-rex: %s: %s\n", c.op, format(c, err))
	}
}

// emitInputOutcome renders the typed input outcome the provider built; the
// table never re-derives its word.
func emitInputOutcome(_ wireContext, err error, stdout, stderr io.Writer) {
	var outcome *provider.InputOutcomeError
	if !errors.As(err, &outcome) {
		fmt.Fprintf(stderr, "%v\n", err)
		return
	}
	writeInputOutcome(stdout, stderr, outcome.Outcome, outcome.Detail)
}
