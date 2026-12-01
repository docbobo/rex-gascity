package provider

import (
	"errors"
	"testing"
	"time"

	"github.com/docbobo/rex-gascity/internal/screen"
)

// The screen Reading move put every verdict behind one module. What stayed in
// this package is the observation that feeds it, and these two properties of
// that observation are the ones the move can silently lose: when a memoized
// read records its clock (REQ-002), and whether a decision reads the screen at
// all (D1, D6). The gcrex-88ccmxl spin was a lost read time; a status record
// that starts reading the screen is a lost Rex-call saving.

var errTestScreenRead = errors.New("screen read failed")

// countingObservation builds one pane observation whose screen read counts
// every call and fails with err when readErr is non-nil.
func countingObservation(status programStatusSnapshot, text string, readErr error) (paneObservation, *int) {
	reads := new(int)
	return paneObservation{
		status: status,
		screen: newScreenRead(func() (string, error) {
			*reads++
			if readErr != nil {
				return "", readErr
			}
			return text, nil
		}),
	}, reads
}

// TestScreenReadRecordsReturnTime pins the REQ-002 clock: a memoized screen
// read times when read returned, not when its result is classified or used.
// Later gets keep the first read and its time even as the wall clock moves on.
func TestScreenReadRecordsReturnTime(t *testing.T) {
	s := newScreenRead(func() (string, error) { return "screen", nil })
	before := time.Now()
	if got, err := s.get(); err != nil || got != "screen" {
		t.Fatalf("get = %q, %v; want screen, nil", got, err)
	}
	after := time.Now()
	at := s.at
	if at.Before(before) || at.After(after) {
		t.Fatalf("screen read time %v outside [%v, %v]", at, before, after)
	}
	time.Sleep(time.Millisecond)
	s.get()
	if !s.at.Equal(at) {
		t.Fatalf("screen read time changed on a second get: %v, want %v", s.at, at)
	}
}

// TestPaneStateReadCounts pins how often each pane-state decision reads the
// screen. The rules themselves now live in internal/screen (TestReadVerdicts);
// what a Reading cannot show is that the adapter withheld the read.
func TestPaneStateReadCounts(t *testing.T) {
	noRecord := programStatusSnapshot{}
	idleRecord := programStatusSnapshot{Present: true, State: "idle"}
	workingRecord := programStatusSnapshot{Present: true, State: "working"}

	rows := []struct {
		name      string
		status    programStatusSnapshot
		screen    string
		readErr   error
		ask       string
		prefix    string
		pastFloor bool
		atBound   bool
		late      bool
		baseline  *programStatusSnapshot
		wantKind  screen.Kind
		wantReads int
		// wantErr is the error identity a failed read must keep: the move put
		// the verdict in internal/screen, not the error.
		wantErr error
		// wantBaseReads is the baseline observation's own read count; it is
		// checked only for turn rows.
		wantBaseReads int
	}{
		{
			name: "idle: idle record decides alone", status: idleRecord,
			screen: "❯ ", ask: "idle", wantKind: screen.Ready, wantReads: 0,
		},
		{
			name: "idle: working record decides alone", status: workingRecord,
			screen: "… thinking", ask: "idle", wantKind: screen.Busy, wantReads: 0,
		},
		{
			name: "idle: no record reads once", status: noRecord,
			screen: "❯ ", ask: "idle", wantKind: screen.Ready, wantReads: 1,
		},
		{
			name: "idle: a failed read keeps its error", status: noRecord,
			readErr: errTestScreenRead, ask: "idle", wantKind: screen.Unknown,
			wantReads: 1, wantErr: errTestScreenRead,
		},
		{
			name: "startup prompt mode reads every poll", status: noRecord,
			screen: "booting", ask: "startup", prefix: "❯ ", wantKind: screen.Withheld, wantReads: 1,
		},
		{
			name: "startup status mode before the floor does not read", status: noRecord,
			screen: "❯ ", ask: "startup", wantKind: screen.Unknown, wantReads: 0,
		},
		{
			name: "startup status mode: idle record past the floor reads once", status: idleRecord,
			screen: "❯ ", ask: "startup", pastFloor: true, wantKind: screen.Idle, wantReads: 1,
		},
		{
			name: "startup status mode: the bound reads once", status: noRecord,
			screen: "Do you trust this folder?\n❯ 1. Yes\n  2. No", ask: "startup", atBound: true,
			wantKind: screen.Dialog, wantReads: 1,
		},
		{
			name: "turn: a started record decides alone", status: workingRecord,
			screen: "working", ask: "turn", baseline: &idleRecord, wantKind: screen.Busy, wantReads: 0, wantBaseReads: 0,
		},
		{
			name: "turn: a baseline record decides alone", status: idleRecord,
			screen: "working", ask: "turn", baseline: &idleRecord, wantKind: screen.Unknown, wantReads: 0, wantBaseReads: 0,
		},
		{
			name: "turn: no record reads the baseline once and the poll once", status: noRecord,
			screen: "working", ask: "turn", baseline: &noRecord, wantKind: screen.Busy, wantReads: 1, wantBaseReads: 1,
		},
		{
			name: "late turn: a working record decides alone", status: workingRecord,
			screen: "working", ask: "turn", late: true, baseline: &idleRecord, wantKind: screen.LateTurn, wantReads: 0, wantBaseReads: 0,
		},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			now, reads := countingObservation(row.status, row.screen, row.readErr)
			var got screen.Kind
			switch row.ask {
			case "idle":
				kind, err := idleVerdict(now)
				if !errors.Is(err, row.wantErr) {
					t.Fatalf("idleVerdict error = %v, want %v", err, row.wantErr)
				}
				got = kind
			case "startup":
				got = startupVerdict(now, row.prefix, row.pastFloor, row.atBound).Kind
			case "turn":
				if row.late {
					got, _ = lateTurnVerdict("", false, now)
					break
				}
				baseStatus := noRecord
				if row.baseline != nil {
					baseStatus = *row.baseline
				}
				base, baseReads := countingObservation(baseStatus, "booting", nil)
				base = turnBaseline(base)
				got, _ = turnVerdict(base, now)
				if *baseReads != row.wantBaseReads {
					t.Errorf("baseline screen reads = %d, want %d", *baseReads, row.wantBaseReads)
				}
			default:
				t.Fatalf("unknown ask %q", row.ask)
			}
			if got != row.wantKind {
				t.Errorf("kind = %v, want %v", got, row.wantKind)
			}
			if *reads != row.wantReads {
				t.Errorf("screen reads = %d, want %d", *reads, row.wantReads)
			}
		})
	}
}
