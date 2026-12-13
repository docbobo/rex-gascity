package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/docbobo/rex-gascity/internal/listenerstate"
	"github.com/docbobo/rex-gascity/internal/rex"
)

// The provider starts the per-city listener on demand. The listener is the
// other half of the reader landed in #354: the same document
// (rex.listener.state.v1) is written by pack/listener/listener.lua, and the
// provider only starts that script when a read-only observation resolves a
// session and no acceptable document exists.
//
// Every rule here is about one city state dir D:
//
//	D/listener/state.json    the document (writer: the script)
//	D/listener/heartbeat     touched by every read-only observation
//	D/listener/listener.pid  pid, build id and start ticks of the script
//	D/listener/listener.log  the script's stdout/stderr, append-only
//	D/listener/spawn.lock    the election that starts at most one script
const (
	// listenerSpawnEnv is the one switch over the spawn path (REQ-008). Only
	// 0, false and off (case-insensitive, trimmed) disable it.
	listenerSpawnEnv = "GC_REX_LISTENER_SPAWN"
	// listenerScriptEnv names the script explicitly (tests, explicit
	// operators). It outranks the pack-dir conventions below.
	listenerScriptEnv = "GC_REX_LISTENER_SCRIPT"
	// listenerPackDirEnv is the pack root gc already exports to pack scripts.
	listenerPackDirEnv = "GC_PACK_DIR"
	// listenerRexPackDirEnv is the pack root the runtime shim exports before
	// it execs the cached binary. It is the guaranteed in-repo path (D8).
	listenerRexPackDirEnv = "GC_REX_PACK_DIR"
	// listenerBinEnv is the rex binary the op's client also uses.
	listenerBinEnv = "GC_REX_BIN"

	// defaultListenerStaleAfter is the idle window passed to the script when
	// the provider's own environment does not say otherwise (D3). It stays
	// far above the reader's 3 s freshness bound, as docs/listener.md requires.
	defaultListenerStaleAfter = 600 * time.Second
	minListenerStaleAfter     = 60 * time.Second
	maxListenerStaleAfter     = 24 * time.Hour
)

// listenerSpawnSpec is the one input the spawner needs. It carries resolved
// values only: the session the op resolved, the state dir, the script path and
// the heartbeat the provider touches.
type listenerSpawnSpec struct {
	Session    rex.SessionID
	StateDir   listenerstate.Dir
	Script     string
	Heartbeat  string
	BuildID    string
	StaleAfter time.Duration
	// Bin is the rex binary (argv[0]); empty means "rex" on PATH.
	Bin string
	// Ident answers process identity for this spawn. nil means the /proc
	// adapter.
	Ident procIdent
	// RetireWait and RetirePoll bound the SIGTERM-to-SIGKILL escalation.
	// Zero means the production 1s wait and 20ms poll.
	RetireWait time.Duration
	RetirePoll time.Duration
}

// identity returns the process-identity port this spawn uses, defaulting to the
// /proc adapter.
func (s listenerSpawnSpec) identity() procIdent {
	if s.Ident != nil {
		return s.Ident
	}
	return defaultProcIdent
}

// listenerSpawner starts one listener. The default is spawnListenerProcess; a
// test replaces it with WithListenerSpawner and observes the spec instead of
// forking.
type listenerSpawner func(ctx context.Context, spec listenerSpawnSpec) error

// WithListenerSpawner replaces the spawn seam. It exists for tests and for a
// host that must start the script itself.
func WithListenerSpawner(s listenerSpawner) Option {
	return func(p *Provider) { p.listenerSpawner = s }
}

// listenerSpawnEnabled reports whether the spawn path may run at all. It is
// the only place GC_REX_LISTENER_SPAWN is read (REQ-008).
func (p *Provider) listenerSpawnEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(listenerSpawnEnv))) {
	case "0", "false", "off":
		return false
	}
	return true
}

// listenerScriptPath resolves the listener script with the one documented
// order (D8): GC_REX_LISTENER_SCRIPT, then $GC_PACK_DIR/listener/listener.lua,
// then $GC_REX_PACK_DIR/listener/listener.lua. A candidate is used only when
// it names a regular, readable file, so a stale variable never blocks a later
// candidate.
func (p *Provider) listenerScriptPath() (string, bool) {
	candidates := []string{
		strings.TrimSpace(os.Getenv(listenerScriptEnv)),
		listenerScriptUnder(os.Getenv(listenerPackDirEnv)),
		listenerScriptUnder(os.Getenv(listenerRexPackDirEnv)),
	}
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		info, err := os.Stat(candidate)
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o444 == 0 {
			continue
		}
		return candidate, true
	}
	return "", false
}

// listenerScriptUnder joins a pack location under packDir, not a city-state
// path: it is the one exempt join for AC-6, because the listener script lives
// in the pack, not in the city state dir.
func listenerScriptUnder(packDir string) string {
	if packDir == "" {
		return ""
	}
	return filepath.Join(packDir, "listener", "listener.lua")
}

// listenerStaleAfter is the idle window the provider passes explicitly
// (REQ-005, D3): a positive number of seconds, clamped to [60, 86400], default
// 600. The script's own 30 s default stays for manual runs.
func listenerStaleAfter() time.Duration {
	raw := strings.TrimSpace(os.Getenv("GC_REX_LISTENER_STALE_AFTER"))
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return defaultListenerStaleAfter
	}
	d := time.Duration(n) * time.Second
	if d < minListenerStaleAfter {
		return minListenerStaleAfter
	}
	if d > maxListenerStaleAfter {
		return maxListenerStaleAfter
	}
	return d
}

// touchListenerHeartbeat is the read-side half of REQ-004: every read-only
// observation says "the provider is still reading this city", so the script
// knows when nobody is left. It is best effort: a failure is a warn-once and
// never changes the answer.
func (p *Provider) touchListenerHeartbeat() {
	if !p.listenerSpawnEnabled() || p.listenerBuildID == "" {
		return
	}
	dir, ok := p.listenerStateDir()
	if !ok {
		return
	}
	p.writeListenerHeartbeat(listenerstate.Of(dir))
}

// heartbeatBodyLimit bounds the read of the existing body. A build id is one
// short line; a corrupt file is never read whole.
const heartbeatBodyLimit = 512

// writeListenerHeartbeat publishes this build's identity on the city heartbeat.
// Overwriting a body that names another build is last-writer-wins (D1): a
// refused write would leave this provider unable to claim the city, while the
// document's build id stays the safety net. The overwrite is logged once.
func (p *Provider) writeListenerHeartbeat(city listenerstate.Dir) {
	previous, err := writeHeartbeatFile(city.Heartbeat(), p.listenerBuildID)
	if err != nil {
		p.logListenerOnce("heartbeat", err)
		return
	}
	if previous != "" && previous != p.listenerBuildID {
		p.logListenerOnce("heartbeat", fmt.Errorf("replaced the heartbeat of build %s", previous))
	}
}

// writeHeartbeatFile makes path carry exactly buildID+"\n" and returns the body
// it replaced (trimmed; "" when the file was missing or its first line empty).
// The body already naming this build only moves the mtime. Any other body is
// written to a temporary in the same directory and renamed over the heartbeat,
// so a reader never sees a torn body and no temporary survives a failure.
func writeHeartbeatFile(path, buildID string) (string, error) {
	want := buildID + "\n"
	previous, err := readHeartbeatBody(path)
	if err != nil {
		return "", err
	}
	if previous == buildID {
		now := time.Now()
		return previous, os.Chtimes(path, now, now)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return previous, err
	}
	f, err := os.CreateTemp(dir, "heartbeat.*.tmp")
	if err != nil {
		return previous, err
	}
	temporary := f.Name()
	// Every error path below leaves no temporary behind; after a successful
	// rename the name no longer exists, so this removal is a no-op.
	defer func() { _ = os.Remove(temporary) }()
	if _, err := f.WriteString(want); err != nil {
		_ = f.Close()
		return previous, err
	}
	if err := f.Close(); err != nil {
		return previous, err
	}
	if err := os.Chmod(temporary, 0o644); err != nil {
		return previous, err
	}
	if err := os.Rename(temporary, path); err != nil {
		return previous, err
	}
	now := time.Now()
	return previous, os.Chtimes(path, now, now)
}

// readHeartbeatBody returns the trimmed first line of the heartbeat body, or ""
// when the file is missing. A body is a claim only when it is a build id; an
// empty body is "no claim" (BR-3), never an error in itself.
func readHeartbeatBody(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, heartbeatBodyLimit))
	if err != nil {
		return "", err
	}
	line, _, _ := strings.Cut(string(data), "\n")
	return strings.TrimSpace(line), nil
}

// maybeSpawnListener starts the listener for the session a read-only op just
// resolved. It is called only from the read-only observation paths (D7); a
// mutating op never reaches it.
//
// It does nothing when the switch is off, the build has no identity (a devel
// build reads live, REQ-006), there is no state dir, a fresh document from this
// build already answers (REQ-009: a fresh document adds no spawn at all), or no
// script can be resolved. A failure is a warn-once and never an op error: the
// read that triggered it still answers live.
func (p *Provider) maybeSpawnListener(ctx context.Context, sid rex.SessionID) {
	if !p.listenerSpawnEnabled() || p.listenerBuildID == "" {
		return
	}
	dir, ok := p.listenerStateDir()
	if !ok {
		return
	}
	if _, ok := p.listenerState(); ok {
		return
	}
	script, ok := p.listenerScriptPath()
	if !ok {
		p.logListenerOnce("spawn", errors.New("no listener script: set "+listenerScriptEnv+
			" or GC_PACK_DIR/GC_REX_PACK_DIR to the pack root"))
		return
	}
	spawn := p.listenerSpawner
	if spawn == nil {
		spawn = spawnListenerProcess
	}
	city := listenerstate.Of(dir)
	spec := listenerSpawnSpec{
		Session:    sid,
		StateDir:   city,
		Script:     script,
		Heartbeat:  city.Heartbeat(),
		BuildID:    p.listenerBuildID,
		StaleAfter: listenerStaleAfter(),
		Bin:        os.Getenv(listenerBinEnv),
		Ident:      p.listenerIdent,
	}
	if err := spawn(ctx, spec); err != nil {
		p.logListenerOnce("spawn", err)
	}
}

// spawnListenerProcess is the real spawner. The whole call is synchronous and
// bounded: one non-blocking election, a retirement check, then Start/Release.
// It never waits for the child and never holds a pipe (REQ-002, REQ-003).
func spawnListenerProcess(_ context.Context, spec listenerSpawnSpec) error {
	if err := os.MkdirAll(spec.StateDir.Subtree(), 0o755); err != nil {
		return err
	}
	release, held, err := flockExclusiveNow(spec.StateDir.Lock())
	if err != nil {
		return err
	}
	if held {
		// Another provider is starting one: the loser neither waits nor starts
		// a second script (REQ-001). Publishing the body says this read is
		// here, which is all the loser has to say.
		_, _ = writeHeartbeatFile(spec.Heartbeat, spec.BuildID)
		return nil
	}
	defer release()

	if !retireListenerLocked(spec) {
		// A script of this build is already running for the city.
		return nil
	}
	cmd, closeFiles, err := listenerCommand(spec)
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		closeFiles()
		return err
	}
	pid := cmd.Process.Pid
	closeFiles()
	// Release leaves the child running after this short-lived op exits and
	// stops the runtime from reaping it.
	_ = cmd.Process.Release()
	return writeListenerPidWith(spec.identity(), spec.StateDir, pid, spec.BuildID)
}

// listenerCommand builds the child exactly once, so a test can assert the
// argv, the environment vector, the detached session and the stdio without
// forking. closeFiles releases the parent's copies after Start.
func listenerCommand(spec listenerSpawnSpec) (*exec.Cmd, func(), error) {
	if err := os.MkdirAll(spec.StateDir.Subtree(), 0o755); err != nil {
		return nil, nil, err
	}
	logFile, err := os.OpenFile(spec.StateDir.Log(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, nil, err
	}
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		_ = logFile.Close()
		return nil, nil, err
	}
	bin := spec.Bin
	if bin == "" {
		bin = "rex"
	}
	// -s is required: the environment alone does not scope the event stream
	// (docs/listener.md). spec.Session is a binding.SessionID and already
	// carries the session: scheme, so the target must not add it a second
	// time: a double-prefixed target is rejected by `rex do`.
	cmd := exec.Command(bin, "do", "-s", string(spec.Session), spec.Script)
	cmd.Stdin = devNull
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	// The child gets its own session, so it survives the op's process group
	// and a kill of the op cannot take the listener down (REQ-002).
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Env = append(os.Environ(),
		"GC_REX_LISTENER_SESSION="+string(spec.Session),
		"GC_REX_LISTENER_STATE_DIR="+string(spec.StateDir),
		"GC_REX_LISTENER_HEARTBEAT="+spec.Heartbeat,
		"GC_REX_LISTENER_BUILD_ID="+spec.BuildID,
		"GC_REX_LISTENER_STALE_AFTER="+strconv.Itoa(int(spec.StaleAfter/time.Second)),
	)
	closeFiles := func() {
		_ = devNull.Close()
		_ = logFile.Close()
	}
	return cmd, closeFiles, nil
}

// listenerPidRecord is the pid sidecar: two lines of identity, written after
// Start so a later build can decide whether the pid is still ours.
type listenerPidRecord struct {
	Pid        int
	BuildID    string
	StartTicks uint64
}

func writeListenerPid(city listenerstate.Dir, pid int, buildID string) error {
	return writeListenerPidWith(defaultProcIdent, city, pid, buildID)
}

func writeListenerPidWith(ident procIdent, city listenerstate.Dir, pid int, buildID string) error {
	ticks, _ := ident.StartTicks(pid)
	body := fmt.Sprintf("pid=%d\nbuild_id=%s\nstart_ticks=%d\n", pid, buildID, ticks)
	path := city.Pid()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, []byte(body), 0o644); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

func readListenerPid(city listenerstate.Dir) (listenerPidRecord, bool) {
	data, err := os.ReadFile(city.Pid())
	if err != nil {
		return listenerPidRecord{}, false
	}
	var rec listenerPidRecord
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch key {
		case "pid":
			rec.Pid, _ = strconv.Atoi(value)
		case "build_id":
			rec.BuildID = value
		case "start_ticks":
			rec.StartTicks, _ = strconv.ParseUint(value, 10, 64)
		}
	}
	return rec, rec.Pid > 0
}

// listenerIdentity reports whether the recorded pid is still the listener this
// city started: it is alive, its start ticks match the record and its command
// line names a listener script. A failed check means the pid is informational
// only and must never be signalled (REQ-013).
func listenerIdentity(rec listenerPidRecord) bool {
	return listenerIdentityWith(defaultProcIdent, rec)
}

// listenerIdentityWith is listenerIdentity through an explicit process-identity
// port.
func listenerIdentityWith(ident procIdent, rec listenerPidRecord) bool {
	if rec.Pid <= 0 || !ident.Alive(rec.Pid) {
		return false
	}
	if rec.StartTicks != 0 {
		ticks, ok := ident.StartTicks(rec.Pid)
		if !ok || ticks != rec.StartTicks {
			return false
		}
	}
	cmdline, ok := ident.Cmdline(rec.Pid)
	if !ok {
		return false
	}
	return listenerCmdline(cmdline)
}

// listenerCmdline reports whether a process command line is a listener
// script. The pack dir may differ between builds, so the stable marker is the
// script's own path inside the pack ("listener/listener.lua").
func listenerCmdline(cmdline string) bool {
	return strings.Contains(cmdline, "listener.lua")
}

// listenerFirstPublishGraceFloor is the cold-start window: a listener this
// build started must not be killed before its first document exists. The
// measured first publish is 0.334 s (ADR-0043) and the reader bound is 3 s
// (listenerstate.DefaultMaxAge), so 5 s is the bound plus a 2 s margin.
const listenerFirstPublishGraceFloor = 5 * time.Second

// listenerBoundAdd adds two non-negative durations, saturating at the largest
// representable duration instead of wrapping negative. ResolveMaxAge accepts
// values up to time.Duration's maximum ("2562047h47m16.854775807s"), and a
// bound that wraps would call every document wedged, and retire a listener that
// published a second ago.
func listenerBoundAdd(a, b time.Duration) time.Duration {
	if b > 0 && a > time.Duration(math.MaxInt64)-b {
		return time.Duration(math.MaxInt64)
	}
	return a + b
}

// listenerFirstPublishGrace returns the window a same-build listener may spend
// without a fresh document before it counts as wedged. 0 means "no age-based
// retirement": GC_REX_LISTENER_MAX_AGE=0 disables the reader bound, so it
// disables this test too (D3).
func listenerFirstPublishGrace(maxAge time.Duration) time.Duration {
	if maxAge <= 0 {
		return 0
	}
	grace := listenerBoundAdd(maxAge, 2*time.Second)
	if grace < listenerFirstPublishGraceFloor {
		return listenerFirstPublishGraceFloor
	}
	return grace
}

// retireListenerLocked decides whether to start, and retires the previous
// build's script when it is provably ours (D2, REQ-006, REQ-012, REQ-013). It
// runs under the spawn lock so two providers never retire and start at once.
func retireListenerLocked(spec listenerSpawnSpec) bool {
	rec, ok := readListenerPid(spec.StateDir)
	if !ok {
		return true
	}
	ident := spec.identity()
	ours := listenerIdentityWith(ident, rec)
	if rec.BuildID == spec.BuildID && ours {
		// Same build, still running: only a listener that has gone past its
		// first-publish grace without publishing is a wedge (BR-5, BR-6).
		if listenerWithinFirstPublishGrace(spec) {
			_, _ = writeHeartbeatFile(spec.Heartbeat, spec.BuildID)
			return false
		}
		// Wedged: fall through to the shared retire step, the same signal
		// sequence with no new signal site (D5).
	} else if !ours {
		// Not provably the listener: never signal it, just drop the record
		// (REQ-013).
		_ = os.Remove(spec.StateDir.Pid())
		return true
	}
	// A different build's script, or this build's wedged one, is still running.
	// Its document is rejected by every read of this build, so retire it by an
	// identity-checked SIGTERM (D2), then start ours.
	_ = ident.Signal(rec.Pid, syscall.SIGTERM)
	wait := spec.RetireWait
	if wait <= 0 {
		wait = time.Second
	}
	poll := spec.RetirePoll
	if poll <= 0 {
		poll = 20 * time.Millisecond
	}
	deadline := time.Now().Add(wait)
	for ident.Alive(rec.Pid) && time.Now().Before(deadline) {
		time.Sleep(poll)
	}
	if ident.Alive(rec.Pid) {
		_ = ident.Signal(rec.Pid, syscall.SIGKILL)
	}
	_ = os.Remove(spec.StateDir.Pid())
	return true
}

// listenerWithinFirstPublishGrace reports whether this build's live listener is
// still inside its first-publish grace (BR-6). The age is the document's when
// there is one, so a listener that published recently is not retired just
// because it started long ago; otherwise it is the pid record's mtime (D7),
// which is what a cold start has. The bound is resolved exactly as the reader
// resolves it, so "no acceptable document" means the same thing on both halves.
// A disabled (0) or unparseable bound never retires on age (D3): the reader
// reads live then, so a missing document no longer implies a listener that is
// not publishing.
func listenerWithinFirstPublishGrace(spec listenerSpawnSpec) bool {
	maxAge, err := listenerstate.ResolveMaxAge(os.Getenv(listenerMaxAgeEnv))
	if err != nil {
		return true
	}
	grace := listenerFirstPublishGrace(maxAge)
	if grace == 0 {
		return true
	}
	if st, ok, err := listenerstate.ReadFile(string(spec.StateDir)); err == nil && ok {
		// Use the reader's two-sided rule with the widened bound: a document
		// dated in the future is as stale as one dated too far in the past, so
		// a same-build document beyond the bound in either direction must not
		// keep a wedged listener alive (R3, BR-6).
		if st.Verdict(time.Now(), spec.BuildID,
			listenerstate.AgePolicy{Bound: listenerBoundAdd(maxAge, grace)}).Accepted {
			return true
		}
	}
	info, err := os.Stat(spec.StateDir.Pid())
	if err != nil {
		// The record vanished between the read and the stat: leave the process
		// alone; the next read decides with a record it can see.
		return true
	}
	return time.Since(info.ModTime()) < grace
}
