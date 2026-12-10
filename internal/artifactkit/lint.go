package artifactkit

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Warning is one lint finding: a JSON path into the spec and what to change.
// Lint never blocks a render; it only advises.
type Warning struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

func (w Warning) String() string { return w.Path + ": " + w.Message }

var (
	inlineLink     = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	numberedTitle  = regexp.MustCompile(`^\d+[.)]\s`)
	askListTitle   = regexp.MustCompile(`(?i)needs you|decision|blocked on`)
	lintCellWords  = 20
	lintSumWords   = 30
	lintScopeWords = 12
	lintCallWords  = 25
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
	add := func(path, format string, args ...any) {
		out = append(out, Warning{Path: path, Message: fmt.Sprintf(format, args...)})
	}
	str := func(m map[string]any, k string) string {
		s, _ := m[k].(string)
		return s
	}
	kind := str(spec, "kind")

	if n := wordCount(str(spec, "summary")); n > lintSumWords {
		add("summary", "summary is %d words; keep it to one sentence of 30", n)
	}
	if n := wordCount(str(spec, "scope")); n > lintScopeWords {
		add("scope", "scope is %d words (max 12); move method detail to a collapsed block", n)
	}
	if str(spec, "client") != "" && str(spec, "brand") == "" && brandOverride == "" {
		add("client", "client without brand")
	}
	if kind == "dashboard" {
		if d := str(spec, "date"); d == "" || !strings.Contains(d, "T") {
			add("date", "a dashboard needs a datetime date")
		}
	}

	blocks, _ := spec["blocks"].([]any)
	hasDecisions := false
	firstKPIs := -1
	anyDelta := false
	for i, b := range blocks {
		m, _ := b.(map[string]any)
		switch str(m, "type") {
		case "decisions":
			hasDecisions = true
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
				add(p, "%d callouts (max 4)", len(items))
			}
			for j, it := range items {
				im, _ := it.(map[string]any)
				if n := wordCount(str(im, "text")); n > lintCallWords {
					add(fmt.Sprintf("%s.items[%d].text", p, j), "callout is %d words (max 25); put the explanation in a text block", n)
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
			if kind == "report" {
				lintTable(m, p, add)
			}
		}
	}
	if kind == "dashboard" && firstKPIs >= 0 && !anyDelta && str(spec, "compare") == "" {
		add(fmt.Sprintf("blocks[%d]", firstKPIs), "no KPI shows a change; set delta or compare: \"previous\"")
	}
	return out
}

// lintTable checks a report table's column count and long string cells.
func lintTable(m map[string]any, p string, add func(path, format string, args ...any)) {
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
		add(p, "%d visible columns (max 5 in a report)", visible)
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
