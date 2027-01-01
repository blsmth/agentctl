# Demo scenes

Each `*.yaml` file here describes one demo world and the keys a generated vhs tape sends to it. `just demo <scene>` seeds it for poking around; `just demo-shot <scene> [out]` seeds it and renders it to `demo/out/<scene>.png` (or `.gif`). A scene can be a bare name (resolved here, with or without `.yaml`) or a path to any file; anything containing a `/` is a path, e.g. `just demo-shot /tmp/bug-123.yaml` or `./hub.yaml`. Relative paths are resolved from the repo root. `just demo` prints the exact `tmux -L <label> attach` command; the label is `agentctl-demo` for the default root and `agentctl-demo-<hash>` for a custom `AGENTCTL_DEMO_ROOT`. `just demo-phone-shot <scene> [out]` renders the phone side (see Phone). `just demo-check <scene>` validates a file without starting anything.

Decoding is strict: an unknown key, a bad state or mode, a `spawned_by` that names no window, or a step with two actions fails with an error naming the field.

## Schema

```yaml
description: free text                # optional
output: png                           # png (default) | gif. gif records every visible step; screenshot steps still write PNGs

terminal:                             # all optional
  cols: 160                           # 40-400, default 160
  rows: 45                            # 8-200, default 45
  theme: Catppuccin Mocha             # any `vhs themes` name
  font_size: 14                       # px, default 14
  hub_left: 95                        # hub list width in columns (the live hub caps it at 56 otherwise); default: unset
  padding: 20                         # px, default 20
  framerate: 15                       # gif framerate, 5-60 (vhs default 50); lower makes smaller gifs

config:                               # optional; network, notifications, monitor, titles and metrics are always off
  theme: catppuccin-mocha             # agentctl theme (see `agentctl` theme picker); default: agentctl's default
  dispatch_approval: all              # all (default) | non-review | off
  serve: true                         # fake a running `agentctl serve` so the hub shows "📱 on" (a stub on a socket in the demo's state dir); default false. A live phone (see Phone) runs the real one instead
  statusline_format: rich             # rich | complementary | full | mobile | minimal; default: agentctl's default
  default_agent: go-engineer          # default_agent: what a hub launch (`n` then `a`) uses; a fake ~/.claude/agents/<agent>.md is written for it. Launched windows run a live fake `claude` (start screen, idle row) that never reaches the network; see hub-launch.yaml
  new_window_position: right          # left (agentctl's default) | right; see hub-orchestrate.yaml
  cron: true                          # set cron.enabled (default false). No ticker is installed and claude is stubbed, so nothing fires either way; true only drops the hub's "cron is off" warning

projects:                             # at least one; each becomes ~/code/<name> and session agentctl-<name>
  - name: acme-api                    # lowercase letters, digits, dashes
    branch: main                      # default main
    commits: [Initial commit, Add X]  # commit subjects, oldest first; default [Initial commit]
    dirty: [README.md]                # files left modified in the checkout

windows:                              # in tmux order per project
  - key: orch                         # unique; steps and spawned_by refer to it
    project: acme-api                 # must be in projects
    agent: orchestrator               # agent name; a fake ~/.claude/agents/<agent>.md is written
    instance: orchestrator            # default: agent, then agent:2, agent:3 within the project
    mode: bare                        # bare (default) | dispatched | adhoc | review-pr
    state: idle                       # working | blocked | idle (default) | done
    seen: false                       # default false for done (shows ✓), true otherwise
    since: 4m                         # how long ago it entered its state (Go duration)
    select: true                      # make it the session's current window (one per project)

    nick: proud-raven                 # optional window nick (hub row, chrome bar, HUD, phone); rows without one show none
    title: Rate limiter rollout       # short title shown in the hub
    kind: build                        # short-title kind (dispatched windows only); review-pr defaults to review
    ticket: 142                       # dispatched only
    ticket_title: Add rate limiting
    task: Free-form task line         # ad-hoc task; review-pr defaults to "Review PR #N"
    review_pr: 138                    # required with mode review-pr
    pr: 64                            # PR the window opened
    branch: agent/x/issue-142         # default: agentctl's branch for the mode; bare uses the project branch
    worktree: true                    # default true for every mode but bare (bare cannot have one)
    dirty: [internal/x.go]            # files left modified in the window's worktree
    spawned_by: orch                  # key of the dispatching window: same project, listed earlier, not bare

    model: claude-opus-5-5            # default claude-opus-5-5
    cost_usd: 1.87
    ctx_pct: 22                       # 0-100
    turns: 9
    last_tool: go test ./...          # default: the transcript's last tool call

    pending_tool: Bash                # blocked only (required): the tool awaiting permission
    pending_detail: psql -f m.sql     # blocked only: its command or path
    permission:                       # blocked only: the dialog drawn in the pane
      title: Bash command             # default "Bash command"
      command: psql -f m.sql
      description: Apply the migration
      option2: Yes, and don't ask again for psql commands

    spinner: "Testing… (41s · ↓ 1.2k tokens · esc to interrupt)"   # working only
    transcript: rate-limiter          # fixture demo/transcripts/<name>.yaml, or an inline transcript (below)
    approval: agentctl dispatch ...   # Enter in this pane runs the real hook-validate-bash with this command
    reply:                            # idle only, not with approval: a scripted turn (see Scripted turns)
      - say: I'll split this in two.
        delay: 1500ms                 # pause before the entry, up to 10s
      - tool: Bash
        input: {command: 'agentctl dispatch --agent go-engineer --prompt "..."'}
    # or several turns (see Storyboards):
    # reply:
    #   - trigger: prompt             # default; the first turn must be prompt
    #     entries: [...]
    #   - trigger: {after: [api, billing]}   # worker script keys or agents
    #     entries: [...]
    scheduled_by: nightly-deps        # a schedule's name: the window was launched by that cron job (⏲ tag, the job's running window)

schedules:                            # optional `agentctl cron` jobs for the hub's Schedules tabs (T)
  - name: nightly-deps                # cron job name rules
    project: billing-svc              # must be in projects; the job's dir is its checkout
    agent: go-engineer                # a fake agent file is written for it
    schedule: "30 2 * * *"            # 5-field cron or @daily etc.
    prompt: Bump the dependencies.    # required
    paused: false                     # default false
    worktree: true                    # default true
    timeout: 45m                      # optional Go duration
    runs:                             # runs.ndjson entries, oldest first
      - {ago: 4h, result: "failed:launch", note: "worktree exists"}   # fired | failed:<reason> | skipped:<kind> | timeout

closed:                               # optional closed-ledger records for the hub's per-project Closed tabs (C)
  - project: acme-api                 # must be in projects; the record's project dir is its checkout
    agent: go-engineer
    title: Webhook Retry Backoff      # required (the record's short title)
    nick: calm-otter                  # optional nick recorded at close
    ago: 14m                          # how long before now, e.g. 3h
    done: true                        # a finished session (✓), default false (○)
    pr: 412                           # optional PR number

hosts:                                # optional paired remote hosts, drawn read-only after the local groups (hub, status)
  - name: homelab                     # a host name (lowercase, not "local"); a record + fleet cache are written, nothing runs
    down: true                        # unreachable: rows are the last known ones, dimmed; default false (live)
    down_ago: 25m                     # with down: when it went down
    groups:
      - project: agentctl             # the host's project (session agentctl-<project>)
        windows:
          - agent: go-engineer
            state: working            # working, blocked or idle
            done: false               # ✓ with state idle
            title: Fleet Federation   # the row title (and label)
            recap: Wiring hostwatch.  # optional; default the title
            issue: 508                # optional

workers:                              # optional: scripts dispatched workers play (see Storyboards)
  - key: api                          # default: the agent; trigger.after names it
    agent: go-engineer                # required: the dispatch's --agent
    prompt_contains: rate limiter     # optional substring of the dispatch prompt (any case)
    project: acme-api                 # optional: the project the worker runs in (--dir)
    title: Orders Rate Limiter        # short title the hub row shows
    kind: build                       # short-title kind
    pr: 64                            # PR link written when the script ends
    end: done                         # done (default, ✓) | idle | blocked
    permission: {command: psql -f m.sql}   # end blocked only (required): the dialog drawn
    model: claude-opus-5-5            # default claude-opus-5-5
    entries:                          # like a reply turn: say/tool with delays
      - tool: Bash
        input: {command: go test ./...}
        result: ok
      - say: Opened PR 64.            # the last say is the report the orchestrator receives

prs:                                  # optional: pull requests the demo's fake gh answers for (see Pull requests)
  - number: 64                        # required
    project: acme-api                 # required; the repo is acme/<project>
    title: Add orders rate limiter
    body: Free text                   # gh pr view
    branch: agent/x/y                 # head branch; default: the branch it is opened from
    author: dana-demo                 # GitHub login (default dana-demo)
    state: open                       # open (default) | merged | closed
    checks: pass                      # pass (default) | fail | pending | none
    mergeable: yes                    # yes (default) | no (conflict) | unknown
    files: [internal/api/ratelimit.go]
    additions: 131
    deletions: 2
    diff: |                           # gh pr diff; default: a header per file
      ...

issues:                               # optional: issues the fake gh answers `gh issue view N` for (see Pull requests)
  - number: 142                       # required
    title: Add token-bucket rate limiter
    body: Free text                   # what the dispatch approval previews as the worker's prompt
    state: OPEN                       # OPEN (default) | CLOSED
    labels: [go, backend]

context:                              # optional: agentctl context store entries, e.g. a ticket spec the approval previews
  - key: ticket-acme__acme-api-142-spec   # required; repo-scoped spec key of issue 142 of acme/acme-api
    content: Free text

steps:                                # one action per step
  - attach: orch                      # attach the vhs client to a window (later attaches switch-client)
  - prefix: g                         # tmux prefix (C-b) then this key
  - type: some text                   # typed as-is (no quotes or backticks)
    speed: 45ms                       # only with type: per-character delay, up to 1s (default 30ms)
  - key: Enter                        # Enter Escape Tab Space Backspace Up Down Left Right PageUp PageDown
    repeat: 3                         # only with key
  - ctrl: c                           # Ctrl+<letter>
  - sleep: 1500ms                     # up to 1m
  - wait: agentctl hub                # regexp the screen must match (20s timeout), no slashes
  - screenshot                        # writes <out>.png; later ones <out>-2.png ...
  - screenshot: popup                 # writes <out>-popup.png
  - view: limiter                     # point the hub's live viewer at a window: a window key or a worker script key (see Storyboards)
  - hide                              # stop recording (gif)
  - show
```

## Scripted turns

A window with `reply:` behaves like an idle Claude Code session waiting for a prompt. Keys sent to its pane echo into the `❯` input box (Backspace deletes, arrows are ignored); Enter submits: the prompt moves into the transcript as a `❯` line and the reply plays. Each entry appears after its `delay` (defaults: 1.5s before the first, 1s before a say, 0.8s before a tool), under a `✻ Thinking… (Ns · esc to interrupt)` spinner that counts up; the turn ends with `✻ Brewed for Ns`. A list of entries is one turn; for more, see Storyboards.

The pane fires the real hooks the way Claude Code does, so the window's row changes live: `hook-user-prompt` on Enter (working), `hook-pre-tool` and, for Bash, `hook-validate-bash` before each tool, `hook-post-tool` (or `hook-post-tool-failure`) after it, and `hook-check-done` at the end (idle, fired while the spinner is still up, then the footer). Each finished entry is appended to the window's JSONL transcript, so the hub's recap and HUD follow the turn. A Bash entry whose command is `agentctl dispatch ...` really runs, from the window's checkout with the demo PATH, once hook-validate-bash allows it: the real dispatch opens a real worker window (the fake `claude`, which shows the prompt and plays the matching worker script, or stays working under a short title cut from the prompt when none matches) with `spawned_by` set, and the call's result line is the command's `Dispatched ...` line. A deny shows `Denied: <reason>` and nothing runs. A Bash entry whose command starts with `gh` really runs too, against the demo's fake gh (see Pull requests); its result is the command's output unless the entry sets `result`. Every other tool only shows its `result`. Agents named by `--agent`/`-a` in those commands get agent files. Use `--prompt` or `--review-pr` dispatches: the fake gh has no issues, so `--issue` fails. With `dispatch_approval` at the demo's default (`all`) every dispatch, reviews included, waits for the approval popup (`non-review` exempts `--review-pr` reviews by code-reviewer, agentctl's own default); set `off` to skip it, or answer it from a live phone (see Phone).

Reach the pane through the hub's live viewer: open the hub (`prefix: g`), and `key: Enter` on the selected row focuses the viewer, so typed keys go to the agent. Set `new_window_position: right` in such a scene: with the default (`left`) every dispatched window is inserted before the others, and tmux re-syncs the viewer's grouped session by window index, so the viewer (and the hub selection) jumps to another window.

## Storyboards

A storyboard is a scene that plays a whole multi-agent story with no tokens and no network: an orchestrator dispatches workers, the workers do their work and finish, the orchestrator reacts, and so on. `storyboard.yaml` is the stock one (render it with `just demo-shot storyboard`): a live phone approves the two worker dispatches while the terminal shows the popup, `view:` follows the limiter worker through a failing then passing test, the workers open their PRs with `gh pr create`, the orchestrator dispatches `--review-pr 64`, and it merges both PRs with `gh pr merge`.

**Worker scripts.** Each dispatch in a reply really runs and starts the demo's fake `claude` with the dispatch's `--agent`, prompt and working directory. It plays the first `workers:` script whose `agent` matches, and whose `prompt_contains` (any case) and `project` match when set; the project is the `~/code/<project>` the worker's directory (its worktree) is in. The script plays like a reply turn with the real hooks (UserPromptSubmit, PreToolUse, hook-validate-bash, PostToolUse), so the worker's row goes working, then the window gets `title`/`kind` as its short title (titles are off in the demo, so write it the way the title pipeline would), and the turn is appended to the session's JSONL transcript, which the recap, HUD and cost read. At the end the window gets `pr` (its PR link) and the script ends in `end`: `done` fires Stop, which marks a dispatched window done (✓); `idle` fires Stop and then clears done; `blocked` draws `permission` as Claude Code's dialog and fires PreToolUse and the `permission_prompt` Notification, which marks the row blocked. A dispatch no script matches spins working, as in `hub-orchestrate`. Agents named by worker scripts get agent files.

**Multi-turn replies.** `reply:` may be a list of turns, each `{trigger, entries}`. The first turn's trigger is `prompt` (the typed Enter, as before). A later turn's trigger is `prompt` (the next typed Enter after the previous turn ends) or `{after: name}` / `{after: [names]}`: it starts by itself once every worker script named has ended. A name is a script `key`, or an agent, which stands for every script with that key or agent. Such a turn opens with one `✉ <agent> (<project>): <report>` line per worker (the report is the script's last `say`), as an incoming agent message, fires UserPromptSubmit with those lines and plays. A worker that never ends leaves the turn waiting; the check runs every 250ms and stops with the pane. Strict decoding applies: a turn needs entries, `after` must name a script, a reply cannot mix entries and turns, and a worker script needs `agent`.

**Cross-project dispatch.** `agentctl dispatch --dir ~/code/<other-project> ...` in a reply works as for real: the worktree is cut in the other project, and the window opens in the dispatching window's tmux session (real agentctl creates a dispatched window in the session it was dispatched from, whatever `--dir` says) with `spawned_by` the orchestrator, so the hub shows it under the orchestrator. Set `project:` on its worker script to tell it apart from a same-agent worker in the orchestrator's project.

**Following a worker.** A `view: <key>` step points the hub's live viewer at a window, so the recording can watch a worker read, edit and run its tests, then `view:` back to the orchestrator. The key is a scene window's or a worker script's (a window key wins); for a worker it waits up to 15s for the window its dispatch opened (the fake claude records it under `<root>/storyboard/started/`). The tape runs `agentctl-demo view` from tmux's command prompt while recording is hidden, so the gif cuts straight to the new window; it switches the viewer the way a click on a chrome-bar tab does, and the hub list follows within a second. It needs the hub open with a row shown live, and the target in the viewed project's tmux session (where dispatched workers open, `--dir` ones included); otherwise it shows a tmux message and the viewer stays put.

**Timing.** Every pause is scripted (`delay`), so a storyboard plays the same way each run; the only variable is how long a real dispatch takes to open its window, which `wait:` steps absorb. Wait on text that appears once the moment you want has happened (a hub row title, a turn's say, `Brewed for`) and add a short `sleep:` before a screenshot: the hub polls window state once a second.

## Pull requests

`gh` on the demo PATH is a fake that never reaches the network: it answers from the scene's PRs (`prs:`, plus one per window and worker script `pr:` not listed there, titled after the window or script), kept in `<root>/storyboard/prs.json`. Repositories are `acme/<project>`; with no `--repo`, the project and branch are the working directory's. It answers `gh pr view` (by number, URL or branch, the current branch by default; `--json` with the fields agentctl reads and `--jq .field` paths), `pr checks` (`build`, `lint` and `test`, from `checks`, with gh's exit codes), `pr diff [--name-only]`, `pr list [--state] [--head] [--json]`, `pr create` (opens the PR a worker script declares, else the lowest-numbered unopened one in the project, else the next number from 101; the head is the current branch), `pr merge` (refused when `mergeable: no` or checks fail or are pending; marks the PR merged), `pr review --approve|--request-changes|--comment`, `pr comment`, `pr close`, `pr ready`, `repo view` and `auth status`, and the REST reads behind the hub's CI chip (`gh api repos/acme/<p>/pulls/<n>`, `.../commits/<sha>/check-runs` and `/status`, `user`), and `gh issue view N [--repo] [--json url,title,body,state,labels]` from the scene's `issues:` (`number`, `title`, `body`, `state` OPEN or CLOSED, `labels`; kept in `<root>/storyboard/issues.json`), which the dispatch approval popup's issue preview reads (`approval-issue.yaml`); an issue not listed fails like a missing one on GitHub. Anything else, other issue commands and API writes included, fails with "not faked in the agentctl demo".

A PR a worker script declares (`pr:` on the script) stays invisible to gh until the worker opens it: with its own `gh pr create` entry, or when its script ends. So `agentctl dispatch --review-pr 64` works once the worker has opened PR 64: agentctl fetches it, finds the worker's window by the PR's head branch, and the review dispatches like a real one.

## Phone

An optional `phone:` block drives the phone web app over the same fleet. `just demo-phone-shot <scene-or-path> [out]` serves the scene on the dev server (`devserver -scene`: loopback, free port, no tmux or real state), plays the steps with Playwright (WebKit, the `just web-test` install) and writes `demo/out/<scene>-phone.png`. The first unnamed screenshot is `<scene>-phone.png`, later unnamed ones `<scene>-phone-2.png` ...; named ones are `<scene>-phone-<suffix>.png` and are not counted. Strict like the rest of the schema.

```yaml
phone:
  viewport: {width: 393, height: 852, dpr: 3}   # default iPhone 15; width 200-1200, height 300-2400, dpr 1-4
  theme: light                                   # light (default) | dark
  live: false                                    # true: play alongside the terminal against the real serve (see Live phone)
  steps:                                         # at least one, and at least one screenshot
    - open: fleet                                # fleet | schedules | approvals | window:<key> | terminal:<key> | approval:<key>
    - sleep: 1500ms                              # up to 1m
    - tap: Approve                               # visible text, or css:<selector>
    - wait: Do you want to proceed?              # visible text, or css:<selector> (10s)
    - screenshot                                 # or screenshot: <suffix>
```

`sleep: 1500ms` pauses (up to 1m). `open: approvals` shows the pending approvals list.

`approval:<key>` needs a window with `approval:` set; only those windows have a remote approval open, and the phone shows them blocked with the pane drawn as it is while agentctl's hook holds the command (no Claude dialog yet). A plain `blocked` window shows Claude Code's permission dialog and has no remote approval. A window's pane text is drawn by the same renderer as the terminal demo (`internal/demo/pane.go`, from its transcript), so `just demo-pane-check` covers both. `terminal:<key>` opens the live terminal route, which the dev server cannot serve (no tmux), so it shows the app's unavailable state.

Mapped to the phone: `agent`, `mode` (dispatched shows as `dispatch`), `state` (done is idle plus done, or the unseen turn-done mark for a bare window), `title` and `kind` (review-pr defaults to `review`), `ticket`/`ticket_title`, `task`/`review_pr`, `pr`, `branch` (not bare), `spawned_by` (the parent/child tree), `model`, `cost_usd`, `ctx_pct`, `since`, `last_tool` (else the transcript's last tool, then its last text), `pending_tool`/`pending_detail`/`permission` (the pane dialog), `approval` (the remote approval and its pane), and from the transcript the recap (away summary, else ticket or task, else title), the prompt and the pane.

### Live phone

With `live: true` the phone steps play during `just demo-shot`, at the same time as the terminal steps, against the real app on the demo world, so a phone step can answer the approval popup the terminal shows mid-story (`storyboard.yaml` does this). `up` starts the real `agentctl serve` from the demo's agentctl, against the demo's own state dir, listening on `127.0.0.1` only (a free port) with `allow_cidrs: [127.0.0.1/32]`, write endpoints on and keep-awake off; it is stopped with the demo (`just demo-stop`, or the next `up`). The seeder pairs one device straight into serve's device store, and the Playwright driver sends its cookie (accepting the demo CA's certificate). The hooks open remote approvals on that serve as they would on a laptop, so an `open: approvals`, `wait: css:button.btn.primary`, `tap: css:button.btn.primary` sequence approves the dispatch the terminal is waiting on, and the popup closes. A live phone waits up to 90s per wait or tap (the story paces it). `approval:<key>` is dev-server only (an approval's ID is not known ahead). `just demo-phone-shot` refuses a live scene. It needs the Playwright install (`just demo-phone-shot hub` once, or `npm ci` in `internal/serve/e2e`); its screenshots are named as above and listed with the terminal's.

No phone equivalent: `schedules` and `scheduled_by` (the phone's `open: schedules` shows the dev server's own demo jobs), `seen`, `turns`, `instance` (rows show the agent), `worktree`/`dirty`, `spinner` (drawn in the pane only), `select`, `projects[].commits/dirty/branch`, `config.*`, `terminal.*`, the per-project `shell` window (the phone fleet has no shell rows) and the pane statusline (it needs the real `agentctl statusline` process).

## Transcripts

A transcript is what the fake pane draws as Claude Code output, and it is also written as Claude Code JSONL under the fake account's `projects/` dir, so the hub recap, HUD stream and cost columns read it like a real session. Fixtures live in `demo/transcripts/<name>.yaml`; a window can also inline one under `transcript:`.

```yaml
title: Orders rate limiter            # ai-title record
recap: One-line away summary          # system/away_summary record (the hub recap)
pr: 64                                # pr-link record
entries:                              # exactly one of user, say or tool per entry
  - user: The prompt
  - say: Assistant text
  - tool: Bash                        # any tool name; Edit shows as Update
    input: {command: go test ./...}   # the tool_use input; command/file_path/pattern is shown
    result: ok                        # tool_result text (first lines shown)
    diff: |2                          # Edit/Write diff lines: +added, -removed, " "context
       context line
      -old line
      +new line
    error: false                      # draw the call as failed
    running: true                     # last entry only: no result yet ("Running…")
```

Use `|2` for a diff block whose first line starts with a space (context line), so YAML does not take that space as indentation.
