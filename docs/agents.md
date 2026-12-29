# The agentctl agent team

agentctl is built by Claude Code sessions that agentctl itself dispatches. Each one runs in its own window and worktree, does one job, and ends with a PR or a report. Repo-wide rules are in [CLAUDE.md](../CLAUDE.md); each role's full instructions are in its agent definition. This page says who does what, in what order, and how to dispatch them.

## Roster

| Agent | Scope | Does | Changes code? | Ends with |
|---|---|---|---|---|
| `brandon` | project (`.claude/agents/`) | Lead: triage, specs, dispatch, merge on verdict, install. Never writes code or reads diffs | no | merged PR + `just install` |
| `go-engineer` | global | All Go, `web/` JS and tests. `--model opus` for hooks, dispatch, tmux, serve/auth, concurrency | yes | PR |
| `code-reviewer` | global | Reviews every PR, works fixes out directly with the author | no | `REVIEW PR #N — VERDICT: ...` |
| `ux-designer` | global | Optional UI check for hub, chrome bar, popup, HUD or phone changes, from demo screenshots | no | prioritized change list |
| `qa` | project (`.claude/agents/`) | After merge + install, shows the change works for real (CLI, demo harness, phone shots) | no | `QA PR #N — WORKS / PARTIAL / BROKEN` |
| `tmux-man` | global | tmux debugging | rarely | diagnosis |
| `researcher` | global | Prior art, internals, evidence for a decision | no | report in `/tmp` |
| `artifact-engineer` | global | Reports, dashboards, mockups for Brendan | no | artifact URL |
| `fleet-improver` | global, cron `fleet-improve` nightly | Fixes recurring problems in agent definitions, config and agentctl | sometimes | PRs + run record |

`.claude/` and `.agentctl/` are gitignored here, so the project agents (`.claude/agents/`) and the project templates listed below (`.agentctl/templates/`) live only in the main checkout (`~/code/personal/agentctl`); `team-bootstrap` is a global template in `~/.config/agentctl/templates/`. None of them ship with the repo.

## Pipeline

Every change runs in this order. The lead does not skip steps other than the optional UI check and QA steps; the only other shortcut is the lead's own true one-liners.

1. **Triage** (`brandon`). Ticket only for multi-PR work Brendan must review first (spec in the context store as `ticket-<owner>__<repo>-<N>-spec`, e.g. `ticket-blsmth__agentctl-275-spec`; a bare `ticket-<N>-spec` is never injected); everything else is an ad-hoc dispatch.
2. **Build** (`go-engineer`). The prompt names files, behavior, edge cases and tests. Engineers never write `docs/specs/`; the lead archives specs.
3. **Review** (`code-reviewer`). Every PR. The reviewer applies the load-bearing rules in CLAUDE.md (detach/`os.Executable` stubs, `testenv` `TestMain`, `assets.go`, gated-command guards) and runs `just web-test` when `web/` or JS fixtures change.
4. **UI check** (`ux-designer`). Optional; the lead decides per PR, and only for PRs that change something a person sees in the hub, chrome bar, popups, HUD, statusline or phone. Run it for new screens, new layouts or interaction changes; skip it for small visual fixes (text, alignment, colors, follow-up nits) that the reviewer can judge from the demo screenshots. It runs on Opus; add `--model fable` only for a redesign or a new surface that needs a deeper design pass. Feeds back through the reviewer before the verdict. The lead says whether it ran and why.
5. **Merge** (`brandon`). On `MERGE` / `MERGE-WITH-FOLLOWUPS` whose `Head:` is still the PR head with `CI: green` and `Mergeable: yes` (the reviewer waited for CI; re-run `gh pr checks` only if a push happened after the verdict, or when no review was used: workers claim green early). Follow-ups go to the lead's notes or a new dispatch.
6. **Install** (`brandon`). `git pull origin main` in the main checkout, then `just install`. Never `just upgrade` / `just restart` without asking Brendan.
7. **QA** (`qa`). Optional; the lead decides per PR. Run it when the change depends on live state that tests and the UI check's demo captures cannot reach (tmux, hooks, dispatch and approvals, serve and the phone, real ledgers or config, install and hot reload, mouse input). Skip it when review and the UI check already exercised the behavior, such as hub rendering verified in the demo harness. The lead says which it chose and why. `BROKEN` → a fix dispatch to the original engineer; live-only checks it could not do go to Brendan as one-minute steps.

Human gates: Brendan approves every non-review dispatch in the popup, reviews plans for ticketed work, and answers `NEEDS-BRENDAN` verdicts.

## Dispatch lines

Run from the repo. Every brief: `agentctl context set <key> '...'` in its own call, then `--prompt-key <key>`. The key holds a full brief (Goal, Scope, Edge cases, Done...) however small the task; inline `--prompt` is for a one-line note on a review or a template.

| Work | Command |
|---|---|
| Go feature or fix | `agentctl dispatch --agent go-engineer --prompt-key <key>` (add `--model opus` for hard Go) |
| Ticketed work | `agentctl dispatch --issue <N>` |
| Review a PR | `agentctl dispatch --review-pr <N> --agent code-reviewer` (`--model opus` for hooks/auth/concurrency) |
| UI check of a PR | `agentctl context set ux-<N>-prompt '...'` (brief: review the UI change in PR #<N> from demo screenshots, `just demo-shot` / `demo-phone-shot`; send the list to the reviewer in @<R>), then `agentctl dispatch --agent ux-designer --prompt-key ux-<N>-prompt` |
| QA after install | `agentctl context set qa-<N>-prompt '...'` (brief: QA PR #<N>, what should now work), then `agentctl dispatch --agent qa --prompt-key qa-<N>-prompt` |
| Research | `agentctl dispatch --agent researcher --no-worktree --prompt-key <key>` |
| Report or mockup | `agentctl dispatch --agent artifact-engineer --prompt-key <key>` |
| Common jobs | `agentctl dispatch --template <bugfix\|flaky-test\|docs-drift\|release-notes\|host-perf\|log-audit> --prompt '...'` |

## Setting up a team in another repo

The same three pieces work in any repo: role agents in `.claude/agents/`, a roster page like this one, and a pipeline section in the repo's CLAUDE.md that the lead follows. The `team-bootstrap` template drafts all three from a one-paragraph description:

```
agentctl dispatch --template team-bootstrap --dir <repo> --prompt '<what the repo is, who works on it, what must stay human>'
```

There is no team object in agentctl: a team is a convention built from project agents, `role:` frontmatter, `@shared` includes and templates.
