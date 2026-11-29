# discovery

Print the Gas City commands the control center can run.

The output is one JSON record on stdout:

```json
{"ok":true,"commands":[{"id":"hello-world","title":"Hello World","description":"Print a greeting in a floating pane.","icon":"terminal","words":["hello-world"]}]}
```

A command appears here when its directory under `commands/` has both a `run.sh`
and a `ui.toml`. The `ui.toml` opts the command into the menu and can set
`title` and `icon`; everything else comes from `command.toml`.
