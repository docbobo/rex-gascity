package provider

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/docbobo/rex-gascity/internal/listenerstate"
)

// TestListenerDoctorReport drives the renderer input over three fixture cities:
// never used, healthy and wedged. It asserts the three exit classes the pack
// doctor row promises.
func TestListenerDoctorReport(t *testing.T) {
	base := migrateBase(t)
	unusedDir := filepath.Join(base, "unused")
	if err := os.MkdirAll(unusedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeCityVersion(unusedDir, StateVersion); err != nil {
		t.Fatal(err)
	}

	healthyDir := filepath.Join(base, "healthy")
	startListenerFixture(t, healthyDir)

	wedgedDir := filepath.Join(base, "wedged")
	if err := writeCityVersion(wedgedDir, StateVersion); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(wedgedDir, "listener"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A heartbeat with no pid record is the classic wedge: reads kept saying
	// "still here" after the script died.
	if err := os.WriteFile(filepath.Join(wedgedDir, "listener", "heartbeat"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := ListenerDoctor(ListenerDoctorOptions{})
	if err != nil {
		t.Fatalf("ListenerDoctor: %v", err)
	}
	if rep.Failed() {
		t.Fatalf("unexpected read failure: %+v", rep.Cities)
	}
	byCity := map[string]ListenerCityDoctor{}
	for _, c := range rep.Cities {
		byCity[c.City] = c
	}
	if c, ok := byCity["unused"]; !ok || c.Fault != "" || c.Document || c.Pid != 0 {
		t.Errorf("unused = %+v, want no fault and no sidecars", c)
	}
	if c := byCity["healthy"]; c.Fault != "" || !c.Document || !c.Identity {
		t.Errorf("healthy = %+v, want a live listener and a document", c)
	}
	if c := byCity["wedged"]; c.Fault == "" {
		t.Errorf("wedged = %+v, want a fault", c)
	}
	if got := rep.Faults(); got != 1 {
		t.Errorf("Faults() = %d, want 1", got)
	}
}

// TestListenerDoctorFixRemovesOnlyStaleSidecars is REQ-010: --fix drops the
// sidecars of a city with no live listener and no fresh document, and never
// touches state.json.
func TestListenerDoctorFixRemovesOnlyStaleSidecars(t *testing.T) {
	base := migrateBase(t)
	dir := filepath.Join(base, "wedged")
	if err := writeCityVersion(dir, StateVersion); err != nil {
		t.Fatal(err)
	}
	listenerDir := filepath.Join(dir, "listener")
	if err := os.MkdirAll(listenerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"heartbeat", "listener.log"} {
		if err := os.WriteFile(filepath.Join(listenerDir, name), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A stale pid file naming the test process (alive, not a listener).
	if err := writeListenerPid(dir, os.Getpid(), "old-build"); err != nil {
		t.Fatal(err)
	}
	document := listenerstate.State{
		Schema:      listenerstate.SchemaV1,
		BuildID:     "old-build",
		PublishedAt: time.Now().Add(-time.Hour).UTC(),
		Sessions:    map[string]listenerstate.Session{},
		Blocks:      map[string]listenerstate.Block{},
	}
	raw, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(listenerstate.Path(dir), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	dry, err := ListenerDoctor(ListenerDoctorOptions{Fix: true, DryRun: true})
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if len(dry.Cities) != 1 || len(dry.Cities[0].Cleared) == 0 {
		t.Fatalf("dry run cleared nothing: %+v", dry.Cities)
	}
	if _, err := os.Stat(filepath.Join(listenerDir, "heartbeat")); err != nil {
		t.Fatal("dry run removed a file")
	}

	fixed, err := ListenerDoctor(ListenerDoctorOptions{Fix: true})
	if err != nil {
		t.Fatalf("fix: %v", err)
	}
	if fixed.Faults() != 0 || fixed.Cleared() != 1 {
		t.Fatalf("fix left faults=%d cleared=%d, want 0 and 1", fixed.Faults(), fixed.Cleared())
	}
	if len(fixed.Cities) != 1 || fixed.Cities[0].Err != "" {
		t.Fatalf("fix = %+v", fixed.Cities)
	}
	for _, name := range []string{"listener.pid", "heartbeat", "listener.log"} {
		if _, err := os.Stat(filepath.Join(listenerDir, name)); !os.IsNotExist(err) {
			t.Errorf("%s still present after --fix: %v", name, err)
		}
	}
	if _, err := os.Stat(listenerstate.Path(dir)); err != nil {
		t.Errorf("--fix must never remove the document: %v", err)
	}
}

// TestListenerDoctorWedgeFault is AC-7/BR-11/D6: a listener of this build that
// is alive but has published nothing past the first-publish grace is a fault
// naming the pid and the wedge; inside the grace it is a cold start, not a
// fault, and --fix never clears it (Identity is true, so --fix never signals).
func TestListenerDoctorWedgeFault(t *testing.T) {
	base := migrateBase(t)
	dir := filepath.Join(base, "wedged")
	if err := writeCityVersion(dir, StateVersion); err != nil {
		t.Fatal(err)
	}
	pid := startListenerStandIn(t, dir, "doctor-listener.sh", "sleep 30\n")
	if err := writeListenerPid(dir, pid, testListenerBuildID); err != nil {
		t.Fatal(err)
	}

	inside, err := ListenerDoctor(ListenerDoctorOptions{BuildID: testListenerBuildID})
	if err != nil {
		t.Fatalf("doctor inside the grace: %v", err)
	}
	if inside.Faults() != 0 {
		t.Fatalf("faults inside the grace = %d (%+v), want 0", inside.Faults(), inside.Cities)
	}

	past := time.Now().Add(-time.Minute)
	if err := os.Chtimes(listenerPidPath(dir), past, past); err != nil {
		t.Fatal(err)
	}
	wedged, err := ListenerDoctor(ListenerDoctorOptions{BuildID: testListenerBuildID})
	if err != nil {
		t.Fatalf("doctor past the grace: %v", err)
	}
	if wedged.Faults() != 1 {
		t.Fatalf("faults past the grace = %d (%+v), want 1", wedged.Faults(), wedged.Cities)
	}
	got := wedged.Cities[0].Fault
	if !strings.Contains(got, "wedged") || !strings.Contains(got, fmt.Sprintf("pid %d", pid)) {
		t.Errorf("fault = %q, want the pid and \"wedged\"", got)
	}

	fixed, err := ListenerDoctor(ListenerDoctorOptions{BuildID: testListenerBuildID, Fix: true})
	if err != nil {
		t.Fatalf("fix: %v", err)
	}
	if fixed.Faults() != 1 || fixed.Cleared() != 0 {
		t.Errorf("fix left faults=%d cleared=%d, want 1 and 0: a wedge is a live identity", fixed.Faults(), fixed.Cleared())
	}
	if _, err := os.Stat(listenerPidPath(dir)); err != nil {
		t.Errorf("--fix removed the pid record of a live listener: %v", err)
	}
	if !listenerPidAlive(pid) {
		t.Error("--fix signalled the live listener")
	}
}

// TestListenerDoctorInvalidMaxAgeDisablesWedge is the spawner's rule on the
// doctor side: an unparseable GC_REX_LISTENER_MAX_AGE disables age-based
// retirement (ListenerWithinFirstPublishGrace), so a live listener of this
// build must not become wedged on a substituted bound. The invalid setting is
// still reported, as a note rather than a fault.
func TestListenerDoctorInvalidMaxAgeDisablesWedge(t *testing.T) {
	base := migrateBase(t)
	dir := filepath.Join(base, "garbage-bound")
	if err := writeCityVersion(dir, StateVersion); err != nil {
		t.Fatal(err)
	}
	pid := startListenerStandIn(t, dir, "doctor-listener.sh", "sleep 30\n")
	if err := writeListenerPid(dir, pid, testListenerBuildID); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Minute)
	if err := os.Chtimes(listenerPidPath(dir), past, past); err != nil {
		t.Fatal(err)
	}
	t.Setenv(listenerMaxAgeEnv, "garbage")

	rep, err := ListenerDoctor(ListenerDoctorOptions{BuildID: testListenerBuildID})
	if err != nil {
		t.Fatalf("ListenerDoctor: %v", err)
	}
	if rep.Faults() != 0 {
		t.Fatalf("faults = %d (%+v), want 0: an invalid bound disables age-based retirement",
			rep.Faults(), rep.Cities)
	}
	if len(rep.Cities) != 1 {
		t.Fatalf("cities = %+v, want one", rep.Cities)
	}
	if !strings.Contains(rep.Cities[0].Note, listenerMaxAgeEnv) {
		t.Errorf("note = %q, want the invalid %s reported", rep.Cities[0].Note, listenerMaxAgeEnv)
	}
}

// TestListenerDoctorSameBuildReplacementGrace is the replacement case: retiring
// a wedged same-build listener leaves its old document on disk while the new
// pid record is fresh (retireListenerLocked, listener_spawn.go). The doctor must
// let the new record's grace run out before it calls the replacement wedged.
func TestListenerDoctorSameBuildReplacementGrace(t *testing.T) {
	base := migrateBase(t)
	dir := filepath.Join(base, "replaced")
	if err := writeCityVersion(dir, StateVersion); err != nil {
		t.Fatal(err)
	}
	pid := startListenerStandIn(t, dir, "doctor-listener.sh", "sleep 30\n")
	if err := writeListenerPid(dir, pid, testListenerBuildID); err != nil {
		t.Fatal(err)
	}
	// The retired listener's last publication is still the document on disk.
	document := listenerstate.State{
		Schema:      listenerstate.SchemaV1,
		BuildID:     testListenerBuildID,
		PublishedAt: time.Now().Add(-time.Minute).UTC(),
		Sessions:    map[string]listenerstate.Session{},
		Blocks:      map[string]listenerstate.Block{},
	}
	raw, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(listenerstate.Path(dir), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	fresh, err := ListenerDoctor(ListenerDoctorOptions{BuildID: testListenerBuildID})
	if err != nil {
		t.Fatalf("doctor inside the replacement grace: %v", err)
	}
	if fresh.Faults() != 0 {
		t.Fatalf("faults = %d (%+v), want 0: a fresh pid record is a replacement, not a wedge",
			fresh.Faults(), fresh.Cities)
	}

	past := time.Now().Add(-time.Minute)
	if err := os.Chtimes(listenerPidPath(dir), past, past); err != nil {
		t.Fatal(err)
	}
	wedged, err := ListenerDoctor(ListenerDoctorOptions{BuildID: testListenerBuildID})
	if err != nil {
		t.Fatalf("doctor past the replacement grace: %v", err)
	}
	if wedged.Faults() != 1 || !strings.Contains(wedged.Cities[0].Fault, "wedged") {
		t.Errorf("past the grace = %+v, want one wedge fault", wedged.Cities)
	}
}

// TestListenerDoctorHugeMaxAgeDoesNotWedge is the overflow case: ResolveMaxAge
// accepts 1752000h, and maxAge+grace for it wraps negative, which would report
// a one-second-old document as wedged. The combined bound must saturate.
func TestListenerDoctorHugeMaxAgeDoesNotWedge(t *testing.T) {
	for _, raw := range []string{"1752000h", "2562047h47m16.854775807s"} {
		t.Run(raw, func(t *testing.T) {
			base := migrateBase(t)
			dir := filepath.Join(base, "huge-bound")
			startListenerFixture(t, dir)
			// The document is a second old: past the default bound, but nowhere
			// near this one.
			document := listenerstate.State{
				Schema:      listenerstate.SchemaV1,
				BuildID:     testListenerBuildID,
				PublishedAt: time.Now().Add(-time.Second).UTC(),
				Sessions:    map[string]listenerstate.Session{},
				Blocks:      map[string]listenerstate.Block{},
			}
			rawDoc, err := json.Marshal(document)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(listenerstate.Path(dir), rawDoc, 0o644); err != nil {
				t.Fatal(err)
			}
			t.Setenv(listenerMaxAgeEnv, raw)

			rep, err := ListenerDoctor(ListenerDoctorOptions{BuildID: testListenerBuildID})
			if err != nil {
				t.Fatalf("ListenerDoctor: %v", err)
			}
			if rep.Faults() != 0 {
				t.Fatalf("faults = %d (%+v), want 0: a huge accepted bound must not wrap",
					rep.Faults(), rep.Cities)
			}
		})
	}
}

// startListenerFixture seeds one healthy city: a live script, its pid file, a
// fresh document and a heartbeat.
func startListenerFixture(t *testing.T, dir string) {
	t.Helper()
	if err := writeCityVersion(dir, StateVersion); err != nil {
		t.Fatal(err)
	}
	listenerDir := filepath.Join(dir, "listener")
	if err := os.MkdirAll(listenerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(listenerDir, "listener.lua")
	if err := os.WriteFile(script, []byte("-- stand-in\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stub := filepath.Join(listenerDir, "fixture-listener.sh")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	child := exec.Command(stub, script)
	if err := child.Start(); err != nil {
		t.Fatalf("start fixture listener: %v", err)
	}
	t.Cleanup(func() {
		_ = child.Process.Kill()
		_ = child.Wait()
	})
	if err := writeListenerPid(dir, child.Process.Pid, testListenerBuildID); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(listenerDir, "heartbeat"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	document := listenerstate.State{
		Schema:      listenerstate.SchemaV1,
		BuildID:     testListenerBuildID,
		PublishedAt: time.Now().UTC(),
		Sessions:    map[string]listenerstate.Session{},
		Blocks:      map[string]listenerstate.Block{},
	}
	raw, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(listenerstate.Path(dir), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}
