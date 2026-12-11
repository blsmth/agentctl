---
name: artifacts
description: Publish a report, summary, table, chart, dashboard, comparison, mock website or UI, diagram, or any other visual feedback as an agentctl artifact and send the human a URL they can open on their phone or laptop. Use whenever you want to show the human something that is clearer rendered than described in chat.
---

# Artifacts

`agentctl artifact add` publishes a file and prints a direct link (`https://<host>:<port>/a/<id>/latest/`) plus the phone app link. The direct link opens in any browser on the LAN or VPN with no pairing: the id is the credential, so anyone with the link can view it. It is served by `agentctl serve` at `/a/<id>/<rev>/` inside a sandbox: scripts run, but there are no cookies and no access to any API. `https:` CDNs work (Chart.js, Mermaid, Tailwind CDN); the phone then needs internet.

## Artifact or text?

Publish when the output is:
- a table with more than ~5 rows or 3 columns, a comparison, a chart or a dashboard
- a report or summary longer than ~30 lines, or one the human will want to scroll, sort or revisit
- a diagram, a mock website or UI, a layout or design option
- anything the human is asked to judge visually

Answer in text when it is a short answer, a yes/no, a status line, a code snippet or a diff. Never publish just to look thorough, and still say the one-line conclusion in chat.

## Pick the kind

| Kind | Use for | Input |
|---|---|---|
| html | charts, dashboards, mockups, diagrams, comparisons, anything interactive | one `.html` file (preferred) or a directory with `index.html` |
| markdown | prose reports, notes, tables (rendered server-side, light/dark) | `.md` |
| image | screenshots, SVG graphics | `.png` `.jpg` `.gif` `.webp` `.svg` |
| text | logs, CSV, JSON | `.txt` `.log` `.csv` `.json` |

Use `--kind` only to override the extension.

## Workflow

**report, dashboard, comparison, diagram: write a spec, never HTML.**

1. Write `/tmp/<slug>/spec.json` from the block reference below, or copy an example (`${CLAUDE_PLUGIN_ROOT}/skills/artifacts/kit/examples/<kind>.json`) and edit it. Read plugin files with the Read tool on the `${CLAUDE_PLUGIN_ROOT}/...` path, never with `cd`/`cat`/`head`/`grep` chains. `${CLAUDE_PLUGIN_ROOT}/skills/artifacts/kit/SPEC.md` is only for edge cases (formatting rules, per-block behavior); `agentctl artifact blocks <type>` lists one block's fields with types.
2. `agentctl artifact render /tmp/<slug>/spec.json` validates it, builds the page and publishes it. Every error names its JSON path (`blocks[3].series[0].values`); fix them and rerun, nothing is published until the spec is valid. It takes `--title`, `--description`, `--pin`, `--no-notify`, `--json`, and `--out page.html` to only write the file. For a recurring page (a daily status), use `--key <key>` instead of tracking an id: the first run publishes, every later run with the same key adds a revision and prints its URL (`--pin`, `--no-notify` and `--description` only apply on the first run; `--note` labels a revision).
3. Send the human the direct link (and the one-line conclusion). Keep the id. Treat the link like a password: do not post it anywhere public (issues, PRs, commits). If serve is not running it says so; the URL is still valid once it starts.
4. To change it, edit the spec and run `agentctl artifact render spec.json --update <id> --note "what changed"`. Never publish a second artifact for the same thing.

**Client-facing reports are branded.** When a report is for a client or names one, set top-level `"brand"` (a profile from `agentctl artifact brand list`) and `"client"` (shown as "Prepared for <client>") in the spec, and set `author` to a person. Branded pages show the firm's logo, colours, font and footer, use the brand's palette (light, or dark when the brand says so), and never name agentctl, so keep tool names and internal jargon out of the content too. Hand it over as a PDF: `agentctl artifact pdf <id> --out /tmp/<slug>/<slug>.pdf` (cover page, footer with page numbers), and check the pages before sending. Never create or edit brand files; if the brand is missing or `agentctl artifact brand check <name>` fails, say so.

**mockups, markdown, images, anything else:** write the file yourself.

- `${CLAUDE_PLUGIN_ROOT}/skills/artifacts/templates/mockup.html`: free-form clickable multi-screen UI (hash routing, `sendChoice`); shares the kit tokens. `report.md`: markdown report (fenced `mermaid` blocks allowed).
- `agentctl artifact add <file> --title "Short title"`, then `agentctl artifact update <id> <file> --note "what changed"`. `add` takes `--pin`, `--no-notify`, `--json`; with stdin (`-`) pass `--entry report.html`.

Other commands: `artifact list`, `show <id>`, `url <id>`, `open <id>` (laptop browser), `pin <id>` (exempt from the 30-day cleanup), `rm <id>`.

Limits: 25 MB and 500 files per revision, 20 revisions per artifact.

## Block reference

Generated from the schema (`agentctl artifact blocks` prints the same text); every block is `{"type": "<name>", ...fields}`.

<!-- blocks:begin -->
```text
Spec = JSON object. Closed: unknown fields and block types are errors. `*` required, `a|b` enum, `[...]` array of objects, `T[]` array of T, `~` supports **bold** `code` [label](url).
Types: str (default), num, bool, sn = str or number, cur = ISO code (USD), date = YYYY-MM-DD or RFC 3339 datetime, url = http(s), img = local path/https/data URI, nums = numbers or null, rows = objects of scalar cells keyed by column key. `?` after a type: null = unknown allowed.
top: kind*:report|dashboard|comparison|diagram, title*, blocks*[], summary, date:date, author, scope, brand, client, label:str<=40, status{text*:str<=40, tone:good|warn|bad|info|neutral}, stale_after:36h|7d, compare:previous, toc:auto|on|off, theme{accent:blue|teal|violet|orange|pink|slate, density:comfortable|compact, width:prose|standard|wide}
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

A dashboard is a spec with `"kind": "dashboard"` built from the same blocks as any report: `kpis` with `tone`, `table` (filters, search, toggles, badges, link and relative-date columns), `list` for "needs you" and "what changed", `count: true` for panel counts, and `tab` to put consecutive blocks under tabs. The kind only adds a denser card style; no block needs it. Start from `${CLAUDE_PLUGIN_ROOT}/skills/artifacts/kit/examples/dashboard.json` and have a script generate the spec from your data. Refresh it daily with `agentctl artifact render spec.json --key <key> --pin --no-notify` (first run publishes, later runs add a revision). "Changed since last snapshot" is computed by your producer script (compare today's data with the last snapshot it saved) and written into a `list` block. For the rest, set top-level `compare: "previous"` and a `row_key` (the identifier column) on each table: render fills KPI `delta`s and `spark`s and marks new or changed rows from the last revision. The top-level `date` keeps relative columns ("3 days") the same in every revision.

## Write for the reader

1. Summary: one sentence, 30 words at most, containing the number or the verdict. Scope: 12 words at most. Method, samples and caveats go in a block titled "Method" with `collapsed: true`.
2. If the reader must decide or do something, use a `decisions` block, one item per decision with `recommended` set (and `options` when the answer is a choice). It renders first on the page and the reader can answer from the phone. Other asks go in a `list` titled "Needs you", `tone: warn`. If nothing is needed, the summary says "No action needed".
3. A table cell holds 12 words at most; longer content is `risks`, `list` or `steps`. Findings go in `findings` (`severity`, `fix`, `status`), not tables or severity-named lists. Column 1 is the identifier, column 2 the number that matters (a phone shows those two). At most 5 visible columns in a report.
4. A `summary` block has 2 to 4 items of 25 words at most; the explanation goes in a `text` block.
5. Budget: six phone screens (about 5,000 px at 390 wide). Collapse reference material or publish it as a second artifact and link it.
6. Dashboards, in this order: `kpis` with `delta` against the last snapshot, "Needs you", "Changed since", then the rest. Show failing and stale rows; hide passing rows behind a toggle. `empty: ""` on mostly-unknown columns. `date` is a full datetime.
7. Group a long report with `section` blocks (the kit numbers them and builds a contents list; `toc: "on"|"off"` overrides). Never number titles by hand. Never use `checklist` for decisions already made; use a `list` with `tone: good`.
8. A chart needs 5 or more points or a trend; 2 to 4 numbers are `kpis` or a table column.
9. Client-facing: `brand`, `client`, a person as `author`, no first person, a URL on every source the client can open.
10. `--note` says what changed in the reader's words; when a revision changes the conclusion, change the summary.
11. Header: `status` (`text` plus `tone`) is the one-glance verdict, `label` a short tag such as the project, `stale_after` (`36h`, `7d`) flags a recurring page that stopped refreshing. On a table, `layout: "cards"` and `primary: true` on a column shape the phone cards.
12. Before sending, look at the 390 px render: can you read the ask and every number without sideways scrolling?

## Style guide

- Colour only for meaning (good/warn/bad); never decorate.
- Every number traces to a `sources` entry. Reports and dashboards need one; the page warns if it is missing.
- Unknown values are `null` (shown as "unknown"), never 0 or a guess.
- Raw numbers plus `unit`/`format`, so units and formatting stay consistent; the kit formats them.
- Code, logs and diffs go in `code` (`language: "diff"` colours +/- lines), runbooks in `steps`, action items in `checklist`, config details in `facts`, quotes in `quote`, targets in `progress`, a risk register in `risks`, a KPI trend in `spark`, totals in a table's `totals`, screenshots in `image` (local file, inlined by `render`). Never an `html` block for these.
- Long optional detail goes in a block with `collapsed: true` (needs a `title`); two small related blocks sit side by side with `span: "half"` on both. Scatter/area charts give each series an `x` array and no `labels`.
- No new CSS or `html` blocks unless the kit lacks what you need; if so, say so in your report so the kit can grow.

## Hard rules

- Prefer one self-contained file: inline CSS and JS, no build step. If you need several files, use a directory with `index.html` and **relative paths only** (`./app.js`, never `/app.js`; the page lives under `/a/<id>/<rev>/`).
- **No secrets**: no tokens, API keys, env values, credentials, private URLs or personal data in the content, the data, or comments. Check before publishing; anyone with the link, and every paired device, can read it.
- **Mobile first**: design for 390 px wide, include `<meta name="viewport" content="width=device-width, initial-scale=1">`, and make it work at desktop widths too (cap content width, wrap grids). Wide tables scroll inside their own container; nothing may scroll the whole page sideways. Tap targets at least 40 px.
- Respect `prefers-color-scheme` (light and dark). Use the kit's CSS variables, not hard-coded colours (the kit already does).
- No external fonts. Use the system font stack.
- Keep it small, a few MB at most. Downscale images or inline small ones as data URIs; never embed big datasets, summarise them.
- Do not rely on `localStorage`, cookies or `fetch` to agentctl; the sandbox has no origin. Keep state in the URL hash or in memory.
- Links to other sites need `target="_blank" rel="noopener"`.
- Pin CDN libraries to an exact version (the templates do, with SRI). Show a sensible fallback when the CDN is unreachable.
- Write plain facts and label assumptions. A chart needs a title, axis labels or units.

## Feedback from the human

The viewer has a comment button. What Brendan writes there arrives in your session as a message: `Feedback on artifact "<title>" (<id>, rev N) from Brendan: <text>`, followed by `Update it with: agentctl artifact update <id> <file>`. Treat it as his instruction: change the artifact and update it (`render --update <id>` for a spec, `update` for a file; do not publish a new one). If your window was busy the message is queued; if it was closed, the comment is only stored and `agentctl artifact comments <id>` lists it (`artifact show <id>` lists them too).

An interactive mockup can offer "send my choice" buttons. Call `parent.postMessage({type: "agentctl:feedback", text: "Option B, blue header"}, "*")` from the page's script (the `mockup.html` template has a `sendChoice(text)` helper). The viewer does not send it: it opens the feedback sheet prefilled with that text and Brendan taps Send. Only `type` and a plain-text `text` (up to 4000 characters) are read; put the whole choice in the text, in words you can act on. Nothing happens when the page is opened outside the viewer.

## Check that it renders

If the `playwright-cli` skill is available, open the file with it and look at it at 390x844 and 1280x800, in light and dark (`--color-scheme` emulation). Look for sideways page scroll, clipped text, unreadable contrast and console errors. If playwright is not available, skip this step; do not install anything for it.

## Example

```bash
mkdir -p /tmp/db-options && cp "${CLAUDE_PLUGIN_ROOT}/skills/artifacts/kit/examples/comparison.json" /tmp/db-options/spec.json
# edit spec.json, then:
agentctl artifact render /tmp/db-options/spec.json
# later, after feedback:
agentctl artifact render /tmp/db-options/spec.json --update <id> --note "added cost column"
```
