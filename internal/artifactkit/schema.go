package artifactkit

import "slices"

// The schema mirrors kit.js SCHEMA and plugin/skills/artifacts/kit/SPEC.md.
// A change to one needs the same change in the others; the shared fixtures in
// kit/testdata keep them honest.

type ftype int

const (
	tStr      ftype = iota // string; non-empty when required
	tStrNum                // string or number
	tNum                   // number
	tBool                  // boolean
	tEnum                  // one of enum
	tCur                   // 3-letter ISO currency code
	tURL                   // http(s) URL
	tStrs                  // array of strings
	tNums                  // array of numbers or null
	tRows                  // array of objects of scalar cells
	tArr                   // array of objects described by of
	tISODate               // YYYY-MM-DD or an RFC 3339 datetime
	tImgSrc                // image source: local path, https:// URL or data:image URI
	tObj                   // object described by of
	tMap                   // object whose every value is an object described by of
	tPosInt                // positive integer
	tDateTime              // RFC 3339 datetime (a date alone is not enough)
	tStale                 // staleness window: a positive integer and h or d (36h, 7d)
	tCells                 // array of matrix cells: inline string, null, or {text, lead?, tone?}
)

type field struct {
	name string
	t    ftype
	req  bool
	nul  bool // null means "unknown" and is allowed
	enum []string
	of   []field
	// emptyOK lets a required array be empty (a list block's items).
	emptyOK bool
	// inline marks a string that supports **bold**, `code` and [label](url).
	inline bool
	// reqWith names the sibling that makes this field required (checked in
	// postBlock, not by checkField); the reference shows it.
	reqWith string
	// max is the longest string allowed, in characters (0 = no limit).
	max int
	// star marks the field required in the reference although checkField does not
	// enforce it (shape or the older kind must be present; Validate checks).
	star bool
	// note is a short remark the one-line reference prints after the type.
	note string
	// hide leaves the field out of the generated reference: render writes it, authors never do.
	hide bool
}

var (
	heroVariants = []string{"stat", "statement", "figure"}
	tones        = []string{"info", "good", "warn", "bad"}
	badgeTones   = []string{"good", "warn", "bad", "info", "neutral"}
	toggleModes  = []string{"only", "include"}
	colTypes     = []string{"number", "percent", "currency", "duration", "date", "datetime", "text", "status", "boolean", "badges", "tags", "link"}
	imageWidths  = []string{"full", "wide", "narrow", "breakout"}
	checkStates  = []string{"done", "todo", "blocked", "skipped", "decided"}
	kinds        = []string{"report", "dashboard", "comparison", "diagram"}
	shapes       = []string{"briefing", "story", "scorecard", "comparison", "board", "timeline", "gallery"}
	chartTypes   = []string{"line", "area", "bar", "stacked_bar", "doughnut", "scatter", "bars"}
	levels       = []string{"low", "medium", "high"}
	spans        = []string{"full", "half", "third", "two_thirds"}
	themeStyles  = []string{"quiet", "editorial", "technical", "poster", "memo"}
	themeHeaders = []string{"standard", "compact", "masthead", "band", "memo"}
	themeAccents = []string{"blue", "teal", "violet", "orange", "pink", "slate"}

	decisionPlaces = []string{"top", "inline", "end"}
	decisionStates = []string{"open", "decided"}

	findingSeverities = []string{"critical", "high", "medium", "low", "info"}
)

var topSchema = []field{
	{name: "shape", t: tEnum, enum: shapes, star: true},
	{name: "kind", t: tEnum, enum: kinds, note: "old name of shape"},
	{name: "title", t: tStr, req: true},
	{name: "summary", t: tStr},
	{name: "date", t: tISODate},
	{name: "author", t: tStr},
	{name: "scope", t: tStr},
	{name: "to", t: tStr, max: 80},
	{name: "brand", t: tStr},
	{name: "client", t: tStr},
	{name: "label", t: tStr, max: 40},
	{name: "status", t: tObj, of: []field{
		{name: "text", t: tStr, req: true, max: 40}, {name: "tone", t: tEnum, enum: badgeTones}}},
	{name: "stale_after", t: tStale},
	{name: "compare", t: tEnum, enum: []string{"previous"}},
	{name: "toc", t: tEnum, enum: []string{"auto", "on", "off"}},
	{name: "theme", t: tObj, of: []field{
		{name: "style", t: tEnum, enum: themeStyles},
		{name: "accent", t: tEnum, enum: themeAccents},
		{name: "density", t: tEnum, enum: []string{"comfortable", "compact"}},
		{name: "width", t: tEnum, enum: []string{"prose", "standard", "wide"}},
		{name: "header", t: tEnum, enum: themeHeaders}}},
	{name: "_meta", t: tObj, hide: true, of: metaSchema},
	{name: "blocks", t: tArr, req: true},
}

// metaSchema is the reserved _meta object. Only `render` writes it; the
// validator accepts it so a re-rendered page still validates in the browser.
var metaSchema = []field{
	{name: "rev", t: tPosInt},
	{name: "note", t: tStr},
	{name: "published", t: tDateTime},
	{name: "compare", t: tObj, of: []field{{name: "rev", t: tPosInt}, {name: "date", t: tISODate}}},
	{name: "sparks", t: tStrs},
	{name: "tables", t: tMap, of: []field{
		{name: "new", t: tStrs}, {name: "changed", t: tStrs}, {name: "gone", t: tNum}}},
}

// blockOrder is the closed set of block types, in SPEC.md order.
var blockOrder = []string{"hero", "summary", "decisions", "list", "kpis", "before_after", "progress", "chart", "table", "text", "note", "mermaid", "comparison", "timeline", "image", "code", "steps", "checklist", "findings", "risks", "facts", "quote", "html", "section", "sources"}

var blockSchemas = map[string][]field{
	// A hero is one thing that leads the page: it takes span and break_before but no title, collapsed, tab or count.
	// Which fields apply depends on variant (postHero).
	"hero": {
		{name: "variant", t: tEnum, req: true, enum: heroVariants},
		{name: "label", t: tStr},
		{name: "items", t: tArr, of: []field{
			{name: "label", t: tStr},
			{name: "value", t: tStrNum, req: true, nul: true},
			{name: "unit", t: tStr, max: 12},
			{name: "format", t: tEnum, enum: []string{"number", "percent", "currency", "duration", "text"}},
			{name: "currency", t: tCur},
			{name: "delta", t: tStrNum},
			{name: "trend", t: tEnum, enum: []string{"good", "bad", "neutral"}},
			{name: "better", t: tEnum, enum: []string{"lower", "higher"}},
			{name: "tone", t: tEnum, enum: tones},
			{name: "spark", t: tNums}}},
		{name: "note", t: tStr, inline: true},
		{name: "size", t: tEnum, enum: []string{"lg", "md"}},
		{name: "text", t: tStr, inline: true},
		{name: "src", t: tImgSrc}, {name: "alt", t: tStr}, {name: "caption", t: tStr},
	},
	"summary": {
		{name: "title", t: tStr},
		{name: "items", t: tArr, req: true, of: []field{
			{name: "tone", t: tEnum, enum: tones}, {name: "title", t: tStr}, {name: "text", t: tStr, req: true, inline: true}}},
	},
	"decisions": {
		{name: "title", t: tStr},
		{name: "place", t: tEnum, enum: decisionPlaces},
		{name: "items", t: tArr, req: true, of: []field{
			{name: "text", t: tStr, req: true, inline: true}, {name: "detail", t: tStr, inline: true},
			{name: "owner", t: tStr}, {name: "due", t: tISODate},
			{name: "options", t: tStrs}, {name: "recommended", t: tStr},
			{name: "status", t: tEnum, enum: decisionStates}, {name: "answer", t: tStr}}},
	},
	"list": {
		{name: "title", t: tStr},
		{name: "limit", t: tPosInt},
		{name: "items", t: tArr, req: true, emptyOK: true, of: []field{
			{name: "text", t: tStr, req: true, inline: true}, {name: "note", t: tStr, inline: true}, {name: "tone", t: tEnum, enum: tones},
			{name: "group", t: tStr}}},
		{name: "empty", t: tStr},
	},
	"kpis": {
		{name: "title", t: tStr},
		{name: "items", t: tArr, req: true, of: []field{
			{name: "label", t: tStr, req: true},
			{name: "value", t: tStrNum, req: true, nul: true},
			{name: "url", t: tURL},
			{name: "format", t: tEnum, enum: []string{"number", "percent", "currency", "duration", "text"}},
			{name: "currency", t: tCur},
			{name: "delta", t: tStrNum},
			{name: "trend", t: tEnum, enum: []string{"good", "bad", "neutral"}},
			{name: "better", t: tEnum, enum: []string{"lower", "higher"}},
			{name: "tone", t: tEnum, enum: tones},
			{name: "note", t: tStr},
			{name: "spark", t: tNums},
			{name: "breakdown", t: tArr, of: []field{
				{name: "label", t: tStr, req: true}, {name: "value", t: tStrNum, req: true, nul: true}}},
		}},
	},
	"before_after": {
		{name: "title", t: tStr},
		{name: "before_label", t: tStr}, {name: "after_label", t: tStr},
		{name: "items", t: tArr, req: true, of: []field{
			{name: "label", t: tStr, req: true},
			{name: "before", t: tStrNum, req: true, nul: true},
			{name: "after", t: tStrNum, req: true, nul: true},
			{name: "format", t: tEnum, enum: []string{"number", "percent", "currency", "duration", "text"}},
			{name: "currency", t: tCur},
			{name: "better", t: tEnum, enum: []string{"lower", "higher"}},
			{name: "note", t: tStr}}},
	},
	"progress": {
		{name: "title", t: tStr},
		{name: "items", t: tArr, req: true, of: []field{
			{name: "label", t: tStr, req: true}, {name: "value", t: tNum, req: true},
			{name: "max", t: tNum}, {name: "format", t: tEnum, enum: []string{"number", "currency", "duration"}},
			{name: "currency", t: tCur}, {name: "tone", t: tEnum, enum: tones}, {name: "note", t: tStr}}},
	},
	"chart": {
		{name: "title", t: tStr},
		{name: "chart", t: tEnum, req: true, enum: chartTypes},
		{name: "labels", t: tStrs},
		{name: "series", t: tArr, req: true, of: []field{
			{name: "name", t: tStr, req: true}, {name: "values", t: tNums, req: true}, {name: "x", t: tNums}}},
		{name: "unit", t: tStr}, {name: "x_label", t: tStr}, {name: "y_label", t: tStr}, {name: "note", t: tStr},
		{name: "excluded", t: tStrs},
		{name: "horizontal", t: tBool}, {name: "x_axis", t: tEnum, enum: []string{"date"}},
		{name: "values", t: tBool},
		{name: "format", t: tEnum, enum: []string{"number", "currency", "percent", "duration"}}, {name: "currency", t: tCur},
	},
	"table": {
		{name: "title", t: tStr},
		{name: "columns", t: tArr, req: true, of: []field{
			{name: "key", t: tStr, req: true}, {name: "label", t: tStr, req: true},
			{name: "type", t: tEnum, enum: colTypes}, {name: "currency", t: tCur}, {name: "hidden", t: tBool}, {name: "relative", t: tBool},
			{name: "empty", t: tStr}, {name: "tone_after", t: tNum}, {name: "primary", t: tBool}}},
		{name: "rows", t: tRows, req: true},
		{name: "layout", t: tEnum, enum: []string{"auto", "table", "cards"}},
		{name: "totals", t: tStrs}, {name: "totals_label", t: tStr},
		{name: "sortable", t: tBool},
		{name: "sort_by", t: tStr},
		{name: "sort_dir", t: tEnum, enum: []string{"asc", "desc"}},
		{name: "note", t: tStr},
		{name: "filters", t: tStrs}, {name: "search", t: tBool},
		{name: "toggles", t: tArr, of: []field{
			{name: "label", t: tStr, req: true}, {name: "column", t: tStr, req: true},
			{name: "default", t: tBool}, {name: "mode", t: tEnum, enum: toggleModes}}},
		{name: "row_tone", t: tStr},
		{name: "row_key", t: tStr},
	},
	// A section is a heading that groups the blocks after it, so it takes none of the layout fields.
	"section": {
		{name: "title", t: tStr, req: true},
		{name: "text", t: tStr, inline: true},
		{name: "numbered", t: tBool},
	},
	"text": {{name: "title", t: tStr}, {name: "text", t: tStr, req: true, inline: true}},
	"note": {{name: "title", t: tStr}, {name: "text", t: tStr, req: true, inline: true}, {name: "tone", t: tEnum, enum: tones}},
	"mermaid": {
		{name: "title", t: tStr}, {name: "source", t: tStr, req: true}, {name: "caption", t: tStr},
		{name: "width", t: tEnum, enum: []string{"normal", "breakout"}}},
	"comparison": {
		{name: "title", t: tStr},
		{name: "options", t: tArr, req: true, of: []field{
			{name: "name", t: tStr, req: true}, {name: "description", t: tStr},
			{name: "pros", t: tStrs}, {name: "cons", t: tStrs},
			{name: "effort", t: tStr}, {name: "recommended", t: tBool}}},
		{name: "criteria", t: tArr, of: []field{
			{name: "label", t: tStr, req: true, max: 40}, {name: "values", t: tCells, req: true}}},
		{name: "recommendation", t: tStr, inline: true},
	},
	"timeline": {
		{name: "title", t: tStr},
		{name: "items", t: tArr, req: true, of: []field{
			{name: "date", t: tStr, req: true}, {name: "title", t: tStr, req: true},
			{name: "text", t: tStr, inline: true}, {name: "tone", t: tEnum, enum: tones},
			{name: "phase", t: tStr, max: 40}, {name: "state", t: tEnum, enum: []string{"done", "now", "planned"}}}},
	},
	"image": {
		{name: "title", t: tStr},
		{name: "src", t: tImgSrc}, {name: "alt", t: tStr, reqWith: "src"},
		{name: "images", t: tArr, of: []field{
			{name: "src", t: tImgSrc, req: true}, {name: "alt", t: tStr, req: true}, {name: "caption", t: tStr}}},
		{name: "caption", t: tStr},
		{name: "width", t: tEnum, enum: imageWidths},
	},
	"code": {
		{name: "title", t: tStr},
		{name: "code", t: tStr, req: true}, {name: "language", t: tStr}, {name: "caption", t: tStr},
		{name: "line_numbers", t: tBool},
	},
	"steps": {
		{name: "title", t: tStr},
		{name: "items", t: tArr, req: true, of: []field{
			{name: "title", t: tStr, req: true}, {name: "text", t: tStr, inline: true}, {name: "code", t: tStr}, {name: "language", t: tStr}}},
	},
	"checklist": {
		{name: "title", t: tStr},
		{name: "items", t: tArr, req: true, of: []field{
			{name: "text", t: tStr, req: true, inline: true}, {name: "status", t: tEnum, enum: checkStates},
			{name: "owner", t: tStr}, {name: "due", t: tISODate}}},
	},
	"findings": {
		{name: "title", t: tStr},
		{name: "limit", t: tPosInt},
		{name: "items", t: tArr, req: true, of: []field{
			{name: "title", t: tStr, req: true}, {name: "severity", t: tEnum, req: true, enum: findingSeverities},
			{name: "detail", t: tStr, inline: true}, {name: "fix", t: tStr, inline: true},
			{name: "ref", t: tStr, inline: true}, {name: "status", t: tStr}}},
	},
	"risks": {
		{name: "title", t: tStr},
		{name: "sort", t: tEnum, enum: []string{"severity", "none"}},
		{name: "items", t: tArr, req: true, of: []field{
			{name: "risk", t: tStr, req: true}, {name: "likelihood", t: tEnum, req: true, enum: levels},
			{name: "impact", t: tEnum, req: true, enum: levels}, {name: "owner", t: tStr},
			{name: "mitigation", t: tStr}, {name: "status", t: tStr}}},
	},
	"facts": {
		{name: "title", t: tStr},
		{name: "items", t: tArr, req: true, of: []field{
			{name: "label", t: tStr, req: true}, {name: "value", t: tStrNum, req: true, nul: true}}},
	},
	"quote": {{name: "title", t: tStr}, {name: "text", t: tStr, req: true}, {name: "attribution", t: tStr},
		{name: "size", t: tEnum, enum: []string{"normal", "pull"}}},
	"html":  {{name: "title", t: tStr}, {name: "html", t: tStr, req: true}},
	"sources": {
		{name: "title", t: tStr},
		{name: "items", t: tArr, req: true, of: []field{
			{name: "label", t: tStr, req: true}, {name: "url", t: tURL}, {name: "note", t: tStr}}},
	},
}

// commonFields are accepted on every block: span places it beside a
// neighbour, collapsed folds it under its title.
var commonFields = []field{
	{name: "span", t: tEnum, enum: spans},
	{name: "collapsed", t: tBool},
	{name: "tab", t: tStr},
}

// emphasisField is the weight a block asks for; decisions, section, hero and
// sources do not take it.
var emphasisField = field{name: "emphasis", t: tEnum, enum: []string{"strong", "quiet"}}

// countTypes are the blocks that can show a "(N)" after their title.
var countTypes = []string{"list", "summary", "checklist", "table", "findings"}

func init() {
	for typ, fs := range blockSchemas {
		if typ == "hero" {
			fs = append(fs[:len(fs):len(fs)], field{name: "span", t: tEnum, enum: spans})
		} else if typ != "decisions" && typ != "section" { // decisions is hoisted and section is a heading: no span, collapsed or tab
			fs = append(fs[:len(fs):len(fs)], commonFields...)
		}
		if !slices.Contains([]string{"hero", "decisions", "section", "sources"}, typ) {
			fs = append(fs[:len(fs):len(fs)], emphasisField)
		}
		fs = append(fs[:len(fs):len(fs)], field{name: "break_before", t: tBool}) // every block, a section included
		if slices.Contains(countTypes, typ) {
			fs = append(fs, field{name: "count", t: tBool})
		}
		blockSchemas[typ] = fs
	}
}
