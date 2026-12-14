package artifactkit

import (
	"fmt"
	"strings"
	"testing"
)

const lintSrc = `{"type":"sources","items":[{"label":"a","url":"https://example.com"}]}`

func repeatBlock(b string, n int) string {
	return strings.TrimSuffix(strings.Repeat(b+",", n), ",")
}

func words(n int) string { return strings.TrimSpace(strings.Repeat("w ", n)) }

func TestLintLevelsAndNewRules(t *testing.T) {
	text := `{"type":"text","text":"x"}`
	chart := `{"type":"chart","chart":"bar","labels":["a","b","c","d","e"],"series":[{"name":"s","values":[1,2,3,4,5]}]}`
	tests := []struct {
		name     string
		spec     string
		validate bool // false for rules whose field the kit does not have yet
		path     string
		level    string
		msg      string
	}{
		{"kind-redundant", `{"shape":"briefing","kind":"report","title":"T","blocks":[` + text + `,` + lintSrc + `]}`, true,
			"kind", LevelHint, "kind is the older name for shape; remove it"},
		{"nothing-leads", `{"shape":"briefing","title":"T","blocks":[` + repeatBlock(text, 9) + `,` + lintSrc + `]}`, true,
			"blocks", LevelHint, "nothing leads; pick a shape and lead with a hero, chart or image"},
		{"callouts-as-hero", `{"shape":"briefing","title":"T","blocks":[{"type":"summary","items":[{"text":"3 open"},{"text":"2 late"}]},` + text + `,` + lintSrc + `]}`, true,
			"blocks[0]", LevelHint, "use a hero block for headline numbers"},
		{"scorecard-long", `{"shape":"scorecard","title":"T","blocks":[` + chart + `,` + repeatBlock(text, 8) + `]}`, true,
			"blocks", LevelHint, "9 blocks; a scorecard is eight at most"},
		{"story-no-prose", `{"shape":"story","title":"T","blocks":[` + chart + `]}`, true,
			"blocks", LevelHint, "a story needs prose; lists alone do not carry an argument"},
		{"span-incomplete", `{"shape":"briefing","title":"T","blocks":[{"type":"text","text":"x","span":"half"},` + text + `,` + lintSrc + `]}`, true,
			"blocks[0]", LevelHint, "this row has an empty column"},
		{"accent-ignored", `{"shape":"briefing","title":"T","theme":{"style":"memo","accent":"teal"},"blocks":[` + text + `,` + lintSrc + `]}`, true,
			"theme.accent", LevelHint, "memo has no accent"},
		{"summary-long-story", `{"shape":"story","title":"T","summary":"` + words(45) + `","blocks":[` + text + `]}`, true,
			"", "", ""},
		{"summary-long-story-hint", `{"shape":"story","title":"T","summary":"` + words(51) + `","blocks":[` + text + `]}`, true,
			"summary", LevelHint, "summary is 51 words; a story's lede is two sentences at most"},
		{"summary-long-briefing", `{"shape":"briefing","title":"T","summary":"` + words(31) + `","blocks":[` + text + `,` + lintSrc + `]}`, true,
			"summary", LevelWarning, "summary is 31 words; keep it to one sentence of 30"},
		{"columns-many-hint", `{"shape":"briefing","title":"T","blocks":[{"type":"table","columns":[` +
			`{"key":"a","label":"a"},{"key":"b","label":"b"},{"key":"c","label":"c"},{"key":"d","label":"d"},{"key":"e","label":"e"},{"key":"f","label":"f"}],"rows":[{"a":"x"}]},` + lintSrc + `]}`, true,
			"blocks[0]", LevelHint, "6 visible columns (max 5 in a report)"},
		{"columns-many-board", `{"shape":"board","title":"T","date":"2026-01-01T00:00:00Z","blocks":[{"type":"table","columns":[` +
			`{"key":"a","label":"a"},{"key":"b","label":"b"},{"key":"c","label":"c"},{"key":"d","label":"d"},{"key":"e","label":"e"},{"key":"f","label":"f"}],"rows":[{"a":"x"}]},` + lintSrc + `]}`, true,
			"", "", ""},
		{"ask-late-inline-decisions", `{"shape":"briefing","title":"T","blocks":[` + text + `,` + text + `,{"type":"list","title":"Needs you","items":[{"text":"x"}]},` +
			`{"type":"decisions","place":"inline","items":[{"text":"Go?","options":["Yes","No"]}]},` + lintSrc + `]}`, false,
			"", "", ""},
		// hero-many counts stat heroes that are not size md, and every statement and figure hero.
		{"hero-many", `{"shape":"briefing","title":"T","blocks":[{"type":"hero","variant":"stat","size":"lg","items":[{"value":1}]},{"type":"hero","variant":"statement","text":"x"},` + lintSrc + `]}`, true,
			"blocks[1]", LevelHint, "one large hero per page"},
		{"pull-long", `{"shape":"briefing","title":"T","blocks":[{"type":"quote","size":"pull","text":"` + words(41) + `"}]}`, false,
			"blocks[0]", LevelHint, "pull quote is 41 words (max 40)"},
		{"span-incomplete-thirds", `{"shape":"briefing","title":"T","blocks":[{"type":"text","text":"x","span":"third"},{"type":"text","text":"x","span":"third"},` + text + `]}`, false,
			"blocks[1]", LevelHint, "this row has an empty column"},
		{"span-complete-thirds", `{"shape":"briefing","title":"T","blocks":[{"type":"text","text":"x","span":"third"},{"type":"text","text":"x","span":"two_thirds"}]}`, false,
			"", "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.validate {
				if errs := Validate([]byte(tc.spec)); errs != nil {
					t.Fatalf("spec must be valid: %v", errs)
				}
			}
			got := Lint([]byte(tc.spec))
			if tc.path == "" {
				if len(got) != 0 {
					t.Errorf("got %+v, want none", got)
				}
				return
			}
			want := Warning{Path: tc.path, Message: tc.msg, Level: tc.level}
			if len(got) != 1 || got[0] != want {
				t.Errorf("got %+v, want %+v", got, want)
			}
		})
	}
}

func TestLintLevelsOfExistingRules(t *testing.T) {
	for rule, level := range map[string]string{
		"summary-long": LevelWarning, "scope-long": LevelWarning, "callout-long": LevelHint, "callout-count": LevelHint,
		"cell-long": LevelWarning, "columns-many": LevelHint, "list-long": LevelWarning, "title-numbered": LevelWarning,
		"dashboard-date": LevelWarning, "dashboard-delta": LevelWarning, "client-no-brand": LevelWarning,
		"chart-small": LevelWarning, "ask-late": LevelWarning,
	} {
		t.Run(rule, func(t *testing.T) {
			got := Lint(lintFixture(t, rule))
			if len(got) != 1 || got[0].Level != level {
				t.Errorf("got %+v, want one %s", got, level)
			}
		})
	}
}

func TestLintSpanRuns(t *testing.T) {
	tests := []struct {
		spans []string
		want  int
	}{
		{[]string{"half", "half"}, 0},
		{[]string{"half"}, 1},
		{[]string{"half", "half", "half"}, 1},
		{[]string{"third", "third", "third"}, 0},
		{[]string{"third", "two_thirds"}, 0},
		{[]string{"two_thirds", "two_thirds"}, 2},
		{[]string{"half", "", "half"}, 2},
		{[]string{"third", "third"}, 1},
	}
	for _, tc := range tests {
		t.Run(fmt.Sprint(tc.spans), func(t *testing.T) {
			var blocks []any
			for _, s := range tc.spans {
				b := map[string]any{"type": "text"}
				if s != "" {
					b["span"] = s
				}
				blocks = append(blocks, b)
			}
			n := 0
			lintSpans(blocks, func(string, string, ...any) { n++ })
			if n != tc.want {
				t.Errorf("hints = %d, want %d", n, tc.want)
			}
		})
	}
}
