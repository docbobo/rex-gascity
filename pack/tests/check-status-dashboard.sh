#!/bin/sh
# pack/commands/status-dashboard/{run.sh,status_dashboard.py} against a fake
# `gc`.
#
# The fake logs its argv (one word per line) and its `--message`/body, and it
# answers `mail thread` from a small scenario: the first THREAD_REPLY_AFTER-1
# calls see only the sent request, then a reply from the mayor appears.
#
# Usage: sh pack/tests/check-status-dashboard.sh
# Exits non-zero with a one-line reason on the first failed assertion.
set -eu

repo=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd -P)
cmd=$repo/pack/commands/status-dashboard/run.sh
script=$repo/pack/commands/status-dashboard/status_dashboard.py
work=$(mktemp -d "${TMPDIR:-/tmp}/check-status-dashboard.XXXXXX")
trap 'rm -rf "$work"' EXIT HUP INT TERM

fail() {
  echo "check-status-dashboard: $*" >&2
  exit 1
}

tools=$work/tools
mkdir -p "$tools"
cat > "$tools/gc" <<'FAKE'
#!/bin/sh
# Log one argv word per line, so an assertion can look for a whole flag.
printf '%s\n' "$*" >> "$GC_FAKE_LOG.argv"
# The message body is the word after --message; save it for the assertions.
prev=
for word in "$@"; do
  if [ "$prev" = "--message" ]; then printf '%s' "$word" > "$GC_FAKE_LOG.message"; fi
  prev=$word
done

sub=
for word in "$@"; do
  case $word in
    send) sub=send; break ;;
    thread) sub=thread; break ;;
    inbox) sub=inbox; break ;;
    read) sub=read; break ;;
  esac
done

if [ -n "${GC_FAKE_EXIT:-}" ]; then
  echo "fake gc failed" >&2
  exit "$GC_FAKE_EXIT"
fi

# A stalled poll: the dashboard must give up at the reply deadline.

case $sub in
  send)
    printf '%s\n' '{"schema_version":"1","ok":true,"command":"mail.send","action":"send","id":"msg-1","message":{"id":"msg-1","from":"human","to":"mayor","subject":"Status update requested","thread_id":"msg-1"},"count":1,"notified":true}'
    ;;
  thread)
    [ -n "${GC_FAKE_SLEEP:-}" ] && sleep "$GC_FAKE_SLEEP"
    n=0
    [ -f "$GC_FAKE_LOG.polls" ] && n=$(cat "$GC_FAKE_LOG.polls")
    n=$((n + 1))
    printf '%s' "$n" > "$GC_FAKE_LOG.polls"
    if [ "$n" -lt "${THREAD_REPLY_AFTER:-1}" ]; then
      printf '%s\n' '{"schema_version":"1","ok":true,"thread_id":"msg-1","messages":[{"id":"msg-1","from":"human","to":"mayor","subject":"Status update requested","body":"request","created_at":"2026-01-01T00:00:00Z","read":true,"thread_id":"msg-1"}]}'
    else
      printf '%s\n' '{"schema_version":"1","ok":true,"thread_id":"msg-1","messages":[{"id":"msg-1","from":"human","to":"mayor","subject":"Status update requested","body":"request","created_at":"2026-01-01T00:00:00Z","read":true,"thread_id":"msg-1"},{"id":"msg-2","from":"mayor","to":"human","subject":"Re: Status update requested","body":"# Status update — alpha\n## Done\n- shipped **it** (#270, 1a2b3c4) (#270, 1a2b3c4)\n## Blocked\n- waiting on `ci`\n## Summary\n- the quick brown fox jumps over the lazy dog while the mayor keeps reviewing the plan and the convoy stays green","created_at":"2026-01-01T00:00:01Z","read":false,"thread_id":"msg-1","reply_to":"msg-1"}]}' | sed "s/\"from\":\"mayor\"/\"from\":\"${REPLY_FROM:-mayor}\"/"
    fi
    ;;
  read)
    printf '%s\n' '{"schema_version":"1","ok":true,"message":{"id":"msg-2","from":"mayor","to":"human","subject":"Re: Status update requested","body":"# Status update — alpha\n## Done\n- shipped **it** (#270, 1a2b3c4) (#270, 1a2b3c4)\n## Blocked\n- waiting on `ci`\n## Summary\n- the quick brown fox jumps over the lazy dog while the mayor keeps reviewing the plan and the convoy stays green","created_at":"2026-01-01T00:00:01Z","read":true,"thread_id":"msg-1","reply_to":"msg-1"}}'
    ;;
  inbox)
    printf '%s\n' '{"schema_version":"1","ok":true,"recipients":["human"],"messages":[]}'
    ;;
esac
FAKE
chmod +x "$tools/gc"

log=$work/gc
# run <args...>: runs the command with the fake gc first on PATH. Its stdout
# lands in $work/out, stderr in $work/err, and status in $code.
run() {
  rm -f "$log.argv" "$log.message" "$log.polls"
  code=0
  PATH="$tools:$PATH" GC_FAKE_LOG=$log GC_BIN= GC_PACK_DIR= \
    GC_STATUS_REPO_URL=https://github.com/acme/repo \
    sh "$cmd" "$@" > "$work/out" 2> "$work/err" < /dev/null || code=$?
}

has() { # has <file> <text> <what>
  grep -qF -- "$2" "$1" || fail "$3: $(basename "$1") lacks: $2"
}
lacks() { # lacks <file> <text> <what>
  if grep -qF -- "$2" "$1"; then fail "$3: $(basename "$1") has: $2"; fi
}
code_is() { # code_is <want> <what>
  [ "$code" -eq "$1" ] || fail "$2: exit $code, want $1 ($(cat "$work/err"))"
}

# --- --template --------------------------------------------------------------

run --template
code_is 0 "--template"
has "$work/out" "## Needs you" "--template"
[ ! -e "$log.argv" ] || fail "--template: gc was called"

# A GC_PACK_DIR template wins over the sibling.
altpack=$work/altpack
mkdir -p "$altpack/commands/status-dashboard"
printf '%s\n' '# Template from the pack dir' > "$altpack/commands/status-dashboard/template.md"
code=0
GC_PACK_DIR=$altpack GC_FAKE_LOG=$log GC_BIN= \
  sh "$cmd" --template > "$work/out" 2> "$work/err" || code=$?
code_is 0 "--template with GC_PACK_DIR"
has "$work/out" "# Template from the pack dir" "--template with GC_PACK_DIR"
lacks "$work/out" "## Needs you" "--template with GC_PACK_DIR"

# --- usage and display -------------------------------------------------------

run --display bogus
code_is 1 "unknown display"
has "$work/err" "display bogus is not available (text)" "unknown display"
[ ! -e "$log.argv" ] || fail "unknown display: gc was called"

run --bogus
code_is 2 "unknown flag"
has "$work/err" "unrecognized arguments: --bogus" "unknown flag"
[ ! -e "$log.argv" ] || fail "unknown flag: gc was called"

# --- the happy path ----------------------------------------------------------

run --timeout 10 --poll 0.05
code_is 0 "a reply"
has "$log.argv" "mail send mayor --subject Status update requested [" "mail send argv"
has "$log.argv" "--message " "mail send carries the request"
has "$log.argv" "--notify" "mail send asks for a turn"
has "$log.argv" "--json" "mail send asks for JSON"
has "$log.argv" "mail thread msg-1 --json" "thread is polled by the sent id"
has "$log.argv" "mail read msg-2 --json" "the reply is marked read"
has "$log.message" "## Needs you" "the request carries the template"
has "$log.message" "reply to this message" "the request asks for a reply"

# The report look, on stdout in this window and nowhere else.
has "$work/out" "Gas City" "report title"
has "$work/out" "    Status update — alpha" "report title text"
has "$work/out" "✅  $(printf '\033')[1;38;5;109mDone" "Done section"
has "$work/out" "⛔  $(printf '\033')[1;38;5;109mBlocked" "Blocked section"
has "$work/out" "    • shipped " "bullet"
has "$work/out" "Status update from mayor." "footer"
has "$work/out" "$(printf '\033')[1;38;5;81mGas City" "title color"
has "$work/out" "$(printf '\033')[1mit$(printf '\033')[0m" "bold span"
has "$work/out" "$(printf '\033')[38;5;203mwaiting on $(printf '\033')[38;5;81mci$(printf '\033')[0m$(printf '\033')[38;5;203m" "red Blocked item with code"
has "$work/out" "#270" "PR reference text"
has "$work/out" "1a2b3c4" "commit reference text"
lacks "$work/out" "]8;;" "no OSC 8 when stdout is not a terminal"
lacks "$work/out" "github.com/acme" "the URL is hidden when links are off"
lacks "$work/out" "Opened" "no pane chatter on stdout"
lacks "$work/out" "]7501" "no program status when stdout is not a terminal"
lacks "$work/err" "]7501" "no program status when stderr is not a terminal"

# --no-wait never asks for a key, and a non-terminal stdin never waits.
run --no-wait --timeout 10 --poll 0.05
code_is 0 "--no-wait"
lacks "$work/out" "Press q" "--no-wait prints no hint"

# A narrow terminal reflows the report to COLUMNS.
COLUMNS=42 run --timeout 10 --poll 0.05
code_is 0 "narrow terminal"
has "$work/out" "convoy" "narrow keeps the full text"
python3 - "$work/out" <<'PY'
import re, sys, unicodedata

def width(line):
    line = re.sub(r"\x1b\[[0-9;]*m", "", line)
    return sum(
        2 if unicodedata.east_asian_width(c) in "WF"
        else 0 if unicodedata.combining(c) or c in "\ufe0e\ufe0f\u200d"
        else 1
        for c in line
    )

for line in open(sys.argv[1], encoding="utf-8").read().splitlines():
    if width(line) > 42:
        sys.exit(f"narrow terminal: {width(line)} columns: {line!r}")
PY
code_is 0 "narrow terminal fits"

# A long word that starts the line right after a wrap is still split at the
# width, instead of overflowing the new line.
python3 - "$script" <<'PY' || fail "a long word after a wrap was not split"
import importlib.util, sys

spec = importlib.util.spec_from_file_location("dashboard", sys.argv[1])
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)

out = mod.wrap_text("a " + "x" * 20, 10, 0, 0)
assert out == ["a", "x" * 10, "x" * 10], out
PY

# --no-color drops the ANSI.
run --no-color --timeout 10 --poll 0.05
code_is 0 "--no-color"
has "$work/out" "Gas City" "--no-color title"
has "$work/out" "• shipped it" "--no-color bold"
if LC_ALL=C grep -q "$(printf '\033')" "$work/out"; then fail "--no-color: stdout has an ESC"; fi

# --to and --city are forwarded.
REPLY_FROM=boss run --to boss --city /tmp/city --timeout 10 --poll 0.05
code_is 0 "--to and --city"
has "$log.argv" "--city /tmp/city mail send boss" "--city and --to"

# --- link qualification and alignment -----------------------------------------

# A qualified reference carries its own repository; a bare one has none unless
# GC_STATUS_REPO_URL names it. A section's text starts under its name.
check_links() {
	python3 - "$script" <<'PY'
import importlib.util
import sys

spec = importlib.util.spec_from_file_location("status_dashboard", sys.argv[1])
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


def render(line: str, repo: str = "") -> str:
    return module.inline(True, line, "", True, repo)


out = render("acme/widget#270")
assert "\x1b]8;;https://github.com/acme/widget/pull/270" in out, repr(out)
out = render("acme/widget@1a2b3c4")
assert "\x1b]8;;https://github.com/acme/widget/commit/1a2b3c4" in out, repr(out)
out = render("#270 and 1a2b3c4")
assert "\x1b]8;;" not in out, repr(out)
out = render("#270", "https://github.com/acme/repo")
assert "https://github.com/acme/repo/pull/270" in out, repr(out)
out = render("1a2b3c4", "https://github.com/acme/repo")
assert "https://github.com/acme/repo/commit/1a2b3c4" in out, repr(out)

page = module.render("# Status update — x\n## Summary\nplain\n- item\n", False, "footer", 80)
assert "\n  \U0001f4cb  Summary" in page, page
assert "\n      plain" in page, page
assert "\n      \u2022 item" in page, page
PY
}
check_links || fail "link qualification"

# --- waiting -----------------------------------------------------------------

# A reply that arrives on the third poll is still found.
THREAD_REPLY_AFTER=3 run --timeout 10 --poll 0.05
code_is 0 "reply after three polls"
has "$work/out" "Status update — alpha" "reply after three polls"

# --spinner on draws frames and an elapsed timer on stderr; stdout stays clean.
THREAD_REPLY_AFTER=3 run --spinner on --timeout 10 --poll 0.2
code_is 0 "spinner on"
has "$work/err" "Messaging mayor" "spinner announces the request"
has "$work/err" "Waiting for a reply from mayor" "spinner on"
has "$work/err" "$(printf '\342\240\213')" "spinner braille frame"
has "$work/err" "0:0" "spinner timer"
has "$work/err" "$(printf '\033')[1;38;5;81m" "spinner frame color"
has "$work/err" "$(printf '\033')[38;5;245mMessaging mayor" "spinner message color"
has "$work/out" "Status update — alpha" "spinner keeps stdout clean"
lacks "$work/out" "Messaging" "spinner keeps stdout clean"

# --no-color also drops the spinner's ANSI.
THREAD_REPLY_AFTER=3 run --spinner on --no-color --timeout 10 --poll 0.2
code_is 0 "spinner --no-color"
has "$work/err" "Messaging mayor" "spinner --no-color text"
# The bracket is literal: without it `[0-9;]*m` is a character class, and
# `ESC` followed by `[` never matches it.
if LC_ALL=C grep -q "$(printf '\033')\[[0-9;]*m" "$work/err"; then
  fail "spinner --no-color: stderr has a color"
fi

# --spinner off stays silent even when asked to wait.
THREAD_REPLY_AFTER=3 run --spinner off --timeout 10 --poll 0.05
code_is 0 "spinner off"
lacks "$work/err" "Waiting" "spinner off is silent"

# A stalled poll cannot outlive the reply deadline: the call gets only the
# time that is left, and its timeout is a failure, not a longer wait.
start=$(date +%s)
GC_FAKE_SLEEP=30 run --timeout 0.5 --poll 0.05
code_is 1 "stalled poll"
has "$work/err" "timed out" "stalled poll"
if [ $(( $(date +%s) - start )) -ge 5 ]; then
  fail "stalled poll: the deadline passed before the call gave up"
fi

# No reply before the deadline is exit 1, and the request was still sent.
#
# The poll interval is far longer than the deadline on purpose. A poll is
# handed only the time left before the deadline, so a short deadline with a
# short interval gives the last poll a sliver of time; on a loaded runner the
# fake `gc` then needs longer than that sliver and the run reports "timed out"
# instead of "no reply". One poll with the whole deadline cannot race it.
THREAD_REPLY_AFTER=999 run --timeout 1 --poll 30
code_is 1 "timeout"
has "$work/err" "no reply from mayor" "timeout"
has "$log.argv" "mail send mayor" "timeout still sent the request"

# The same holds when one poll eats a large part of the deadline: the answer
# is still "no reply", never a poll cut off by the deadline.
THREAD_REPLY_AFTER=999 GC_FAKE_SLEEP=0.2 run --timeout 1 --poll 30
code_is 1 "slow poll"
has "$work/err" "no reply from mayor" "slow poll"
if grep -qF "timed out" "$work/err"; then
  fail "slow poll: the deadline cut a poll off instead of ending the wait"
fi

# A failed send is exit 1 and no thread is polled.
GC_FAKE_EXIT=2 run --timeout 10
code_is 1 "send failure"
has "$work/err" "fake gc failed" "send failure"
lacks "$log.argv" "thread" "send failure polls nothing"

# A reply that is only whitespace is exit 1, not an empty report.
cat > "$tools/gc" <<'FAKE'
#!/bin/sh
printf '%s\n' "$*" >> "$GC_FAKE_LOG.argv"
case " $* " in
  *" send "*) printf '%s\n' '{"ok":true,"id":"msg-1","message":{"id":"msg-1","thread_id":"msg-1"}}' ;;
  *" thread "*)
    printf '%s\n' '{"ok":true,"thread_id":"msg-1","messages":[{"id":"msg-2","from":"mayor","to":"human","subject":"Re: x","body":"   \n\n","created_at":"2026-01-01T00:00:01Z","read":false,"thread_id":"msg-1"}]}' ;;
  *" read "*)
    printf '%s\n' '{"ok":true,"message":{"id":"msg-2","from":"mayor","to":"human","subject":"Re: x","body":"   \n\n","created_at":"2026-01-01T00:00:01Z","read":true,"thread_id":"msg-1"}}' ;;
esac
FAKE
chmod +x "$tools/gc"
run --timeout 10 --poll 0.05
code_is 1 "empty reply"
has "$work/err" "the status update is empty" "empty reply"

# --- terminal controls and identity -----------------------------------------

cat > "$tools/gc" <<'FAKE'
#!/bin/sh
printf '%s\n' "$*" >> "$GC_FAKE_LOG.argv"
case " $* " in
  *" send "*) printf '%s\n' '{"ok":true,"id":"msg-1","message":{"id":"msg-1","thread_id":"msg-1"}}' ;;
  *" thread "*)
    printf '%s\n' '{"ok":true,"thread_id":"msg-1","messages":[{"id":"msg-2","from":"mayor","to":"human","subject":"Re: x","body":"# Status update\n## Done\n- a\u001b[2Jb\u009bc","created_at":"2026-01-01T00:00:01Z","read":false,"thread_id":"msg-1"}]}' ;;
esac
FAKE
chmod +x "$tools/gc"
run --timeout 10 --poll 0.05
code_is 0 "controls"
has "$work/out" "a[2Jbc" "controls stripped"
if LC_ALL=C grep -qF "$(printf '\033')[2J" "$work/out"; then fail "controls: a clear sequence reached stdout"; fi

# The request's body names the reply instruction, the sent id is used as the
# thread, and the message is marked read.
run --timeout 10 --poll 0.05
code_is 0 "read step"
has "$log.argv" "mail read msg-2" "read step"

# No gc anywhere: 127. The wrapper needs python3 and dirname, and nothing
# else. Resolve sh before the PATH narrows to the isolated directory, so a
# system gc on /usr/bin or /bin cannot satisfy the lookup.
nogc=$work/nogc
mkdir -p "$nogc"
for tool in python3 dirname; do
  ln -s "$(command -v $tool)" "$nogc/$tool"
done
shbin=$(command -v sh)
unset GC_BIN GC_PACK_DIR
code=0
PATH="$nogc" "$shbin" "$cmd" --timeout 1 > "$work/out" 2> "$work/err" || code=$?
code_is 127 "no gc"
has "$work/err" "gc is not on PATH" "no gc"

# --- the interactive view ----------------------------------------------------

# On a terminal the report stays up, reflows on resize, and closes on q.
cat > "$tools/gc" <<'FAKE'
#!/bin/sh
printf '%s\n' "$*" >> "$GC_FAKE_LOG.argv"
case " $* " in
  *" send "*) printf '%s\n' '{"ok":true,"id":"msg-1","message":{"id":"msg-1","thread_id":"msg-1"}}' ;;
  *" thread "*)
    n=0
    [ -f "$GC_FAKE_LOG.polls" ] && n=$(cat "$GC_FAKE_LOG.polls")
    n=$((n + 1))
    printf '%s' "$n" > "$GC_FAKE_LOG.polls"
    # The first reply is instant; a re-request keeps the old report up long
    # enough for the driver to see the waiting status line.
    [ "$n" -ge 2 ] && sleep 0.5
    printf '%s\n' '{"ok":true,"thread_id":"msg-1","messages":[{"id":"msg-2","from":"mayor","to":"human","subject":"Re: x","body":"# Status update — alpha\n## Done\n- shipped **it** (#270, 1a2b3c4)","created_at":"2026-01-01T00:00:01Z","read":false,"thread_id":"msg-1"}]}' ;;
  *" read "*) printf '%s\n' '{"ok":true,"message":{"id":"msg-2","from":"mayor","body":"# Status update — alpha\n## Done\n- shipped **it** (#270, 1a2b3c4) (#270, 1a2b3c4)"}}' ;;
esac
FAKE
chmod +x "$tools/gc"
ptyout=$work/pty
PATH="$tools:$PATH" GC_FAKE_LOG=$work/gcpty GC_BIN= GC_PACK_DIR= \
  GC_STATUS_REPO_URL=https://github.com/acme/repo \
  python3 - "$cmd" "$ptyout" <<'PY'
import base64
import fcntl
import os
import pty
import re
import select
import signal
import struct
import sys
import termios
import time

cmd, out = sys.argv[1], sys.argv[2]
pid, fd = pty.fork()
if pid == 0:
    os.execvp("sh", ["sh", cmd, "--timeout", "10", "--poll", "0.05"])

fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", 24, 60, 0, 0))
buffer = b""
saw_wide = saw_narrow = saw_waiting = asked = False
deadline = time.time() + 20
try:
    while time.time() < deadline:
        ready, _, _ = select.select([fd], [], [], 0.1)
        if ready:
            try:
                chunk = os.read(fd, 65536)
            except OSError:
                chunk = b""
            if not chunk:
                break
            buffer += chunk
            if not saw_wide and b"\x1b[2J" in buffer:
                saw_wide = True
                fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", 24, 40, 0, 0))
                os.kill(pid, signal.SIGWINCH)
                os.write(fd, b"r")
                asked = True
            elif saw_wide and not saw_narrow and b"Waiting for a reply from mayor" in buffer:
                saw_waiting = True
                if buffer.count(b"\x1b[2J") >= 2:
                    saw_narrow = True
                    # The re-request runs on a worker thread. Let it reach the
                    # fake gc before closing, or q can end the process first.
                    log = os.path.join(os.path.dirname(out), "gcpty.argv")
                    deadline2 = time.time() + 5
                    while time.time() < deadline2:
                        try:
                            if open(log, encoding="utf-8").read().count("mail send mayor") >= 2:
                                break
                        except FileNotFoundError:
                            pass
                        time.sleep(0.02)
                    os.write(fd, b"q")
        done, _ = os.waitpid(pid, os.WNOHANG)
        if done:
            break
finally:
    open(out, "wb").write(buffer)
    os.close(fd)
# The refresh the view left in flight is reported as cancelled: without it
# Rex keeps the tab marked `working` for a window that is gone.
if b"state=idle" not in buffer:
    sys.exit("pty: the view left without reporting its cancelled refresh")
if not (saw_wide and asked and saw_waiting and saw_narrow):
    sys.exit("pty: the view did not draw, take r, wait, and redraw")
PY
has "$ptyout" "Status update — alpha" "pty shows the report"
has "$ptyout" "]8;;https://github.com/acme/repo/pull/270" "pty makes the PR reference clickable"
has "$ptyout" "]8;;https://github.com/acme/repo/commit/1a2b3c4" "pty makes the commit id clickable"
has "$ptyout" "#270" "pty shows the PR reference text"
has "$ptyout" "Press r to ask again, q to close." "pty shows the key hint"
has "$ptyout" "]0;Gas City — Status update" "pty names the pane"
[ "$(LC_ALL=C grep -c ']0;' "$ptyout")" -ge 2 ] || fail "pty: the title was not cleared on exit"
has "$ptyout" "Messaging mayor" "pty status line on r"
has "$ptyout" "Waiting for a reply from mayor" "pty waits for the new reply"
[ "$(LC_ALL=C awk '{ n += gsub(/\[2J/, "") } END { print n + 0 }' "$ptyout")" -ge 2 ] || fail "pty: the view did not redraw after the resize"
[ "$(LC_ALL=C grep -c 'mail send mayor' "$work/gcpty.argv")" -ge 2 ] || fail "pty: r did not send a second request"

echo "check-status-dashboard: ok"
