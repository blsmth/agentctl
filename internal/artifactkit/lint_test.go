package artifactkit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func lintFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "lint", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestLintRules(t *testing.T) {
	tests := []struct{ rule, path, msg string }{
		{"summary-long", "summary", "summary is 31 words; keep it to one sentence of 30"},
		{"scope-long", "scope", "scope is 13 words (max 12); move method detail to a collapsed block"},
		{"callout-long", "blocks[0].items[0].text", "callout is 26 words (max 25); put the explanation in a text block"},
		{"callout-count", "blocks[0]", "5 callouts (max 4)"},
		{"cell-long", "blocks[0].rows[0].a", "21 words in a table cell (max 20); use a findings, risks or list block and 2 more in this column"},
		{"columns-many", "blocks[0]", "6 visible columns (max 5 in a report)"},
		{"list-long", "blocks[0]", "13 items; set limit or collapsed"},
		{"title-numbered", "blocks[0].title", "do not number titles by hand; use section blocks"},
		{"dashboard-date", "date", "a dashboard needs a datetime date"},
		{"dashboard-delta", "blocks[0]", `no KPI shows a change; set delta or compare: "previous"`},
		{"client-no-brand", "client", "client without brand"},
		{"chart-small", "blocks[0]", "3 points; use kpis or a table column"},
		{"ask-late", "blocks[2]", "put the ask first"},
		{"hero-many", "blocks[1]", "one large hero per page"},
		{"pull-long", "blocks[0]", "pull quote is 45 words (max 40)"},
	}
	for _, tc := range tests {
		t.Run(tc.rule, func(t *testing.T) {
			data := lintFixture(t, tc.rule)
			if errs := Validate(data); errs != nil {
				t.Fatalf("fixture must be valid: %v", errs)
			}
			got := Lint(data)
			if len(got) != 1 || got[0].Path != tc.path || got[0].Message != tc.msg {
				t.Errorf("got %+v, want %s: %s", got, tc.path, tc.msg)
			}
		})
	}
}

func TestLintClean(t *testing.T) {
	data := lintFixture(t, "clean")
	if errs := Validate(data); errs != nil {
		t.Fatal(errs)
	}
	if got := Lint(data); len(got) != 0 {
		t.Errorf("warnings = %+v", got)
	}
}

func TestLintBrandOverrideSilencesClientNoBrand(t *testing.T) {
	if got := LintWithBrand(lintFixture(t, "client-no-brand"), "acme"); len(got) != 0 {
		t.Errorf("warnings = %+v", got)
	}
}

func TestLintWordCountStripsMarkers(t *testing.T) {
	if n := wordCount("**bold** `code` [two words](https://example.com/a?b=c d) end"); n != 5 {
		t.Errorf("wordCount = %d, want 5", n)
	}
}

func TestLintIgnoresGarbage(t *testing.T) {
	for _, in := range []string{"", "[]", "{", `{"blocks":[1,null,"x"]}`} {
		if got := Lint([]byte(in)); len(got) != 0 {
			t.Errorf("Lint(%q) = %+v", in, got)
		}
	}
}

func TestKitExamplesLintClean(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(kitDir, "examples", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no examples: %v", err)
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			data, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			var s []string
			for _, w := range Lint(data) {
				s = append(s, w.Level+" "+w.String())
			}
			if len(s) != 0 {
				t.Errorf("example warns: %s", strings.Join(s, "; "))
			}
		})
	}
}

func TestLintAskLateSatisfiedByDecisionsBlock(t *testing.T) {
	// The decisions block is hoisted under the header, so a "Needs you" list
	// further down is not a late ask.
	data := []byte(`{"kind":"report","title":"T","blocks":[
		{"type":"text","text":"x"},{"type":"text","text":"x"},
		{"type":"list","title":"Needs you","items":[{"text":"x"}]},
		{"type":"decisions","items":[{"text":"Go?","options":["Yes","No"]}]},
		{"type":"sources","items":[{"label":"a","url":"https://example.com"}]}]}`)
	if errs := Validate(data); errs != nil {
		t.Fatal(errs)
	}
	if got := Lint(data); len(got) != 0 {
		t.Errorf("warnings = %+v", got)
	}
}

func TestLintListLongQuietWithLimit(t *testing.T) {
	items := strings.Repeat(`{"text":"x"},`, 37) + `{"text":"x"}`
	for _, tc := range []struct {
		name, extra string
		want        int
	}{
		{"none", "", 1},
		{"limit", `"limit":8,`, 0},
		{"collapsed", `"title":"L","collapsed":true,`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := []byte(`{"kind":"report","title":"T","blocks":[{"type":"list",` + tc.extra + `"items":[` + items + `]},{"type":"sources","items":[{"label":"log"}]}]}`)
			if errs := Validate(data); errs != nil {
				t.Fatal(errs)
			}
			if got := Lint(data); len(got) != tc.want {
				t.Errorf("warnings = %+v, want %d", got, tc.want)
			}
		})
	}
}

// TestLintSpanRows: a third or two_thirds run that leaves a column empty gets
// the span-incomplete hint on its last block; a full row gets nothing.
func TestLintSpanRows(t *testing.T) {
	tests := []struct {
		fixture string
		path    string // "" means no finding
	}{
		{"span-incomplete-third", "blocks[0]"},
		{"span-incomplete-thirds", "blocks[1]"},
		{"span-incomplete-two-thirds", "blocks[0]"},
		{"span-complete-thirds", ""},
	}
	for _, tc := range tests {
		t.Run(tc.fixture, func(t *testing.T) {
			data := lintFixture(t, tc.fixture)
			if errs := Validate(data); errs != nil {
				t.Fatalf("fixture must be valid: %v", errs)
			}
			got := Lint(data)
			if tc.path == "" {
				if len(got) != 0 {
					t.Errorf("got %+v, want none", got)
				}
				return
			}
			if len(got) != 1 || got[0].Path != tc.path || got[0].Level != LevelHint || got[0].Message != "this row has an empty column" {
				t.Errorf("got %+v, want hint at %s", got, tc.path)
			}
		})
	}
}
