---
name: artifacts
description: Publish a report, summary, table, chart, dashboard, comparison, mock website or UI, diagram, or any other visual feedback as an agentctl artifact and send the human a URL they can open on their phone or laptop. Use whenever you want to show the human something that is clearer rendered than described in chat.
---

# Artifacts

`agentctl artifact add` publishes a file and prints a direct link (`https://<host>:<port>/a/<id>/latest/`) plus the phone app link. The direct link opens in any browser on the LAN or VPN with no pairing: anyone with the link can view it. It is served by `agentctl serve` at `/a/<id>/<rev>/` inside a sandbox: scripts run, but there are no cookies and no access to any API. `https:` CDNs work (Chart.js, Mermaid, Tailwind CDN); the phone then needs internet.

## Artifact or text?

Publish when the output is a table over ~5 rows or 3 columns, a comparison, chart or dashboard; a report over ~30 lines or one to scroll, sort or revisit; a diagram, mockup or design option; or anything the human judges visually.

Answer in text when it is a short answer, a yes/no, a status line, a code snippet or a diff. Never publish to look thorough; still say the one-line conclusion in chat.

## Pick the kind

| Kind | Use for | Input |
|---|---|---|
| html | charts, dashboards, mockups, diagrams, comparisons, anything interactive | one `.html` file (preferred) or a directory with `index.html` |
| markdown | prose reports, notes, tables (rendered server-side, light/dark) | `.md` |
| image | screenshots, SVG graphics | `.png` `.jpg` `.gif` `.webp` `.svg` |
| text | logs, CSV, JSON | `.txt` `.log` `.csv` `.json` |

Use `--kind` only to override the extension.

## Workflow

**Write a spec; HTML only for mockups.** Set the page shape in the top-level `shape` field (the older `kind` still works: report, dashboard, comparison, diagram).

1. Write `/tmp/<slug>/spec.json` from the block reference below, or copy an example (`${CLAUDE_PLUGIN_ROOT}/skills/artifacts/kit/examples/<name>.json` (report, story, scorecard, comparison, dashboard, timeline, diagram, gallery)) and edit it. Read plugin files with the Read tool, never `cd`/`cat`/`grep` chains. `${CLAUDE_PLUGIN_ROOT}/skills/artifacts/kit/SPEC.md` is only for edge cases (formatting rules, per-block behavior); `agentctl artifact blocks <type>` lists one block's fields with types.
2. `agentctl artifact render /tmp/<slug>/spec.json` validates it, builds the page and publishes it. Every error names its JSON path (`blocks[3].series[0].values`); fix them and rerun, nothing is published until the spec is valid. It takes `--title`, `--description`, `--pin`, `--no-notify`, `--json`, and `--out page.html` (write the file only). For a recurring page (a daily status), use `--key <key>` instead of tracking an id: the first run publishes, every later run with the same key adds a revision and prints its URL (`--pin`, `--no-notify` and `--description` only apply on the first run; `--note` labels a revision).
3. Send the human the direct link (and the one-line conclusion). Keep the id. Treat the link like a password: never post it in issues, PRs or commits. If serve is not running it says so; the URL is valid once it starts.
4. To change it, edit the spec and run `agentctl artifact render spec.json --update <id> --note "what changed"`. Never publish a second artifact for the same thing.

**Client-facing reports are branded.** When a report is for a client or names one, set top-level `"brand"` (a profile from `agentctl artifact brand list`) and `"client"` (shown as "Prepared for <client>") in the spec, and set `author` to a person. Branded pages show the firm's logo, colours, font and footer, and never name agentctl, so keep tool names and internal jargon out of the content too. Hand it over as a PDF: `agentctl artifact pdf <id> --out /tmp/<slug>/<slug>.pdf`, and check the pages before sending. Never create or edit brand files; if the brand is missing or `agentctl artifact brand check <name>` fails, say so.

**mockups, markdown, images, anything else:** write the file yourself.

- `${CLAUDE_PLUGIN_ROOT}/skills/artifacts/templates/mockup.html`: clickable multi-screen UI (hash routing, `sendChoice`), kit tokens. `report.md`: markdown report (fenced `mermaid` allowed).
- `agentctl artifact add <file> --title "Short title"`, then `agentctl artifact update <id> <file> --note "what changed"`. `add` takes `--pin`, `--no-notify`, `--json`; with stdin (`-`) pass `--entry report.html`.

Other commands: `artifact list`, `show <id>`, `url <id>`, `open <id>`, `pin <id>` (exempt from the 30-day cleanup), `rm <id>`. Limits: 25 MB and 500 files per revision, 20 revisions per artifact.

## Block reference

Generated from the schema (`agentctl artifact blocks` prints the same text); every block is `{"type": "<name>", ...fields}`.

<!-- blocks:begin -->
```text
Spec = JSON object. Closed: unknown fields and block types are errors. `*` required, `a|b` enum, `[...]` array of objects, `T[]` array of T, `~` supports **bold** `code` [label](url).
Types: str (default), num, bool, sn = str or number, cur = ISO code (USD), date = YYYY-MM-DD or RFC 3339 datetime, url = http(s), img = local path/https/data URI, nums = numbers or null, rows = objects of scalar cells keyed by column key. `?` after a type: null = unknown allowed.
top: shape*:briefing|story|scorecard|comparison|board|timeline|gallery, title*, blocks*[], kind:report|dashboard|comparison|diagram (old name of shape), summary, date:date, author, scope, brand, client, label:str<=40, status{text*:str<=40, tone:good|warn|bad|info|neutral}, stale_after:36h|7d, compare:previous, toc:auto|on|off, theme{style:quiet|editorial|technical|poster|memo, accent:blue|teal|violet|orange|pink|slate, density:comfortable|compact, width:prose|standard|wide}
every block: type* (one of the names below), span:full|half, collapsed:bool, tab (not decisions)
summary: items*[text*:~, tone:info|good|warn|bad, title], title, break_before:bool, count:bool
decisions: items*[text*:~, detail:~, owner, due:date, options:str[], recommended, status:open|decided, answer], title, break_before:bool
list: items*[text*:~, note:~, tone:info|good|warn|bad, group], title, limit:int, empty, break_before:bool, count:bool
kpis: items*[label*, value*:sn?, url:url, format:number|percent|currency|duration|text, currency:cur, delta:sn, trend:good|bad|neutral, better:lower|higher, tone:info|good|warn|bad, note, spark:nums, breakdown[label*, value*:sn?]], title, break_before:bool
before_after: items*[label*, before*:sn?, after*:sn?, format:number|percent|currency|duration|text, currency:cur, better:lower|higher, note], title, before_label, after_label, break_before:bool
progress: items*[label*, value*:num, max:num, format:number|currency|duration, currency:cur, tone:info|good|warn|bad, note], title, break_before:bool
chart: chart*:line|area|bar|stacked_bar|doughnut|scatter|bars, series*[name*, values*:nums, x:nums], title, labels:str[], unit, x_label, y_label, note, excluded:str[], horizontal:bool, x_axis:date, values:bool, format:number|currency|percent|duration, currency:cur, break_before:bool
table: columns*[key*, label*, type:number|percent|currency|duration|date|datetime|text|status|boolean|badges|tags|link, currency:cur, hidden:bool, relative:bool, empty, tone_after:num, primary:bool], rows*:rows, title, layout:auto|table|cards, totals:str[], totals_label, sortable:bool, sort_by, sort_dir:asc|desc, note, filters:str[], search:bool, toggles[label*, column*, default:bool, mode:only|include], row_tone, row_key, break_before:bool, count:bool
text: text*:~, title, break_before:bool
note: text*:~, title, tone:info|good|warn|bad, break_before:bool
mermaid: source*, title, caption, break_before:bool
comparison: options*[name*, description, pros:str[], cons:str[], effort, recommended:bool], title, recommendation:~, break_before:bool
timeline: items*[date*, title*, text:~, tone:info|good|warn|bad], title, break_before:bool
image: title, src:img, alt(req with src), images[src*:img, alt*, caption], caption, width:full|wide|narrow, break_before:bool
code: code*, title, language, caption, line_numbers:bool, break_before:bool
steps: items*[title*, text:~, code, language], title, break_before:bool
checklist: items*[text*:~, status:done|todo|blocked|skipped|decided, owner, due:date], title, break_before:bool, count:bool
findings: items*[title*, severity*:critical|high|medium|low|info, detail:~, fix:~, ref:~, status], title, limit:int, break_before:bool, count:bool
risks: items*[risk*, likelihood*:low|medium|high, impact*:low|medium|high, owner, mitigation, status], title, sort:severity|none, break_before:bool
facts: items*[label*, value*:sn?], title, break_before:bool
quote: text*, title, attribution, break_before:bool
html: html*, title, break_before:bool
section: title*, text:~, numbered:bool, break_before:bool
sources: items*[label*, url:url, note], title, break_before:bool
```
<!-- blocks:end -->

## Dashboards

A dashboard is a `"shape": "board"` spec built from the usual blocks: `kpis` with `tone`, `table` (filters, search, toggles, badges, link and relative-date columns), `list` for "needs you" and "what changed", `count: true` for panel counts, `tab` for tabs. The shape only adds a denser card style. Start from `${CLAUDE_PLUGIN_ROOT}/skills/artifacts/kit/examples/dashboard.json` and have a script generate the spec from your data. Refresh daily with `agentctl artifact render spec.json --key <key> --pin --no-notify`. Your producer script computes "Changed since last snapshot" (today's data against the last snapshot it saved) and writes it into a `list`. For the rest, set top-level `compare: "previous"` and a `row_key` (the identifier column) on each table: render fills KPI `delta`s and `spark`s and marks new or changed rows. The top-level `date` keeps relative columns ("3 days") the same in every revision.

## Write for the reader

Goals, in order:

1. The first phone screen says the point: a verdict, a number or a question. Summary: one sentence, 30 words at most, with the number or verdict. Scope: 12 words at most.
2. If the reader must decide, they can answer from the phone and the ask is on the first screen: a `decisions` block, one item per decision, `recommended` set, `options` for a choice. Other asks go in a `list` titled "Needs you", `tone: warn`. If nothing is needed, the summary says "No action needed".
3. One thing leads. Decide what the biggest thing on the page is before you write blocks.
4. Every number can be traced: a page with numbers has `sources`.
5. It works at 390 px and as a PDF. Look before you send.

### Choose a shape

What will the reader do with it? Decide: Briefing (Comparison when the decision is between options). Check again tomorrow: Board. Understand: Story (Timeline when order in time is the point). Glance: Scorecard. Judge by eye: Gallery.

What is your strongest single thing? A number or sentence: lead with it. A contrast: put the sides next to each other. A sequence: `timeline`. A picture: show it first. Nothing stands out: Briefing.

| Shape | Block order | Leaves out |
|---|---|---|
| Briefing | verdict title, `decisions`, the evidence that matters most, `section`s, `sources` | background; collapse it |
| Story | title, opening `text`, 3 to 5 `section`s each with one `image`, `mermaid` or `quote`, `decisions`, detail `collapsed`, `sources` | KPI strips, lists standing in for reasoning |
| Scorecard | `kpis` with 1 to 3 items, `decisions`, at most 3 supporting blocks, `sources` | sections, tables, method; 8 blocks at most |
| Comparison | the question as title, `comparison`, `decisions`, a 3-item `list` of why, `sources` | history, anything equal across options |
| Board | `shape: board`: `kpis` worst first with `delta`, "Needs you", "Changed since", `span: half` pairs, tables | prose, sections |
| Timeline | title, `timeline`, `decisions`, `sources` | a separate checklist of what is left |
| Gallery | the question, `image` blocks with captions, `decisions` with one option per image | tables, KPIs |

Board: show failing and stale rows and hide passing ones behind a toggle; `empty: ""` on mostly-unknown columns; `date` is a full datetime. Header: `status` (`text` plus `tone`) is the one-glance verdict, `label` a short tag such as the project, `stale_after` (`36h`, `7d`) flags a recurring page that stopped refreshing.

Rules that stay:

- A table cell holds 12 words at most; longer content is `risks`, `list` or `steps`. Findings go in `findings`, not tables. Column 1 is the identifier, column 2 the number that matters (a phone shows those two). At most 5 visible columns; `layout: "cards"` and `primary: true` shape the phone cards.
- A `summary` block has 2 to 4 items of 25 words at most; the explanation goes in a `text` block.
- A chart needs 5 or more points or a trend; 2 to 4 numbers are `kpis` or a table column.
- Client-facing: `brand`, `client`, a person as `author`, no first person, a URL on every source the client can open.
- `--note` says what changed in the reader's words; when a revision changes the conclusion, change the summary.
- Budget: six phone screens (about 5,000 px at 390 wide). Method, samples and caveats go in a block titled "Method" with `collapsed: true`; link a second artifact for reference material.
- Group a long report with `section` blocks (the kit numbers them and builds contents; `toc: "on"|"off"` overrides). Never number titles by hand. Never `checklist` for decisions already made; use a `list` with `tone: good`.
- Before sending, look at the 390 px render: can you read the ask and every number without sideways scrolling?

## Style guide

- Colour only for meaning (good/warn/bad); never decorate.
- Reports and dashboards need a `sources` entry for every number; the page warns if it is missing.
- Unknown values are `null` (shown as "unknown"), never 0 or a guess.
- Raw numbers plus `unit`/`format`, so units and formatting stay consistent; the kit formats them.
- Code, logs and diffs go in `code` (`language: "diff"` colours +/- lines), runbooks in `steps`, action items in `checklist`, config details in `facts`, quotes in `quote`, targets in `progress`, a risk register in `risks`, a KPI trend in `spark`, totals in a table's `totals`, screenshots in `image` (local file, inlined by `render`). Not an `html` block for these.
- Long optional detail: `collapsed: true` (needs a `title`); two small related blocks side by side: `span: "half"` on both. Scatter/area series take an `x` array and no `labels`.
- Kit first. An `html` block is fine for one visual the kit cannot draw: use kit tokens, check it at 390 px and in print, and name it in your report so the kit can grow.
- `list`: `limit` shows the first N with a "Show more" button; item `group` puts consecutive items under a sub-heading. `note` is one quiet line with a tone: use it for a caveat, not a `summary` callout.
- `text`: lines starting `1. ` form a numbered list; a line starting `### ` is a sub-heading.
- `risks` sort by severity; `sort: "none"` keeps your order. `checklist` status `decided` marks a choice already made inside a to-do list.
- `chart: "bars"` for a ranked comparison of one series (no canvas, every label readable on a phone); `values: true` prints numbers on bars; `format` works on it. `before_after` for baseline against result; set `better`.
- `theme` (`accent`, `density`, `width`); `break_before` starts a block on a new PDF page.
- `format: "percent"` takes the number as written: `0.9` shows 0.9%, not 90%.
- Before the first `--key` render, run `render --out /tmp/<slug>/page.html` and look at it. A bad revision cannot be removed and stays in every KPI spark and delta after it.

## Hard rules

- Prefer one self-contained file: inline CSS and JS. For several files, use a directory with `index.html` and **relative paths only** (`./app.js`, never `/app.js`).
- **No secrets**: no tokens, keys, env values, credentials, private URLs or personal data in content, data or comments. Anyone with the link can read it.
- **Mobile first**: design for 390 px, include `<meta name="viewport" content="width=device-width, initial-scale=1">`, cap content width on desktop. Wide tables scroll inside their own container; nothing scrolls the page sideways. Tap targets at least 40 px.
- Respect `prefers-color-scheme`; use the kit's CSS variables, not hard-coded colours.
- No external fonts. Use the system font stack.
- Keep it small, a few MB at most: downscale images, summarise big datasets.
- No `localStorage`, cookies or `fetch` to agentctl (no origin in the sandbox); keep state in the URL hash or memory.
- Links to other sites need `target="_blank" rel="noopener"`.
- Pin CDN libraries to an exact version (with SRI) and show a fallback when the CDN is unreachable.
- Plain facts, labelled assumptions. A chart needs a title and axis labels or units.

## Feedback from the human

The viewer has a comment button. What Brendan writes there arrives in your session as a message: `Feedback on artifact "<title>" (<id>, rev N) from Brendan: <text>`, followed by `Update it with: agentctl artifact update <id> <file>`. Treat it as his instruction: change the artifact and update it (`render --update <id>` for a spec, `update` for a file; do not publish a new one). If your window was busy the message is queued; if it was closed, the comment is only stored and `agentctl artifact comments <id>` lists it (`artifact show <id>` lists them too).

An interactive mockup can offer "send my choice" buttons. Call `parent.postMessage({type: "agentctl:feedback", text: "Option B, blue header"}, "*")` from the page's script (the `mockup.html` template has a `sendChoice(text)` helper). The viewer does not send it: it opens the feedback sheet prefilled with that text and Brendan taps Send. Only `type` and a plain-text `text` (up to 4000 characters) are read; put the whole choice in the text, in words you can act on. Outside the viewer the page shows the text to copy and a link to open it in the app.

## Check that it renders

If the `playwright-cli` skill is available, look at the page at 390x844 and 1280x800, light and dark (`--color-scheme`): sideways page scroll, clipped text, unreadable contrast, console errors. If it is not available, skip this; install nothing.

## Example

```bash
mkdir -p /tmp/db-options && cp "${CLAUDE_PLUGIN_ROOT}/skills/artifacts/kit/examples/comparison.json" /tmp/db-options/spec.json
agentctl artifact render /tmp/db-options/spec.json
# after feedback:
agentctl artifact render /tmp/db-options/spec.json --update <id> --note "added cost column"
```
