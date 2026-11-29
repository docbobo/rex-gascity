#!/usr/bin/env python3
"""Ask the mayor for a status update and show it in this window.

The command mails the mayor (or another recipient) one request: reply to this
message with a filled-in status update. It then polls that mail thread, takes
the first reply from the recipient, and renders the reply body in the same
look the Gas City UI's doctor report uses -- the look `status-update` puts in
its floating pane. Nothing is opened: the report is printed to stdout, in the
window the command was run from.

Run it as a Gas City pack command:

    gc <binding> status-update-v2 [--to mayor] [--timeout SECONDS]
                                  [--poll SECONDS] [--city DIR]
                                  [--display text] [--spinner auto|on|off]
                                  [--no-wait] [--no-color]
    gc <binding> status-update-v2 --template

The request carries the Markdown template, so the recipient needs no other
command. `--timeout 0` waits without a deadline. A reply is the message with
the request's thread id that is not the request itself; a reply sent fresh
(instead of via `gc mail reply`) is found in the inbox when its subject keeps
the request's token.

While it works, the command draws a colored spinner and timer on stderr, so
stdout holds only the report. The line first says it is messaging the
recipient, then switches to the wait with an elapsed/limit timer. The spinner
is on by default only when stderr is a terminal; `--spinner on|off` overrides
that, and `--no-color` drops its colors.

On a terminal the report stays up until `q` (or Ctrl-C) is pressed, with a
note at the bottom saying so. Resizing the window redraws it and reflows the
text to the new width. `--no-wait` prints it once and exits, for scripts and
pipes; a non-terminal stdout does the same.

The same file runs standalone for development:

    python3 pack/commands/status-update-v2/status_update_v2.py --timeout 30
"""

from __future__ import annotations

import argparse
import json
import os
import re
import select
import shutil
import signal
import subprocess
import sys
import termios
import threading
import time
import tty
import unicodedata
import uuid

ESC = "\033"
RULE = "\u2500" * 48
SUBJECT_PREFIX = "Status update requested"

ICON = {
    "Summary": "\U0001f4cb",   # 📋
    "Done": "\u2705",          # ✅
    "In progress": "\U0001f504",  # 🔄
    "Blocked": "\u26d4",       # ⛔
    "Needs you": "\U0001f64b",  # 🙋
    "Next": "\u23ed\ufe0f",    # ⏭️
}

# C0 except tab and newline, DEL, and the two-byte UTF-8 C1 controls
# (U+0080-U+009F). Same set `status-update` removes before rendering.
_CONTROLS = re.compile("[\x00-\x08\x0b-\x1f\x7f\u0080-\u009f]")


class Fail(Exception):
    """A failure the caller reports as a one-line error and an exit status."""

    def __init__(self, message: str, status: int = 1) -> None:
        super().__init__(message)
        self.status = status


# --- arguments ---------------------------------------------------------------


def parse_args(argv: list[str]) -> argparse.Namespace:
    p = argparse.ArgumentParser(
        prog="status-update-v2",
        description="Ask the mayor for a status update and show it here.",
    )
    p.add_argument("--template", action="store_true", help="print the template and exit")
    p.add_argument("--to", default="mayor", help="the recipient to ask (default: mayor)")
    p.add_argument("--from", dest="sender", default=None, help="the sender identity to mail as")
    p.add_argument(
        "--timeout",
        type=float,
        default=300.0,
        help="seconds to wait for the reply; 0 waits forever (default: 300)",
    )
    p.add_argument(
        "--poll",
        type=float,
        default=2.0,
        help="seconds between mail checks (default: 2)",
    )
    p.add_argument("--city", default=None, help="the city directory to run gc in")
    p.add_argument("--display", default="text", help="how to show the update (only text)")
    p.add_argument(
        "--spinner",
        choices=("auto", "on", "off"),
        default="auto",
        help="show a waiting spinner on stderr: auto = only on a terminal (default)",
    )
    p.add_argument(
        "--no-wait",
        action="store_true",
        help="print the report and exit instead of waiting for q",
    )
    p.add_argument("--no-color", action="store_true", help="disable ANSI colors")
    args = p.parse_args(argv)
    if args.display != "text":
        raise Fail(f"display {args.display} is not available (text)")
    if args.poll <= 0:
        raise Fail("--poll must be greater than zero", 2)
    if args.timeout < 0:
        raise Fail("--timeout cannot be negative", 2)
    return args


# --- the template ------------------------------------------------------------


def template_path() -> str:
    pack_dir = os.environ.get("GC_PACK_DIR", "")
    if pack_dir:
        alt = os.path.join(pack_dir, "commands", "status-update-v2", "template.md")
        if os.path.isfile(alt):
            return alt
    return os.path.join(os.path.dirname(os.path.abspath(__file__)), "template.md")


def read_template() -> str:
    path = template_path()
    try:
        with open(path, encoding="utf-8") as fh:
            return fh.read()
    except OSError as exc:
        raise Fail(f"cannot read {path}: {exc.strerror or exc}") from exc


# --- gc ----------------------------------------------------------------------


def find_gc() -> str:
    gc = shutil.which("gc")
    if gc:
        return gc
    binary = os.environ.get("GC_BIN", "")
    if binary:
        try:
            if os.path.isfile(binary) and os.access(binary, os.X_OK):
                return binary
        except OSError:
            pass
    raise Fail("gc is not on PATH, and GC_BIN names none", 127)


class Gc:
    def __init__(self, binary: str, city: str | None) -> None:
        self.binary = binary
        self.city = city

    def run(self, *args: str, check: bool = True) -> dict:
        argv = [self.binary]
        if self.city:
            argv += ["--city", self.city]
        argv += list(args)
        try:
            proc = subprocess.run(
                argv,
                stdin=subprocess.DEVNULL,
                capture_output=True,
                text=True,
                encoding="utf-8",
                errors="replace",
            )
        except OSError as exc:
            raise Fail(f"cannot run gc: {exc}") from exc
        if proc.returncode != 0:
            if not check:
                return {}
            detail = (proc.stderr or proc.stdout or "").strip().splitlines()
            raise Fail(detail[-1] if detail else f"gc {' '.join(args)} failed")
        try:
            return json.loads(proc.stdout)
        except json.JSONDecodeError as exc:
            if not check:
                return {}
            raise Fail(f"gc {' '.join(args)} printed no JSON") from exc


def mail_send(gc: Gc, to: str, subject: str, body: str, sender: str | None) -> dict:
    args = ["mail", "send", to, "--subject", subject, "--message", body, "--notify", "--json"]
    if sender:
        args += ["--from", sender]
    result = gc.run(*args)
    if result.get("ok") is not True:
        raise Fail(f"gc mail send failed: {result.get('error', 'unknown error')}")
    sent_id = result.get("id") or (result.get("message") or {}).get("id")
    if not sent_id:
        raise Fail("gc mail send returned no message id")
    return result


def from_matches(identity: str, recipient: str) -> bool:
    """Whether a message's sender is `recipient` (bare or rig-qualified)."""
    if identity == recipient:
        return True
    return identity.rsplit("/", 1)[-1] == recipient.rsplit("/", 1)[-1]


def thread_messages(gc: Gc, sent_id: str) -> list[dict]:
    result = gc.run("mail", "thread", sent_id, "--json", check=False)
    messages = result.get("messages")
    return messages if isinstance(messages, list) else []


def inbox_messages(gc: Gc) -> list[dict]:
    result = gc.run("mail", "inbox", "--json", check=False)
    messages = result.get("messages")
    return messages if isinstance(messages, list) else []


def find_reply(gc: Gc, sent_id: str, recipient: str, token: str) -> dict | None:
    # The documented path: the recipient replies to the request, so the reply
    # shares its thread.
    for message in thread_messages(gc, sent_id):
        if message.get("id") == sent_id:
            continue
        if from_matches(str(message.get("from", "")), recipient):
            return message
    # The tolerant path: a fresh mail whose subject kept the request token.
    for message in inbox_messages(gc):
        if message.get("id") == sent_id:
            continue
        if not from_matches(str(message.get("from", "")), recipient):
            continue
        if token in str(message.get("subject", "")):
            return message
    return None


def read_reply(gc: Gc, message: dict) -> str:
    body = message.get("body")
    message_id = message.get("id")
    if not message_id:
        return str(body or "")
    # `read` marks the reply read; its body is authoritative, the thread's is
    # the fallback when the read fails.
    result = gc.run("mail", "read", str(message_id), "--json", check=False)
    read = result.get("message")
    if isinstance(read, dict) and isinstance(read.get("body"), str):
        return read["body"]
    return str(body or "")


def format_elapsed(seconds: float) -> str:
    total = int(seconds)
    if total >= 3600:
        return f"{total // 3600}:{total % 3600 // 60:02d}:{total % 60:02d}"
    return f"{total // 60}:{total % 60:02d}"


# Braille frames, the shape agent terminals use for a busy turn.
SPINNER_FRAMES = "\u280b\u2819\u2839\u2838\u283c\u2834\u2826\u2827\u2807\u280f"


class Spinner:
    """One animated, colored status line on stderr, cleared when it stops.

    The line runs on its own thread, so it keeps turning while the command
    blocks on `gc mail send` and while it polls for the reply. The message and
    the optional limit change between phases; the timer restarts with each.
    """

    def __init__(self, stream, message: str, limit: float | None, color: bool) -> None:
        self.stream = stream
        self.message = message
        self.limit = limit
        self.color = color
        self.frame = 0
        self.drawn = False
        self._lock = threading.Lock()
        self._stop = threading.Event()
        self._thread: threading.Thread | None = None
        self._phase = time.monotonic()

    def start(self) -> None:
        self._draw()
        self._thread = threading.Thread(target=self._run, daemon=True)
        self._thread.start()

    def set(self, message: str, limit: float | None) -> None:
        with self._lock:
            self.message = message
            self.limit = limit
            self._phase = time.monotonic()
        self._draw()

    def _run(self) -> None:
        while not self._stop.wait(0.1):
            self._draw()

    def _draw(self) -> None:
        with self._lock:
            message = self.message
            limit = self.limit
            elapsed = time.monotonic() - self._phase
            glyph = SPINNER_FRAMES[self.frame % len(SPINNER_FRAMES)]
            self.frame += 1
        timer = format_elapsed(elapsed)
        if limit is not None:
            timer += " / " + format_elapsed(limit)
        if self.color:
            line = (
                "\r"
                + paint(True, "1;38;5;81", glyph)
                + " "
                + paint(True, "38;5;245", message)
                + "  "
                + paint(True, "38;5;240", timer)
            )
        else:
            line = f"\r{glyph} {message}  {timer}"
        with self._lock:
            self.stream.write(line)
            self.stream.flush()
            self.drawn = True

    def stop(self) -> None:
        self._stop.set()
        if self._thread is not None:
            self._thread.join(timeout=2)
        with self._lock:
            if self.drawn:
                self.stream.write("\r\033[K")
                self.stream.flush()
                self.drawn = False


def wait_for_reply(
    gc: Gc,
    sent_id: str,
    recipient: str,
    token: str,
    timeout: float,
    poll: float,
) -> dict:
    deadline = time.monotonic() + timeout if timeout > 0 else None
    next_poll = time.monotonic()
    while True:
        now = time.monotonic()
        if now >= next_poll:
            message = find_reply(gc, sent_id, recipient, token)
            if message is not None:
                return message
            next_poll = time.monotonic() + poll
            now = time.monotonic()
        if deadline is not None and now >= deadline:
            raise Fail(f"no reply from {recipient} within {timeout:g} seconds")
        naptime = next_poll - time.monotonic()
        if deadline is not None:
            naptime = min(naptime, deadline - time.monotonic())
        time.sleep(max(0.01, min(0.1, naptime)))


# --- the report look (status-update's render_text) ---------------------------


def paint(enabled: bool, code: str, text: str) -> str:
    if not enabled:
        return text
    return f"{ESC}[{code}m{text}{ESC}[0m"


def span(enabled: bool, base: str, code: str, text: str) -> str:
    out = f"{ESC}[{code}m{text}{ESC}[0m"
    if base:
        out += f"{ESC}[{base}m"
    return out


def inline(enabled: bool, line: str, base: str = "") -> str:
    if not enabled:
        return re.sub(r"\*\*([^*]+)\*\*", r"\1", re.sub(r"`([^`]+)`", r"\1", line))
    if base:
        line = f"{ESC}[{base}m" + line
    line = re.sub(
        r"\*\*([^*]+)\*\*", lambda m: span(enabled, base, "1", m.group(1)), line
    )
    line = re.sub(
        r"`([^`]+)`", lambda m: span(enabled, base, "38;5;81", m.group(1)), line
    )
    if base:
        line += f"{ESC}[0m"
    return line


SPAN_RE = re.compile(r"\*\*[^*]+\*\*|`[^`]+`")


def char_width(ch: str) -> int:
    if unicodedata.combining(ch):
        return 0
    if ch in ("\ufe0e", "\ufe0f", "\u200d"):
        return 0
    return 2 if unicodedata.east_asian_width(ch) in ("W", "F") else 1


def text_width(text: str) -> int:
    return sum(char_width(ch) for ch in text)


def atom_width(atom: str) -> int:
    """Width of an atom, ignoring the Markdown markers that style it."""
    if atom.startswith("**") and atom.endswith("**") and len(atom) > 4:
        atom = atom[2:-2]
    elif atom.startswith("`") and atom.endswith("`") and len(atom) > 2:
        atom = atom[1:-1]
    return text_width(atom)


def atoms(text: str) -> list[str]:
    """Split a Markdown line into words, keeping styled spans whole."""
    out: list[str] = []
    pos = 0
    for match in SPAN_RE.finditer(text):
        out.extend(text[pos : match.start()].split())
        out.append(match.group(0))
        pos = match.end()
    out.extend(text[pos:].split())
    return out


def wrap_text(text: str, width: int, first: int, cont: int) -> list[str]:
    """Wrap plain Markdown text to `width`, indenting by `first` or `cont`."""
    out: list[str] = []
    current: list[str] = []
    used = 0
    for atom in atoms(text):
        limit = max(1, width - (first if not out else cont))
        size = atom_width(atom)
        while not current and size > limit and not SPAN_RE.search(atom):
            # A single long word: break it at the character that fits.
            cut = ""
            cutw = 0
            for ch in atom:
                if cut and cutw + char_width(ch) > limit:
                    break
                cut += ch
                cutw += char_width(ch)
            out.append(cut)
            atom = atom[len(cut) :]
            size = atom_width(atom)
            limit = max(1, width - cont)
            if not atom:
                break
        if current and used + 1 + size > limit:
            out.append(" ".join(current))
            current = [atom]
            used = size
        else:
            used += (1 if current else 0) + size
            current.append(atom)
    if current:
        out.append(" ".join(current))
    return out or [""]


def render(
    body: str,
    enabled: bool,
    footer: str,
    width: int = 80,
    hint: str | None = None,
) -> str:
    out: list[str] = []
    section = ""
    for line in body.splitlines():
        if line.startswith("# "):
            title = line[2:]
            lead = "  Gas City    "
            chunks = wrap_text(title, width, text_width(lead), text_width(lead))
            out.append("")
            for i, chunk in enumerate(chunks):
                if i == 0:
                    out.append(
                        "  "
                        + paint(enabled, "1;38;5;81", "Gas City")
                        + paint(enabled, "38;5;245", "    " + chunk)
                    )
                else:
                    out.append(" " * text_width(lead) + paint(enabled, "38;5;245", chunk))
            rule = RULE[: max(0, min(len(RULE), width - 2))]
            out.append("  " + paint(enabled, "38;5;238", rule))
        elif line.startswith("## "):
            section = line[3:].rstrip(" \t")
            out.append("")
            out.append(
                "  "
                + ICON.get(section, "\u2022")
                + "  "
                + paint(enabled, "1;38;5;109", section)
            )
        elif re.match(r"^[-*] ", line):
            base = "38;5;203" if section in ("Blocked", "Needs you") else ""
            for i, chunk in enumerate(wrap_text(line[2:], width, 6, 6)):
                prefix = "    \u2022 " if i == 0 else "      "
                out.append(prefix + inline(enabled, chunk, base))
        elif line.strip() == "":
            out.append("")
        else:
            for chunk in wrap_text(line, width, 2, 2):
                out.append("  " + inline(enabled, chunk))
    out.append("")
    out.append("  " + paint(enabled, "38;5;240", footer))
    if hint:
        out.append("  " + paint(enabled, "38;5;240", hint))
    out.append("")
    return "\n".join(out)


def terminal_width() -> int:
    return shutil.get_terminal_size((80, 24)).columns


def view(body: str, enabled: bool, footer: str, hint: str) -> None:
    """Draw the report, redraw it on resize, and stay until q is pressed."""
    fd = sys.stdin.fileno()
    old = termios.tcgetattr(fd)
    resized = True
    previous = signal.getsignal(signal.SIGWINCH)

    def on_resize(signum, frame) -> None:
        nonlocal resized
        resized = True

    signal.signal(signal.SIGWINCH, on_resize)
    try:
        tty.setcbreak(fd)
        sys.stdout.write(f"{ESC}[?25l")
        sys.stdout.flush()
        while True:
            if resized:
                resized = False
                screen = render(body, enabled, footer, terminal_width(), hint)
                sys.stdout.write(f"{ESC}[2J{ESC}[H" + screen)
                sys.stdout.flush()
            ready, _, _ = select.select([fd], [], [], 0.2)
            if not ready:
                continue
            key = os.read(fd, 1)
            if not key or key in (b"q", b"Q"):
                break
    except KeyboardInterrupt:
        # Ctrl-C closes the view, same as q; the finally block restores the tty.
        pass
    finally:
        termios.tcsetattr(fd, termios.TCSADRAIN, old)
        signal.signal(signal.SIGWINCH, previous)
        sys.stdout.write(f"{ESC}[?25h")
        sys.stdout.flush()


# --- main --------------------------------------------------------------------


def main(argv: list[str]) -> int:
    try:
        args = parse_args(argv)
        if args.template:
            sys.stdout.write(read_template())
            return 0

        template = read_template()
        token = uuid.uuid4().hex[:8]
        subject = f"{SUBJECT_PREFIX} [{token}]"
        request = (
            "Please reply to this message with a status update.\n"
            "\n"
            "Fill in every section of the template below, then reply to this\n"
            "message with the filled-in Markdown as the body. I am waiting for\n"
            "it and will show it in my window.\n"
            "\n"
            + template
        )

        gc = Gc(find_gc(), args.city)
        show_spinner = args.spinner == "on" or (
            args.spinner == "auto" and sys.stderr.isatty()
        )
        spinner = (
            Spinner(
                sys.stderr,
                f"Messaging {args.to}...",
                None,
                color=not args.no_color,
            )
            if show_spinner
            else None
        )
        if spinner is not None:
            spinner.start()
        try:
            sent = mail_send(gc, args.to, subject, request, args.sender)
            sent_id = str(sent.get("id") or (sent.get("message") or {}).get("id"))
            if spinner is not None:
                spinner.set(
                    f"Waiting for a reply from {args.to}...",
                    args.timeout if args.timeout > 0 else None,
                )
            reply = wait_for_reply(gc, sent_id, args.to, token, args.timeout, args.poll)
        finally:
            if spinner is not None:
                spinner.stop()
        body = _CONTROLS.sub("", read_reply(gc, reply))
        if not body.strip():
            raise Fail("the status update is empty")

        footer = f"Status update from {args.to}."
        enabled = not args.no_color
        wait = not args.no_wait and sys.stdin.isatty() and sys.stdout.isatty()
        if wait:
            view(body, enabled, footer, "Press q to close.")
        else:
            sys.stdout.write(render(body, enabled, footer, terminal_width()))
        return 0
    except Fail as exc:
        print(f"status-update-v2: {exc}", file=sys.stderr)
        return exc.status


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
