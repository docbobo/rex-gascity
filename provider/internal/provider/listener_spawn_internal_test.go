package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/docbobo/rex-gascity/internal/listenerstate"
	"github.com/docbobo/rex-gascity/internal/rex"
)

func TestListenerSpawnSwitch(t *testing.T) {
	resetListenerLog()
	tests := []struct {
		raw  string
		want bool
	}{
		{"", true},
		{"1", true},
		{"on", true},
		{"junk", true},
		{"0", false},
		{"false", false},
		{"off", false},
		{" OFF ", false},
		{"False", false},
	}
	for _, tt := range tests {
		t.Run(strconv.Quote(tt.raw), func(t *testing.T) {
			t.Setenv(listenerSpawnEnv, tt.raw)
			p := New("acme", nil)
			if got := p.listenerSpawnEnabled(); got != tt.want {
				t.Errorf("listenerSpawnEnabled(%q) = %v, want %v", tt.raw, got, tt.want)
			}
		})
	}
}

func TestListenerScriptPathPrecedence(t *testing.T) {
	dir := t.TempDir()
	explicit := filepath.Join(dir, "explicit.lua")
	if err := os.WriteFile(explicit, []byte("-- test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	packA, packB := filepath.Join(dir, "pack-a"), filepath.Join(dir, "pack-b")
	for _, pack := range []string{packA, packB} {
		if err := os.MkdirAll(filepath.Join(pack, "listener"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pack, "listener", "listener.lua"), []byte("-- test\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		name     string
		explicit string
		packDir  string
		rexPack  string
		want     string
		ok       bool
	}{
		{"explicit wins", explicit, packA, packB, explicit, true},
		{"GC_PACK_DIR when no explicit", filepath.Join(dir, "missing.lua"), packA, packB, filepath.Join(packA, "listener", "listener.lua"), true},
		{"GC_REX_PACK_DIR last", "", "", packB, filepath.Join(packB, "listener", "listener.lua"), true},
		{"nothing resolves", "", "", "", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := New("acme", nil)
			t.Setenv(listenerScriptEnv, tt.explicit)
			t.Setenv(listenerPackDirEnv, tt.packDir)
			t.Setenv(listenerRexPackDirEnv, tt.rexPack)
			got, ok := p.listenerScriptPath()
			if ok != tt.ok || got != tt.want {
				t.Errorf("listenerScriptPath() = %q, %v; want %q, %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestListenerStaleAfterClamp(t *testing.T) {
	tests := []struct {
		raw  string
		want time.Duration
	}{
		{"", defaultListenerStaleAfter},
		{"junk", defaultListenerStaleAfter},
		{"0", defaultListenerStaleAfter},
		{"-5", defaultListenerStaleAfter},
		{"5", minListenerStaleAfter},
		{"600", 600 * time.Second},
		{"999999", maxListenerStaleAfter},
	}
	for _, tt := range tests {
		t.Run(strconv.Quote(tt.raw), func(t *testing.T) {
			t.Setenv("GC_REX_LISTENER_STALE_AFTER", tt.raw)
			if got := listenerStaleAfter(); got != tt.want {
				t.Errorf("listenerStaleAfter(%q) = %v, want %v", tt.raw, got, tt.want)
			}
		})
	}
}

// TestListenerSpawnElection is REQ-001: two simultaneous reads start one
// script; the loser returns fast and touches the heartbeat.
func TestListenerSpawnElection(t *testing.T) {
	dir := t.TempDir()
	resetListenerLog()
	stub, counter := listenerStubScript(t, dir, "sleep 2\n")
	spec := listenerSpawnSpec{
		Session:    "session:rex-s-0001",
		StateDir:   listenerstate.Of(dir),
		Script:     filepath.Join(dir, "listener", "listener.lua"),
		Heartbeat:  filepath.Join(dir, "listener", "heartbeat"),
		BuildID:    testListenerBuildID,
		StaleAfter: 600 * time.Second,
		Bin:        stub,
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errs[i] = spawnListenerProcess(context.Background(), spec)
		}(i)
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("spawn %d: %v", i, err)
		}
	}
	waitFor(t, 3*time.Second, func() bool { return strings.Count(readFileOrEmpty(counter), "\n") >= 1 })
	// Give the loser time to reach its own decision before counting again.
	time.Sleep(200 * time.Millisecond)
	if starts := strings.Count(readFileOrEmpty(counter), "\n"); starts != 1 {
		t.Fatalf("started %d listeners, want exactly 1", starts)
	}
	if _, err := os.Stat(spec.Heartbeat); err != nil {
		t.Errorf("heartbeat: %v", err)
	}
}

// TestListenerSpawnEnv is REQ-003/TS-4: the five documented variables, the
// detached session, the argv and the stdio.
func TestListenerSpawnEnv(t *testing.T) {
	dir := t.TempDir()
	// The session is a binding.SessionID, so it already carries the
	// session: scheme (see binding_test.go); the fixture mirrors production.
	spec := listenerSpawnSpec{
		Session:    "session:rex-s-0001",
		StateDir:   listenerstate.Of(dir),
		Script:     filepath.Join(dir, "listener", "listener.lua"),
		Heartbeat:  filepath.Join(dir, "listener", "heartbeat"),
		BuildID:    testListenerBuildID,
		StaleAfter: 600 * time.Second,
		Bin:        "/usr/bin/rex",
	}
	cmd, closeFiles, err := listenerCommand(spec)
	if err != nil {
		t.Fatalf("listenerCommand: %v", err)
	}
	defer closeFiles()

	wantArgs := []string{"/usr/bin/rex", "do", "-s", "session:rex-s-0001", spec.Script}
	if strings.Join(cmd.Args, "\x00") != strings.Join(wantArgs, "\x00") {
		t.Errorf("argv = %q, want %q", cmd.Args, wantArgs)
	}
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setsid {
		t.Errorf("child must start in its own session (Setsid)")
	}
	if cmd.Stdin == nil || cmd.Stdout == nil || cmd.Stderr == nil {
		t.Fatalf("stdio must be set")
	}
	if cmd.Stderr != cmd.Stdout {
		t.Errorf("stdout and stderr must share the log file (REQ-003)")
	}

	var listenerEnv []string
	for _, entry := range cmd.Env {
		if strings.HasPrefix(entry, "GC_REX_LISTENER_") {
			listenerEnv = append(listenerEnv, entry)
		}
	}
	wantEnv := []string{
		"GC_REX_LISTENER_SESSION=session:rex-s-0001",
		"GC_REX_LISTENER_STATE_DIR=" + dir,
		"GC_REX_LISTENER_HEARTBEAT=" + spec.Heartbeat,
		"GC_REX_LISTENER_BUILD_ID=" + testListenerBuildID,
		"GC_REX_LISTENER_STALE_AFTER=600",
	}
	if strings.Join(listenerEnv, "\x00") != strings.Join(wantEnv, "\x00") {
		t.Errorf("listener env = %q, want exactly %q", listenerEnv, wantEnv)
	}
}

// TestListenerCommandTargetCarriesOneSessionScheme regression-tests gh-388:
// spec.Session already carries the session: scheme, so the argv target must
// be passed through unchanged. The bug prefixed it again and produced
// "-s session:session:<uuid>", which `rex do` rejects as an invalid session
// ID, so the listener exited before it subscribed.
func TestListenerCommandTargetCarriesOneSessionScheme(t *testing.T) {
	const id = "session:01a22ec2-158a-741d-a201-4ce91c6c4ef0"
	spec := listenerSpawnSpec{
		Session:    rex.SessionID(id),
		StateDir:   listenerstate.Of(t.TempDir()),
		Script:     "/tmp/listener.lua",
		Heartbeat:  "/tmp/listener-heartbeat",
		BuildID:    testListenerBuildID,
		StaleAfter: 600 * time.Second,
		Bin:        "/usr/bin/rex",
	}
	cmd, closeFiles, err := listenerCommand(spec)
	if err != nil {
		t.Fatalf("listenerCommand: %v", err)
	}
	defer closeFiles()

	wantArgs := []string{"/usr/bin/rex", "do", "-s", id, spec.Script}
	if strings.Join(cmd.Args, "\x00") != strings.Join(wantArgs, "\x00") {
		t.Errorf("argv = %q, want %q", cmd.Args, wantArgs)
	}
	for _, arg := range cmd.Args {
		if strings.Contains(arg, "session:session:") {
			t.Errorf("argv carries the session: scheme twice: %q", cmd.Args)
		}
	}
}

// TestListenerSpawnDetach is REQ-002: the child is detached from the op's
// process group and terminal, and its output appends to listener.log rather
// than truncating it.
func TestListenerSpawnDetach(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "listener", "listener.log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, []byte("earlier run\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := listenerSpawnSpec{
		Session:   "session:rex-s-0001",
		StateDir:  listenerstate.Of(dir),
		Heartbeat: filepath.Join(dir, "listener", "heartbeat"),
		Bin:       "/usr/bin/rex",
	}
	cmd, closeFiles, err := listenerCommand(spec)
	if err != nil {
		t.Fatalf("listenerCommand: %v", err)
	}
	defer closeFiles()

	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setsid {
		t.Error("the child must lead its own session, so the op's group kill cannot reach it")
	}
	stdin, ok := cmd.Stdin.(*os.File)
	if !ok || stdin.Name() != os.DevNull {
		t.Errorf("stdin = %v, want %s; a detached child must not keep the op's terminal", cmd.Stdin, os.DevNull)
	}
	if cmd.Stdout != cmd.Stderr {
		t.Error("stdout and stderr must be the same append-only file")
	}
	if _, err := cmd.Stdout.Write([]byte("this run\n")); err != nil {
		t.Fatalf("write to the log: %v", err)
	}
	got, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if want := "earlier run\nthis run\n"; string(got) != want {
		t.Errorf("listener.log = %q, want %q (append, not truncate)", got, want)
	}
}

// TestListenerFreshDocumentNoSpawn is REQ-009: a fresh document from this
// build adds no spawn at all.
func TestListenerFreshDocumentNoSpawn(t *testing.T) {
	resetListenerLog()
	dir := t.TempDir()
	writeListenerJSON(t, dir, listenerFixtureAtNow(t))
	var calls []listenerSpawnSpec
	var mu sync.Mutex
	p := New("acme", nil,
		WithNamespace(NewNamespaceForDirs(dir)),
		WithListenerBuildID(testListenerBuildID),
		WithWarnings(new(bytes.Buffer)),
		WithListenerSpawner(func(_ context.Context, spec listenerSpawnSpec) error {
			mu.Lock()
			calls = append(calls, spec)
			mu.Unlock()
			return nil
		}),
	)
	p.maybeSpawnListener(context.Background(), "session:rex-s-0001")
	if len(calls) != 0 {
		t.Fatalf("spawner called %d times with a fresh document", len(calls))
	}
}

// TestListenerDevelNeverSpawns is REQ-006: no build identity means read live
// and start nothing.
func TestListenerDevelNeverSpawns(t *testing.T) {
	resetListenerLog()
	dir := t.TempDir()
	t.Setenv(listenerScriptEnv, writeListenerScript(t, dir))
	called := false
	p := New("acme", nil,
		WithNamespace(NewNamespaceForDirs(dir)),
		WithWarnings(new(bytes.Buffer)),
		WithListenerSpawner(func(context.Context, listenerSpawnSpec) error {
			called = true
			return nil
		}),
	)
	p.maybeSpawnListener(context.Background(), "session:rex-s-0001")
	if called {
		t.Fatal("a devel build must never spawn a listener")
	}
	if _, err := os.Stat(filepath.Join(dir, "listener", "heartbeat")); err == nil {
		t.Error("a devel build must not touch the heartbeat")
	}
}

// TestListenerSpawnSpecCarriesTheResolvedSession is REQ-001/D7: the spawner
// gets exactly one spec for the session the read resolved, with the clamped
// idle window.
func TestListenerSpawnSpecCarriesTheResolvedSession(t *testing.T) {
	resetListenerLog()
	dir := t.TempDir()
	script := writeListenerScript(t, dir)
	t.Setenv(listenerScriptEnv, script)
	t.Setenv("GC_REX_LISTENER_STALE_AFTER", "5")
	var got []listenerSpawnSpec
	p := New("acme", nil,
		WithNamespace(NewNamespaceForDirs(dir)),
		WithListenerBuildID(testListenerBuildID),
		WithWarnings(new(bytes.Buffer)),
		WithListenerSpawner(func(_ context.Context, spec listenerSpawnSpec) error {
			got = append(got, spec)
			return nil
		}),
	)
	p.maybeSpawnListener(context.Background(), "session:rex-s-0007")
	if len(got) != 1 {
		t.Fatalf("spawner called %d times, want 1", len(got))
	}
	spec := got[0]
	if spec.Session != "session:rex-s-0007" || string(spec.StateDir) != dir || spec.Script != script ||
		spec.Heartbeat != filepath.Join(dir, "listener", "heartbeat") ||
		spec.BuildID != testListenerBuildID || spec.StaleAfter != minListenerStaleAfter {
		t.Errorf("spec = %+v", spec)
	}
}

// TestListenerSpawnSpecCarriesIdentityPort is REQ-004/AC-1: the provider's
// injected process-identity port reaches the spawn spec, so retirement and the
// pid write use it instead of the /proc adapter.
func TestListenerSpawnSpecCarriesIdentityPort(t *testing.T) {
	resetListenerLog()
	dir := t.TempDir()
	t.Setenv(listenerScriptEnv, writeListenerScript(t, dir))
	fake := newFakeProcIdent().add(42, fakeProc{alive: true})
	var got []listenerSpawnSpec
	p := New("acme", nil,
		WithNamespace(NewNamespaceForDirs(dir)),
		WithListenerBuildID(testListenerBuildID),
		WithWarnings(new(bytes.Buffer)),
		WithProcessIdentity(fake),
		WithListenerSpawner(func(_ context.Context, spec listenerSpawnSpec) error {
			got = append(got, spec)
			return nil
		}),
	)
	p.maybeSpawnListener(context.Background(), "session:rex-s-0001")
	if len(got) != 1 {
		t.Fatalf("spawner called %d times, want 1", len(got))
	}
	if got[0].Ident != procIdent(fake) {
		t.Errorf("spec.Ident = %v, want the injected fake", got[0].Ident)
	}
	if got[0].identity() != procIdent(fake) {
		t.Errorf("spec.identity() = %v, want the injected fake", got[0].identity())
	}
}

// TestListenerSpawnFailsOpen is REQ-009/AC-5: a spawn failure changes no
// answer.
func TestListenerSpawnFailsOpen(t *testing.T) {
	resetListenerLog()
	dir := t.TempDir()
	t.Setenv(listenerScriptEnv, writeListenerScript(t, dir))
	var log bytes.Buffer
	client := newObservationClient()
	p := New("acme", client,
		WithNamespace(NewNamespaceForDirs(dir)),
		WithListenerBuildID(testListenerBuildID),
		WithWarnings(&log),
		WithListenerSpawner(func(context.Context, listenerSpawnSpec) error {
			return errors.New("boom")
		}),
	)
	p.maybeSpawnListener(context.Background(), "session:rex-s-0001")
	if !strings.Contains(log.String(), "listener: spawn: boom") {
		t.Errorf("log = %q, want one spawn warning", log.String())
	}
	// AC-5: the read that triggered the failed spawn still answers live, with
	// no op error.
	const sid = rex.SessionID("session:rex-s-0001")
	if _, err := p.readObservationViews().SessionView(context.Background(), sid); err != nil {
		t.Fatalf("read after a failed spawn: %v", err)
	}
	wantOpReads(t, "failed spawn", client.counts(sid), opReadCounts{views: 1})
}

// TestListenerHeartbeatTouched is REQ-004: every read-only observation touches
// the heartbeat, and the switch off touches nothing.
func TestListenerHeartbeatTouched(t *testing.T) {
	resetListenerLog()
	dir := t.TempDir()
	_, p, _ := listenerTestProvider(t, dir)
	p.readObservationViews()
	heartbeat := filepath.Join(dir, "listener", "heartbeat")
	info, err := os.Stat(heartbeat)
	if err != nil {
		t.Fatalf("heartbeat not created: %v", err)
	}
	if age := time.Since(info.ModTime()); age > 5*time.Second {
		t.Errorf("heartbeat age = %v, want a fresh touch", age)
	}

	t.Setenv(listenerSpawnEnv, "0")
	off := t.TempDir()
	_, pOff, _ := listenerTestProvider(t, off)
	pOff.readObservationViews()
	if _, err := os.Stat(filepath.Join(off, "listener", "heartbeat")); err == nil {
		t.Error("switch off must not touch the heartbeat")
	}
}

// TestListenerPidIdentity is REQ-013: a pid that is not provably the listener
// is never signalled, only dropped. The fake makes the decision independent of
// the host, so there is no os.Getpid and no t.Skip.
func TestListenerPidIdentity(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "listener"), 0o755); err != nil {
		t.Fatal(err)
	}
	fake := newFakeProcIdent().add(42, fakeProc{
		alive:   true,
		ticks:   100,
		cmdline: "bash -c sleep 30",
	})
	if err := writeListenerPidWith(fake, listenerstate.Of(dir), 42, "old-build"); err != nil {
		t.Fatal(err)
	}
	spec := listenerSpawnSpec{
		StateDir:  listenerstate.Of(dir),
		Script:    filepath.Join(dir, "listener", "listener.lua"),
		Heartbeat: filepath.Join(dir, "listener", "heartbeat"),
		BuildID:   "new-build",
		Ident:     fake,
	}
	// The pid is alive with matching start ticks, but its command line is not
	// a listener: the pid must be treated as informational.
	if !retireListenerLocked(spec) {
		t.Fatal("retireListenerLocked must allow a spawn")
	}
	if _, err := os.Stat(listenerstate.Of(dir).Pid()); !os.IsNotExist(err) {
		t.Errorf("pid file still present: %v", err)
	}
	if len(fake.signals) != 0 {
		t.Errorf("recorded signals = %v, want none", fake.signals)
	}
}

// TestListenerRetiresOtherBuildThroughPort is D2/REQ-006/AC-4: a listener of
// another build is identity-checked and retired through the port, with no
// child process and no shell script.
func TestListenerRetiresOtherBuildThroughPort(t *testing.T) {
	const oldBuild = "old-build"
	const newBuild = "new-build"

	newFake := func(dieOnTerm bool) *fakeProcIdent {
		return newFakeProcIdent().
			add(42, fakeProc{
				alive:     true,
				ticks:     100,
				cmdline:   "/usr/bin/rex do -s session:x /pack/listener/listener.lua",
				dieOnTerm: dieOnTerm,
			}).
			add(43, fakeProc{
				alive:   true,
				ticks:   200,
				cmdline: "/usr/bin/rex do -s session:y /pack/listener/listener.lua",
			})
	}
	specFor := func(dir string, fake *fakeProcIdent) listenerSpawnSpec {
		return listenerSpawnSpec{
			Session:    "session:rex-s-0001",
			StateDir:   listenerstate.Of(dir),
			Script:     filepath.Join(dir, "listener", "listener.lua"),
			Heartbeat:  filepath.Join(dir, "listener", "heartbeat"),
			BuildID:    newBuild,
			StaleAfter: time.Minute,
			Ident:      fake,
		}
	}
	signalList := func(fake *fakeProcIdent) []syscall.Signal {
		out := make([]syscall.Signal, len(fake.signals))
		for i, signal := range fake.signals {
			out[i] = signal.Sig
		}
		return out
	}

	t.Run("exits on SIGTERM", func(t *testing.T) {
		dir := t.TempDir()
		fake := newFake(true)
		if err := writeListenerPidWith(fake, listenerstate.Of(dir), 42, oldBuild); err != nil {
			t.Fatal(err)
		}
		if !retireListenerLocked(specFor(dir, fake)) {
			t.Fatal("retireListenerLocked must allow a spawn")
		}
		if got, want := signalList(fake), []syscall.Signal{syscall.SIGTERM}; !slices.Equal(got, want) {
			t.Errorf("signals = %v, want exactly %v", got, want)
		}
		if _, err := os.Stat(listenerstate.Of(dir).Pid()); !os.IsNotExist(err) {
			t.Errorf("old pid record still present: %v", err)
		}
		if err := writeListenerPidWith(fake, listenerstate.Of(dir), 43, newBuild); err != nil {
			t.Fatal(err)
		}
		rec, ok := readListenerPid(listenerstate.Of(dir))
		if !ok {
			t.Fatal("new pid record missing")
		}
		if rec.Pid != 43 || rec.BuildID != newBuild || rec.StartTicks != 200 {
			t.Errorf("new record = %+v, want pid 43, build %q, ticks 200", rec, newBuild)
		}
	})

	t.Run("ignores SIGTERM", func(t *testing.T) {
		dir := t.TempDir()
		fake := newFake(false)
		if err := writeListenerPidWith(fake, listenerstate.Of(dir), 42, oldBuild); err != nil {
			t.Fatal(err)
		}
		spec := specFor(dir, fake)
		spec.RetireWait = 5 * time.Millisecond
		spec.RetirePoll = time.Millisecond
		if !retireListenerLocked(spec) {
			t.Fatal("retireListenerLocked must allow a spawn")
		}
		if got, want := signalList(fake), []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL}; !slices.Equal(got, want) {
			t.Errorf("signals = %v, want exactly %v", got, want)
		}
		if fake.Alive(42) {
			t.Error("pid 42 is still alive after SIGKILL")
		}
		if _, err := os.Stat(listenerstate.Of(dir).Pid()); !os.IsNotExist(err) {
			t.Errorf("old pid record still present: %v", err)
		}
	})
}

func TestListenerPidFileFields(t *testing.T) {
	dir := t.TempDir()
	if err := writeListenerPid(listenerstate.Of(dir), os.Getpid(), testListenerBuildID); err != nil {
		t.Fatal(err)
	}
	rec, ok := readListenerPid(listenerstate.Of(dir))
	if !ok {
		t.Fatal("readListenerPid found no record")
	}
	if rec.Pid != os.Getpid() || rec.BuildID != testListenerBuildID || rec.StartTicks == 0 {
		t.Errorf("record = %+v", rec)
	}
}

// writeListenerScript writes a readable listener.lua stand-in and returns it.
func writeListenerScript(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "listener", "listener.lua")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("-- stand-in\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// listenerStubScript writes an executable stand-in for a listener and returns
// its path plus the file each run appends to.
func listenerStubScript(t *testing.T, dir, body string) (string, string) {
	t.Helper()
	counter := filepath.Join(dir, "starts.txt")
	path := filepath.Join(dir, "stub.sh")
	script := "#!/bin/sh\necho \"$@\" >> " + counter + "\n" + body
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path, counter
}

func readFileOrEmpty(path string) string {
	data, _ := os.ReadFile(path)
	return string(data)
}

func waitFor(t *testing.T, bound time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(bound)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met within " + bound.String())
}

// startListenerStandIn starts a live process whose command line names
// listener.lua, so listenerIdentity accepts it as this city's listener.
func startListenerStandIn(t *testing.T, dir, name, body string) int {
	t.Helper()
	script := filepath.Join(dir, "listener", "listener.lua")
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte("-- stand-in\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	child := exec.Command(path, script)
	if err := child.Start(); err != nil {
		t.Fatalf("start listener stand-in: %v", err)
	}
	// Reap the child as soon as it exits: a zombie still answers kill(pid, 0),
	// so an unreaped kill would read as "alive" forever.
	done := make(chan struct{})
	go func() {
		_ = child.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		_ = child.Process.Kill()
		<-done
	})
	pid := child.Process.Pid
	waitFor(t, time.Second, func() bool { return listenerIdentity(listenerPidRecord{Pid: pid}) })
	return pid
}

// listenerSpawnSpecFor is the one spec shape the wedge tests drive.
func listenerSpawnSpecFor(dir, stub, buildID string) listenerSpawnSpec {
	return listenerSpawnSpec{
		Session:    "session:rex-s-0001",
		StateDir:   listenerstate.Of(dir),
		Script:     filepath.Join(dir, "listener", "listener.lua"),
		Heartbeat:  filepath.Join(dir, "listener", "heartbeat"),
		BuildID:    buildID,
		StaleAfter: 600 * time.Second,
		Bin:        stub,
	}
}

// TestListenerHeartbeatNamesTheBuild is AC-6/BR-1/D4: the heartbeat body is
// this build's id, one line, refreshed in place with no temporary left behind.
func TestListenerHeartbeatNamesTheBuild(t *testing.T) {
	resetListenerLog()
	dir := t.TempDir()
	_, p, _ := listenerTestProvider(t, dir)
	p.readObservationViews()

	heartbeat := filepath.Join(dir, "listener", "heartbeat")
	body, err := os.ReadFile(heartbeat)
	if err != nil {
		t.Fatalf("read heartbeat: %v", err)
	}
	if want := testListenerBuildID + "\n"; string(body) != want {
		t.Fatalf("heartbeat body = %q, want exactly %q", body, want)
	}

	past := time.Now().Add(-time.Minute)
	if err := os.Chtimes(heartbeat, past, past); err != nil {
		t.Fatal(err)
	}
	p.readObservationViews()
	info, err := os.Stat(heartbeat)
	if err != nil {
		t.Fatal(err)
	}
	if age := time.Since(info.ModTime()); age > 5*time.Second {
		t.Errorf("heartbeat age = %v after a read, want a refreshed mtime", age)
	}
	body, err = os.ReadFile(heartbeat)
	if err != nil {
		t.Fatal(err)
	}
	if want := testListenerBuildID + "\n"; string(body) != want {
		t.Errorf("heartbeat body after refresh = %q, want %q", body, want)
	}
	if strings.Count(string(body), "\n") != 1 {
		t.Errorf("heartbeat body = %q, want one line", body)
	}

	entries, err := os.ReadDir(filepath.Join(dir, "listener"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "heartbeat.") && strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("temporary %s survived the write", e.Name())
		}
	}
}

// TestListenerHeartbeatOverwriteWarns is D1: a body naming another build is
// overwritten (last writer wins) and the overwrite is logged once.
func TestListenerHeartbeatOverwriteWarns(t *testing.T) {
	resetListenerLog()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "listener"), 0o755); err != nil {
		t.Fatal(err)
	}
	heartbeat := filepath.Join(dir, "listener", "heartbeat")
	if err := os.WriteFile(heartbeat, []byte("other-build\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, p, log := listenerTestProvider(t, dir)
	p.readObservationViews()

	body, err := os.ReadFile(heartbeat)
	if err != nil {
		t.Fatalf("read heartbeat: %v", err)
	}
	if want := testListenerBuildID + "\n"; string(body) != want {
		t.Errorf("heartbeat body = %q, want the reader's own build %q", body, want)
	}
	if !strings.Contains(log.String(), "listener: heartbeat:") {
		t.Errorf("log = %q, want one heartbeat overwrite warning", log.String())
	}
}

// TestListenerWedgeRetiredAfterGrace is AC-1/AC-3/BR-5: a same-build listener
// that is alive but published nothing past the first-publish grace is retired
// through the shared identity-checked sequence.
func TestListenerWedgeRetiredAfterGrace(t *testing.T) {
	dir := t.TempDir()
	pid := startListenerStandIn(t, dir, "wedged-listener.sh", "sleep 30\n")
	if err := writeListenerPid(listenerstate.Of(dir), pid, testListenerBuildID); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Minute)
	if err := os.Chtimes(listenerstate.Of(dir).Pid(), past, past); err != nil {
		t.Fatal(err)
	}
	stub, counter := listenerStubScript(t, dir, "exit 0\n")

	if err := spawnListenerProcess(context.Background(), listenerSpawnSpecFor(dir, stub, testListenerBuildID)); err != nil {
		t.Fatalf("spawn: %v", err)
	}
	waitFor(t, 3*time.Second, func() bool { return !defaultProcIdent.Alive(pid) })
	waitFor(t, 3*time.Second, func() bool { return strings.Count(readFileOrEmpty(counter), "\n") >= 1 })

	rec, ok := readListenerPid(listenerstate.Of(dir))
	if !ok {
		t.Fatal("no pid record after the wedge was retired")
	}
	if rec.BuildID != testListenerBuildID || rec.Pid == pid {
		t.Errorf("record = %+v, want a fresh pid of this build", rec)
	}
}

// TestListenerFreshDocumentOutlivesPidAge: the wedge age is the document's, so a
// listener that started long ago and published a moment ago is not replaced.
func TestListenerFreshDocumentOutlivesPidAge(t *testing.T) {
	dir := t.TempDir()
	pid := startListenerStandIn(t, dir, "publishing-listener.sh", "sleep 30\n")
	if err := writeListenerPid(listenerstate.Of(dir), pid, testListenerBuildID); err != nil {
		t.Fatal(err)
	}
	doc := listenerFixtureAtNow(t)
	doc["build_id"] = testListenerBuildID
	writeListenerJSON(t, dir, doc)
	past := time.Now().Add(-time.Minute)
	if err := os.Chtimes(listenerstate.Of(dir).Pid(), past, past); err != nil {
		t.Fatal(err)
	}
	stub, counter := listenerStubScript(t, dir, "exit 0\n")

	if retireListenerLocked(listenerSpawnSpecFor(dir, stub, testListenerBuildID)) {
		t.Fatal("retireListenerLocked replaced a listener that published moments ago")
	}
	if !defaultProcIdent.Alive(pid) {
		t.Fatal("a listener with a fresh document was killed because it started long ago")
	}
	if starts := readFileOrEmpty(counter); starts != "" {
		t.Errorf("stub started over a fresh document: %q", starts)
	}
}

// TestListenerFreshPidInsideGraceNotRetired is AC-4/BR-6: a listener this build
// started is not replaced before its first-publish grace, and is replaced once
// the record is older than it.
func TestListenerFreshPidInsideGraceNotRetired(t *testing.T) {
	dir := t.TempDir()
	pid := startListenerStandIn(t, dir, "cold-listener.sh", "sleep 30\n")
	if err := writeListenerPid(listenerstate.Of(dir), pid, testListenerBuildID); err != nil {
		t.Fatal(err)
	}
	stub, counter := listenerStubScript(t, dir, "exit 0\n")
	spec := listenerSpawnSpecFor(dir, stub, testListenerBuildID)

	if retireListenerLocked(spec) {
		t.Fatal("retireListenerLocked replaced a listener inside the first-publish grace")
	}
	if !defaultProcIdent.Alive(pid) {
		t.Fatal("the fresh listener was killed inside the grace")
	}
	if starts := readFileOrEmpty(counter); starts != "" {
		t.Errorf("stub started inside the grace: %q", starts)
	}
	if body := readFileOrEmpty(spec.Heartbeat); body != testListenerBuildID+"\n" {
		t.Errorf("heartbeat = %q inside the grace, want this build's id", body)
	}

	past := time.Now().Add(-time.Minute)
	if err := os.Chtimes(listenerstate.Of(dir).Pid(), past, past); err != nil {
		t.Fatal(err)
	}
	if !retireListenerLocked(spec) {
		t.Fatal("retireListenerLocked left a wedge past the first-publish grace")
	}
	waitFor(t, 3*time.Second, func() bool { return !defaultProcIdent.Alive(pid) })
}

// TestListenerKilledPidStarts is AC-2/TS-5: a killed listener leaves a record
// with no identity, so the record is dropped and a replacement starts; the
// frozen document is still rejected, so reads answered live in between.
func TestListenerKilledPidStarts(t *testing.T) {
	resetListenerLog()
	dir := t.TempDir()
	pid := startListenerStandIn(t, dir, "killed-listener.sh", "sleep 30\n")
	if err := writeListenerPid(listenerstate.Of(dir), pid, testListenerBuildID); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, func() bool { return !defaultProcIdent.Alive(pid) })
	past := time.Now().Add(-time.Minute)
	if err := os.Chtimes(listenerstate.Of(dir).Pid(), past, past); err != nil {
		t.Fatal(err)
	}

	// The last document this listener published is frozen at another build, so
	// the reader rejects it and a read in between answers live.
	doc := listenerFixtureAtNow(t)
	doc["build_id"] = "2026.12.02+deadbee"
	writeListenerJSON(t, dir, doc)
	_, p, _ := listenerTestProvider(t, dir)
	if _, ok := p.listenerState(); ok {
		t.Fatal("a frozen document of another build was accepted")
	}

	stub, counter := listenerStubScript(t, dir, "exit 0\n")
	if err := spawnListenerProcess(context.Background(), listenerSpawnSpecFor(dir, stub, testListenerBuildID)); err != nil {
		t.Fatalf("spawn: %v", err)
	}
	waitFor(t, 3*time.Second, func() bool { return strings.Count(readFileOrEmpty(counter), "\n") >= 1 })
	rec, ok := readListenerPid(listenerstate.Of(dir))
	if !ok {
		t.Fatal("no pid record after the replacement started")
	}
	if rec.Pid == pid || rec.BuildID != testListenerBuildID {
		t.Errorf("record = %+v, want the replacement pid of this build", rec)
	}
}

// TestListenerHeartbeatDisabledByDevelAndSwitch is BR-10/BR-1: no build id and
// GC_REX_LISTENER_SPAWN=0 each leave the heartbeat absent.
func TestListenerHeartbeatDisabledByDevelAndSwitch(t *testing.T) {
	resetListenerLog()
	devel := t.TempDir()
	pDevel := New("acme", nil,
		WithNamespace(NewNamespaceForDirs(devel)),
		WithWarnings(new(bytes.Buffer)),
	)
	pDevel.readObservationViews()
	if _, err := os.Stat(filepath.Join(devel, "listener", "heartbeat")); err == nil {
		t.Error("a devel build must not write the heartbeat")
	}

	off := t.TempDir()
	_, pOff, _ := listenerTestProvider(t, off)
	t.Setenv(listenerSpawnEnv, "0")
	pOff.readObservationViews()
	if _, err := os.Stat(filepath.Join(off, "listener", "heartbeat")); err == nil {
		t.Error("switch off must not write the heartbeat")
	}
}

// TestListenerGraceDisabledBoundNeverRetires is D3: GC_REX_LISTENER_MAX_AGE=0
// disables the reader bound, so it disables age-based retirement too.
func TestListenerGraceDisabledBoundNeverRetires(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(listenerMaxAgeEnv, "0")
	pid := startListenerStandIn(t, dir, "unbounded-listener.sh", "sleep 30\n")
	if err := writeListenerPid(listenerstate.Of(dir), pid, testListenerBuildID); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(listenerstate.Of(dir).Pid(), past, past); err != nil {
		t.Fatal(err)
	}
	stub, _ := listenerStubScript(t, dir, "exit 0\n")
	if retireListenerLocked(listenerSpawnSpecFor(dir, stub, testListenerBuildID)) {
		t.Fatal("a disabled reader bound must never retire on age (D3)")
	}
	if !defaultProcIdent.Alive(pid) {
		t.Fatal("the listener was killed with the reader bound disabled")
	}
}

// TestListenerWithinFirstPublishGraceSaturates is the spawner half of the
// overflow finding: an enormous accepted GC_REX_LISTENER_MAX_AGE must keep a
// listener that published a second ago, even when its pid record is old.
// Without saturating arithmetic maxAge+grace wraps negative, the document check
// fails, and the pid record alone decides.
func TestListenerWithinFirstPublishGraceSaturates(t *testing.T) {
	t.Setenv(listenerMaxAgeEnv, "2562047h47m16.854775807s")
	dir := t.TempDir()
	stub, _ := listenerStubScript(t, dir, "exit 0\n")
	pid := startListenerStandIn(t, dir, "saturating-listener.sh", "sleep 30\n")
	if err := writeListenerPid(listenerstate.Of(dir), pid, testListenerBuildID); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(listenerstate.Of(dir).Pid(), past, past); err != nil {
		t.Fatal(err)
	}
	document := listenerstate.State{
		Schema:      listenerstate.SchemaV2,
		BuildID:     testListenerBuildID,
		PublishedAt: time.Now().Add(-time.Second).UTC(),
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
	if !listenerWithinFirstPublishGrace(listenerSpawnSpecFor(dir, stub, testListenerBuildID)) {
		t.Fatal("a document published a second ago must stay inside a saturated bound")
	}
}

// TestListenerFutureDocumentIsStale is the two-sided freshness case: a
// same-build document dated an hour ahead is beyond the bound in the future,
// exactly as the reader's Fresh treats it, so it must not keep an old pid
// record's listener inside the grace. Without the reader's lower bound the
// negative age always passed and a clock that stepped backward (or a publisher
// that ran ahead) wedged the listener until the clock caught up.
func TestListenerFutureDocumentIsStale(t *testing.T) {
	dir := t.TempDir()
	stub, _ := listenerStubScript(t, dir, "exit 0\n")
	pid := startListenerStandIn(t, dir, "future-document-listener.sh", "sleep 30\n")
	if err := writeListenerPid(listenerstate.Of(dir), pid, testListenerBuildID); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(listenerstate.Of(dir).Pid(), past, past); err != nil {
		t.Fatal(err)
	}
	document := listenerstate.State{
		Schema:      listenerstate.SchemaV2,
		BuildID:     testListenerBuildID,
		PublishedAt: time.Now().Add(time.Hour).UTC(),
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
	if listenerWithinFirstPublishGrace(listenerSpawnSpecFor(dir, stub, testListenerBuildID)) {
		t.Fatal("a same-build document dated an hour ahead must be stale, not grace")
	}
}

// TestListenerFirstPublishGrace is the D2 arithmetic: a 5 s floor, the reader
// bound plus a 2 s margin above it, and 0 when the bound is disabled.
func TestListenerFirstPublishGrace(t *testing.T) {
	tests := []struct {
		maxAge time.Duration
		want   time.Duration
	}{
		{listenerstate.DefaultMaxAge, 5 * time.Second},
		{time.Second, 5 * time.Second},
		{2 * time.Second, 5 * time.Second},
		{10 * time.Second, 12 * time.Second},
		{time.Minute, 62 * time.Second},
		// The largest duration time.ParseDuration accepts must widen the bound,
		// not wrap maxAge+2s negative and fall back to the floor.
		{time.Duration(math.MaxInt64), time.Duration(math.MaxInt64)},
		{0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.maxAge.String(), func(t *testing.T) {
			if got := listenerFirstPublishGrace(tt.maxAge); got != tt.want {
				t.Errorf("listenerFirstPublishGrace(%v) = %v, want %v", tt.maxAge, got, tt.want)
			}
		})
	}
}
