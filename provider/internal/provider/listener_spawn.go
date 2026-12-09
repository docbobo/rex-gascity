package provider

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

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
	StateDir   string
	Script     string
	Heartbeat  string
	BuildID    string
	StaleAfter time.Duration
	// Bin is the rex binary (argv[0]); empty means "rex" on PATH.
	Bin string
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
	heartbeat := filepath.Join(dir, "listener", "heartbeat")
	if err := touchHeartbeatFile(heartbeat); err != nil {
		p.logListenerOnce("heartbeat", err)
	}
}

func touchHeartbeatFile(path string) error {
	now := time.Now()
	if err := os.Chtimes(path, now, now); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Chtimes(path, now, now)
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
	spec := listenerSpawnSpec{
		Session:    sid,
		StateDir:   dir,
		Script:     script,
		Heartbeat:  filepath.Join(dir, "listener", "heartbeat"),
		BuildID:    p.listenerBuildID,
		StaleAfter: listenerStaleAfter(),
		Bin:        os.Getenv(listenerBinEnv),
	}
	if err := spawn(ctx, spec); err != nil {
		p.logListenerOnce("spawn", err)
	}
}

// spawnListenerProcess is the real spawner. The whole call is synchronous and
// bounded: one non-blocking election, a retirement check, then Start/Release.
// It never waits for the child and never holds a pipe (REQ-002, REQ-003).
func spawnListenerProcess(_ context.Context, spec listenerSpawnSpec) error {
	dir := filepath.Join(spec.StateDir, "listener")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	release, held, err := flockExclusiveNow(filepath.Join(dir, "spawn.lock"))
	if err != nil {
		return err
	}
	if held {
		// Another provider is starting one: the loser neither waits nor starts
		// a second script (REQ-001). Touching the heartbeat says this read is
		// here, which is all the loser has to say.
		_ = touchHeartbeatFile(spec.Heartbeat)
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
	return writeListenerPid(spec.StateDir, pid, spec.BuildID)
}

// listenerCommand builds the child exactly once, so a test can assert the
// argv, the environment vector, the detached session and the stdio without
// forking. closeFiles releases the parent's copies after Start.
func listenerCommand(spec listenerSpawnSpec) (*exec.Cmd, func(), error) {
	dir := filepath.Join(spec.StateDir, "listener")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, nil, err
	}
	logFile, err := os.OpenFile(filepath.Join(dir, "listener.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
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
	// (docs/listener.md).
	cmd := exec.Command(bin, "do", "-s", "session:"+string(spec.Session), spec.Script)
	cmd.Stdin = devNull
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	// The child gets its own session, so it survives the op's process group
	// and a kill of the op cannot take the listener down (REQ-002).
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Env = append(os.Environ(),
		"GC_REX_LISTENER_SESSION="+string(spec.Session),
		"GC_REX_LISTENER_STATE_DIR="+spec.StateDir,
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

func listenerPidPath(stateDir string) string {
	return filepath.Join(stateDir, "listener", "listener.pid")
}

func writeListenerPid(stateDir string, pid int, buildID string) error {
	ticks, _ := procStartTicks(pid)
	body := fmt.Sprintf("pid=%d\nbuild_id=%s\nstart_ticks=%d\n", pid, buildID, ticks)
	path := listenerPidPath(stateDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, []byte(body), 0o644); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

func readListenerPid(stateDir string) (listenerPidRecord, bool) {
	data, err := os.ReadFile(listenerPidPath(stateDir))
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
	if rec.Pid <= 0 || !listenerPidAlive(rec.Pid) {
		return false
	}
	if rec.StartTicks != 0 {
		ticks, ok := procStartTicks(rec.Pid)
		if !ok || ticks != rec.StartTicks {
			return false
		}
	}
	cmdline, ok := procCmdline(rec.Pid)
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

func listenerPidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// procStartTicks reads field 22 of /proc/<pid>/stat: the start time in clock
// ticks, which together with the pid identifies one process incarnation.
func procStartTicks(pid int) (uint64, bool) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, false
	}
	// comm may contain spaces and parentheses; everything after the last ')'
	// is space-separated from field 3 (state) on.
	text := string(data)
	end := strings.LastIndex(text, ")")
	if end < 0 || end+2 >= len(text) {
		return 0, false
	}
	fields := strings.Fields(text[end+2:])
	// fields[0] is field 3, so field 22 is fields[19].
	if len(fields) < 20 {
		return 0, false
	}
	ticks, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		return 0, false
	}
	return ticks, true
}

func procCmdline(pid int) (string, bool) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return "", false
	}
	return strings.ReplaceAll(string(data), "\x00", " "), true
}

// retireListenerLocked decides whether to start, and retires the previous
// build's script when it is provably ours (D2, REQ-006, REQ-012, REQ-013). It
// runs under the spawn lock so two providers never retire and start at once.
func retireListenerLocked(spec listenerSpawnSpec) bool {
	rec, ok := readListenerPid(spec.StateDir)
	if !ok {
		return true
	}
	ours := listenerIdentity(rec)
	if rec.BuildID == spec.BuildID {
		if ours {
			// Same build, still running: the document will refresh on its own.
			_ = touchHeartbeatFile(spec.Heartbeat)
			return false
		}
		_ = os.Remove(listenerPidPath(spec.StateDir))
		return true
	}
	if !ours {
		// Not provably the listener: never signal it, just drop the record
		// (REQ-013).
		_ = os.Remove(listenerPidPath(spec.StateDir))
		return true
	}
	// A different build's script is still running. Its document will be
	// rejected by every read of this build forever, so retire it by an
	// identity-checked SIGTERM (D2), then start ours.
	_ = syscall.Kill(rec.Pid, syscall.SIGTERM)
	deadline := time.Now().Add(time.Second)
	for listenerPidAlive(rec.Pid) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if listenerPidAlive(rec.Pid) {
		_ = syscall.Kill(rec.Pid, syscall.SIGKILL)
	}
	_ = os.Remove(listenerPidPath(spec.StateDir))
	return true
}
