# Artifact kit: block spec

A kit page is one HTML file with `kit.css` and `kit.js` inlined and a JSON spec in `<script type="application/json" id="spec">`. `kit.js` validates the spec and renders it into `<main>`. This document is the contract; `kit.js` (`SCHEMA`) and the Go validator behind `agentctl artifact render` (`internal/artifactkit`) implement exactly this. Agents do not write the HTML: they write the spec as a `.json` file and run `agentctl artifact render spec.json`, which validates it (every error with its JSON path, such as `blocks[3].series[0].values`), builds the page and publishes it. Both validators are tested against the shared fixtures in `kit/testdata/` (`valid/` must pass, `invalid/` must fail); starting points are in `kit/examples/<name>.json`.

Rules for the whole spec:

- The spec is closed: an unknown field or block type is an error, not ignored.
- Fields are flat scalars, arrays of strings/numbers, or arrays of flat objects. `null` is never allowed except where stated (`kpis` value, chart/doughnut values, table cells), meaning "unknown". Omit optional fields instead of setting them to `null`.
- All text is escaped. The only place raw HTML is allowed is an `html` block. Text fields marked "inline" below also understand `**bold**`, `` `code` `` and `[label](url)`, and nothing else (see Inline formatting).
- A bad block renders as a red error card naming `blocks[i].field` and the problem; the other blocks still render.
- Numbers shown to the reader go through shared formatters (below), so write raw numbers, not pre-formatted strings, wherever a field accepts a number.

## Top level

| Field | Type | Required | Notes |
|---|---|---|---|
| `shape` | `briefing` \| `story` \| `scorecard` \| `comparison` \| `board` \| `timeline` \| `gallery` | yes, unless `kind` is given | The page shape; see Shapes below. A `briefing` and a `board` must contain a `sources` block (`artifact render` refuses a spec without one) |
| `kind` | `report` \| `dashboard` \| `comparison` \| `diagram` | no | The older name for `shape`. One of `shape` or `kind` must be present, else an error at `shape`: `shape is required (or the older kind)`. Alone it means `report` = `briefing`, `dashboard` = `board`, `comparison` = `comparison`, `diagram` = `gallery`. With both, `shape` must be the alias of `kind`, else an error at `shape`: `shape "story" does not match kind "dashboard"; remove kind` |
| `title` | string | yes | Page `<h1>` and document title |
| `summary` | string | no | One sentence that gives the answer |
| `date` | string | no | ISO `YYYY-MM-DD` or an RFC 3339 datetime (`2026-11-24T09:30:00Z`); anything else is an error. Shown as "Nov 24, 2026" |
| `author` | string | no | |
| `scope` | string | no | Meta line is `date · author · for <to> · scope`, empty parts skipped |
| `to` | string, at most 80 characters | no | Who the page is for: the memo header's To row, and `for <to>` in the meta line of the other headers (after the author). An error at `to` when longer |
| `brand` | string | no | Name of a brand profile (`<config dir>/brands/<name>/`): `artifact render` builds a branded page for it (logo and firm name header, brand colours and font, footer, the brand's light or dark palette; in a PDF also a cover page and a running footer with page numbers). An unknown brand is an error. `artifact render --brand` overrides it. See `docs/design/artifacts.md` (Branding) |
| `client` | string | no | Shown as "Prepared for <client>" in the page header (and on the PDF cover of a branded page). Works with or without a brand |
| `label` | string | no | Small line above the title naming the kind of page ("Security review"); 40 characters at most |
| `status` | `{text, tone?}` | no | A chip beside the label: `text` required, non-empty, 40 characters at most; `tone` is `info` \| `good` \| `warn` \| `bad` \| `neutral` (default). The tone is also in the words, so write the state ("Needs your decision"), not a colour |
| `stale_after` | string | no | How often a fresh snapshot is expected: a whole number and `h` or `d` (`36h`, `7d`). When the viewer's clock says the page is older, a warning banner reads "This snapshot is 2 days old. It is expected every 36h." Needs a `date` that is a datetime (error at `stale_after` otherwise). Screen only: print and branded pages never show it |
| `compare` | `previous` | no | Asks `render` to compare this revision with the previous one of the same artifact (deltas, sparks, new rows). The kit only accepts it; `render` acts on it |
| `toc` | `auto` (default) \| `on` \| `off` | no | The contents list for `section` blocks. `auto` shows it with 4 or more sections on a page that is not a dashboard; `on` with any section; `off` never. With no section there is no contents list whatever `toc` says |
| `theme` | `{style?, accent?, density?, width?, header?}` | no | Small look changes, nothing else (an unknown subfield or value is an error). `style`: `quiet` (default, the kit as it is) \| `editorial` (serif, warm paper, 720px column, large title) \| `technical` (mono labels and numbers, tight and compact, hairlines) \| `poster` (very large heavy titles, thick rules, 1040px) \| `memo` (plain typed note, no accent colour, 680px). A style is a set of defaults: `accent`, `density` and `width` still override it (memo has no accent, so `accent` has no effect there). A branded page keeps the brand's palette, accent and font and takes only the style's sizes, spacing and shapes. In print and PDF every style is on white paper with dark ink; fonts, weights and rules stay. `accent`: `blue` \| `teal` \| `violet` \| `orange` \| `pink` \| `slate`, the active scheme's chart colour 1 to 6, used as the accent (links, active tab, focus, `info` tone) in light and dark; every one has at least 4.5:1 on the page and card colours (light slate uses `#5b6b82`; the chart colour itself is unchanged). Ignored on a branded page: the brand's accent wins, no error. `density`: `comfortable` (default) \| `compact`, which gives a report the dashboard's tighter spacing and table cells without the panel boxes (screen only). `width`: `prose` (760px) \| `standard` (960px, default) \| `wide` (1160px); ignored on a dashboard, and in print the page always fills the sheet. `header`: `standard` \| `compact` \| `masthead` \| `band` \| `memo`, see Page header; the default follows the style (quiet `standard`, technical `compact`, editorial `masthead`, poster `band`, memo `memo`) and any header goes with any style |
| `_meta` | object | no | Reserved: only `agentctl artifact render` writes it, never author it. Known keys: `rev` (positive integer), `note` (string), `published` (datetime), `compare` (`{rev, date}`, date a date or datetime), `sparks` (array of string), `tables` (object of `{new: string[], changed: string[], gone: number}`). An unknown key is an error |
| `blocks` | array of block | yes | Rendered in order |

Page header, top to bottom, each part skipped when empty: the stale banner (`role="status"`), the label and status chip, `<h1>`, `summary`, "Prepared for", the meta line, the revision line. The meta line is `date · author · scope`; a datetime `date` shows date and time in the viewer's zone (`Dec 9, 2026, 07:33`) and a date-only one the date alone. After it, on screen only, comes the age from the viewer's clock (" · 9 h ago", the one place the viewer's clock is used), then " · compared with Dec 8, 07:33" when `_meta.compare` exists. The revision line `Rev 5 · Dec 9, 14:07 · "note"` comes from `_meta` and shows only when `_meta.rev` is 2 or more or there is a note. A branded page hides the revision line, age and banner (the page is client-facing).

`theme.header` picks one of five layouts of the same parts, from the same fields; every variant keeps the rules above (stale banner on top, age, revision line, UTC times in print, what a branded page hides). **standard**: the header above. **compact**: one tight row, `<h1>` (the `label` is put before it as `label: title` unless the title already contains it), the status chip, the meta line pushed right, then the summary on its own row, the ask chip, the revision line; a rule under it; on a phone the meta line takes its own row. **masthead**: centred, the `label` as a small uppercase kicker, `<h1>`, the summary in italics, a byline (status chip, date, author, `for <to>`), a second byline with the scope and the comparison, the revision line, the ask chip; a double rule under it. **band**: a full-width block in the accent colour before the page column, holding the label, status chip and ask chip as an eyebrow, `<h1>`, the summary and the meta line in `--on-accent` (white or near-black, whichever reads better on the accent; on a branded page the fill is the brand accent); chips in it are outlined, their tone is in their words. **memo**: the word `Memo` (or the `label`), then rows `To` (`to`), `From` (`author`), `Date`, `Scope` and `Re` (the title, which is the page's `<h1>`) between rules, a row with no value omitted, then the status and ask chips and the summary. In print the band has no fill (a 6pt accent rule above, ink text) and the ask chip is hidden; a branded page drops the title and summary from every variant, as above. The stale banner stays inside the page column, above every variant, a band included. Print and `?print=1` hide the age and banner and show times in UTC (`Dec 9, 2026, 07:33 UTC`) so a PDF is the same everywhere; the revision line stays on an unbranded page.

Every block has `type` (required) and `title` (optional string, shown as the section heading; `sources` defaults to "Sources"), plus optional layout fields (a `section` takes only `break_before`):

| Field | Type | Notes |
|---|---|---|
| `span` | `full` (default) \| `half` \| `third` \| `two_thirds` | A row is a run of consecutive blocks whose spans are exactly `half half`, `third third third`, `two_thirds third` or `third two_thirds` (the main column and a side column; the side one is on the left for `third two_thirds`). Rows sit side by side from 900px wide (columns 28px apart, 40px for main and side, 14px inside `main.dashboard`) and stack in source order below that and in print. Blocks are grouped greedily from the first non-full block. A lone `half` block (the neighbour is a `full` block, an error card, or the end of the page) takes the full width; a run of `third`/`two_thirds` that does not fill a row (a lone `third`, two `third`s, a lone `two_thirds`) is valid and keeps its grid with the remaining column empty (the lint hint `span-incomplete`). Give blocks in one row a title or none. Charts inside a row resize with it |
| `emphasis` | `strong` \| `quiet` | Absent is normal weight. `strong` is the one block that must not be missed: a 3px top rule in the ink colour and a section-sized title, with no fill (the decisions box stays the only tinted box); it needs a `title` (an error at `emphasis`: `emphasis: strong needs a title`). `quiet` is method and caveats: text, list items and notes in the muted ink at the small size, the title a small uppercase label (a title is optional); tone colours and numbers inside keep their colour. Not allowed on `decisions`, `section`, `hero` or `sources` (an error at `emphasis`). In a `main.dashboard` panel `strong` thickens the panel's own top border instead of adding a rule. Both keep their treatment in print |
| `collapsed` | boolean | Wraps the block in `<details>`: the `title` is the summary line and the block starts closed. Needs an explicit `title` (a `collapsed` block without one is an error, `sources` included). Always expanded in print and in a PDF |
| `break_before` | boolean | Starts a new page in print and in a PDF; no effect on screen. An error together with `tab` or a row `span` (`half`, `third`, `two_thirds`: a tab panel or a row is not a page). Dropped on the first thing after the header, so no blank first page; on a `section` it starts the section on a new page. Allowed on every block including `section` and `decisions` |
| `tab` | non-empty string | A run of consecutive blocks that carry `tab` forms one tab strip; the value is the tab label. Blocks with the same label within a run share one panel (in spec order). A run needs at least 2 distinct labels, else an error at the run's first block (`blocks[i].tab`). The first tab is active; tabs are buttons (arrow keys move between them). A block without `tab` ends the run, so two strips can follow each other with an untabbed block between. A tabbed block may not also be `collapsed` or a row `span` (`half`, `third`, `two_thirds`; an error at `tab`): the panel owns the width, and a title on the block is its heading inside the panel. In print and in a PDF the strip is hidden and every panel shows, each under its label as a heading. A block with an error card keeps its place in its panel |

`count: true` (allowed on `list`, `summary`, `checklist`, `findings` and `table` only) shows a muted "(N)" after the block title: the number of items, or for a table the visible rows, so it follows filters, search and toggles (in print every row). It needs a `title` (else an error at `count`), and a collapsed block keeps it on its summary line.

### Shapes

`resolveShape(spec)` in `kit.js` and `ResolveShape` in `internal/artifactkit` give the page's shape: the declared `shape`, else the alias of `kind`. A shape picks defaults for the fields the author has not set; it never sets `theme.style`. Precedence, highest first: brand, an explicit `theme.width`/`toc`/`numbered`, a `theme.style` (for width), the shape default, the kit default.

| Shape | `theme.width` | Contents (`toc: auto`) | Sections numbered | Class on `main` | "No sources" notice |
|---|---|---|---|---|---|
| `briefing` | standard | with 4 or more sections | yes | | yes |
| `story` | prose | off | no | | only with a `kpis`, `chart`, `before_after` or `progress` block |
| `scorecard` | standard | off | no | | yes |
| `comparison` | wide | off | yes | | yes |
| `board` | 1160 px, `theme.width` ignored | off | yes | `dashboard` | yes |
| `timeline` | standard | off | no | | as `story` |
| `gallery` | wide | off | no | | no |

"Contents off" only changes `toc: auto`; `toc: on` still shows it. "Not numbered" means a `section` without an explicit `numbered` renders unnumbered; `numbered: true` numbers it.

A spec that declares only the older `kind` keeps exactly what that kind always rendered (it takes none of the defaults above except `board`'s and `briefing`'s, which are the old `dashboard` and `report`), so pages published before `shape` render the same. The `sources` rule is the one in validation: a `briefing` or `board`, or the `report` or `dashboard` kind, needs a `sources` block.

A `board` changes nothing in validation (beyond the `sources` rule every `briefing` has) and nothing in the DOM except one class, `dashboard`, on `<main>`: denser spacing, each block drawn as a card with a header bar, dense table cells, big KPI numbers. It uses the kit's tokens only, so dark mode and brands carry over. Swap the `shape` of `examples/dashboard.json` for `briefing` and it validates and renders the same blocks in the plain style. The dashboard is made of general pieces: `kpis` with `tone`, `list`, `count`, `tab` and the interactive `table`.

```json
{"type": "chart", "title": "Latency", "span": "half", "chart": "area", "labels": ["Mon", "Tue"], "series": [{"name": "p95", "values": [1, 2]}]}
```

### Inline formatting

These fields are "inline": `text` in a `text` block (per line, bullets, numbered items and sub-headings included, after the marker), a `note`, the `text` of `summary`, `decisions`, `findings` (`detail`, `fix`, `ref`), `steps`, `checklist` and `timeline` items (and a decision's `detail`), and a `comparison`'s `recommendation`. Exactly three constructs, scanned left to right one line at a time:

- `**bold**` (non-empty);
- `` `code` `` (non-empty, content literal);
- `[label](url)`: the label has no `[`, `]` or line break; the url runs to the first `)` and has no space. The url must start with lowercase `http://` or `https://` (`HTTPS://` is an error); anything else (`javascript:`, `data:`, `ftp:`, a relative path, an empty url) is a validation error at the field's JSON path in both validators.

Markers do not nest: inside `**...**` or a code span everything is literal text (so a link there is not a link and is not checked). An unclosed marker, or a `[label](url)` that does not match the shape above (for example `[x]( https://a )` with spaces), renders as the literal text. The page builds DOM nodes with `textContent`, never `innerHTML`. Links open in a new tab with `rel="noopener noreferrer"`; in print the url is shown after the label.

```json
{"type": "text", "text": "Run `make fix`, then **check** the [dashboard](https://example.com/d)."}
```

## Block types

### `hero`

One thing that leads the page: a big number, a big sentence or a big picture. Use one per page; a second `lg` hero is a lint hint. Fields: `variant` (required) `stat` \| `statement` \| `figure`, and the fields of that variant; a field of another variant is an error at that field. It takes `span` and `break_before`, and no `title`, `collapsed`, `tab`, `count` or `emphasis`; the optional block `label` is the small heading above it.

| Variant | Fields |
|---|---|
| `stat` | `items` (required, 1 to 3) of `{label, value, unit, format, currency, delta, trend, better, tone, spark}`; `label` (block heading); `note` (inline); `size` `lg` (default) \| `md` |
| `statement` | `text` (required, inline); `label` |
| `figure` | `src` (an `img`) and `alt` (both required); `caption` |

A stat item's `value`, `format`, `currency`, `delta`, `trend`, `better` and `tone` mean what they do on a `kpis` item, and use the same formatter, delta line (arrow, sign, good/bad colour, `no change` for 0), tone colours and whole-amount rule, so a hero and a tile always agree. `value` is required (a string, a number or `null`, which shows `unknown`). `unit` is up to 12 characters, drawn small after the value (`of 18`, `high`). `label` is required on each item when there is more than one; two or three stats sit in one row, and three one-word-unit stats fit a 390 px phone. `spark` (numbers or `null`) is allowed only with a single item: from 900 px wide the trend line sits to the right of the number, about 190 px tall with a 3.5 px stroke and the last point in the item's tone colour, with its first and last values as a caption; below 900 px it follows the note at full width. The value is `nowrap` and sized with `clamp()` so "$312,480" at `lg` never scrolls sideways. `compare: "previous"` treats a single-item stat as a KPI keyed by the block `label`; a hero of several stats is not compared.

```json
{"type": "hero", "variant": "stat", "label": "Checkout errors, last 24 hours", "items": [{"value": 0.9, "format": "percent", "delta": 0.5, "trend": "bad", "tone": "bad", "spark": [0.4, 0.4, 0.4, 0.9]}], "note": "Errors doubled four minutes after last night's release."}
{"type": "hero", "variant": "statement", "label": "Recommendation", "text": "Run it inside each client's own account."}
{"type": "hero", "variant": "figure", "src": "./map.png", "alt": "Sites by region", "caption": "Sites by region."}
```

Under a masthead header, a hero directly after the header is centred. Print and PDF: the value is capped at 54pt, the trend line goes under the note, the block never splits across pages, and a figure is capped to the page height.

### `summary`

Callouts: no fill and no left bar, each item has a small tone dot, a bold title and its text. Fields: `items` (required, non-empty array of `{tone?, title?, text}`; `text` is inline). `tone` is `info` (default) \| `good` \| `warn` \| `bad`; `text` required, `title` optional. A tone other than `info` is also announced to screen readers. Layout: *stacked* (one column at the prose measure, a rule between items) when any item has over 25 words, the viewport is 600 px or narrower, or in print; otherwise a *grid* of bordered cards, 2 columns for 2 or 4 items and 3 for 3, 5 or 6 (items keep their own height). The choice is re-evaluated on resize.

```json
{"type": "summary", "items": [{"tone": "bad", "title": "Regression", "text": "p95 is over the SLO."}]}
```

`text` supports inline links, so an item can point at a PR or dashboard: `{"tone": "warn", "text": "CI is red on [PR 42](https://github.com/org/repo/pull/42)."}`.

### `decisions`

The ask. `place` says where the box is drawn: `top` directly under the page header wherever it sits in `blocks` (the default for a briefing and a board, and for a spec that declares only the older `kind`), `inline` where it sits in `blocks` (default for a scorecard and a comparison), or `end` after the last content block and before `sources` (default for a story, a timeline and a gallery); an explicit `place` beats the shape's default. Print shows it where it is placed. The box always has `id="decisions"`, so a link or the contents list can reach it. At most one per spec (an error at the second block's `type`), and it takes no `span`, `collapsed` or `tab` (an error at that field). Fields: `title` (default "Decisions needed"), `place` (`top` \| `inline` \| `end`) and `items` (required, non-empty), each `{text, detail?, owner?, due?, options?, recommended?, status?, answer?}`:

- `text` required, inline; `detail` inline; `owner` string; `due` an ISO date or datetime.
- `options`: 2 to 4 unique non-empty strings of at most 24 characters. `recommended` must equal one of them (an error at `recommended`).
- `status` is `open` (default) or `decided`. `answer` is required when `decided` and an error when `open`.

The box has a warn tint and the heading `DECISIONS NEEDED · N` (N = open items). With no open item the heading is "Decisions" and there is no tint. Open items come first in spec order, numbered; decided items follow with a check and their answer. A line joins `detail`, `Owner: <owner>` and `by <due>`; a `due` before the spec `date` is warn and says "(overdue)". It is the only tinted box on a page.

Each option is a button (40 px, 44 px at 600 px and narrower; the recommended one is filled and announced "(recommended)"). Tapping one posts the viewer a feedback message, which opens its feedback sheet prefilled; the person reviews it and taps Send, and it reaches the publishing agent as a comment. The text is `Decision <n> "<item text>": <option>`, `n` the item's number among the open items and the text plain (bold, code and link markers removed, a link reduced to its label). Nothing is stored on the page. Where nothing can receive the message (the page opened outside the viewer, a branded page, print and PDF) a plain line `Options: Approve (recommended) · Discuss` replaces the buttons.

When the spec has no `status` and at least one item is open, the header chip reads `N decisions needed` (warn), unless the ask chip is shown.

**Ask chip.** When the box is not `top`, has at least one open item and follows any content (including a collapsed block, excluding trailing sources), the header holds a link `1 decision for you ↓` (or `N decisions for you ↓`) to `#decisions` (warn outline, 40 px tall, 44 px at 600 px and narrower), so the first screen still says there is an ask. An explicit status stays alongside the link. The link takes the place of the automatic `N decisions needed` chip, and is not drawn in print or on a branded page.

```json
{"type": "decisions", "items": [
  {"text": "Reduce reports-db backups from 35 days to 7", "detail": "Saves $1,000 a month.", "owner": "client", "due": "2026-12-12", "options": ["Approve", "Discuss"], "recommended": "Approve"},
  {"text": "Offsite copies: keep 7", "status": "decided", "answer": "Approved by Sam, 2026-12-02"}]}
```

### `list`

Compact divided rows: findings, "needs you" items, what changed. `items` (required, but it **may be empty**) of `{text, note?, tone?, group?}`: `text` is inline and required, `note` is an inline muted second line, `tone` (`info` \| `good` \| `warn` \| `bad`) draws a small coloured bar on the left edge (and a screen-reader word for every tone but `info`). `empty` (optional string) is what shows when `items` is empty, default "Nothing here.". `count: true` works (an empty list shows "(0)") and counts every item. Rows do not split across pages in print.

`limit` (integer of 1 or more) shows the first N items, then a `Show M more` button (the same button as `findings`); print shows all, and a `limit` at or above the item count adds no button. `group` (string) on an item puts consecutive items that share a group under a small muted sub-heading; the same name later in the list starts a new run with its own heading, and an item with no group sits under none. With `limit` the cap counts the flat order, and a group whose items are all hidden hides its heading too.

```json
{"type": "list", "title": "Needs you", "count": true, "limit": 8, "items": [{"text": "Review [PR 42](https://example.com/pr/42)", "note": "waiting since Monday", "tone": "warn", "group": "Waiting"}], "empty": "All clear."}
```

### `kpis`

Tiles, drawn as one bordered strip with a hairline between tiles at every width (reports wrap to 2 columns at 699 px and narrower, dashboards to 3). `items` (required, non-empty) of:

| Field | Type | Required | Notes |
|---|---|---|---|
| `label` | string | yes | |
| `value` | string \| number \| null | yes | `null` renders "unknown"; a string is shown as given |
| `url` | string | no | `http(s)` only, the same check as link cells. The label becomes a link (new tab, `rel="noopener noreferrer"`); print shows the text only |
| `format` | `number` \| `percent` \| `currency` \| `duration` \| `text` | no | default `number`; applies to numeric `value` and `delta` |
| `currency` | string | no | 3-letter ISO code, default `USD` |
| `delta` | string \| number | no | a number is formatted with a sign, in percentage points for `percent` (`+0.5 pp`). A string is shown as given. A leading `+`/`-` adds an arrow. A number of exactly `0` shows `no change` in the muted colour, with no arrow, whatever `trend` says. For KPIs and single-stat heroes, `compare: "previous"` skips automatic deltas, trends and spark history when format, currency or unit changes (defaults `number`, `USD`, no unit). Render reports the mismatch and keeps authored values |
| `trend` | `good` \| `bad` \| `neutral` | no | colours the delta by meaning, never by sign |
| `better` | `lower` \| `higher` | no | which direction is good for this number. Accepted now; `render` uses it to set `trend` when it computes a delta from the previous revision |
| `tone` | `info` \| `good` \| `warn` \| `bad` | no | colours the value (the big number); the delta keeps the `trend` colour. A tone other than `info` is also announced to screen readers ("(bad)"), so the meaning is not colour alone |
| `note` | string | no | small caption |
| `spark` | array of number \| `null` | no | a small inline trend line under the tile, oldest first; `null` is a gap, bridged by a dashed segment between the known points either side (none for leading or trailing gaps). A muted caption under the line gives the range ("1 to 5", first value to last) in the tile's `format`, both ends at the same precision for percent ("99.90% to 99.94%"); a flat line (both ends equal) has no caption. Drawn as inline SVG with DOM calls (no Chart.js), so it works offline and in print. Coloured by the tile's `trend` (good, bad) or muted. Fewer than 2 numbers draws nothing |
| `breakdown` | array of `{label, value}` | no | label/value rows under the tile instead of a long `note`; `label` string, `value` string \| number \| null, formatted with the tile's `format` |

```json
{"type": "kpis", "items": [{"label": "p95", "value": 0.48, "format": "duration", "delta": 0.17, "trend": "bad", "spark": [0.3, 0.31, null, 0.42, 0.48]}]}
```

### `before_after`

A baseline against a result, one row per metric (a Recheck report: four metrics, before and after the fix). Named `before_after`, not `compare`, so it is not confused with the top-level `compare: previous`. `title` optional; `before_label` and `after_label` (strings, defaults "Before" and "After") head the two value columns; `items` (required, non-empty) of:

| Field | Type | Required | Notes |
|---|---|---|---|
| `label` | string | yes | |
| `before` | string \| number \| null | yes | `null` renders "unknown" and no chip; a string is shown as given |
| `after` | string \| number \| null | yes | same |
| `format` | `number` \| `percent` \| `currency` \| `duration` \| `text` | no | as on `kpis` (`percent` takes 0.9 for 0.9%) |
| `currency` | string | no | ISO code for `currency` format |
| `better` | `lower` \| `higher` | no | colours the change chip `--good` or `--bad`; without it the chip is muted |
| `note` | string | no | small line under the label |

Each row reads `label · before → after · chip`. When both values are numbers the chip shows the signed difference and the relative change (`-1.67 · -54%`); a `before` of 0 shows the difference only, equal values show `no change` (muted), and a `percent` format shows the difference in percentage points (`+16.5 pp · +23%`). Good and bad chips carry a screen-reader word, and the signed numbers are the non-colour signal. Strings, mixed pairs and nulls get no chip. At 600 px and narrower the label is on its own line, with `before → after` and the chip on the line below. Currency amounts of one block are whole or two-decimal together, as in `kpis`. Rows do not split across pages in print.

```json
{"type": "before_after", "title": "After the fixes", "before_label": "Baseline", "after_label": "Post-fix", "items": [
  {"label": "Lookups per dispatch", "before": 3.12, "after": 1.45, "better": "lower", "note": "95% CI 0.73 to 2.36"},
  {"label": "Backup retention", "before": "35 days", "after": "7 days"}]}
```

### `progress`

Bars toward a target. `items` (required, non-empty) of `{label, value, max?, format?, currency?, tone?, note?}`:

| Field | Type | Required | Notes |
|---|---|---|---|
| `label` | string | yes | |
| `value` | number | yes | |
| `max` | number > 0 | no | the target; default 100, meaning `value` is a percent. Text is "62%" without `max` and "14 of 20" with it |
| `format` | `number` \| `currency` \| `duration` | no | formats `value` and `max` in the "of" text; needs `max` (without it `value` is a percent) |
| `currency` | string | no | 3-letter ISO code for `format: currency`, default `USD`; needs `max` |
| `tone` | `info` \| `good` \| `warn` \| `bad` | no | default `info`; by meaning, not by value |
| `note` | string | no | small caption |

Over `max` the bar is full and the text shows the real value and the percentage ("25 of 20 · 125%"). The `tone` is decoration you choose, not derived from the numbers: put the meaning in `note` too. The text always carries the numbers, and the bar has an outline, so it reads in a greyscale print.

```json
{"type": "progress", "title": "Rollout", "items": [{"label": "Migrated", "value": 62}, {"label": "Seats", "value": 14, "max": 20, "tone": "good"}]}
```

### `chart`

Chart.js via CDN, colours from the CSS tokens, redrawn when the colour scheme changes or the viewport crosses the phone breakpoint (600px). Tick labels are never rotated. A `null` bar is drawn as a dashed, hatched "no data" stub (tooltip says "no data"); a `null` in a line is a break in the line. Printing forces the light palette (except on a dark-brand page) and disables animation. If the CDN is unreachable the data is shown as a table.

| Field | Type | Required | Notes |
|---|---|---|---|
| `chart` | `line` \| `area` \| `bar` \| `stacked_bar` \| `doughnut` \| `scatter` \| `bars` | yes | `bars` is a ranked list of one series drawn in HTML (see below); `area` is a `line` with the area under it filled; with more than one series the areas are stacked, and then no series may contain `null` (an unknown value would misstate the stack); a single series keeps `null` as a gap. `scatter` plots points on a numeric x axis |
| `labels` | array of string | yes, except `scatter` | one per data point. Not allowed on `scatter` |
| `series` | array of `{name, values, x?}` | yes | `name` string; `values` array of number or `null` (gap), same length as `labels`. A doughnut takes exactly one series and no `null`. A `scatter` series needs `x`: an array of numbers (no `null`) the same length as `values`; the point `(x[i], values[i])` is skipped when `values[i]` is `null`. `x` is an error on any other chart |
| `unit` | string | no | shown in the y-axis title "(unit)" and in tooltips |
| `x_label` | string | no | x-axis title |
| `y_label` | string | no | y-axis title, before the unit |
| `note` | string | no | caption under the chart |
| `horizontal` | boolean | no | `bar`/`stacked_bar` only (ignored by `line` and `area`). `true`/`false` forces horizontal/vertical bars. Unset: horizontal when the viewport is 600px or narrower and there are more than 8 labels or any label is longer than 12 characters, so no label is skipped. Not allowed on a doughnut or scatter |
| `x_axis` | `date` | no | `date`: every label must be an ISO date `YYYY-MM-DD`; labels are shown short in the viewer locale (e.g. "Nov 24") and ticks are thinned, not rotated. No date adapter: the axis is categorical, so unevenly spaced dates are not spaced by time. Not allowed on a doughnut or scatter |
| `values` | boolean | no | `bar`, `stacked_bar` and `doughnut` only: print each value (11px, `--fg`) above or beside its bar, inside a stacked segment or doughnut slice; a label that does not fit is skipped, not overlapped. Unset: on for a single-series `bar` with 12 or fewer points, otherwise off. Value labels print |
| `format` | `number` \| `currency` \| `percent` \| `duration` | no | `bars` only (an error on any other chart). How each value is shown; a `percent` value is already in percent (`0.9` is `0.9%`, as in a KPI). Default `number`; `unit` is appended |
| `currency` | 3-letter ISO code | no | `bars` only, with `format: "currency"` (default USD) |
| `excluded` | array of string | no | what the chart leaves out (e.g. "3 failed runs without a duration"); each is shown under the chart as "Excluded: ..." |

A doughnut always has an HTML legend under the canvas, `Name  value · share%`, so a slice reads without hover; it wraps and prints.

`chart: "bars"` is for one ranked series (prices, counts per option). It takes exactly one series, requires `labels`, and draws without Chart.js (so it needs no CDN and never uses the fallback table): per row the label (wraps in a column of `minmax(6rem, 30%)`), an 8px `--c1` track whose width is value / the series maximum, then the formatted value with `unit`. `null` shows "unknown" with no bar; a negative value is an error; a maximum of 0 draws zero-width bars. `horizontal`, `x_axis`, `x_label` and `y_label` are errors (the layout is fixed). It reads well at 390px with long labels.

```json
{"type": "chart", "title": "Price per 1M tokens", "chart": "bars", "format": "currency", "currency": "USD", "labels": ["Model A", "Model B"], "series": [{"name": "Price", "values": [30, 3]}]}
```

```json
{"type": "chart", "title": "Requests per day", "chart": "line", "unit": "requests", "labels": ["Mon", "Tue"], "series": [{"name": "This week", "values": [120, null]}]}
```

```json
{"type": "chart", "title": "Latency by payload size", "chart": "scatter", "x_label": "Payload (KB)", "y_label": "p95", "unit": "ms", "series": [{"name": "api", "x": [1, 4, 16], "values": [12, 30, 95]}]}
```

### `table`

Client-side sort (tap a header), numeric columns right-aligned. Wide tables scroll sideways inside their own frame; on a phone a table with more than 3 visible columns or a long text column becomes cards (`layout`). At most 20 rows (8 cards) show until "Show all N rows" is pressed.

| Field | Type | Required | Notes |
|---|---|---|---|
| `columns` | array of `{key, label, type?, currency?, hidden?, relative?, empty?, tone_after?, primary?}` | yes | `key` unique; `type` is `text` (default) \| `number` \| `percent` \| `currency` \| `duration` \| `date` \| `datetime` \| `status` \| `boolean` \| `badges` \| `tags` \| `link`; `hidden: true` keeps the column out of the table but usable by `filters`, `toggles`, `row_tone` and `sort_by`. `relative: true` (only on `date` and `datetime`) shows the age instead of the date, see below. `empty` (string, any column type) is what a `null` cell shows instead of the italic "unknown": `""` leaves it blank, `"—"` a dash; totals keep "unknown". `tone_after` (number of days, only on `date` and `datetime`, not negative) colours a cell in the warn colour when it is older than that many days at the spec `date` (the same clock as `relative`, so the spec must have a `date`; a screen-reader "(stale)" is added). At least one column must be visible. `primary: true` marks the value shown at the right of the card title in card layout; at most one column, not the first visible column, not a hidden one (default: the first visible number, currency, percent or duration column after the first) |
| `rows` | array of objects | yes | keys must be column keys; values string, number, boolean or `null` (unknown); a `badges` cell is an array of strings or `{"text", "tone"?, "url"?}` objects, a `tags` cell an array of strings (either may be `null`), a `boolean` cell is `true`, `false` or `null`; a `link` cell is `{"text": "...", "url": "..."}` or `null` |
| `layout` | `auto` \| `table` \| `cards` | no | default `auto`: cards at 600px and narrower when more than 3 columns are visible or a visible text column holds a value of 20 or more characters; `cards` always; `table` never. Print is always the table |
| `sortable` | boolean | no | default `true` |
| `totals` | array of string | no | column keys to sum in a footer row. Only `number`, `currency` and `duration` columns; at least one column must stay untotalled to carry the label |
| `totals_label` | string | no | label for the footer row, shown in the first untotalled column; default "Total". Needs `totals` |
| `sort_by` | string | no | initial sort, a column key |
| `sort_dir` | `asc` \| `desc` | no | default `asc` |
| `note` | string | no | caption |
| `filters` | array of string | no | column keys; each gets a select above the table listing that column's distinct values (sorted, plus "All") |
| `search` | boolean | no | a text box that keeps rows containing the text, case-insensitive, in any `text`, `status`, `badges` or `tags` cell |
| `toggles` | array of `{label, column, default?, mode?}` | no | a checkbox over a `boolean` column (usually hidden). `mode` is `only` (default): when checked, only rows whose cell is `true` show ("Needs attention"). `include`: when unchecked, rows whose cell is `true` are hidden ("Include drafts"). `default` is the initial checked state (default `false`). The old `exclude` field is gone: use `mode: "include"` |
| `row_key` | string | no | a column key (hidden allowed) that identifies a row across revisions, so `render` can compare rows across revisions. With `compare: previous` and a previous revision, the page marks each row new (a filled 6 px accent dot) or changed (a hollow dot), each with a screen-reader word, shows a `● N new, ○ M changed, G gone since <date>` note (zero parts left out; the ● and ○ in front of the counts are the same dots the rows carry, drawn at the row's left edge so a marked row's text does not move) and a `New or changed only` toggle (off by default; it combines with the other filters before the 20-row cap). Cell keys: a string, a number as its decimal string (write `1.5`, not `1.50`), a `link` cell's `text`; rows with no key or a key seen twice are never marked. The totals row is never marked, print keeps the dots and the note but not the toggle. Naming no column is an error at `row_key` |
| `row_tone` | string | no | a column key whose cells are `good` \| `warn` \| `bad` \| `info` \| `null`; the row gets a tinted background and a 3px bar on its first cell |

Cards: each row is a card. Line 1 is the first visible column in bold with the `primary` value at the right (a text `primary` column, such as a title, is instead the card heading itself: it wraps, has no label, and the first column becomes an ordinary label and value line); every other visible column follows as a label and value line, and a long text column puts its label above the value at full width. A `null` cell is left out when its column has `empty: ""`, otherwise it shows `empty` or "unknown"; pills, tags and links render as in a cell. A `row_tone` gives the card a 3px bar and tint, and totals become a last card ("Total" or `totals_label`). The controls bar gains a `Sort` select and a direction button that share the table's sort state. Row cap, in both layouts: after filtering, only the first 20 rows (8 cards) show, with a full-width "Show all N rows" button (`aria-expanded`) under them; totals always cover and show every filtered row, and the expansion resets when a filter, search or toggle changes. Print shows every row as a table, with no button.

Interactive tables: filters, search and toggles combine with AND, and sorting applies to the rows that remain. A "Showing N of M" note sits under the table while a filter, search or toggle narrows it (it is hidden when every row shows), and a counted title reads "(4 of 5)" in that state and "(5)" otherwise, and "No rows match the current filters." replaces the body when nothing matches. For a filter on a `badges` or `tags` column a row matches when any element equals the choice. A `link` cell filters, searches and sorts by its `text`. Filter choices show a cell's raw value (`true`, an RFC 3339 date), empty strings offer no choice, and search also looks in hidden text columns. The totals row sums the visible rows only, so it follows the filters. Print and PDF hide the controls and show every row. `badges` renders each element as a pill, several to a cell: a string is coloured by the `status` word mapping, a `{"text", "tone"}` object by its `tone` (`good` \| `warn` \| `bad` \| `info` \| `neutral`; `text` is required and non-empty). An optional `url` (http/https only, the same check as link cells) makes the pill an anchor (new tab, `rel="noopener noreferrer"`); in print a table cell shows the text only. Filters, search and sort use the `text`, and a column sorts by its first element; `tags` renders neutral chips and sorts by the joined text; `boolean` shows Yes / No. A hidden column cannot be totalled.

`relative: true` on a `date` or `datetime` column shows each cell as its age ("just now", "5 min", "3 h", "3 days", "2 mo", "1 yr"; a future instant reads "in 3 days"; a date-only cell on the spec's own day reads "today"), whole units rounded down, measured from the spec's top-level `date`, never the viewer's clock, so a PDF or an old revision reads the same as it did. The spec must have a `date` (else a validation error at `blocks[i].columns[j].relative`). Sorting stays by the underlying instant, the absolute date or time is the cell's `title` tooltip, and print shows the relative text.

Column types: `link` cells are `null` (empty) or `{"text", "url"}`: `text` is a required non-empty string and `url` must start with lowercase `http://` or `https://` (the same rule as inline `[label](url)` links). A string in a `link` column, or an object in any other column, is a validation error at the cell's path (`rows[3].pr`, with `.text` / `.url` for a bad part). It renders as an anchor (new tab, `rel="noopener noreferrer"`; in a table cell print shows the text only, inline links in prose and `sources` still print the url), sorts by `text` and cannot be totalled. `percent` values are already percent (`34.5` shows `34.5%`); `duration` values are seconds; `date` values are ISO dates (`YYYY-MM-DD`, or an RFC 3339 datetime); `datetime` values are RFC 3339 datetimes with an offset (`2026-11-24T09:30:00Z`), sort by instant and show in the viewer's local time as `YYYY-MM-DD HH:MM`; text columns have a minimum width and wrap at word boundaries (a text column holding values of 20 or more characters gets a wider minimum, so a title does not wrap to 3-4 lines on a phone), so a long text column scrolls the table sideways on a phone instead of breaking words. A table that scrolls sideways fades out on the right while more columns are hidden, and the pinned column only casts its shadow once scrolled; the sort arrow shows on the sorted column only (others on hover or focus). When a table scrolls sideways the first column stays pinned (a one-column table pins nothing); number, percent, currency, duration, date and datetime columns size to their content and never wrap. KPI breakdown labels wrap only at word boundaries; a label with a word over 16 characters is truncated with an ellipsis (the full label is in its `title`). In print the pin is dropped and tables print at full width. `status` shows a pill coloured by meaning: good (`ok pass passed passing healthy good done success succeeded green up`), warn (`warn warning degraded pending slow partial yellow running`), bad (`fail failed failing error down blocked bad red critical`), anything else neutral. Unknown cells sort last. The totals row (a `<tfoot>`, bold and ruled off) sums each listed column, formatted with that column's type and currency, skipping `null` and non-numeric cells, so a total over a column with unknowns is a sum of the known values only: it is shown with a "+" (title "excludes N unknown values") and a "Totals exclude unknown values" note prints under the table (a column with nothing to sum shows `unknown`). It stays at the bottom when the table is sorted and prints once, after the last row.

```json
{"type": "table", "columns": [{"key": "svc", "label": "Service"}, {"key": "p95", "label": "p95", "type": "duration"}], "rows": [{"svc": "api", "p95": 0.21}, {"svc": "web", "p95": null}], "totals": ["p95"], "totals_label": "Sum"}
```

```json
{"type": "table", "title": "Merge requests", "columns": [{"key": "title", "label": "Title"}, {"key": "labels", "label": "Labels", "type": "tags"}, {"key": "draft", "label": "Draft", "type": "boolean", "hidden": true}, {"key": "tone", "label": "Tone", "hidden": true}], "rows": [{"title": "Add cache", "labels": ["perf"], "draft": false, "tone": null}, {"title": "Fix login", "labels": ["auth"], "draft": true, "tone": "warn"}], "filters": ["labels"], "search": true, "toggles": [{"label": "Include drafts", "column": "draft", "mode": "include"}], "row_tone": "tone"}
```

### `text`

Paragraphs, bullet and numbered lists, and sub-headings. `text` (required, inline): blank line separates paragraphs; lines starting `- ` or `* ` are bullets; consecutive lines starting `1. ` or `1) ` (one to three digits, then `.` or `)`, then a space) form a numbered list. Numbering restarts for each list and ignores the digits written (`1.`, `1.`, `1.` shows 1, 2, 3); a blank line, a bullet or a sub-heading ends a list. A line such as `2026. was a year` (four digits) stays a paragraph. A line starting `### ` is a sub-heading (an `h4` at the small block-title size). The inline subset (`**bold**`, `` `code` ``, `[label](url)`) is read on the content after the marker, and links are checked there; everything else is escaped.

```json
{"type": "text", "title": "Suggested order", "text": "One paragraph.\n\n- first\n- second\n\n### Steps\n1. Enable the cache.\n2. Compare p95."}
```

### `note`

One quiet line or paragraph for a caveat or an aside ("Nothing was changed; this was a read-only review."). `text` (required, inline); `tone` `info` (default) \| `good` \| `warn` \| `bad`; `title` is allowed but optional. It draws as small text in the secondary ink within the reading width, with a 2 px rule on the left in the tone colour; every tone but `info` also adds a screen-reader word. It takes `span`, `collapsed` and `tab` like other blocks, and works inside a section.

```json
{"type": "note", "text": "Nothing was changed; this was a read-only review.", "tone": "info"}
```

### `mermaid`

`source` (required): Mermaid source. `caption` (optional). `width` is `normal` (default) \| `breakout`: a breakout diagram is 300 px wider than the text on each side (`margin-left` and `margin-right` of -150px), but only when the page's `--max` is 760px or less (`width: prose`, or the editorial and memo styles), the viewport is 1100px or wider and the page has no contents rail; everywhere else, and in print, it renders as normal. Themed from the tokens for light and dark; the source is shown if the CDN is unreachable or the diagram does not parse. A wide diagram that the page would shrink below 60% of its size keeps its natural size and scrolls sideways instead; tapping any diagram opens it full screen with zoom (−, +, Fit, Close; Escape closes).

```json
{"type": "mermaid", "title": "Flow", "source": "flowchart LR\n  A --> B"}
```

### `comparison`

`options` (required, 2 or more) of `{name, description?, pros?, cons?, effort?, recommended?}`: `name` required string, `pros`/`cons` arrays of string, `recommended` boolean (at most one option). `recommendation` (optional inline string) renders the closing recommendation card.

```json
{"type": "comparison", "options": [{"name": "A", "recommended": true, "pros": ["Fast"]}, {"name": "B", "cons": ["Slow"]}], "recommendation": "A, because it is fast."}
```

**Matrix.** `criteria` (1 to 8) of `{label, values}` turns the options into columns whose rows line up: use it when the same questions apply to every option ("client data", "setup time"). `label` is required, 40 characters at most. `values` is required and has exactly one entry per option, in option order (an error at `criteria[i].values`: `3 options need 3 values, got 2`). A value is an inline string, `null` (shown as "unknown") or `{text, lead?, tone?}`: `text` is inline and required, `lead` (40 characters at most) is a bold opening phrase, `tone` is `good`, `warn` or `bad`. A toned `lead` is coloured and carries the kit's marker (`+` good, `!` warn, `−` bad) and a screen-reader word, so tone is not colour alone. With `criteria` a comparison takes 2 to 4 options (an error at `options`) and no option may carry `pros` or `cons` (an error at `criteria`: `use criteria or pros/cons, not both`); `description` and `recommended` still apply, and the recommended column has a heavier border and a `Recommended` tag. `effort` is not drawn in a matrix: make it a criterion. Without `criteria` the block is drawn as before.

Layout: when the block itself is wide enough (460px for 2 options, 640px for 3, 820px for 4; the block's width, not the window's, so a narrow memo or editorial column shows 4 options as cards) each option is a bordered column and every criterion is one shared row (labels in a left column); otherwise, or in a browser without `subgrid`, each option is a card in spec order with a label over each value. In print and PDF 2 or 3 options use the column layout, 4 options use cards; an option never splits across pages.

```json
{"type": "comparison", "options": [{"name": "A. In the client's account", "recommended": true}, {"name": "B. In our account"}],
 "criteria": [{"label": "Client data", "values": [{"lead": "Stays put.", "text": "Logs never leave.", "tone": "good"}, {"lead": "Crosses to us.", "text": "Needs new terms.", "tone": "bad"}]},
              {"label": "Setup per client", "values": ["2 days", null]}]}
```

### `timeline`

`items` (required, non-empty) of `{date, title, text?, tone?, phase?, state?}` (`text` is inline). `date` is a string (ISO dates are formatted, anything else shown as given); `tone` is `info` (default) \| `good` \| `warn` \| `bad`.

`phase` (string, at most 40 characters) and `state` (`done` (default) \| `now` \| `planned`) switch the block to the spine layout; with neither on any item it renders as a plain timeline. A heading row (small caps, no dot) precedes each run of consecutive items that share a `phase`. A `done` item has a filled dot (its `tone` colour when it has one), a `now` item a larger accent dot with a ring, its title in the accent colour and "At snapshot" after the date, a `planned` item a hollow dot on a dashed rail. Screen readers also announce planned items. At most one item may be `now` (error at the second one's `state`). The kit does not sort: the order is the author's. From 900 px the date sits in its own 132 px column; on a phone it is above the title. In print the spine is one column, an item does not split and the dashed rail prints.

```json
{"type": "timeline", "items": [{"date": "2026-11-14", "title": "Deploy", "tone": "bad", "text": "Latency rose."}]}
```

### `image`

A screenshot, GIF or diagram. Give exactly one of `src` (one image; `alt` required) or `images` (a gallery: non-empty array of `{src, alt, caption?}`, `alt` required on each; a grid that stacks on narrow screens). `caption` (optional) sits under the block; `width` is `full` (default) \| `wide` \| `narrow` \| `breakout`; `breakout` is 300 px wider than the text under the same conditions as a mermaid `breakout` (page `--max` of 760px or less, viewport 1100px or wider, no contents rail, never in print) and is `full` elsewhere. Under every image a "View full size" link (at least 44 px tall, hidden in print) opens the image itself; an inlined image is opened from a blob URL, because the sandbox cannot navigate to a data URI.

`src` is a local file (relative to the spec file's directory, or the working directory when the spec comes from stdin; `~/` works) or an `https://` URL. `artifact render` reads each local file and inlines it as a `data:` URI, so the page stays one file; an `https://` URL is left as is and needs internet when viewed. `http:` and any other scheme are errors. The type comes from the file's bytes, not its name: only png, jpeg, gif and webp are allowed. SVG is rejected (it can carry script). Limits: 8 MB per image, 20 MB of images per spec, and the finished page must fit one artifact revision (25 MB; with base64 growth that caps the images at about 18 MB). A GIF animates on screen and prints its first frame in a PDF. Images shrink to the page width and keep their aspect ratio.

```json
{"type": "image", "title": "Hub", "src": "demo/out/hub.png", "alt": "The agent hub with three sessions", "caption": "After the change", "width": "wide"}
```

### `code`

A code or log listing in the kit's `pre` styling. No syntax highlighting and no CDN. `code` (required string, escaped like all text), `language` (optional string, shown as a small label), `caption` (optional), `line_numbers` (optional boolean; numbers count the listing's own lines, not the source file's, so leave it off for diffs). When `language` is `diff`, lines starting with `+` are coloured with the good token (darkened toward the text colour so it reads at 4.5:1 on the code background) and lines starting with `-` with the bad token (the `+++ ` / `--- ` file headers are left plain); the `+`/`-` characters stay, so it reads in greyscale. In print long lines wrap instead of being clipped, and a block that fits a page is not split.

```json
{"type": "code", "language": "go", "line_numbers": true, "caption": "The cache key", "code": "func key(r, s string) string {\n\treturn r + s\n}"}
```

### `steps`

A numbered procedure or runbook. `items` (required, non-empty) of `{title, text?, code?, language?}`: `title` required, `text` an inline paragraph, `code` a code block under the step, `language` its label (`diff` colours +/- lines like a `code` block). The numbers are CSS counters, so they survive page breaks in print; a step is not split across pages.

```json
{"type": "steps", "title": "Deploy", "items": [{"title": "Build", "text": "Run the build.", "code": "make build"}, {"title": "Ship"}]}
```

### `checklist`

Action items or next steps. `items` (required, non-empty) of `{text, status?, owner?, due?}` (`text` is inline). `status` is `done` \| `todo` (default) \| `blocked` \| `skipped` \| `decided`; each shows a glyph (✓ ○ ✕ –) coloured by meaning, and every status except `todo` also prints its word, so it reads in a greyscale print. `decided` is for a choice that was made: a good-coloured ✓, the word "Decided", and the text at full strength (a `done` item's text is muted). `owner` is a string; `due` an ISO date (`YYYY-MM-DD` or an RFC 3339 datetime), shown like other dates.

```json
{"type": "checklist", "items": [{"text": "Rotate keys", "status": "done", "owner": "sam", "due": "2026-12-01"}, {"text": "Write the postmortem"}]}
```

### `findings`

Security and audit findings: severity first, a fix beside each. `items` (required, non-empty) of `{title, severity, detail?, fix?, ref?, status?}`; `title` required plain string; `severity` required, `critical` \| `high` \| `medium` \| `low` \| `info`; `detail`, `fix` and `ref` inline; `status` a free string shown like a table `status` pill. `limit` (integer of 1 or more) shows the first N after sorting, then a `Show M more findings` button (print shows all). `count: true` works.

Items are stably sorted by severity, critical first, whatever the spec order; within a severity open items come before resolved ones, each group in spec order. A row of chips on top counts the open (unresolved) items per severity (`2 critical`, `1 high`; a severity with none open has no chip): critical and high are bad-tinted, medium warn, low and info neutral. When any item is resolved a last neutral chip reads `N resolved`. Each item is a grid: the severity word on the left in small uppercase (bad for critical and high, warn for medium, muted for low and info; the word, not the colour, carries the meaning, so it survives greyscale and print), and on the right the bold title, `detail` in a readable measure, `fix` in a tinted box led by a `FIX` label, and a line with `ref` and the status pill. A status of `fixed`, `resolved`, `closed`, `mitigated` or `accepted` counts as resolved and mutes the item's text colours (the contrast stays readable; no opacity). The status pill follows the table `status` words (`fixed`, `resolved`, `closed`, `mitigated` good); in a finding only, `open` and `in progress` are warn. At 600px and narrower the severity sits above the title. Items do not split across pages.

```json
{"type": "findings", "title": "Findings", "count": true, "limit": 4, "items": [
  {"title": "Admin console is public", "severity": "critical", "detail": "Reachable without VPN; password only.", "fix": "Restrict /admin to the VPN.", "ref": "[#44](https://example.com/44)", "status": "open"}]}
```

### `risks`

A risk register. `items` (required, non-empty) of `{risk, likelihood, impact, owner?, mitigation?, status?}`. `likelihood` and `impact` are `low` \| `medium` \| `high` (both required). The severity comes from the pair: `high` + `high` is bad ("Severe"); any other `high`, or `medium` + `medium`, is warn ("Moderate"); the rest is neutral ("Minor"). It is shown as a word in a pill plus the card's edge colour, never colour alone, and the likelihood and impact words are printed under the risk. Risks are sorted Severe, then Moderate, then Minor (stable: equal severities keep their written order); `sort: "none"` (`sort` is `severity` \| `none`, default `severity`) keeps the written order. `owner` and `mitigation` are strings; `status` is a free string shown like a table `status` pill (coloured by the same words); a risk whose status is `mitigated` or `closed` is dimmed so open risks stand out. Each risk is a card, so the block stacks cleanly at 390px.

```json
{"type": "risks", "items": [{"risk": "Data loss in the migration", "likelihood": "high", "impact": "high", "owner": "sam", "mitigation": "Dry run on a copy first.", "status": "open"}]}
```

### `facts`

A label/value list for environment details, config or contacts. `items` (required, non-empty) of `{label, value}`: `label` required string, `value` string \| number \| `null` (`null` renders "unknown", like `kpis`); a number is shown exactly as written (no thousands separators, so ports and years stay `8443` and `2026`). Two columns wide, one column at 600px and narrower.

```json
{"type": "facts", "title": "Environment", "items": [{"label": "Region", "value": "eu-west-1"}, {"label": "Replicas", "value": 3}, {"label": "On call", "value": null}]}
```

### `quote`

A client quote or an excerpt from a log or email. `text` (required; line breaks are kept), `attribution` (optional), `size` (`normal` default \| `pull`). A `pull` quote has no left rule: it is set large in the title font between two rules, with margin of one section gap above and below, centred under a masthead header, and `title` is not allowed on it (a lint hint fires over 40 words).

```json
{"type": "quote", "text": "It was down for an hour.", "attribution": "Ops lead, 2026-11-24"}
```

### `html`

Escape hatch, discouraged: use it only when no other block fits, and say so in your report. `html` (required): raw HTML inserted as-is, styled by the kit's classes and tokens. No scripts, no inline colours.

```json
{"type": "html", "html": "<p class=\"muted\">Custom <b>markup</b>.</p>"}
```

### `section`

A heading that groups the blocks after it, for long reports. It replaces hand-numbered titles ("3. Costs"): the kit numbers the sections itself.

| Field | Type | Required | Notes |
|---|---|---|---|
| `title` | string | yes | The section heading and its entry in the contents list |
| `text` | string, inline | no | One short intro under the heading |
| `numbered` | boolean | no | Default `true`. `false` leaves the number off this section and does not count it |

A section carries none of `span`, `collapsed`, `tab` or `count` (an error at that field). A section ends a tab run, so tabs in different sections are separate strips; sections do not nest.

- A section runs to the next `section` or the end of the page. Blocks before the first section are front matter: unnumbered and outside any section. `sources` is never numbered and always sits outside the last section.
- DOM: `section.sec#s-<slug>` holding `h2.sec-title` (a `span.sec-n` number first, then the title) and the optional intro. Numbers count the numbered sections only, from 1. The slug is the title in lowercase with every run of non-alphanumeric characters turned into `-`, trimmed, at most 40 characters (`section` when nothing is left); a repeated slug gets `-2`, `-3`. A `sources` block takes the id `sources`, so a section titled "Sources" becomes `s-sources`.
- Inside a section a block title is an `h3` at the smaller block size. Collapsed blocks and tabs work as everywhere.
- Contents: see `toc`. From 1200px wide it is a sticky rail beside the page with the current section marked as you scroll; below that it is a "Contents" list under the header that closes when you pick an entry. Entries are "Decisions needed" with its open count (when the page has a `decisions` block), the sections, then "Sources"; the list follows the decisions box. The summary line counts sections only. Choosing one scrolls to it and sets the URL hash; opening the page with a hash does the same and opens a collapsed block that holds the target. A hash with no match is ignored. In print the contents are a plain list after the header, no rail.

```json
{"type": "section", "title": "Unit economics", "text": "What a tenant costs us and what we charge."}
```

### `sources`

Footer list. `items` (required, non-empty) of `{label, url?, note?}`; `url` must be `http(s)`. Required on a `briefing` or `board` (the `report` and `dashboard` kinds); every number on the page should trace to an entry.

```json
{"type": "sources", "items": [{"label": "Grafana, checkout dashboard", "url": "https://grafana.example.com/d/x", "note": "1-23 Nov"}]}
```

## Print and PDF

`agentctl artifact pdf` loads the page with `?print=1` and prints it on US Letter in the light palette (a dark brand stays dark). The rules, all in `kit.css`:

- Nothing interactive is needed: collapsed blocks, tabs, capped lists, tables and findings show everything; controls, sort arrows, filters, search, toggles and every "Show more" button are hidden.
- Charts draw without animation (`?print=1`, the print media type and `prefers-reduced-motion`), so a capture is never half drawn.
- A table with 7 or more visible columns prints a step smaller (about 8pt) and wraps, so it fits the page width. Rows never split.
- `break_before` starts a block or section on a new page. Findings, callouts, rows and other items never split across pages, but a list of them may break between items.
- A branded page has a cover page, so its page header drops the title, summary and "Prepared for" (the cover shows them) and keeps the meta line.
- Times print in UTC; `theme.width` and `theme.density` do not apply.

## Formatters

Fixed `en-US` so every page reads the same: numbers group thousands and show up to 2 decimals (`12,400`, `0.48`); percent up to 1 decimal, rounded toward zero (`34.5%`; see below); currency 2 decimals under 1,000 and none from 1,000 up (`$48.00`, `$1,480`); duration from seconds (`210 ms`, `3.2 s`, `4m 05s`, `2h 05m`, `3d 4h`); dates `Nov 24, 2026` (UTC, no timezone shift). Missing or `null` values show `unknown`. Whole amounts: within one group (one `kpis` block, including deltas and breakdown rows; one table column, body and totals; one `progress` block) a currency with only whole values shows no decimals (`$750`, `$32`); a group with any fractional value keeps the rule above (`$750.00`, `$32.50`), and `null` values do not count.

Percent rounds toward zero, never up, so it never claims a value the data does not reach: `99.86` → `99.8%`, `34.56` → `34.5%`, `-34.56` → `-34.5%` (float noise such as `34.4999999999` still shows `34.5%`). Up to 1 decimal by default; near 0 (under `0.1`) and near 100 (`99.9` to `100.1`) up to 3 decimals are used so a value is never shown as a bound it is not: `99.97` → `99.97%`, `99.999` → `99.999%`, `0.04` → `0.04%`, `-0.06` → `-0.06%`, `100.04` → `100.04%`. Past that the text is `>99.999%` or `<0.001%` (`>100%` just over 100); negatives mirror (`<-99.999%`). Exactly `0` and `100` show as `0%` / `100%`; values over 100 are fine. The same formatter serves KPI values and deltas, table cells, chart tooltips, the chart fallback table, and branded/PDF pages. Numbers and currency keep normal rounding. A chart `unit` that starts with `%` (`%`, `% uptime`) is a percent: tooltips show the number with `%` then the rest of the unit (`99.8% uptime`), and the fallback table formats the series as percent. Duration never rounds up into the next unit: `59.97 s` shows `59.9 s`, `999.6 ms` shows `999 ms`.

## Inlining and the drift guard

Templates carry the kit between marker lines, and `internal/cli/plugin_manifest_test.go` fails if a copy differs from `kit/kit.css` or `kit/kit.js`:

```
/* kit:css:begin */ ... /* kit:css:end */      (inside <style>)
// kit:js:begin ... // kit:js:end               (inside <script>)
```

`agentctl` embeds `kit.css` and `kit.js` from this directory (`kit/embed.go`), so there is still one copy. A rendered page is the same shell as the templates, with the spec JSON escaped (every less-than sign is written as the JSON unicode escape for U+003C) so no string in it can close the script element.

After editing a kit file, refresh every template with `UPDATE_ARTIFACT_KIT=1 go test -run ArtifactKit ./internal/cli`, then run `go test -run Plugin ./internal/cli`. The test also checks that each template's spec is valid JSON with only known block types. Never edit inside the marker regions of a template by hand.
