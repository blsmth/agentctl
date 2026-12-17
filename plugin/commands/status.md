---
description: Show agent status across every agentctl session (list, peek, log, whoami)
---

Parse $ARGUMENTS and run `agentctl status` as a Bash tool call. It is a read-only query against every live session (it reads tmux and the per-window state, so it works with the monitor off).

Mapping:
- No arguments → `agentctl status`
- `blocked` → `agentctl status --blocked`
- `working`, `idle`, `done` → `agentctl status --state <word>`
- `verify` → `agentctl status --verify` (captures each pane and flags any that contradict the recorded state)
- `json` → add `--json` to whichever form is selected
- `peek <ref>` → `agentctl status peek <ref>` (optionally `--lines <N>`, the last N lines, default 40; a side-pane `%P` shows that pane)
- `log <ref>` → `agentctl status log <ref>` (optionally `--last <N>`, `--since <dur>`, `--errors`, `--full`, `--json`); works for a closed session's handle too
- `whoami` → `agentctl status whoami`
- A window reference → `agentctl status list <ref>` for the detail view. `<ref>` is `@275`, `275`, a pane (`%1280`, `@275.%1280`), a handle, an agent window name, a Claude Code session name or a ListAgents name or location (`name [ref]`, `session:@275.%1280`)
- `--session <name>` limits the list to sessions matching that name or project

Flags the user typed (`--json`, `--state`, `--blocked`, `--verify`, `--session`, `--lines`, `--last`, `--since`, `--errors`, `--full`) pass through unchanged. Several words may combine, e.g. `blocked json` → `agentctl status --blocked --json`.

Notes:
- `PARENT` is blank for windows that were not dispatched.
- `whoami` must be run inside a tmux window.
