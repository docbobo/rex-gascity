Ask the mayor for a status update, wait for the reply, and show it in the
window the command was run from.

Usage:

    gc <binding> status-update-v2 [--to WHO] [--timeout SECONDS]
                                  [--poll SECONDS] [--city DIR]
                                  [--from IDENTITY] [--display text]
                                  [--spinner auto|on|off] [--no-wait]
                                  [--no-color]
    gc <binding> status-update-v2 --template

The command mails the recipient one request: reply to this message with a
filled-in status update. The request carries the Markdown template, so the
recipient needs no other command. The command then polls the mail thread for
the first reply from the recipient and prints it once it arrives. A reply sent
fresh (instead of via `gc mail reply`) is found in the inbox when its subject
keeps the request's token.

The reply is rendered in the look the Gas City UI's doctor report uses, the
same look `status-update` puts in its floating pane. Nothing is opened: the
report goes to stdout, so it stays in this window. The reply is marked read.

A status update can span rigs backed by different GitHub repositories, so
every reference names its own: a pull request as `owner/repo#123` (never a
bare `#123`), a commit as `owner/repo@abcdef1`. Both, and a Markdown link
such as `[#123 — title](https://…/pull/123)`, become clickable links (OSC 8)
in the viewer. A bare `#123` or commit hash has no repository; it is linked
only when `GC_STATUS_REPO_URL` names one, and stays text otherwise. When
stdout is not a terminal, links keep their text and drop the URL.

While it works, the command also reports its state to the terminal with the
Program Status protocol (OSC 7501): `working` while it asks and waits, then
`done` with the report ready, or `error` with the reason. Rex shows that as a
spinner on the tab and in the session picker, then a finished mark.

When stdin and stdout are a terminal, the command draws the report, redraws
and reflows it to the new width whenever the window is resized, and keeps
running until `q` (or Ctrl-C) is pressed. The last line says so. Pressing `r`
sends another request to the recipient: the report stays on screen while the
new reply is awaited, with a spinner and timer under it, and is replaced when
the reply arrives. While the viewer runs it sets the pane's icon name and
title (OSC 0) to `Gas City — Status update`, adding the city's name when
`--city` names one, and clears the title on exit. The client uses that title
unless it is set to prefer generated titles. `--no-wait` prints the report
once and exits, for scripts and pipes; a non-terminal stdout does the same.

--template        Print the Markdown template to fill in, then exit.
--to WHO          The recipient to ask. Default: mayor.
--from IDENTITY   The sender identity to mail as. Default: gc's own sender
                  ($GC_SESSION_ID, $GC_ALIAS, $GC_AGENT, or human).
--timeout SECONDS Seconds to wait for the reply. Default: 300. 0 waits
                  without a deadline.
--poll SECONDS    Seconds between mail checks. Default: 2.
--city DIR        Run gc against this city instead of discovering it from
                  the current directory.
--display MODE    How to show the update. Only `text` exists today.
--spinner MODE    Show a colored spinner and timer on stderr. It first says
                  it is messaging the recipient, then shows the wait with an
                  elapsed/limit timer. auto = only when stderr is a terminal
                  (default); on = also when redirected; off = never. stdout
                  stays clean.
--no-wait         Print the report and exit instead of waiting for `q`.
--no-color        Print the report and the spinner without ANSI colors.

Example:

    gc rex status-update-v2 --timeout 120

Exit status: 0 when the report printed, 1 for a failed request, a timeout, an
empty update, or an unknown display, 2 for a usage error, and 127 when gc or
python3 is missing.

If gc fails, the command returns 1 and prints gc's own stderr.
