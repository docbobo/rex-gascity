package provider

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/docbobo/rex-gascity/internal/listenerstate"
)

// doctorOtherBuild is a listener identity from another build, so a live pid or
// a fresh document carrying it is `wrong-build` against testListenerBuildID.
const doctorOtherBuildID = "2026.12.02+abc1234"

// doctorDeadPid is above the usual Linux pid_max, so kill(pid, 0) reports no
// such process without racing a real one.
const doctorDeadPid = 1 << 22

// doctorCity is one fixture city: its state base, its dir and the injected
// clock every age is measured against.
type doctorCity struct {
	base string
	dir  string
	now  time.Time
}

func newDoctorCity(t *testing.T, name string) *doctorCity {
	t.Helper()
	// Pin the freshness bound so the operator's GC_REX_LISTENER_MAX_AGE cannot
	// decide whether a one-second-old fixture document reads as fresh (0
	// disables the reader bound). Tests that exercise another bound override
	// this after the fixture is built.
	t.Setenv(listenerMaxAgeEnv, listenerstate.DefaultMaxAge.String())
	base := migrateBase(t)
	return addDoctorCity(t, base, time.Now(), name)
}

func addDoctorCity(t *testing.T, base string, now time.Time, name string) *doctorCity {
	t.Helper()
	dir := filepath.Join(base, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeCityVersion(dir, StateVersion); err != nil {
		t.Fatal(err)
	}
	return &doctorCity{base: base, dir: dir, now: now}
}

func (c *doctorCity) document(t *testing.T, buildID string, publishedAt time.Time) {
	t.Helper()
	document := listenerstate.State{
		Schema:      listenerstate.SchemaV2,
		BuildID:     buildID,
		PublishedAt: publishedAt.UTC(),
		Sessions:    map[string]listenerstate.Session{},
		Blocks:      map[string]listenerstate.Block{},
	}
	raw, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(c.dir, "listener"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(listenerstate.Path(c.dir), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func (c *doctorCity) rawDocument(t *testing.T, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(c.dir, "listener"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(listenerstate.Path(c.dir), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (c *doctorCity) heartbeat(t *testing.T, age time.Duration) {
	t.Helper()
	path := filepath.Join(c.dir, "listener", "heartbeat")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	mtime := c.now.Add(-age)
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func (c *doctorCity) logFile(t *testing.T, body string) {
	t.Helper()
	path := filepath.Join(c.dir, "listener", "listener.log")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (c *doctorCity) pid(t *testing.T, pid int, buildID string) {
	t.Helper()
	if err := writeListenerPid(listenerstate.Of(c.dir), pid, buildID); err != nil {
		t.Fatal(err)
	}
}

// liveListener starts a process whose command line names listener.lua and
// records it as this city's listener of buildID.
func (c *doctorCity) liveListener(t *testing.T, buildID string) int {
	t.Helper()
	pid := startListenerStandIn(t, c.dir, "doctor-listener.sh", "sleep 30\n")
	c.pid(t, pid, buildID)
	return pid
}

func (c *doctorCity) options() ListenerDoctorOptions {
	return ListenerDoctorOptions{
		CurrentBuildID: testListenerBuildID,
		StaleAfter:     10 * time.Minute,
		Now:            c.now,
	}
}

// doctorRows runs the doctor and returns its rows keyed by city.
func doctorRows(t *testing.T, opts ListenerDoctorOptions) (ListenerDoctorReport, map[string]ListenerCityDoctor) {
	t.Helper()
	rep, err := ListenerDoctor(opts)
	if err != nil {
		t.Fatalf("ListenerDoctor: %v", err)
	}
	byCity := make(map[string]ListenerCityDoctor, len(rep.Cities))
	for _, row := range rep.Cities {
		byCity[row.City] = row
	}
	return rep, byCity
}

// TestListenerDoctorStates is the classifier table (REQ-001..REQ-005,
// REQ-012): every fixture injects the current build id, the idle window and the
// clock, so no case depends on wall time or the real environment.
func TestListenerDoctorStates(t *testing.T) {
	tests := []struct {
		name     string
		buildID  string // provider build id; empty is devel
		setup    func(t *testing.T, c *doctorCity)
		state    string
		faultHas []string
		noteHas  []string
		observed string
		wantErr  bool
		fresh    bool
		future   bool
	}{
		{
			name: "running live same-build listener with fresh document and heartbeat",
			setup: func(t *testing.T, c *doctorCity) {
				c.liveListener(t, testListenerBuildID)
				c.document(t, testListenerBuildID, c.now.Add(-time.Second))
				c.heartbeat(t, time.Second)
			},
			state: ListenerStateRunning, fresh: true,
		},
		{
			name:    "stopped city that never needed a listener",
			setup:   func(t *testing.T, c *doctorCity) {},
			state:   ListenerStateStopped,
			noteHas: []string{"listener not needed yet"},
		},
		{
			name: "stopped heartbeat with no pid is debris, not a fault",
			setup: func(t *testing.T, c *doctorCity) {
				c.heartbeat(t, time.Second)
			},
			state:   ListenerStateStopped,
			noteHas: []string{"heartbeat exists but no listener pid"},
		},
		{
			name: "stopped dead pid with a fresh current-build document notes the gone writer",
			setup: func(t *testing.T, c *doctorCity) {
				c.pid(t, doctorDeadPid, testListenerBuildID)
				c.document(t, testListenerBuildID, c.now.Add(-time.Second))
			},
			state:   ListenerStateStopped,
			noteHas: []string{"fresh but its writer is gone"},
			fresh:   true,
		},
		{
			name: "stopped dead pid record of another build is debris, not wrong-build",
			setup: func(t *testing.T, c *doctorCity) {
				c.pid(t, doctorDeadPid, doctorOtherBuildID)
				c.document(t, doctorOtherBuildID, c.now.Add(-time.Hour))
			},
			state:   ListenerStateStopped,
			noteHas: []string{"not a live listener of this build"},
		},
		{
			name: "wedged live listener whose document is stale",
			setup: func(t *testing.T, c *doctorCity) {
				c.liveListener(t, testListenerBuildID)
				c.document(t, testListenerBuildID, c.now.Add(-10*time.Second))
				c.heartbeat(t, time.Second)
			},
			state:    ListenerStateWedged,
			faultHas: []string{"document is", "max_age"},
		},
		{
			name: "wedged future-dated document",
			setup: func(t *testing.T, c *doctorCity) {
				c.liveListener(t, testListenerBuildID)
				c.document(t, testListenerBuildID, c.now.Add(10*time.Second))
				c.heartbeat(t, time.Second)
			},
			state:    ListenerStateWedged,
			faultHas: []string{"future-dated"},
			future:   true,
		},
		{
			name: "wedged missing heartbeat",
			setup: func(t *testing.T, c *doctorCity) {
				c.liveListener(t, testListenerBuildID)
				c.document(t, testListenerBuildID, c.now.Add(-time.Second))
			},
			state:    ListenerStateWedged,
			faultHas: []string{"heartbeat is missing"},
		},
		{
			name: "wedged stale heartbeat",
			setup: func(t *testing.T, c *doctorCity) {
				c.liveListener(t, testListenerBuildID)
				c.document(t, testListenerBuildID, c.now.Add(-time.Second))
				c.heartbeat(t, time.Hour)
			},
			state:    ListenerStateWedged,
			faultHas: []string{"heartbeat is", "stale_after"},
		},
		{
			name: "wedged missing document",
			setup: func(t *testing.T, c *doctorCity) {
				c.liveListener(t, testListenerBuildID)
				c.heartbeat(t, time.Second)
			},
			state:    ListenerStateWedged,
			faultHas: []string{"no state document"},
		},
		{
			name: "wedged unreadable document with a live same-build pid",
			setup: func(t *testing.T, c *doctorCity) {
				c.liveListener(t, testListenerBuildID)
				c.rawDocument(t, "{not json")
				c.heartbeat(t, time.Second)
			},
			state:    ListenerStateWedged,
			faultHas: []string{"document is unreadable"},
		},
		{
			name: "wrong-build live pid, precedence over the missing document",
			setup: func(t *testing.T, c *doctorCity) {
				c.liveListener(t, doctorOtherBuildID)
			},
			state:    ListenerStateWrongBuild,
			faultHas: []string{doctorOtherBuildID, testListenerBuildID},
			observed: doctorOtherBuildID,
		},
		{
			name: "wrong-build fresh document with no live pid",
			setup: func(t *testing.T, c *doctorCity) {
				c.document(t, doctorOtherBuildID, c.now.Add(-time.Second))
			},
			state:    ListenerStateWrongBuild,
			faultHas: []string{doctorOtherBuildID, testListenerBuildID},
			observed: doctorOtherBuildID,
			fresh:    true,
		},
		{
			name:    "devel build reports stopped not-applicable, never wrong-build",
			buildID: "",
			setup: func(t *testing.T, c *doctorCity) {
				c.liveListener(t, doctorOtherBuildID)
				c.document(t, doctorOtherBuildID, c.now.Add(-time.Second))
				c.heartbeat(t, time.Second)
			},
			state:   ListenerStateStopped,
			noteHas: []string{"no build identity"},
		},
		{
			name: "unreadable document without a live listener is an inspection failure",
			setup: func(t *testing.T, c *doctorCity) {
				c.rawDocument(t, "{not json")
			},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newDoctorCity(t, "atlas")
			tt.setup(t, c)
			opts := c.options()
			if tt.buildID != "" || strings.Contains(tt.name, "devel") {
				opts.CurrentBuildID = tt.buildID
			}
			rep, byCity := doctorRows(t, opts)
			row, ok := byCity["atlas"]
			if !ok {
				t.Fatalf("no atlas row: %+v", rep.Cities)
			}
			if row.State != tt.state {
				t.Fatalf("state = %q, want %q (row %+v)", row.State, tt.state, row)
			}
			if tt.wantErr {
				if row.Err == "" || !rep.Failed() {
					t.Fatalf("row = %+v, want an inspection failure", row)
				}
				if row.State != "" {
					t.Errorf("an inspection failure must not carry a listener state: %q", row.State)
				}
				return
			}
			if row.Err != "" {
				t.Fatalf("unexpected inspection failure: %s", row.Err)
			}
			if tt.state == ListenerStateWedged || tt.state == ListenerStateWrongBuild {
				if rep.Faults() != 1 {
					t.Errorf("Faults() = %d, want 1", rep.Faults())
				}
			} else if rep.Faults() != 0 {
				t.Errorf("Faults() = %d, want 0", rep.Faults())
			}
			for _, want := range tt.faultHas {
				if !strings.Contains(row.Fault, want) {
					t.Errorf("fault = %q, want %q", row.Fault, want)
				}
			}
			for _, want := range tt.noteHas {
				if !strings.Contains(row.Note, want) {
					t.Errorf("note = %q, want %q", row.Note, want)
				}
			}
			if tt.observed != "" && row.ObservedBuildID != tt.observed {
				t.Errorf("observed = %q, want %q", row.ObservedBuildID, tt.observed)
			}
			if tt.fresh && !row.DocumentFresh {
				t.Errorf("DocumentFresh = false, want true")
			}
			if tt.future != row.FutureDated {
				t.Errorf("FutureDated = %v, want %v", row.FutureDated, tt.future)
			}
			d := listenerstate.Of(c.dir)
			for name, evidence := range map[string]struct{ got, want string }{
				"pid":       {row.PidPath, d.Pid()},
				"document":  {row.DocumentPath, d.Path()},
				"heartbeat": {row.HeartbeatPath, d.Heartbeat()},
				"log":       {row.LogPath, d.Log()},
			} {
				if !filepath.IsAbs(evidence.got) {
					t.Errorf("%s path %q is not absolute", name, evidence.got)
				}
				if evidence.got != evidence.want {
					t.Errorf("%s path = %q, want listenerstate %q", name, evidence.got, evidence.want)
				}
			}
		})
	}
}

// TestListenerDoctorForeignDocumentIsWrongBuild is the gcrex-jx7xlg5.1 guard
// under the four-state classifier: a live same-build listener beside a fresh
// document published by another build is wrong-build, and the fault names the
// two builds. It must not name the foreign document's age as this listener's
// silence -- the retired wedge fault said "for 1s" next to a pid record that
// was a minute old, and that fault outranked the build mismatch.
func TestListenerDoctorForeignDocumentIsWrongBuild(t *testing.T) {
	c := newDoctorCity(t, "atlas")
	c.liveListener(t, testListenerBuildID)
	c.document(t, doctorOtherBuildID, c.now.Add(-time.Second))
	// A minute-old pid record: the age the retired wedge fault used to name.
	past := c.now.Add(-time.Minute)
	if err := os.Chtimes(listenerstate.Of(c.dir).Pid(), past, past); err != nil {
		t.Fatal(err)
	}

	rep, byCity := doctorRows(t, c.options())
	row := byCity["atlas"]
	if row.State != ListenerStateWrongBuild {
		t.Fatalf("state = %q, want %q (row %+v)", row.State, ListenerStateWrongBuild, row)
	}
	if rep.Faults() != 1 {
		t.Errorf("Faults() = %d, want 1", rep.Faults())
	}
	for _, want := range []string{doctorOtherBuildID, testListenerBuildID} {
		if !strings.Contains(row.Fault, want) {
			t.Errorf("fault = %q, want %q", row.Fault, want)
		}
	}
	if strings.Contains(row.Fault, "for ") {
		t.Errorf("fault = %q names an age; a foreign document's age is not this listener's silence", row.Fault)
	}
	if row.ObservedBuildID != testListenerBuildID {
		t.Errorf("observed = %q, want %q", row.ObservedBuildID, testListenerBuildID)
	}
}

// TestListenerDoctorUnreadableCityDoesNotHideOthers is REQ-011: a city whose
// bindings cannot be read contributes an exit-2 row after the walk, and the
// other cities are still reported.
func TestListenerDoctorUnreadableCityDoesNotHideOthers(t *testing.T) {
	c := newDoctorCity(t, "atlas")
	broken := filepath.Join(c.base, "broken")
	if err := os.MkdirAll(broken, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeCityVersion(broken, StateVersion); err != nil {
		t.Fatal(err)
	}
	// A regular file where the bindings dir belongs makes HasState fail.
	if err := os.WriteFile(filepath.Join(broken, "bindings"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	rep, byCity := doctorRows(t, c.options())
	if !rep.Failed() {
		t.Fatalf("Failed() = false, want true: %+v", rep.Cities)
	}
	if len(rep.Cities) != 2 {
		t.Fatalf("rows = %d, want 2: %+v", len(rep.Cities), rep.Cities)
	}
	if row := byCity["broken"]; row.Err == "" {
		t.Errorf("broken row = %+v, want an error", row)
	} else {
		d := listenerstate.Of(broken)
		for name, evidence := range map[string]struct{ got, want string }{
			"pid":       {row.PidPath, d.Pid()},
			"document":  {row.DocumentPath, d.Path()},
			"heartbeat": {row.HeartbeatPath, d.Heartbeat()},
			"log":       {row.LogPath, d.Log()},
		} {
			if evidence.got != evidence.want {
				t.Errorf("broken %s path = %q, want listenerstate %q", name, evidence.got, evidence.want)
			}
		}
	}
	if row := byCity["atlas"]; row.State != ListenerStateStopped || row.Err != "" {
		t.Errorf("atlas row = %+v, want a healthy stopped row", row)
	}
}

// TestListenerDoctorUnreadableCityKeepsCurrentBuildID is the docbobo/rex-gascity#391
// CodeRabbit follow-up: an unreadable city still carries the report's known
// current build id, so the CLI row prints build_id=<id> like its healthy
// siblings. The observed build stays unknown, because no document was read.
func TestListenerDoctorUnreadableCityKeepsCurrentBuildID(t *testing.T) {
	c := newDoctorCity(t, "atlas")
	broken := filepath.Join(c.base, "broken")
	if err := os.MkdirAll(broken, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeCityVersion(broken, StateVersion); err != nil {
		t.Fatal(err)
	}
	// A regular file where the bindings dir belongs makes HasState fail.
	if err := os.WriteFile(filepath.Join(broken, "bindings"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	_, byCity := doctorRows(t, c.options())
	row, ok := byCity["broken"]
	if !ok {
		t.Fatalf("broken row missing")
	}
	if row.Err == "" {
		t.Fatalf("broken row = %+v, want an inspection error", row)
	}
	if row.CurrentBuildID != testListenerBuildID {
		t.Errorf("CurrentBuildID = %q, want %q", row.CurrentBuildID, testListenerBuildID)
	}
	if row.ObservedBuildID != "" {
		t.Errorf("ObservedBuildID = %q, want empty for an unreadable city", row.ObservedBuildID)
	}
}

// TestListenerDoctorInvalidMaxAgeReportsNote is REQ-014: the doctor uses the
// reader's ResolveMaxAge and reports an invalid value as a note, not a fault.
func TestListenerDoctorInvalidMaxAgeReportsNote(t *testing.T) {
	c := newDoctorCity(t, "atlas")
	c.liveListener(t, testListenerBuildID)
	c.document(t, testListenerBuildID, c.now.Add(-time.Second))
	c.heartbeat(t, time.Second)
	t.Setenv(listenerMaxAgeEnv, "garbage")

	rep, byCity := doctorRows(t, c.options())
	row := byCity["atlas"]
	if rep.Faults() != 0 {
		t.Fatalf("faults = %d (%+v), want 0 for an invalid reader bound", rep.Faults(), row)
	}
	if row.State != ListenerStateRunning {
		t.Errorf("state = %q, want running with the reader's default bound", row.State)
	}
	if !strings.Contains(row.Note, listenerMaxAgeEnv) {
		t.Errorf("note = %q, want the invalid %s reported", row.Note, listenerMaxAgeEnv)
	}
}

// TestListenerDoctorHugeMaxAgeDoesNotWedge is the overflow guard: an accepted
// bound near time.Duration's maximum must not wrap and mark a one-second-old
// document stale.
func TestListenerDoctorHugeMaxAgeDoesNotWedge(t *testing.T) {
	for _, raw := range []string{"1752000h", "2562047h47m16.854775807s"} {
		t.Run(raw, func(t *testing.T) {
			c := newDoctorCity(t, "atlas")
			c.liveListener(t, testListenerBuildID)
			c.document(t, testListenerBuildID, c.now.Add(-time.Second))
			c.heartbeat(t, time.Second)
			t.Setenv(listenerMaxAgeEnv, raw)

			rep, byCity := doctorRows(t, c.options())
			if rep.Faults() != 0 {
				t.Fatalf("faults = %d (%+v), want 0 for a huge accepted bound", rep.Faults(), byCity["atlas"])
			}
			if got := byCity["atlas"].State; got != ListenerStateRunning {
				t.Errorf("state = %q, want running", got)
			}
		})
	}
}

// TestListenerDoctorZeroMaxAgeSkipsTheAgeTest pins the exception the three
// state tables document: the doctor is not the reader. With
// GC_REX_LISTENER_MAX_AGE=0 the reader never opens the document
// (TestListenerKillSwitchNeverOpensTheDocument), but the classifier only skips
// its age test, so a verified live same-build listener with a heartbeat inside
// the idle window still reports running while its valid current-build document
// is an hour old. The age stays visible as evidence and is not a fault.
func TestListenerDoctorZeroMaxAgeSkipsTheAgeTest(t *testing.T) {
	c := newDoctorCity(t, "atlas")
	c.liveListener(t, testListenerBuildID)
	c.document(t, testListenerBuildID, c.now.Add(-time.Hour))
	c.heartbeat(t, time.Second)
	// A second city has the same current-build document but no listener at
	// all. The presence-only policy still accepts the document for
	// classification, so the city is stopped, not wedged or wrong-build.
	stopped := addDoctorCity(t, c.base, c.now, "vega")
	stopped.document(t, testListenerBuildID, c.now.Add(-time.Second))
	t.Setenv(listenerMaxAgeEnv, "0")

	rep, byCity := doctorRows(t, c.options())
	row := byCity["atlas"]
	if rep.Faults() != 0 {
		t.Fatalf("faults = %d (%+v), want 0 with the bound disabled", rep.Faults(), row)
	}
	if row.State != ListenerStateRunning {
		t.Errorf("state = %q, want running: the disabled bound skips the age test", row.State)
	}
	stoppedRow := byCity["vega"]
	if stoppedRow.State != ListenerStateStopped {
		t.Errorf("stopped city state = %q, want stopped", stoppedRow.State)
	}
	if stoppedRow.Fault != "" {
		t.Errorf("stopped city fault = %q, want none", stoppedRow.Fault)
	}
	if row.ThresholdMaxAge != 0 {
		t.Errorf("ThresholdMaxAge = %v, want 0", row.ThresholdMaxAge)
	}
	if row.DocumentFresh {
		t.Errorf("DocumentFresh = true, want false: the disabled bound leaves every document stale to the reader")
	}
	if row.DocumentAge < 59*time.Minute {
		t.Errorf("DocumentAge = %v, want about an hour", row.DocumentAge)
	}
	if row.Fault != "" {
		t.Errorf("fault = %q, want none: an old document is not a fault with the bound disabled", row.Fault)
	}
	if strings.Contains(row.Note, "max_age") {
		t.Errorf("note = %q, want no max_age complaint", row.Note)
	}
}

// TestListenerDoctorFixIsBoundedAndIdempotent is REQ-008: --dry-run removes
// nothing, --fix drops only the sidecars of stopped debris, state.json and a
// running city's files survive, and a second fix removes nothing.
func TestListenerDoctorFixIsBoundedAndIdempotent(t *testing.T) {
	c := newDoctorCity(t, "atlas")
	c.pid(t, doctorDeadPid, doctorOtherBuildID)
	c.document(t, doctorOtherBuildID, c.now.Add(-time.Hour))
	c.heartbeat(t, time.Hour)
	c.logFile(t, "boom\n")

	running := addDoctorCity(t, c.base, c.now, "vega")
	running.liveListener(t, testListenerBuildID)
	running.document(t, testListenerBuildID, c.now.Add(-time.Second))
	running.heartbeat(t, time.Second)

	opts := c.options()
	opts.DryRun = true
	dry, _ := doctorRows(t, opts)
	dryRow := dry.Cities[0]
	if dryRow.State != ListenerStateStopped {
		t.Fatalf("dry run state = %q, want stopped", dryRow.State)
	}
	if len(dryRow.Cleared) != 3 {
		t.Fatalf("dry run cleared %v, want all three sidecars", dryRow.Cleared)
	}
	if dry.Faults() != 0 {
		t.Errorf("a dry run of debris must not fault: %+v", dry.Cities)
	}
	for _, name := range []string{"listener.pid", "heartbeat", "listener.log"} {
		if _, err := os.Stat(filepath.Join(c.dir, "listener", name)); err != nil {
			t.Fatalf("dry run removed %s: %v", name, err)
		}
	}

	opts.DryRun = false
	opts.Fix = true
	fixed, _ := doctorRows(t, opts)
	var atlas ListenerCityDoctor
	for _, row := range fixed.Cities {
		if row.City == "atlas" {
			atlas = row
		}
	}
	if atlas.Err != "" || atlas.State != ListenerStateStopped || len(atlas.Cleared) != 3 {
		t.Fatalf("fix row = %+v, want stopped with three cleared sidecars", atlas)
	}
	if fixed.Faults() != 0 {
		t.Errorf("a real fix of debris must settle to no fault: %+v", fixed.Cities)
	}
	for _, name := range []string{"listener.pid", "heartbeat", "listener.log"} {
		if _, err := os.Stat(filepath.Join(c.dir, "listener", name)); !os.IsNotExist(err) {
			t.Errorf("%s still present after --fix: %v", name, err)
		}
	}
	if _, err := os.Stat(listenerstate.Path(c.dir)); err != nil {
		t.Errorf("--fix must never remove the document: %v", err)
	}
	if _, err := os.Stat(listenerstate.Of(running.dir).Pid()); err != nil {
		t.Errorf("--fix removed a running city's pid record: %v", err)
	}

	second, _ := doctorRows(t, opts)
	if second.Cleared() != 0 {
		t.Errorf("second --fix cleared %d cities, want 0", second.Cleared())
	}
}

// TestListenerDoctorFixKeepsFreshDocument is REQ-008: a stopped city whose
// document is still fresh may still be served, so --fix removes nothing.
func TestListenerDoctorFixKeepsFreshDocument(t *testing.T) {
	c := newDoctorCity(t, "atlas")
	c.pid(t, doctorDeadPid, testListenerBuildID)
	c.document(t, testListenerBuildID, c.now.Add(-time.Second))
	c.heartbeat(t, time.Second)

	opts := c.options()
	opts.Fix = true
	rep, _ := doctorRows(t, opts)
	if rep.Cleared() != 0 {
		t.Fatalf("fix cleared a city with a fresh document: %+v", rep.Cities)
	}
	if _, err := os.Stat(listenerstate.Of(c.dir).Pid()); err != nil {
		t.Errorf("the pid record of a fresh-document city was removed: %v", err)
	}
}

// TestListenerDoctorFixKeepsUnreadableDocument is the bound on --fix for an
// unreadable document: when the document cannot be parsed, freshness is
// unknown, so a devel build (no build identity, row stopped/not-applicable,
// REQ-012) must keep its sidecars. A city with no document at all is still
// debris and is cleaned, so the guard checks the read error, not the verdict.
func TestListenerDoctorFixKeepsUnreadableDocument(t *testing.T) {
	c := newDoctorCity(t, "atlas")
	c.rawDocument(t, "{not json")
	c.pid(t, doctorDeadPid, doctorOtherBuildID)
	c.heartbeat(t, time.Hour)
	c.logFile(t, "boom\n")

	absent := addDoctorCity(t, c.base, c.now, "vega")
	absent.pid(t, doctorDeadPid, doctorOtherBuildID)
	absent.heartbeat(t, time.Hour)
	absent.logFile(t, "boom\n")

	opts := c.options()
	opts.CurrentBuildID = "" // devel: no build identity
	opts.Fix = true
	rep, byCity := doctorRows(t, opts)

	atlas := byCity["atlas"]
	if atlas.State != ListenerStateStopped || atlas.Err != "" {
		t.Fatalf("atlas row = %+v, want a devel stopped row", atlas)
	}
	if len(atlas.Cleared) != 0 {
		t.Fatalf("fix cleared a city whose document is unreadable: %v", atlas.Cleared)
	}
	for _, name := range []string{"listener.pid", "heartbeat", "listener.log"} {
		if _, err := os.Stat(filepath.Join(c.dir, "listener", name)); err != nil {
			t.Errorf("%s was removed although freshness is unknown: %v", name, err)
		}
	}

	vega := byCity["vega"]
	if len(vega.Cleared) != 3 {
		t.Fatalf("vega cleared %v, want the three sidecars of a document-less city", vega.Cleared)
	}
	if rep.Cleared() != 1 {
		t.Errorf("Cleared() = %d, want 1", rep.Cleared())
	}
}

// TestListenerDoctorFixRecollectsAfterPartialCleanup pins the partial-cleanup
// follow-up on docbobo/rex-gascity#391: when one sidecar cannot be removed,
// the sidecars that were removed must stop being reported. The row keeps the
// removal error and the cleared list, so the CLI still exits 2 and names the
// sidecar it could not remove.
func TestListenerDoctorFixRecollectsAfterPartialCleanup(t *testing.T) {
	c := newDoctorCity(t, "atlas")
	c.pid(t, doctorDeadPid, doctorOtherBuildID)
	c.logFile(t, "boom\n")

	// A heartbeat path that is a nonempty directory: os.Stat sees it, but
	// os.Remove refuses it. The pid record and the log are removed normally.
	heartbeatDir := filepath.Join(c.dir, "listener", "heartbeat")
	if err := os.MkdirAll(heartbeatDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(heartbeatDir, "keep"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	opts := c.options()
	opts.Fix = true
	rep, byCity := doctorRows(t, opts)
	row := byCity["atlas"]
	if row.Err == "" {
		t.Fatalf("a refused removal must report an error: %+v", row)
	}
	if !rep.Failed() {
		t.Errorf("a partial cleanup must still fail the report (exit 2): %+v", rep.Cities)
	}
	if got := strings.Join(row.Cleared, ","); got != "listener.pid,listener.log" {
		t.Fatalf("cleared = %v, want the pid and the log only", row.Cleared)
	}
	if row.Pid != 0 || row.PidBuildID != "" || row.ProcessAlive || row.Identity {
		t.Errorf("the row still reports the removed pid: pid=%d build=%q alive=%v identity=%v",
			row.Pid, row.PidBuildID, row.ProcessAlive, row.Identity)
	}
	if row.LogBytes != 0 || row.LastLog != "" {
		t.Errorf("the row still reports the removed log: bytes=%d last=%q",
			row.LogBytes, row.LastLog)
	}
	if !row.HasHeartbeat {
		t.Errorf("the refused heartbeat must keep its evidence: %+v", row)
	}
	if _, err := os.Stat(listenerstate.Of(c.dir).Pid()); !os.IsNotExist(err) {
		t.Errorf("the pid record survived --fix: %v", err)
	}
	if _, err := os.Stat(filepath.Join(c.dir, "listener", "listener.log")); !os.IsNotExist(err) {
		t.Errorf("the log survived --fix: %v", err)
	}
}

// TestListenerDoctorFixturePinsMaxAge is the regression for the CodeRabbit
// finding on #391: the shared doctor fixture must not inherit the operator's
// GC_REX_LISTENER_MAX_AGE. With the ambient bound at 0 a one-second-old
// document reads as not fresh, which both fails the classifier's freshness
// assertion and lets --fix remove a fresh-document city's pid record.
func TestListenerDoctorFixturePinsMaxAge(t *testing.T) {
	t.Setenv(listenerMaxAgeEnv, "0")
	c := newDoctorCity(t, "atlas")
	c.pid(t, doctorDeadPid, testListenerBuildID)
	c.document(t, testListenerBuildID, c.now.Add(-time.Second))
	c.heartbeat(t, time.Second)
	opts := c.options()
	opts.Fix = true
	rep, byCity := doctorRows(t, opts)
	if !byCity["atlas"].DocumentFresh {
		t.Error("DocumentFresh = false, want the fixture's default bound")
	}
	if rep.Cleared() != 0 {
		t.Fatalf("fix cleared a city with a fresh document: %+v", rep.Cities)
	}
	if _, err := os.Stat(listenerstate.Of(c.dir).Pid()); err != nil {
		t.Errorf("the pid record of a fresh-document city was removed: %v", err)
	}
}

// TestListenerDoctorIdentityUsesPort is REQ-006/AC-7: the doctor's
// ProcessAlive and Identity evidence comes from the injected identity port, so
// a foreign command line and a listener command line produce different rows
// without starting a real process.
func TestListenerDoctorIdentityUsesPort(t *testing.T) {
	c := newDoctorCity(t, "atlas")
	fake := newFakeProcIdent().add(42, fakeProc{
		alive:   true,
		ticks:   100,
		cmdline: "bash -c sleep 30",
	})
	if err := writeListenerPidWith(fake, listenerstate.Of(c.dir), 42, testListenerBuildID); err != nil {
		t.Fatal(err)
	}
	opts := c.options()
	opts.ident = fake

	_, byCity := doctorRows(t, opts)
	row := byCity["atlas"]
	if !row.ProcessAlive {
		t.Error("ProcessAlive = false, want the fake's live pid")
	}
	if row.Identity {
		t.Error("Identity = true, want false for a foreign command line")
	}

	fake.procs[42].cmdline = "/usr/bin/rex do -s session:x /pack/listener/listener.lua"
	_, byCity = doctorRows(t, opts)
	row = byCity["atlas"]
	if !row.ProcessAlive || !row.Identity {
		t.Errorf("row = alive:%v identity:%v, want both true for a listener command line",
			row.ProcessAlive, row.Identity)
	}
}
