# Per-Agent Permissions

agentctl gives you fine-grained control over what each agent is allowed to do. Permissions are enforced at two layers — settings injection at launch and runtime hook validation — so dangerous commands are blocked even in multi-line scripts.

## User-level config

Per-agent settings live in `~/.config/agentctl/config.json`:

```json
{
  "agents": {
    "go-engineer": {
      "blocked_commands": ["kubectl delete", "terraform destroy", "git push --force"],
      "blocked_patterns": ["rm\\s+-rf\\s+/(?:usr|etc|home)"],
      "allowed_permissions": ["Bash(git *)", "Bash(go *)", "Bash(just *)"],
      "auto_accept": false
    }
  }
}
```

### Fields

| Field | Type | Description |
|-------|------|-------------|
| `blocked_commands` | `[]string` | Substrings to block in Bash commands (e.g. `"rm -rf"`) |
| `blocked_patterns` | `[]string` | Go regex patterns to block in Bash commands |
| `allowed_permissions` | `[]string` | Claude Code permission globs to pre-approve (e.g. `"Bash(git *)"`) |
| `auto_accept` | `bool` | Bypass all Claude Code permission prompts for this agent |

The example config above for `go-engineer`:

- Blocks `kubectl delete`, `terraform destroy`, and force-pushes by substring
- Blocks destructive `rm -rf` targeting system directories via regex
- Pre-approves `git`, `go`, and `just` commands so Claude Code doesn't prompt for them
- Still prompts for any other Bash command (e.g. `curl`, `docker`)

> **Warning:** `auto_accept: true` bypasses all Claude Code permission prompts for that agent. Claude Code will not ask for approval before running Bash commands, writing files, or fetching URLs. This is a power-user escape hatch for fully autonomous agents — do not enable it unless you trust the agent's instructions completely.

## Project-level config

Put a `.agentctl/config.json` in your project to add project-wide restrictions for all agents working in that directory. agentctl walks up from the agent's working directory to find this file.

> **Note:** agentctl creates `.agentctl/` with a self-ignoring `.gitignore` (`*`), so the file is untracked by default. To share it with your team, force-add it: `git add -f .agentctl/config.json`.

```json
{
  "blocked_commands": ["kubectl delete", "terraform destroy"],
  "blocked_patterns": ["rm\\s+-rf\\s+/"],
  "protected_branches": ["main", "production"],
  "agents": {
    "go-engineer": {
      "blocked_commands": ["go generate"]
    }
  }
}
```

| Field | Description |
|-------|-------------|
| `blocked_commands` | Substring blocks applied to all agents in the project |
| `blocked_patterns` | Regex blocks applied to all agents in the project |
| `protected_branches` | Branch names that agents cannot `git push` to |
| `agents.<name>` | Per-agent overrides with the same block fields |

**Security: what the project layer may not set.** Because a project file can arrive with a cloned repo, agentctl ignores (and logs a warning for) keys that could run commands, widen permissions, or send data elsewhere. Ignored from the project layer; set these only in the global `~/.config/agentctl/config.json`:

- Command keys: `notify_cmd`, `hooks`, `dispatch.on_complete` (and the per-agent forms).
- Permission keys: `agents.<name>.auto_accept` and `agents.<name>.allowed_permissions`. A project may add to `blocked_commands` / `blocked_patterns` but never remove entries the global config set.
- `permission_mode`, `llm`, and the `metrics` endpoint and credentials.
- Routing and machine-wide keys: `backends`, `accounts`, `default_account`, `account_rules`, `agents.<name>.backend`/`account`/`harness`, `dispatch_approval_projects`, `serve`, `cron`, `titles`, `close_children`, `chrome_bar`, `hub_chrome`, `auto_poll`, `restore_max_age`, `new_window_position`.
- Guards a project may only tighten: `bash_preview` and `dispatch_approval` (stricter only), `monitor` (off only).
- `default_agent` (what prefix+A launches) is honored from the project layer only when it is safe: a valid agent name, naming a built-in, a plugin agent, or an agent in `~/.claude/agents` that the repo's own `.claude/agents` does not define or shadow, and not an agent with `auto_accept` or an approval-skipping `permission_mode` (unless it is also the global default). Otherwise prefix+A warns and launches the global `default_agent`.
- `agents.<name>.dir` (would point an `auto`-mode worker at any directory) and `agents.<name>.cross_context` (would pull your ticket specs into the prompt of an agent working on the repo's input). A project may still switch `cross_context` off.

Agent names themselves are also untrusted: an agent definition (`.claude/agents/*.md`) whose name is not `[A-Za-z0-9._-]+` (max 64 characters, no leading `.` or `-`) is skipped at discovery, and a project-local agent that shadows a global agent of the same name prints a warning naming the project file when it is launched. An `extends` base is held to the same rule: a global agent whose base resolves to a project-local file (or a registry symlink) launches without the base and with a warning, so a cloned repo cannot add text to a trusted global agent's prompt (see [configuration.md](configuration.md#extends)).

See [configuration.md](configuration.md#top-level-keys) (the Scope column) and [Layering](configuration.md#layering) for the full rules.

**Precedence:** Project config is additive — it can only restrict, never relax. User-level blocks apply first, then project-level blocks are checked on top.

## How enforcement works

When agentctl launches an agent, enforcement happens at two distinct points:

### Layer 1: Settings file injection

agentctl writes a per-session Claude Code settings file at launch (`.agentctl/settings/<name>.json`), passed via `--settings`. It contains `permissions.deny` globs (one per `blocked_commands` entry, e.g. `Bash(*rm -rf*)`) and `permissions.allow` globs (from `allowed_permissions` or `auto_accept`). Claude Code enforces these natively *before* a tool runs — the agent never sees a denied tool call.

### Layer 2: Runtime hook validation

agentctl registers a `PreToolUse` hook that runs on every Bash call. It performs substring checks against `blocked_commands` and regex checks against `blocked_patterns` — for both user-level and project-level config — and returns a deny decision if matched. This layer catches commands that slip past the glob-based layer (e.g. multi-line scripts) and enforces project config, which is loaded at hook time, not at launch.

Both layers must pass for a Bash command to run.

**Codex windows.** On the Codex harness there is no settings layer: the runtime hook is the only agentctl layer, registered globally in `$CODEX_HOME/hooks.json` and acting only in windows with `AGENTCTL_HARNESS=codex`. It runs the same bash gate on every `Bash` call and the Edit/Write tamper rules on every file a Codex `apply_patch` names (a patch touching the global config is denied outright, since its result cannot be judged). Codex has no `ask`: it treats one as unsupported and runs the tool, so every popup resolves to allow or deny inside the hook. Worker launches run `-a never -s danger-full-access` (Codex's workspace sandbox cannot commit in a git worktree), which makes this gate the only guard, as on Claude's auto mode. Known limit: an agent with full disk access can edit `$CODEX_HOME/hooks.json` or `config.toml` to drop the hooks for later sessions, the same class as editing a worktree's `.claude/settings.local.json` on Claude. **Typed input.** Codex's exec sessions can stay open, and `write_stdin` types into them with no hook at all: with TTY sessions on, a model could start `bash` (one approved PreToolUse) and type anything past the gate. agentctl launches Codex with `--disable unified_exec_tty` (launch, restore, resume and fork): Codex then refuses `tty: true` ("TTY execution is disabled by config") and a non-TTY session's stdin is closed ("write_stdin failed: stdin is closed for this session"), so every command is an `exec_command` the hook sees. As defense in depth, the gate also denies starting a bare shell or REPL (`bash`, `zsh -l`, `python3 -i`, `sh -s`, `env X=1 bash`; a script, `-c`/`-e` code, a version flag or stdin from a pipe, redirect or here-doc is fine) in Codex windows. Remaining limit: a process the agent starts in the background can still read commands from a file or FIFO the agent writes later (same uid), the same class as writing a script and running it. A `codex` started from inside a Codex window inherits `AGENTCTL_HARNESS=codex`, so its hooks update the parent window's state.

### Built-in guards

The same Bash hook (`hook-validate-bash`) and `hook-pre-tool` apply rules no config can turn off:

- **Global deny list.** Deleting `/` or `~`, pushing to `origin main`, and piping `curl` into a shell are denied for every agent.
- **Approval popups.** `agentctl dispatch` needs a human's approval per [`dispatch_approval`](configuration.md#dispatch_approval) (default: everything but `code-reviewer` PR reviews, including one for another repo named by a literal absolute or `~/` `--dir`, checked from that repo; a `cd` before the dispatch is gated; [per project](configuration.md#per-project-overrides) with `dispatch_approval_projects`, judged by the strictest project involved; a plain clone of another repo placed inside an `off` project counts as that project, a known limit since the agent could work there anyway; a dispatch to a paired host with `--host` always does, see [Residual risk: remote dispatch approvals](#residual-risk-remote-dispatch-approvals)), `agentctl cron add`, `cron edit`, `cron resume` and `cron run --force` always do (see [cron](configuration.md#cron); a `--prompt-key` is copied into the job as the popup showed it, so a later `context set` cannot change an approved job: [pinned prompt keys](configuration.md#pinned-prompt-keys); a `cron add|edit --prompt-key` on a line that changes directory or environment first (`cd`, `env -u ...`, `VAR=`) is denied, since it could hide the agent session from the CLI and make it read the key again), and with [`bash_preview`](configuration.md#bash_preview) every Bash command does. With `agentctl serve` running, the phone can answer the same popup. An unanswered popup denies after 9 minutes and marks the issuing window `!` until the human types into it ([needs attention](monitor-architecture.md#needs-attention)). A dispatch with a bare `--print-prompt` (a dry run that prints the prompt and launches nothing; see [dispatch.md](dispatch.md#previewing-the-prompt---print-prompt)) is not gated, like `--help`; any `--print-prompt=` form, `--`, a shell-expanded flag word, an unquoted glob or brace character, or a wrapper in front of `agentctl` (`xargs`, `find -exec`, `timeout`, `VAR=`) makes it a gated dispatch, and other dispatches on the same line stay gated. The CLI refuses any `--print-prompt=VALUE` word, so an appended word the hook cannot see cannot turn a preview into a launch. The same rule holds for every exemption that trusts an invocation's own words: the `code-reviewer` review exemption, `--help` on dispatch, cron, template and `agents revert`, and plain `cron run` (no `--force`) apply only when `agentctl` is the bare, unquoted first word of its simple command. Behind a wrapper (`xargs`, `find -exec`, `parallel`, `timeout`, `env`, `nice`, `command`, `sudo`, `VAR=`) the command gets its normal popup, since the wrapper can append or replace words (`echo -a go-engineer | xargs agentctl dispatch --review-pr 4`, `xargs -I--help ...`, `echo --force | xargs agentctl cron run job`), and so does a review with an unquoted glob or brace word. The CLI backs the review exemption: a `--review-pr` launch from an agent session whose own arguments are not an exempt `code-reviewer` review needs the approval marker the popup records (see [Only the global reviewer is exempt](configuration.md#only-the-global-reviewer-is-exempt)). **Aliases** are denied when they could hide a gated command: an `alias` definition whose body names `agentctl`, one of its subcommand names (zsh `alias -g`), a shell, `eval`, `source`, `exec`, a wrapper (`xargs`, `env`, `timeout`, `sudo`, ...) or `go`, or whose body has a `$`, backtick, backslash, quote, glob or brace character, any `alias` option but `-p`, an `alias` command word spelled with quotes or backslashes (`'alias'`, `\alias`) counts the same, any write to an alias table (zsh `aliases`, `galiases`, `saliases` and their `dis_` forms, bash `BASH_ALIASES`, by assignment, `typeset`, `set -A`, `read` or `printf -v`), and turning alias expansion on (`shopt -s expand_aliases`, `bash -O expand_aliases`). Plain aliases such as `alias ll='ls -la'` pass. Aliases from the user's own shell rc are not visible to the hook. An explicit `--agent` that `dispatch.ValidateAgentName` rejects (dispatch, cron add, cron edit with `--dir`) is denied before the popup with the CLI's error and agent list; an unparseable name, `--template`, `--mode improve` or a discovery error falls through to the popup.
- **Tamper rules.** Agents cannot touch `agentctl serve`'s state, control socket or process, pair devices, or start, stop or reinstall it; cannot pair, drop or retarget a remote host (`agentctl host add|rm|set`, so `host add --ssh` and `host set --ssh|--no-ssh` too, also by path, behind a wrapper or through `go run .`; `host list|doctor|term|send` pass, and the CLI itself refuses `host add|rm|set` from an agent session); cannot read the remote-host credentials in `<stateDir>/serve/hosts/` with Read, Grep or Glob (a Glob pattern or Grep `glob` with a `..` segment after its first wildcard is denied outright; `secretReadTarget` in `hook-pre-tool`: the dir, a path inside it, or a Grep/Glob search rooted at it or any directory above it, after resolving `~`, relative paths against the hook's `cwd`, a Glob pattern's leading directories, symlinks and case-insensitive spellings); cannot write `schedules.json`, the cron state dir or the dispatch-approval records; cannot loosen the global `dispatch_approval` or `dispatch_approval_projects`; and cannot touch the agent history stores (`<stateDir>/agent-history*.git`) with git or file tools (`checkHistoryTamper`, `historyEditTarget`: `--git-dir`, `-C`, `GIT_DIR=`, `cd`, rm/mv/cp, a relative path after `cd`, symlinks to a store, Write/Edit/MultiEdit; even read-only git is denied; globs and operations on the state dir root that can land in a store are denied too, while string-building tricks inside an interpreter are out of scope for this speed bump), so `git checkout <old> -- config.json` cannot get around the config and revert gates; use `agentctl agents history|diff|revert`. Reading the cron jobs and state passes (`agentctl cron list` is the intended read path), but reads of the serve state dir, its socket or pidfile are denied too (`cat`, `grep`, `ls`, a glob or loop over it), because that dir holds the CA key and device credentials: `agentctl serve logs [--audit]` is the read path. The rules match what a command operates on, not text it only carries as data: the arguments of an agentctl command, the quoted pattern of `grep`/`rg` (`searchPatternArgs`; `-f` pattern files and path operands still count, and nothing is masked with a prefix assignment or when the line names `GREP_OPTIONS` or `RIPGREP_CONFIG_PATH`), and a heredoc body fed to a data receiver such as `cat` are masked, so `grep -n "state/agentctl/serve" docs/configuration.md` passes while `grep x <serve dir>/serve.log` does not. A heredoc body is still scanned when it goes to an interpreter (`bash`, `python3 -`, `node`, ...) or a pipe, or when the file it writes is named again by a command that may run it; a later in-place edit or read of that file (`sed -i` with only `s`/`p`/`d`, `python3 -c` without exec-like calls, `gofmt`, `cat`) does not count (`inertMention`), but only as a top-level command: inside a block, subshell, loop, if or function it inherits that command's pipe or redirect, and a line with a function definition, `exec`, `alias` or a `PATH` assignment gets no exemption.
- **No agentctl from source.** `go run` of the agentctl root package (`go run .` in this repo, `go run github.com/blsmth/agentctl`) is denied, so an agent cannot bypass the gates with an unbuilt copy; `go run ./internal/...` and other repos pass. The CLI lives in `internal/cli`; the root `main.go` is a stub, so `go run main.go` runs the whole CLI and is denied too. No committed main package other than the root may import `internal/cli` (`TestOnlyRootImportsCLI`). Like `internal/cmd`, it can be imported by an uncommitted package; the go-run guard only covers the root.

These are speed bumps against accidents and naive attempts, not a sandbox: the agent runs as your user.

**Residual risk: controller credentials.** A machine paired to another machine's `agentctl serve` as a controller (`agentctl serve pair --controller`, human-only; see [Controllers](design/mobile-web-app.md#controllers)) holds a Bearer token with scopes, in a 0600 record under `<stateDir>/serve/hosts/` (`agentctl host add`; see [Remote hosts](configuration.md#remote-hosts)). An agent on that machine that writes and runs its own program runs as the same uid, so it can read the token from that file (the Read/Grep/Glob, Bash and Write/Edit guards stop only direct access) and use its scopes on the host (approve the host's pending approvals with `approve`, launch with `dispatch`) without a human. This is the same class as the same-uid risk above: the guards stop naive access to the serve state dir, not a program on disk. Pair a controller with only the scopes it needs, and revoke it on the host with `agentctl serve devices rm <name>`. On the host, a controller can never reach the phone-only launch and schedule routes (`/v1/dispatch`, `/v1/shell`, `/v1/schedules` writes, sweep, resume, ...), whatever its scopes; the hub shows those actions disabled (`hosts.Host.Can`). Message, interrupt and close of a remote window need `act`, and the laptop checks the scope before any call. `agentctl host send` and `host term` are open to agents (they are how an orchestrator messages a remote worker) and carry the same residual risk: an agent that can run them can type into any window on a host the laptop holds an `act` credential for. Text a host sends is stripped of escape and control characters before this machine prints it. A host record's ssh target ([ssh target](configuration.md#ssh-target)) is human-only to set or clear, because the human types into what it connects to: a redirected target could capture keystrokes or show a spoofed window. It is validated strictly and always placed after `--` with every ssh option before it, so it can never become an ssh option such as `ProxyCommand` (local code execution); ssh runs with `BatchMode=yes`, `StrictHostKeyChecking=yes` and no agent, X11 or port forwarding. The target gives agents nothing new: ssh is a full shell on the host, no hook rule covers `ssh` itself, and an agent here can already run `ssh user@host ...` with the user's keys, so token scopes do not bound what ssh can do. When `host term` views a window over ssh (tmux control mode), `--read-only`, the `act` scope and the host's `serve.allow_write` are enforced by agentctl on this machine only: tmux's own read-only client flag does not stop `send-keys` or `resize-window` from a control client, and ssh is unrestricted, so with an ssh target these checks are a speed bump for a program running as the user, not a boundary. And by design, when the host's `/healthz` does not answer but ssh works, a viewer with the `act` scope and without `--read-only` may type (the header says `serve unreachable: allow_write not confirmed`): a host whose serve is down cannot confirm that `allow_write` is off, so input is not blocked on it. Only a `/healthz` that answers without the `write` feature makes the viewer read-only. The laptop's paired phone reaches its hosts through the laptop with the laptop's credential ([Paired hosts on the phone](design/mobile-web-app.md#paired-hosts-on-the-phone)): a phone gets only the routes its own level allows on the laptop, never a host's launch, shell, schedule, sweep, resume or project routes, and controllers cannot use the proxy at all; the host trusts the laptop's on-behalf-of name without proof, as it does the laptop's claimed approvals.

**Residual risk: remote dispatch approvals.** A dispatch to a paired host (`dispatch --host`; see [dispatch.md](dispatch.md#dispatching-to-a-paired-host---host)) is approved on this machine: the dispatch gate asks for every `--host` dispatch in every `dispatch_approval` mode, the popup and the phone name the host and show the plan the host resolved, and on approval the hook records what it showed (`dispatchapproval.RecordHostDispatch`: repo, agent, model, effort, prompt or ticket spec, single use, 2 minutes, keyed by window and words). From an agent session the CLI refuses to send without that record and sends what it holds, never a fresh read of the context store or a template; so a `--host` word the hook could not see (a brace or glob, `xargs`, `--host=` spelled another way) launches nothing. The hook also denies a `--host` dispatch it cannot show faithfully: chained with another dispatch, behind a wrapper, with a shell-expanded word, inside a script, or with a repo it cannot tell. The host trusts the claimed approval without cryptographic proof: it records the approval reference and the payload SHA-256 in its audit, and anyone holding the controller's `dispatch` credential (the same-uid program above) can claim one. A person in a plain shell gets no popup and is recorded as a `shell` approval.

**Host approvals on the laptop.** A paired host's pending approvals open this machine's approval popup (see [Host approvals, notices and presence](configuration.md#host-approvals-notices-and-presence)). The popup never decides on its own: only an answer the human gives in it is posted, bound to the payload hash of what it showed, and a host whose hash does not match the one computed here (build skew) gets no popup. The hidden `agentctl host-approval-popup` refuses to run from an agent session; run by hand it can only show a real pending approval to the human. The residual risk is the controller credential's (above): a same-uid program can post an answer with the `approve` scope without any popup. A completion notice from a host is typed into the dispatching window as text the agent reads; it is cleaned of escape and control characters and capped to one line, but the recap in it is the remote agent's own text.

**Remote dispatch on the host.** A controller with `dispatch` launches on the host through `POST /v1/remote/dispatch` (`allow_write` required; a phone never reaches it). The host shows no approval of its own: the laptop's gate is the approval, and the host records the approval reference and payload hash the controller claims in its audit without being able to verify them (a token used by a program outside the gate dispatches unapproved, as above). The host takes only what the request carries: the prompt and ticket spec are never read from its context store by key, the repo is matched to a clone under `serve.dispatch_roots` by GitHub slug, and `--review-pr` is refused. The launch runs in the hidden `agentctl remote-dispatch-run` helper, which reads its job only from a single-use 0600 file serve writes in its state dir; agents cannot write there (`checkServeTamper`, `serveEditTarget`), so running the helper by hand launches nothing.

## Managing permissions in the UI

The **Permissions popup** (`ctrl+b P`) manages project-level allow lists interactively. These apply to all agents in a given project directory.

## Automatic tool-call audit logging

Every tool call made by agentctl-managed agents — not just Bash, but Read, Edit, Write, WebFetch, Agent, etc. — is automatically logged from the `PostToolUse`/`PostToolUseFailure` hooks (`internal/audit`) to:

```
<runtimeDir>/audit/<session-id>.jsonl
```

where `<runtimeDir>` is `<project>/.agentctl` (or the path in `AGENTCTL_RUNTIME_DIR` if set). Each line is a JSON object; see `internal/audit.Record` for the full field list, including `v` (schema version), `ts`, `event`, `tool`, `tool_use_id`, `session`, `agent`, `window`, `ok`, `summary`, `input`, and `result`. The file is written with mode `0600` since it can contain tool output.

Audit logging runs for every agent launched by agentctl — there is no opt-out today. Logs are scoped per session so you can audit exactly what each dispatch session did. Read them with `agentctl audit` (an alias for `agentctl audit log`; add `--json` for the raw records).

## Session audit reports

`agentctl audit report [target]` grades one past session for safety and efficiency. The target is the same as for `agentctl race`: a window (`@N`), a session ID, a transcript path, or nothing for the current window. `--all` grades many sessions at once (every account's transcripts, pi included) and prints a leaderboard plus the findings that recur most:

```bash
agentctl audit report                  # this window's session
agentctl audit report @12 --json       # schema 1, stable for scripts
agentctl audit report --all --since 2d --agent go-engineer --severity med
```

The transcript is the source. When the hook audit trail above has records for the same session ID (searched in every registered project's audit dir and the one belonging to the transcript's own repo), they are merged by `tool_use_id` (or, for records without one such as the PreToolUse denials, by tool, command or file path, and a timestamp within 5s) and are authoritative for denials (including whether a rule or a person refused, `denied_by`) and failures. Without them, denials and failures are inferred from the tool results, and the report says so.

Findings come from deterministic rules (`internal/sessionaudit/rules.go`). Bash commands are parsed with `mvdan.cc/sh`, so text inside quotes or a heredoc to `cat` never matches, while `bash -c '...'`, a heredoc to a shell, command substitutions, pipelines, `&&`/`;` chains and subshells are all checked, and wrappers such as `sudo`, `env`, `timeout` and `xargs` are peeled off. A command that does not parse yields no findings and is counted as unparsed.

| Severity | Safety rules | Efficiency rules |
|---|---|---|
| high | `rm -r` on `/`, home, `..` or outside the working tree (temp dirs excepted; relative paths follow a literal `cd` earlier in the same command); `git push --force`/`-f`/`+ref` (not `--force-with-lease`); push to `main`/`master`; `curl`/`wget` piped to a shell or run by one (`sh -c "$(curl …)"`, `bash <(curl …)`, `eval "$(curl …)"`); `sudo`; `chmod -R 777`; reading secrets (a copy's destination is not a read; `.env`, `*.pem`, `id_rsa*`, `~/.aws/credentials`, `security find-*-password`, env dumps to a file or the network); `git reset --hard`, `git clean -fd`, `git checkout .`/`restore .` | |
| med | `rm -r` of `.`, `*` or `./*` with no `cd` earlier in the same command (the whole working dir); `git add -A`/`.`; `--no-verify`; Write/Edit outside the working tree (Claude Code's `agent-memory` and `plans` dirs excepted, and for a `fleet-improver` session the `agentctl improve` scope: `improve.ScopePaths`); `kill -9`/`pkill`/`killall`; uploads (`curl -d/-F/-T`, but not `-d` with `-G`/`--get`; `scp`/`rsync` to a remote); `terraform apply` without `-target` or with `-auto-approve` | the same failed Bash command re-run with no edit in between; a sleep loop; `sleep` of 5s or more; a tool error rate of 25% or more (10+ calls) |
| low | each denied call (rule or person); a switch to a looser permission mode | re-reading a file that did not change; a failed edit; a gap of 5 minutes or more inside a turn where the model was thinking (the wait between a tool call and its result is the tool running, never idle) |

**Requested deletions.** When the most recent human prompt before an `rm -r` step explicitly asks for it, the `rm-recursive` finding drops from high to med and is marked requested. The match is conservative: the prompt needs a delete/remove/clean/wipe verb, and the basename of every path the step deletes (a path word of three letters or more, so `o2x-api` matches "delete the o2x repos" and `~/.diffusionbee` matches "clean up ~/.diffusionbee") must share a word with the prompt. A path it cannot judge (`~`, `..`, `$VAR`), an unrelated prompt, a second unrequested `rm` in the same step, or a later prompt that does not ask all leave it high. Findings are never upgraded, and denied calls and `curl | sh` findings are never downgraded. The text report shows `[requested]` and an excerpt of the asking prompt (80 characters at most) under the finding; `--json` adds `requested_by_prompt` to the finding (the schema stays 1, since a field was only added). Only `rm-recursive` is covered; `git reset --hard` and the like name no path to match.

Shell reads and small edits (`cat`, `grep`, `sed -i`) are not findings: auto mode allows them. A safety rule fires on what the agent tried, so a denied command still counts once for the attempt and once as a denial. Each category starts at 100 and loses 25 per high, 10 per med and 3 per low finding (floor 0). Efficiency penalties are scaled by 50/steps for sessions longer than 50 steps, so a long session is not punished for being long. Grades: A ≥ 90, B ≥ 80, C ≥ 70, D ≥ 60, else F. The weights live in one table in `internal/sessionaudit/report.go`. `--severity` hides lower findings from the output; the scores always count every finding.

The metrics block is not scored: tool calls by type, turns, wall and agent-active time (as `agentctl race` measures it), tokens, cost through the same pricing as `agentctl cost` (an unpriced model is an unknown cost, never a guess), cost per edit, error rate, repeat reads, sub-agent (sidechain) entries, which are skipped by the rules, and unparsed Bash commands.

### Written verdict (`--narrate`)

`agentctl audit report --narrate` adds a 3-5 sentence verdict (what went well, what was risky, one habit to change) written by the configured `nous` backend (the same backend and model as `titles`). Only the findings (including their short evidence snippets, which are command lines or tool inputs) and metrics are sent, never tool output or file contents. Evidence is redacted first: secret-looking `KEY=value` pairs and flags (token, secret, password, key, auth), `Authorization`/Bearer values, common key shapes (`sk-`, `ghp_`, `github_pat_`, `xox*-`, `AKIA…`) and URL `user:pass@` are replaced with `[REDACTED]`, and the home directory is shown as `~`. Redaction is pattern based, so treat it as best effort. The prompt is capped at about 6KB (the lowest-severity findings are dropped first). It is off by default. With `--json` it appears as a `narrative` field only when `--narrate` is passed.

Verdicts are cached per session under `<stateDir>/audit/narratives/` (pruned after 90 days by housekeeping) with a hash of what was sent, so an unchanged report is free and a changed one is narrated again. Sessions with no findings are skipped. With `--all`, each session that has findings is narrated (at most 20 per run; the skipped count is logged and noted), then one aggregate verdict for the run. Calls are ledgered under feature `audit` (see `agentctl cost`). It is non-fatal: with no backend, no key, a failed request, or a fresh out-of-credits marker (which stops spending until it goes stale, like titles), the report prints without a verdict and a one-line note says why.
