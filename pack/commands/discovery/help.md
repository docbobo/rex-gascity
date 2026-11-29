# discovery

Print the Gas City commands the control center can run.

The output is one JSON record on stdout:

```json
{"ok":true,"commands":[{"id":"hello-world","title":"Hello World","description":"Print a greeting in a floating pane.","icon":"terminal","words":["hello-world"]}]}
```

A command appears here when its directory under `commands/` has both a `run.sh`
and a `ui.toml`. The `ui.toml` opts the command into the menu and can set
`title`, `description` and `icon`. A missing title falls back to the directory
name; a missing description falls back to the `description` in `command.toml`.
A field that is present but is not a plain TOML string is not replaced by a
fallback.
