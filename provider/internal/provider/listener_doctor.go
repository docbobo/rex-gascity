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
// exactly one of the four contract states -- running, stopped, wedged or
// wrong-build -- with the process, document, heartbeat and log it inspected. It
// never signals a process; --fix only drops sidecars of a city that has no live
// listener and no readable, fresh document.

// The four listener states (REQ-001). They are the only classification tokens;
// an inspection failure (ListenerCityDoctor.Err) is not a listener state.
const (
	ListenerStateRunning    = "running"
	ListenerStateStopped    = "stopped"
	ListenerStateWedged     = "wedged"
	ListenerStateWrongBuild = "wrong-build"
)

// ListenerDoctorOptions are the one switch set of the listener doctor row.
type ListenerDoctorOptions struct {
	// Fix removes stale sidecars. It never touches state.json and never
	// signals a process.
	Fix bool
	// DryRun reports what Fix would remove without removing it.
	DryRun bool
	// CurrentBuildID is the running provider's listener build identity
	// (ListenerBuildID). It is injected by cmd/gc-runtime-rex from the same
	// helper the spawn path uses, so the doctor never defines an identity
	// rule of its own. Empty means a devel or unidentified build: no listener
	// is trusted and every city is stopped/not-applicable (REQ-012).
	CurrentBuildID string
	// StaleAfter is the spawner's idle window (listenerStaleAfter,
	// GC_REX_LISTENER_STALE_AFTER, default 600 s, clamped [60 s, 24 h]). Zero
	// means "resolve it from the environment".
	StaleAfter time.Duration
	// Now is the clock. Zero means time.Now(); tests inject a fixed clock.
	Now time.Time
	// ident answers process identity for a recorded listener pid. nil means
	// the /proc adapter. The doctor runs as a separate process with no
	// Provider, so "the same implementation" means the same procFS adapter,
	// not a shared object. Tests inject a fake here.
	ident procIdent
}

// ListenerCityDoctor is one city's listener row. The evidence fields are the
// absolute files and the ages the classifier decides from; State is the one of
// the four tokens (empty only for an inspection failure, which is not a state).
type ListenerCityDoctor struct {
	City  string
	Dir   string
	State string

	Pid          int
	PidBuildID   string
	ProcessAlive bool
	Identity     bool

	CurrentBuildID  string
	ObservedBuildID string

	PidPath       string
	DocumentPath  string
	HeartbeatPath string
	LogPath       string

	Document      bool
	DocumentBuild string
	DocumentErr   string
	DocumentAge   time.Duration
	DocumentFresh bool
	FutureDated   bool
	HeartbeatAge  time.Duration
	HasHeartbeat  bool
	LogBytes      int64
	LastLog       string

	ThresholdMaxAge     time.Duration
	ThresholdStaleAfter time.Duration

	Cleared []string
	Fault   string
	Note    string
	Err     string

	// The parsed document and the clock its age was measured against, kept so
	// the acceptance predicate can ask listenerstate's shared verdict without
	// re-deriving either. Both are set only when the document parsed.
	documentState listenerstate.State
	documentAt    time.Time
}

// ListenerDoctorReport is every city's row plus whether anything was fixed.
type ListenerDoctorReport struct {
	Fix            bool
	DryRun         bool
	CurrentBuildID string
	Cities         []ListenerCityDoctor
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

// Faults counts the cities that need attention: wedged and wrong-build (exit 1).
func (r ListenerDoctorReport) Faults() int {
	n := 0
	for _, c := range r.Cities {
		if c.State == ListenerStateWedged || c.State == ListenerStateWrongBuild {
			n++
		}
	}
	return n
}

// Cleared counts the cities a fix removed sidecars from (or would, in a dry
// run).
func (r ListenerDoctorReport) Cleared() int {
	n := 0
	for _, c := range r.Cities {
		if len(c.Cleared) > 0 {
			n++
		}
	}
	return n
}

// ListenerStaleAfter is the spawner's idle window for callers outside the
// package. The doctor renders the same bound the spawn path enforces, so the
// rule stays in listener_spawn.go.
func ListenerStaleAfter() time.Duration { return listenerStaleAfter() }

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
	rep := ListenerDoctorReport{Fix: opts.Fix, DryRun: opts.DryRun, CurrentBuildID: opts.CurrentBuildID}
	for _, un := range disk.Unreadable() {
		absDir := un.Dir
		if abs, err := filepath.Abs(un.Dir); err == nil {
			absDir = abs
		}
		// An unreadable city still has the report's known current build id; only
		// its observed build stays unknown, because no document could be read.
		row := ListenerCityDoctor{City: un.City, Dir: un.Dir, Err: un.Err, CurrentBuildID: opts.CurrentBuildID}
		d := listenerstate.Of(absDir)
		row.PidPath = d.Pid()
		row.DocumentPath = d.Path()
		row.HeartbeatPath = d.Heartbeat()
		row.LogPath = d.Log()
		rep.Cities = append(rep.Cities, row)
	}
	for _, dir := range disk.Dirs() {
		rep.Cities = append(rep.Cities, listenerDoctorCity(dir, opts))
	}
	return rep, nil
}

// listenerDoctorCity collects the evidence for one city and classifies it.
// Every rule it applies is the provider's own: readListenerPid/listenerIdentity
// for the process, listenerstate.ReadFile/Fresh/ResolveMaxAge for the document,
// and listenerStaleAfter for the heartbeat.
func listenerDoctorCity(dir string, opts ListenerDoctorOptions) ListenerCityDoctor {
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	staleAfter := opts.StaleAfter
	if staleAfter <= 0 {
		staleAfter = listenerStaleAfter()
	}
	ident := opts.ident
	if ident == nil {
		ident = defaultProcIdent
	}

	decoded, ok := cityscope.DirName(dir)
	if !ok {
		decoded = filepath.Base(dir)
	}
	c := ListenerCityDoctor{
		City:                cityscope.EffectiveCity(dir, decoded, cityRecords{}),
		Dir:                 dir,
		CurrentBuildID:      opts.CurrentBuildID,
		ThresholdStaleAfter: staleAfter,
	}

	// The evidence paths are absolute even when the walk's base is not.
	absDir := dir
	if abs, err := filepath.Abs(dir); err == nil {
		absDir = abs
	}
	d := listenerstate.Of(absDir)
	c.PidPath = d.Pid()
	c.DocumentPath = d.Path()
	c.HeartbeatPath = d.Heartbeat()
	c.LogPath = d.Log()

	rec, hasPid := readListenerPid(listenerstate.Of(dir))
	if hasPid {
		c.Pid = rec.Pid
		c.PidBuildID = rec.BuildID
		c.ProcessAlive = ident.Alive(rec.Pid)
		c.Identity = listenerIdentityWith(ident, rec)
	}

	maxAge, ageErr := listenerstate.ResolveMaxAge(os.Getenv(listenerMaxAgeEnv))
	if ageErr != nil {
		// An invalid value is reported as a note; the reader's default keeps
		// the evidence meaningful (REQ-014, plan D2).
		maxAge = listenerstate.DefaultMaxAge
	}
	c.ThresholdMaxAge = maxAge

	// The doctor asks the same reader the provider uses, so its answer is the
	// provider's answer.
	st, docOK, docErr := listenerstate.ReadFile(dir)
	switch {
	case docErr != nil:
		c.DocumentErr = docErr.Error()
	case docOK:
		c.Document = true
		c.DocumentBuild = st.BuildID
		c.DocumentAge = now.Sub(st.PublishedAt)
		c.DocumentFresh = st.Fresh(now, maxAge)
		c.documentState = st
		c.documentAt = now
		// Future-dated beyond the reader's tolerance: the document claims a
		// publication time more than maxAge ahead of the clock (REQ-004).
		if maxAge > 0 && -c.DocumentAge > maxAge {
			c.FutureDated = true
		}
	}

	if info, err := os.Stat(c.HeartbeatPath); err == nil {
		c.HasHeartbeat = true
		c.HeartbeatAge = now.Sub(info.ModTime())
	}
	if info, err := os.Stat(c.LogPath); err == nil {
		c.LogBytes = info.Size()
		c.LastLog = lastLogLine(c.LogPath)
	}

	// Show the build the process/document claims: the pid record first, the
	// document second (REQ-005).
	if hasPid {
		c.ObservedBuildID = rec.BuildID
	} else if c.Document {
		c.ObservedBuildID = c.DocumentBuild
	}

	// A document ReadFile error is only a listener state when a live listener
	// of this build exists (wedged). Without one, a foreign fresh document
	// cannot be ruled out, so it stays an inspection failure (REQ-007,
	// REQ-011). A devel build has no listener at all and is stopped with a
	// note (REQ-012).
	sameBuildLive := c.Identity && c.CurrentBuildID != "" && c.PidBuildID == c.CurrentBuildID
	if c.DocumentErr != "" && !sameBuildLive && c.CurrentBuildID != "" {
		c.Err = c.DocumentErr
	}

	listenerDoctorRefresh(&c, ageErr)
	if opts.Fix || opts.DryRun {
		listenerDoctorClear(&c, opts, ageErr)
	}
	return c
}

// listenerDoctorRefresh applies the pure classifier and derives the human
// fault/note from the same evidence.
func listenerDoctorRefresh(c *ListenerCityDoctor, ageErr error) {
	c.State = listenerDoctorClassify(*c)
	c.Fault = listenerDoctorFault(*c)
	c.Note = listenerDoctorNote(*c, ageErr)
}

// listenerDoctorClassify is the pure precedence rule (REQ-001):
// inspection error (not a state) > wrong-build > wedged > running > stopped.
func listenerDoctorClassify(c ListenerCityDoctor) string {
	if c.Err != "" {
		return ""
	}
	if c.CurrentBuildID == "" {
		// Devel/unidentified build: no listener is trusted, never
		// wrong-build (REQ-012).
		return ListenerStateStopped
	}
	live := c.Identity
	sameBuild := live && c.PidBuildID == c.CurrentBuildID

	wrong := live && c.PidBuildID != c.CurrentBuildID
	if c.Document && c.DocumentFresh && c.DocumentBuild != c.CurrentBuildID {
		wrong = true
	}
	if wrong {
		return ListenerStateWrongBuild
	}
	if sameBuild {
		if c.DocumentErr == "" && listenerDoctorDocumentCurrent(c) &&
			c.HasHeartbeat && c.HeartbeatAge <= c.ThresholdStaleAfter {
			return ListenerStateRunning
		}
		return ListenerStateWedged
	}
	return ListenerStateStopped
}

// listenerDoctorDocumentCurrent reports whether the document is one the reader
// would serve. The rule is listenerstate's shared verdict; only the age policy
// differs: with the cache disabled (maxAge = 0) the age test is not applicable,
// so presence, parse and identity still decide.
func listenerDoctorDocumentCurrent(c ListenerCityDoctor) bool {
	if !c.Document || c.DocumentErr != "" {
		return false
	}
	policy := listenerstate.AgePolicy{Bound: c.ThresholdMaxAge}
	if c.ThresholdMaxAge <= 0 {
		policy = listenerstate.AgePolicy{PresenceOnly: true}
	}
	return c.documentState.Verdict(c.documentAt, c.CurrentBuildID, policy).Accepted
}

// listenerDoctorFault names the one thing that is wrong for a city, or "". A
// stopped city is healthy and never carries a fault.
func listenerDoctorFault(c ListenerCityDoctor) string {
	switch c.State {
	case ListenerStateWrongBuild:
		if c.Identity && c.PidBuildID != c.CurrentBuildID {
			return fmt.Sprintf("listener pid %d records build %q, the current build is %q",
				c.Pid, c.PidBuildID, c.CurrentBuildID)
		}
		return fmt.Sprintf("the fresh document records build %q, the current build is %q",
			c.DocumentBuild, c.CurrentBuildID)
	case ListenerStateWedged:
		var parts []string
		switch {
		case c.DocumentErr != "":
			parts = append(parts, "the document is unreadable: "+c.DocumentErr)
		case !c.Document:
			parts = append(parts, "no state document has been published")
		case c.FutureDated:
			parts = append(parts, fmt.Sprintf("the document is future-dated by %s",
				(-c.DocumentAge).Round(time.Second)))
		case c.DocumentBuild != c.CurrentBuildID:
			parts = append(parts, fmt.Sprintf("the document build %q does not match the current build %q",
				c.DocumentBuild, c.CurrentBuildID))
		case c.ThresholdMaxAge > 0 && !c.DocumentFresh:
			parts = append(parts, fmt.Sprintf("the document is %s old, older than max_age %s",
				c.DocumentAge.Round(time.Second), c.ThresholdMaxAge))
		}
		switch {
		case !c.HasHeartbeat:
			parts = append(parts, "the heartbeat is missing")
		case c.HeartbeatAge > c.ThresholdStaleAfter:
			parts = append(parts, fmt.Sprintf("the heartbeat is %s old, older than stale_after %s",
				c.HeartbeatAge.Round(time.Second), c.ThresholdStaleAfter))
		}
		return fmt.Sprintf("pid %d is a live listener of this build but %s",
			c.Pid, strings.Join(parts, "; "))
	}
	return ""
}

// listenerDoctorNote explains a healthy-but-notable row: devel, sidecar debris,
// a gone writer and an invalid bound are notes, not faults.
func listenerDoctorNote(c ListenerCityDoctor, ageErr error) string {
	if c.Err != "" {
		return ""
	}
	if c.CurrentBuildID == "" {
		return "provider has no build identity; the listener is not applicable"
	}
	var notes []string
	if ageErr != nil {
		notes = append(notes, fmt.Sprintf("invalid %s (%v): using the default %s",
			listenerMaxAgeEnv, ageErr, listenerstate.DefaultMaxAge))
	}
	if c.State == ListenerStateStopped {
		switch {
		case c.HasHeartbeat && c.Pid == 0:
			notes = append(notes, "heartbeat exists but no listener pid is recorded")
		case c.Pid != 0 && !c.Identity:
			notes = append(notes, fmt.Sprintf("pid record names pid %d, which is not a live listener of this build", c.Pid))
		case c.Pid == 0 && !c.Document && !c.HasHeartbeat:
			notes = append(notes, "no document, no heartbeat: listener not needed yet")
		}
		if c.Document && c.DocumentFresh && c.DocumentBuild == c.CurrentBuildID && !c.Identity {
			notes = append(notes, "the last document is fresh but its writer is gone")
		}
	}
	return strings.Join(notes, "; ")
}

// listenerDoctorClear is the bounded fix (REQ-008): only a stopped city whose
// pid is not a verified live listener and whose document is readable and not
// fresh loses its sidecars. A document that cannot be read leaves freshness
// unknown — the devel build keeps its row stopped (REQ-012) — so it is not
// debris and its sidecars stay. state.json is never removed and no process is
// ever signalled.
func listenerDoctorClear(c *ListenerCityDoctor, opts ListenerDoctorOptions, ageErr error) {
	if c.Err != "" || c.State != ListenerStateStopped || c.Identity || c.DocumentErr != "" || c.DocumentFresh {
		return
	}
	for _, path := range []string{c.PidPath, c.HeartbeatPath, c.LogPath} {
		if _, err := os.Stat(path); err != nil {
			continue
		}
		if opts.DryRun || !opts.Fix {
			c.Cleared = append(c.Cleared, filepath.Base(path))
			continue
		}
		if err := os.Remove(path); err != nil {
			c.Err = fmt.Sprintf("remove %s: %v", path, err)
			continue
		}
		// The sidecar is gone, so its evidence must go with it: a partial
		// cleanup keeps the error and the cleared list, but never reports a
		// pid record or a log this pass deleted (REQ-008).
		listenerDoctorRecollect(c, path)
		c.Cleared = append(c.Cleared, filepath.Base(path))
	}
	if opts.DryRun || !opts.Fix || c.Err != "" {
		return
	}
	// The debris is gone: re-ask the same question of the city as it now
	// stands, so a real fix settles to stopped and a second fix removes
	// nothing (REQ-008).
	listenerDoctorRefresh(c, ageErr)
}

// listenerDoctorRecollect drops the evidence of a sidecar a fix just removed.
// A sidecar os.Remove refused keeps its evidence: the error and the cleared
// list are what report the unfinished cleanup.
func listenerDoctorRecollect(c *ListenerCityDoctor, path string) {
	switch path {
	case c.PidPath:
		c.Pid = 0
		c.PidBuildID = ""
		c.ProcessAlive = false
		c.Identity = false
		c.ObservedBuildID = ""
		if c.Document {
			c.ObservedBuildID = c.DocumentBuild
		}
	case c.HeartbeatPath:
		c.HasHeartbeat = false
		c.HeartbeatAge = 0
	case c.LogPath:
		c.LogBytes = 0
		c.LastLog = ""
	}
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
