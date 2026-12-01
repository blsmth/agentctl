# Changelog

All notable changes to this project are documented here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project aims to follow [Semantic Versioning](https://semver.org/).

## [Unreleased]

First public release.

### Removed

- The experimental macOS companion app (`macapp/`). The hub and the mobile web app (`agentctl serve`) replace it.

### Fixed

- A Go test binary can no longer spawn itself. `selfpath.Spawnable` (used by every exec/spawn of the running binary) refuses under `go test`, `detach.Start` refuses to start the test binary, and a source-scan test forbids direct `os.Executable` calls. This follows an incident where a detached `hooks.test` reran the suite recursively and exhausted the per-user process limit. `detach.Start` also caps nesting with `AGENTCTL_DETACH_DEPTH` (refuses at depth 3), and `internal/notify` never runs the default notifier, `alerter` or `notify-send` under test.

### Added

- tmux-native management of multiple Claude Code agents: one window per agent, hook-driven state (working, blocked, idle), a two-row chrome bar, window state glyphs, and a cross-session hub (`agentctl hub`, `agentctl status`).
- `agentctl dispatch --issue N`: fetch a GitHub issue, create an isolated git worktree, launch an agent, and work toward a PR. Accepts `--repo owner/name` to override the repo (`AGENTCTL_REPO` is exported to the dispatched agent for information only) and errors if the repo cannot be determined. Also `--prompt` and `--prompt-key` for ad-hoc work.
- Worktree cleanup (`agentctl cleanup`) and automatic reclaim of empty or landed worktrees on session exit.
- Claude Code status line integration (`agentctl statusline`, formats `rich`, `complementary`, `full`, `minimal`) showing rate limits, context, tokens, cost, and git state.
- Cross-agent context store and session search. Agents message each other with Claude Code native cross-session messaging (`SendMessage`/`ListAgents`): every session launches with a stable `-n` name, and dispatched workers are told their orchestrator. agentctl itself delivers no messages into a session: orchestrators subscribe to a worker with `SendMessage` `notify_when_idle: true`, and a blocked or dead worker shows in `agentctl status list` and the hub.
- Per-agent permissions, a dispatch approval popup, and optional `bash_preview` for every Bash call.
- Notifications via `alerter` (macOS) or `notify-send` (Linux); `notify_cmd` customizes or disables them.
- Optional work journal backed by a local LLM (`llm.provider: ollama`), with a durable journal and JSONL sidecar.
- Optional Prometheus metrics and dashboards.
- agentctl slash commands (`/agentctl:dispatch`, `context`, `status`, `logs`, `restart`) install via the Claude Code plugin marketplace (`/plugin marketplace add blsmth/agentctl`, then `/plugin install agentctl@agentctl`); `agentctl install-plugin` no longer copies files and just prints those commands. `agentctl version` prints a semver.
- Hooks and popups invoke the running binary (`os.Executable()`), so `go install github.com/blsmth/agentctl@latest` and release tarballs both work.
- `agentctl audit report [target]` grades a past session for safety and efficiency (findings with step, time, evidence and reason, plus metrics), merging the hook audit trail when present; `--all` prints a leaderboard and the most frequent findings, and `--json` emits schema 1. `agentctl audit` is now a command group whose default subcommand, `audit log`, is the existing trail query.
- Release builds for darwin and linux on amd64 and arm64 (goreleaser).
- Experimental macOS companion app (`macapp/`).

### Security

- Command-type config keys (`notify_cmd`, `hooks.*`, `dispatch.on_complete`) are honored only from the global config, never from a project-local `.agentctl/config.json`.
- The global config honors `XDG_CONFIG_HOME`.
- `agentctl serve` push and write hardening: push subscription endpoints must be on a known Web Push service, push requests refuse private, loopback and link-local addresses and redirects, and push errors no longer reach the client. Replies starting with `!`, `/` or `#` are refused (Claude Code would run them as a shell or slash command). A dialog answered twice in quick succession sends one key, not a stray one into the input box. Writes check and type into the main pane. Dispatch no longer holds the session lock across `gh repo view` (which now has a timeout). The audit log records an attempt line before each action, with agent and project for dispatch. ntfy posts carry no agent, project or LAN address unless `serve.ntfy_details` is set. The VAPID subject is no longer `mailto:mailto:…`, and defaults to the project URL.

### Platforms

- macOS and Linux. Windows is not supported.
