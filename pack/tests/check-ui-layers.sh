#!/bin/sh
# Guard for the UI tree's layers. The extension is a plugin module tree behind a
# guarded loader, shipped by one installer, and typed for the editor:
#
#   ui/init.lua                        the shim Rex loads (root, loadfile, pcall)
#   ui/rex/lua/gascity.lua             the plugin module and presentation
#   ui/rex/lua/gascity/wire.lua        the pure wire helpers
#   ui/rex/lua/gascity/kernel/exec.lua the executor port (probe, run_marked)
#   ui/rex/lua/gascity/kernel/gc.lua   the commands that run on it
#   ui/rex/lua/gascity/kernel/surface.lua the six Rex-facing functions
#   ui/rex/lua/gascity/read/city.lua     the city sidecar parser and its query
#   ui/rex/lua/gascity/read/rigs.lua     the rig report parser and its query
#   ui/rex/lua/gascity/read/commands.lua the discovery parser and its query
#   ui/rex/lua/gascity/model/rig.lua    the rig view: state, item, targets
#   ui/rex/lua/gascity/model/menu.lua   the menu builder, over the op registry
#   ui/rex/lua/gascity/ops/*.lua        one action per op, acting through its env
#   ui/rex/lua/gascity/ops/registry.lua the four ops, in menu order
#   ui/rex/lua/gascity/control_center.lua the read → render → dispatch loop
#   ui/install.sh                      the only file that writes the host-side tree
#   ui/types/amber.lua                 the plugin context record LuaLS resolves
#
# The check runs the rules against the tree, then copies it into a scratch
# directory and plants one violation per rule, asserting each one turns the
# check red. A rule that never fires is a rule that does not guard anything.
#
# Usage: sh pack/tests/check-ui-layers.sh [repo-root]
# Exits non-zero with a one-line reason on the first failed assertion.
set -eu

repo=${1:-$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd)}
cd "$repo"
repo=$(pwd -P)

fail() {
  echo "check-ui-layers: $*" >&2
  exit 1
}

# check_rules <root>: run every rule against one tree. Returns 0 when the
# tree obeys all of them; fail() exits 1 on the first violation.
check_rules() {
  _root=$1
  _ui=$_root/ui
  _doc=$_ui/AGENTS.md

  # Rule 1: the loader and the plugin both live under ui/.
  [ -f "$_ui/init.lua" ] ||
    fail "$_root: ui/init.lua is missing; the guarded loader is the file Rex reads"
  [ -f "$_ui/rex/lua/gascity.lua" ] ||
    fail "$_root: ui/rex/lua/gascity.lua is missing; the plugin module holds the body"

  # Rule 2: the UI tree is Lua only; Go and pack files live in provider/ and
  # pack/. A build output inside ui/ would be staged into the cache tree.
  _go=$(find "$_ui" -type f -name '*.go' -print 2>/dev/null | sed -n '1p')
  [ -z "$_go" ] ||
    fail "$_root: $_go is Go under ui/; the extension is Lua only"
  _pack=$(find "$_ui" -type f -name 'pack.toml' -print 2>/dev/null | sed -n '1p')
  [ -z "$_pack" ] ||
    fail "$_root: $_pack is a pack file under ui/; pack files live in pack/"

  # Rule 3: ui/install.sh is the only host-side writer. This is a text
  # tripwire, not a proof of a write: it flags the staging entry point or the
  # config-block marker outside the installer, where a second writer would
  # have to copy them. The doctor delegates its --fix to the installer.
  [ -f "$_ui/install.sh" ] ||
    fail "$_ui/install.sh is missing; it is the only host-side writer"
  _writers=$(
    {
      find "$_ui" -type f ! -path "$_ui/install.sh" \
        -exec grep -l -E 'stage_tree|>>> rex-gascity-ui' {} + 2>/dev/null || true
      if [ -d "$_root/pack/doctor/rex-ui" ]; then
        find "$_root/pack/doctor/rex-ui" -type f \
          -exec grep -l -E 'stage_tree|>>> rex-gascity-ui' {} + 2>/dev/null || true
      fi
    }
  )
  [ -z "$_writers" ] ||
    fail "$_root: $_writers contains the staging entry point or the config-block marker outside ui/install.sh"

  # Rule 4: the editor resolves the plugin through .luarc.json, and the
  # plugin context record is declared for LuaLS.
  [ -f "$_root/.luarc.json" ] || fail "$_root: .luarc.json is missing"
  # The key must be the exact root-object key, and the root value must itself
  # be an array containing the template. Walk braces and strings so
  # "runtime.path.backup", a string that starts with the key, and a template
  # nested under another object are all rejected; a multiline array is fine.
  awk '
    function hexval(h,  i, v, c, d) {
      v = 0
      for (i = 1; i <= length(h); i++) {
        c = tolower(substr(h, i, 1))
        d = index("0123456789abcdef", c) - 1
        if (d < 0) return -1
        v = v * 16 + d
      }
      return v
    }
    { buf = buf $0 "\n" }
    END {
      # Find the exact root key "runtime.path", then accept only a direct
      # string element of its value array. Reading strings properly means a
      # bracket or quote inside an element cannot cut the array short, and a
      # template nested in an object element is not a direct element.
      n = length(buf); d = 0; i = 1; found = 0
      while (i <= n) {
        c = substr(buf, i, 1)
        if (c == "\"") {
          s = ""; i++
          while (i <= n) {
            c = substr(buf, i, 1)
            if (c == "\\") {
              e = substr(buf, i + 1, 1)
              if (e == "n") s = s "\n"
              else if (e == "t") s = s "\t"
              else if (e == "r") s = s "\r"
              else if (e == "b") s = s "\b"
              else if (e == "f") s = s "\f"
              else if (e == "u") {
                v = hexval(substr(buf, i + 2, 4))
                if (v >= 0 && v < 128) s = s sprintf("%c", v)
                else s = s "\\u" substr(buf, i + 2, 4)
                i += 6; continue
              }
              else s = s e
              i += 2; continue
            }
            if (c == "\"") { i++; break }
            s = s c; i++
          }
          if (d == 1 && s == "runtime.path") {
            j = i
            while (j <= n && substr(buf, j, 1) ~ /[ \t\n\r]/) j++
            if (substr(buf, j, 1) == ":") {
              j++
              while (j <= n && substr(buf, j, 1) ~ /[ \t\n\r]/) j++
              if (substr(buf, j, 1) == "[") {
                j++; adepth = 0
                while (j <= n) {
                  c2 = substr(buf, j, 1)
                  if (c2 == "\"") {
                    t = ""; j++
                    while (j <= n) {
                      c3 = substr(buf, j, 1)
                      if (c3 == "\\") {
                        e3 = substr(buf, j + 1, 1)
                        if (e3 == "n") t = t "\n"
                        else if (e3 == "t") t = t "\t"
                        else if (e3 == "r") t = t "\r"
                        else if (e3 == "b") t = t "\b"
                        else if (e3 == "f") t = t "\f"
                        else if (e3 == "u") {
                          v3 = hexval(substr(buf, j + 2, 4))
                          if (v3 >= 0 && v3 < 128) t = t sprintf("%c", v3)
                          else t = t "\\u" substr(buf, j + 2, 4)
                          j += 6; continue
                        }
                        else t = t e3
                        j += 2; continue
                      }
                      if (c3 == "\"") { j++; break }
                      t = t c3; j++
                    }
                    if (adepth == 0 && t == "ui/rex/lua/?.lua") found = 1
                    continue
                  }
                  if (c2 == "[" || c2 == "{") adepth++
                  else if (c2 == "]") { if (adepth == 0) break; adepth-- }
                  else if (c2 == "}") { if (adepth > 0) adepth-- }
                  j++
                }
              }
            }
          }
          continue
        }
        if (c == "{") d++
        else if (c == "}") d--
        i++
      }
      exit found ? 0 : 1
    }
  ' "$_root/.luarc.json" ||
    fail "$_root: .luarc.json has no root \"runtime.path\" array with a direct ui/rex/lua/?.lua element; LuaLS cannot resolve the plugin"
  [ -f "$_ui/types/amber.lua" ] ||
    fail "$_ui/types/amber.lua is missing; AmberPluginContext is undeclared"
  grep -q -F -- '---@class AmberPluginContext' "$_ui/types/amber.lua" ||
    fail "$_ui/types/amber.lua does not declare AmberPluginContext"

  # Rule 5: the guide states the two-file shape and does not revive the
  # one-file claim that ADR-0033 made and ADR-0034 supersedes.
  [ -f "$_doc" ] || fail "$_ui/AGENTS.md is missing"
  grep -q -F 'ui/rex/lua/gascity.lua' "$_doc" ||
    fail "$_ui/AGENTS.md does not name ui/rex/lua/gascity.lua as the body"
  # The entry, not just the word: another line may say "loader" for something
  # else. The guide must name ui/init.lua as the shim on one line.
  grep -E 'ui/init\.lua' "$_doc" | grep -q -i -E 'shim|loader' ||
    fail "$_ui/AGENTS.md does not name ui/init.lua as the shim"
  if grep -q -E 'extension is one file|one file, `ui/init\.lua`|one-file extension' "$_doc"; then
    fail "$_ui/AGENTS.md still claims the extension is one file; ADR-0034 splits the body out"
  fi

  # Rule 6: the modules import downward only. `wire` is pure, so it requires
  # nothing and names no `rex.`; `kernel.exec` may require `wire` but not the
  # command layer, the surface or the plugin; `kernel.gc` may require both
  # lower kernel modules but not the plugin; `kernel.surface` may require
  # `wire` and the executor port, not the read layer or the plugin; and every
  # module under `read/` may require only `wire` and a `kernel` module. A
  # static text scan: the modules are never executed here.
  _wire=$_ui/rex/lua/gascity/wire.lua
  _exec=$_ui/rex/lua/gascity/kernel/exec.lua
  _gc=$_ui/rex/lua/gascity/kernel/gc.lua
  _surface=$_ui/rex/lua/gascity/kernel/surface.lua
  _read=$_ui/rex/lua/gascity/read
  _city=$_read/city.lua
  _rigs=$_read/rigs.lua
  _commands=$_read/commands.lua
  for _f in "$_wire" "$_exec" "$_gc" "$_surface" "$_city" "$_rigs" "$_commands"; do
    [ -f "$_f" ] ||
      fail "$_root: ${_f#"$_root"/} is missing; the module tree is wire, kernel and read"
  done
  if grep -q -E "require[[:space:]]*[][(\"']" "$_wire"; then
    fail "$_root: gascity/wire.lua requires a module; the wire helpers are pure"
  fi
  if grep -q -E '(^|[^[:alnum:]_.])rex\.' "$_wire"; then
    fail "$_root: gascity/wire.lua names rex.; the wire helpers are pure"
  fi
  # _required_modules <file>: the literal module name of every require in the
  # file, one per line. A require may be split across lines (`require(` then
  # the name on the next), so flatten it first. Lua also accepts a long string
  # as the argument (`require([[gascity.x]])`, `require[=[gascity.x]=]`), which
  # names the module just as a short string does, so rewrite a long-string
  # argument as a short one before the scan. Anchor that rewrite on `require`:
  # a bare `[[` elsewhere may be two short strings, and the span between them
  # must not swallow a real require. Then read the first quoted argument of
  # each require, with or without parentheses. A static text scan: the modules
  # are never run.
  _required_modules() { # _required_modules <file>
    _rm_flat=$(
      sed -e ':a' -e 'N' -e '$!ba' \
        -e 's/require[[:space:]]*($/require(/' \
        -e 's/require[[:space:]]*([[:space:]]*\n/require(/g' "$1" | tr '\n' ' ' |
        sed -e 's/require\([[:space:]]*(\{0,1\}[[:space:]]*\)\[\(=*\)\[\([^]]*\)\]\2\]/require\1"\3"/g'
    )
    {
      printf '%s' "$_rm_flat" |
        grep -o -E "require[[:space:]]*[(]?[[:space:]]*[\"'][^\"']+[\"']" |
        sed -E "s/^require[[:space:]]*[(]?[[:space:]]*[\"']//" |
        sed -E "s/[\"']$//"
    } || true
  }
  _only() { # _only <file> <allowed-module>...
    _only_file=$1
    shift
    for _only_mod in $(_required_modules "$_only_file"); do
      _only_ok=
      for _only_want in "$@"; do
        [ "$_only_mod" = "$_only_want" ] && _only_ok=1
      done
      [ -n "$_only_ok" ] ||
        fail "$_root: ${_only_file#"$_root"/} requires $_only_mod; imports go downward only"
    done
  }
  _only "$_exec" gascity.wire
  _only "$_gc" gascity.wire gascity.kernel.exec
  _only "$_surface" gascity.wire gascity.kernel.exec
  _read_files=$(find "$_read" -type f -name '*.lua' -print 2>/dev/null | sort)
  [ -n "$_read_files" ] || fail "$_root: gascity/read/ has no modules"
  for _f in $_read_files; do
    for _mod in $(_required_modules "$_f"); do
      case $_mod in
        gascity.wire | gascity.kernel.*) ;;
        *)
          fail "$_root: ${_f#"$_root"/} requires $_mod; read modules may require only gascity.wire and gascity.kernel.*"
          ;;
      esac
    done
  done

  # Rule 7: the op layer and the rig model. `model/` holds pure shaping
  # modules and requires only `model/`; `ops/` holds one action per module and
  # requires only `model/` and its sibling ops, so it never reaches up into the
  # kernel, the read parsers, the control center or the plugin, and it never
  # names `rex.` — the env it is handed carries the surface. A sibling op is
  # any module under `ops/` except `ops/registry.lua`: the registry requires
  # every op, so an op that requires the registry closes a require cycle that
  # can break plugin load. The control center composes them, and it never
  # dispatches `rex.action` itself: every action is an op.
  _model=$_ui/rex/lua/gascity/model
  _ops=$_ui/rex/lua/gascity/ops
  _center=$_ui/rex/lua/gascity/control_center.lua
  for _f in "$_model/rig.lua" "$_model/menu.lua" \
    "$_ops/open_terminal.lua" "$_ops/resume_rig.lua" "$_ops/suspend_rig.lua" \
    "$_ops/run_command.lua" "$_ops/registry.lua" "$_center"; do
    [ -f "$_f" ] ||
      fail "$_root: ${_f#"$_root"/} is missing; the console is model, ops, and one control center"
  done
  for _f in "$_model"/*.lua; do
    for _mod in $(_required_modules "$_f"); do
      case $_mod in
        gascity.model.*) ;;
        *)
          fail "$_root: ${_f#"$_root"/} requires $_mod; model modules may require only gascity.model.*"
          ;;
      esac
    done
  done
  for _f in "$_ops"/*.lua; do
    for _mod in $(_required_modules "$_f"); do
      if [ "$_mod" = gascity.ops.registry ]; then
        fail "$_root: ${_f#"$_root"/} requires gascity.ops.registry; the registry requires the ops, so this import is a cycle"
      fi
      case $_mod in
        gascity.model.* | gascity.ops.*) ;;
        *)
          fail "$_root: ${_f#"$_root"/} requires $_mod; ops may require only gascity.model.*, gascity.ops.* and never gascity.ops.registry"
          ;;
      esac
    done
    if grep -q -E '(^|[^[:alnum:]_.])rex\.' "$_f"; then
      fail "$_root: ${_f#"$_root"/} names rex.; an op acts through the env it is handed"
    fi
  done
  if grep -q -E '(^|[^[:alnum:]_.])rex\.action' "$_center"; then
    fail "$_root: ${_center#"$_root"/} dispatches rex.action; every action is an op in the registry"
  fi
}

# The real tree must obey every rule.
check_rules "$repo"

# --- Self-test: one planted violation per rule, each must turn the check red.

work=$(mktemp -d "${TMPDIR:-/tmp}/check-ui-layers.XXXXXX")
trap 'rm -rf "$work"' EXIT HUP INT TERM

# The control copy: the same tree minus nothing, which must stay green.
seed() { # seed <dir>
  _dir=$1
  rm -rf "$_dir"
  mkdir -p "$_dir/pack/doctor"
  cp -R "$repo/ui" "$_dir/ui"
  cp "$repo/.luarc.json" "$_dir/.luarc.json"
  cp -R "$repo/pack/doctor/rex-ui" "$_dir/pack/doctor/rex-ui"
}

expect_red() { # expect_red <case> <dir> <reason>
  if ( check_rules "$2" ) >/dev/null 2>&1; then
    fail "planted violation not caught: $1 ($3)"
  fi
}

case_dir=$work/control
seed "$case_dir"
if ! ( check_rules "$case_dir" ) >/dev/null 2>&1; then
  fail "the control copy of the tree does not pass its own rules"
fi

case_dir=$work/go
seed "$case_dir"
printf '%s\n' 'package ui' >"$case_dir/ui/bad.go"
expect_red "a .go file under ui/" "$case_dir" "rule 2"

case_dir=$work/pack
seed "$case_dir"
printf '%s\n' '[pack]' 'version = "0.0.0"' >"$case_dir/ui/pack.toml"
expect_red "a pack.toml under ui/" "$case_dir" "rule 2"

case_dir=$work/writer
seed "$case_dir"
printf '%s\n' '#!/bin/sh' 'stage_tree() { :; }' >"$case_dir/ui/write.sh"
expect_red "a second script that stages the cache tree" "$case_dir" "rule 3"

case_dir=$work/no-installer
seed "$case_dir"
rm "$case_dir/ui/install.sh"
expect_red "a tree without ui/install.sh" "$case_dir" "rule 3"

case_dir=$work/writer-space
seed "$case_dir"
printf '%s\n' '#!/bin/sh' 'stage_tree() { :; }' >"$case_dir/ui/write cache.sh"
expect_red "a second script whose name has a space" "$case_dir" "rule 3"

case_dir=$work/plugin-outside
seed "$case_dir"
mkdir -p "$case_dir/rex/lua"
mv "$case_dir/ui/rex/lua/gascity.lua" "$case_dir/rex/lua/gascity.lua"
expect_red "the plugin outside ui/" "$case_dir" "rule 1"

case_dir=$work/luarc
seed "$case_dir"
printf '%s\n' '{' '  "runtime.version": "Lua 5.1",' '  "workspace.library": ["./ui/types"]' '}' >"$case_dir/.luarc.json"
expect_red "a .luarc.json without runtime.path" "$case_dir" "rule 4"

case_dir=$work/luarc-scalar
seed "$case_dir"
printf '%s\n' '{' '  "runtime.version": "Lua 5.1",' '  "runtime.path": "./ui",' '  "workspace.library": ["./ui/types"]' '}' >"$case_dir/.luarc.json"
expect_red "a scalar runtime.path that is not a search template" "$case_dir" "rule 4"

case_dir=$work/luarc-multiline
seed "$case_dir"
printf '%s\n' '{' '  "runtime.version": "Lua 5.1",' '  "runtime.path": [' '    "?.lua",' '    "ui/rex/lua/?.lua"' '  ],' '  "workspace.library": ["./ui/types"]' '}' >"$case_dir/.luarc.json"
( check_rules "$case_dir" ) >/dev/null 2>&1 ||
  fail "a multiline runtime.path array was not accepted"

case_dir=$work/luarc-nested
seed "$case_dir"
printf '%s\n' '{' '  "runtime.version": "Lua 5.1",' '  "settings": {' '    "runtime.path": ["ui/rex/lua/?.lua"]' '  },' '  "workspace.library": ["./ui/types"]' '}' >"$case_dir/.luarc.json"
expect_red "a runtime.path nested in another object" "$case_dir" "rule 4"

case_dir=$work/luarc-suffixed
seed "$case_dir"
printf '%s\n' '{' '  "runtime.version": "Lua 5.1",' '  "runtime.path.backup": true,' '  "settings": {' '    "runtime.path": ["ui/rex/lua/?.lua"]' '  },' '  "workspace.library": ["./ui/types"]' '}' >"$case_dir/.luarc.json"
expect_red "a runtime.path prefix key" "$case_dir" "rule 4"

case_dir=$work/luarc-empty-root
seed "$case_dir"
printf '%s\n' '{' '  "runtime.version": "Lua 5.1",' '  "runtime.path": [],' '  "settings": {' '    "runtime.path": ["ui/rex/lua/?.lua"]' '  },' '  "workspace.library": ["./ui/types"]' '}' >"$case_dir/.luarc.json"
expect_red "an empty root runtime.path with the template nested" "$case_dir" "rule 4"

case_dir=$work/luarc-object-element
seed "$case_dir"
printf '%s\n' '{' '  "runtime.version": "Lua 5.1",' '  "runtime.path": [{"other": "ui/rex/lua/?.lua"}],' '  "workspace.library": ["./ui/types"]' '}' >"$case_dir/.luarc.json"
expect_red "a template inside an object element" "$case_dir" "rule 4"

case_dir=$work/luarc-bracket-string
seed "$case_dir"
printf '%s\n' '{' '  "runtime.version": "Lua 5.1",' '  "runtime.path": ["vendor]/?.lua", "ui/rex/lua/?.lua"],' '  "workspace.library": ["./ui/types"]' '}' >"$case_dir/.luarc.json"
( check_rules "$case_dir" ) >/dev/null 2>&1 ||
  fail "a closing bracket inside an earlier element was not ignored"

case_dir=$work/luarc-escaped
seed "$case_dir"
printf '%s\n' '{' '  "runtime.version": "Lua 5.1",' '  "runtime.path": ["ui\/rex\/lua\u002f?.lua"],' '  "workspace.library": ["./ui/types"]' '}' >"$case_dir/.luarc.json"
( check_rules "$case_dir" ) >/dev/null 2>&1 ||
  fail "an escaped runtime.path element was not decoded"

case_dir=$work/amber
seed "$case_dir"
printf '%s\n' 'return {}' >"$case_dir/ui/types/amber.lua"
expect_red "an amber.lua without AmberPluginContext" "$case_dir" "rule 4"

case_dir=$work/onefile
seed "$case_dir"
printf '\n%s\n' 'The UI extension is one file, `ui/init.lua`.' >>"$case_dir/ui/AGENTS.md"
expect_red "ui/AGENTS.md claiming the extension is one file" "$case_dir" "rule 5"

case_dir=$work/shim-gone
seed "$case_dir"
grep -v 'ui/init\.lua' "$repo/ui/AGENTS.md" >"$case_dir/ui/AGENTS.md"
printf '\n%s\n' 'The loader lives here.' >>"$case_dir/ui/AGENTS.md"
expect_red "ui/AGENTS.md without the ui/init.lua entry" "$case_dir" "rule 5"

case_dir=$work/wire-requires
seed "$case_dir"
printf '%s\n' 'local exec = require("gascity.kernel.exec")' >>"$case_dir/ui/rex/lua/gascity/wire.lua"
expect_red "wire.lua requiring another module" "$case_dir" "rule 6"

case_dir=$work/wire-rex
seed "$case_dir"
printf '%s\n' 'local ok = rex.exec({ "true" })' >>"$case_dir/ui/rex/lua/gascity/wire.lua"
expect_red "wire.lua naming rex." "$case_dir" "rule 6"

case_dir=$work/exec-upward
seed "$case_dir"
printf '%s\n' 'local command = require("gascity.kernel.gc")' >>"$case_dir/ui/rex/lua/gascity/kernel/exec.lua"
expect_red "kernel/exec.lua requiring the command layer" "$case_dir" "rule 6"

case_dir=$work/exec-plugin
seed "$case_dir"
printf '%s\n' 'local plugin = require("gascity")' >>"$case_dir/ui/rex/lua/gascity/kernel/exec.lua"
expect_red "kernel/exec.lua requiring the plugin" "$case_dir" "rule 6"

case_dir=$work/exec-upward-multiline
seed "$case_dir"
printf '%s\n' 'local command = require(' '  "gascity.kernel.gc"' ')' >>"$case_dir/ui/rex/lua/gascity/kernel/exec.lua"
expect_red "kernel/exec.lua requiring the command layer across lines" "$case_dir" "rule 6"

case_dir=$work/exec-plugin-multiline
seed "$case_dir"
printf '%s\n' 'local plugin = require(' '  "gascity"' ')' >>"$case_dir/ui/rex/lua/gascity/kernel/exec.lua"
expect_red "kernel/exec.lua requiring the plugin across lines" "$case_dir" "rule 6"

case_dir=$work/gc-plugin
seed "$case_dir"
printf '%s\n' 'local plugin = require("gascity")' >>"$case_dir/ui/rex/lua/gascity/kernel/gc.lua"
expect_red "kernel/gc.lua requiring the plugin" "$case_dir" "rule 6"

case_dir=$work/gc-downward
seed "$case_dir"
printf '%s\n' 'local again = require("gascity.kernel.exec")' >>"$case_dir/ui/rex/lua/gascity/kernel/gc.lua"
( check_rules "$case_dir" ) >/dev/null 2>&1 ||
  fail "kernel/gc.lua requiring kernel/exec.lua was not accepted"

case_dir=$work/surface-gone
seed "$case_dir"
rm "$case_dir/ui/rex/lua/gascity/kernel/surface.lua"
expect_red "a tree without kernel/surface.lua" "$case_dir" "rule 6"

case_dir=$work/city-gone
seed "$case_dir"
rm "$case_dir/ui/rex/lua/gascity/read/city.lua"
expect_red "a tree without read/city.lua" "$case_dir" "rule 6"

case_dir=$work/read-upward
seed "$case_dir"
printf '%s\n' 'local rigs = require("gascity.read.rigs")' >>"$case_dir/ui/rex/lua/gascity/read/city.lua"
expect_red "read/city.lua requiring another read module" "$case_dir" "rule 6"

case_dir=$work/read-upward-multiline
seed "$case_dir"
printf '%s\n' 'local rigs = require(' '  "gascity.read.rigs"' ')' >>"$case_dir/ui/rex/lua/gascity/read/city.lua"
expect_red "read/city.lua requiring another read module across lines" "$case_dir" "rule 6"

case_dir=$work/read-plugin
seed "$case_dir"
printf '%s\n' 'local plugin = require("gascity")' >>"$case_dir/ui/rex/lua/gascity/read/rigs.lua"
expect_red "read/rigs.lua requiring the plugin" "$case_dir" "rule 6"

case_dir=$work/surface-read
seed "$case_dir"
printf '%s\n' 'local city = require("gascity.read.city")' >>"$case_dir/ui/rex/lua/gascity/kernel/surface.lua"
expect_red "kernel/surface.lua requiring the read layer" "$case_dir" "rule 6"

case_dir=$work/read-kernel
seed "$case_dir"
printf '%s\n' 'local again = require("gascity.kernel.gc")' >>"$case_dir/ui/rex/lua/gascity/read/rigs.lua"
( check_rules "$case_dir" ) >/dev/null 2>&1 ||
  fail "read/rigs.lua requiring a kernel module was not accepted"

case_dir=$work/registry-gone
seed "$case_dir"
rm "$case_dir/ui/rex/lua/gascity/ops/registry.lua"
expect_red "a tree without ops/registry.lua" "$case_dir" "rule 7"

case_dir=$work/model-upward
seed "$case_dir"
printf '%s\n' 'local rigs = require("gascity.read.rigs")' >>"$case_dir/ui/rex/lua/gascity/model/rig.lua"
expect_red "model/rig.lua requiring the read layer" "$case_dir" "rule 7"

case_dir=$work/op-upward
seed "$case_dir"
printf '%s\n' 'local gc = require("gascity.kernel.gc")' >>"$case_dir/ui/rex/lua/gascity/ops/resume_rig.lua"
expect_red "ops/resume_rig.lua requiring the kernel" "$case_dir" "rule 7"

case_dir=$work/op-rex
seed "$case_dir"
printf '%s\n' 'local ok = rex.action({ name = "x" })' >>"$case_dir/ui/rex/lua/gascity/ops/open_terminal.lua"
expect_red "ops/open_terminal.lua naming rex." "$case_dir" "rule 7"

case_dir=$work/op-registry-cycle
seed "$case_dir"
printf '%s\n' 'local registry = require("gascity.ops.registry")' >>"$case_dir/ui/rex/lua/gascity/ops/resume_rig.lua"
expect_red "ops/resume_rig.lua requiring the op registry" "$case_dir" "rule 7"

case_dir=$work/op-registry-cycle-long-string
seed "$case_dir"
printf '%s\n' 'local registry = require([[gascity.ops.registry]])' >>"$case_dir/ui/rex/lua/gascity/ops/resume_rig.lua"
expect_red "ops/resume_rig.lua requiring the op registry through a long string" "$case_dir" "rule 7"

case_dir=$work/op-registry-cycle-levelled-long-string
seed "$case_dir"
printf '%s\n' 'local registry = require([=[gascity.ops.registry]=])' >>"$case_dir/ui/rex/lua/gascity/ops/resume_rig.lua"
expect_red "ops/resume_rig.lua requiring the op registry through a levelled long string" "$case_dir" "rule 7"

case_dir=$work/op-registry-cycle-bracketed-string
seed "$case_dir"
printf '%s\n' 'local s = "[["' 'local registry = require("gascity.ops.registry")' 'local t = "]]"' >>"$case_dir/ui/rex/lua/gascity/ops/resume_rig.lua"
expect_red "ops/resume_rig.lua requiring the op registry between bracket-shaped short strings" "$case_dir" "rule 7"

case_dir=$work/op-upward-long-string
seed "$case_dir"
printf '%s\n' 'local gc = require[[gascity.kernel.gc]]' >>"$case_dir/ui/rex/lua/gascity/ops/resume_rig.lua"
expect_red "ops/resume_rig.lua requiring the kernel through a long string without parentheses" "$case_dir" "rule 7"

case_dir=$work/op-sibling-long-string
seed "$case_dir"
printf '%s\n' 'local rig = require([[gascity.model.rig]])' >>"$case_dir/ui/rex/lua/gascity/ops/resume_rig.lua"
( check_rules "$case_dir" ) >/dev/null 2>&1 ||
  fail "ops/resume_rig.lua requiring an allowed module through a long string was not accepted"

case_dir=$work/wire-long-string
seed "$case_dir"
printf '%s\n' 'local exec = require[[gascity.kernel.exec]]' >>"$case_dir/ui/rex/lua/gascity/wire.lua"
expect_red "wire.lua requiring another module through a long string" "$case_dir" "rule 6"

case_dir=$work/registry-control-center
seed "$case_dir"
printf '%s\n' 'local center = require("gascity.control_center")' >>"$case_dir/ui/rex/lua/gascity/ops/registry.lua"
expect_red "ops/registry.lua requiring the control center" "$case_dir" "rule 7"

case_dir=$work/center-rex
seed "$case_dir"
printf '%s\n' 'rex.action({ name = "x" })' >>"$case_dir/ui/rex/lua/gascity/control_center.lua"
expect_red "control_center.lua calling rex.action" "$case_dir" "rule 7"

echo "check-ui-layers: the extension is a downward-only module tree behind one guarded loader"
