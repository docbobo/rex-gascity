// Command gc-runtime-rex is the RPP v0 dispatcher for the Gas City Rex
// provider. gc runs it once per operation:
//
//	gc-runtime-rex <op> <session-name> [args...]
//
// Exit codes follow RPP v0: 0 success, 1 failure (message on stderr), 2 unknown
// or unimplemented operation. See docs/REX-CONTRACT.md §9.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/docbobo/rex-gascity/internal/launch"
	"github.com/docbobo/rex-gascity/internal/provider"
	"github.com/docbobo/rex-gascity/internal/rex"
	"github.com/docbobo/rex-gascity/internal/rex/cli"
)

const (
	exitOK      = 0
	exitFail    = 1
	exitUnknown = 2
	// exitInputOutcome is RPP's typed input-outcome code (herdr-core's exit
	// 80): the op prints one {"outcome":...,"detail":...} line on stdout.
	// gc 1.5.1 has no input-outcome capability and reads it as a plain error.
	exitInputOutcome = 80
)

// handshake is the protocol op's reply. It declares only what is implemented:
// no proc.exec, proc.stream or tty.attach, and no fs.host.
// locality=local states the deployment fact that Rex boxes run on the
// controller host under the same user (local spool and unix socket). It is
// false behind a tunnel to a remote server; see docs/rex-provider.md.
// observe.v1 is declared unconditionally (GCREX-111): the profile is
// implemented and proven by gc runtime conformance.
// idle-boundary gates the `idle` snapshot op (GCREX-63); gc 1.5.1 has no such
// token and ignores it. carrier.ops says gc drives the five session ops
// (nudge, peek, send-keys, interrupt, clear-scrollback) instead of exec, and
// input-outcome says the four driving ops answer exit 80 with one typed
// outcome line (GCREX-70). gc reads the typed word only when both are
// declared (internal/runtime/exec/outcome.go:193). A live pool-claim refusal
// on nudge answers `busy`; at gc `890a58a3e` / `544beb8d6` (#9137 only, not in
// `v1.5.1`; inert at the pin) its stalled-claim reservation is refunded
// rather than spending one of idleClaimNudgeMaxAttempts (GCREX-69). gc 1.5.1
// has no input-outcome vocabulary and ignores the token, so 80 stays a plain
// error there — the same answer it gives an undeclared pack.
func handshake() string {
	return `{"version":0,"locality":"local","capabilities":["report-attachment","report-activity","idle-boundary","carrier.ops","input-outcome","observe.v1","city-scoped","proc.provision","proc.launch"]}`
}

// buildVersion is the version the `version` op reports. A pack build may set
// it with -ldflags "-X main.buildVersion=<version>"; a bare `go install`
// leaves it empty and the module version embedded in the binary is used
// instead. The pack's Makefile sets it to the version pack.toml declares.
var buildVersion string

// buildRevision and buildModified are optional ldflags stamps with the same
// rule as buildVersion: a non-empty value wins over the build info, an empty
// one leaves production resolution untouched. They exist so a test binary can
// carry a deterministic <version>+<rev7> listener identity without a git
// checkout (plan D2); no doctor-only environment variable is added.
var (
	buildRevision string
	buildModified string
)

// versionReport is the `version` op's reply: the build identity the
// rex-gascity-runtime:rex-binary doctor check compares against the pack's declared version.
// Version is empty when the build carries no module version (a local build
// reports the Go placeholder "(devel)", which is not a version).
type versionReport struct {
	Module   string `json:"module"`
	Version  string `json:"version"`
	Revision string `json:"revision,omitempty"`
	Modified bool   `json:"modified,omitempty"`
}

// currentBuildInfo returns the running binary's build info, or nil when the
// toolchain embedded none.
func currentBuildInfo() *debug.BuildInfo {
	if bi, ok := debug.ReadBuildInfo(); ok {
		return bi
	}
	return nil
}

// versionReportFrom resolves the report from build info and an ldflags
// override. override wins; otherwise the embedded module version is used, and
// the placeholder "(devel)" reads as unknown (empty). bi may be nil (a binary
// built without module info).
func versionReportFrom(bi *debug.BuildInfo, override string) versionReport {
	var rep versionReport
	if bi != nil {
		rep.Module = bi.Main.Path
		rep.Version = bi.Main.Version
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				rep.Revision = s.Value
			case "vcs.modified":
				rep.Modified = s.Value == "true"
			}
		}
	}
	if v := strings.TrimSpace(override); v != "" {
		rep.Version = v
	}
	if v := strings.TrimSpace(buildRevision); v != "" {
		rep.Revision = v
	}
	if v := strings.TrimSpace(buildModified); v != "" {
		rep.Modified = v == "true"
	}
	if rep.Version == "(devel)" {
		rep.Version = ""
	}
	return rep
}

// listenerBuildIDFrom is the build identity the published listener document
// must carry for this binary to trust it: <version>+<7-char revision>, empty
// for a devel or dirty build. package main owns the version stamp, so the
// provider takes the resolved id as an option (provider.ListenerBuildID keeps
// the one format rule).
func listenerBuildIDFrom(rep versionReport) string {
	return provider.ListenerBuildID(rep.Version, rep.Revision, rep.Modified)
}

func main() {
	// gc cancels a start by sending SIGTERM to the adapter's process group and
	// force-kills the group after 2 s (gc internal/runtime/exec/exec.go;
	// execgrace). Catching the signal here cancels the op's context, so a start
	// in flight aborts its Rex or pre_start call and the provider's rollback
	// defer runs before gc's forced kill, instead of depending on gc's
	// follow-up stop.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	code := runWithContext(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr, liveDeps())
	stop()
	os.Exit(code)
}

// deps are the dispatcher's external dependencies, injected so tests can swap
// the Rex client for a fake and pass provider options.
type deps struct {
	newClient       func() rex.Client
	providerOptions []provider.Option
	// server is GC_REX_SERVER: the city-owned server the client addresses
	// with -S. Empty keeps the user's shared server.
	server string
	// bin is GC_REX_BIN (empty means the `rex` on PATH). The migration needs
	// it to build one client per city, each with that city's endpoint.
	bin string
	// newCityClient builds the migration's Rex client for one city and its
	// state dir. nil keeps newClient for every city (the test seam).
	newCityClient func(city, dir string) (rex.Client, bool)
}

// liveDeps drives the real rex CLI. GC_REX_BIN overrides the binary. Empty
// means the `rex` on PATH. GC_REX_SERVER, when set, addresses a city-owned
// server with -S and supplies the address the attach hint names.
func liveDeps() deps {
	bin, server := os.Getenv("GC_REX_BIN"), os.Getenv("GC_REX_SERVER")
	d := deps{
		bin:    bin,
		server: server,
		newClient: func() rex.Client {
			return &cli.Client{Bin: bin, Server: server}
		},
	}
	d.newCityClient = d.migrateClient
	return d
}

// migrateClient builds one city's Rex client for a migration. A city that owns
// a recorded server uses the record's endpoint; the process's GC_REX_SERVER
// applies only to the city it is pinned to, so another city never reads that
// city's server. ok is false when the city owns a server whose address the
// record does not settle: the migration leaves that city's live-label step
// pending instead of probing the wrong server.
func (d deps) migrateClient(city, dir string) (rex.Client, bool) {
	endpoint, ok := d.cityEndpoint(city, dir)
	if !ok {
		return nil, false
	}
	return &cli.Client{Bin: d.bin, Server: endpoint}, true
}

// cityEndpoint resolves the Rex server address a city's live state is on.
// Resolution order:
//
//  1. a recorded city-owned server settles it (or, with no endpoint field,
//     does not settle it at all); a legacy fallback dir that still holds this
//     city's record is read too, so the live-label step never probes the
//     shared server while the city's own record waits to be merged;
//  2. a city with no record is on the shared server, and only the pinned city
//     replaces that default with the process's own GC_REX_SERVER. An unpinned
//     process never applies GC_REX_SERVER to a city it cannot name, so one
//     city's server is never read for another.
func (d deps) cityEndpoint(city, dir string) (string, bool) {
	if addr := provider.CityServerAddress(dir, city); addr.Recorded {
		return addr.Endpoint, addr.Known
	}
	if pin, pinned := provider.PinnedCity(); pinned && city == pin {
		return d.server, true
	}
	return "", true
}

// serverKey carries the city-owned server address from the dispatcher to the
// local attach hint. It never reaches a provider call.
type serverKey struct{}

func withServer(ctx context.Context, server string) context.Context {
	return context.WithValue(ctx, serverKey{}, server)
}

func serverFrom(ctx context.Context) string {
	server, _ := ctx.Value(serverKey{}).(string)
	return server
}

// startConfig is the start op's stdin JSON. Unknown fields are ignored. The
// field set mirrors gc v1.5.1's inner startConfig
// (internal/runtime/exec/json.go:26-42): every field gc sends, plus fresh_only,
// which the pack sends and gc v1.5.1 never does. work_dir_exclude is pack-only
// as well. process_names seeds GT_PROCESS_NAMES for observe.v1's liveness; it
// does not drive a process-appeared wait, which Rex has no signal for.
type startConfig struct {
	WorkDir            string              `json:"work_dir"`
	Command            string              `json:"command"`
	Env                map[string]string   `json:"env"`
	ProcessNames       []string            `json:"process_names"`
	PreStart           []string            `json:"pre_start"`
	Nudge              string              `json:"nudge"`
	Lifecycle          string              `json:"lifecycle"`
	PackOverlayDirs    []string            `json:"pack_overlay_dirs"`
	SessionSetup       []string            `json:"session_setup"`
	SessionSetupScript string              `json:"session_setup_script"`
	SessionLive        []string            `json:"session_live"`
	OverlayDir         string              `json:"overlay_dir"`
	CopyFiles          []provider.CopyFile `json:"copy_files"`
	FreshOnly          bool                `json:"fresh_only"`
	ReadyPromptPrefix  string              `json:"ready_prompt_prefix"`
	ReadyDelayMS       int                 `json:"ready_delay_ms"`
}

// opSpec describes a known op: how many positional args it requires after the
// op name, and its handler. args passed to the handler start at the session
// name (or prefix for list-running).
type opSpec struct {
	required int
	usage    string
	method   string // provider method the handler invokes; "" when it calls none
	handle   func(ctx context.Context, p rppProvider, args []string, stdin io.Reader, stdout io.Writer) error
}

// unimplemented ops exit 2. They are listed so the intent is explicit; any
// other unrecognized op also exits 2.
var unimplemented = map[string]bool{
	"exec":          true,
	"watch-startup": true,
}

// keyedOps take a <key> argument that must not be empty. herdr-core rejects an
// empty metadata key with exit 1; matching it keeps the meta ops conformant.
var keyedOps = map[string]bool{
	"set-meta":    true,
	"get-meta":    true,
	"remove-meta": true,
}

var ops = map[string]opSpec{
	"start":             {1, "start <name>", "StartNew", opStart},
	"provision":         {1, "provision <name>", "Provision", startHandler(rppProvider.Provision)},
	"launch":            {1, "launch <name>", "Launch", startHandler(rppProvider.Launch)},
	"stop":              {1, "stop <name>", "Stop", opStop},
	"attach":            {1, "attach <name>", "", opAttach},
	"is-running":        {1, "is-running <name>", "IsRunning", opIsRunning},
	"interrupt":         {1, "interrupt <name>", "Interrupt", opInterrupt},
	"nudge":             {1, "nudge <name>", "NudgeReport", opNudge},
	"send-keys":         {1, "send-keys <name> [keys...]", "SendKeys", opSendKeys},
	"clear-scrollback":  {1, "clear-scrollback <name>", "ClearScrollback", opClearScrollback},
	"process-alive":     {1, "process-alive <name>", "ProcessAlive", opProcessAlive},
	"peek":              {1, "peek <name> [lines]", "PeekLines", opPeek},
	"list-running":      {0, "list-running [prefix]", "ListRunning", opListRunning},
	"get-last-activity": {1, "get-last-activity <name>", "GetLastActivity", opGetLastActivity},
	"idle":              {1, "idle <name>", "IdleSnapshot", opIdle},
	"program-status":    {1, "program-status <name>", "ProgramStatus", opProgramStatus},
	"is-attached":       {1, "is-attached <name>", "IsAttached", opIsAttached},
	"set-meta":          {2, "set-meta <name> <key>", "SetMeta", opSetMeta},
	"get-meta":          {2, "get-meta <name> <key>", "GetMeta", opGetMeta},
	"remove-meta":       {2, "remove-meta <name> <key>", "RemoveMeta", opRemoveMeta},
	"observe":           {1, "observe <name>", "Observe", opObserve},
	"inventory":         {0, "inventory", "Inventory", opInventory},
	"kill-object":       {1, "kill-object <name>", "KillObject", opKillObject},
	"server-stop":       {0, "server-stop", "ServerStop", opServerStop},
}

// runWithContext dispatches one RPP op and returns the process exit code.
// Failures write nothing to stdout; the op's output is buffered and flushed
// only on success. ctx is the op's parent: its cancellation (a SIGTERM caught
// by main) aborts the in-flight provider call and lets the start rollback run.
func runWithContext(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, d deps) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "gc-runtime-rex: no operation given")
		return exitUnknown
	}
	op, rest := args[0], args[1:]

	if op == "protocol" {
		if _, err := fmt.Fprintln(stdout, handshake()); err != nil {
			fmt.Fprintf(stderr, "gc-runtime-rex: protocol: write output: %v\n", err)
			return exitFail
		}
		return exitOK
	}
	// version reports the build identity for the pack's doctor check. It is
	// local and needs no city, state dir or Rex server, so it is answered
	// before the provider is built.
	if op == "migrate" {
		return runMigrate(ctx, rest, stdout, stderr, d)
	}
	if op == "listener" {
		return runListenerDoctor(rest, stdout, stderr)
	}
	if op == "tab-rules" {
		return runTabRules(rest, stdout, stderr)
	}
	if op == "version" {
		line, err := json.Marshal(versionReportFrom(currentBuildInfo(), buildVersion))
		if err != nil {
			fmt.Fprintf(stderr, "gc-runtime-rex: version: encode report: %v\n", err)
			return exitFail
		}
		if _, err := fmt.Fprintln(stdout, string(line)); err != nil {
			fmt.Fprintf(stderr, "gc-runtime-rex: version: write output: %v\n", err)
			return exitFail
		}
		return exitOK
	}
	spec, known := ops[op]
	if !known {
		if unimplemented[op] {
			fmt.Fprintf(stderr, "gc-runtime-rex: operation %q not implemented\n", op)
		} else {
			fmt.Fprintf(stderr, "gc-runtime-rex: unknown operation %q\n", op)
		}
		return exitUnknown
	}
	if len(rest) < spec.required || (spec.required > 0 && rest[0] == "") {
		fmt.Fprintf(stderr, "gc-runtime-rex: %s: missing argument; usage: gc-runtime-rex %s\n", op, spec.usage)
		return exitFail
	}
	// The trace spans the single handler call: the one choke point every
	// eligible op passes through. protocol, version and unknown ops returned
	// above and write no line (REQ-003).
	t := newTracer(stderr)
	line := traceLine{TS: time.Now().UTC().Format(time.RFC3339Nano), Op: op, Method: spec.method}
	if line.Method == "" {
		line.Method = op
	}
	line.Session, line.Agent = traceSession(spec, rest)

	if keyedOps[op] && len(rest) > 1 && rest[1] == "" {
		fmt.Fprintf(stderr, "gc-runtime-rex: %s: metadata key must not be empty\n", op)
		line.Method = op // pre-provider failure: method is the op name (REQ-003)
		line.Outcome, line.ExitCode = "error", exitFail
		t.record(stderr, line)
		return exitFail
	}

	// The city and its namespace are derived once: see NamespaceForCaller.
	city, ns, err := provider.NamespaceForCaller()
	if err != nil {
		fmt.Fprintf(stderr, "gc-runtime-rex: %s: state dir: %v\n", op, err)
		line.Method = op // pre-provider failure: method is the op name (REQ-003)
		line.Outcome, line.ExitCode = "error", exitFail
		t.record(stderr, line)
		return exitFail
	}
	opts := append([]provider.Option{
		provider.WithNamespace(ns),
		provider.WithWarnings(stderr),
		provider.WithListenerBuildID(listenerBuildIDFrom(versionReportFrom(currentBuildInfo(), buildVersion))),
	}, d.providerOptions...)
	prov := provider.New(city, d.newClient(), opts...)

	var out bytes.Buffer
	start := time.Now()
	ctx = withServer(ctx, d.server)
	err = spec.handle(ctx, prov, rest, stdin, &out)
	line.DurationUS = time.Since(start).Microseconds()
	if err != nil {
		code := renderOpError(wireContext{op: op, session: wireSession(rest)}, err, stdout, stderr)
		line.Outcome, line.ExitCode = "error", code
		t.record(stderr, line)
		return code
	}
	if _, err := stdout.Write(out.Bytes()); err != nil {
		fmt.Fprintf(stderr, "gc-runtime-rex: %s: write output: %v\n", op, err)
		line.Outcome, line.ExitCode = "error", exitFail
		t.record(stderr, line)
		return exitFail
	}
	line.Outcome = "ok"
	t.record(stderr, line)
	return exitOK
}

// exitFreshCollision is herdr-core's FRESH_COLLISION code (rpp/exitcodes.py:24
// at pack 0f07496): `fresh_only` refused a name any record holds.
const exitFreshCollision = 73

// exitTempFail is sysexits.h EX_TEMPFAIL. From `start` it declares an
// endpoint-wide, retryable refusal: the server the agent launches against is
// at capacity or unavailable (docs/reference/exec-session-provider.md "Exit
// Codes"). gc 1.5.1 does not read it back; the main branch records the
// refusal outside the session's own lifecycle.
const exitTempFail = 75

// exitNoScreen is herdr-core's NO_SCREEN code: `peek` found no screen to read.
const exitNoScreen = 66

// writeInputOutcome answers an RPP input-outcome: one
// {"outcome":...,"detail":...} line on stdout and "<outcome>: <detail>" on
// stderr, with exit 80. gc 1.5.1 reads exit 80 as a plain error, but a caller
// that declares input-outcome reads the word.
func writeInputOutcome(stdout, stderr io.Writer, outcome, detail string) int {
	line, err := json.Marshal(struct {
		Outcome string `json:"outcome"`
		Detail  string `json:"detail"`
	}{outcome, detail})
	if err != nil {
		fmt.Fprintf(stderr, "gc-runtime-rex: encode %s outcome: %v\n", outcome, err)
		return exitFail
	}
	fmt.Fprintln(stdout, string(line))
	if detail != "" {
		fmt.Fprintf(stderr, "%s: %s\n", outcome, detail)
	} else {
		fmt.Fprintln(stderr, outcome)
	}
	return exitInputOutcome
}

func printBool(w io.Writer, b bool) {
	fmt.Fprintln(w, strconv.FormatBool(b))
}

// seedProcessNames fills GT_PROCESS_NAMES from the start config's
// process_names when env leaves it unset, as gc's fresh start does (gc v1.5.1
// internal/runtime/exec/observe.go:142-150,355-362): trimmed, non-empty,
// comma-separated. An env value always wins.
func seedProcessNames(cfg *startConfig) {
	if strings.TrimSpace(cfg.Env["GT_PROCESS_NAMES"]) != "" {
		return
	}
	var names []string
	for _, n := range cfg.ProcessNames {
		if n = strings.TrimSpace(n); n != "" {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return
	}
	if cfg.Env == nil {
		cfg.Env = map[string]string{}
	}
	cfg.Env["GT_PROCESS_NAMES"] = strings.Join(names, ",")
}

var opStart = startHandler(rppProvider.StartNew)

// The three lifecycle operations share the start wire format.
func startHandler(call func(rppProvider, context.Context, string, provider.Config) error) func(context.Context, rppProvider, []string, io.Reader, io.Writer) error {
	return func(ctx context.Context, p rppProvider, args []string, stdin io.Reader, _ io.Writer) error {
		name := args[0]
		raw, err := io.ReadAll(stdin)
		if err != nil {
			return fmt.Errorf("read config: %w", err)
		}
		var cfg startConfig
		if len(bytes.TrimSpace(raw)) == 0 {
			return errors.New("parse start config: empty stdin")
		}
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return fmt.Errorf("parse config: %w", err)
		}
		seedProcessNames(&cfg)
		return call(p, ctx, name, provider.Config{
			Argv:               launch.CommandArgv(cfg.Command),
			WorkDir:            cfg.WorkDir,
			Env:                cfg.Env,
			PreStart:           cfg.PreStart,
			Nudge:              cfg.Nudge,
			Lifecycle:          cfg.Lifecycle,
			PackOverlayDirs:    cfg.PackOverlayDirs,
			SessionSetup:       cfg.SessionSetup,
			SessionSetupScript: cfg.SessionSetupScript,
			SessionLive:        cfg.SessionLive,
			OverlayDir:         cfg.OverlayDir,
			CopyFiles:          cfg.CopyFiles,
			FreshOnly:          cfg.FreshOnly,
			ReadyPromptPrefix:  cfg.ReadyPromptPrefix,
			ReadyDelayMS:       cfg.ReadyDelayMS,
		})
	}
}

func opStop(ctx context.Context, p rppProvider, args []string, _ io.Reader, _ io.Writer) error {
	return p.Stop(ctx, args[0])
}

// opObserve answers `observe <name>`. Its stdin is newline-separated process
// names by which gc identifies the agent; the provider matches them against the
// box's process subtree, so they must reach it (RPP-OBSERVE-006).
func opObserve(ctx context.Context, p rppProvider, args []string, stdin io.Reader, out io.Writer) error {
	names, err := readNameList(stdin)
	if err != nil {
		return err
	}
	ans, err := p.Observe(ctx, args[0], names)
	if err != nil {
		return err
	}
	line, err := json.Marshal(ans)
	if err != nil {
		return fmt.Errorf("encode observe answer: %w", err)
	}
	_, err = fmt.Fprintln(out, string(line))
	return err
}

func opInventory(ctx context.Context, p rppProvider, _ []string, _ io.Reader, out io.Writer) error {
	ans, err := p.Inventory(ctx)
	if err != nil {
		return err
	}
	line, err := json.Marshal(ans)
	if err != nil {
		return fmt.Errorf("encode inventory answer: %w", err)
	}
	_, err = fmt.Fprintln(out, string(line))
	return err
}

func opKillObject(ctx context.Context, p rppProvider, args []string, stdin io.Reader, out io.Writer) error {
	raw, err := io.ReadAll(stdin)
	if err != nil {
		return fmt.Errorf("read kill-object request: %w", err)
	}
	var req provider.KillObjectRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return fmt.Errorf("parse kill-object request: %w", err)
	}
	res, err := p.KillObject(ctx, args[0], req)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, res)
	return err
}

// opServerStop stops only a server the city owns. Without an ownership record
// the dispatcher answers exit 2 (opwire.go), the unknown-op refusal the provider
// gave before this op was registered, so a shared user server is never
// signalled.
func opServerStop(ctx context.Context, p rppProvider, _ []string, _ io.Reader, _ io.Writer) error {
	return p.ServerStop(ctx)
}

// runMigrate answers the pack's state-migration row. `--dry-run` plans,
// `--doctor` renders the pack doctor protocol, and the bare form prints the
// JSON report. The provider walks every city dir under the state base and
// advances each one independently, so the pack's run.sh/fix.sh only resolve
// this binary and pass the mode through.
//
// Exit codes: 0 clean, 1 warning (a city is behind, deferred, or has a manual
// step), 2 usage or an unreadable state.
func runMigrate(ctx context.Context, args []string, stdout, stderr io.Writer, d deps) int {
	opts := provider.MigrateOptions{
		ProviderOptions: append([]provider.Option{provider.WithWarnings(stderr)}, d.providerOptions...),
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--dry-run":
			opts.DryRun = true
		case "--doctor":
			opts.Doctor = true
		case "--from", "--to":
			if i+1 >= len(args) {
				fmt.Fprintf(stderr, "gc-runtime-rex: migrate: %s needs a number\n", arg)
				return exitUnknown
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil {
				fmt.Fprintf(stderr, "gc-runtime-rex: migrate: %s: %q is not a number\n", arg, args[i])
				return exitUnknown
			}
			if arg == "--from" {
				opts.From = n
			} else {
				opts.To = n
			}
		default:
			fmt.Fprintf(stderr, "gc-runtime-rex: migrate: unexpected argument %q\n", arg)
			return exitUnknown
		}
	}
	newClient := d.newCityClient
	if newClient == nil {
		newClient = func(string, string) (rex.Client, bool) { return d.newClient(), true }
	}
	rep, err := provider.MigrateCities(ctx, newClient, opts)
	if err != nil {
		fmt.Fprintf(stderr, "gc-runtime-rex: migrate: %v\n", err)
		return exitUnknown
	}
	if opts.Doctor {
		reportMigrateDoctor(rep, stdout, stderr)
	} else if err := json.NewEncoder(stdout).Encode(rep); err != nil {
		fmt.Fprintf(stderr, "gc-runtime-rex: migrate: encode report: %v\n", err)
		return exitFail
	}
	switch {
	case rep.Failed():
		return exitUnknown
	case rep.Pending(), rep.Behind():
		return exitFail
	default:
		return exitOK
	}
}

// reportMigrateDoctor renders the pack doctor protocol: one verdict line on
// stdout, one line per city, and manual steps or errors on stderr. The marker
// is per city, so a city at the newest version is reported as done while a
// city behind it keeps the row red.
func reportMigrateDoctor(rep provider.MigrationReport, stdout, stderr io.Writer) {
	behind := 0
	for _, c := range rep.Cities {
		if c.To < provider.StateVersion || len(c.Manual) > 0 || c.Deferred != "" || c.Blocked != "" || c.Err != "" {
			behind++
		}
	}
	switch {
	case rep.Failed():
		fmt.Fprintln(stdout, "the state migration could not read every city")
	case len(rep.Cities) == 0:
		fmt.Fprintln(stdout, "no city state to migrate")
	case rep.DryRun && behind > 0:
		fmt.Fprintf(stdout, "%d city state(s) need migration\n", behind)
	case behind > 0:
		fmt.Fprintf(stdout, "migrated %d of %d city state(s); %d still need attention\n",
			len(rep.Cities)-behind, len(rep.Cities), behind)
	default:
		fmt.Fprintf(stdout, "every city state is at version %d\n", provider.StateVersion)
	}
	for _, c := range rep.Cities {
		line := fmt.Sprintf("city %s: version %d -> %d", c.City, c.From, c.To)
		if len(c.Steps) > 0 {
			names := make([]string, 0, len(c.Steps))
			for _, s := range c.Steps {
				names = append(names, s.Name)
			}
			line += " (" + strings.Join(names, ", ") + ")"
		}
		if c.Deferred != "" {
			line += "; stops before " + c.Deferred + " (Rex server unavailable or its endpoint unknown)"
		}
		if c.Blocked != "" {
			line += "; stops before " + c.Blocked + " (manual step)"
		}
		fmt.Fprintln(stdout, line)
		if c.Err != "" {
			fmt.Fprintf(stderr, "city %s: %s\n", c.City, c.Err)
		}
		for _, m := range c.Manual {
			fmt.Fprintf(stderr, "city %s: %s\n", c.City, m)
		}
		for _, w := range c.Warnings {
			// A warning is not manual work: it names a step this city skipped
			// because the dir it names is reported on its own entry.
			fmt.Fprintf(stderr, "city %s: warning: %s\n", c.City, w)
		}
	}
	if rep.DryRun && behind > 0 {
		fmt.Fprintln(stdout, "run `gc doctor --fix` to apply the plan")
	}
}

// opAttach answers gc's attach call with a hint instead of a pty passthrough.
// gc runs attach through runWithTTY, which does not apply the exit-2-is-success
// rule, so a Rex-backed session cannot answer exit 2. Rex has no in-terminal
// attach and the provider declares no tty.attach, so the op always exits 0 and
// points the user at the Rex app. It never contacts Rex, so an unknown session
// or an unreachable server cannot turn into a failed `gc session attach`.
func opAttach(ctx context.Context, _ rppProvider, args []string, _ io.Reader, out io.Writer) error {
	_, err := io.WriteString(out, attachHint(args[0], serverFrom(ctx)))
	return err
}

// attachHint is the one-line guidance attach prints for session name. A
// city-owned server is not the app's ambient host, so the hint names the
// server the session was started on instead of the app alone.
func attachHint(name, server string) string {
	if server == "" {
		return fmt.Sprintf("Rex has no in-terminal attach; open the Rex app and select the session %q to attach\n", name)
	}
	return fmt.Sprintf("Rex has no in-terminal attach; select session %q on the city server %q (add it as a Remote Host in the app if needed)\n", name, server)
}

func opIsRunning(ctx context.Context, p rppProvider, args []string, _ io.Reader, out io.Writer) error {
	running, err := p.IsRunning(ctx, args[0])
	if err != nil {
		return err
	}
	printBool(out, running)
	return nil
}

func opInterrupt(ctx context.Context, p rppProvider, args []string, _ io.Reader, _ io.Writer) error {
	return p.Interrupt(ctx, args[0])
}

func opNudge(ctx context.Context, p rppProvider, args []string, stdin io.Reader, out io.Writer) error {
	text, err := io.ReadAll(stdin)
	if err != nil {
		return fmt.Errorf("read message: %w", err)
	}
	report, err := p.NudgeReport(ctx, args[0], string(text), provider.NudgeModeWait)
	if err != nil {
		return err
	}
	if report.Delivered && !report.Confirmed {
		return writeDeliveredUnobserved(out, args[0])
	}
	return nil
}

// writeDeliveredUnobserved answers a nudge that reached the pane but whose
// turn start was not observed: exit 0 and one
// {"outcome":"delivered_unobserved","detail":...} line, matching the pack's
// success envelope. gc discards nudge stdout, so the line is informational for
// other callers; the unconfirmed diagnostic file is still written by the
// provider.
func writeDeliveredUnobserved(out io.Writer, name string) error {
	line, err := json.Marshal(struct {
		Outcome string `json:"outcome"`
		Detail  string `json:"detail"`
	}{Outcome: "delivered_unobserved", Detail: fmt.Sprintf("nudge %s: delivered but no turn start was observed", name)})
	if err != nil {
		return fmt.Errorf("encode delivered_unobserved outcome: %w", err)
	}
	_, err = fmt.Fprintln(out, string(line))
	return err
}

func opSendKeys(ctx context.Context, p rppProvider, args []string, _ io.Reader, _ io.Writer) error {
	keys := args[1:]
	if len(keys) == 0 {
		return nil
	}
	return p.SendKeys(ctx, args[0], keys...)
}

// processNames reads one process name per line, the shape gc writes to observe
// and process-alive. A name can contain spaces, so the split is on newlines,
// and blank lines carry no name.
func processNames(raw []byte) []string {
	var names []string
	for _, line := range strings.Split(string(raw), "\n") {
		if name := strings.TrimSpace(line); name != "" {
			names = append(names, name)
		}
	}
	return names
}

// nameListBudget bounds the name list both name-list ops read. gc writes a few
// process names and closes the pipe; the bound only stops a runaway writer from
// holding the op open (F-17, E-8b).
const nameListBudget = 64 << 10

// readNameList reads at most nameListBudget bytes of stdin and parses them with
// processNames. It makes no read after the bound. A read error within the bound
// is returned as "read process names: <err>".
func readNameList(stdin io.Reader) ([]string, error) {
	raw, err := io.ReadAll(io.LimitReader(stdin, nameListBudget))
	if err != nil {
		return nil, fmt.Errorf("read process names: %w", err)
	}
	return processNames(raw), nil
}

// opClearScrollback returns Provider.ClearScrollback directly (GCREX-57): a
// missing or dead pane is an *provider.InputOutcomeError answered as exit 80
// `gone`, not swallowed as a silent success.
func opClearScrollback(ctx context.Context, p rppProvider, args []string, _ io.Reader, _ io.Writer) error {
	return p.ClearScrollback(ctx, args[0])
}

func opProcessAlive(ctx context.Context, p rppProvider, args []string, stdin io.Reader, out io.Writer) error {
	names, err := readNameList(stdin)
	if err != nil {
		return err
	}
	state, err := p.ProcessAlive(ctx, args[0], names)
	if err != nil {
		return err
	}
	switch state {
	case provider.LivenessAlive:
		printBool(out, true)
	case provider.LivenessDead:
		printBool(out, false)
	}
	// LivenessUnknown prints nothing: exit 0 with empty stdout, which gc's
	// reader treats as alive (gc v1.5.1 exec/exec.go:709-718).
	return nil
}

func opPeek(ctx context.Context, p rppProvider, args []string, _ io.Reader, out io.Writer) error {
	lines := 0
	if len(args) > 1 && args[1] != "" {
		n, err := strconv.Atoi(args[1])
		if err != nil {
			return fmt.Errorf("invalid line count %q", args[1])
		}
		lines = n
	}
	text, err := p.PeekLines(ctx, args[0], lines)
	if err != nil {
		return err
	}
	_, err = io.WriteString(out, text)
	return err
}

func opListRunning(ctx context.Context, p rppProvider, args []string, _ io.Reader, out io.Writer) error {
	prefix := ""
	if len(args) > 0 {
		prefix = args[0]
	}
	names, err := p.ListRunning(ctx, prefix)
	if err != nil {
		return err
	}
	for _, n := range names {
		fmt.Fprintln(out, n)
	}
	return nil
}

func opGetLastActivity(ctx context.Context, p rppProvider, args []string, _ io.Reader, out io.Writer) error {
	act, err := p.GetLastActivity(ctx, args[0])
	if err != nil {
		return err
	}
	if !act.At.IsZero() {
		fmt.Fprintln(out, act.At.UTC().Format(time.RFC3339))
	}
	return nil
}

// opIdle answers gc's point-in-time idle snapshot (runtime.IdleSnapshotProvider):
// one word, idle, busy or indeterminate, and exit 0 for every state because the
// state is the payload. A failed read is an error and exits 1, never idle.
func opIdle(ctx context.Context, p rppProvider, args []string, _ io.Reader, out io.Writer) error {
	state, err := p.IdleSnapshot(ctx, args[0])
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, state)
	return err
}

// opProgramStatus answers gc's point-in-time judged program-status reading
// (runtime.ProgramStatusProvider): one JSON line, exit 0 for every reading
// because the reading is the payload. A failed read is an error and exits 1,
// never a reading.
func opProgramStatus(ctx context.Context, p rppProvider, args []string, _ io.Reader, out io.Writer) error {
	reading, err := p.ProgramStatus(ctx, args[0])
	if err != nil {
		return err
	}
	line, err := json.Marshal(reading)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, string(line))
	return err
}

func opIsAttached(ctx context.Context, p rppProvider, args []string, _ io.Reader, out io.Writer) error {
	attached, err := p.IsAttached(ctx, args[0])
	if err != nil {
		return err
	}
	printBool(out, attached)
	return nil
}

func opSetMeta(ctx context.Context, p rppProvider, args []string, stdin io.Reader, _ io.Writer) error {
	value, err := io.ReadAll(stdin)
	if err != nil {
		return fmt.Errorf("read value: %w", err)
	}
	return p.SetMeta(ctx, args[0], args[1], string(value))
}

func opGetMeta(ctx context.Context, p rppProvider, args []string, _ io.Reader, out io.Writer) error {
	value, err := p.GetMeta(ctx, args[0], args[1])
	if err != nil {
		return err
	}
	_, err = io.WriteString(out, value)
	return err
}

func opRemoveMeta(ctx context.Context, p rppProvider, args []string, _ io.Reader, _ io.Writer) error {
	return p.RemoveMeta(ctx, args[0], args[1])
}

// runTabRules is `gc-runtime-rex tab-rules --doctor [--city <path>]`, the row
// behind pack/doctor/rex-tab-rules/run.sh. It resolves the city root the way
// start does (--city overrides GC_EXEC_CITY_PATH, else GC_CITY_PATH), loads
// rex.toml with the start path's shared loader, and never writes anything.
//
// Exit codes: 0 clean (absent file or valid file with no town-capture rule),
// 1 a rule ahead of the catch-all with no match.env.GC_RIG condition (warning;
// start still applies it), 2 a load error or an unreadable/unusable city root.
func runTabRules(args []string, stdout, stderr io.Writer) int {
	opts := provider.TabRulesDoctorOptions{}
	doctor := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--doctor":
			doctor = true
		case "--city":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "gc-runtime-rex: tab-rules: --city needs a path")
				return exitUnknown
			}
			i++
			opts.CityRoot = args[i]
		default:
			fmt.Fprintf(stderr, "gc-runtime-rex: tab-rules: unexpected argument %q\n", args[i])
			return exitUnknown
		}
	}
	if !doctor {
		fmt.Fprintln(stderr, "gc-runtime-rex: tab-rules: missing --doctor; usage: gc-runtime-rex tab-rules --doctor [--city <path>]")
		return exitUnknown
	}
	rep := provider.TabRulesDoctor(opts)
	switch {
	case rep.Err != nil:
		fmt.Fprintf(stdout, "rex-tab-rules: %v\n", rep.Err)
		return exitUnknown
	case len(rep.Warnings) > 0:
		for _, w := range rep.Warnings {
			fmt.Fprintf(stdout, "rex-tab-rules: %s\n", w)
		}
		return exitFail
	case rep.FilePresent:
		fmt.Fprintln(stdout, "rex-tab-rules: rex.toml is valid; no town-capture rule")
	default:
		fmt.Fprintln(stdout, "rex-tab-rules: rex.toml is absent; embedded tab rules apply")
	}
	return exitOK
}

// runListenerDoctor is `gc-runtime-rex listener --doctor [--dry-run|--fix]`,
// the row behind pack/doctor/rex-listener/run.sh. It reports the listener
// lifecycle per city and never changes the state document.
//
// Exit codes: 0 consistent or never used (including a devel build), 1 a wedged
// or wrong-build listener, 2 the state cannot be read or the arguments are
// wrong.
func runListenerDoctor(args []string, stdout, stderr io.Writer) int {
	// The doctor asks the same question the provider answers: is this pid this
	// build's listener? Both halves resolve the id from one expression, so they
	// agree by construction. The idle window is the spawner's one rule too.
	opts := provider.ListenerDoctorOptions{
		CurrentBuildID: listenerBuildIDFrom(versionReportFrom(currentBuildInfo(), buildVersion)),
		StaleAfter:     provider.ListenerStaleAfter(),
	}
	for _, arg := range args {
		switch arg {
		case "--doctor":
		case "--dry-run":
			opts.DryRun = true
		case "--fix":
			opts.Fix = true
		default:
			fmt.Fprintf(stderr, "gc-runtime-rex: listener: unexpected argument %q\n", arg)
			return exitUnknown
		}
	}
	rep, err := provider.ListenerDoctor(opts)
	if err != nil {
		fmt.Fprintf(stderr, "gc-runtime-rex: listener: %v\n", err)
		return exitUnknown
	}
	reportListenerDoctor(rep, stdout)
	switch {
	case rep.Failed():
		return exitUnknown
	case rep.Faults() > 0:
		return exitFail
	default:
		return exitOK
	}
}

// executablePath resolves the running provider's own path. It is a variable so
// a test can prove both the path form and the fallback when the platform cannot
// answer.
var executablePath = os.Executable

// listenerCleanupHint names the command that removes stale listener sidecars.
// `gc doctor --fix` dispatches a pack's fix script only after the check returns
// non-OK (gascity internal/doctor/doctor.go:121), and a stopped city -- the
// only city a cleanup targets -- is OK and exits 0, so the fix gate never
// reaches the removal. The hint names the direct cleanup instead: the pack
// script when the pack root is known (the shim exports GC_REX_PACK_DIR, gc
// exports GC_PACK_DIR to pack scripts), else the provider's own fix form. That
// form names the running executable's path: the provider may be invoked by
// absolute path with its directory off PATH, where a bare name would not run.
// The script path and the executable path are each one quoted shell argument,
// so a path with spaces or quotes still reaches the command intact.
func listenerCleanupHint() string {
	for _, env := range []string{"GC_REX_PACK_DIR", "GC_PACK_DIR"} {
		// Trim only to decide whether the variable is set. The path itself is
		// named as exported: trimming it would name a different directory.
		if dir := os.Getenv(env); strings.TrimSpace(dir) != "" {
			return "sh " + shellQuote(filepath.Join(dir, "doctor", "rex-listener", "cleanup.sh"))
		}
	}
	exe, err := executablePath()
	if err != nil || strings.TrimSpace(exe) == "" {
		return "gc-runtime-rex listener --doctor --fix"
	}
	return shellQuote(exe) + " listener --doctor --fix"
}

// shellQuote renders s as one POSIX shell word. Single quotes make every byte
// literal; an embedded single quote closes the quote, adds an escaped quote,
// and reopens it.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// reportListenerDoctor renders one verdict line, then exactly one row per city.
// A row carries the state token and every file the doctor inspected, with the
// fault, note and bounded last log line on the same row (REQ-006). A city the
// doctor could not inspect reports state=unreadable and error=...: it is not
// one of the four listener states (REQ-001, REQ-007).
func reportListenerDoctor(rep provider.ListenerDoctorReport, stdout io.Writer) {
	faults := rep.Faults()
	cleared := rep.Cleared()
	switch {
	case rep.Failed():
		fmt.Fprintln(stdout, "the listener state could not be read for every city")
	case len(rep.Cities) == 0:
		fmt.Fprintln(stdout, "no city state to inspect for a listener")
	case rep.CurrentBuildID == "":
		fmt.Fprintln(stdout, "the provider has no build identity; the listener is not applicable")
	case faults > 0:
		fmt.Fprintf(stdout, "%d city listener(s) need attention\n", faults)
	case cleared > 0 && rep.Fix && !rep.DryRun:
		fmt.Fprintf(stdout, "%d city listener(s) were cleared of stale sidecars\n", cleared)
	case cleared > 0:
		fmt.Fprintf(stdout, "%d city listener(s) have stale sidecars a fix would remove\n", cleared)
	default:
		fmt.Fprintln(stdout, "every city listener is consistent, or was never needed yet")
	}
	for _, c := range rep.Cities {
		fmt.Fprintln(stdout, listenerDoctorRow(c))
		if len(c.Cleared) > 0 {
			token := "would_clear="
			if rep.Fix && !rep.DryRun {
				token = "cleared="
			}
			fmt.Fprintf(stdout, "city %s: %s%s\n", c.City, token, strings.Join(c.Cleared, ","))
		}
	}
	if rep.DryRun {
		fmt.Fprintf(stdout, "run `%s` to remove stale listener sidecars\n", listenerCleanupHint())
	}
}

// listenerDoctorRow renders one city's stable `state=`/`key=value` row. Paths
// are always printed, including a missing pid record, heartbeat and log, so an
// operator knows where to look. `verified=` reports whether the pid is a
// listener of this build, a separate field from the build match in
// `build_id=`/`observed=`. Thresholds appear on the rows that need attention.
func listenerDoctorRow(c provider.ListenerCityDoctor) string {
	documentAge := "unknown"
	if c.Document {
		documentAge = listenerAge(c.DocumentAge)
	}
	documentBuild := c.DocumentBuild
	if documentBuild == "" {
		documentBuild = "-"
	}
	heartbeatAge := "unknown"
	if c.HasHeartbeat {
		heartbeatAge = listenerAge(c.HeartbeatAge)
	}
	buildID := c.CurrentBuildID
	if buildID == "" {
		buildID = "-"
	}
	observed := c.ObservedBuildID
	if observed == "" {
		observed = "-"
	}
	var b strings.Builder
	if c.Err != "" {
		fmt.Fprintf(&b, "city %s: state=unreadable", c.City)
	} else {
		fmt.Fprintf(&b, "city %s: state=%s", c.City, c.State)
	}
	fmt.Fprintf(&b, " city=%s dir=%s pid=%d pid_path=%s verified=%t build_id=%s observed=%s",
		c.City, c.Dir, c.Pid, c.PidPath, c.Identity, buildID, observed)
	fmt.Fprintf(&b, " document=%s age=%s document_build=%s",
		c.DocumentPath, documentAge, documentBuild)
	fmt.Fprintf(&b, " heartbeat=%s age=%s", c.HeartbeatPath, heartbeatAge)
	fmt.Fprintf(&b, " log=%s bytes=%d", c.LogPath, c.LogBytes)
	if c.State == provider.ListenerStateWedged || c.State == provider.ListenerStateWrongBuild {
		fmt.Fprintf(&b, " max_age=%s stale_after=%s",
			c.ThresholdMaxAge, c.ThresholdStaleAfter)
	}
	if c.Fault != "" {
		fmt.Fprintf(&b, " fault=%q", c.Fault)
	}
	if c.Note != "" {
		fmt.Fprintf(&b, " note=%q", c.Note)
	}
	if c.LastLog != "" {
		fmt.Fprintf(&b, " last_log=%q", c.LastLog)
	}
	if c.Err != "" {
		fmt.Fprintf(&b, " error=%q", c.Err)
	}
	return b.String()
}

// listenerAge renders a sidecar age for a doctor row. A negative age (a
// future-dated document or heartbeat) keeps its sign.
func listenerAge(d time.Duration) string {
	return d.Round(100 * time.Millisecond).String()
}
