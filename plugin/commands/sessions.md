---
description: Search past sessions and report spend (read-only)
---

Parse $ARGUMENTS and run `agentctl sessions` or `agentctl cost` as a Bash tool call. Both are read-only queries.

Mapping:
- `search <q>` → `agentctl sessions search '<q>'` (single-quote the query; finds past sessions that mention it; optionally `--since`, `--agent`, `--project`, `--tool Bash`, `--include-output`, `--regex`, `--context N`, `--limit N`, `--json`; the default limit is 50)
- `cost` → `agentctl cost report` (optionally `--since 7d`, `--by agent|model|day|project|account`, `--sort cost`, `--top N`, `--json`)

Flags the user typed (`--since`, `--agent`, `--project`, `--tool`, `--include-output`, `--regex`, `--context`, `--limit`, `--json`, `--by`, `--sort`, `--top`) pass through unchanged. Do not invent other flags.
