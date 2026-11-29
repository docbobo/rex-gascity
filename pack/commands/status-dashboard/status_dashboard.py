#!/usr/bin/env python3
"""Ask the mayor for a status update and show it in this window.

The command mails the mayor (or another recipient) one request: reply to this
message with a filled-in status update. It then polls that mail thread, takes
the first reply from the recipient, and renders the reply body in the same
look the Gas City UI's doctor report uses -- the look `status-update` puts in
its floating pane. Nothing is opened: the report is printed to stdout, in the
window the command was run from. A status update can span rigs backed by
different GitHub repositories, so every reference names its own: `owner/repo#123`
for a pull request (never a bare `#123`), `owner/repo@abcdef1` for a commit,
or a Markdown link such as `[#123 — title](https://…/pull/123)`. Each becomes
a clickable OSC 8 link on a terminal. A bare `#123` or commit hash is linked
only when `GC_STATUS_REPO_URL` names the repository, and stays text otherwise.
When stdout is redirected the references keep their text and drop the URL.

Run it as a Gas City pack command:

    gc <binding> status-dashboard [--to mayor] [--timeout SECONDS]
                                  [--poll SECONDS] [--city DIR]
                                  [--display text] [--spinner auto|on|off]
                                  [--no-wait] [--no-color]
    gc <binding> status-dashboard --template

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

While it works, it reports its state to the terminal with the Program Status
protocol (OSC 7501): `working` while it asks and waits, then `done` once the
report is ready, or `error` with the reason. Rex shows that as a spinner on
the tab and in the session picker, then a finished mark.

On a terminal the report stays up until `q` (or Ctrl-C) is pressed, with a
note at the bottom saying so. Resizing the window redraws it and reflows the
text to the new width. Pressing `r` sends another request and keeps the old
report on screen while the new reply is awaited. The viewer also names the
pane with OSC 0 (`Gas City — Status update`, plus the city's name when one is
given) and clears the title on exit. `--no-wait` prints it once and exits,
for scripts and pipes; a non-terminal stdout does the same.

The same file runs standalone for development:

    python3 pack/commands/status-dashboard/status_dashboard.py --timeout 30
"""

from __future__ import annotations

import argparse
import base64
import json
import os
import queue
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
APP = "status-dashboard"
SUBJECT_PREFIX = "Status update requested"

ICON = {
    "Summary": "\U0001f4cb",   # 📋
    "Done": "\u2705",          # ✅
    "In progress": "\U0001f504",  # 🔄
    "Pull requests": "\U0001f517",  # 🔗
    "Blocked": "\u26d4",       # ⛔
    "Needs you": "\U0001f64b",  # 🙋
    "Next": "\u23ed\ufe0f",    # ⏭️
}

# A section's name starts here: two spaces, the two-cell icon, two spaces.
# Paragraphs and bullets begin in the same column as that name.
BODY = 6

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
        prog="status-dashboard",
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
        alt = os.path.join(pack_dir, "commands", "status-dashboard", "template.md")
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

    def run(self, *args: str, check: bool = True, timeout: float | None = None) -> dict:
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
                timeout=timeout,
            )
        except subprocess.TimeoutExpired as exc:
            # A call still running at the reply deadline would otherwise keep
            # polling past it.
            raise Fail(f"gc {' '.join(args)} timed out after {timeout:g} seconds") from exc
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


def thread_messages(gc: Gc, sent_id: str, timeout: float | None = None) -> list[dict]:
    result = gc.run("mail", "thread", sent_id, "--json", check=False, timeout=timeout)
    messages = result.get("messages")
    return messages if isinstance(messages, list) else []


def inbox_messages(gc: Gc, timeout: float | None = None) -> list[dict]:
    result = gc.run("mail", "inbox", "--json", check=False, timeout=timeout)
    messages = result.get("messages")
    return messages if isinstance(messages, list) else []


def find_reply(
    gc: Gc,
    sent_id: str,
    recipient: str,
    token: str,
    timeout: float | None = None,
) -> dict | None:
    # The documented path: the recipient replies to the request, so the reply
    # shares its thread.
    for message in thread_messages(gc, sent_id, timeout):
        if message.get("id") == sent_id:
            continue
        if from_matches(str(message.get("from", "")), recipient):
            return message
    # The tolerant path: a fresh mail whose subject kept the request token.
    for message in inbox_messages(gc, timeout):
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
        if deadline is not None and now >= deadline:
            raise Fail(f"no reply from {recipient} within {timeout:g} seconds")
        if now >= next_poll:
            # A stalled poll gets only the reply time that is left, so it
            # cannot hold the deadline open.
            remaining = None if deadline is None else deadline - time.monotonic()
            message = find_reply(gc, sent_id, recipient, token, remaining)
            if message is not None:
                return message
            next_poll = time.monotonic() + poll
            now = time.monotonic()
        naptime = next_poll - time.monotonic()
        if deadline is not None:
            naptime = min(naptime, deadline - time.monotonic())
        time.sleep(max(0.01, min(0.1, naptime)))


# --- the report look (status-update's render_text) ---------------------------


def normalize_repo_url(raw: str) -> str:
    """Turn a git remote into an https base, or "" when it is not linkable."""
    raw = raw.strip()
    if not raw:
        return ""
    if raw.startswith("git@") and ":" in raw:
        host, _, path = raw[4:].partition(":")
        raw = f"https://{host}/{path}"
    elif raw.startswith("ssh://"):
        rest = raw[len("ssh://") :]
        if "@" in rest:
            rest = rest.split("@", 1)[1]
        host, _, path = rest.partition("/")
        raw = f"https://{host}/{path}"
    if raw.endswith(".git"):
        raw = raw[: -len(".git")]
    if not raw.startswith(("http://", "https://")):
        return ""
    return raw.rstrip("/")


def resolve_repo_url() -> str:
    """The repository that bare #123 and commit ids belong to, if any.

    A status update can span rigs backed by different GitHub repositories, so
    there is no default repository to guess: only GC_STATUS_REPO_URL declares
    one. Otherwise a bare reference stays text and the report must qualify it
    (`owner/repo#123`) or carry a Markdown link.
    """
    return normalize_repo_url(os.environ.get("GC_STATUS_REPO_URL", ""))


def paint(enabled: bool, code: str, text: str) -> str:
    if not enabled:
        return text
    return f"{ESC}[{code}m{text}{ESC}[0m"


def span(enabled: bool, base: str, code: str, text: str) -> str:
    if not enabled:
        return text
    out = f"{ESC}[{code}m{text}{ESC}[0m"
    if base:
        out += f"{ESC}[{base}m"
    return out


def inline(enabled: bool, line: str, base: str = "", links: bool = False, repo: str = "") -> str:
    """Render one Markdown line, linking [text](url), #123, and commit ids."""
    out: list[str] = []
    if base and enabled:
        out.append(f"{ESC}[{base}m")
    pos = 0
    for match in TOKEN_RE.finditer(line):
        if match.start() > pos:
            out.append(line[pos : match.start()])
        out.append(inline_token(enabled, base, links, repo, match))
        pos = match.end()
    out.append(line[pos:])
    if base and enabled:
        out.append(f"{ESC}[0m")
    return "".join(out)


def inline_token(enabled: bool, base: str, links: bool, repo: str, match) -> str:
    """Render the token a TOKEN_RE match found, with its link when it has one."""
    if match.group("repo_at") is not None:
        slug = match.group("repo_at")
        sha = match.group("sha_at")
        return link_or_text(
            enabled, base, f"{slug}@{sha}",
            f"https://github.com/{slug}/commit/{sha}", links,
        )
    if match.group(1) is not None:
        return span(enabled, base, "1", match.group(1))
    if match.group(2) is not None:
        return span(enabled, base, "38;5;81", match.group(2))
    if match.group(3) is not None:
        return link_or_text(enabled, base, match.group(3), match.group(4), links)
    if match.group(5) is not None:
        slug, number = match.group(5), match.group(6)
        return link_or_text(
            enabled, base, f"{slug}#{number}",
            f"https://github.com/{slug}/pull/{number}", links,
        )
    if match.group("hash") is not None:
        number = match.group("hash")
        target = f"{repo}/pull/{number}" if repo else ""
        return link_or_text(enabled, base, f"#{number}", target, links)
    sha = match.group("sha")
    # A plain number is not a commit id.
    target = f"{repo}/commit/{sha}" if repo and re.search("[a-f]", sha) else ""
    return link_or_text(enabled, base, sha, target, links)


def link_or_text(enabled: bool, base: str, text: str, url: str, links: bool) -> str:
    """A clickable OSC 8 link when `links` and `url` are set, else the text."""
    if not links or not url:
        return text
    shown = paint(enabled, "4;38;5;75", text)
    found = f"{ESC}]8;;{url}{ESC}\\{shown}{ESC}]8;;{ESC}\\"
    if base and enabled:
        found += f"{ESC}[{base}m"
    return found


# A styled span, a Markdown link, owner/repo#123, owner/repo@abc1234, #123,
# or a commit id.
TOKEN_RE = re.compile(
    r"\*\*([^*]+)\*\*"
    r"|`([^`]+)`"
    r"|\[([^\]]+)\]\(([^)\s]+)\)"
    r"|\b([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)#(\d+)\b"
    r"|(?P<repo_at>[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)@(?P<sha_at>[0-9a-f]{7,40})\b"
    r"|(?<![-A-Za-z0-9_./#])#(?P<hash>\d+)\b"
    r"|(?P<sha>[0-9a-f]{7,40})\b"
)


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
    elif atom.startswith("[") and "](" in atom and atom.endswith(")"):
        atom = atom[1 : atom.index("](")]
    return text_width(atom)


def atoms(text: str) -> list[tuple[str, bool]]:
    """Split a Markdown line into atoms and whether a space precedes each.

    Styled spans, references, and commit ids stay whole. Punctuation that
    touches a token (the `(` in `(#123,`) stays glued to it, so a wrap never
    separates them.
    """
    out: list[tuple[str, bool]] = []
    pending_space = False

    def add_plain(gap: str) -> None:
        nonlocal pending_space
        for chunk in re.split(r"(\s+)", gap):
            if not chunk:
                continue
            if chunk.isspace():
                pending_space = True
            else:
                out.append((chunk, pending_space))
                pending_space = False

    pos = 0
    for match in TOKEN_RE.finditer(text):
        add_plain(text[pos : match.start()])
        out.append((match.group(0), pending_space))
        pending_space = False
        pos = match.end()
    add_plain(text[pos:])
    return out


def wrap_text(text: str, width: int, first: int, cont: int) -> list[str]:
    """Wrap plain Markdown text to `width`, indenting by `first` or `cont`."""
    out: list[str] = []
    current = ""
    used = 0
    for atom, lead in atoms(text):
        while True:
            limit = max(1, width - (first if not out else cont))
            if current and lead and used + 1 + atom_width(atom) > limit:
                # The line is full: flush it, then treat `atom` as the start of
                # the next one, so a long word after the wrap is still split.
                out.append(current)
                current = ""
                used = 0
                lead = False
                continue
            if current or TOKEN_RE.search(atom) or atom_width(atom) <= limit:
                break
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
            if not atom:
                break
        if not atom:
            continue
        size = atom_width(atom)
        sep = 1 if (lead and current) else 0
        current += (" " if sep else "") + atom
        used += sep + size
    if current:
        out.append(current)
    return out or [""]


def render(
    body: str,
    enabled: bool,
    footer: str,
    width: int = 80,
    hint: str | None = None,
    links: bool = False,
    repo: str = "",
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
            for i, chunk in enumerate(wrap_text(line[2:], width, BODY + 2, BODY + 2)):
                prefix = " " * BODY + "\u2022 " if i == 0 else " " * (BODY + 2)
                out.append(prefix + inline(enabled, chunk, base, links, repo))
        elif line.strip() == "":
            out.append("")
        else:
            for chunk in wrap_text(line, width, BODY, BODY):
                out.append(" " * BODY + inline(enabled, chunk, links=links, repo=repo))
    out.append("")
    out.append("  " + paint(enabled, "38;5;240", footer))
    if hint:
        out.append("  " + paint(enabled, "38;5;240", hint))
    out.append("")
    return "\n".join(out)


def status_stream():
    """The terminal the OSC 7501 reports go to, or None when there is none."""
    for stream in (sys.stderr, sys.stdout):
        try:
            if stream.isatty():
                return stream
        except (AttributeError, ValueError):
            continue
    return None


def report_status(stream, state: str, message: str) -> None:
    """Tell the terminal what this program is doing (Program Status, OSC 7501).

    Rex shows `working` as a spinner on the tab and in the session picker, and
    `done`/`error` as a finished or failed mark. Every report replaces the
    record, so `app` and the message go out every time.
    """
    if stream is None:
        return
    encoded = base64.b64encode(message.encode("utf-8")).decode("ascii").rstrip("=")
    stream.write(f"{ESC}]7501;state={state}:app={APP}:msg={encoded}{ESC}\\")
    stream.flush()


def terminal_width() -> int:
    return shutil.get_terminal_size((80, 24)).columns


def view(
    gc: Gc,
    args,
    body: str,
    enabled: bool,
    footer: str,
    hint: str,
    repo: str = "",
    stream=None,
) -> None:
    """Draw the report, keep it up, and ask again on r until q is pressed.

    Pressing r sends a fresh request and waits for its reply. The report
    already on screen stays there while that wait runs; only the status line
    below it moves. A resize redraws and reflows the report at any time.
    """
    fd = sys.stdin.fileno()
    old = termios.tcgetattr(fd)
    resized = True
    previous = signal.getsignal(signal.SIGWINCH)
    results: queue.Queue[tuple[str, str]] = queue.Queue()
    lock = threading.Lock()
    phase = {"label": "", "since": 0.0, "limit": None}
    state = {"waiting": False, "error": "", "closed": False}
    frame = 0

    def on_resize(signum, frame) -> None:
        nonlocal resized
        resized = True

    def draw_report() -> None:
        screen = render(
            body, enabled, footer, terminal_width(), hint,
            links=sys.stdout.isatty(), repo=repo,
        )
        sys.stdout.write(f"{ESC}[2J{ESC}[H" + screen)
        sys.stdout.flush()

    def status_text() -> str:
        nonlocal frame
        with lock:
            label = phase["label"]
            limit = phase["limit"]
            elapsed = time.monotonic() - phase["since"]
        timer = format_elapsed(elapsed)
        if limit is not None:
            timer += " / " + format_elapsed(limit)
        glyph = SPINNER_FRAMES[frame % len(SPINNER_FRAMES)]
        frame += 1
        return (
            paint(enabled, "1;38;5;81", glyph)
            + " "
            + paint(enabled, "38;5;245", label)
            + "  "
            + paint(enabled, "38;5;240", timer)
        )

    def draw_status() -> None:
        if state["waiting"]:
            line = status_text()
        elif state["error"]:
            line = paint(enabled, "38;5;203", "\u2717 " + state["error"])
        else:
            return
        sys.stdout.write("\r" + line + f"{ESC}[K")
        sys.stdout.flush()

    def mark_waiting() -> None:
        # The view may already be gone: a report after cleanup would leave Rex
        # showing `working` for a window that no longer exists.
        with lock:
            if state["closed"]:
                return
            phase["label"] = f"Waiting for a reply from {args.to}..."
            phase["since"] = time.monotonic()
            phase["limit"] = args.timeout if args.timeout > 0 else None
        report_status(stream, "working", f"Waiting for {args.to}'s status update")

    def worker() -> None:
        try:
            results.put(("body", ask(gc, args, on_wait=mark_waiting)))
        except Fail as exc:
            results.put(("error", str(exc)))
        except Exception as exc:  # noqa: BLE001 - surfaced in the status line
            results.put(("error", str(exc) or exc.__class__.__name__))

    def start_request() -> None:
        state["waiting"] = True
        state["error"] = ""
        report_status(stream, "working", f"Asking {args.to} for a status update")
        with lock:
            phase["label"] = f"Messaging {args.to}..."
            phase["since"] = time.monotonic()
            phase["limit"] = None
        threading.Thread(target=worker, daemon=True).start()

    signal.signal(signal.SIGWINCH, on_resize)
    try:
        tty.setcbreak(fd)
        sys.stdout.write(f"{ESC}[?25l")
        sys.stdout.flush()
        draw_report()
        while True:
            if resized:
                resized = False
                draw_report()
                draw_status()
            if state["waiting"]:
                draw_status()
            item = None
            try:
                item = results.get_nowait()
            except queue.Empty:
                item = None  # the request in flight has not finished yet
            if item is not None:
                kind, payload = item
                state["waiting"] = False
                if kind == "body":
                    state["error"] = ""
                    body = payload
                    report_status(stream, "done", footer)
                    draw_report()
                else:
                    state["error"] = payload
                    report_status(stream, "error", payload)
                    draw_status()
            ready, _, _ = select.select([fd], [], [], 0.1)
            if not ready:
                continue
            key = os.read(fd, 1)
            if not key or key in (b"q", b"Q"):
                break
            if key in (b"r", b"R") and not state["waiting"]:
                start_request()
                draw_status()
    except KeyboardInterrupt:
        # Ctrl-C closes the view, same as q; the finally block restores the tty.
        return
    finally:
        with lock:
            state["closed"] = True
            waiting = state["waiting"]
        # A refresh the window leaves still in flight is cancelled: without a
        # report, Rex keeps the tab marked `working` after the view is gone.
        if waiting:
            report_status(stream, "idle", "Status update cancelled")
        if waiting or state["error"]:
            sys.stdout.write("\r" + f"{ESC}[K")
        termios.tcsetattr(fd, termios.TCSADRAIN, old)
        signal.signal(signal.SIGWINCH, previous)
        sys.stdout.write(f"{ESC}[?25h")
        sys.stdout.flush()


def build_request() -> tuple[str, str, str]:
    template = read_template()
    token = uuid.uuid4().hex[:8]
    subject = f"{SUBJECT_PREFIX} [{token}]"
    request = (
        "Please reply to this message with a status update.\n"
        "\n"
        "Fill in every section of the template below, then reply to this\n"
        "message with the filled-in Markdown as the body. The update can cover\n"
        "rigs backed by different GitHub repositories, so write every pull\n"
        "request as owner/repo#123 (never a bare #123) and every commit as\n"
        "owner/repo@abcdef1. A Markdown link such as\n"
        "[#123](https://.../pull/123) works too. I am waiting for it and will\n"
        "show it in my window.\n"
        "\n"
        + template
    )
    return subject, request, token


def ask(gc: Gc, args, spinner: Spinner | None = None, on_wait=None) -> str:
    """Send one request, wait for its reply, and return the rendered body."""
    subject, request, token = build_request()
    if spinner is not None:
        spinner.start()
    try:
        sent = mail_send(gc, args.to, subject, request, args.sender)
        sent_id = str(sent.get("id") or (sent.get("message") or {}).get("id"))
        if on_wait is not None:
            on_wait()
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
    return body


# --- main --------------------------------------------------------------------


def report_title(args) -> str:
    """The pane title while the viewer runs: Gas City plus the city's name."""
    title = "Gas City — Status update"
    city = (args.city or "").rstrip("/")
    name = os.path.basename(city) if city else ""
    return f"{title} — {name}" if name else title


def set_title(text: str) -> None:
    """Set the pane's icon name and title (OSC 0) for the viewer's lifetime.

    The terminal names its tab or pane header from this unless the client is
    set to prefer generated titles. Control characters are dropped so a city
    name cannot break the sequence.
    """
    label = "".join(ch for ch in text if ch >= " " and ch != "\x7f")
    sys.stdout.write(f"{ESC}]0;{label}{ESC}\\")
    sys.stdout.flush()


def clear_title() -> None:
    """Clear the OSC 0 title so the client falls back to its own name."""
    sys.stdout.write(f"{ESC}]0;{ESC}\\")
    sys.stdout.flush()


def main(argv: list[str]) -> int:
    stream = None
    titled = False
    try:
        args = parse_args(argv)
        if args.template:
            sys.stdout.write(read_template())
            return 0

        wait = not args.no_wait and sys.stdin.isatty() and sys.stdout.isatty()
        if wait:
            set_title(report_title(args))
            titled = True

        stream = status_stream()
        report_status(stream, "working", f"Asking {args.to} for a status update")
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
        body = ask(
            gc,
            args,
            spinner,
            on_wait=lambda: report_status(
                stream, "working", f"Waiting for {args.to}'s status update"
            ),
        )

        footer = f"Status update from {args.to}."
        report_status(stream, "done", footer)
        enabled = not args.no_color
        repo = resolve_repo_url()
        if wait:
            view(
                gc,
                args,
                body,
                enabled,
                footer,
                "Press r to ask again, q to close.",
                repo,
                stream,
            )
        else:
            sys.stdout.write(
                render(
                    body,
                    enabled,
                    footer,
                    terminal_width(),
                    links=enabled and sys.stdout.isatty(),
                    repo=repo,
                )
            )
        return 0
    except Fail as exc:
        report_status(stream, "error", str(exc))
        print(f"status-dashboard: {exc}", file=sys.stderr)
        return exc.status
    except KeyboardInterrupt:
        report_status(stream, "idle", "Status update interrupted")
        return 130
    finally:
        if titled:
            clear_title()


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
