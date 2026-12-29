# Glossary

Domain terms for the Rex runtime provider. Use these words exactly; the
"Avoid" column lists aliases that drift.

## Mapping and identity

| Term | Definition | Avoid | Source |
| --- | --- | --- | --- |
| **City** | One gc deployment. Maps to one Rex session. | workspace | ADR-0013 |
| **Rig** | A group of agents in a city. By default its agents share one **Tab**. | project, group | ADR-0013 |
| **Tab** | A Rex tab holding the panes of one or more agents in a city. | group, window | ADR-0013, ADR-0053 |
| **Tab rule** | An ordered rule that picks the **Tab** for an agent when its pane is created. | group rule, placement policy | ADR-0053 |
| **Agent** | One gc worker process. Maps to one Rex pane. | worker, bot | ADR-0013 |
| **Session name** | gc's name for an agent session; the key the provider records under. | id, handle | `provider/internal/provider/sessionname.go` |
| **Binding** | The stored record tying a session name to its Rex session, tab and pane. | mapping, link | `provider/internal/provider/binding.go`, ADR-0024 |
| **Binding table** | The one store of bindings and their metadata; listing and clearing are required capabilities. | registry | ADR-0024 |
| **Incarnation** | One launch of a session name. A restart is a new incarnation under the same name. | instance, run | `provider/internal/provider/retire.go` |
| **Alias** | A second session name that resolves to the same binding. | nickname | `provider/internal/provider/binding.go` |

## Labels

| Term | Definition | Avoid | Source |
| --- | --- | --- | --- |
| **Rex label** | The visible name on a Rex session, tab or pane. The provider uses it to find its own objects again. | title, tag | `provider/internal/provider/label.go` |
| **Kind tag** | The bracketed prefix that marks what a label names, such as `[rig]`. | type marker | ADR-0022 |
| **Town tab** | The tab for agents that no **Tab rule** before the last one claims. By default it is labelled with the **City** name and placed first. | home tab, town pin | ADR-0053 |

## Delivery

| Term | Definition | Avoid | Source |
| --- | --- | --- | --- |
| **Nudge** | Typing a message into an agent's pane and submitting it. | send, poke | `provider/internal/provider/nudge.go` |
| **Startup seed** | The first message `start` delivers to a new agent. | initial prompt | ADR-0021 |
| **Delivery ladder** | The shared sequence: write, submit, confirm, then back off and resend if unconfirmed. | retry loop | `provider/internal/provider/pane_delivery.go` |
| **Gate** | A check before input reaches the pane that can stop delivery before anything is typed. | guard, filter | `provider/internal/provider/pane_delivery.go` |
| **Startup dialog** | A TUI prompt, such as a trust prompt, that owns input during startup. | modal, popup | ADR-0021 |
| **Dialog sighting** | The first poll that matches a startup dialog. | — | ADR-0021 |
| **Clear window** | The bounded wait after a sighting for the dialog to clear. | timeout | ADR-0021 |
| **Hard stop** | The deadline after which `start` stops waiting for a dialog to clear. | timeout | ADR-0021 |
| **Withheld** | The seed was not delivered because typing was unsafe. `start` still exits 0. | dropped, skipped | ADR-0021 |
| **Seed echo** | Seed text already on screen that a dialog check could mistake for a dialog. | — | `provider/internal/provider/nudge_delivery.go` |
| **Composer draft** | Unsent text a human typed into an attached pane's input line. | buffer, input line | ADR-0025 |
| **Attached pane** | A pane visible to a person through a Rex client. The provider can also treat a pane as attached when it cannot rule out that someone is watching. | focused pane | `provider/internal/provider/attach.go` |
| **Secret input** | The pane is reading a password or token; nothing may be typed. | password mode | `provider/internal/provider/inputmode.go` |
| **Busy** | The outcome when a nudge is refused by a gate for a working or blocked pane, or for an attached pane with a composer draft. An immediate nudge bypasses the working/blocked gate. gc refunds the input reservation and retries. | rejected | `provider/internal/provider/nudge.go` |
| **Late turn** | An agent turn that started after the confirmation window. It is not a delivery failure. | — | `provider/internal/provider/pane_delivery.go` |

## Pane state

| Term | Definition | Avoid | Source |
| --- | --- | --- | --- |
| **Box state** | The state `Observe` answers for a pane, such as running or exited. | pane status | ADR-0023 |
| **Agent root** | The pane's foreground process, reported as the agent PID. | main pid | ADR-0016, ADR-0023 |
| **Unknown** | The liveness answer when a read fails. Never `dead`. | — | ADR-0002 |
| **Program status** | The state the app in the pane reports about itself, such as idle or working. | app state | `provider/internal/provider/programstatus.go` |

## Lifecycle

| Term | Definition | Avoid | Source |
| --- | --- | --- | --- |
| **Retire** | Ending a name's incarnation using a named preset. | kill, teardown | ADR-0003 |
| **Reap** | Cleaning up panes an earlier incarnation left behind. | gc, prune | `provider/internal/provider/reap.go` |
| **Survivors** | The panes an earlier incarnation left behind, which a reap removes. | leftovers | `provider/internal/provider/reap.go` |
| **Welded start** | `start` provisions and launches in one op; there is no separate `provision` or `exec`. | — | ADR-0009 |
| **Overlay** | A patched copy of a file someone else owns, staged over the managed file. Changes need approval. | patch, override | root `AGENTS.md` |
