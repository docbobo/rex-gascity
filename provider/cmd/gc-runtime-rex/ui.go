package main

// The `ui` entry point is the second contract the binary serves: the Rex Lua
// extension calls it through the pack command `gc rex ui`, while gc still calls
// the RPP ops. `ui` is a reserved first word beside `protocol` and `version`,
// answered before the op table, and it is never an RPP op. See
// docs/arch/ui-architecture.md §3.

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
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
