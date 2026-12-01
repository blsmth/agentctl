# Artifact kit: block spec

A kit page is one HTML file with `kit.css` and `kit.js` inlined and a JSON spec in `<script type="application/json" id="spec">`. `kit.js` validates the spec and renders it into `<main>`. This document is the contract; `kit.js` (`SCHEMA`) and the Go validator behind `agentctl artifact render` (`internal/artifactkit`) implement exactly this. Agents do not write the HTML: they write the spec as a `.json` file and run `agentctl artifact render spec.json`, which validates it (every error with its JSON path, such as `blocks[3].series[0].values`), builds the page and publishes it. Both validators are tested against the shared fixtures in `kit/testdata/` (`valid/` must pass, `invalid/` must fail); starting points are in `kit/examples/<kind>.json`.

Rules for the whole spec:

- The spec is closed: an unknown field or block type is an error, not ignored.
- Fields are flat scalars, arrays of strings/numbers, or arrays of flat objects. `null` is never allowed except where stated (`kpis` value, chart/doughnut values, table cells), meaning "unknown". Omit optional fields instead of setting them to `null`.
- All text is escaped. The only place raw HTML is allowed is an `html` block.
- A bad block renders as a red error card naming `blocks[i].field` and the problem; the other blocks still render.
- Numbers shown to the reader go through shared formatters (below), so write raw numbers, not pre-formatted strings, wherever a field accepts a number.

## Top level

| Field | Type | Required | Notes |
|---|---|---|---|
| `kind` | `report` \| `dashboard` \| `comparison` \| `diagram` | yes | `report` and `dashboard` must contain a `sources` block (`artifact render` refuses a spec without one; the page shows a "No sources" warning) |
| `title` | string | yes | Page `<h1>` and document title |
| `summary` | string | no | One sentence that gives the answer |
| `date` | string | no | ISO `YYYY-MM-DD` or an RFC 3339 datetime (`2026-11-24T09:30:00Z`); anything else is an error. Shown as "Nov 24, 2026" |
| `author` | string | no | |
| `scope` | string | no | Meta line is `date · author · scope`, empty parts skipped |
| `brand` | string | no | Name of a brand profile (`<config dir>/brands/<name>/`): `artifact render` builds a branded page for it (logo and firm name header, brand colours and font, footer, the brand's light or dark palette; in a PDF also a cover page and a running footer with page numbers). An unknown brand is an error. `artifact render --brand` overrides it. See `docs/design/artifacts.md` (Branding) |
| `client` | string | no | Shown as "Prepared for <client>" in the page header (and on the PDF cover of a branded page). Works with or without a brand |
| `blocks` | array of block | yes | Rendered in order |

Every block has `type` (required) and `title` (optional string, shown as the section heading; `sources` defaults to "Sources").

## Block types

### `summary`

Callouts. Fields: `items` (required, non-empty array of `{tone?, title?, text}`). `tone` is `info` (default) \| `good` \| `warn` \| `bad`; `text` required, `title` optional.

```json
{"type": "summary", "items": [{"tone": "bad", "title": "Regression", "text": "p95 is over the SLO."}]}
```

### `kpis`

Tiles. `items` (required, non-empty) of:

| Field | Type | Required | Notes |
|---|---|---|---|
| `label` | string | yes | |
| `value` | string \| number \| null | yes | `null` renders "unknown"; a string is shown as given |
| `format` | `number` \| `percent` \| `currency` \| `duration` \| `text` | no | default `number`; applies to numeric `value` and `delta` |
| `currency` | string | no | 3-letter ISO code, default `USD` |
| `delta` | string \| number | no | a number is formatted with a sign; a string is shown as given. A leading `+`/`-` adds an arrow |
| `trend` | `good` \| `bad` \| `neutral` | no | colours the delta by meaning, never by sign |
| `note` | string | no | small caption |
| `breakdown` | array of `{label, value}` | no | label/value rows under the tile instead of a long `note`; `label` string, `value` string \| number \| null, formatted with the tile's `format` |

```json
{"type": "kpis", "items": [{"label": "p95", "value": 0.48, "format": "duration", "delta": 0.17, "trend": "bad"}]}
```

### `chart`

Chart.js via CDN, colours from the CSS tokens, redrawn when the colour scheme changes or the viewport crosses the phone breakpoint (600px). Tick labels are never rotated. A `null` bar is drawn as a dashed, hatched "no data" stub (tooltip says "no data"); a `null` in a line is a break in the line. Printing forces the light palette (except on a dark-brand page) and disables animation. If the CDN is unreachable the data is shown as a table.

| Field | Type | Required | Notes |
|---|---|---|---|
| `chart` | `line` \| `bar` \| `stacked_bar` \| `doughnut` | yes | |
| `labels` | array of string | yes | one per data point |
| `series` | array of `{name, values}` | yes | `name` string; `values` array of number or `null` (gap), same length as `labels`. A doughnut takes exactly one series and no `null` |
| `unit` | string | no | shown in the y-axis title "(unit)" and in tooltips |
| `x_label` | string | no | x-axis title |
| `y_label` | string | no | y-axis title, before the unit |
| `note` | string | no | caption under the chart |
| `horizontal` | boolean | no | `bar`/`stacked_bar` only (ignored by `line`). `true`/`false` forces horizontal/vertical bars. Unset: horizontal when there are more than 8 labels and the viewport is 600px or narrower, so every label stays readable. Not allowed on a doughnut |
| `x_axis` | `date` | no | `date`: every label must be an ISO date `YYYY-MM-DD`; labels are shown short in the viewer locale (e.g. "Nov 24") and ticks are thinned, not rotated. No date adapter: the axis is categorical, so unevenly spaced dates are not spaced by time. Not allowed on a doughnut |
| `excluded` | array of string | no | what the chart leaves out (e.g. "3 failed runs without a duration"); each is shown under the chart as "Excluded: ..." |

```json
{"type": "chart", "title": "Requests per day", "chart": "line", "unit": "requests", "labels": ["Mon", "Tue"], "series": [{"name": "This week", "values": [120, null]}]}
```

### `table`

Own scroll container, sticky header, client-side sort (tap a header), numeric columns right-aligned.

| Field | Type | Required | Notes |
|---|---|---|---|
| `columns` | array of `{key, label, type?, currency?}` | yes | `key` unique; `type` is `text` (default) \| `number` \| `percent` \| `currency` \| `duration` \| `date` \| `datetime` \| `status` |
| `rows` | array of objects | yes | keys must be column keys; values string, number, boolean or `null` (unknown) |
| `sortable` | boolean | no | default `true` |
| `sort_by` | string | no | initial sort, a column key |
| `sort_dir` | `asc` \| `desc` | no | default `asc` |
| `note` | string | no | caption |

Column types: `percent` values are already percent (`34.5` shows `34.5%`); `duration` values are seconds; `date` values are ISO dates (`YYYY-MM-DD`, or an RFC 3339 datetime); `datetime` values are RFC 3339 datetimes with an offset (`2026-11-24T09:30:00Z`), sort by instant and show in the viewer's local time as `YYYY-MM-DD HH:MM`; text columns have a minimum width and wrap at word boundaries, so a long text column scrolls the table sideways on a phone instead of breaking words. When a table scrolls sideways the first column stays pinned (a one-column table pins nothing); number, percent, currency, duration, date and datetime columns size to their content and never wrap. KPI breakdown labels wrap only at word boundaries; a label with a word over 16 characters is truncated with an ellipsis (the full label is in its `title`). In print the pin is dropped and tables print at full width. `status` shows a pill coloured by meaning: good (`ok pass passed passing healthy good done success succeeded green up`), warn (`warn warning degraded pending slow partial yellow running`), bad (`fail failed failing error down blocked bad red critical`), anything else neutral. Unknown cells sort last.

```json
{"type": "table", "columns": [{"key": "svc", "label": "Service"}, {"key": "p95", "label": "p95", "type": "duration"}], "rows": [{"svc": "api", "p95": 0.21}, {"svc": "web", "p95": null}]}
```

### `text`

Paragraphs and bullet lists only. `text` (required): blank line separates paragraphs; lines starting `- ` or `* ` are bullets. No other markup; everything is escaped.

```json
{"type": "text", "title": "Findings", "text": "One paragraph.\n\n- first\n- second"}
```

### `mermaid`

`source` (required): Mermaid source. `caption` (optional). Themed from the tokens for light and dark; the source is shown if the CDN is unreachable or the diagram does not parse.

```json
{"type": "mermaid", "title": "Flow", "source": "flowchart LR\n  A --> B"}
```

### `comparison`

`options` (required, 2 or more) of `{name, description?, pros?, cons?, effort?, recommended?}`: `name` required string, `pros`/`cons` arrays of string, `recommended` boolean (at most one option). `recommendation` (optional string) renders the closing recommendation card.

```json
{"type": "comparison", "options": [{"name": "A", "recommended": true, "pros": ["Fast"]}, {"name": "B", "cons": ["Slow"]}], "recommendation": "A, because it is fast."}
```

### `timeline`

`items` (required, non-empty) of `{date, title, text?, tone?}`. `date` is a string (ISO dates are formatted, anything else shown as given); `tone` is `info` (default) \| `good` \| `warn` \| `bad`.

```json
{"type": "timeline", "items": [{"date": "2026-11-14", "title": "Deploy", "tone": "bad", "text": "Latency rose."}]}
```

### `image`

A screenshot, GIF or diagram. Give exactly one of `src` (one image; `alt` required) or `images` (a gallery: non-empty array of `{src, alt, caption?}`, `alt` required on each; a grid that stacks on narrow screens). `caption` (optional) sits under the block; `width` is `full` (default) \| `wide` \| `narrow`.

`src` is a local file (relative to the spec file's directory, or the working directory when the spec comes from stdin; `~/` works) or an `https://` URL. `artifact render` reads each local file and inlines it as a `data:` URI, so the page stays one file; an `https://` URL is left as is and needs internet when viewed. `http:` and any other scheme are errors. The type comes from the file's bytes, not its name: only png, jpeg, gif and webp are allowed. SVG is rejected (it can carry script). Limits: 8 MB per image, 20 MB of images per spec, and the finished page must fit one artifact revision (25 MB; with base64 growth that caps the images at about 18 MB). A GIF animates on screen and prints its first frame in a PDF. Images shrink to the page width and keep their aspect ratio.

```json
{"type": "image", "title": "Hub", "src": "demo/out/hub.png", "alt": "The agent hub with three sessions", "caption": "After the change", "width": "wide"}
```

### `code`

A code or log listing in the kit's `pre` styling. No syntax highlighting and no CDN. `code` (required string, escaped like all text), `language` (optional string, shown as a small label), `caption` (optional), `line_numbers` (optional boolean; numbers count the listing's own lines, not the source file's, so leave it off for diffs). When `language` is `diff`, lines starting with `+` are coloured with the good token and lines starting with `-` with the bad token (the `+++ ` / `--- ` file headers are left plain); the `+`/`-` characters stay, so it reads in greyscale. In print long lines wrap instead of being clipped, and a block that fits a page is not split.

```json
{"type": "code", "language": "go", "line_numbers": true, "caption": "The cache key", "code": "func key(r, s string) string {\n\treturn r + s\n}"}
```

### `steps`

A numbered procedure or runbook. `items` (required, non-empty) of `{title, text?, code?, language?}`: `title` required, `text` a paragraph, `code` a code block under the step, `language` its label (`diff` colours +/- lines like a `code` block). The numbers are CSS counters, so they survive page breaks in print; a step is not split across pages.

```json
{"type": "steps", "title": "Deploy", "items": [{"title": "Build", "text": "Run the build.", "code": "make build"}, {"title": "Ship"}]}
```

### `checklist`

Action items or next steps. `items` (required, non-empty) of `{text, status?, owner?, due?}`. `status` is `done` \| `todo` (default) \| `blocked` \| `skipped`; each shows a glyph (✓ ○ ✕ –) coloured by meaning, and every status except `todo` also prints its word, so it reads in a greyscale print. `owner` is a string; `due` an ISO date (`YYYY-MM-DD` or an RFC 3339 datetime), shown like other dates.

```json
{"type": "checklist", "items": [{"text": "Rotate keys", "status": "done", "owner": "sam", "due": "2026-12-01"}, {"text": "Write the postmortem"}]}
```

### `facts`

A label/value list for environment details, config or contacts. `items` (required, non-empty) of `{label, value}`: `label` required string, `value` string \| number \| `null` (`null` renders "unknown", like `kpis`); a number is shown exactly as written (no thousands separators, so ports and years stay `8443` and `2026`). Two columns wide, one column at 600px and narrower.

```json
{"type": "facts", "title": "Environment", "items": [{"label": "Region", "value": "eu-west-1"}, {"label": "Replicas", "value": 3}, {"label": "On call", "value": null}]}
```

### `quote`

A client quote or an excerpt from a log or email. `text` (required; line breaks are kept), `attribution` (optional).

```json
{"type": "quote", "text": "It was down for an hour.", "attribution": "Ops lead, 2026-11-24"}
```

### `html`

Escape hatch, discouraged: use it only when no other block fits, and say so in your report. `html` (required): raw HTML inserted as-is, styled by the kit's classes and tokens. No scripts, no inline colours.

```json
{"type": "html", "html": "<p class=\"muted\">Custom <b>markup</b>.</p>"}
```

### `sources`

Footer list. `items` (required, non-empty) of `{label, url?, note?}`; `url` must be `http(s)`. Required on `report` and `dashboard` kinds; every number on the page should trace to an entry.

```json
{"type": "sources", "items": [{"label": "Grafana, checkout dashboard", "url": "https://grafana.example.com/d/x", "note": "1-23 Nov"}]}
```

## Formatters

Fixed `en-US` so every page reads the same: numbers group thousands and show up to 2 decimals (`12,400`, `0.48`); percent up to 1 decimal, rounded toward zero (`34.5%`; see below); currency 2 decimals under 1,000 and none from 1,000 up (`$48.00`, `$1,480`); duration from seconds (`210 ms`, `3.2 s`, `4m 05s`, `2h 05m`, `3d 4h`); dates `Nov 24, 2026` (UTC, no timezone shift). Missing or `null` values show `unknown`.

Percent rounds toward zero, never up, so it never claims a value the data does not reach: `99.86` → `99.8%`, `34.56` → `34.5%`, `-34.56` → `-34.5%` (float noise such as `34.4999999999` still shows `34.5%`). Up to 1 decimal by default; near 0 (under `0.1`) and near 100 (`99.9` to `100.1`) up to 3 decimals are used so a value is never shown as a bound it is not: `99.97` → `99.97%`, `99.999` → `99.999%`, `0.04` → `0.04%`, `-0.06` → `-0.06%`, `100.04` → `100.04%`. Past that the text is `>99.999%` or `<0.001%` (`>100%` just over 100); negatives mirror (`<-99.999%`). Exactly `0` and `100` show as `0%` / `100%`; values over 100 are fine. The same formatter serves KPI values and deltas, table cells, chart tooltips, the chart fallback table, and branded/PDF pages. Numbers and currency keep normal rounding. A chart `unit` that starts with `%` (`%`, `% uptime`) is a percent: tooltips show the number with `%` then the rest of the unit (`99.8% uptime`), and the fallback table formats the series as percent. Duration never rounds up into the next unit: `59.97 s` shows `59.9 s`, `999.6 ms` shows `999 ms`.

## Inlining and the drift guard

Templates carry the kit between marker lines, and `plugin_manifest_test.go` fails if a copy differs from `kit/kit.css` or `kit/kit.js`:

```
/* kit:css:begin */ ... /* kit:css:end */      (inside <style>)
// kit:js:begin ... // kit:js:end               (inside <script>)
```

`agentctl` embeds `kit.css` and `kit.js` from this directory (`kit/embed.go`), so there is still one copy. A rendered page is the same shell as the templates, with the spec JSON escaped (every less-than sign is written as the JSON unicode escape for U+003C) so no string in it can close the script element.

After editing a kit file, refresh every template with `UPDATE_ARTIFACT_KIT=1 go test -run ArtifactKit .`, then run `go test -run Plugin .`. The test also checks that each template's spec is valid JSON with only known block types. Never edit inside the marker regions of a template by hand.
