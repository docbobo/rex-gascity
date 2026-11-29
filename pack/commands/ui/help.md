Run a Gas City UI backend action for the Rex extension.

The Rex extension calls this command through the city's `rex` binding. The
arguments are the backend's own subwords, and every reply is JSON:

    gc <binding> ui protocol [--json]           # pack identity and UI protocols
    gc <binding> ui actions [--json]            # the action catalogue (static)
    gc <binding> ui whereami [--json]           # the city gc selected, and the pane
    gc <binding> ui run stop_city [--json]      # stop the selected city

`ui protocol` and `ui actions` are answered by the pack's binary alone: they
make no `gc` call. `whereami` reports the city `gc` selected (its `GC_CITY_PATH`
root and the name read from that root's `city.toml`) and the pane's directory
and uid. It resolves no city of its own.

`ui run stop_city` stops the selected city by delegating to core
`gc stop <city-root>`. It passes no `--force` and never prompts. Any nonzero
`gc stop` exit is reported as a failed action (exit 1) with `gc`'s own code in
`data.exit_code`; success reports the confirmed city as stopped.

Exit codes:

    0  the action succeeded
    1  the action failed; `error` says why
    2  usage error or unknown action
    3  more input is needed

Examples:

    gc rex ui protocol --json
    gc rex ui whereami --json
    gc rex ui run stop_city --json
