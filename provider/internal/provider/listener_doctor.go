package provider

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/docbobo/rex-gascity/internal/cityscope"
	"github.com/docbobo/rex-gascity/internal/listenerstate"
)

// The listener doctor is read-only evidence about the spawn path (REQ-010). It
// walks every city state dir the runtime already owns and reports, per city,
// the listener process, the published document, the heartbeat and the log. It
// never signals a process; --fix only drops sidecars of a city that has no live
// listener and no fresh document.

// ListenerDoctorOptions are the one switch set of the listener doctor row.
type ListenerDoctorOptions struct {
	// Fix removes stale sidecars. It never touches state.json and never
	// signals a process.
	Fix bool
	// DryRun reports what Fix would remove without removing it.
	DryRun bool
	// BuildID is the running provider's listener build identity
	// (ListenerBuildID). Empty for a devel build, which can never match a
	// recorded pid and therefore has no wedge to name.
	BuildID string
}

// ListenerCityDoctor is one city's listener row.
type ListenerCityDoctor struct {
	City string
	Dir  string

	Pid          int
	PidBuildID   string
	ProcessAlive bool
	Identity     bool

	Document      bool
	DocumentBuild string
	DocumentAge   time.Duration
	DocumentFresh bool
	HeartbeatAge  time.Duration
	HasHeartbeat  bool
	LogBytes      int64
	LastLog       string
	Cleared       []string
	Fault         string
	Note          string
	Err           string
}

// ListenerDoctorReport is every city's row plus whether anything was fixed.
type ListenerDoctorReport struct {
	Fix    bool
	DryRun bool
	Cities []ListenerCityDoctor
}

// Failed reports a state dir the doctor could not read (exit 2).
func (r ListenerDoctorReport) Failed() bool {
	for _, c := range r.Cities {
		if c.Err != "" {
			return true
		}
	}
	return false
}

// Faults counts the cities with a fault (exit 1).
func (r ListenerDoctorReport) Faults() int {
	n := 0
	for _, c := range r.Cities {
		if c.Fault != "" {
			n++
		}
	}
	return n
}

// Cleared counts the cities a fix removed sidecars from (or would, in a dry
// run). A cleared fault is settled: Faults no longer counts it.
func (r ListenerDoctorReport) Cleared() int {
	n := 0
	for _, c := range r.Cities {
		if len(c.Cleared) > 0 {
			n++
		}
	}
	return n
}

// ListenerDoctor builds the listener doctor report over every city under the
// state base, the same walk the migration doctor uses.
func ListenerDoctor(opts ListenerDoctorOptions) (ListenerDoctorReport, error) {
	base, err := stateBase()
	if err != nil {
		return ListenerDoctorReport{}, err
	}
	disk, err := cityscope.FromDisk(base, cityRecords{}, cityLabels)
	if err != nil {
		return ListenerDoctorReport{}, err
	}
	rep := ListenerDoctorReport{Fix: opts.Fix, DryRun: opts.DryRun}
	now := time.Now()
	for _, un := range disk.Unreadable() {
		rep.Cities = append(rep.Cities, ListenerCityDoctor{City: un.City, Dir: un.Dir, Err: un.Err})
	}
	for _, dir := range disk.Dirs() {
		rep.Cities = append(rep.Cities, listenerDoctorCity(dir, now, opts))
	}
	return rep, nil
}

func listenerDoctorCity(dir string, now time.Time, opts ListenerDoctorOptions) ListenerCityDoctor {
	decoded, ok := cityscope.DirName(dir)
	if !ok {
		decoded = filepath.Base(dir)
	}
	c := ListenerCityDoctor{City: cityscope.EffectiveCity(dir, decoded, cityRecords{}), Dir: dir}
	listenerDir := filepath.Join(dir, "listener")

	rec, hasPid := readListenerPid(dir)
	if hasPid {
		c.Pid = rec.Pid
		c.PidBuildID = rec.BuildID
		c.ProcessAlive = listenerPidAlive(rec.Pid)
		c.Identity = listenerIdentity(rec)
	}

	// The doctor asks the same reader the provider uses, so its answer is the
	// provider's answer.
	maxAge, ageErr := listenerstate.ResolveMaxAge(os.Getenv(listenerMaxAgeEnv))
	ageKnown := ageErr == nil
	if ageErr != nil {
		// The reader reads live then and the spawner never retires on age
		// (listenerWithinFirstPublishGrace), so the fallback keeps the
		// freshness report meaningful: it never decides a wedge (D3).
		maxAge = listenerstate.DefaultMaxAge
	}
	grace := listenerFirstPublishGrace(maxAge)

	if st, ok, err := listenerstate.ReadFile(dir); err != nil {
		c.Err = err.Error()
	} else if ok {
		c.Document = true
		c.DocumentBuild = st.BuildID
		c.DocumentAge = now.Sub(st.PublishedAt)
		c.DocumentFresh = st.Fresh(now, maxAge)
	}

	// The wedge predicate mirrors listenerWithinFirstPublishGrace
	// (listener_spawn.go): the document decides when this build published one
	// recently, the pid record's mtime otherwise, so a same-build replacement
	// keeps the grace its fresh record starts even while the retired listener's
	// document is still on disk. wedgeAge is only what the fault message names;
	// a cold start inside the grace never faults.
	pidAge, hasPidRecord := time.Duration(0), false
	if info, err := os.Stat(listenerPidPath(dir)); err == nil {
		pidAge, hasPidRecord = now.Sub(info.ModTime()), true
	}
	wedgeAge := c.DocumentAge
	if !c.Document {
		wedgeAge = pidAge
	}
	wedge := ageKnown && grace > 0 && c.Identity && opts.BuildID != "" &&
		c.PidBuildID == opts.BuildID && !listenerDoctorWithinGrace(c, maxAge, grace, pidAge, hasPidRecord)

	heartbeat := filepath.Join(listenerDir, "heartbeat")
	if info, err := os.Stat(heartbeat); err == nil {
		c.HasHeartbeat = true
		c.HeartbeatAge = now.Sub(info.ModTime())
	}
	if info, err := os.Stat(filepath.Join(listenerDir, "listener.log")); err == nil {
		c.LogBytes = info.Size()
		c.LastLog = lastLogLine(filepath.Join(listenerDir, "listener.log"))
	}

	c.Fault = listenerDoctorFault(c, opts, wedge, wedgeAge)
	if c.Pid == 0 && !c.Document && !c.HasHeartbeat {
		c.Note = "no document, no heartbeat: listener not needed yet"
	}
	if ageErr != nil {
		// The invalid setting is not a fault: the spawner exempts it from
		// age-based retirement, so exit 1 would name a listener that is fine.
		c.Note = fmt.Sprintf("invalid %s (%v): age-based wedge detection disabled",
			listenerMaxAgeEnv, ageErr)
	}

	if opts.Fix && c.Fault != "" && !c.Identity && !c.DocumentFresh {
		// Only a city with no live listener and no fresh document: the
		// sidecars are debris. state.json is never removed and no process is
		// ever signalled.
		for _, name := range []string{"listener.pid", "heartbeat", "listener.log"} {
			path := filepath.Join(listenerDir, name)
			if _, err := os.Stat(path); err != nil {
				continue
			}
			if opts.DryRun {
				c.Cleared = append(c.Cleared, name)
				continue
			}
			if err := os.Remove(path); err != nil {
				c.Err = fmt.Sprintf("remove %s: %v", path, err)
				continue
			}
			c.Cleared = append(c.Cleared, name)
		}
		// The debris is gone, so the fault it named is settled: re-ask the same
		// question of the city as it now stands. A dry run keeps the fault, so
		// its exit code still says the city needs attention.
		if !opts.DryRun && c.Err == "" {
			cleared := c
			cleared.Pid = 0
			cleared.PidBuildID = ""
			cleared.HasHeartbeat = false
			c.Fault = listenerDoctorFault(cleared, opts, false, 0)
		}
	}
	return c
}

// listenerDoctorWithinGrace reports whether this build's live listener is still
// inside its first-publish grace, with the spawner's rule (BR-6, D7): the
// document's age when this build published one recently, otherwise the pid
// record's, so a replacement of the same build keeps the grace its fresh record
// starts. A vanished record leaves the process alone, as the spawner does.
func listenerDoctorWithinGrace(c ListenerCityDoctor, maxAge, grace, pidAge time.Duration, hasPidRecord bool) bool {
	if c.Document && c.DocumentBuild == c.PidBuildID &&
		c.DocumentAge <= listenerBoundAdd(maxAge, grace) {
		return true
	}
	if !hasPidRecord {
		return true
	}
	return pidAge < grace
}

// listenerDoctorFault names the one thing that is wrong for a city, or "". It
// stays pure: the bounds, the wedge predicate and its age are resolved by the
// caller.
func listenerDoctorFault(c ListenerCityDoctor, opts ListenerDoctorOptions, wedge bool, wedgeAge time.Duration) string {
	switch {
	case c.Pid != 0 && !c.Identity:
		return fmt.Sprintf("pid file names pid %d, which is not a live listener of this build", c.Pid)
	case c.HasHeartbeat && c.Pid == 0:
		return "heartbeat exists but no listener pid is recorded"
	case wedge:
		// This build's own listener, alive, past its first-publish grace and
		// still without an acceptable document: it is wedged (D6). With the
		// reader bound disabled (grace 0) or unparseable, the reader never asks,
		// so there is no wedge to name.
		return fmt.Sprintf("pid %d is this build's listener but has published no document for %s (wedged)",
			c.Pid, wedgeAge.Round(time.Second))
	case c.Document && c.PidBuildID != "" && c.DocumentBuild != c.PidBuildID && c.DocumentFresh:
		return fmt.Sprintf("document build %s does not match listener build %s", c.DocumentBuild, c.PidBuildID)
	}
	return ""
}

// lastLogLine returns the last non-empty line of the listener log, bounded so a
// large log never lands in a doctor row.
func lastLogLine(path string) string {
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return ""
	}
	const window = 4096
	if len(data) > window {
		data = data[len(data)-window:]
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	line := strings.TrimSpace(lines[len(lines)-1])
	if len(line) > 200 {
		line = line[len(line)-200:]
	}
	return line
}
