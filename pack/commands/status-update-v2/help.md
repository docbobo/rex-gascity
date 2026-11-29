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

When stdin and stdout are a terminal, the command draws the report, redraws
and reflows it to the new width whenever the window is resized, and keeps
running until `q` (or Ctrl-C) is pressed. The last line says so. `--no-wait`
prints the report once and exits, for scripts and pipes; a non-terminal
stdout does the same.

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
