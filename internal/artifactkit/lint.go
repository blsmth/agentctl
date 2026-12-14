package artifactkit

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Warning is one lint finding: a JSON path into the spec and what to change.
// Lint never blocks a render; it only advises. A warning is a rule the page
// should follow; a hint is a nudge toward a better design that a page can
// reasonably ignore.
type Warning struct {
	Path    string `json:"path"`
	Message string `json:"message"`
	// Level is LevelWarning or LevelHint.
	Level string `json:"level"`
}

// Lint levels.
const (
	LevelWarning = "warning"
	LevelHint    = "hint"
)

func (w Warning) String() string { return w.Path + ": " + w.Message }

var (
	inlineLink        = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	numberedTitle     = regexp.MustCompile(`^\d+[.)]\s`)
	askListTitle      = regexp.MustCompile(`(?i)needs you|decision|blocked on`)
	lintCellWords     = 20
	lintSumWords      = 30
	lintPullWords     = 40
	lintStorySumWords = 50
	lintScopeWords    = 12
	lintCallWords     = 25
)

// wordCount counts whitespace-separated words after removing inline markers
// (`**`, backticks, and [label](url) reduced to label).
func wordCount(s string) int {
	s = inlineLink.ReplaceAllString(s, "$1")
	s = strings.NewReplacer("**", "", "`", "").Replace(s)
	return len(strings.Fields(s))
}

// Lint returns advisory warnings for a spec, using the spec's own brand.
func Lint(data []byte) []Warning { return LintWithBrand(data, "") }

// LintWithBrand is Lint when a --brand flag overrides the spec's brand.
// It walks the raw decoded spec, never fails and returns nil for input that is
// not a JSON object (Validate reports that).
func LintWithBrand(data []byte, brandOverride string) []Warning {
	var spec map[string]any
	if json.Unmarshal(data, &spec) != nil {
		return nil
	}
	var out []Warning
	emit := func(level, path, format string, args ...any) {
		out = append(out, Warning{Path: path, Message: fmt.Sprintf(format, args...), Level: level})
	}
	add := func(path, format string, args ...any) { emit(LevelWarning, path, format, args...) }
	hint := func(path, format string, args ...any) { emit(LevelHint, path, format, args...) }
	str := func(m map[string]any, k string) string {
		s, _ := m[k].(string)
		return s
	}
	shape := ResolveShape(spec)
	tableShape := slices.Contains([]string{"briefing", "story", "scorecard", "comparison", "timeline"}, shape)

	if k := str(spec, "kind"); k != "" && str(spec, "shape") != "" && kindShape[k] == shape {
		hint("kind", "kind is the older name for shape; remove it")
	}
	n := wordCount(str(spec, "summary"))
	if slices.Contains([]string{"story", "timeline", "gallery"}, shape) {
		if n > lintStorySumWords {
			hint("summary", "summary is %d words; a story's lede is two sentences at most", n)
		}
	} else if n > lintSumWords {
		add("summary", "summary is %d words; keep it to one sentence of 30", n)
	}
	if n := wordCount(str(spec, "scope")); n > lintScopeWords {
		add("scope", "scope is %d words (max 12); move method detail to a collapsed block", n)
	}
	if str(spec, "client") != "" && str(spec, "brand") == "" && brandOverride == "" {
		add("client", "client without brand")
	}
	if shape == "board" {
		if d := str(spec, "date"); d == "" || !strings.Contains(d, "T") {
			add("date", "a dashboard needs a datetime date")
		}
	}
	if th, _ := spec["theme"].(map[string]any); th != nil && str(th, "style") == "memo" && th["accent"] != nil {
		hint("theme.accent", "memo has no accent")
	}

	blocks, _ := spec["blocks"].([]any)
	hasDecisions, hasText, anySpan, leads := false, false, false, false
	firstKPIs := -1
	anyDelta := false
	largeHeroes := 0
	for i, b := range blocks {
		m, _ := b.(map[string]any)
		if m["span"] != nil {
			anySpan = true
		}
		switch typ := str(m, "type"); typ {
		case "decisions":
			hasDecisions = true
		case "text":
			hasText = true
		case "chart", "image", "mermaid":
			leads = true
		case "hero":
			leads = true
			if str(m, "size") != "md" { // lg is the default; a statement and a figure are always large
				largeHeroes++
				if largeHeroes == 2 {
					hint(fmt.Sprintf("blocks[%d]", i), "one large hero per page")
				}
			}
		case "kpis":
			if firstKPIs < 0 {
				firstKPIs = i
			}
			items, _ := m["items"].([]any)
			for _, it := range items {
				if im, ok := it.(map[string]any); ok && im["delta"] != nil {
					anyDelta = true
				}
			}
		}
	}
	if len(blocks) > 8 && !anySpan && !leads {
		hint("blocks", "nothing leads; pick a shape and lead with a hero, chart or image")
	}
	if shape == "scorecard" && len(blocks) > 8 {
		hint("blocks", "%d blocks; a scorecard is eight at most", len(blocks))
	}
	if shape == "story" && !hasText {
		hint("blocks", "a story needs prose; lists alone do not carry an argument")
	}
	lintSpans(blocks, hint)

	for i, b := range blocks {
		m, ok := b.(map[string]any)
		if !ok {
			continue
		}
		p := fmt.Sprintf("blocks[%d]", i)
		typ := str(m, "type")
		if t := str(m, "title"); numberedTitle.MatchString(t) {
			add(p+".title", "do not number titles by hand; use section blocks")
		}
		items, _ := m["items"].([]any)
		switch typ {
		case "summary":
			if len(items) > 4 {
				hint(p, "%d callouts (max 4)", len(items))
			}
			for j, it := range items {
				im, _ := it.(map[string]any)
				if n := wordCount(str(im, "text")); n > lintCallWords {
					hint(fmt.Sprintf("%s.items[%d].text", p, j), "callout is %d words (max 25); put the explanation in a text block", n)
				}
			}
			if i == 0 && len(items) > 0 && allShortCallouts(items) {
				hint(p, "use a hero block for headline numbers")
			}
		case "quote":
			if str(m, "size") == "pull" {
				if n := wordCount(str(m, "text")); n > lintPullWords {
					hint(p, "pull quote is %d words (max 40)", n)
				}
			}
		case "list":
			_, hasLimit := m["limit"]
			if collapsed, _ := m["collapsed"].(bool); len(items) > 12 && !collapsed && !hasLimit {
				add(p, "%d items; set limit or collapsed", len(items))
			}
			if askListTitle.MatchString(str(m, "title")) && i >= 2 && !hasDecisions {
				add(p, "put the ask first")
			}
		case "chart":
			series, _ := m["series"].([]any)
			switch str(m, "chart") {
			case "line", "area", "bar":
				if len(series) == 1 {
					s, _ := series[0].(map[string]any)
					if vals, _ := s["values"].([]any); len(vals) < 5 {
						add(p, "%d points; use kpis or a table column", len(vals))
					}
				}
			}
		case "table":
			if tableShape {
				lintTable(m, p, add, hint)
			}
		}
	}
	if shape == "board" && firstKPIs >= 0 && !anyDelta && str(spec, "compare") == "" {
		add(fmt.Sprintf("blocks[%d]", firstKPIs), "no KPI shows a change; set delta or compare: \"previous\"")
	}
	return out
}

// allShortCallouts reports whether every callout text is 6 words or fewer.
func allShortCallouts(items []any) bool {
	for _, it := range items {
		im, _ := it.(map[string]any)
		t, _ := im["text"].(string)
		if wordCount(t) > 6 {
			return false
		}
	}
	return true
}

// spanWidth is a block's width in twelfths of a row, or 0 when it is not part
// of a multi-column run. third and two_thirds are inert until the kit has them.
func spanWidth(m map[string]any) int {
	switch s, _ := m["span"].(string); s {
	case "half":
		return 6
	case "third":
		return 4
	case "two_thirds":
		return 8
	}
	return 0
}

// lintSpans hints at a run of spanned blocks whose last row has an empty
// column. Rows fill left to right and wrap when the next block does not fit.
func lintSpans(blocks []any, hint func(path, format string, args ...any)) {
	row, last := 0, 0
	flush := func() {
		if row != 0 && row != 12 {
			hint(fmt.Sprintf("blocks[%d]", last), "this row has an empty column")
		}
		row = 0
	}
	for i, b := range blocks {
		m, _ := b.(map[string]any)
		w := spanWidth(m)
		if w == 0 {
			flush()
			continue
		}
		if row+w > 12 {
			flush()
		}
		row += w
		last = i
		if row == 12 {
			row = 0
		}
	}
	flush()
}

// lintTable checks a report table's column count and long string cells.
func lintTable(m map[string]any, p string, add, hint func(path, format string, args ...any)) {
	cols, _ := m["columns"].([]any)
	visible := 0
	var keys []string
	for _, c := range cols {
		cm, _ := c.(map[string]any)
		if h, _ := cm["hidden"].(bool); !h {
			visible++
		}
		k, _ := cm["key"].(string)
		keys = append(keys, k)
	}
	if visible > 5 {
		hint(p, "%d visible columns (max 5 in a report)", visible)
	}
	rows, _ := m["rows"].([]any)
	for _, k := range keys {
		first, firstWords, more := -1, 0, 0
		for r, row := range rows {
			rm, _ := row.(map[string]any)
			s, ok := rm[k].(string)
			if !ok {
				continue
			}
			if n := wordCount(s); n > lintCellWords {
				if first < 0 {
					first, firstWords = r, n
				} else {
					more++
				}
			}
		}
		if first < 0 {
			continue
		}
		msg := fmt.Sprintf("%d words in a table cell (max 20); use a findings, risks or list block", firstWords)
		if more > 0 {
			msg += fmt.Sprintf(" and %d more in this column", more)
		}
		add(fmt.Sprintf("%s.rows[%d].%s", p, first, k), "%s", msg)
	}
}
