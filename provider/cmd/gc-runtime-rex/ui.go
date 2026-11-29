package main

// The `ui` entry point is the second contract the binary serves: the Rex Lua
// extension calls it through the pack command `gc rex ui`, while gc still calls
// the RPP ops. `ui` is a reserved first word beside `protocol` and `version`,
// answered before the op table, and it is never an RPP op. See
// docs/arch/ui-architecture.md §3.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	uiPackName = "rex-gascity-runtime"
	// uiProtocol is the one contract value between this backend and the Lua
	// tree. Any change to the ids, arguments, surfaces, argv or reply shapes
	// bumps it.
	uiProtocol = 1
)

// uiSurface says how Lua dispatches a catalogue action. It is a closed set: a
// value outside it is a programming error the catalogue test catches.
type uiSurface string

const (
	surfaceExec uiSurface = "exec"
	surfacePane uiSurface = "pane"
	surfaceLua  uiSurface = "lua"
)

// closedSurfaces is the whole surface set. Lua dispatches an exec action by
// running it and returning the result, opens a pane for a pane action, and owns
// placement itself for a lua action.
var closedSurfaces = map[uiSurface]bool{surfaceExec: true, surfacePane: true, surfaceLua: true}

// uiIcon names one icon of Rex's closed icon set. A name Rex does not have is
// dropped at registration, so only constants declared here may be used.
type uiIcon string

const iconServer uiIcon = "server"

var closedIcons = map[uiIcon]bool{iconServer: true}

// uiChoices names a choice source for an argument that may be left out. It is a
// named source, never a command.
type uiChoices struct {
	Source string `json:"source"`
}

// uiArg is one argument Lua collects before running the action.
type uiArg struct {
	Name     string     `json:"name"`
	Type     string     `json:"type"`
	Required bool       `json:"required"`
	Choices  *uiChoices `json:"choices,omitempty"`
}

// uiAction is one catalogue entry. The id is stable: Lua registers the Rex
// action gascity_<id>, so users' keybindings keep working.
type uiAction struct {
	ID          string    `json:"id"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Keywords    string    `json:"keywords"`
	Icon        uiIcon    `json:"icon"`
	Surface     uiSurface `json:"surface"`
	Args        []uiArg   `json:"args"`
}

// uiCatalogue is the single source of the Lua snapshot. json tags are unused
// here: `ui actions` prints the actions array alone, as the design shapes it.
type uiCatalogue struct {
	Pack     string
	Protocol int
	Actions  []uiAction
}

// catalogue returns the static catalogue. It never calls gc.
func catalogue() uiCatalogue {
	return uiCatalogue{
		Pack:     uiPackName,
		Protocol: uiProtocol,
		Actions: []uiAction{{
			ID:          "stop_city",
			Title:       "Stop City…",
			Description: "Stop this Gas City. The city's agents stop with it.",
			Keywords:    "gascity city stop shutdown halt",
			Icon:        iconServer,
			Surface:     surfaceExec,
			Args:        []uiArg{},
		}},
	}
}

// uiProtocolReply is the `ui protocol` reply.
type uiProtocolReply struct {
	Pack      string `json:"pack"`
	Protocols []int  `json:"protocols"`
}

// uiSuccess is one of the two run results: the action ran and succeeded.
type uiSuccess struct {
	Output string
	Data   map[string]any
}

func (uiSuccess) exitCode() int { return exitOK }

func (r uiSuccess) marshal() ([]byte, error) {
	return json.Marshal(struct {
		OK     bool           `json:"ok"`
		Output string         `json:"output"`
		Data   map[string]any `json:"data,omitempty"`
	}{true, r.Output, r.Data})
}

// uiFailure is the other: the action did not run or did not succeed. A result
// is never both, so two types stand behind one interface instead of one struct
// with ok/error booleans that can disagree.
type uiFailure struct {
	Error string
	Data  map[string]any
}

func (uiFailure) exitCode() int { return exitFail }

func (r uiFailure) marshal() ([]byte, error) {
	return json.Marshal(struct {
		OK    bool           `json:"ok"`
		Error string         `json:"error"`
		Data  map[string]any `json:"data,omitempty"`
	}{false, r.Error, r.Data})
}

// uiResult is what runUI writes: the reply JSON and the process exit code.
type uiResult interface {
	exitCode() int
	marshal() ([]byte, error)
}

// runUI answers `gc-runtime-rex ui <subword>`. It takes no deps: protocol and
// actions need no provider, state dir or Rex client, and whereami/run read only
// the environment and core gc. Exit codes are 0 success, 1 action failed,
// 2 usage or unknown id, 3 more input is needed (unused until a prompting
// action exists, and never gc's own code passed through).
func runUI(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return uiUsage(stderr, "no subcommand")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "protocol":
		if !onlyJSON(rest) {
			return uiUsage(stderr, "protocol takes only --json")
		}
		return writeUILine(stdout, stderr, "protocol", uiProtocolReply{Pack: uiPackName, Protocols: []int{uiProtocol}})
	case "actions":
		if !onlyJSON(rest) {
			return uiUsage(stderr, "actions takes only --json")
		}
		return writeUILine(stdout, stderr, "actions", catalogue().Actions)
	case "whereami":
		if !onlyJSON(rest) {
			return uiUsage(stderr, "whereami takes only --json")
		}
		return runUIWhereami(stdout, stderr)
	case "run":
		if len(rest) == 0 {
			return uiUsage(stderr, "run needs an action id")
		}
		id, flags := rest[0], rest[1:]
		if !onlyJSON(flags) {
			return uiUsage(stderr, "run "+id+" takes only --json")
		}
		if id != "stop_city" {
			return uiUsage(stderr, "unknown action "+strconv.Quote(id))
		}
		return runUIStopCity(stdout, stderr)
	default:
		return uiUsage(stderr, "unknown subcommand "+strconv.Quote(sub))
	}
}

// onlyJSON reports whether args are the accepted no-op --json flag. Every reply
// is JSON, so absent, present, and repeated --json are all fine.
func onlyJSON(args []string) bool {
	for _, a := range args {
		if a != "--json" {
			return false
		}
	}
	return true
}

// uiUsage writes one usage line to stderr and returns the usage exit code.
func uiUsage(stderr io.Writer, why string) int {
	fmt.Fprintf(stderr, "gc-runtime-rex: ui: %s\nusage: gc-runtime-rex ui protocol|actions|whereami|run <id> [--json]\n", why)
	return exitUnknown
}

// writeUILine writes one JSON line for a static reply.
func writeUILine(stdout, stderr io.Writer, step string, v any) int {
	line, err := json.Marshal(v)
	if err != nil {
		fmt.Fprintf(stderr, "gc-runtime-rex: ui %s: encode reply: %v\n", step, err)
		return exitFail
	}
	if _, err := fmt.Fprintln(stdout, string(line)); err != nil {
		fmt.Fprintf(stderr, "gc-runtime-rex: ui %s: write output: %v\n", step, err)
		return exitFail
	}
	return exitOK
}

// writeUIResult writes a run result and returns its exit code. A failed action
// still prints its reply on stdout: the caller reads ok/error from the data.
func writeUIResult(stdout, stderr io.Writer, step string, r uiResult) int {
	line, err := r.marshal()
	if err != nil {
		fmt.Fprintf(stderr, "gc-runtime-rex: ui %s: encode reply: %v\n", step, err)
		return exitFail
	}
	if _, err := fmt.Fprintln(stdout, string(line)); err != nil {
		fmt.Fprintf(stderr, "gc-runtime-rex: ui %s: write output: %v\n", step, err)
		return exitFail
	}
	return r.exitCode()
}

// parseCityRoot reads the root gc selected. It is exactly GC_CITY_PATH: the
// backend resolves nothing itself, so the root it reports is the root it would
// be dispatched against.
func parseCityRoot() (string, error) {
	root := os.Getenv("GC_CITY_PATH")
	if strings.TrimSpace(root) == "" {
		return "", errors.New("GC_CITY_PATH is not set; run through gc so the city is selected")
	}
	if !filepath.IsAbs(root) {
		return "", fmt.Errorf("GC_CITY_PATH %q is not an absolute path", root)
	}
	return root, nil
}

// runUIWhereami reports the city pin and the pane's facts. The name is read
// from the same root the pin carries, so a pin never names another city.
func runUIWhereami(stdout, stderr io.Writer) int {
	root, err := parseCityRoot()
	if err != nil {
		fmt.Fprintf(stderr, "gc-runtime-rex: ui whereami: %v\n", err)
		return exitFail
	}
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(stderr, "gc-runtime-rex: ui whereami: read working directory: %v\n", err)
		return exitFail
	}
	reply := struct {
		City struct {
			Name string `json:"name"`
			Root string `json:"root"`
		} `json:"city"`
		Pane struct {
			Cwd string `json:"cwd"`
			UID int    `json:"uid"`
		} `json:"pane"`
	}{}
	reply.City.Name, reply.City.Root = cityName(root), root
	reply.Pane.Cwd, reply.Pane.UID = cwd, os.Getuid()
	return writeUILine(stdout, stderr, "whereami", reply)
}

// cityName reads <root>/city.toml's [workspace] name, falling back to the
// directory's base name. One scan, no TOML dependency.
func cityName(root string) string {
	if data, err := os.ReadFile(filepath.Join(root, "city.toml")); err == nil {
		if name := workspaceName(string(data)); name != "" {
			return name
		}
	}
	return filepath.Base(root)
}

// workspaceName returns the `name` key of the [workspace] table, or "".
func workspaceName(toml string) string {
	inWorkspace := false
	for _, line := range strings.Split(toml, "\n") {
		line = strings.TrimSpace(stripTOMLComment(line))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") {
			inWorkspace = line == "[workspace]"
			continue
		}
		if !inWorkspace {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(key) != "name" {
			continue
		}
		if name, ok := tomlString(strings.TrimSpace(value)); ok {
			return name
		}
	}
	return ""
}

// tomlString decodes a single-line TOML string value: a basic string in
// double quotes or a literal string in single quotes. TOML permits both for
// `name`, and a literal string takes no escapes. It reports false when v is
// not a well-formed single-line TOML string.
func tomlString(v string) (string, bool) {
	if len(v) < 2 || v[0] != v[len(v)-1] {
		return "", false
	}
	switch v[0] {
	case '\'':
		body := v[1 : len(v)-1]
		if !utf8.ValidString(body) {
			return "", false
		}
		for i := 0; i < len(body); i++ {
			if body[i] == '\'' || tomlControlByte(body[i]) {
				return "", false
			}
		}
		return body, true
	case '"':
		return tomlBasicString(v[1 : len(v)-1])
	}
	return "", false
}

// tomlControlByte reports a raw byte a single-line TOML string may not hold:
// anything below 0x20 except tab, plus DEL.
func tomlControlByte(c byte) bool {
	return (c < 0x20 && c != '\t') || c == 0x7f
}

// tomlBasicString decodes the body of a TOML basic string. The escape set is
// the TOML one: \b \t \n \f \r \" \\ \uXXXX \UXXXXXXXX. A raw quote or
// control character is invalid.
func tomlBasicString(body string) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(body); i++ {
		c := body[i]
		if c == '"' || tomlControlByte(c) {
			return "", false
		}
		if c != '\\' {
			b.WriteByte(c)
			continue
		}
		i++
		if i == len(body) {
			return "", false
		}
		switch body[i] {
		case 'b':
			b.WriteByte('\b')
		case 't':
			b.WriteByte('\t')
		case 'n':
			b.WriteByte('\n')
		case 'f':
			b.WriteByte('\f')
		case 'r':
			b.WriteByte('\r')
		case '"':
			b.WriteByte('"')
		case '\\':
			b.WriteByte('\\')
		case 'u', 'U':
			n := 4
			if body[i] == 'U' {
				n = 8
			}
			r, ok := tomlHexRune(body, i+1, n)
			if !ok {
				return "", false
			}
			b.WriteRune(r)
			i += n
		default:
			return "", false
		}
	}
	s := b.String()
	if !utf8.ValidString(s) {
		return "", false
	}
	return s, true
}

// tomlHexRune decodes n hex digits at start as a Unicode scalar value.
func tomlHexRune(s string, start, n int) (rune, bool) {
	if start+n > len(s) {
		return 0, false
	}
	v, err := strconv.ParseUint(s[start:start+n], 16, 32)
	if err != nil || v > 0x10FFFF { // 0x10FFFF is the last Unicode scalar value.
		return 0, false
	}
	// The bound above keeps the conversion in range: rune is int32, and
	// 0x10FFFF is well below MaxInt32. ValidRune still rejects the
	// surrogate range, which is not a Unicode scalar value.
	r := rune(v)
	if !utf8.ValidRune(r) {
		return 0, false
	}
	return r, true
}

// stripTOMLComment drops a # comment that is not inside a string. Both TOML
// string forms count, and an escape inside a basic string hides its quote.
func stripTOMLComment(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		switch {
		case quote == 0 && (line[i] == '"' || line[i] == '\''):
			quote = line[i]
		case quote == '"' && line[i] == '\\':
			i++ // skip the escaped byte
		case quote != 0 && line[i] == quote:
			quote = 0
		case quote == 0 && line[i] == '#':
			return line[:i]
		}
	}
	return line
}

// gcProgram is the gc executable run stop_city delegates to. GC_BIN names it;
// the value is one executable name, never a shell word.
func gcProgram() string {
	if bin := strings.TrimSpace(os.Getenv("GC_BIN")); bin != "" {
		return bin
	}
	return "gc"
}

// runUIStopCity stops the selected city by delegating to core `gc stop`. The
// argv is exactly ["stop", <root>]: no flags, no --force, no retry. Any nonzero
// gc exit becomes this protocol's exit 1 with gc's own code kept as data, so a
// gc usage exit never reads as "needs input".
func runUIStopCity(stdout, stderr io.Writer) int {
	root, err := parseCityRoot()
	if err != nil {
		return writeUIResult(stdout, stderr, "run", uiFailure{Error: err.Error()})
	}
	prog := gcProgram()
	cmd := exec.Command(prog, "stop", root)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return writeUIResult(stdout, stderr, "run", uiFailure{
				Error: fmt.Sprintf("gc not found: %s; install Gas City or run through gc", prog),
			})
		}
		msg := fmt.Sprintf("gc stop %s: %v", root, err)
		if detail := strings.TrimSpace(errOut.String()); detail != "" {
			msg += ": " + detail
		}
		data := map[string]any{}
		if exitErr, ok := err.(*exec.ExitError); ok {
			data["exit_code"] = exitErr.ExitCode()
		}
		return writeUIResult(stdout, stderr, "run", uiFailure{Error: msg, Data: data})
	}
	output := strings.TrimSpace(out.String())
	if output == "" {
		output = "stopped " + root
	}
	return writeUIResult(stdout, stderr, "run", uiSuccess{Output: output})
}

// renderCatalogueLua renders the catalogue as the snapshot module Lua loads at
// extension load. Field order and tabs are fixed, and strings use Lua 5.1
// escapes: `\ddd` for control bytes, because Lua 5.1 has no `\x` and Go's %q
// does not produce Lua.
func renderCatalogueLua(c uiCatalogue) string {
	var b strings.Builder
	b.WriteString("-- Code generated by `make catalogue`; DO NOT EDIT.\n\nreturn {\n")
	fmt.Fprintf(&b, "\tpack = %s,\n", luaString(c.Pack))
	fmt.Fprintf(&b, "\tprotocol = %d,\n", c.Protocol)
	b.WriteString("\tactions = {\n")
	for _, a := range c.Actions {
		b.WriteString("\t\t{\n")
		fmt.Fprintf(&b, "\t\t\tid = %s,\n", luaString(a.ID))
		fmt.Fprintf(&b, "\t\t\ttitle = %s,\n", luaString(a.Title))
		fmt.Fprintf(&b, "\t\t\tdescription = %s,\n", luaString(a.Description))
		fmt.Fprintf(&b, "\t\t\tkeywords = %s,\n", luaString(a.Keywords))
		fmt.Fprintf(&b, "\t\t\ticon = %s,\n", luaString(string(a.Icon)))
		fmt.Fprintf(&b, "\t\t\tsurface = %s,\n", luaString(string(a.Surface)))
		if len(a.Args) == 0 {
			b.WriteString("\t\t\targs = {},\n")
		} else {
			b.WriteString("\t\t\targs = {\n")
			for _, arg := range a.Args {
				fmt.Fprintf(&b, "\t\t\t\t{ name = %s, type = %s, required = %t",
					luaString(arg.Name), luaString(arg.Type), arg.Required)
				if arg.Choices != nil {
					fmt.Fprintf(&b, ", choices = { source = %s }", luaString(arg.Choices.Source))
				}
				b.WriteString(" },\n")
			}
			b.WriteString("\t\t\t},\n")
		}
		b.WriteString("\t\t},\n")
	}
	b.WriteString("\t},\n}\n")
	return b.String()
}

// luaString quotes s as a Lua 5.1 string literal: \\, \", \n and \t escaped,
// other control bytes as three-digit \ddd, and UTF-8 kept byte for byte.
func luaString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	b.WriteString(escapeLuaBody(s))
	b.WriteByte('"')
	return b.String()
}

func escapeLuaBody(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if c < 0x20 || c == 0x7f {
				fmt.Fprintf(&b, `\%03d`, c)
			} else {
				b.WriteByte(c)
			}
		}
	}
	return b.String()
}
