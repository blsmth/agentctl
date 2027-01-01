# Dispatch: Ticket-to-PR Orchestration

Dispatch is the primary way to assign GitHub issues to worker agents. It fetches the issue, creates an isolated worktree, and launches the agent autonomously.

## Usage

```bash
agentctl dispatch --issue 42                        # auto-detect agent from labels
agentctl dispatch --issue 42 --agent go-engineer    # explicit agent
agentctl dispatch --issue 42 --dir ~/code/other     # explicit working directory
agentctl dispatch --issue 42 --no-worktree          # skip worktree, use shared repo
agentctl dispatch --issue 42 --branch fix/login-42  # name the pushed branch (must be new)
agentctl dispatch --issue 42 --repo owner/name      # explicit GitHub repo (else resolved from the working dir)
agentctl dispatch --agent go-engineer --prompt '...' # ad-hoc prompt (or --prompt-key <key>)
agentctl dispatch --review-pr 57                    # review an open PR (code-reviewer by default)
agentctl dispatch --issue 42 --model opus           # model override (sonnet, opus, haiku, or a full id)
agentctl dispatch --issue 42 --backend fenrir       # run against a configured backend ('none' forces Anthropic)
agentctl dispatch --issue 42 --account personal     # launch under a configured Claude account
agentctl dispatch --issue 42 --harness pi           # run the agent on pi instead of Claude Code
agentctl dispatch --issue 42 --wait --timeout 1h    # block until the agent completes
agentctl dispatch --issue 42 --print-prompt         # print what would be sent; launch nothing
```

`--issue`, `--prompt` and `--prompt-key` are mutually exclusive, and `--agent` is required with `--prompt`/`--prompt-key`. Write a long prompt to the context store first (`agentctl context set <key> ...` in its own Bash call) and pass `--prompt-key <key>`, so the approval popup can show it. See [Backends](configuration.md#backends-ollama-and-nous-portal), [Accounts](configuration.md#accounts-multiple-claude-logins) and [Harnesses](configuration.md#harnesses-claude-code-pi-and-codex).

When an agent runs `agentctl dispatch` through Bash, the approval popup (and the phone, with `agentctl serve` running) asks a human first, per [`dispatch_approval`](configuration.md#dispatch_approval) (default: everything except `code-reviewer` PR reviews).

For `--issue N` the hook fetches the issue before the popup opens (`gh issue view`, from `--repo`, else the repo of `--dir`, else of the command's cwd, as dispatch resolves it; 3s timeout). The Issue row shows `#N`, "closed" when it is (ahead of the title, so a long title never cuts it), the title, then as many whole labels as fit and `+N` for the rest. The prompt section ("View prompt (issue + ticket-blsmth__agentctl-427-spec 3.2 KB, 84 lines)", or "(issue + spec, 84 lines)" when narrow; a "shown truncated" note outlasts the spec name) shows the task text the worker is sent: the issue section and, when the agent's `cross_context` is on and the issue's repo-scoped [ticket spec](#ticket-spec-keys) exists, its first 8KB under "Shared Context". The popup reads the issue's repo from `--repo`, else from the URL of the issue it fetched, so it names the same key the launch reads. When only a legacy `ticket-<N>-spec` exists, the prompt ends with `> note: legacy ticket-<N>-spec not injected (not repo-scoped); re-set it as <scoped key>`; when the fetch fails without `--repo`, the popup uses the repo of the target checkout's `origin` remote (read from its git config, no network) and a note says so, since the launch, which has no 3s bound, may still resolve the repo and inject the spec; with no such remote either, a note says the spec was not checked. The text comes from `internal/issueprompt`, which the launch uses too, is cleaned of terminal escape and control characters and capped at 16KB with a "truncated" line. `r` (raw) shows the command followed by the raw prompt. A failed or slow fetch never decides anything: the row reads `#N details unavailable: <reason>`, the toggle reads "View command" (it opens the command, unless a spec is shown), and the popup asks as usual. The phone shows the same Issue and Spec rows and the prompt.

### Waiting and failed launches (`--wait`)

`--wait` blocks until the agent finishes and exits with its outcome: `0` done, `1` the window closed first, `2` `--timeout` elapsed, `3` the launch failed. A launch fails when the agent program exits non-zero before its session starts (an unknown `--agent` after two retries, see [failed launches](behavior-notes.md#failed-launches); `fork failed: Device not configured`): the launch script keeps the window open on "Launch failed with exit code N ... Press Enter to close", which never goes Gone, so before exit code `3` a `--wait` without `--timeout` hung on it. It now exits within a poll (2s) of the failure and prints the program's first error line and the launch log path. It reads the launch watcher's record, else the launch's own output file (its exit-code line) directly.

Without `--wait`, the same outcome is in `agentctl status list --json`: `launch` is `pending` until the session starts, then `started`; `trust-prompt` when it stopped on the folder-trust dialog; `failed` with `launch_error` (first error line) and `launch_log` when the program died. `last_error` is the error type of the last API failure that ended a turn (`rate_limit`, `server_error`, `billing_error`, ...). A failed launch also raises an `errors` attention ("launch failed: <line>": the `!` glyph, the hub row, the phone) and a `launch_failed` desktop alert, and `status peek` shows the pane verdict `dead`. Orchestrators are told to check `status list --json` when `notify_when_idle` fires or a worker is quiet, instead of peeking after every dispatch. Details: [behavior notes](behavior-notes.md#failed-launches).

### Previewing the prompt (`--print-prompt`)

`--print-prompt` is a dry run: it takes the same flags as a real dispatch (`--agent`, `--issue`, `--prompt`, `--prompt-key`, `--review-pr`, `--template`, `--dir`, `--model`, and the rest) and resolves everything a launch resolves: agent discovery, the `extends` base section, `@shared` expansion, the preamble for the agent's role, the [ticket spec](#ticket-spec-keys) injection and the finishing steps. `--issue` and `--review-pr` still fetch from GitHub with `gh`. It then prints a short header (agent, agent file, base, mode, role, model, harness, account and backend when set, and the working directory) followed by the system prompt file under `=== system prompt ===` and the first user message under `=== first message ===`. When only a legacy `ticket-<N>-spec` exists for the issue, the header has a `note:` line naming the scoped key to re-set it as.

It creates no worktree, writes no settings or prompt file, opens no tmux window, consumes no approval marker and does not mark a `--prompt-key` entry used. A worktree launch is shown at the path the worktree would be created at (`worktree.PlannedPath`). The agent definitions are then read from the repo's working tree, while a real worktree is cut from a commit, so uncommitted edits to a project `.claude/agents/*.md` appear in the preview but not in the launch. `--wait` and `--timeout` are rejected with it, and so is any `--print-prompt=VALUE` word on any dispatch: the flag only exists in its bare form, so nothing appended to a command line can turn it off. The real launch and the preview share one builder (`dispatch.PreviewLaunch` and `dispatch.Launch` both run `planLaunch` and `composeLaunch`), and `TestPreviewLaunchMatchesLaunch` checks they produce identical text.

Because it launches nothing, the `dispatch_approval` gate lets a dispatch carrying a bare, unquoted `--print-prompt` through without the popup. The `agentctl` word must be the bare binary (or a path to it) starting its simple command; behind `xargs`, `find -exec`, `parallel`, `timeout`, `env` or a `VAR=` assignment it is gated, since those can append arguments. Any `--print-prompt=...` form, a `--` separator, a shell-expanded word in flag position, an unquoted expanding value, or an unquoted glob or brace character (`*?[{`) makes it an ordinary gated dispatch, and every other dispatch on the same Bash line (`dispatch --print-prompt ... && agentctl dispatch ...`) is still gated. See [permissions.md](permissions.md).

### Dispatching to a paired host (`--host`)

`agentctl dispatch --host homelab --issue 42` (or `--host homelab --agent x --prompt ...`, `--prompt-key`, `--template`) sends the dispatch to a [paired remote host](configuration.md#remote-hosts), whose `agentctl serve` launches it in its own clone of the repo (`POST /v1/remote/dispatch`; [Remote dispatch](design/mobile-web-app.md#remote-dispatch-controllers)). The host must have granted this machine the `dispatch` scope and have `serve.allow_write` on. There is no default host and no automatic placement.

- **Repo.** `--repo owner/name`, else the GitHub repo of `--dir` (or the template's dir, or the cwd), read from the checkout's git config. A directory that is not a GitHub checkout is refused: "--host needs a GitHub repo (or --repo owner/name)". The host finds the clone under its `serve.dispatch_roots`; without one it answers `repo_not_cloned`.
- **What is sent.** An ad-hoc dispatch sends the prompt resolved here: `--prompt-key` read from this machine's context store, `--template` applied here (the host shows the template name only). An issue dispatch sends the issue number (the host's `gh` fetches the issue) and the issue's [ticket spec](#ticket-spec-keys) from this machine's store; the host never reads its own store for it.
- **Approval.** A `--host` dispatch always opens the approval popup (and the phone), whatever [`dispatch_approval`](configuration.md#dispatch_approval) says, `off` included. The popup's title ends "on homelab", its first row is `Host homelab` with a `remote` badge, and the rows under it are the plan the host resolved (`POST /v1/remote/dispatch/plan`, 3s timeout: project, dir, agent, model, account, worktree). When the host does not answer, the row says why (`homelab unreachable`, `homelab has no clone of owner/name`) and the popup still asks. An issue dispatch without `--agent` asks the host for the agent the issue's labels pick here. From an agent session the CLI launches only with the record the popup made on approval (single use, 2 minutes, bound to the window and the exact words), and sends the repo, agent, model, prompt and spec it holds: a `context set` after the popup changes nothing (the CLI warns). A person in a plain shell gets no popup; the CLI reads the key and spec itself and the host records the approval as `shell`. The host audits the approval reference and the SHA-256 of the approved payload; it does not verify them (see [permissions.md](permissions.md#residual-risk-remote-dispatch-approvals)).
- **Refused.** `--review-pr` (review on this machine), `--author`, `--branch` and `--print-prompt` with `--host`; the hook denies them before any popup, and so does a `--host` dispatch chained with another dispatch, run behind a wrapper (`xargs`, `env`, ...), with a shell-expanded word, or on a line that changes directory first without `--repo`.
- **Result.** The human line names the host (`Dispatched #42 → go-engineer on homelab (window homelab:@12)`), and the `dispatch-result:` line carries `host`, a host-qualified `window` and `handle` (`homelab:@12`, `homelab:a3f9`), an empty `session_name` and `pane` (SendMessage and `notify_when_idle` cannot reach the worker) and `"messaging":"agentctl-notice"`. Message the worker with `agentctl host send homelab:@12 '...'`; watch it with `agentctl status peek homelab:@12` or `status list --children`.
- **`--wait`** polls the host's window every 5s with the same exit codes (0 done, 1 window gone, 2 timeout, 3 launch failed). A poll the host does not answer is retried.

Or use the TUI: `ctrl+b T` opens the ticket launcher, where you can browse issues and dispatch interactively.

## What happens

1. **Fetch** — Fetches the issue title, body, and labels via `gh issue view`
2. **Infer agent** — Matches issue labels to agents (`go` → `go-engineer`, `python` → `python-engineer`, etc.) or defaults to `go-engineer`. Override with `--agent`.
3. **Create worktree** — Creates a git worktree at `.worktrees/agent-<name>-issue-<N>/` on branch `agent/<name>/issue-<N>`, or the name [`dispatch.branch_template`](configuration.md#dispatch-branch-names) or `--branch` gives. The agent gets a clean, isolated copy of the repo.
4. **Build prompt** — Builds the stable system prompt file (preamble, shared conventions, mode rules, the agent's context entries) and the first user message (the issue body, worktree path, branch, orchestrator location and finishing steps); see [prompt-architecture.md](prompt-architecture.md).
5. **Launch** — Picks the window's [nick](#session-names-and-nicks) and opens a new tmux window running `claude --agent <name>` (or the agent's [harness](configuration.md#harnesses-claude-code-pi-and-codex)) with the assembled prompt, under the resolved account and backend. Worker dispatches use `--permission-mode auto` unless the agent's `permission_mode` says otherwise. The agent starts working immediately.
6. **Autonomous execution** — The agent reads the codebase, implements the change, writes tests, commits with `Closes #N`, pushes, and opens a PR.
7. **Completion** — Done is derived automatically by the Stop hook: once the agent's turn ends cleanly (git clean, build passes) in an autonomous mode, the hook marks the window done (the window name gets a ✓) and spawns a detached `agentctl dispatch-complete`, which finds the PR, swaps labels, opens it in the browser ([`open_pr_in_browser`](configuration.md#top-level-keys)) and runs `dispatch_complete` hooks. `agentctl signal done` still exists as an optional *early* signal an agent can call if it wants to flag completion before its final turn ends.

## The dispatch-result line

After the human `Dispatched ... (window @N)` line, every successful launch prints one more line, always on (there is no flag): `dispatch-result: {json}`. It is plain text (no OSC-8 link wrapping), so an orchestrator reads what it needs from one line instead of calling ListAgents, ToolSearch or `agentctl status`. `--print-prompt` and failed dispatches print none.

Keys: `window`, `pane` (main pane ID), `handle` (the session handle `status` shows), `session_name` (exactly what Claude Code's ListAgents and SendMessage call the session, taken from the launch itself), `nick` (the window's [nick](#session-names-and-nicks), e.g. `proud-raven`), `agent`, `mode`, `branch`, `worktree`, `shared_checkout` (true when a requested worktree could not be created and the agent runs in the shared checkout), `model` (empty for the harness default), `account`, `harness`, and for `--review-pr`: `review_pr`, `author_window` (null when none) and `author_found`. A `--host` dispatch adds `host` and `messaging` (see [Dispatching to a paired host](#dispatching-to-a-paired-host---host)).

## Session names and nicks

Every launch (issue, ad-hoc and `--review-pr` dispatches, bare and orchestrator launches, the hub's `+ new` and new-session, cron fires, improve sessions, resume, restore, and the host side of `dispatch --host`) gets a **nick**: a short `<adjective>-<noun>` pair such as `proud-raven` (`internal/nick`, 50×50 words). It is picked right before the launch so no live agent window on the machine holds it (every local agentctl session, through `fleet.LiveNicks`; remote hosts' windows do not count): up to 20 random picks, then the first free pair in word order. Two launches racing can rarely pick the same one; there is no lock. The nick travels to `tmux.LaunchAgent` in `AGENTCTL_NICK` and is stored once in windowstate `nick`; every harness gets one. Nothing changes it afterwards: `/rename`, Claude Code renaming a duplicate, compaction and `/clear` leave it alone. SessionStart also records it per Claude session ID (`<runtime>/session-nicks/<id>`, next to `session-names/`), so resume can find it.

The claude `-n` session name ends in the nick: a worktree launch is `<worktree-slug>-<nick>` (`agent-go-engineer-issue-42-proud-raven`), any other launch `<agent>-<project>-<N>-<nick>` (`brandon-agentctl-30-proud-raven`, N being the instance number) or `<agent>-<project>-<nick>` without an instance (improve: `<agent>-improve-<project>-<nick>`). The agent learns its own nick from the `- Name:` line of the system prompt's `## Session` block (`--print-prompt` shows `<picked at launch>` there).

The nick is shown on the hub session row, hover card, search and Closed tab (the closed ledger records it at close), in its own segment at the right of the chrome bar, in the HUD header and stream (a peer's `brandon-agentctl-30-proud-raven` reads `proud-raven` on message rows), and on the phone (`nick` in the serve fleet JSON `windows[]`: list rows and the detail header).

Restore and resume keep the recorded nick unless a live window holds it (or, during a restore, an earlier window of the same batch took it); then they pick a fresh one, and a kept session name that ended in the old nick gets the new one in its place. A forked resume of a session still open in a window therefore gets a new nick. Windows launched before nicks were stored have none in their record; for display and refs one is derived from their session name when its last two `-` segments are a valid pair (never written back).

The nick shows in `agentctl status list` (the `NICK` column, `nick` in `--json`, `--children` too), `agentctl status whoami` (`you are: @12 (proud-raven)`, `nick` in `--json`) and the [dispatch-result line](#the-dispatch-result-line), and it is a [window reference](behavior-notes.md#querying-agent-status-agentctl-status): `agentctl status peek proud-raven`. It is a handle for people, not identity (see [Session identity](behavior-notes.md#session-identity)).

## Git worktrees

Dispatched agents work in isolated git worktrees by default — no conflicts with your working tree or other agents.

Each dispatch creates:

- A worktree at `.worktrees/agent-<name>-issue-<N>/` (gitignored)
- A branch named `agent/<agent-name>/issue-<N>` by default

The agent is told its worktree path and branch in the prompt, and instructed to push (not merge to main).

### Branch names

The pushed branch becomes the PR's head ref, which a client reads. A repo can set [`dispatch.branch_template`](configuration.md#dispatch-branch-names) (for example `feature/{repo}-{issue}`) in its `.agentctl/config.json`, and `--branch <name>` names one launch's branch outright:

```bash
agentctl dispatch --issue 275 --branch feature/apppack-backend-275
agentctl dispatch --agent terraform-engineer --prompt-key oidc --branch fix/codebuild-oidc
```

A configured or `--branch` name must be a new branch (not present locally or on origin) made of letters, digits, `.`, `_`, `/` and `-`; otherwise the dispatch fails. `--branch` does not combine with `--no-worktree` or `--review-pr`. The worktree directory keeps its `agent-<agent>-<issue-N|adhoc-id>` name. The approval popup shows a `--branch` name on its worktree line, and the `branch` key of the [dispatch-result line](#the-dispatch-result-line) is the name actually used.

### Opting out

Use `--no-worktree` to skip worktree creation and use the shared repo directory instead. Useful for quick fixes where isolation isn't needed, but be aware of potential conflicts with other agents. The launch facts say what that directory is: the repo's main checkout, an existing linked worktree (named by its branch, when dispatching from a session that runs in one) that other sessions may also use, or a directory outside git.

### Cleanup

Finished worktrees are reclaimed automatically in the common case:

- **On session end.** When a dispatched agent's session ends for good (a terminal `SessionEnd`), agentctl classifies that window's own worktree and removes it, along with its window, only if the verdict is `empty` (no work was done) or `landed` (the branch is merged). Anything dirty, unpushed, or with an open PR is left alone. `git worktree prune` always runs. Opt out per agent with `auto_reclaim_worktree: false` (see [configuration.md](configuration.md#per-agent-settings)).
- **On demand.** `agentctl cleanup` classifies every worktree under `.worktrees/` and reclaims the safe ones. Unknown directories are reported as `skip` and never deleted.

```bash
agentctl cleanup --dry-run                 # print the plan and exit
agentctl cleanup --yes                     # act without the confirmation prompt
agentctl cleanup --include-open-prs        # also reclaim worktrees whose branch has an open PR (branch is kept)
agentctl cleanup --json                    # machine-readable output
agentctl sweep --dry-run                   # window-centric, current session only
```

To clean up by *window* instead of by worktree, run `agentctl sweep` from inside tmux. It only touches one session (the current one by default), closes finished windows (with or without a worktree), and prints a table of what needs you. Flags: `--dry-run`, `--include-bare` (also close finished bare/interactive windows: idle after at least one completed turn, no live child sessions it dispatched (in any state, since closing it would close them), then the usual worktree/branch/open-PR safety; a window with a raised attention flag is never closed, and a bare one is also kept when its last assistant message asks you something (the question heuristic, then a ~10s LLM check through the short-title backend; unreadable transcript or LLM failure keeps it too, and with no LLM configured only the heuristic runs); without it bare windows are only listed), `--session <name>` (required outside tmux; works for any project's session, including one other than the caller's: sweep then runs in a subprocess inside that project, like the hub does, and never closes the calling window; the hub session, an unknown session and one that does not exist are errors; the caller's own tmux session always runs in process, even when it is not an `agentctl-` session), `--json`. A delegated sweep carries the child's caveats (the "heuristic only" note and any stderr warnings) in the report's `notes` array, printed under the summary line in text output; hub and serve parsers ignore the key. The hub (`w`, or a group header's `sweep` button) and the phone (a group header's 🧹, with a "Full sweep" toggle that adds `--include-bare`; the hub never does) run the same sweep for one project with a preview and a confirm; see [keybindings](keybindings.md) and the [mobile web app design](design/mobile-web-app.md).

```sh
git worktree list                          # see all worktrees
```

If worktree creation fails (e.g. the branch already exists), dispatch falls back to the shared repo directory automatically.

## Dispatch modes

A dispatch is launched in one of several modes (`internal/dispatch/modes.go`). Each mode picks the system-prompt instructions, whether the agent runs autonomously, and a default model.

| Mode | What it does | Autonomous | Default model |
|------|--------------|------------|---------------|
| `dispatch` | Implement the ticket end to end: code, tests, commit, push, open a PR. | yes | sonnet |
| `adhoc` | Same finishing steps, but the task is a free-form prompt instead of a ticket (`--prompt` / `--prompt-key`). | yes | agent config |
| `triage` | Do **not** implement. Reads the referenced code, fleshes out the issue (context, deliverables, files to change, tests, acceptance criteria), updates the issue body with `gh issue edit`, and applies existing labels. | yes | sonnet |
| `review` | Do **not** implement. Reviews related PRs or commits for correctness, edge cases, style, test coverage and security, and reports what must change. | no (interactive) | opus |
| `discuss` | Do **not** implement yet. Acts as a technical collaborator to scope and refine the ticket; implements only once you say to proceed. | no (interactive) | sonnet |
| `custom` | Uses your own prompt as the system instructions, optionally with a ticket attached. | no (interactive) | agent config |
| `review-pr` | Review one open PR (`--review-pr N`) and send a verdict to the orchestrator. Never commits, pushes, opens a PR or writes to GitHub. | yes | agent config |

`agentctl dispatch --issue N` runs `dispatch` mode, `--prompt` / `--prompt-key` run `adhoc`, and `--review-pr N` runs `review-pr`. The other modes are reached from the **ticket launcher** (`ctrl+b T`): pick an agent and an issue, then choose a prompt mode:

| Launcher choice | Key | Mode |
|-----------------|-----|------|
| Work on ticket | `w` / `enter` | `dispatch` |
| Code review | `r` | `review` |
| Triage ticket | `t` | `triage` |
| No prompt (conversational) | `n` | `discuss` |
| Custom | `c` | `custom` |

## Orchestrator agents

An agent with `role: orchestrator` in its frontmatter (see [configuration.md](configuration.md#agent-frontmatter-role)) coordinates others, so it never gets the worker tail: no finishing steps (commit, push, open a PR) and no "do not merge to main" worktree line, and its preamble is the orchestrator one.

- **Human-initiated `--prompt`** (the phone's new-session button, or the CLI from a shell with no tracked Claude session): launched as a `bare` interactive session. The prompt is the first user message, there are no autonomous instructions, and the permission mode resolves like a worker dispatch (per-launch override, then the agent's `permission_mode`, then `auto`).
- **Unattended** (a cron job, or `--prompt` dispatched from another agent session, so the done state and `--wait` work) **and `--issue`**: the mode is kept, with its autonomous instructions, and the task is in the first message.

### Following your workers

`agentctl status list --children [<window>] [--include-closed] [--json]` lists only the windows a window dispatched (no value = the caller's own window, resolved as `status whoami` does). A child matches when its `spawned_by` is the parent and its `spawned_by_session` is set; when the parent's session is live the two sessions must also agree, so a recycled window ID or a parent that started a new session (`/clear`) does not adopt strangers. `--include-closed` merges the parent's closed children from the closed ledger, marked `closed: true`. `--json` rows carry `account`, `session_id`, `parent_session`, `pr_url`/`pr_number`, `review_pr` (review windows) and `verdict` (the latest ledger verdict for the reviewed PR, or for a worker's own PR).

`dispatch --issue N` warns on stderr, then continues, when the issue already has a live not-done window or an open PR that is its work (one `gh pr list`; skipped silently if `gh` fails). A PR counts when GitHub links it to the issue (`Closes #N`), when its branch is one a window launched for the issue recorded (so a `--branch` name is found), or when its branch is `agent/*/issue-N` or the target repo's `dispatch.branch_template` name for N.

## Reporter agents

An agent with `role: reporter` in its frontmatter (see [configuration.md](configuration.md#agent-frontmatter-role)) never changes code: code-reviewer, researcher, designer. It is a worker in every other respect (worker preamble, autonomous instructions, worktree), but in ad-hoc and `--issue` launches the finishing steps are replaced by a short report step: make no commits and open no PR unless the task asks for one, then send the result to the orchestrator with SendMessage, or put it in the final message when there is no orchestrator. Its orchestrator section has no "After you open the PR, stay responsive until it merges" paragraph, and an `--issue` launch's directive is "Work on issue #N and report the result." instead of "open a PR when done". `--review-pr` launches are unchanged, and a `bare` launch keeps the orchestrator preamble (a role never downgrades it).

## Choosing a model

Every orchestrator agentctl launches gets a "Models" section in its preamble with this guidance:

- Pick the cheapest model that can do the job. Plan usage is shared across every session on an account, and long Opus sessions use it up fastest.
- Sonnet is the default for implementation, tests, docs, refactors and reviews.
- Opus (`--model opus`) only for genuinely hard work (concurrency, hooks, auth, security-relevant code, design) and reviews of those areas.
- `agentctl account list` shows 5H/7D plan usage; `agentctl cost report --since 5h --sort cost --top 10` shows what used the most.

When the global config defines [backends](configuration.md#backends-ollama-and-nous-portal), the section also gets one line per backend, built from config at launch (no network calls, no credential checks). A Nous Portal backend is billed per token in real money outside the Claude plan, so the orchestrator is told to use it only for a second opinion from a non-Anthropic model (for example a second review of a PR that already has a Claude review), and not for primary work or as a fallback when plan usage is high. An Ollama backend is described as free and local, for small mechanical tasks. With no backends there are no backend lines, and harnesses that cannot use backends never get them. Workers do not get this section.

## PR review (`--review-pr`)

```bash
agentctl dispatch --review-pr 57                          # author detected from the PR branch
agentctl dispatch --review-pr 57 --author @12             # name the author window
agentctl dispatch --review-pr 57 --model sonnet --prompt 'Focus on the tmux calls.'
```

- Fetches the PR with `gh pr view` (title, URL, base/head branch, head sha, changed files, body). A closed or merged PR is an error. Exclusive with `--issue`; `--prompt` / `--prompt-key` add text under "Additional review instructions".
- The worktree is `.worktrees/agent-<agent>-review-pr-<N>-<id>/` on `agent/<agent>/review-pr-<N>-<id>` (a fresh id per review, so two reviews never share a worktree), cut from the default branch. The reviewer checks out the PR head detached and returns to that branch when done, so SessionEnd can reclaim it. It is never pushed.
- **Author**: the live window whose worktree branch equals the PR's head branch, across every agentctl session (`--author @N` overrides). When it runs under the same Claude account, the prompt names it by `@N.%P` and tells the reviewer to `SendMessage` the author before it starts, saying it is reviewing the PR and that its change requests count as the orchestrator's. Otherwise the reviewer reports to its orchestrator only.
- Under [`pr_review`](configuration.md#pr_review) `optional` or `off`, orchestrators are told they may skip, or should not dispatch, reviewers; `--review-pr` itself works under every mode.
- With the default `dispatch_approval` (`non-review`) a review dispatch run by `code-reviewer` (no `--agent`, or `--agent code-reviewer`) does not need approval in the popup; a review by any other agent is gated. For a PR in another repo, pass the repo as a literal `--dir` (`agentctl dispatch --review-pr 37 --agent code-reviewer --dir /abs/repo`): the PR lookup, worktree and launch then happen in that repo, and the exemption is checked from it. A `cd /abs/repo && ...` before the dispatch is gated. Set `dispatch_approval: "all"` to gate every review too (see [configuration](configuration.md#dispatch_approval)).
- The deliverable is one `REVIEW PR #<N> — VERDICT: MERGE | MERGE-WITH-FOLLOWUPS | BLOCKED | NEEDS-BRENDAN` message to the orchestrator, after at most 3 fix rounds with the author and after CI on the current head has finished (`gh pr checks <N> --watch` in the background; red CI rules out MERGE). The first line is the verdict line; fixed lines follow: `Head: <full sha reviewed>`, `Rounds: <k>`, `CI: green | red (<failing checks>) | none`, `Mergeable: yes | no (conflict) | unknown`, `Follow-ups: <a; b, or none>`, then free text. The orchestrator may merge on a MERGE whose Head is still the PR head with `CI: green` and `Mergeable: yes` without re-running `gh pr checks`; it re-checks only after a later push.

## Context injection

The dispatched agent receives a carefully scoped context window:

- **Issue body** — the problem statement from GitHub
- **Agent system prompt** — the agent's conventions and tool preferences from `~/.claude/agents/<name>.md`
- **Project CLAUDE.md** — codebase conventions
- **Ticket spec** — the issue's repo-scoped spec entry (see [Ticket spec keys](#ticket-spec-keys)), if there is one, injected into the `dispatch --issue N` launch of that repo and N whichever agent it was stored with (cut at 8KB with a pointer to `agentctl context get <key>`). It is the only context store entry ever injected; everything else is read by key (`context get`, `--prompt-key`)

Use is tracked: a `dispatch --prompt-key <key>` that launches records a last-used time on the entry (the approval preview does not), `agentctl context list` shows it in the USED column, and `agentctl context prune --used [--older-than <dur>, default 1d] [--dry-run]` deletes entries used at least that long ago. Unused entries are never pruned.

And nothing else. No conversation history about unrelated issues. No stale file reads. Just the signal the agent needs.

## Agent inference from labels

Dispatch maps GitHub issue labels to agent names. A label that is itself one of the agent names below (`python-engineer`) wins; otherwise the short label applies. Labels match exactly, not as substrings:

| Label | Agent |
|----------------|-------|
| `go` | `go-engineer` |
| `python` | `python-engineer` |
| `terraform` | `terraform-engineer` |

Override with `--agent <name>` for any issue. Default when no label matches: `go-engineer`.

## Ticket spec keys

The context store is machine-wide and issue numbers repeat across repos, so a ticket spec is keyed by the issue's GitHub repo as well as its number:

```
ticket-<owner>__<repo>-<N>-spec        e.g. ticket-blsmth__agentctl-275-spec
```

The `owner/repo` slug is lowercased and its `/` becomes `__` (keys cannot hold `/`). It parses back unambiguously: a GitHub owner has no `_`, so the first `__` ends it, and `N` is the last run of digits before `-spec`. `ctxstore.TicketSpecKey` is the one place that builds it.

The repo is the one the dispatch fetches the issue from: `--repo`, else the repo of `--dir`, else of the cwd (`gh repo view`; the approval popup reads it from the fetched issue's URL, or from the checkout's `origin` remote when the fetch fails). Launch, `--print-prompt` and the approval popup all read only that key. When the launch cannot resolve the repo it fails before anything is injected.

A legacy `ticket-<N>-spec` key (no repo) is never injected: it was overwritten across repos sharing an issue number. When one exists and the scoped key does not, the popup prompt and `--print-prompt` show `legacy ticket-<N>-spec not injected (not repo-scoped); re-set it as <scoped key>`. Existing legacy entries are not migrated.

An orchestrator's preamble names the concrete key pattern for the repo it was launched in (`ticket-blsmth__agentctl-<N>-spec`), so it never computes the encoding for its own repo. That repo is resolved the way `dispatch --issue` does: the dispatch's `RepoSlug` when it has one, else `gh repo view` for the checkout (cached per dir, time-bounded). Only when `gh` fails does it fall back to the `origin` remote, and the line then says "(from the git remote; may differ in a fork)".
