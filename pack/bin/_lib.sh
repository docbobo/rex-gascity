#!/bin/sh
# Sourced helpers shared by pack/bin/gc-runtime-rex and the pack's doctor
# scripts (rex-binary, rex-ui, rex-state-migrations) so they all compute the SAME
# cache path and read pack.toml the same way. Sourcing this file only defines
# functions; it has no side effects. POSIX sh.

# gc_runtime_cache_root: print the ABSOLUTE cache root. GC_RUNTIME_CACHE_DIR
# wins; else ${XDG_CACHE_HOME:-$HOME/.cache}/rex-gascity. Returns 1 with the
# cause on stderr when no root resolves, so a caller never mistakes a
# diagnostic line for a path.
gc_runtime_cache_root() {
  if [ -n "${GC_RUNTIME_CACHE_DIR:-}" ]; then
    # A relative override means a different directory for each caller: the shim
    # runs from the agent work dir, gc runs --fix from the pack dir. Reject it
    # rather than anchor it, because no single base is right for both.
    case $GC_RUNTIME_CACHE_DIR in
      /*) printf '%s' "$GC_RUNTIME_CACHE_DIR"; return 0 ;;
    esac
    echo "GC_RUNTIME_CACHE_DIR must be an absolute path (got: $GC_RUNTIME_CACHE_DIR)" >&2
    return 1
  fi
  if [ -n "${XDG_CACHE_HOME:-}" ]; then
    case $XDG_CACHE_HOME in
      /*) printf '%s/rex-gascity' "$XDG_CACHE_HOME"; return 0 ;;
    esac
    # XDG says a relative value is invalid; ignore it and use HOME instead.
  fi
  if [ -n "${HOME:-}" ]; then
    printf '%s' "$HOME/.cache/rex-gascity"; return 0
  fi
  echo "cannot locate the rex runtime cache: set an absolute GC_RUNTIME_CACHE_DIR, XDG_CACHE_HOME, or HOME" >&2
  return 1
}

# gc_runtime_platform: print "<os>-<arch>" for the release asset, or print a
# cause-naming line to stderr and return 1 for an unsupported platform. The
# os/arch sets match pack/install.sh:101-110.
gc_runtime_platform() {
  _os= _arch=
  case "$(uname -s)" in
    Darwin) _os=darwin ;;
    Linux) _os=linux ;;
    *) echo "unsupported operating system: $(uname -s) (release assets exist for darwin and linux only)" >&2; return 1 ;;
  esac
  case "$(uname -m)" in
    x86_64|amd64) _arch=amd64 ;;
    aarch64|arm64) _arch=arm64 ;;
    *) echo "unsupported machine: $(uname -m) (release assets exist for amd64 and arm64 only)" >&2; return 1 ;;
  esac
  printf '%s-%s' "$_os" "$_arch"
}

# gc_runtime_bin_dir <version>: print "<cache_root>/<version>/<os>-<arch>".
# Returns 1 (platform error already on stderr) when the platform is unsupported.
gc_runtime_bin_dir() {
  _plat=$(gc_runtime_platform) || return 1
  _root=$(gc_runtime_cache_root) || return 1
  printf '%s/%s/%s' "$_root" "$1" "$_plat"
}

# --- pack.toml -------------------------------------------------------------

# gc_pack_toml_value <pack_toml> <section-header-regex> <key>: print the first
# `key = "value"` inside a section whose header line matches the regex. Prints
# nothing when the file, section or key is absent; never fails. This is the one
# pack.toml reader the doctor scripts share, so the parse lives in one place.
gc_pack_toml_value() {
  [ -r "$1" ] || return 0
  GC_PACK_SECT=$2 GC_PACK_KEY=$3 awk -F'"' '
    /^[[:space:]]*\[/ {
      header = $0
      gsub(/^[[:space:]]+/, "", header)
      gsub(/[[:space:]]+$/, "", header)
      in_sect = (header ~ ENVIRON["GC_PACK_SECT"])
      next
    }
    in_sect && $0 ~ ("^[[:space:]]*" ENVIRON["GC_PACK_KEY"] "[[:space:]]*=") { print $2; exit }
  ' "$1"
}

# gc_pack_version <pack_dir>: print the [pack] version, or nothing.
gc_pack_version() {
  gc_pack_toml_value "$1/pack.toml" '^\[pack\]$' version
}

# gc_runtime_command <pack_dir>: print the [runtimes.*rex*] command, or nothing.
# A pack may name the provider directly (an absolute path or a pack-relative
# one) or leave it to PATH.
gc_runtime_command() {
  gc_pack_toml_value "$1/pack.toml" '^\[runtimes[^]]*rex[^]]*\]$' command
}

# gc_provider_path <pack_dir> <command>: print the binary a runtime command
# names: an absolute path as given, a path with a separator relative to the
# pack dir, or a bare name through PATH. Returns 1, printing nothing, when a
# bare name does not resolve.
gc_provider_path() {
  case $2 in
    /*) printf '%s' "$2" ;;
    */*) printf '%s/%s' "$1" "$2" ;;
    *)
      _gc_found=$(command -v "$2" 2>/dev/null) || return 1
      [ -n "$_gc_found" ] || return 1
      printf '%s' "$_gc_found"
      ;;
  esac
}
