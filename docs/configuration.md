# Configuration

agentctl reads JSON config from two places and merges them on every monitor tick (there is no watcher; edits take effect within about 500ms):

| Layer | Path | Purpose |
|---|---|---|
| Global | `$XDG_CONFIG_HOME/agentctl/config.json` (default `~/.config/agentctl/config.json`) | Your personal defaults. The only layer allowed to define commands. |
| Project-local | `.agentctl/config.json` in the project root | Per-project overrides. `.agentctl/` writes its own `.gitignore`, so this file is not committed unless you move it. |

Both files are optional. Every key is optional.

## Where agentctl stores files

agentctl follows the XDG base directory spec and splits user-level files by role:

| Role | Location | Contents |
|---|---|---|
| Config | `$XDG_CONFIG_HOME/agentctl` (default `~/.config/agentctl`) | `config.json`, `schedules.json` (`agentctl cron` jobs), user-authored `themes/*.json`, `brands/<name>/` (artifact brand profiles written by hand; see [Branding](design/artifacts.md#branding-client-ready-pages)) |
| Data | `$XDG_DATA_HOME/agentctl` (default `~/.local/share/agentctl`) | `context/` (context store), `journal/` (work journal) |
| State | `$XDG_STATE_HOME/agentctl` (default `~/.local/state/agentctl`) | `registry/` (live sessions), `ratelimits.json`, `hub/` (hub session working directory), `serve/` (`agentctl serve` certificates, devices, log; `serve/hosts/` holds [remote host](#remote-hosts) credentials), `cron/` (`agentctl cron` tick lock, state, run history, log), `titles/` (hourly request cap for short row titles), `pricing/` (machine-wide model price cache), `llm-usage/` (ledger of agentctl's own background LLM calls), `closed/` (ledger of closed agent windows behind `status list --closed` and the hub's Closed section), `hosts/` (each paired [remote host](#remote-rows-in-the-hub-and-status)'s cached fleet) |

A relative `XDG_*` value is invalid per the spec and is ignored. `AGENTCTL_REGISTRY_DIR` still overrides the registry location.

Earlier versions kept everything in the config directory. On first use, agentctl moves each of `context/`, `journal/`, `registry/`, `ratelimits.json`, and `hub/` to its new home automatically (only when the new path does not already exist). If a move fails, for example across filesystems, agentctl logs it and keeps using the old location. New directories are created with mode 0700.

## Layering

The project-local file is overlaid on the global one field by field: a non-empty/non-null project value wins, otherwise the global value is used. Exceptions:

- `agents` merges per agent name; a project entry for `go-engineer` replaces the whole global `go-engineer` entry (no deep merge inside one agent).
- `models.overrides` merges per model key.
- `hooks` replaces the global map entirely when the project sets any hooks.
- Booleans that default to `true` (`open_pr_in_browser`, `auto_reclaim_worktree`, `monitor`) are tri-state: an explicit `false` in the project file survives the merge.
- Guards a project may only tighten: `bash_preview` (on, never off), `dispatch_approval` (stricter only), `monitor` (off, never on), and per-agent `cross_context` (off only) and `blocked_commands`/`blocked_patterns` (add entries only).

The **Scope** column below says which layer a key is read from: `project` keys may be overridden by `.agentctl/config.json`; `global` keys are read only from the global file, and a project value is ignored (most with a log warning).

### Command keys are global-only

Keys that make agentctl run a shell command are honored **only from the global config**. They are ignored if they appear in a project-local `.agentctl/config.json`:

- `notify_cmd`
- `hooks.*` (and per-agent `agents.<name>.hooks`)
- `dispatch.on_complete` (and per-agent `dispatch.on_complete`)
- `artifacts.pdf_browser` (a browser binary agentctl executes; see [artifacts](#artifacts))

`backends`, `titles`, `accounts`, `default_account`, `account_rules`, `agents.<name>.account`, `agents.<name>.harness` and `dispatch_approval_projects` are global-only for the same reason: they decide where prompts go, which login pays for them, and (for `harness`) which approval layer an agent runs under.

Rationale: a project-local file can arrive with a cloned repository. Executing commands named by an untrusted repo would be remote code execution. See [SECURITY.md](../SECURITY.md).

## Dispatch branch names

Dispatch branches are pushed and become PR head refs, so a repo can name them like a person would. Set the templates in the repo's own `.agentctl/config.json` (or globally):

```json
{
  "dispatch": {
    "branch_template": "feature/{repo}-{issue}",
    "adhoc_branch_template": "feature/{repo}-{slug}"
  }
}
```

Placeholders: `{agent}` (the agent name), `{repo}` (the repository directory's name), `{issue}` (the issue number), `{title}` (the issue title as a short slug, see below), `{slug}` (8 hex characters, new for each launch). `{agent}` and `{repo}` are reduced to letters, digits, `.`, `_` and `-`. Any other `{...}` is an error that fails the dispatch.

- The template is read from the **target** repository (`--dir`, or the dispatching window's repo), its `.agentctl/config.json` over the global config, not from the dispatching session's project.
- An issue launch uses `branch_template`. A ticketless launch uses `adhoc_branch_template`, else `branch_template` with `{issue}` rendered as `{slug}` (never `feature/repo-0` or `feature/repo-`).
- `{title}` is the issue title slugified: a leading `feat:`/`fix(scope):`/`[tag]` prefix and the words a, an, the, to, for, of, and, in, on, with are dropped, the rest is lowercased ASCII (accents folded, other non-ASCII dropped) joined by `-`, and cut to at most 40 characters at a word boundary. `feature/{title}-{issue}` turns issue 214 "Upgrade VPC module to v6 (clear aws_region.name deprecations)" into `feature/upgrade-vpc-module-v6-clear-aws-region-214`. A ticketless launch, or a title with nothing usable (only punctuation, emoji or non-Latin text), renders `{title}` as the `{slug}`; when `{issue}` fell back too, the slug appears once (`feature/<slug>`). Duplicate-dispatch detection matches any `{title}` text, since the title may have been edited. Use `--branch` for a name the title cannot give.
- The rendered name must be a valid branch name made of letters, digits, `.`, `_`, `/` and `-`; anything else fails the dispatch.
- A templated name must be new: if the branch exists locally or on origin, or the launch's worktree directory already exists, the dispatch fails rather than reusing it. A template without `{issue}` or `{slug}` (e.g. `feature/{repo}`) therefore allows one live launch at a time. The built-in names keep today's behavior (re-dispatching an issue reuses its worktree).
- `agentctl dispatch --branch <name>` overrides the template for one launch, with the same checks.
- PR reviews (`--review-pr`) keep `agent/<agent>/review-pr-<N>-<id>`: they are never pushed. Cron jobs keep `cron/<job>-<time>`.
- Only the branch changes: worktree directories stay `.worktrees/agent-<agent>-<issue-N|adhoc-id>/`.

## Top-level keys

| Key | Type | Default | Scope | Description |
|---|---|---|---|---|
| `notify_cmd` | string | platform default | global | Desktop-notification command template. See [Notifications](#notifications). |
| `open_pr_in_browser` | bool | `true` | project | Open a dispatched agent's PR in the browser (`gh pr view --web`) when it finishes. Runs from the Stop hook's detached `dispatch-complete`, not the monitor; each PR opens once, deduped across processes by marker files in `<runtimeDir>/opened-prs/`. |
| `monitor` | bool | `true` | project (off only) | Kill switch for the per-project monitor. When `false`, session start and the hook watchdog do not start or replace a monitor and `agentctl health` says "monitor disabled". A running monitor is not killed; the next relaunch just does not start one. Everything works without it; only the optional token enrichment from `state.json` stops. Global-only in the enabling direction: a project-local `"monitor": false` switches it off for that project, but a project can never switch it back on. |
| `close_children` | bool | `true` | global | When an agent window closes (any way: kill popup, `agentctl kill`, the hub or phone close, `/exit`, sweep, closing the tmux window by hand), also close the live windows it dispatched, and theirs recursively, in any project session. Children are matched on both `spawned_by` and `spawned_by_session`; cron, phone-launched and other detached windows are never closed this way. Nothing cascades when the whole session goes away (session kill, relaunch, restart, tmux server death) or the window was saved for a restore. Closing a window never deletes its worktree. `false` leaves dispatched windows running. Global config only. |
| `chrome_bar` | bool | `false` | global | Dock the two-row chrome bar (keybind hints and agent tabs) at the bottom of every project window. When `false` (the default) no window gets one and the native tmux status line is on instead, showing the session name and one tab per window (window names carry the state glyphs; click a tab to switch). Read whenever a bar would be created, so new windows follow a change at once; run `agentctl apply-config` to switch existing windows (off kills their chrome bar panes, on launches bars where one is missing). In a live session started before this key existed, the first new window without a bar also turns the status line on; existing windows keep their bars until `apply-config`. The hub, mobile view and hub viewer sessions keep their status line off either way. Global config only. |
| `pane_menu` | bool | `true` | global | Bind the right-click pane menu (`Split right`, `Split below`, `Zoom pane`, `Close pane`; see [keybindings](keybindings.md#mouse)). When `false`, agentctl leaves tmux's `MouseDown3Pane` binding alone, and `agentctl apply-config` puts back tmux's stock binding if agentctl's menu was bound earlier (a binding of your own is left as it is). Key bindings are shared by every session on the tmux server, so this is global config only. |
| `hub_chrome` | bool | `false` | global | Show each agent's chrome bar (with `chrome_bar` on) inside the hub's live pane. When `false` the hub zooms the viewed window's main pane, which hides the bar there (the hub list already shows every agent), except in a window with a pane split off the agent (the right-click pane menu), which is shown whole so the split stays visible; the zoom is undone when the hub moves to another row, closes, or you switch to the project session. Project sessions attached directly always show the bar. The hub key `c` toggles it for the running hub. Global config only. |
| `bash_preview` | bool | `false` | project (tighten only) | Show the human approval popup before **every** Bash tool call, not just `agentctl dispatch` and `agentctl cron add/resume/run --force`. See [bash_preview](#bash_preview). |
| `dispatch_approval` | string | `non-review` | project (tighten only) | Which `agentctl dispatch` commands need the approval popup: `all`, `non-review` (all except PR review dispatches), or `off`. Global-only in the loosening direction. See [dispatch_approval](#dispatch_approval). |
| `dispatch_approval_projects` | object | none | global | Per-project `dispatch_approval`: project root (absolute or `~/`) to `all`, `non-review` or `off`. See [Per-project overrides](#per-project-overrides). |
| `pr_review` | string | `always` | project | Whether orchestrators send every PR to a dispatched reviewer: `always`, `optional` (their call, by size and risk) or `off`. Project config may override it. See [pr_review](#pr_review). |
| `statusline_mobile_format` | string | `mobile` | project | Statusline format used while the phone web app has a live terminal or the window detail screen open on the window and no laptop tmux client is looking at it. Same values as `statusline_format`; unknown values fall back to `mobile`. Set it equal to `statusline_format` to disable the switch. See [statusline_format and statusline_align](#statusline_format-and-statusline_align). |
| `statusline_format` | string | `rich` | project | What `agentctl statusline` prints: `rich`, `complementary`, `full`, `mobile`, or `minimal`. Unknown values fall back to `rich`. |
| `statusline_align` | string | `left` | project | `left` or `right`. Right-aligns the `rich` format's lines. Unknown values fall back to `left`. |
| `work_journal` | bool | `false` | project | Journal a session summary on session end for all agents (needs `llm.provider`). Per-agent values can also enable it. |
| `llm` | object | disabled | global | Local model provider for the work journal. See [llm](#llm). |
| `titles` | object | on with a `nous` backend | global | Short AI row titles in the hub and the phone app, generated through a Nous Portal backend. Global-only. See [titles](#titles). |
| `default_agent` | string | none | project (checked) | Agent launched by the quick-launch keybinding (prefix+`A`, `agentctl launch` with no name), and the agent the phone's Dispatch sheet preselects; `agentctl init` offers to set it. Unset, quick-launch reports that no default is configured. A project-local value overrides the global one only when it passes the safety checks in [permissions.md](permissions.md) (otherwise the global value is used, with a warning); ignored with a warning if it is not a discovered agent. |
| `theme` | string | `catppuccin-mocha` | project | Color theme name. Every colour in a user theme (`themes/*.json`) must be `#rgb`, `#rrggbb`, `colourN`/`colorN` (0-255), a tmux colour name (`red`, `brightblue`, ...), `default` or `terminal`; a theme with any other value is not loaded (the reason goes to the log) and the default theme is used. |
| `auto_poll` | bool | `false` | global | Ticket-browser autopilot mode: every `auto_poll_interval` the open ticket browser dispatches open issues labelled `ready` (skipping `in-progress`). Global config only. Toggle it with `P` or the header pill in the browser, which asks before turning it on. |
| `auto_poll_interval` | string | `5m` | project | Autopilot poll interval (Go duration). |
| `restore_max_age` | string | `168h` | global | Oldest saved restore file (`restore.json`, or the one-release `state.json` fallback) that `agentctl restore` will restore agents from after a relaunch (Go duration). `0` or negative disables the gate. Global config only. Skipped agents are named in the log. |
| `new_window_position` | string | `left` | global | Where new agent windows open in the tmux window list: `left` (first position) or `right` (appended). Unknown values fall back to `left`. Global config only. Utility windows (tickets, sessions, agents, shell) are unaffected. |
| `session_retention_days` | int | `30` | project | Days to keep session metadata before purging. |
| `dispatch.on_complete` | string | empty | global | Deprecated; use `hooks.dispatch_complete`. Still honored as a fallback. Global-only. |
| `dispatch.branch_template` | string | empty | project | Name of the git branch a worktree dispatch creates and its worker pushes, e.g. `feature/{repo}-{issue}`. Empty keeps `agent/<agent>/issue-<N>` (and `adhoc-`/`session-<id>` for ticketless launches). See [Dispatch branch names](#dispatch-branch-names). |
| `dispatch.adhoc_branch_template` | string | empty | project | `dispatch.branch_template` for ticketless launches (an ad-hoc `--prompt`, a bare session). Empty falls back to `dispatch.branch_template`. |
| `hooks` | object | none | global | Event name to list of shell commands. Global-only. See [hooks](#hooks). |
| `rate_limit.token_cap` | int | `88000` | project | **Deprecated, unused.** Formerly estimated usage when no rate-limit percentage had been pushed; the monitor no longer derives rate limits. Still accepted so existing config files keep loading. |
| `metrics` | object | disabled | global | Prometheus endpoint and remote write. See [metrics](#metrics). |
| `models` | object | built-in registry | project | Model registry overrides and context thresholds. See [models](#models). |
| `backends` | object | none | global | Named self-hosted endpoints. Global-only. See [Backends](#backends-ollama-and-nous-portal). |
| `accounts` | object | none | global | Named Claude logins, one config dir each. Global-only. See [Accounts](#accounts-multiple-claude-logins). |
| `default_account` | string | none | global | Account used when nothing else picks one. Global-only. |
| `account_rules` | array | none | global | Route launches to an account by repo root. Global-only. |
| `serve` | object | defaults | global | `agentctl serve` (mobile web app server). Global-only. See [serve](#serve). |
| `cron` | object | defaults | global | `agentctl cron` (scheduled agent runs): kill switch and throttles. Global-only. See [cron](#cron). |
| `agents` | object | none | per key | Per-agent settings. See [Per-agent settings](#per-agent-settings). |

### Notifications

Notifications are hook-driven. agentctl runs `notify_cmd` with `{{title}}` and `{{message}}` substituted and a 30 second timeout.

| `notify_cmd` | Behavior |
|---|---|
| unset | Platform default: `alerter` on macOS, `notify-send` on Linux if it is installed, otherwise nothing. |
| `""` (empty string) | Notifications disabled. |
| any other string | That command. |

```json
{
  "notify_cmd": "terminal-notifier -title {{title}} -message {{message}}"
}
```

Each notification leads with the window's row title (the [short title](#titles), generated or set by hand), falling back to the window's display name before it has one. The subtitle (`{{subtitle}}`) carries the event, agent and project, for example title "Fix hub viewer jump", subtitle "Needs permission · go-engineer · agentctl". The message says what it wants or did: the pending tool and its command for a permission prompt, what is being approved for an approval popup, "PR #273 ready" or the first sentence of the last reply for an idle window, and the error for a failed turn. Messages are one line cut at a word boundary (about 120 characters); the ticket and how long it has been blocked stay at the end. The title never carries a duration or tool name and changes at most once per window, so `--group {{title}}` keeps replacing earlier alerts for the same window. Cron alerts are titled by the job name and `agentctl serve` pushes follow the same scheme, with the event, agent and project in the body.

The command runs with these environment variables (set for notification alerts; some may be empty):

| Variable | Value |
|---|---|
| `AGENTCTL_TITLE` | The notification title, the same as `{{title}}` (the window's row title; see below) |
| `AGENTCTL_AGENT_NAME` | The agent's name |
| `AGENTCTL_NOTIFICATION_TYPE` | `permission_prompt`, `idle_prompt` or the approval type |
| `AGENTCTL_WINDOW_ID` | tmux window ID, e.g. `@61` |
| `AGENTCTL_SESSION_NAME` | Full tmux session name, e.g. `agentctl-acme` |
| `AGENTCTL_SWITCH_TARGET` | `session:@N`, a `tmux switch-client -t` target (the message no longer carries it) |
| `AGENTCTL_TOOL_NAME` | Tool the prompt asks about |
| `AGENTCTL_TICKET` | Ticket number, if any |
| `AGENTCTL_PROJECT` | Project name |

For example, `tmux switch-client -t "$AGENTCTL_SWITCH_TARGET"` jumps to the window from a click action.

`notify_cmd` is global-only (see [Command keys](#command-keys-are-global-only)).

### bash_preview

By default agentctl only gates `agentctl dispatch` (per [dispatch_approval](#dispatch_approval)) and the `agentctl cron` subcommands that authorize scheduled runs (`cron add`, `cron resume`, `cron run --force`; see [cron](#cron)) behind the approval popup. With `bash_preview: true` every Bash tool call is previewed. The popup only appears when a human is attached to the tmux session **and** is looking at the exact window that issued the command. Otherwise the command falls through to Claude Code's normal permission flow, so an unattended dispatched agent can never deadlock on an invisible popup.

```json
{
  "bash_preview": true,
  "agents": { "go-engineer": { "bash_preview": false } }
}
```

A per-agent value overrides the global one.

### dispatch_approval

Controls which `agentctl dispatch` Bash commands an agent must get approved in the popup (and, with `agentctl serve` running, on the phone). It is independent of `bash_preview`.

| Value | Effect |
|---|---|
| `all` | Every dispatch is gated. |
| `non-review` (default) | Every dispatch is gated except PR reviews run by `code-reviewer`: a literal positive `--review-pr N` (or `--review-pr=N`; the last one wins) with no `--agent`/`-a` (the `--review-pr` default is `code-reviewer`) or with a last `--agent code-reviewer`, `--agent=code-reviewer` or `-a code-reviewer`. The exempt form may also carry only `--author`, `--prompt`/`--prompt-key` (review focus), `--repo`, `--model`, `--wait`, `--timeout` and a literal `--dir`: an absolute path (quoted or not) or an unquoted `~/...` word, naming an existing directory; the last `--dir` wins, and the reviewer is then checked from that directory. To review a PR of another repo, use `agentctl dispatch --review-pr N --agent code-reviewer --dir /abs/repo`, not `cd /abs/repo && ...`, which is gated. A relative, empty or missing `--dir`, a quoted `~`, `~user`, the `--dir=~/...` form (shells disagree on expanding it), an expanding value (`$HOME`, `$(...)`, backticks, even on an earlier `--dir`), a glob or brace, any of `( ) | < > ^ # ~ !` after the leading `~/` (zsh glob and history syntax, quoted or not), a file or a path that does not exist is gated. Any other flag (`--issue`, `--backend`, `--account`, `--harness`, `--no-worktree`), a review with any other agent, a shell-expanded agent or flag, an unquoted expanding value, or an unquoted glob or brace word is gated. Quoting a flag does not hide it. The exemption needs `agentctl` as the bare, unquoted first word of its simple command: behind `xargs`, `find -exec`, `parallel`, `timeout`, `env`, `nice`, `command`, `sudo` or a `VAR=` prefix the dispatch is gated, since a wrapper can append arguments the hook never sees. When one Bash command holds several dispatches, the popup is skipped only if every one of them is exempt; one gated dispatch keeps the gate for the whole command. The exemption holds only for the global `code-reviewer`; see [Only the global reviewer is exempt](#only-the-global-reviewer-is-exempt). |
| `off` | No dispatch is gated, except `--host` ones. |

A dispatch to a paired remote host (`dispatch --host`) is gated in every mode, `off` included: the popup shows the host's plan and the CLI sends only what it showed ([dispatch.md](dispatch.md#dispatching-to-a-paired-host---host)).

A `dispatch --print-prompt` preview (and a `--help` lookup) run directly is never gated, in any mode: it launches nothing. Only a bare, unquoted `--print-prompt` counts, behind a wrapper (`xargs -I` can replace a `--help` word) both are gated, and every other dispatch on the same command line is still judged on its own (see [dispatch.md](dispatch.md#previewing-the-prompt---print-prompt)). An unrecognized value is treated as `all` and logged as a config warning. A dispatch that is not gated is handled like any other Bash command: with `bash_preview` on it still gets the generic Bash popup, otherwise it runs through Claude Code's normal permission flow with no blocked state or approval marker. The global and project deny lists still run first, and a single Bash command that mixes `agentctl dispatch` with a gated `agentctl cron` call is still denied. The `agentctl cron` gate does not depend on this setting.

A project-local `.agentctl/config.json` may tighten the setting (strictness `all` > `non-review` > `off`) but never loosen it: a looser project value is dropped with a warning, so a project `"off"` over an unset global stays `non-review`, and a project `"all"` over a global `"off"` gives `all`.

#### Per-project overrides

`dispatch_approval_projects`, in the global config only (a project file that sets it is ignored with a warning), sets the mode per project:

```json
"dispatch_approval_projects": { "~/code/personal/agentctl": "off", "/abs/other": "all" }
```

Keys are project roots: `~` expanded, cleaned, symlinks resolved, case-insensitive on macOS; a relative key is ignored with a warning. Values are `all`, `non-review` or `off`; anything else (including empty) counts as `all` and is reported by `agentctl health` and the log. A session belongs to the main checkout of its directory, so one in `<repo>/.worktrees/<x>` uses the `<repo>` entry; a dir whose git metadata (or a symlink) leads to another repo is judged by that repo too. Unlisted projects use `dispatch_approval`. A project file's `dispatch_approval` may still tighten the result, never loosen it.

A dispatch is judged by the strictest mode of every project involved: the issuing session's (the Bash tool's directory and the window's work dir) and every directory the dispatch may run in (`--dir`, the template dir, the agent's configured dir, or for an issue dispatch without `--agent`, every agent its labels can pick). So an `off` project cannot launch ungated into a stricter one. When the target cannot be worked out, the global mode applies as well: anything other than `agentctl` before the dispatch in the line (`cd`, `env`, `VAR=`), a wrapper in front of it (`xargs`), a shell-expanded flag, a `--template` that does not load, or a `--repo` that is not the target project's GitHub `origin`. With several dispatches in one line, one gated dispatch gates the whole command. The `--review-pr` CLI backstop below uses the same rules from its own directory and the reviewer's dir. Only dispatch is affected: `cron` and `template` changes stay always gated.

The global settings are human-only. `hook-pre-tool` computes the result of an agent's `Write`/`Edit`/`MultiEdit` on the global config file (`<XDG_CONFIG_HOME or ~/.config>/agentctl/config.json`) and denies it when the result leaves any project less strict than the current file does (unset counts as `non-review`, an unknown value as `all`): a looser `dispatch_approval`, a `dispatch_approval_projects` entry added looser than the global mode or loosened, or an entry stricter than the global mode removed or renamed (keys are compared both as written and with symlinks resolved). Edits to other keys, and edits that keep or tighten the settings, pass. A result that does not parse is denied if it mentions `dispatch_approval`, and otherwise judged as unset. In Bash the file is protected like the cron files: redirects, `tee`, in-place `sed`/`perl`, `cp`/`mv` and interpreters naming it are denied, as is any command that mentions `dispatch_approval` (or `dispatch_approval_projects`) together with the file or its directory; reads (`cat`, `grep`, `jq` without a redirect onto it) pass. Arguments of `agentctl` commands (a `context set` value, a dispatch prompt) are text and are not inspected, unless the command has a command substitution outside single quotes, or the line uses shell syntax the scanner does not model (`$'...'`, `${...}`, an unterminated quote); then every word is checked. A write reached through an earlier `cd`, a shell variable, `bash -c`/`eval`, or `find ... -delete`/`-exec` is denied like the spelled-out path. `Write`/`Edit` match the file through symlinks and, on macOS, case. The project file needs no guard, since it can only tighten. Like the cron rules this is a speed bump, not a sandbox.

#### Only the global reviewer is exempt

The exemption trusts the name `code-reviewer`, but agent discovery lets a project-local `.claude/agents/code-reviewer.md` shadow the global one. So a review skips the popup only when `code-reviewer` resolves to the global definition: a regular file directly in `~/.claude/agents/` (that directory may itself be a symlink, as each account's `agents` dir is to it; files are compared with `os.SameFile`). A project-local file, a registry entry that is a symlink (what `agentctl sync` creates), or a global `code-reviewer` that `extends` a project-local base all count as local.

Two places enforce this:

- **The hook** (`hook-validate-bash`) gates an otherwise exempt review when `code-reviewer` does not resolve to the global file from where the review runs (the Bash tool's current directory; with a `--dir`, that directory, the project it belongs to (the main checkout of a `<repo>/.worktrees/<x>` or linked worktree, symlinks resolved) and the current directory, which the CLI also scans; with several dispatches on a line, each from its own), or when anything other than an `agentctl` command runs before the dispatch in the same line (a `cd`, `env`, `VAR=value`, a keyword such as `!`, `time` or `if`, a wrapper such as `nohup` or `nice`, a subshell or group, a shell-expanded command word), since the hook cannot see what those do to the directory or environment. Commands after the dispatch (`| tail`, `&& echo`) do not matter. The popup then shows as usual.
- **The CLI** (`dispatch --review-pr`) is the backstop, because only it knows the directory it really runs in. When the mode (per project, see above) is not `off`, the caller is an agent session (a tracked Claude session, the same test that gives a worker an orchestrator) and `code-reviewer` resolves to a local definition (from `--dir` or the agent dir, the current directory, and again from the reviewer's worktree once it is created), the launch needs a recorded human approval. So does any `--review-pr` launch from an agent session whose own arguments are not an exempt `code-reviewer` review (another agent, a flag outside the exempt set, as when `xargs` or `find -exec` appended words the hook never saw, or a last `--dir` that is not an absolute path to an existing directory as the CLI received it), whatever the reviewer resolves to; such a review whose arguments the shell expands (`--prompt "$(cat f)"`) gets no approval record, so it is refused even after the popup is approved (use `--prompt-key`). Without one it is refused, and the message tells the agent to rerun the command as its own Bash call from the directory it should run in, which shows the popup. A person running `agentctl dispatch` in a plain shell is never refused, and the global reviewer is unaffected.

When a human approves a dispatch popup (on the laptop or the phone), the hook records one approval per dispatch in the command under `<XDG_STATE_HOME or ~/.local/state>/agentctl/dispatch-approvals/` (directory 0700, files 0600). Each is keyed by the issuing window and a SHA-256 of the dispatch's arguments, is consumed by the first matching `--review-pr` launch from an agent session (whether or not its reviewer turned out to need it) and expires after 2 minutes; a dispatch whose arguments the shell expands (`$(...)`, `$VAR`, globs) gets no record. Agents cannot write that directory: the Bash validator denies redirects, write commands, in-place edits and interpreters naming `dispatch-approvals`, and `hook-pre-tool` denies `Write`/`Edit`/`MultiEdit`/`NotebookEdit` inside it. Like the cron rules this is a speed bump, not a sandbox.

### pr_review

Controls whether orchestrator sessions are told to send every PR to a dispatched reviewer. It only changes the preamble injected at launch; `agentctl dispatch --review-pr` still works under every mode, and `dispatch_approval` is unaffected. A project-local config may override it.

| Value | Effect |
|---|---|
| `always` (default; also empty or unrecognized values) | The orchestrator reviews every PR with `agentctl dispatch --review-pr <N> --agent code-reviewer`. Workers are told a reviewer may message them. |
| `optional` | The orchestrator decides: a review is recommended for large or risky PRs (concurrency, auth, hooks, anything security-relevant) and may be skipped for small or mechanical ones. When skipped, it checks the PR title and body match the ask and `gh pr checks <N>` is green before merging. Worker text is unchanged. |
| `off` | The orchestrator is told not to dispatch reviewers: it checks the PR matches the ask, reads `gh pr checks <N>`, then merges or escalates to the human. Workers are not told to expect a reviewer, but still stay responsive until the PR merges. |

Harnesses without native messaging (pi) have no Review section in any mode.

### statusline_format and statusline_align

`agentctl statusline` is the data source for Claude Code's status line (`agentctl statusline install` wires it up).

| Format | Output |
|---|---|
| `rich` (default) | Colored, up to three lines: account rate limits; session metrics (model, context %, tokens, cache hit rate, turns, cost, duration); workspace (directory, branch, dirty count, worktree, PR). |
| `complementary` | Account-level figures only, e.g. `5h 12% · 7d 9% · $13.43`. Absent components are omitted; if all are absent it prints `-`. |
| `full` | Model, context %, and agent name. |
| `mobile` | Phone-width, up to two lines: `model · <battery> N% ctx · session length` and `5h N% · 7d N% · $cost · account`. Same numbers, colors and trust rules as `rich` (context bar, session length from the payload with a state-snapshot fallback; cost hidden for non-`claude-*` models and when zero). Absent values are omitted; when narrow, line 1 drops session length first and line 2 drops account, then 7d, then cost (5h is kept longest). No git branch, no subprocess. |
| `minimal` | A bare `-`. |

`statusline_align: "right"` pads the `rich` and `mobile` lines flush with the terminal's right edge.

When accounts are configured (see [Accounts](#accounts-multiple-claude-logins)), every format except `minimal` shows the name of the account the session runs under (`$CLAUDE_CONFIG_DIR`, else `~/.claude`), the same one whose rate limits are shown: first on the `rich` rate-limit line (on the workspace line when there are no rate limits), dropped before the 5h figure when the line is narrow. With no accounts, or a dir that matches none, nothing is added.

#### Phone format

A window has one statusline, so the laptop and the phone see the same output. While `agentctl serve` has a live terminal open on a window, or the phone's window detail screen is open on it (that screen polls the pane; its marker expires 10 seconds after the last poll, so a phone that drops without closing stops counting on its own), **and** no laptop tmux client (any session, including the hub; not the phone's own viewer) is actively showing that window, the statusline renders `statusline_mobile_format` (default `mobile`: two short lines with model, context, session length, rate limits, cost and account) instead of `statusline_format`. A client counts as active when it had input within the last 2 minutes (the hub's nested viewer is judged by its own input; the hub's own window switching does not refresh it), so a laptop that is asleep or locked with tmux still attached does not block the phone format. It switches back within about a second of the phone disconnecting or the laptop looking at the window again (Claude Code refreshes the statusline every second). Set `statusline_mobile_format` to the same value as `statusline_format` to turn this off. If tmux cannot be queried, the normal format is used.

Serve records open terminals as marker files under `<state dir>/phone-viewed/<window id>/`, one per connection; the statusline only runs `tmux list-clients` when such a marker exists.

### hooks

Lifecycle hooks run shell commands (via `sh -c`) after agentctl's built-in handling. Supported event keys: `session_start`, `session_end`, `notification`, `stop`, `stop_failure`, `pre_tool`, `post_tool`, `dispatch_complete`. Per-agent hooks run after global hooks for the same event. Global-only.

```json
{
  "hooks": {
    "dispatch_complete": ["echo \"$AGENTCTL_AGENT opened PR $AGENTCTL_PR\" >> ~/agentctl-done.log"]
  }
}
```

`dispatch_complete` commands receive `AGENTCTL_ISSUE`, `AGENTCTL_AGENT`, `AGENTCTL_BRANCH`, `AGENTCTL_WORKDIR`, `AGENTCTL_PR`, and `AGENTCTL_WINDOW_ID`.

### llm

A small single-turn completion provider. Its only consumer today is the work journal (short titles use a Nous backend instead; see [titles](#titles)). Global-only: an `llm` block in a project-local config is ignored with a warning. Every failure (host down, timeout, invalid response) is non-fatal: the caller logs and moves on.

| Key | Default | Description |
|---|---|---|
| `llm.provider` | `""` (disabled) | `ollama`, `claude` (shells out to the `claude` CLI; explicit opt-in only), or empty. |
| `llm.ollama.host` | `http://localhost:11434` | Ollama base URL. |
| `llm.ollama.model` | none, required | Model name. There is deliberately no default: a guessed model that is not pulled gives a confusing 404. |
| `llm.ollama.num_ctx` | `8192` | Context window sent on every request. Ollama's own default is 4096 regardless of model. |
| `llm.ollama.num_predict` | `512` | Max tokens to generate. |
| `llm.ollama.keep_alive` | `30m` | How long Ollama keeps the model loaded. |
| `llm.ollama.timeout` | `30s` | Per-request timeout (Go duration). Journaling runs before the window is killed on `/exit`, so this is how long the window can linger. |

```json
{
  "work_journal": true,
  "llm": {
    "provider": "ollama",
    "ollama": { "model": "qwen3:8b" }
  }
}
```

Journal output goes to `~/.local/share/agentctl/journal/<agent>.md` with a machine-readable line per entry in `~/.local/share/agentctl/journal/entries.jsonl`.

### titles

A row's recap (Claude Code's away summary, or an ad-hoc task prompt) is often a paragraph. With `titles` on, the hub list row and the phone fleet row show a 2-5 word title instead ("Organizing your Photos", "Fixing Hub Sort Order"). The full recap stays where it was: the hub's selected-row detail lines and the phone's window view, and the serve JSON keeps it in `recap` next to the new `title`. A row whose recap is still its ticket (`#N title`) or Claude Code's AI title is short already and keeps it; once an away_summary takes over the recap, the generated title is shown instead.

| Key | Default | Description |
|---|---|---|
| `titles.enabled` | `true` when a `nous`-kind backend exists | `false` turns the feature off entirely (no requests, no writes). |
| `titles.backend` | first `nous`-kind backend, by name | Backend to call. Must be `kind: "nous"`; anything else disables titles. |
| `titles.model` | the backend's `models.haiku`, else its `model` | Model id sent to `/v1/chat/completions`. |
| `titles.hourly_cap` | `120` | Machine-wide cap on title requests per rolling hour. `0` or negative means the default. The reserves for new sessions (30) and the backfill (40) shrink to at most half the cap, so a small cap still titles resumed windows. |

Titles are made by `agentctl hook-title`, registered as an **async** hook (Claude Code never waits on it) next to the existing handlers on `Stop`, `UserPromptSubmit` and `SessionStart`. It builds its input from what exists at that moment: the ad-hoc task line (or the ticket title), for a bare window with neither, its first prompt (below), and, for the one refinement, the first Stop's last assistant message (the tail, about 1500 characters). The result goes into the window's windowstate record (`short_title`), which the hub, `agentctl status` and `agentctl serve` already read, so readers make no network call and read no extra files. Codex windows run the same hook on `UserPromptSubmit` and `Stop` (not on its lazy `SessionStart`, which fires with the first prompt anyway); Codex has no async hooks, so the Codex-side hook checks locally whether there is anything to do (an agentctl window, titles on, no final or manual title yet) and hands the request to a detached copy of itself, returning at once.

A bare (interactive) window has no task, so it is titled from its first prompt: on its first `UserPromptSubmit` the hook makes the request in that same run. The prompt is stored (about 500 characters) in windowstate `first_prompt`, once, and stays an input for later retitles; it is restored with the window and never replaces `task`, which drives the recap row. Slash commands, blank prompts and prompts made only of `<task-notification>`/`<system-reminder>` blocks are not requests and are ignored; dispatched windows keep using their task or ticket. Prompt text is never logged. The title shows on the next refresh of the hub (1s poll), the chrome bar (fsnotify, 100ms debounce) and the phone (200ms debounce) after the request returns, so a second or two after the prompt. Rows with no recap yet, or only an activity line, show it.

A window gets at most two titles, then the title is frozen. The first comes from its task or ticket (dispatched window) or its first real prompt (bare window). The second is one refinement at the first `Stop` that carries a last assistant message, made from the task or first prompt plus that response; it sets `final` in `short_title`. After that nothing retitles the window: not later turns, not elapsed time, not a new away_summary (which is no longer read). A request that fails (network, HTTP error, empty or unusable reply) keeps the current title and does not freeze anything: it backs off for 10m, 30m, 2h, then 12h, and a refinement that failed is retried at a later `Stop` once the backoff has passed (from that Stop's response). Identical input is never sent twice. `/clear` (a `SessionStart` with source `clear`) resets the title and the stored first prompt so the next prompt titles the new work; resume and compact keep them. A machine-wide cap of `titles.hourly_cap` requests (default 120) per rolling hour applies (`<StateDir>/titles/budget.json`). The last 30 slots are reserved for new sessions: a `SessionStart` with source `resume` or `compact` (a restored or resumed window) cannot take them, so restoring dozens of windows after a crash never leaves the sessions opened afterwards untitled. First titles for new sessions (`startup`, the first prompt, dispatch launches) and the Stop refinement can use the whole cap. Every request, failed ones included, is recorded in the [background LLM ledger](#agentctl-cost) with the window and project, so `agentctl cost` shows what titles spend. Each request times out after 15s. Before a request, the window is claimed inside its windowstate transaction, so a hook that is registered twice (the project `settings.local.json` plus a per-agent `--settings` file) still sends one request. When titles are off, or no API key is available, the hook makes no request and writes nothing. Each title also carries a **kind** tag, from the same single request: the model replies on one line as `<kind> | <title>`, with the kind one of a closed set (`build`, `fix`, `debug`, `refactor`, `tests`, `docs`, `review`, `ship`, `ops`, `migrate`, `research`, `plan`). An unknown kind, or a reply with no `|`, keeps the whole reply as the title and records no kind; a bad kind never fails the title. The window's agent name and dispatch mode are sent as hints (they are not part of the input hash, so existing windows are not retitled). A `--review-pr` window is always kind `review`. The kind is stored as `short_title.kind`, set with the title (the refinement may change it, a failed attempt keeps the old one), and is not drawn itself. A window dispatched by another agent (windowstate `spawned_by` **and** `spawned_by_session` both set; `spawned_by` alone is not trusted) is a sub-agent: its title names the piece *it* owns instead of echoing the orchestrator's. Its prompt gets the parent window's row title (read from the parent's windowstate record in the same runtime dir, a manual title counts; a parent in another project, closed, or not yet titled gives no hint and the usual prompt) with an instruction not to restate or reuse its distinctive words, plus a larger task cap (900 instead of 300 characters) because dispatch prompts open with shared context. The parent title is a hint only and not part of the input hash, so a parent retitle never makes the child due again. Sub-agent rows also carry a **role** label derived from data already stored, with no extra request (`shorttitle.Role`): mode `review-pr` gives `review` and mode `improve` gives `improve`; otherwise the role is the kind itself. Kinds stored before the intent vocabulary map to the closest current one (`go`, `python`, `swift`, `web` give `build`; `infra` gives `ops`; `migration` gives `migrate`; `chat` gives `plan`), and an unknown or empty kind gives `build`. The hub list draws it before the title (list rows no longer show the agent name at all; the selected row's chip line does, and a row with no title and no recap text falls back to the name), the phone shows it as the pill, and serve sends it as `role` next to `title`. Bare windows, cron windows with no parent, and windows launched from the phone have no role (served empty), and a manually titled sub-agent still shows its role. Windows frozen before this change have no kind and are not retitled. A row with no title yet shows the first sentence of its recap (or task), cut at a word boundary with `…` when it does not fit, never mid-word; the full text stays in the detail views. pi sessions do not run `hook-title`.

**Backfill.** A window that sat idle since before titles shipped never fires the hooks above, so housekeeping titles it: every 5 minutes (`<runtimeDir>/backfill-titles.stamp`), the detached `agentctl reconcile --housekeeping` (the janitor) looks at this session's live windows that have a started session (Claude Code or Codex) and no frozen title, are not under a retry backoff, and have something to title from (task, ticket, first prompt, or, once the window has finished a turn, its last response and the log's away_summary). It sends at most 3 requests per run, each with an 8s timeout, through the same claim, backoff and hourly cap as the hook, but stops while fewer than 40 of the hourly requests remain (30 reserved for new sessions plus 10 for resumed ones) so the hooks always have room. Untitled windows go first. A window that has finished a turn gets a **final** title (it describes the session so far, no later refinement); one that has not gets a normal first title, refined at its first `Stop`. Shell, `improve~`, cron and other sessions' windows are skipped, and nothing runs when titles are off, no key is available or the backend is out of credits. The backfill never spawns a process.

**Manual titles.** A title set from the hub (`R`, or right-click the row; see [hub list keys](keybindings.md#hub-list-keys)) is stored in `short_title` with `manual: true` and `final: true`. Nothing automatic replaces it: `hook-title` and the backfill skip the window, a request already in flight when it was set is discarded, and `/clear` keeps it (the stored first prompt is still reset). Saving an empty title in the hub clears `short_title`, so the window is titled automatically again from its next hook or backfill run. A manual title is shown whatever the recap source, including ticket rows and Claude Code's AI title, and the phone shows it as the row title like any other.

The key comes from the same place as for agent launches (`api_key_cmd` or `agentctl backend login`). It is never written to windowstate, the log or an error message. The `claude` CLI is never used for titles.

```json
{
  "titles": { "model": "meta-llama/llama-3.1-8b-instruct" }
}
```

### artifacts

`agentctl artifact pdf` prints an artifact with a headless Chrome, Chromium or Edge. Global config only (it names a binary agentctl executes; a project-local value is ignored with a warning).

| Key | Default | Description |
|---|---|---|
| `artifacts.pdf_browser` | discovered | Path of the browser binary. Unset: the first of `/Applications/Google Chrome.app`, `Chromium.app`, `Microsoft Edge.app` (macOS), then `google-chrome`, `google-chrome-stable`, `chromium`, `chromium-browser` on `PATH`. When set it must be an executable file; there is no fallback. With none found the command fails and names this key. |

```json
{ "artifacts": { "pdf_browser": "/opt/homebrew/bin/chromium" } }
```

### metrics

The whole `metrics` block is global-only: a `metrics` key in a project's `.agentctl/config.json` is ignored (with a log warning), because one per-machine serve is shared by every project and must not depend on which project started it.

| Key | Default | Description |
|---|---|---|
| `metrics.enabled` | `false` | Turn on the metrics system. |
| `metrics.endpoint` | none | Prometheus remote-write URL. |
| `metrics.push_interval` | `15s` | Push interval (Go duration). |
| `metrics.port` | `9101` | Local `/metrics` port. |
| `metrics.labels` | none | Static labels, e.g. `{"instance": "laptop"}`. |
| `metrics.basic_auth` | none | `{"username": "...", "password": "..."}` for the remote-write endpoint. |

Metrics are produced by one per-machine process, `agentctl metrics serve`, not by the per-project monitor, so they work with `monitor: false`. Session start and the hook janitor (at most once a minute) start it detached when `metrics.enabled` is set and none is alive; a machine-wide lock keeps it to one. It exits 0 at once if another is running, exits after 10 minutes with no agentctl tmux sessions, and re-execs itself when the binary is replaced. Its pidfile and log are `<state dir>/metrics-serve.pid` and `metrics-serve.log` (`agentctl health` shows its pid and port).

- **Transitions** (spawned, completed, state transitions, tool uses, failures, active gauge, durations) come from an event log the state writers append to: `<runtimeDir>/metrics/events-<YYYY-MM-DD>.ndjson`, one line per real state change (and per Gone), written only while metrics are enabled. The serve tails each project's files from the end at startup, so history is not replayed; counters reset when it restarts, which Prometheus handles. Event files older than 3 days are removed.
- **Usage** (`agentctl_tokens_total`, `_tool_use_total`, `_turns_total`, `_context_pct`, `_cost_estimate_dollars`) is read from each window's Claude log, for every project found through tmux.
- Series names and existing labels are unchanged. Every transition and usage series gains a `project` label (the project directory's basename), since one process serves every project. `agentctl_monitor_uptime_seconds` now reports the **serve process** uptime (name kept so dashboards keep working).
- If the port is already taken (for example by an old-binary monitor), the serve logs it and carries on with remote write only.

### serve

Settings for `agentctl serve`, the per-machine HTTPS server the mobile web app talks to (design: [design/mobile-web-app.md](design/mobile-web-app.md)). **Every key is global-only**: a `serve` block in a project-local config is ignored with a warning. The server reads it at start; restart it after editing (`agentctl serve stop --all` then `agentctl serve start`, `agentctl serve install` again, or `launchctl kickstart -k gui/$(id -u)/com.blsmth.agentctl.serve`); all of these are human-only (agents are blocked from running them).

| Key | Default | Description |
|---|---|---|
| `serve.listen` | `:8443` | HTTPS listen address. While pairing, a plain-HTTP listener on port + 1 serves only the CA profile and instructions. |
| `serve.hostnames` | none | Extra DNS names for the server certificate. `<hostname>.local` and every non-loopback interface IP are always included. |
| `serve.public_hostname` | none | A name under a Cloudflare zone you own, such as `mac.agentctl.example.com` (at least three labels; lowercased; must be a plain DNS name). serve obtains a publicly trusted **wildcard** certificate for its parent (`*.agentctl.example.com`, so the machine name never appears in Certificate Transparency logs) from Let's Encrypt with a Cloudflare DNS-01 challenge, using the token in `<serve state dir>/cloudflare.token` (0600). Only this exact name gets that certificate; IPs, `.local`, `serve.hostnames` and no SNI keep the local-CA leaf, so paired phones are unaffected. Once a valid certificate is held, artifact content links, app links, ntfy `Click` links, the `serve status` `url` row and `serve pair` (first option, no CA install) use this name; the LAN address stays available (`lan url`, the second pairing option). The device cookie is per host, so a device pairs separately on each. Startup never waits on or fails because of ACME. Unset: no change. Setup: [Public certificate](design/mobile-web-app.md#public-certificate-cloudflare-dns-01). |
| `serve.acme.email` | none | ACME account contact for the public certificate (Let's Encrypt expiry mail). Optional. |
| `serve.acme.staging` | `false` | Use the Let's Encrypt staging CA, for testing the setup without production rate limits. Staging certificates are untrusted: they are served for `public_hostname` only and never advertised. |
| `serve.allow_cidrs` | RFC 1918, `100.64.0.0/10`, loopback | Source-address allowlist, checked before anything else (including `/healthz`). `X-Forwarded-For` is never trusted. |
| `serve.allow_write` | `false` | Enable write actions (answer, reply, interrupt, dispatch, close, and answering approval popups from the phone). |
| `serve.dispatch_roots` | `["~/code"]` | On a host: the directories a paired controller's remote dispatch (`dispatch --host`) finds clones under, by their GitHub `origin` (up to three levels deep). A repo with no clone there is refused with `repo_not_cloned`; clone it under a root and retry. Needs `serve.allow_write` and a controller with the `dispatch` scope. See [Remote dispatch](design/mobile-web-app.md#remote-dispatch-controllers). |
| `serve.keep_awake` | `true` | Hold `caffeinate -s` while any agent is working or blocked. |
| `serve.push.blocked` / `serve.push.done` | `true` | Push on an agent becoming blocked / finishing. |
| `serve.push.blocked_reminder_minutes` | `10` | One reminder per blocked episode; `0` disables. |
| `serve.push.approvals` | `true` | Push when a dispatch, cron or Bash approval popup is waiting and can be answered from the phone (see [Remote approvals](design/mobile-web-app.md#remote-approvals)). Ignores quiet hours, since an unanswered approval blocks work; respects `muted_projects`. |
| `serve.push.suppress_while_open` | `true` | Skip web push to a device that has the app open in the foreground (the app reports presence every ~20s; a report older than 45s counts as background). Test push is never suppressed; ntfy is unaffected. `false` pushes regardless. |
| `serve.push.quiet_when_laptop_active` | `true` | Send no pushes (web push or ntfy) while you are at the laptop: on macOS, HID idle time (any keyboard, mouse or trackpad input, `ioreg -c IOHIDSystem`) under `laptop_idle_seconds`; where ioreg is unavailable (Linux), the most recent input on a laptop tmux client in an `agentctl-*` session (phone terminal and control-mode clients are not counted). On a host paired to a laptop as a controller, a laptop that reported the person active in the last 45s counts as input too (see [Host approvals, notices and presence](#host-approvals-notices-and-presence)). With no signal at all (no ioreg, no tmux server, nobody attached) the laptop counts as idle and pushes go out. Done and artifact pushes made while you are at the laptop are dropped. A pending approval (still answerable from the phone app) and an agent still blocked each get one push when the laptop goes idle, with no replay of anything else. Suppressed pushes are logged as `suppressed, laptop active`. The test push is never suppressed. |
| `serve.push.laptop_idle_seconds` | `120` | How long without laptop input before pushes resume. Unset, `0` or negative values mean the default. |
| `serve.push.artifacts` | `true` | Push when an agent publishes a new artifact (`agentctl artifact add`; never for `update`, never with `--no-notify`): the title, `agent · project`, and a tap opens the viewer. Never carries content. Quiet hours and `muted_projects` apply. |
| `serve.push.quiet_hours` | none | Local `HH:MM-HH:MM` range with no pushes. |
| `serve.push.muted_projects` | none | Project names that never push. |
| `serve.push.vapid_subscriber` | `https://github.com/blsmth/agentctl` | VAPID contact (the JWT `sub`) sent to push services: an `https:` URL or an email address, with or without `mailto:`. |
| `serve.ntfy_topic` | none | Also post notifications to `https://ntfy.sh/<topic>`. **ntfy.sh topics are public**: anyone who knows or guesses the name can read every post, so use a long random topic (for example `openssl rand -hex 16`). |
| `serve.ntfy_details` | `false` | Put agent and project names in ntfy posts, plus a `Click` link to the window (which publishes the server's LAN address). Off by default, a post says only what kind of event happened ("an agent is blocked"). |

State lives in `$XDG_STATE_HOME/agentctl/serve/` (0700): the local CA and server certificate, with `serve.public_hostname` the 0600 `cloudflare.token` (yours to create) and certmagic's 0700 `acme/` (ACME account, the public certificate and key), `devices.json` (token hashes only), `vapid.json` (Web Push keypair, 0600), `subscriptions.json` (per-device push subscriptions; dropped when a device is revoked), `serve.pid`, `serve.log`, the 0600 control socket `control.sock`, and `phone-off` while phone access is off. Commands: `agentctl serve` (foreground), `serve install` / `uninstall` (launchd LaunchAgent; a systemd user unit on Linux, see [Linux host](#linux-host)), `serve stop` (phone access off: no push notifications, no approvals offered to the phone, and the phone app shows "phone access is off"; serve keeps running, so artifact links keep working; takes effect without a restart), `serve start` (phone access on, and starts the installed LaunchAgent, or `systemctl --user start agentctl-serve` on Linux, if serve is down), `serve toggle` (phone off if on, else `start`; prefix+`W` and the hub's `S` run it), `serve stop --all` (stops the server itself, artifact links too, until the next login), `serve status`, `serve pair [--name N]`, `serve devices [rm <id|name>]`, `serve logs [-n N] [--audit] [--follow]` (read-only tail of `serve.log` or `audit.jsonl`). Agents cannot touch the serve state dir, restart or reinstall serve, or pair devices (the Bash validator blocks it, since remote approvals depend on serve); `serve logs` is how they read its logs. The CA is name-constrained to local names (`.local`, `.lan`, `.home`, `.home.arpa`, `.internal`, the `serve.hostnames` present when it was created) and private/loopback/ULA IPs; after adding a hostname outside those, run `agentctl serve ca rotate` (every device must reinstall the profile and pair again).

Web Push subscriptions are accepted only for known push services (Apple, Firebase Cloud Messaging, Mozilla, Windows Notification Service), and push requests never connect to private, loopback or link-local addresses or follow redirects.

#### Linux host

A headless Debian/Ubuntu box (normal user, tmux, git, gh, claude, Go) can run agentctl as a host:

1. `agentctl serve install` writes `~/.config/systemd/user/agentctl-serve.service` (`Restart=always`, `LANG=C.UTF-8`, `KillMode=process`), runs `systemctl --user daemon-reload` and `enable --now`. `KillMode=process` matters: without it `systemctl --user restart` kills the tmux server started from serve's cgroup, and every agent with it. `serve uninstall` disables the unit and removes the file; `serve start` / `serve stop --all` run `systemctl --user start|stop agentctl-serve`; `serve status` shows the linger state and the unit's active state.
2. Enable lingering so services and tmux survive logout and start at boot. Install checks `loginctl show-user $USER -p Linger` and prints `sudo loginctl enable-linger $USER` when it is off.
3. `agentctl cron install` installs the cron ticker as a systemd timer (see [cron](#cron)).
4. Log in over ssh: `claude auth login` (Claude Code keeps OAuth in `<config dir>/.credentials.json` on Linux; agentctl never reads the macOS keychain) and `gh auth login`.
5. Set `serve.allow_write: true` so the phone app can act, and leave phone access on (`serve start`; phone-off hides the app and pushes).
6. Clone the repos the laptop will dispatch to under `serve.dispatch_roots` (default `~/code`).
7. `notify_cmd` defaults to `notify-send` only when `DBUS_SESSION_BUS_ADDRESS`, `DISPLAY` or `WAYLAND_DISPLAY` is set, so a headless box stays quiet. Set `artifacts.pdf_browser` to chromium for `artifact pdf`.

#### Remote hosts

The laptop pairs with a host's `agentctl serve` as a **controller** (a device with scopes; see [Controllers](design/mobile-web-app.md#controllers)) and keeps the credential locally. Paired hosts' agents then show next to the local ones in the hub and in `agentctl status`, and the hub and CLI can act on them (see [Remote rows](#remote-rows-in-the-hub-and-status) and [Acting on remote windows](#acting-on-remote-windows)).

1. On the host: `agentctl serve pair --controller [--name macbook] [--scopes read,act,approve,dispatch]`. It prints a one-time code (valid 5 minutes), the LAN URL and the host CA's fingerprint.
2. On the laptop: `agentctl host add <name> <url> --code <code> [--fingerprint <sha256>]`. It reaches the host's `/healthz` first. A certificate that chains to a publicly trusted root (the host's `serve.public_hostname`) needs no fingerprint. Otherwise `--fingerprint` is required: the last certificate the host presents must be a CA with that SHA-256, and the server certificate must verify against it for the URL's host name (the CA's name constraints apply). That CA is then pinned: later calls trust it and nothing else. It then redeems the code and prints the scopes the host granted.

Names are a lowercase letter followed by up to 30 lowercase letters, digits or dashes. `local` is reserved. A ref such as `homelab:@12` or `homelab:a3f9` names a window or handle on a host, and a prefix counts as a host only when it is a paired host's name.

| Command | |
|---|---|
| `agentctl host add <name> <url> --code <code> [--fingerprint <sha256>] [--ssh <target>]` | Pair (human-only). The URL is `https://host:port` with no path. The fingerprint accepts `AA:BB:...`, plain hex or `sha256:` + hex. `--ssh` also stores an ssh target (see [ssh target](#ssh-target)), checked before the pairing code is spent. |
| `agentctl host list [--json]` | Name, URL, ssh target (`-` for none), scopes, whether `/healthz` answers (3s timeout), the host's version and the last event the laptop's serve received from it. Never prints the token. |
| `agentctl host rm <name>` | Revoke the credential on the host (`DELETE /v1/controllers/self`, best effort), then delete the record (human-only). If the host is unreachable it prints the `serve devices rm` to run there. |
| `agentctl host set <name> --ssh <target>` / `--no-ssh` | Set or clear the host's ssh target (human-only); the other fields of the record are kept. `host term` picks it up on its next start. |
| `agentctl host term <host>:<window> [--read-only] [--transport auto\|ssh\|ws]` | Show a remote window live (see [Acting on remote windows](#acting-on-remote-windows)). `auto` (default) uses tmux control mode over ssh when the host has an ssh target and the WebSocket otherwise or when ssh fails; `ssh` or `ws` forces one, and `ssh` without a target is an error. |
| `agentctl host doctor <name>` | Checks TLS trust, version skew, the features the laptop needs (`controller-v1`, `fleet`, `events`, `approvals`), `serve.allow_write` (warns when `act` was granted but writes are off), phone-off on the host (which also hides the host's approvals from the laptop), whether the credential is still accepted, clock skew over 30s (`/v1/host` `server_time`) and which global agents exist on only one side. With an ssh target it also checks, even when serve is down, that ssh logs in without a prompt, that the host's tmux is 3.2 or newer, and that the tmux server ssh reaches shows the sessions the host's serve reports (ssh as another user, or another tmux socket, fails here). Exits non-zero when a check fails. |

##### ssh target

A host record can carry an ssh target, `[user@]host[:port]` (`brendan@foxden.local`, `foxden:2222`; a bare IPv6 address takes no port, set one in `~/.ssh/config`). With one, `host term` (and the hub's live pane for that host's rows) views the host's tmux in control mode over your own ssh, at this terminal's size; see [Acting on remote windows](#acting-on-remote-windows). The target is strict: user and host are letters, digits, dots, underscores and dashes, never starting with a dash; spaces, quotes, shell characters, `ssh://` URLs and `%` tokens are refused.

agentctl always runs `ssh -T -o BatchMode=yes -o StrictHostKeyChecking=yes -o ForwardAgent=no -o ForwardX11=no -o ClearAllForwardings=yes -o PermitLocalCommand=no -o ConnectTimeout=5 -o ServerAliveInterval=10 -o ServerAliveCountMax=3 [-p <port>] -- <user@host> <command>`: the options come before `--` and override `~/.ssh/config`, which still supplies keys, `ProxyJump` and the user. ssh never prompts and never accepts an unknown host key on its own.

`host add --ssh` and `host set --ssh` check the target first with `tmux display -p '#{version}'` and `tmux list-sessions` over ssh. They refuse it when the host key is unknown or changed (run `ssh <target>` once in a terminal to verify it), when ssh cannot log in without a prompt (load a key into `ssh-agent` or set `IdentityFile`), when tmux is not on the remote `PATH`, or when the host's tmux is older than 3.2. An unreachable host or a host with no tmux server yet only warns, so a host that is down can still be configured; check it later with `host doctor`.

##### Remote rows in the hub and status

The laptop's `agentctl serve` keeps one event stream open per paired host (`GET /v1/events?local=1`, the host's own windows only; `internal/serve/hostwatch`) and writes the host's latest fleet to `$XDG_STATE_HOME/agentctl/hosts/<name>/fleet.json` (dir 0700, file 0600, written atomically, at most every 500ms, and touched on each 20s keepalive). Host records are re-read every 10s, so pairing or removing a host needs no restart. When the stream drops, the cache keeps the last known rows and records the error and when the host went down. A host that refuses the credential (401/403: the controller was removed with `serve devices rm`) is marked revoked and is not retried until it is paired again.

The hub and `agentctl status` read those caches. Without the laptop's serve, they fetch `GET /v1/fleet?local=1` from each host themselves (2s timeout, hosts in parallel, at most every 10s per host, the result written to the same cache), so a down host costs a reader at most 2s and never breaks it. A serve started before it could follow hosts does not advertise the `hostwatch` feature (control-socket status and `/healthz`) and never refreshes the caches, so readers treat it as no serve; and with a serve that does, a cache that is missing or older than `remote_hosts.stale_after_seconds` is fetched directly too. With no hosts paired nothing is read.

Everything a host sends that reaches this terminal (labels, recaps, activity, error messages, pane text, artifact titles) is cleaned first: escape sequences (CSI, OSC, DCS) are removed whole and C0/C1 control characters dropped (`hosts.Clean`, `CleanText`). A host and its agents are untrusted text sources.

- `agentctl status` lists remote rows after the local ones, the SESSION column reading `homelab · agentctl` and the ID column a host-qualified handle (`homelab:a3f9`). A host whose rows are not current gets a line under the table: `homelab unreachable since 14:02 (last known rows)`, or `homelab: no update since 14:02` when its cache is older than `remote_hosts.stale_after_seconds`. `--json` rows carry `host` (and `remote_parent` for a window another machine dispatched there). `--local` leaves the hosts out. `status list homelab:@12` and `status peek homelab:@12` fetch the detail and the pane from the host. An unqualified `@12` or name never resolves to a remote window. `status list --children` also lists remote windows whose `remote_parent` names this machine's controller ID on that host and the parent window and session.
- The hub draws each remote group after the local groups under a host chip, with the rows dimmed and the header reading `unreachable since 14:02` when the host is down. Remote rows are selectable (headers and `dispatched (N)` labels are not); keys and clicks on them go to the host, never to a local tmux window (see [Acting on remote windows](#acting-on-remote-windows)). They are left out while a search is active, and the hub's empty state (no local sessions) does not show them.
- Remote rows never count locally: keep-awake, the phone pushes and `b` (next blocked) look at this machine's windows only. The host pushes its own windows to phones paired with it. The laptop's `/v1/fleet` and `/v1/events` still serve only its own windows.

##### Acting on remote windows

Every action goes through the host's API with the credential's scopes; a host-qualified ref (`homelab:@12`) never resolves to a local window, and a prefix that is not a paired host is an error.

- **Hub.** Selecting a remote row shows its window in the live pane through a hidden local mirror session, `agentctl-remote`, with one window per selected remote window named `<host>:<session>:<window>`, each running `agentctl host term`. The session is a viewer-class session (`tmux.IsAnyViewerSession`): discovery, the hub and popups skip it, and a mirror window whose row is gone is killed on the next remote load. Keys on a remote row: `⏎` opens `agentctl host term` in a popup, `s` a one-line message prompt (`agentctl host send`, queued), `i` interrupts (Escape), `x` closes (when the host refuses a working window the footer offers "interrupt it, then close"). The row context menu (double-click the row) and its `✕` do the same. There is no `K` for remote rows. An action the credential cannot do is shown disabled (`✗` in the hint bar) and says why when pressed: message, interrupt and close need the `act` scope; sweep, new agent, new session and shells are phone-only routes on the host, so no controller scope grants them; rename, cron, home and open PR do not apply to a window on another machine.
- `agentctl host term <host>:<window> [--read-only] [--transport auto|ssh|ws]` shows a remote window in this terminal in raw mode. A one-line header names the window, the transport, the size and whether keys go through, with the reasons: `[homelab:@4 ssh 120x40 live, ctrl-] to leave]`, `[homelab:@4 ws 80x24 live (ssh: host key unknown), ctrl-] to leave]`. Ctrl-] leaves; every other key (Ctrl-C included) goes to the remote agent. A dropped connection is redialled with backoff (1s to 30s); a refused credential or a vanished window (`window closed`) ends it. The stream is the host's tmux output, so unlike the text fields above it is passed through as is.
  - **Over ssh** (the host has an [ssh target](#ssh-target), `--transport auto` or `ssh`): agentctl runs `tmux -C` on the host through `ssh` with the options above, in a new viewer session `agentctl-mobileview-ssh-<ctl8>-<8 hex>` grouped with the window's session (`destroy-unattached on`, so it goes away when the connection does; `<ctl8>` is the start of this machine's controller ID). The real session's current window never moves. The remote window follows this terminal's size: `resize-window` on that window only (never `refresh-client -C`, which would resize every window of the session), again on each terminal resize, and on leave `set-option -w -u window-size` hands it back to automatic sizing at the size it has. When another viewer resizes the window, this one stops streaming and shows a plain snapshot, refreshed up to 4 times a second, with `remote is 120x40 (another viewer) · type to take it`; the first key takes the size back. Viewers never take it back on their own, so two cannot fight. Input is typed with `send-keys -H` (byte-exact), and the pane is repainted from `capture-pane` plus its terminal modes on attach, after a resize and when tmux pauses the pane because this viewer fell behind (`pause-after=2`). Other panes of the session are paused for this client (never turned off, which could stall an agent). Bracketed paste is not restored on repaint and only the highest mouse mode is.
  - **Read-only over ssh:** `--read-only` or no `act` scope; or the host's `/healthz` (checked at start and every 60s) does not list the `write` feature (`serve.allow_write` off). A read-only viewer never types and never resizes: when the sizes differ it shows the snapshot with `· read-only`. When `/healthz` has not answered at all this run but ssh works, keys go through (the credential has `act` and no `--read-only` was given) and the header says `serve unreachable: allow_write not confirmed`. Once it has answered, a later check that fails keeps the last answer (a serve restart does not undo `allow_write` off) and the header adds `serve unreachable`.
  - **Fallback:** with `auto`, the WebSocket takes over in the same attempt when ssh cannot show the window, and the header says why. A refused host key or login, tmux missing or older than 3.2 on the host, and a window with more than one pane (or one that gets split while viewed) keep this run on the WebSocket; an unreachable host is tried over ssh again on the next reconnect. `--transport ssh` never falls back: those permanent failures end it.
  - **Over the WebSocket** (no ssh target, `--transport ws`, or the fallback): the host's terminal WebSocket. It never resizes the remote window: the header prints the remote size and the window is shown at it. Input is dropped with `--read-only`, without the `act` scope, or when the host says the terminal is read-only.
- `agentctl dispatch --host <name> ...` launches an issue or ad-hoc dispatch on the host (`dispatch` scope, `serve.allow_write` on the host). It always opens the approval popup, which shows the host's own plan, and sends exactly what was approved; see [Dispatching to a paired host](dispatch.md#dispatching-to-a-paired-host---host).
- `agentctl host send <host>:<window> <text>` queues a message for a remote worker (`POST …/queue`, which also accepts an idle window): the replacement for SendMessage to a worker on a host. With no text it prompts for one line.
- `agentctl artifact list --host <name>` and `artifact url --host <name> <id>` read the host's `GET /v1/artifacts`. The link is the host's capability URL for the latest revision (`raw_url`, which opens without a cookie), on its `public_hostname` when its certificate is valid (`/v1/host` `agentctl.public_url`), else on the paired address. A link that is not a path on the host is refused. The hub's artifact tab stays local.

| Key | Default | Description |
|---|---|---|
| `remote_hosts.stale_after_seconds` | `60` | How old a host's cached fleet may get before its rows read as last known. Global-only. |
| `remote_hosts.approval_popups` | `true` | Show a host's pending approvals in this machine's approval popup (see [Host approvals, notices and presence](#host-approvals-notices-and-presence)). Global-only. |
| `remote_hosts.completion_notices` | `true` | Type a one-line `[agentctl]` notice into the window that ran `dispatch --host` when the remote worker goes idle, finishes or fails to launch. Global-only. |
| `remote_hosts.notify` | `true` | Raise a desktop notification (subtitle: the host name) when a remote row goes blocked. Global-only. |

##### Host approvals, notices and presence

These need this machine's `agentctl serve` running (`internal/serve/hostwatch`); a host's own phones are unaffected.

- **Approvals.** When a paired host waits on an approval (dispatch, Bash with `bash_preview`, cron, template), the laptop shows it in the same popup a local one uses, on the most recently active tmux client, with the asking agent named `go-engineer (homelab:@4)` and a dispatch's `Host` row. The phone can still answer; the first answer wins, and the other side's popup closes (`display-popup -C`). It needs the controller's `approve` scope. The popup runs in a hidden `agentctl host-approval-popup` process that fetches the approval from the host, recomputes `remoteapproval.PayloadHash` from what it will show and refuses on a mismatch (build skew between the two machines: nothing is shown, answer on the phone), and posts the decision with that hash. Nothing is posted unless the human answers in the popup; a 404 or 409 from the host is logged as answered elsewhere. At most 4 popups run at once; the rest wait in a queue. Host text is cleaned of escape and control characters first.
- **Completion notices.** A remote window this machine dispatched (`remote_parent.controller_id` is this machine's controller ID on that host) that goes idle, done or fails to launch gets one line typed into the dispatching window, e.g. `[agentctl] homelab:@12 go-engineer (issue #42) is done: <recap>; PR <url>. agentctl status peek homelab:@12`. Delivery uses the phone's queue rules (typed while the agent works or idles, refused while a dialog is open and retried every 15s for up to an hour; a notice whose keys were typed is never retried, even when its submission cannot be confirmed, and is audited `ok_unconfirmed`) and only while the window still runs the session that dispatched it. Delivered notices are recorded in `$XDG_STATE_HOME/agentctl/hosts/<name>/notices.json` (0600, keyed by window, session and `state_since`), so a notice missed while the laptop slept arrives once on reconnect and never twice. A window first seen already done or failed is announced only if it got there within 24 hours. Each delivery is audited as `remote_notice` in serve's audit log.
- **Desktop alerts.** A remote row that goes blocked raises a notification through `notify_cmd`, subtitle the host name (`AGENTCTL_NOTIFICATION_TYPE=remote_blocked`, `AGENTCTL_HOST`, `AGENTCTL_REMOTE_WINDOW`).
- **Plan usage.** 5h/7d usage is per Claude account, not per machine, and each machine only learns it from the statusLine payloads of its own windows. Every 60s the laptop GETs the host's own readings (`GET /v1/ratelimits`, `read` scope) into `ratelimits-<account>@<host>.json` next to the local `ratelimits-<account>.json` (0600), and pushes its own to the host (`POST /v1/ratelimits/peer`, `act` scope, controllers only, body limited to 32 KB; readings from the future, outside 0-100% or for an account the receiver has not configured are skipped). Accounts map by name, with the unnamed account and the `~/.claude` account equivalent. `ratelimit.LoadPushedFor` returns the reading with the newest `updated_at` among the local file and the peer files (a tie goes to the local one), with `source` `@<host>` for a peer's, so the cron usage gate on either machine trusts whichever reading is newest. A peer reading never overrides a newer local one, and each side serves only its own readings, never what peers sent it. Readings are filed under the sending controller's name, lowercased with other characters turned into dashes, so two controllers whose names sanitize alike share one peer file. A peer's `updated_at` is clamped to the receiver's clock, and an account matched by name is never overwritten by another account's home fallback. `account list` adds `SOURCE` (`local` or the host the shown numbers came from) and `WINDOWS` (windows per machine on that account).
- **Presence.** Every 20s the laptop tells each host whether the person is at the laptop (`POST /v1/controller/presence {laptop_active}`, `read` scope), from its own activity probe (the one behind `serve.push.quiet_when_laptop_active`). On the host, a controller report of active within 45s counts as laptop activity, so with `quiet_when_laptop_active` on the host holds its phone pushes, approvals included, while the person is at the laptop, and sends them once the laptop goes idle or to sleep. A controller's own reports never feed the activity it reports, so two machines that control each other cannot keep each other active.

Records live in `$XDG_STATE_HOME/agentctl/serve/hosts/<name>.json` (dir 0700, file 0600): URL, pinned CA (`ca_pem`, `ca_sha256`; empty for a publicly trusted host), controller id, Bearer token, scopes, pairing time, the host's version then and the optional `ssh` target (left out when unset, so older agentctl builds read the record unchanged). A record with group or other permission bits, or a symlink, is refused. Calls to a host ignore proxy variables, never follow redirects, and send `Authorization: Bearer` plus `X-Agentctl-CSRF: 1`. Agents cannot read the records (the Read/Grep/Glob guard, and the Bash and Write/Edit rules for the serve state dir) or run `host add|rm|set` (the serve-tamper rule; the CLI also refuses all three when run from an agent session). See [permissions.md](permissions.md#built-in-guards) for the residual risk.

### cron

Global defaults for `agentctl cron`, scheduled agent runs (design: [design/cron.md](design/cron.md)). **Every key is global-only**: a `cron` block in a project-local config is ignored with a warning, and the jobs themselves live only in `~/.config/agentctl/schedules.json` (0600), so nothing a cloned repository ships can create or loosen a recurring autonomous job.

| Key | Default | Description |
|---|---|---|
| `cron.enabled` | `true` | Kill switch. `false` makes `agentctl cron tick` a no-op (it still stamps its last-tick time). |
| `cron.min_interval` | `15m` | `cron add` rejects a schedule whose fires, measured over the next 50, come closer together than this. |
| `cron.max_concurrent` | `2` | Active scheduled windows across all jobs: live, not done, run not ended, not died on an API error and not past the job's `timeout`. A fire past the cap is recorded as `skipped:concurrency` with the holding windows in its note. |
| `cron.skip_if_usage_above` | `{"five_hour": 80, "seven_day": 90}` | Skip a fire when the statusline-pushed 5h or 7d used percentage of the account the job runs under is at or above this. The account resolves as for `dispatch` (the job's `account`, `agents.<name>.account`, `account_rules` on the repo root, `default_account`); a hot account is skipped, never swapped for another. Missing data, or data older than 6h, counts as unknown: the run goes ahead and the run log says so. A job's own `skip_if_usage_above` overrides per field. |
| `cron.catchup_window` | `6h` | With `catchup: latest` (the default), the most recent missed fire still runs if it is at most this late; older ones are recorded as `skipped:catchup`. |

Jobs (`agentctl cron add <name> --schedule '30 7 * * 1-5' --agent A --dir D (--prompt T | --prompt-key K | --prompt-file F | --template N)`) take `[--no-worktree] [--model] [--effort] [--backend] [--account] [--timeout 45m] [--overlap skip|allow] [--catchup latest|none]`. Schedules are 5-field cron in local time, or `@hourly`/`@daily`/`@weekly`. `--at 'YYYY-MM-DD HH:MM'` (local time, or RFC3339) instead of `--schedule` makes a one-shot (exactly one of the two). `harness` (`claude`) is the only accepted harness. `mode` is `window` (dispatch the prompt, the default) or `improve` (see below). `--prompt-file` and `--prompt-key` are copied into the job when it is added or edited; see [pinned prompt keys](#pinned-prompt-keys).

**Pinned prompt keys.** `cron add|edit --prompt-key K` stores the key's text in the job's `prompt` and records K in `prompt_source_key`, a label for `cron list` (`key K (pinned)`), the hub card and the phone ("copied from context key K"). Fires run the stored `prompt` and never read the context store, so a later `agentctl context set K` (which is not gated) cannot change what an approved job runs; to take a new version of the key, run `cron edit <job> --prompt-key K` again (gated). From an agent session the stored text is the text the approval popup showed: the hook records it on approval as a single-use, 2-minute marker in `<state dir>/dispatch-approvals/` (keyed by window and the command's arguments), and the CLI stores that copy instead of reading the key a second time, so the key cannot change between the popup and the write. Without that marker (no popup was shown, it expired, or the command's words expand) the CLI refuses `--prompt-key` from an agent session. The gate denies `--prompt-key` on a line that changes directory or environment before the cron command (`cd`, `env -u AGENTCTL_SESSION_ID ...`, `VAR= agentctl ...`), since that could hide the agent session from the CLI; only `agentctl` commands (such as a literal `context set`) may precede it; a person in a plain shell gets the key's current text. Editing a pinned prompt's text in the hub or the phone drops `prompt_source_key`. A binary from before this change ignores `prompt_source_key` and runs `prompt`. The hub and the phone pin a key the same way when a job (or a duplicate of a legacy job) names one newly.

**Unpinned (legacy) jobs.** A job written before keys were pinned has only `prompt_key`, and its fires still read the key at every fire, so existing jobs keep running. It is marked `key K (UNPINNED)` in `cron list` with a line under the table naming the job and the pin command, `agentctl health` warns about each one, and the hub card, the phone card and the approval popups (`resume`, `run --force`, an `edit` that leaves the prompt alone) say UNPINNED. Nothing pins them automatically: `cron edit <job> --prompt-key <key>` pins one, through the approval popup, so a human approves the text that gets stored. An edit that does not touch the prompt leaves the job unpinned.

**One-shot jobs.** `--at` (job field `at`, RFC3339) fires once when the time plus the job's jitter comes, under the same catch-up, overlap, `max_concurrent` and usage-gate rules as a scheduled fire (`min_interval` does not apply). The time must be in the future. A gate skip leaves the job pending for a later tick; past `catchup_window` (or the 5-minute grace with `catchup: none`), or when it was paused past its time, it expires (`skipped:catchup`). A launch attempt, fired or failed, completes it: `state: completed` with `completed_at`, `result`, `run_window`, `run_session`, `run_session_id` (expired: `state: expired`). Done one-shots stay listed (`done, fired Tue 1 Dec 09:01`, `expired, missed ...`), never fire again, and are pruned 30 days after completion. `cron run` fires a pending one early and completes it; `cron run` and `cron resume` refuse a done one: `cron edit <name> --at ...` resets it to pending. Details: [design/cron.md](design/cron.md#6a-one-shot-jobs---at).

**History of a job.** `runs.ndjson` records job changes as well as runs: `created`, `edited`, `paused`, `resumed`, `deleted` (from the CLI, hub and phone) and `pruned` (the tick), each with a snapshot of the definition (schedule or at, agent, dir, account, mode, model, and the prompt source with a 200-character excerpt, never the full prompt) and who made it (`window` with the window and session ID, `hub`, `phone`, `cli`, `tick`). `agentctl cron runs <name>` shows them, also for a deleted job, and `agentctl cron list --all` adds deleted jobs (ENABLED `deleted`, LAST their last run). They never count as a job's last run or toward the health failure check.

**Improve jobs.** `--improve-fleet` (shorthand for `--mode improve`, also `cron edit`) schedules a fleet improve run instead of a prompt: at fire time the job goes through the same launch as `agentctl improve --fleet --since <window>` (history start snapshot, rationale path, end snapshot and the summary push when the improve window stops or goes away), unattended (worker permission mode `auto`, unfocused), in the job's project session. It honours the job's `model`, `effort`, `backend`, `account`, `timeout`, `skip_if_usage_above` and `overlap`, and records `scheduled_by` and the session ID like any job. No prompt is needed; `--prompt`, `--prompt-key` or `--template` adds a theme or template body. `--agent` defaults to `fleet-improver`. The evidence window is the gap between two fires of the schedule (24h for a daily job, floored at 1h, capped at 30d). An improve job cannot use `overlap allow` (runs share the history stores), and no run starts while another improve run is live. Example: `agentctl cron add fleet-improve --schedule "0 22 * * *" --dir ~/code/personal/agentctl --improve-fleet --model opus`. Housekeeping prunes `<state dir>/improve/<run-id>/` after 90 days; a run whose window is still alive is not closed out until it is gone (or 12h).

**Template jobs.** `--template <name>` (job field `template`) runs a [prompt template](#prompt-templates), read at every fire from the job dir's project (project shadows global) through the `dispatch --template` path. Exactly one of `prompt`, `prompt_key` (legacy only) and `template` is set. `--agent` is optional with a template: the job's `agent`, `model` and `effort` win, and the template's fill the ones left empty. The job's `dir` is required and always used (it is where the template is looked up), so a template's `dir` does not apply to cron. `add`, `edit`, the hub and the phone check that the template resolves from the job dir (and names an agent when the job does not). A template deleted later is not a silent skip: the list and the overview mark the job invalid (`template "X" not found`), and a fire (or `cron run`, with or without `--force`) is recorded in `runs.ndjson` as `failed:template` with the reason in the note. `cron list` has a PROMPT column (`template X`, `key K (pinned)`, `key K (UNPINNED)` for a legacy job, or the start of the prompt). `cron edit --template N` switches a prompt or key job to a template, and `--prompt`/`--prompt-file`/`--prompt-key` switch it back.

**Editing.** `agentctl cron edit <name>` takes the same flags as `add`, all optional: only the flags given change (`--model ""` clears a field, `--worktree`/`--no-worktree` switch worktrees, `--prompt`/`--prompt-file` replace a prompt key or template, `--prompt-key` replaces an inline prompt or template with the key's text, or pins a legacy key job, and `--template` replaces either). The name cannot change, since jitter, fire state and run history are keyed on it; to rename, add a copy and remove the old job. An edit keeps the job's fire state unless the schedule changes: then `last_fire` is re-seeded to now, like `resume`, so a new schedule never fires for a time before the edit (a missed slot of the old schedule is dropped, not caught up). Run history is never touched by `edit` or `rm`, and `rm` leaves any window the job launched alone. `add`, `edit`, `pause`, `resume` and `rm`, the hub and the phone all go through one editing path (`internal/cronedit`): every write takes a flock on `<state dir>/cron/jobs.lock` around reading and rewriting `schedules.json` (0600, atomic replace), so concurrent writers never lose each other's change; a write that re-seeds fire state also takes the tick lock and seeds before it saves, so a running tick sees either the old job or the new job with its new `last_fire`. A missing `schedules.json` is an empty list.

**Approval.** When an agent runs `agentctl cron add`, `cron edit <name>`, `cron resume <name>` or `cron run <name> --force` through Bash, the approval popup opens (always, regardless of `dispatch_approval`; `--help` lookups run directly pass): job name, the schedule with its words and next fire (`30 7 * * 1-5 (weekdays 07:30), next: Wed 18 Nov 07:31`, or `once, Tue 1 Dec 09:00` for `--at`), agent, dir, account, harness, mode, worktree, timeout and the prompt. `resume` and `run --force` show the stored job; `edit` shows the job as it will be after the edit, which fields change, and whether the schedule restarts. Plain `cron run` is not gated: it honors overlap, `max_concurrent` and the usage gate, so it is an early fire of an already approved job. Behind a wrapper (`xargs`, `find -exec`, `timeout`, `VAR=`), which could append `--force`, it is gated as `run --force`. The gate fails closed: a `--prompt`, `--at`, `--dir`, name or other shown value using `$`, backticks or backslashes (so `--at "$(date ...)"` is denied; pass the literal time), an `--at` in the past or combined with `--schedule`, a `resume` or `run --force` of a done one-shot, an unset `--prompt-key`, an unreadable `--prompt-file`, an invalid schedule, or more than one gated cron call in one Bash command is denied with the reason. A `--prompt-key` on `add` or `edit` shows the key's content, which is exactly what gets stored (see [pinned prompt keys](#pinned-prompt-keys)); `resume`, `run --force` and a prompt-less `edit` of a legacy unpinned job show the key's current content marked UNPINNED with the pin command. A `--template` on `add` or `edit` is resolved from the job dir (a relative `--dir` against the payload `cwd`) and its full prompt, scope and path are shown, with the agent, model and effort it fills marked `(from template)`; a template that does not resolve, a template name using shell expansion, `--template` combined with another prompt flag, or a line that changes directory first is denied. `resume`, `run --force` and an `edit` that leaves a template job's prompt alone show the stored template's current prompt, or say that it is missing (fires fail until it exists). A template can change after approval only through an approved `agentctl template edit`. The phone gets the same approval (kind `cron`). Agents cannot write `schedules.json` or `<state dir>/cron/` directly: the Bash validator denies redirects, write commands and interpreters that name them, and `hook-pre-tool` denies `Write`/`Edit`/`MultiEdit`/`NotebookEdit` on them. Reading them (`cat`, `jq`) is allowed; `agentctl cron list` is the intended read path. Arguments of `agentctl` commands (say, a `context set` value that mentions `schedules.json` and `tee`) are not inspected; only real shell write targets are. Like the serve rules, this is a speed bump, not a sandbox.

**Prompt source on the phone and the hub.** Both Schedules forms offer the prompt source: Prompt or Template on the phone, a Source row (Own prompt or Template, keys or a click) in the hub. Template is a picker of the templates the job's project sees (`GET /v1/templates?dir=` on the phone, `prompttemplate.List` in the hub) with the template's prompt shown read-only; the agent then has a "from the template" choice (the default for a new job), and an explicit agent, model or effort still wins. The card and the review show the template's prompt, and a job whose template is gone shows as invalid. In the hub form, an Own prompt job also has a "Start from" picker (only when the project sees templates): Enter copies the template's prompt into the editor and fills agent, model and effort from its frontmatter for fields you have not touched (asking y/n first when the prompt already has text); the job then saves as an ordinary own-prompt job. The Template source is labelled "Template (linked, not editable)" and keeps the live link.

**Hub.** The hub shows the same list on each project group's Schedules tab (`Sessions · Schedules M` next to the project name, `T` or a click flips it; jobs of projects with no session in a collapsed block at the bottom), a job card and a create/edit form with the same picker and review, calling `internal/cronedit` in process (serve need not run); see [keybindings](keybindings.md#hub-list-keys).

**Schedules API** (`agentctl serve`, for the phone and any client; the hub calls the same core in process). Reads need a paired device; writes are phone-only write routes like `/v1/dispatch` (a phone's device cookie, never a controller token, `serve.allow_write`, the `X-Agentctl-CSRF: 1` header, the per-device rate limit, a JSON body of at most 64 KB, and an audit line with the job name, agent and project but never the prompt). The `schedules` feature is advertised in `/healthz`.

| Route | Body | Response |
|---|---|---|
| `GET /v1/schedules` | | `enabled` (`cron.enabled`), `scheduler_installed` (false: "run agentctl cron install"), `throttles` (`min_interval`, `max_concurrent`, `catchup_window`, `skip_if_usage_above`), `active`, and `jobs`: per job `name`, `job` (the stored job; a one-shot has `at` and, once done, `state`), `enabled`, `invalid`, `schedule_error`, `words` (a one-shot's `once, ...`/`done, ...`/`expired, ...` summary), `simple`, `next_fire`, `running`, `windows` (`window_id`, `session`), `last`, `failed_last`, `recent` (5 runs, newest first). Sorted failed, running, by next fire, paused last. |
| `GET /v1/schedules/{name}` | | One job as above plus `next_fires` and `next_fires_text` (the next 3, jitter included, local time; empty when paused), `runs` (20, newest first) and, for a legacy unpinned `prompt_key` job, `prompt_resolved` (the key's current text, read-only) or `prompt_key_error`; for a `template` job, `template_resolved` (the template as a fire reads it now: `name`, `prompt`, `agent`, `model`, `effort`, `scope`, `path`) or `template_error`. |
| `POST /v1/schedules/preview` | `{"job": {...}, "simple": {...}?, "original": "name"?}` | No side effects: `job` (normalized), `schedule`, `words`, `simple`, `next_fires` and `next_fires_text` (3, jitter included, local time), `time_zone`, `errors` (`[{field, message}]`), `valid`, and `changed` when `original` names the job being edited. |
| `POST /v1/schedules` | `{"job": {...}, "simple": {...}?}` | Create; the job's card. |
| `PUT` or `POST /v1/schedules/{name}` | same | Replace the job (name immutable; an omitted `enabled` keeps the stored value); the card plus `changed` and `reseeded`. Send `prompt` with an empty `prompt_key` to turn a key job into an inline one (a `prompt_key` the stored job does not already have is pinned: its text is copied into `prompt` and the key kept as `prompt_source_key`), and `template` with no `prompt`/`prompt_key` to make it a template job (`agent` may then be empty). |
| `POST /v1/schedules/{name}/pause`, `/resume` | `{}` | The card. |
| `POST /v1/schedules/{name}/run` | `{}` | Plain `cron run` (overlap, `max_concurrent` and the usage gate apply; there is no force): `fired`, `result`, `reason`, `window_id`, `session`, `entry`. A skip or failed launch is a 200 with `fired: false`. |
| `DELETE /v1/schedules/{name}` or `POST .../delete` | `{}` | `{"ok": true}`; history kept. |

`simple` is the schedule picker's model, `{"kind": "hourly"|"daily"|"weekdays"|"days", "minute": M, "hour": H, "days": [0-6]}` (0 = Sunday); it renders only `M * * * *` and `M H * * D`, and a job's `simple` is present only when its expression round-trips exactly, so anything else stays a raw (Custom) expression and is never rewritten. Validation errors on a save are a `422` with `{"error", "code": "invalid", "fields": [{field, message}]}`; field names are the job's JSON keys. On top of the CLI's checks (job rules, `min_interval`, existing dir, agent discoverable from the dir), serve requires a new or changed `dir` to be a running project's dir (as `/v1/projects` lists), the prompt to have no control characters and at most 32000 characters, and a `prompt_key` to resolve. Jobs carry `prompt_source_key` (the key a pinned prompt was copied from; display only). A job named `preview` cannot be updated with `POST` (use `PUT`). Run now executes `agentctl cron run --json -- <name>` as a subprocess (bounded at 2 minutes, one per job at a time), so the project binding stays out of the server process.

`agentctl cron install` writes `~/Library/LaunchAgents/com.blsmth.agentctl.cron.plist`, which runs `agentctl cron tick` every 60 seconds with a PATH covering the current `claude`, `tmux` and `gh` and a UTF-8 locale (on Linux it installs `agentctl-cron.service` plus `agentctl-cron.timer` as systemd user units, `OnCalendar=*-*-* *:*:00`, `KillMode=process`; `cron install --crontab` prints a crontab line instead, and `agentctl health` / `cron list` check for the timer file). Each tick takes a flock on `<state dir>/cron/tick.lock`, records `last_fire` per job in `cron/state.json` before launching (a crash cannot fire twice), waits a deterministic 0-90s per-job jitter, and launches through the same path as `agentctl dispatch --prompt`: a worktree per fire (`.worktrees/cron-<job>-<YYYYMMDD-HHMM>`, unless `worktree: false`), a detached project session if none is running, and `scheduled_by` in the window's record. `overlap: skip` (default) skips a fire while the previous run's window is still active. A window stops being active (for overlap and `max_concurrent`, and in `cron list`'s `(N active)`) once it is done, its run finished a turn, a turn ended in an API error (expired login, rate limit, server error) or it is past its job's `timeout`; it stays open so you can look, and a human resuming it does not make it count again. A job `timeout` sends `C-c` to the window and leaves it idle with a `timeout` attention and a desktop notification; it never kills it. A run that already died on an API error gets no `C-c`; its `timeout` entry reads `idle with error: <error>; no longer counted`. It applies only to the first unattended run: once the window finished a turn, the timeout no longer applies. Details: [design/cron.md](design/cron.md). Every decision is appended to `cron/runs.ndjson` (`agentctl cron runs [<name>]`). `agentctl cron list` shows the next fire, last result and throttles; `agentctl health` reports whether the ticker is loaded, the last tick's age, and jobs whose last 3 launches failed.

### models

Teach agentctl about a new model without a release, and tune context-window warnings.

| Key | Default | Description |
|---|---|---|
| `models.default_context_window` | built-in | Window for models that match nothing in the registry. |
| `models.context_warn_pct` | `75` | Context % where the warning fires (clamped to 10-100). |
| `models.context_critical_pct` | `90` | Context % where the critical state fires. If warn >= critical both revert to defaults. |
| `models.reserve_output` | `true` | Subtract the model's max-output reserve from the usable window. |
| `models.overrides` | none | Map of model name (or prefix) to `context_window`, `max_output`, `short`, `input_per_mtok`, `output_per_mtok`, `cache_read_per_mtok`, `cache_create_per_mtok`. Zero fields fall through to the built-in value (a price field replaces the whole rate card, including any long-context tier). See [Pricing and cost](#pricing-and-cost). |

`agentctl models` prints the resolved registry.

### Pricing and cost

One table prices everything: `internal/tokens`. `tokens.Lookup(model)` resolves, in order, a `models.overrides` entry, the cached Nous catalog (exact id such as `openai/gpt-6-astra`), the built-in Anthropic table, then a family fallback (`opus`/`sonnet`/`haiku`/`fable` substring) at the **newest** generation's rates. Anything else is **unknown**: its cost is shown as `?` and excluded from totals (with a count of excluded sessions), never priced as Sonnet.

- **Anthropic built-ins** (per MTok, input / output / cache read / 5m cache write): Opus 5.5 `4 / 20 / 0.20 / 5`, Sonnet 5.5 `2 / 10 / 0.10 / 2.50`, Haiku 5.5 `0.10 / 0.50 / 0.01 / 0.125`, Fable 5.2 `8 / 40 / 0.20 / 10`, Fable 5.1 `10 / 50 / 0.25 / 12.50`, Fable 5 `10 / 50 / 1 / 12.50`, Opus 5 and 4.5-4.8 `5 / 25 / 0.50 / 6.25`, Sonnet 5 `2 / 10 / 0.20 / 2.50`. Refresh from <https://platform.claude.com/docs/en/about-claude/pricing>.
- **Long-context tier.** A model may carry a threshold and alternate rates, applied **per request** when its prompt (input + cache read + cache write) exceeds the threshold. Haiku 5.5 bills a request over 100,000 prompt tokens at `0.50 / 2.50 / 0.05 / 0.625`. Session totals are therefore summed per request (turn), never from aggregate token totals; aggregates are used only when a session has no per-turn data (the `.meta.json` sidecar), where tiers cannot apply. A `models.overrides` price field replaces the whole rate card, including the tier.
- **Nous Portal.** `agentctl dispatch` caches the catalog (`GET /v1/models`) as `nous-models-*.json` in the runtime dir, now including each model's `pricing` ($/token strings: `prompt`, `completion`, `input_cache_read`, `input_cache_write`). Pricing is converted to per MTok and read lazily, once per process, from that file; nothing on a hot path touches the network. A missing or zero `input_cache_write` bills cache writes as input; a missing or zero `input_cache_read` means the model does not cache, so cache reads bill at the input price. A `:free` variant not in the catalog is $0. `agentctl cost` refreshes the cache (3s timeout) when it meets an unpriced model and a nous backend is configured. A cache written by an older agentctl has no pricing and is refetched on next use.
- **Machine-wide price cache.** The runtime-dir file is per project and expires after 10 minutes, so it is often missing. Whenever a catalog is fetched it is therefore also written to `<stateDir>/pricing/nous-<hash>.json` (dir `0700`, file `0600`, atomic rename), one file per catalog base URL. Pricing reads that copy as well as the runtime-dir files, merging them with the newest file winning per model, and uses the last good copy whatever its age: the 10-minute TTL applies only to the model check at dispatch. Keeping it fresh needs no action: when `hook-title` runs (titles on) and the newest copy is over 24h old it refreshes the cache, at most once a day across the machine (a flocked `pricing/refresh.stamp`; the claim is taken before the request, so a failing backend is not retried within the day). That refresh is silent and never fails the hook.
- **Overrides always win**, so you can price a model the catalog lacks:

  ```json
  { "models": { "overrides": { "openai/gpt-6-astra": { "input_per_mtok": 10, "output_per_mtok": 50, "cache_read_per_mtok": 1, "cache_create_per_mtok": 12.5 } } } }
  ```

- **Billing class.** Each session is `metered` (Nous: real money), `sub` (Anthropic via the Claude subscription: the dollars are API-equivalent value, not a charge) or `free` (Ollama: always $0). The backend is recorded per session by the SessionStart hook (a small file under the session data dir, since the window state is deleted when the window closes) and classified with the global `backends` kind. Sessions recorded before this existed fall back to the model: `claude-*` is `sub`, a catalog model is `metered`, a bare non-Claude tag with an Ollama backend configured is `free`, anything else is unknown (`?`).
- **Message de-duplication.** Claude Code writes one JSONL line per content block, repeating the response's `message.id` and usage. Usage and turn counts are taken once per message id; counting every line overstates tokens by about 1.5x.

#### `agentctl cost prices`

```sh
agentctl cost prices                 # every known model
agentctl cost prices qwen            # models whose id contains "qwen"
agentctl cost prices --refresh       # fetch every nous backend's catalog first
agentctl cost prices opus --json
```

One row per matching model: id, input and output $ per 1M tokens, cache read and cache write when the model has distinct prices, the **source** (`config`, `catalog`, `built-in`, `family`, `free`, or `unknown`; resolved by `tokens.Lookup`, so the precedence above applies) and, for catalog rows, the age of the cache file. A filter that matches no known id is looked up as a model id itself, which shows the family fallback or `unknown` rather than an empty table. `--refresh` fetches the catalog of every `nous`-kind backend (the key comes from the backend's `api_key_cmd` or `agentctl backend login`, never env or config; the catalog is requested without a key if none resolves) and rewrites the cache; unreachable backends are reported and the cached prices are still shown, with a non-zero exit when nothing refreshed. With `--json`, an unknown price is `null`.

#### `agentctl cost`

```sh
agentctl cost                      # sessions from the last 7 days
agentctl cost --since 36h --metered
agentctl cost --by model           # or agent | day | project | account
agentctl cost --since 5h --sort cost --top 10   # the 10 most expensive recent sessions
agentctl cost --account personal   # only transcripts found under that account
agentctl cost <session-id>         # per-model breakdown for one session
agentctl cost --json
```

`agentctl cost` is the default subcommand (`agentctl cost report` is the same), so existing invocations are unchanged.

Columns: DATE, PROJECT, ACCOUNT, AGENT, TITLE, MODEL, BILLING, TURNS, CACHE READ, OUTPUT, COST (plus `%` with `--sort cost`). ACCOUNT is the account whose config dir holds the transcript (`-` when none). TITLE is the window's short title (manual or generated), else its first prompt, cut to about 30 characters; it is looked up read-only (no network, no LLM) by session ID in windowstate and `restore.json` of this project and every live session's project, and in the closed-window ledger, so closed windows keep their title. Sessions with no window record (plain `claude` runs) have a blank title. `--sort` orders sessions (default `date`, oldest first); `cost`, `turns` and `tokens` rank biggest first. `--top N` lists only the first N after sorting (the newest N for `date`) and prints `showing N of M`; the totals always cover every matching session. With `--sort cost` the `%` column is each row's share of the total cost, since relative weight is what matters for a plan limit; with `--by`, groups are ordered by cost. `sub` costs are API-equivalent dollars, not plan usage; the footnote under the table says so, and they are the best available proxy for how much of the plan limit a session used. `--json` rows carry `title`, `account` and (with `--sort cost`) `share_pct`; the report carries `matched` and `shown`. The totals row has `metered` (the number that matters) and `sub` subtotals; sessions with unknown pricing show `?` and are excluded, with a count. `agentctl usage` stays token-only and the sessions browser (`agentctl sessions --tui`) uses the same pricing (they show `?` for unpriced models). With `--json`, an unknown cost is `null`.

**Background LLM calls.** agentctl's own LLM requests (short titles today) are invisible in a Claude Code transcript, so every call made through the Nous client is appended to a ledger: `<stateDir>/llm-usage/usage-<YYYY-MM>.ndjson` (UTC month, file `0600`, one `O_APPEND` write per line under a flock so concurrent hooks never interleave). A line has `ts`, `feature` (`titles`), `backend`, `model`, `prompt_tokens`, `completion_tokens`, `cached_tokens` (when reported; `prompt_tokens` includes them), `cost_usd`, `window`, `project`, `ok` and, on failure, `error` (`no_key`, `no_credits`, `timeout`, `network`, `http_<status>`, `decode`, `no_choices`, `invalid_completion`). Failed calls are logged too. `cost_usd` is priced through `internal/tokens` when the line is written, and is `null` when the response had no usage block or the model has no known price: never a guessed default. Housekeeping deletes ledger files not modified for 90 days. `agentctl cost` prints these under a separate **Background LLM calls** heading (calls, failed, prompt/cached/output tokens, cost; `+?` marks calls with no price) over the same `--since`, grouped by `--by model`, `day` or `project` (`--by agent` shows the total only); `--json` carries it as `background_llm` and never folds it into the session totals.

**Statusline cost.** Claude Code's pushed `cost.total_cost_usd` comes from its own Claude price table, so for a non-`claude-*` model id (Nous, Ollama) it applies Claude rates to foreign token counts. agentctl hides it for those models and does not store it; use `agentctl cost`. (Not verified against a live non-Anthropic session here: JSONL logs carry no `total_cost_usd`, only the statusline payload does.)

### Agent-to-agent messaging

Agents talk to each other with Claude Code's native cross-session tools, `ListAgents` and `SendMessage` (Claude Code 2.1.224+), not through agentctl. Every agentctl launch passes `-n <name>` so sessions are findable: dispatched worktree agents use the worktree slug plus the window's [nick](dispatch.md#session-names-and-nicks) (for example `agent-go-engineer-issue-42-proud-raven`), bare launches use `<agent>-<project>-<N>-<nick>`, where `N` is the agentctl instance number (`brandon:30` gives `brandon-agentctl-30-proud-raven`; the first window counts as 1) and the nick, an `<adjective>-<noun>` pair unique among live windows, makes the name unique machine-wide, so no two windows ask Claude Code for the same name (it silently renames duplicates). The name is stored in the window's `session_name` and reused on restore and resume, except that the legacy shared `<agent>-<project>` name, or a name another restored window already took, is regenerated from the window's instance number and its nick. The statusline push carries `session_name`, the `--name` or `/rename` value (an AI-generated title when none was set, so it is ignored for windows launched without `-n`); when it differs from the recorded one (a `/rename`) it replaces `session_name` and the launch-time name moves to `requested_session_name`. Names are only a hint: a worker is told its orchestrator by tmux window and pane ID (`@534.%777`, the pane being `main_pane`), matched against the `@N.%P` suffix of its ListAgents location, because the tmux session prefix of that location changes when the hub links windows. The name is included only when `session_name_verified` is set.

If an agent's `.md` frontmatter has a `tools:` list, Claude Code hides any tool not on it. Add `SendMessage` and `ListAgents` to that list; `agentctl dispatch` prints a warning naming the file when either is missing. Agents with no `tools:` line get every tool.

agentctl delivers no messages into a session. A worker reports with `SendMessage`; an orchestrator that wants to know when a worker finishes or exits subscribes right after the dispatch with `SendMessage` to the worker's session, `notify_when_idle: true` and no message (a pure subscription), for a one-shot notice when it next goes idle or exits. A worker stuck on a permission prompt, or a launch that died, shows in `agentctl status list` and the hub. Projects that used the old mailbox may still have a `.agentctl/inbox/` directory; nothing reads it, and it can be deleted.

## Per-agent settings

Under `agents.<name>`. Defaults for a new agent: `alerts: true`, `alert_config.blocked: true`, `alert_config.idle: true`, `cross_context: true`.

| Key | Type | Default | Description |
|---|---|---|---|
| `alerts` | bool | `true` | Master switch for this agent's notifications. |
| `alert_config.blocked` | bool | `true` | Notify on Working to Blocked (needs approval, including a pending dispatch/cron/bash approval popup), and when a window starts needing attention (the `!` state: it asks you something, looks stuck, missed an approval, or a review verdict needs you; see [needs attention](monitor-architecture.md#needs-attention)). |
| `alert_config.idle` | bool | `true` | Notify on Working to Idle (done). |
| `alert_config.gone` | bool | `false` | Reserved; no notification uses it yet. |
| `cross_context` | bool | `true` | Inject the issue's `ticket-<owner>__<repo>-<N>-spec` context entry ([repo-scoped](dispatch.md#ticket-spec-keys)) into `dispatch --issue` launches. Global-only (a project may only switch it off). The removed `context_keys` key is ignored in old configs. |
| `dir` | string | empty (portable) | Fixed working directory. Global-only. |
| `model` | string | inherit | `sonnet`, `opus`, `haiku`, or a full model name. |
| `effort_level` | string | unset | `low`, `medium`, `high`, `xhigh`, `max`, or `auto`. |
| `permission_mode` | string | `auto` for worker dispatches; unset otherwise | Value passed to `claude --permission-mode`. Worker dispatches (`--issue`, `--prompt`, `--prompt-key`, `--review-pr`) default to `auto`; interactive modes (bare, discuss, triage, review) get no flag unless set. One of `acceptEdits`, `auto`, `bypassPermissions`, `manual`, `dontAsk`, `plan`; an unknown value logs a warning and falls back to the default. `agentctl launch --permission-mode <mode>` overrides it for a single launch (unknown values are rejected); the hub's "new" action launches with `--permission-mode auto`. |
| `max_thinking_tokens` | int | `0` (default) | Thinking budget. |
| `blocked_commands` | string[] | none | Substrings that deny matching Bash commands. |
| `blocked_patterns` | string[] | none | Regexes that deny matching Bash commands. |
| `allowed_permissions` | string[] | none | Permission globs to pre-approve, e.g. `WebFetch(*)`. Passed to Claude Code via a generated per-agent `--settings` file. |
| `auto_accept` | bool | `false` | Auto-accept permission prompts through the PreToolUse hook. Use with care. |
| `bash_preview` | bool | inherit | Overrides the global `bash_preview`. |
| `auto_reclaim_worktree` | bool | `true` | On a terminal session end, remove this agent's worktree and window if it is empty or landed. Set `false` to opt out; `git worktree prune` and `agentctl cleanup` are unaffected. |
| `work_journal` | bool | inherit | Enable journaling for this agent (needs `llm.provider`). |
| `backend` | string | none | Name of a `backends` entry to launch this agent against instead of Anthropic. Global-only. |
| `account` | string | none | Name of an `accounts` entry this agent launches under. Global-only. |
| `harness` | string | `claude` | Agent program to run this agent on: `claude` (Claude Code), `pi` or `codex`. Wins over a `harness:` line in the agent definition's frontmatter; `agentctl dispatch --harness` and `agentctl launch --harness` win over both. An unknown name fails the launch. Global-only. See [Harnesses](#harnesses-claude-code-pi-and-codex). |
| `dispatch.on_complete` | string | inherit | Per-agent completion command. Global-only. |
| `hooks` | object | none | Per-agent lifecycle hooks. Global-only. |

```json
{
  "agents": {
    "go-engineer": {
      "model": "sonnet",
      "auto_reclaim_worktree": false,
      "allowed_permissions": ["WebFetch(*)"]
    }
  }
}
```

### Agent frontmatter `role`

An agent definition can declare `role: orchestrator`, `role: reporter`, or `role: worker` (the same as leaving it out) in its frontmatter. There is no config key. An `extends` child inherits the base's role unless it sets its own; an unknown value is logged and ignored. `agentctl agents lint` errors on an agent that orchestrates (its `tools:` include `Agent` or `SendMessage`, or are unset, and its body runs `agentctl dispatch`) without this role, and warns on an unknown value.

#### `extends`

`extends: <base>` in an agent's frontmatter makes it a child of another agent. The child inherits the base's `description`, `harness` and `role` (and its configured `dir` and `model`) unless it sets its own. The base must be a different file that does not itself extend anything; a base name that is a symlink in `~/.claude/agents` is not followed. An unresolvable base is logged and the child launches on its own; `agentctl agents lint` reports it, and a base a launch refuses (see below), as an error with the reason.

Claude Code's `--agent <name>` loads only the child's own file, so agentctl puts the base's body in the launch's system prompt file, under `## Base agent: <base>`, with a note that the child's own definition (loaded by Claude Code, earlier in the system prompt) overrides it where they conflict. The child's body is not repeated. The `@shared` includes of both are expanded once into `## Shared Conventions`. This applies to every launch that uses `--agent`: dispatches (issue, ad-hoc, review-pr, bare), cron jobs, `agentctl launch` and the hub and phone, and improve sessions. On pi, which has no `--agent`, the whole composed body (base, then `## Local Overrides` and the child) is the persona.

A base is never trusted more than the child: a global agent (a regular file in `~/.claude/agents`) only gets a base that is also a regular file there. If its base resolves to a project-local file (a cloned repo's `.claude/agents/<base>.md`, which shadows a global agent of that name) or a registry symlink, the launch prints a warning and the base is not loaded. A project-local child may extend a project-local base; when that base shadows a global agent of the same name, the launch prints a warning naming the file, like a project agent that shadows a global one.

```markdown
---
name: brandon
role: orchestrator
---
```

An orchestrator gets the orchestrator preamble in every mode and never gets worker finishing steps (commit, push, open a PR). The phone's new-session button, or `dispatch --prompt` from a shell with no tracked Claude session, launches it as an interactive `bare` session with the prompt as its first message (no autonomous instructions, but the worker permission mode: `auto` unless overridden); cron jobs, `--prompt` dispatches from another agent session and `dispatch --issue` keep autonomous execution. See [dispatch.md](dispatch.md#orchestrator-agents).

A reporter is a worker that never changes code (a reviewer, researcher or designer). In ad-hoc and `--issue` launches its first message ends with a short report step instead of the commit/push/PR finishing steps: make no commits and open no PR unless the task asks for one, and send the result to the orchestrator with SendMessage (or put it in the final message when there is none). Its orchestrator section leaves out the "stay responsive until the PR merges" paragraph. Everything else, `--review-pr` included, is as for a worker. See [dispatch.md](dispatch.md#reporter-agents).

## Prompt templates

Named, reusable dispatch prompts for tasks you run often. One Markdown file per template: YAML frontmatter (all keys optional) plus a body, which is the prompt.

```markdown
---
description: Review every open PR and post verdicts
agent: code-reviewer
model: opus
dir: ~/code/agentctl
effort: high
---

Review each open pull request in this repo ...
```

Global templates live in `~/.config/agentctl/templates/<name>.md` (`$XDG_CONFIG_HOME/agentctl/templates/`); a project's live in `<project>/.agentctl/templates/<name>.md` and shadow a global one of the same name, like agents. The project is the checkout a `.worktrees/<slug>` worktree belongs to, else the nearest directory with `.git`. Names follow the agent-name rule (letters, digits, `.`, `_`, `-`; no leading `.` or `-`). Unknown frontmatter keys, an invalid `effort` or an empty body make a template unreadable (`template list` warns about it), and a broken project template never falls back to the global one.

| Command | |
|---|---|
| `agentctl template list [--json]` | Templates visible from the current directory, with scope and description. |
| `agentctl template show <name>` | Where a template lives and its file content. |
| `agentctl template add <name> [--description D] [--agent A] [--model M] [--dir D] [--effort E] (--prompt T \| --prompt-file F) [--project]` | Create one (global unless `--project`). With neither prompt flag it opens `$VISUAL`/`$EDITOR` when stdin is a terminal. |
| `agentctl template edit <name> [flags] [--project]` | The given flags patch fields (an empty value clears one; `--prompt`/`--prompt-file` replace the body); with none, opens the editor. |
| `agentctl template rm <name> [--project]` | Remove one. |

**Dispatching.** `agentctl dispatch --template <name>` runs the template's prompt. It is mutually exclusive with `--issue`, `--review-pr` and `--prompt-key`. The template's `agent`, `model`, `dir` and `effort` apply only when the matching flag is unset, so `--agent`, `--model` and `--dir` always win; a template with no `agent` needs `--agent`. `--prompt` with `--template` does not replace the prompt: it is appended under `## Additional instructions from the user`, the phone dispatch sheet's wording. The template is loaded from the current directory's project and the global dir, and its name is recorded in the window's record (`template`) and the first user message.

**Approval.** The dispatch approval popup and the phone card show the template's full prompt (plus any `--prompt` instructions), the template name, and the agent, model and dir it resolves to (sources shown as `template`). The gate fails closed: a template that does not exist or does not parse, a template name using shell expansion, or a command line that changes directory or environment before the dispatch (`cd x && ...`, `VAR=x agentctl ...`) is denied with the reason. A template is a dispatch payload, so agents cannot change one silently: `agentctl template add`, `edit` and `rm` from an agent session always open an approval popup (whatever the dispatch approval mode) showing the file as it will be written, the fields an edit changes, or the content being removed; `list` and `show` are not gated, and a human in a plain shell is never asked. An agent's `add`/`edit` must pass `--prompt` or `--prompt-file` (the editor cannot be shown for approval), and template, dispatch and cron changes must go in separate Bash calls. On the phone a template change appears as a command approval with the file content as its prompt. Direct writes to either templates dir are denied: Bash redirects, write commands and interpreters that name them, and `Write`/`Edit`/`MultiEdit`/`NotebookEdit` on them (`hook-pre-tool`). As with the cron rules, the arguments of `agentctl` commands are not inspected, and this is a speed bump, not a sandbox.

**Hub.** The hub's new-session dropdown (`N`) does not offer templates; launch one with `agentctl dispatch --template`. Authoring stays in `agentctl template`.

**Cron.** `agentctl cron add|edit --template <name>` schedules a template, read at every fire; see [template jobs](#cron).

## Backends (Ollama and Nous Portal)

A backend points Claude Code at an Anthropic-compatible endpoint instead of Anthropic. Two kinds exist, chosen by `kind`: `"ollama"` (the default when `kind` is empty; a self-hosted server) and `"nous"` (the [Nous Research Portal](#nous-portal-kind-nous)). Everything up to the Nous section describes the Ollama kind.

Ollama speaks the Anthropic Messages API, so Claude Code can run against a self-hosted server with only env vars and a model flag. Define named backends globally and point agents at them:

```json
{
  "backends": {
    "fenrir": {
      "base_url": "http://fenrir:11434",
      "model": "qwen3.6:35b-a3b",
      "auth_token": "ollama",
      "max_context_tokens": 131072
    }
  },
  "agents": { "go-engineer-local": { "backend": "fenrir" } }
}
```

| Key | Description |
|---|---|
| `kind` | Empty or `ollama` (this section), or `nous`. |
| `base_url` | Required. An `http`/`https` URL. |
| `model` | Required. Matched exactly against the server's model list. |
| `auth_token` | Dummy token; defaults to `ollama` (Ollama ignores it). |
| `max_context_tokens` | Sets `CLAUDE_CODE_MAX_CONTEXT_TOKENS` so Claude Code knows the context size of a model it does not recognize. `0` leaves it unset. |

For an Ollama backend, a launch sets `ANTHROPIC_BASE_URL`, `ANTHROPIC_AUTH_TOKEN`, an explicitly **empty** `ANTHROPIC_API_KEY` (so a real key cannot leak to the endpoint), `CLAUDE_CODE_MAX_CONTEXT_TOKENS`, and points `ANTHROPIC_DEFAULT_OPUS_MODEL`, `ANTHROPIC_DEFAULT_SONNET_MODEL`, `ANTHROPIC_DEFAULT_HAIKU_MODEL`, and `CLAUDE_CODE_SUBAGENT_MODEL` at the backend model (background tasks and subagents use aliases that do not exist on Ollama). The backend model wins over the agent's `model`; an explicit `dispatch --model` wins over both.

`agentctl dispatch --backend <name>` overrides the agent's backend; `--backend none` forces Anthropic. `agentctl launch` takes the same `--backend`, plus `--model` and `--effort` (`inherit` clears the agent's configured value). The prefix+a popup is filter-first: just type to filter (name prefix ranks above name substring above description/model/backend), `↑↓`/`ctrl+p`/`ctrl+n` move, `enter` launches with the agent's defaults, `tab` opens an options sheet (backend, model, effort, dir, worktree; `ctrl+u` resets to the agent's defaults), `ctrl+r` resumes a recent session, `ctrl+g` jumps to the most recently active running instance, `ctrl+u` clears the filter and `esc` clears the filter, then closes. `space` on Model opens a fuzzy model picker (type any valid model id to use it as typed). On Anthropic it lists the aliases (`opus`, `sonnet`, `haiku`, `fable`) and then every full model id from the built-in registry (plus `claude-*` keys in `models.overrides`) with its price. Ollama model lists are fetched live from the backend's `/api/tags` (2s timeout) and Nous lists come from the cached catalog. Dispatch, improve, resume, and `agentctl restore` all apply the backend. Restore re-resolves the backend name saved with the window; if it no longer exists in config the window is skipped (logged), never relaunched on Anthropic. `agentctl status <window>` and `--json` show the backend.

**Global-only.** `backends` and `agents.<name>.backend` are ignored, with a warning, in a project-local `.agentctl/config.json`. A project that could set `base_url` could silently redirect every prompt and every file the agent reads to an attacker's host. An agent that names an unknown backend logs a warning at load and fails at launch; it never falls back to Anthropic.

**Preflight.** Before launching, agentctl does `GET <base_url>/api/tags` (3s timeout). An unreachable server is a hard error naming the URL. If the response is an Ollama tag list and the model is not in it, the launch fails and lists what is available. Names match exactly: `qwen3.6:35b` and `qwen3.6:35b-a3b` are the same digest but different names. A non-200 or non-Ollama response skips the model check, since it may be another Anthropic-compatible server.

Gotchas:

- **Context length is a server setting.** Ollama defaults to 4096 tokens of context regardless of the model, and the Anthropic-compatible API does not let the client set `num_ctx`. The Claude Code system prompt alone exceeds that, so run the server with `OLLAMA_CONTEXT_LENGTH` set (e.g. `131072`) and set `max_context_tokens` to match.
- **Per-model context without a server restart.** Instead of `OLLAMA_CONTEXT_LENGTH` (which needs a server restart, and on macOS the Ollama app sometimes refuses to quit), bake the context into a derived model. This affects only that model (verified on Ollama 0.40):

  ```sh
  printf "FROM gemma4\nPARAMETER num_ctx 65536\n" > Modelfile
  ollama create gemma4-64k -f Modelfile
  ```

  Then set the backend `model` to `gemma4-64k` and `max_context_tokens` to `65536`. Confirm the context the model actually loaded with via `ollama ps`, or `GET /api/ps` (field `context_length`).
- **Context size floor.** Claude Code's fixed overhead (system prompt plus tool definitions) uses roughly 30k tokens, so 32k of context is too small to be useful; 64k is a practical minimum.
- **Pick a tool-calling model.** qwen3.6 MoE works; deepseek-r1 cannot call tools.
- Ollama sessions are `free`: `agentctl cost` prices them at $0 (billing class `free`), and cost metrics skip unknown models.

### Nous Portal (`kind: "nous"`)

The Nous inference host (`https://inference-api.nousresearch.com`) exposes an Anthropic-style `POST /v1/messages` (undocumented by Nous), so Claude Code can talk to it directly with no proxy.

```json
{
  "backends": {
    "nous": {
      "kind": "nous",
      "model": "qwen/qwen3-coder-next",
      "models": { "haiku": "openai/gpt-oss-120b" }
    }
  },
  "agents": { "go-engineer-nous": { "backend": "nous" } }
}
```

| Key | Description |
|---|---|
| `kind` | `"nous"`. |
| `base_url` | Optional; defaults to the Nous host. A trailing `/v1` is stripped (Claude Code adds it). Must be `https`. |
| `model` | Required. A catalog slug such as `qwen/qwen3-coder-next` or `~anthropic/claude-sonnet-latest`. Slugs may contain `A-Za-z0-9._:/~-`. |
| `models` | Optional per-alias overrides `{opus, sonnet, haiku, subagent}`; each falls back to `model`. Useful for sending Claude Code's background haiku work to a cheaper model. |
| `auth` | `"api_key"` (the default). `"oauth"` is reserved and rejected as not supported. |
| `api_key_cmd` | Optional shell command whose first stdout line is the key (run with `sh -c`, 10s timeout), e.g. `"op read op://Private/nous/credential"`. Takes precedence over the stored key. |
| `max_context_tokens` | Optional. When `0`, the catalog's `context_length` for `model` is used. |
| `auth_token` | **Rejected** for nous. Keys never go in `config.json`. |

**Authentication.** Run `agentctl backend login nous` to enter the key (no-echo prompt; `--stdin` reads it from a pipe for scripting). The key is verified with one paid request (`POST /v1/messages`, `max_tokens: 1`); pass `--no-verify` to skip that. A 401 reports "key invalid or out of credits" and a 404 "model not found". `agentctl backend logout <name>` deletes the stored key, and `agentctl backend status [--verify]` lists each backend's kind, auth mode, and whether a credential exists and where it comes from (never the value).

**Where keys are stored.** On macOS, in the login keychain (service `agentctl`, account `backend:<name>`), written through `security -i` on stdin so the key is never in argv. On other systems, in a `0600` file under `$XDG_STATE_HOME/agentctl/credentials/` (default `~/.local/state/...`, directory `0700`); a file with broader permissions is refused. `api_key_cmd` bypasses the store.

**How the key reaches Claude Code.** The key never appears in tmux argv or env, launch scripts, logs, windowstate, `state.json`, or config. Claude Code gets it by running its `apiKeyHelper`, which agentctl points at the hidden `agentctl backend-token <name>` command (it prints exactly the key and a newline). The helper and `ANTHROPIC_BASE_URL` always travel together in the `--settings` file (named `<agent>@<backend>.json`) (the primary delivery, sufficient on its own, including outside a worktree) and, for worktree launches, as an additional copy in the worktree's `.claude/settings.local.json` (the main checkout's settings file is never written, so your own sessions are not rerouted); the file also blanks `ANTHROPIC_API_KEY` and `ANTHROPIC_AUTH_TOKEN` so a lower settings layer cannot outrank the helper. The launch script unsets `ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN` and `CLAUDE_CODE_OAUTH_TOKEN`. A restore, resume, or `--backend none` launch updates only the agentctl-owned keys of the worktree file (hooks, `apiKeyHelper`, the three env keys, agentctl's deny rules) and keeps everything else, such as permission rules Claude Code saved there, so Nous routing never lingers.

The `ANTHROPIC_AUTH_TOKEN` sentence above applies to the Ollama kind only; a nous launch sets no `ANTHROPIC_BASE_URL`, `ANTHROPIC_AUTH_TOKEN` or `ANTHROPIC_API_KEY` in the window env. It does set the alias model variables, `CLAUDE_CODE_SUBAGENT_MODEL`, `CLAUDE_CODE_MAX_CONTEXT_TOKENS` and `CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS=1`.

**Launch checks.** A nous launch fails, with the fix named, when:

- an explicit `--model` is not a slug (no `/`): otherwise a Claude model name would silently run on your Anthropic subscription.
- `GET <base_url>/v1/models` (3s timeout, cached in the runtime dir for 10 minutes) is unreachable, or `model`, an explicit `--model`, or any `models.*` entry is missing. Up to 10 ids with the same prefix are suggested. A model whose `endpoints` do not list `messages` only logs a warning, since that field is unreliable.
- No key is available (`agentctl backend login <name>`, or `api_key_cmd` configured). Launch only checks availability: `api_key_cmd` is not run and no request is made with the key.
- Any settings layer (managed settings, `~/.claude/settings.json`, `.claude/settings{,.local}.json` in the working directory and its parents) sets a non-empty `ANTHROPIC_API_KEY` or `ANTHROPIC_AUTH_TOKEN` in `env`; the error names the file.

Caveats:

- **Billing.** API keys bill pay-as-you-go credits, not any subscription's included usage. Rate limits depend on your Nous tier; check the Portal for current limits.
- **Verified free models.** `meituan/longcat-2.5:free` works for tool use over `/v1/messages` (verified end to end with Claude Code doing Read, Bash and Write). `stepfun/step-3.7-flash:free` and `upstage/solar-mini4:free` return `400 missing tags` and are unusable.
- **Edge blocking.** Nous sits behind Cloudflare, which returns a 403 HTML page for Go's default User-Agent; agentctl sends `User-Agent: agentctl/<version>` on every request to Nous. `backend login` reports a non-JSON 403 as blocked by the provider edge (WAF), not an invalid key, and an `insufficient_credits_for_paid_model` error as a valid key on an account with no credits (add credits or use a `:free` model).
- **Out of credits.** An HTTP 402 (or the `insufficient_credits_for_paid_model` error) from Nous marks the backend out of credits in `<stateDir>/backends/<name>.json` (`no_credits_since`, `last_checked`), and any later successful request clears it. While the marker is under an hour old, short titles make no requests (no budget spent, no backoff) and dispatches on that backend are refused before launch with the fix, with no paid probe per dispatch; after an hour one request probes again. The first time the marker is set you get one desktop notification (through `notify_cmd`). A `billing_error` stop inside a session on a nous backend sets the marker too and the alert reads "Nous Portal out of credits". `agentctl health` lists marked backends; `agentctl backend status --verify` rechecks (one paid one-token request) and clears the marker if the account works again.
- **Models.** Only models verified to do tool use over `/v1/messages` are supported; the catalog's `endpoints` field is copied from OpenRouter and may be wrong. `anthropic/*` models are the safest bet. Prompt caching behaviour under concurrent agents is unverified, so cost may be higher than the token counts suggest.
- **The agent can read its own key.** It runs as your user, so it can run `agentctl backend-token`, `security find-generic-password`, or read the credential file. The `Bash(*backend-token*)` and `Edit(**/.claude/settings*.json)` deny rule that nous launches add are defence in depth only. Set a spend limit on the Nous key.
- **Cost.** Nous sessions are priced from the catalog (`agentctl cost`, billing class `metered`). The statusline hides Claude Code's pushed cost for non-Claude models because Claude Code prices them with Claude rates.

## Accounts (multiple Claude logins)

Each account is one Claude Code config dir (`CLAUDE_CONFIG_DIR`) with its own login. Claude Code runs the login (`claude auth login`) and stores and refreshes the token itself, keyed per dir; agentctl only chooses which dir a window gets and never reads, copies or passes credentials. Design: [design/accounts.md](design/accounts.md).

```json
{
  "accounts": {
    "ll":       {"config_dir": "~/.claude",          "label": "Lincoln Loop (Team)"},
    "personal": {"config_dir": "~/.claude-personal", "label": "Personal (Max)"}
  },
  "default_account": "ll",
  "account_rules": [
    {"path": "~/code/ll/**",       "account": "ll"},
    {"path": "~/code/personal/**", "account": "personal"}
  ],
  "agents": {"brandon": {"account": "personal"}}
}
```

- `accounts.<name>.config_dir` must be absolute or start with `~/`. Names use letters, digits, `.`, `_` and `-`.
- `account_rules[].path` is matched against the launch's **repo root** (a worktree resolves to its main repo root, so worktrees inherit). `<dir>/**` and a plain directory match that directory and everything below it; other patterns are `filepath.Match` globs on the whole root. The longest matching path wins.
- **Resolution order** at launch: `--account` flag > `agents.<name>.account` > `account_rules` > the dispatching window's account > `default_account` > the launching process's own dir (`$CLAUDE_CONFIG_DIR`, else `~/.claude`). `default_account` only picks where a new launch goes: a running window (its hooks, statusline, transcripts and rate limits) is always attributed to the dir it actually uses, `$CLAUDE_CONFIG_DIR` when set, else `~/.claude` and whichever account is configured there. Windows launched without `--permission-mode auto` run with `CLAUDE_CODE_SUBPROCESS_ENV_SCRUB=1`, which makes Claude Code drop `CLAUDE_CONFIG_DIR` from its hooks and statusline; under the scrub agentctl attributes those processes to the account in `AGENTCTL_ACCOUNT` (set by the launch, and not scrubbed) instead. A name that is not configured fails the launch; there is never a fallback to another account, and agentctl never switches accounts on its own (for example when one hits its usage limit).
- All four keys are **global-only**: a project-local `.agentctl/config.json` cannot route a repo onto another account.

With accounts configured, every launch (dispatch, bare launch, cron, restore, resume, improvement sessions) sets an absolute `CLAUDE_CONFIG_DIR` and unsets inherited `ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN` and `CLAUDE_CODE_OAUTH_TOKEN` (they outrank the per-dir login) unless the launch's backend sets them. The account is recorded in windowstate and `restore.json`, so restore relaunches under the same login. With no accounts configured nothing changes: windows inherit the environment as before. An account whose dir is Claude Code's default `~/.claude` is the exception: it launches with `CLAUDE_CONFIG_DIR` unset (and inherited credentials still scrubbed), because Claude Code treats an explicit `CLAUDE_CONFIG_DIR=~/.claude` as a separate login with its own keychain entry and its own `.claude.json`, so setting it would start that window logged out; the account is still recorded via `AGENTCTL_ACCOUNT`.

Accounts are isolated on purpose. They share no `sessions/` registry, so sessions under different accounts cannot `SendMessage` each other. A worker dispatched under a different account than its dispatcher gets no "report to your orchestrator" step; the dispatcher follows it in `agentctl status list` and the hub, and the approval popup shows the resolved account.

Rate limits (5h/7d) are per login: the statusline records them in `~/.local/state/agentctl/ratelimits-<account>.json` (the pre-accounts `ratelimits.json` is still read for the default account for one release).

Commands:

```
agentctl account add personal --config-dir ~/.claude-personal [--label "Personal (Max)"]
agentctl account list      # name, dir, label, login identity, 5h/7d usage (`reset` = the window's reset time has passed, `0%` = fresh push with no window open, `~` = older than 15 minutes, `-` = unknown)
agentctl account doctor    # shared links intact, logged in, stray credential env vars
agentctl account rm personal   # unregister only; never deletes the dir
agentctl dispatch --issue 12 --account personal
```

`account add` creates the dir (0700), symlinks the shared allowlist from `~/.claude` (`agents/`, `shared/`, `skills/`, `commands/`, `CLAUDE.md`, `settings.json`, `hooks/`, `plugins/`; entries that do not exist are skipped, and an existing non-symlink file is never overwritten), registers the account, then prints `CLAUDE_CONFIG_DIR=<dir> claude auth login` (plain `claude auth login` for `~/.claude`, which is also never linked into itself) and, inside tmux, opens it in a popup. Credentials, `projects/`, `sessions/`, history and org policy files stay private to each dir. Agent memory is per account, because Claude Code only trusts its memory dir inside its own config dir.

## Harnesses (Claude Code, pi and Codex)

A harness is the terminal coding-agent program that runs in an agent's window. The default is Claude Code; [pi](https://github.com/earendil-works/pi) (`pi` CLI, 1.0+) and OpenAI's [Codex CLI](https://github.com/openai/codex) (`codex`, 0.178+) are the others. The harness is chosen per launch, highest first:

1. `agentctl dispatch --harness <name>` or `agentctl launch --harness <name>`
2. `agents.<name>.harness` in the global config
3. `harness: <name>` in the agent definition's frontmatter
4. `claude`

**Interactive pickers.** Both ways of starting a new agent by hand offer the choice. The launch popup (prefix `a`, `tab` for options) has a `Harness` row (`claude`, `codex`, `pi`; `←`/`→`) that starts on what the agent's config or frontmatter resolves to and is sent as `--harness` only when you change it, so an untouched form launches exactly as before; choosing `claude` for an agent configured for `codex` is an explicit override. On `codex` the Backend row reads `n/a on codex` and no backend is sent (Codex uses its own login), and the model starts at `inherit` (or the agent's own non-Claude model) because Codex drops Claude names; the model picker takes any typed Codex model, and a Claude model is rejected on the Model row. Switching harness resets the model only when it was still the old default or would be invalid on the new harness (a Claude name on Codex); pi keeps the backend and model rows as on Claude. A harness whose program is not installed (checked once when the popup opens) is struck through, named in the row's hint, skipped by `←`/`→` and refused on the Harness row if it is the agent's own. In the hub, `+ new` → `agent` shows a second step `claude | codex | pi` on the same line (see [keybindings](keybindings.md)); uninstalled harnesses are dimmed and cannot be picked.

Config wins over frontmatter for the same reason it does for `model`: your own config outranks a definition file that may have come with a cloned repo. The harness is recorded in windowstate and `restore.json`, so restore relaunches the window on the same harness (records without it mean `claude`).

```yaml
---
name: pi-reviewer
description: Reviews diffs on pi
harness: pi
---
```

What changes on pi:

- **Launch.** `pi --session-id <uuid> -n <name> [--model <m>] [--thinking <level>] -e <bridge> --append-system-prompt <file> [-- <first message>]`. `effort_level` maps to `--thinking` (`auto` leaves pi's default). `model` is passed as is (pi accepts `provider/id` and fuzzy patterns); the mode default model (`sonnet` for issue dispatches) is a Claude alias and is not applied. pi has no `--agent`, so the agent's full definition body, with its `@shared` includes expanded, goes into the system-prompt file with the usual preamble. Restore reopens the session with `--session-id`.
- **Hooks.** pi has no shell-hook config. agentctl writes a small dependency-free bridge extension (`<runtime dir>/launch/agentctl-pi.ts`) at every launch and loads it with `-e`. It forwards pi's `session_start`, `agent_start`, `tool_call`, `tool_result`, `agent_settled` and `session_shutdown` events to `agentctl hook-* --harness pi`, so working / idle / done, dispatch completion and worktree reclaim on quit behave as on Claude. `agent_settled` is the turn end; when the completion checks refuse the stop (uncommitted changes, failing build) the bridge sends the reason back as a user message, as Claude Code's Stop hook does.
- **Approvals.** pi has no permission system. The bash gate (`blocked_commands`, `blocked_patterns`, the global deny list, `bash_preview` and the dispatch and cron approval popups) runs on every pi `bash` tool call and blocks it on deny. A window is only blocked while an agentctl approval popup is open; `permission_mode` and `allowed_permissions` do not apply.
- **Backends.** `backends` work on pi too (`dispatch --backend`, `agents.<name>.backend`, restore). agentctl does not touch pi's own config: the bridge registers the backend with `pi.registerProvider` as provider `agentctl-<name>` (so it never merges with a provider of yours in `~/.pi/agent/models.json`) and pi launches with `--provider agentctl-<name> --model <model>`. Both kinds go through pi's OpenAI Chat Completions client at `<base_url>/v1`. A Nous key is fetched per request by `agentctl backend-token <name>` (the same helper Claude's `apiKeyHelper` runs), so it is never in env or a file; Ollama gets its `auth_token`. Preflight is the same as on Claude (model in the Nous catalog, a key available, Ollama reachable with the model pulled), minus the Claude settings-layer credential check, which does not apply to pi. `max_context_tokens` (or the Nous catalog's context length) sets the registered context window.
- **Not available on pi:** accounts (an explicit `--account` is an error), `SendMessage` / `ListAgents` (workers are not taught them and report through the PR; the dispatcher sees them finish in `agentctl status list`), the statusline, and pane classification (`status --verify` reports `unknown`).
- **Transcripts.** pi session files (`~/.pi/agent/sessions/`, or `$PI_CODING_AGENT_SESSION_DIR`) are read in place, so the chrome bar's tokens and context %, the work journal and `agentctl cost` work. Tokens are priced through the same table as Claude sessions; a Claude model run through pi is billed `metered` (pi calls the API with its own credentials).
- **tmux.** agentctl enables `extended-keys` (and `extended-keys-format csi-u` on tmux 3.5+) on the tmux server so pi can tell Shift+Enter from Enter. Both are server options; `on` only affects programs that ask for extended keys.

What changes on Codex:

- **Launch.** `codex --no-daemon --disable unified_exec_tty [-m <model>] [-c model_reasoning_effort="<e>"] -a <approval> -s <sandbox> -c developer_instructions="<system prompt>" [-- <first message>]`. Codex has no `--agent` and no flag that reads instructions from a file, so the agent's full body with its `@shared` includes and the usual preamble go in as `developer_instructions`, encoded as a TOML string inside the launch script (never typed through tmux). A Claude model (`sonnet`, `claude-*`) in the agent's config is dropped so Codex keeps its own default. `effort_level` maps to `model_reasoning_effort` (`max` → `xhigh`, `auto` leaves the default). Restore runs `codex resume --no-daemon <session>`, falling back to a fresh session; a window whose first prompt never came has no session and starts fresh. `codex` missing from `PATH` fails the launch before a worktree or window is made. TTY exec sessions are off (`--disable unified_exec_tty`, on every launch, restore, resume and fork): typing into one with `write_stdin` would skip the bash gate (see [permissions](permissions.md)).
- **Permission modes.** Interactive launches get `-a on-request -s workspace-write` (Codex's own approval prompts; the window shows ⏸ while one is open). `plan` gets `-s read-only`. Worker modes (`auto`, `bypassPermissions`, `dontAsk`) get `-a never -s danger-full-access`: Codex's `workspace-write` sandbox keeps every `.git` dir read-only, so a worker could not commit in its worktree (whose git dir lives in the main checkout). agentctl's PreToolUse gate (blocked commands, the global deny list, the approval popups, the tamper rules) is the guard there, as it is for Claude's auto mode.
- **Hooks.** Codex reads hooks from `$CODEX_HOME/hooks.json` (default `~/.codex`) and runs only hooks trusted in `$CODEX_HOME/config.toml`. Every Codex launch (and `agentctl hooks-install --harness codex`) merges agentctl's hooks into `hooks.json`, after any of yours, and appends their `[hooks.state."…"] trusted_hash` entries to `config.toml`, plus `[projects."<dir>"] trust_level = "trusted"` for the launch directory so the TUI does not stop on "Trust this folder?". Both files are edited under a lock and written atomically; your hooks, keys and comments are kept, a symlinked file is written at its target, and a file agentctl cannot parse or safely edit fails the launch rather than being rewritten. A folder you marked `untrusted` is left alone. The hook commands end in `--harness codex` and do nothing unless the window has `AGENTCTL_HARNESS=codex`, so your own `codex` sessions are unaffected. `agentctl health` reports hooks that are missing, changed or no longer trusted.
- **States.** SessionStart is lazy: Codex starts its session at the first prompt, so a window launched without a first message has no session ID until you type. UserPromptSubmit and PreToolUse mark the window working, PermissionRequest blocked, Stop idle (and done for a worker, which runs dispatch completion), Interrupt (Esc, which fires no Stop) idle. SessionEnd's work runs in a detached process, since Codex gives that hook 3 seconds. `hook-title` runs on UserPromptSubmit and Stop, also in a detached process, so a window gets its [row title](#titles) from its first prompt (or task) and the one refinement at its first Stop without Codex waiting on the request.
- **Approvals.** The bash gate runs on every `Bash` call and the Edit/Write tamper rules on every file an `apply_patch` names. A deny goes back as `permissionDecision: "deny"` with the reason, shown in the TUI as "Blocked by hook". agentctl never answers `ask` (Codex treats it as unsupported and runs the tool): popups resolve to allow or deny inside the hook. A dispatch, cron, template or `agents revert` command whose popup cannot be shown (no tmux client, or another approval of it still open) is denied, since Codex would otherwise run it; Claude hands that case to its own permission prompt. agentctl re-enables any of its hooks disabled with Codex's `/hooks` toggle at the next launch, and `agentctl health` reports it meanwhile.
- **Transcripts, tokens and cost.** A Codex rollout (`$CODEX_HOME/sessions/YYYY/MM/DD/rollout-<time>-<id>.jsonl`, `CODEX_HOME` read at use, default `~/.codex`) is read like any other transcript: `agentctl logs`, `cost`, `usage`, `search`, the session sidecars, the hub's transcript and `status` show prompts, the shell commands the model ran (Codex's code-mode `exec` call is shown as a Bash call with the command text; other tools such as `apply_patch` or the sub-agent tools keep their names) and per-request token usage. Tokens come from the per-request `token_usage_record`, never from the cumulative `token_count` totals, which would count a request again every turn; Codex's `input_tokens` includes the cached ones, so cached tokens are split out as cache reads. A session is listed under the agent that launched it, which the SessionStart hook records (Codex writes no agent into the rollout), so sessions you ran with `codex` yourself are not in the lists. A rollout that does not exist yet, a half-written last line, interrupted turns, record types agentctl does not know and compressed (`.jsonl.zst`) rollouts are skipped, not errors.
- **Context %.** The window comes from the rollout itself (`model_context_window` in `token_count`, 258,400 on gpt-6.x), and the fill is the last request's whole prompt, in the hub, `status` and the chrome bar.
- **Pricing and billing.** Codex writes no cost. A model is priced from the cached price catalog (`openai/<model>`, see [Backends](#backends-ollama-and-nous-portal)), else from a built-in table of the gpt-6.x models (the Nous catalog's `openai/` prices as of 2026-12-17: OpenAI's own price list is not read); a model in neither has an unknown cost, never $0. A ChatGPT-login session (its rollout carries a `plan_type` in `rate_limits`) is subscription billing, so `agentctl cost --metered` leaves it out and its dollar figure is what the plan usage would cost at those prices; an API-key session is metered.
- **Panes.** agentctl reads Codex's TUI for the input box (idle), the "Working (…• esc to interrupt)" status line or, while a reply streams, a footer hint ending in "esc to interrupt" (busy), and the command-approval, folder-trust and hooks-review dialogs (awaiting input), so the pane check, reply delivery from the phone and `hub` agree with the hooks. Any other screen (the update prompt, for one) reads unknown, and nothing is typed into it. The launch watcher's folder-trust shortcut is still Claude's dialog only (Codex's is pre-trusted at launch).
- **Phone replies.** Reply and queue type into a Codex window through the same guarded inject as Claude's (`tmux.CodexPane`): every keystroke is refused on a dialog or an unknown pane, and delivery is verified in the input box. Codex's empty box shows a dim placeholder ("Ask Codex to do anything", ...), so the pane is captured with escapes and the box's plain text is compared with what was typed: Enter is sent only once the box shows exactly the typed text (a long burst of typing can take seconds to draw, and its tail may be folded into a `[Pasted Content N chars]` chip, which counts as N characters), and the send succeeds when the box is empty again. Other text in the box (a draft of yours) fails the send without an Enter. Queue mid-turn presses Enter, which in Codex steers: the message is held and sent at the turn's next tool call or when it ends. Newlines in a reply are dropped by Codex's input (the lines arrive joined). Slash commands from the phone are Claude only.
- **Orphans.** The reaper finds a `codex` process left behind by a closed window by the flags every agentctl launch carries (`--no-daemon --disable unified_exec_tty`) under the tmux server's process tree; a `codex` you started by hand lacks them and is left alone.
- **Not available on Codex yet:** accounts, backends, live cost while a turn runs (the per-request usage arrives with the rollout), compaction events, `SendMessage` / `ListAgents` and the statusline.

## Environment variables

| Variable | Effect |
|---|---|
| `XDG_CONFIG_HOME` | Moves the global config directory (default `~/.config`). |
| `CLAUDE_CONFIG_DIR` | The Claude Code config dir. With no `accounts` configured it is the default dir agentctl reads transcripts from (else `~/.claude`); with accounts, launches set it per window. |
| `AGENTCTL_ACCOUNT` | Set in a launched window to the account it runs under (recorded in windowstate). |
| `AGENTCTL_HARNESS` | Set in a launched window to its harness when that is not `claude` (recorded in windowstate). |
| `AGENTCTL_REPO` | Set by dispatch in a dispatched agent's environment, for its information only. It is never read to resolve the repo; use `agentctl dispatch --repo owner/name` for that. |
| `AGENTCTL_RUNTIME_DIR` | Override the `.agentctl/` runtime directory. |
