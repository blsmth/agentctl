---
description: Read the tool-call audit trail, PR review verdicts and session grades (read-only)
---

Parse $ARGUMENTS and run `agentctl audit` as a Bash tool call. Every form is a read-only query.

Mapping:
- `log` → `agentctl audit log` (tool calls the hooks recorded; optionally `--all-projects`, `--window W`, `--agent A`, `--tool T`, `--failed`, `--denied`, `--since 24h`, `--limit N`, `--full`, `--json`)
- `verdicts` → `agentctl audit verdicts` (PR review verdicts; optionally `--since 30d`, `--json`)
- `report [target]` → `agentctl audit report [<target>]` (grades a session; optionally `--all --since 7d --agent A` for a leaderboard, `--narrate` for a written verdict)

Flags the user typed (`--all-projects`, `--window`, `--agent`, `--tool`, `--failed`, `--denied`, `--since`, `--limit`, `--full`, `--json`, `--all`, `--narrate`) pass through unchanged. Do not invent other flags.

Notes:
- `audit log --since` takes hours or minutes (`24h`, `90m`) or an RFC3339 timestamp only, not `7d`. The default `--limit` is 100, most recent first.
- Without `--all-projects` the log covers the current project only.
