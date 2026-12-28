package main

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"sort"
	"testing"

	"github.com/docbobo/rex-gascity/internal/provider"
	"github.com/docbobo/rex-gascity/internal/rex"
)

// matrixSession is the session name every matrix row interpolates.
const matrixSession = "rex-dog"

// wantWire is one row's expected wire result: the process exit code and the
// exact bytes on each stream.
type wantWire struct {
	code   int
	stdout string
	stderr string
}

// matrixCase is one declared row of the op-error matrix: the op it belongs to,
// the error identity its probe represents, and the exact wire result it must
// answer.
type matrixCase struct {
	op    string
	probe error
	want  wantWire
}

// matrixCases is the specification of record for this table: every non-default
// wire result and the op it belongs to. TestOpErrorMatrix fails when opErrors
// disagrees with it in either direction.
func matrixCases() []matrixCase {
	// inputOutcome is the exit-80 wire result shared by the four driving input
	// ops. Each op declares its own row, so a missing row on one op fails even
	// while the shared implementation stays valid.
	inputOutcome := wantWire{
		code:   exitInputOutcome,
		stdout: "{\"outcome\":\"gone\",\"detail\":\"pane gone\"}\n",
		stderr: "gone: pane gone\n",
	}
	var cases []matrixCase
	for _, op := range []string{"start", "provision", "launch"} {
		cases = append(cases, matrixCase{
			op:    op,
			probe: provider.ErrFreshCollision,
			want: wantWire{
				code:   exitFreshCollision,
				stderr: "gc-runtime-rex: " + op + ": session \"rex-dog\" already exists (fresh_only)\n",
			},
		},
			matrixCase{
				op:    op,
				probe: rex.ErrUnavailable,
				want: wantWire{
					code:   exitTempFail,
					stderr: fmt.Sprintf("gc-runtime-rex: %s: matrix: %v\n", op, rex.ErrUnavailable),
				},
			},
			matrixCase{
				op:    op,
				probe: provider.ErrAlreadyRunning,
				want: wantWire{
					code:   exitFail,
					stderr: "gc-runtime-rex: " + op + ": session \"rex-dog\" already running\n",
				},
			})
	}
	return append(cases, []matrixCase{
		{
			op:    "peek",
			probe: provider.ErrNoScreen,
			want: wantWire{
				code:   exitNoScreen,
				stderr: "gc-runtime-rex: peek: no screen for 'rex-dog'\n",
			},
		},
		{
			op:    "server-stop",
			probe: provider.ErrNoServerRecord,
			want: wantWire{
				code:   exitUnknown,
				stderr: fmt.Sprintf("gc-runtime-rex: server-stop: matrix: %v\n", provider.ErrNoServerRecord),
			},
		},
		{op: "nudge", probe: inputOutcomeProbe, want: inputOutcome},
		{op: "send-keys", probe: inputOutcomeProbe, want: inputOutcome},
		{op: "interrupt", probe: inputOutcomeProbe, want: inputOutcome},
		{op: "clear-scrollback", probe: inputOutcomeProbe, want: inputOutcome},
	}...)
}

// assertWire renders probe through op's row table and asserts the exact wire
// result. probe is wrapped, the way a provider layer wraps a sentinel.
func assertWire(t *testing.T, op string, probe error, want wantWire) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	err := fmt.Errorf("matrix: %w", probe)
	code := renderOpError(wireContext{op: op, session: matrixSession}, err, &stdout, &stderr)
	if code != want.code {
		t.Errorf("%s/%v: code = %d, want %d (stderr %q)", op, probe, code, want.code, stderr.String())
	}
	if got := stdout.String(); got != want.stdout {
		t.Errorf("%s/%v: stdout = %q, want %q", op, probe, got, want.stdout)
	}
	if got := stderr.String(); got != want.stderr {
		t.Errorf("%s/%v: stderr = %q, want %q", op, probe, got, want.stderr)
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// TestOpErrorMatrix is the exhaustive spec for the wire result of a failing op.
// It fails when an op has no mapping decision, when a declared row has no
// expectation, when an expectation has no declared row, and when any row or
// default row answers different bytes than the specification.
func TestOpErrorMatrix(t *testing.T) {
	cases := matrixCases()

	// 1. Registration guard: the table decides for exactly the registered ops.
	if got, want := sortedKeys(opErrors), sortedKeys(ops); !slices.Equal(got, want) {
		t.Fatalf("opErrors keys %v != ops keys %v (an op %q has no error-mapping decision)",
			got, want, firstDifference(want, got))
	}

	// 2. The declared matrix itself, rendered independently of the table
	//    iteration, so a started row cannot satisfy it by accident.
	type matrixKey struct {
		op    string
		probe error
	}
	spec := make(map[matrixKey]wantWire, len(cases))
	for _, c := range cases {
		spec[matrixKey{c.op, c.probe}] = c.want
		assertWire(t, c.op, c.probe, c.want)
	}

	// 3. Every declared row has an expectation, and every expectation has a
	//    declared row on the op it names. Coverage is keyed by both op and
	//    probe: two ops may share a row, but neither inherits the other's
	//    expectation when its own row is missing.
	declared := make(map[matrixKey]struct{})
	for _, op := range sortedKeys(opErrors) {
		for _, row := range opErrors[op] {
			key := matrixKey{op, row.probe}
			declared[key] = struct{}{}
			want, ok := spec[key]
			if !ok {
				t.Fatalf("row %s/%v has no declared expectation", op, row.probe)
			}
			assertWire(t, op, row.probe, want)
		}
	}
	for _, c := range cases {
		if _, ok := declared[matrixKey{c.op, c.probe}]; !ok {
			t.Fatalf("%s/%v is in the matrix but has no row in opErrors", c.op, c.probe)
		}
	}

	// 4. Every op's default row: an unmapped error stays exit 1 with the
	//    prefixed text, once, and nothing on stdout.
	for _, op := range sortedKeys(ops) {
		var stdout, stderr bytes.Buffer
		code := renderOpError(wireContext{op: op, session: matrixSession}, errors.New("boom"), &stdout, &stderr)
		if code != exitFail {
			t.Errorf("%s default: code = %d, want %d", op, code, exitFail)
		}
		if got := stdout.String(); got != "" {
			t.Errorf("%s default: stdout = %q, want empty", op, got)
		}
		if got, want := stderr.String(), fmt.Sprintf("gc-runtime-rex: %s: boom\n", op); got != want {
			t.Errorf("%s default: stderr = %q, want %q", op, got, want)
		}
	}

	// 5. First match decides: a wrapped AlreadyRunning on start selects its own
	//    row rather than the default text, and ErrUnavailable on peek falls
	//    through to the default row (75 is a start rule only).
	t.Run("first match", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := fmt.Errorf("second start: %w", provider.ErrAlreadyRunning)
		code := renderOpError(wireContext{op: "start", session: matrixSession}, err, &stdout, &stderr)
		if code != exitFail {
			t.Errorf("start/AlreadyRunning: code = %d, want %d", code, exitFail)
		}
		if got, want := stderr.String(), "gc-runtime-rex: start: session \"rex-dog\" already running\n"; got != want {
			t.Errorf("start/AlreadyRunning: stderr = %q, want the already-running row %q", got, want)
		}

		stdout.Reset()
		stderr.Reset()
		err = fmt.Errorf("matrix: %w", rex.ErrUnavailable)
		code = renderOpError(wireContext{op: "peek", session: matrixSession}, err, &stdout, &stderr)
		if code != exitFail {
			t.Errorf("peek/Unavailable: code = %d, want the default %d", code, exitFail)
		}
		if got, want := stderr.String(), fmt.Sprintf("gc-runtime-rex: peek: matrix: %v\n", rex.ErrUnavailable); got != want {
			t.Errorf("peek/Unavailable: stderr = %q, want the default text %q", got, want)
		}
	})
}

// firstDifference returns the first element of want that got does not hold, so
// the registration failure names the op that needs a decision.
func firstDifference(want, got []string) string {
	have := make(map[string]struct{}, len(got))
	for _, name := range got {
		have[name] = struct{}{}
	}
	for _, name := range want {
		if _, ok := have[name]; !ok {
			return name
		}
	}
	if len(got) > 0 {
		return got[0]
	}
	return ""
}
