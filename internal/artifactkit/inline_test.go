package artifactkit

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestInlineLinks(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"plain", nil},
		{"[a](https://x.com) and [b](http://y.com/z)", []string{"https://x.com", "http://y.com/z"}},
		{"[x](javascript:alert(1))", []string{"javascript:alert(1"}},
		{"`[x](javascript:1)`", nil},
		{"**[x](javascript:1)**", nil},
		{"**a `b` c** [k](https://k.com)", []string{"https://k.com"}},
		{"**unclosed [x](https://a.com)", []string{"https://a.com"}},
		{"`unclosed [x](https://a.com)", []string{"https://a.com"}},
		{"[x]( https://a.com )", nil},
		{"[a]\n(b)", nil},
		{"[x]()", []string{""}},
		{"[x](a b)", []string{"a b"}},
		{"[[x](https://a.com)", []string{"https://a.com"}},
	}
	for _, c := range cases {
		if got := inlineLinks(c.in); !slices.Equal(got, c.want) {
			t.Errorf("inlineLinks(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestInlineProblemPathAndMessage(t *testing.T) {
	spec := `{"kind":"comparison","title":"T","blocks":[{"type":"text","text":"ok\n\n- [a](javascript:alert(1))"}]}`
	errs := Validate([]byte(spec))
	if len(errs) != 1 || errs[0].Path != "blocks[0].text" || !strings.Contains(errs[0].Msg, "http(s)") {
		t.Fatalf("errs = %v", errs)
	}
	ok := `{"kind":"comparison","title":"T","blocks":[{"type":"text","text":"[a](https://example.com) **b** ` + "`c`" + `"}]}`
	if errs := Validate([]byte(ok)); errs != nil {
		t.Errorf("valid inline rejected: %v", errs)
	}
}

// TestKitJSInlineEscaping runs the adversarial inline cases (script tags,
// onerror, javascript: urls, nested and unbalanced markers) against kit.js.
func TestKitJSInlineEscaping(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	out, err := exec.Command(node, filepath.Join(kitDir, "testdata", "inline.js"), filepath.Join(kitDir, "kit.js")).CombinedOutput()
	if err != nil {
		t.Fatalf("inline.js: %v\n%s", err, out)
	}
	var bad []string
	if err := json.Unmarshal(out, &bad); err != nil {
		t.Fatalf("node output: %v\n%s", err, out)
	}
	for _, b := range bad {
		t.Error(b)
	}
}

func TestPostRulesNewBlocks(t *testing.T) {
	cases := []struct {
		name, block, path string
	}{
		{"duplicate total key is not every column", `{"type":"table","columns":[{"key":"a","label":"A","type":"number"},{"key":"b","label":"B"}],"rows":[],"totals":["a","a"]}`, ""},
		{"progress max negative", `{"type":"progress","items":[{"label":"a","value":1,"max":-5}]}`, "blocks[0].items[0].max"},
		{"progress currency without max", `{"type":"progress","items":[{"label":"a","value":1,"currency":"EUR"}]}`, "blocks[0].items[0].currency"},
		{"collapsed false needs no title", `{"type":"text","text":"x","collapsed":false}`, ""},
		{"half is fine", `{"type":"text","text":"x","span":"half"}`, ""},
		{"sources collapsed without title", `{"type":"sources","collapsed":true,"items":[{"label":"x"}]}`, "blocks[0].collapsed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			spec := `{"kind":"comparison","title":"T","blocks":[` + c.block + `]}`
			errs := Validate([]byte(spec))
			if c.path == "" {
				if len(errs) != 0 {
					t.Errorf("want valid, got %v", errs)
				}
				return
			}
			if !slices.Contains(paths(errs), c.path) {
				t.Errorf("want an error at %q, got %v", c.path, errs)
			}
		})
	}
}

// TestInlineChecksAfterTextMarkers: the list marker and the ### marker do not
// hide a link from the check, and a good link after them passes.
func TestInlineChecksAfterTextMarkers(t *testing.T) {
	for _, tc := range []struct {
		text string
		bad  bool
	}{
		{"1. [a](javascript:alert(1))", true},
		{"2) [a](ftp://x)", true},
		{"### [a](javascript:1)", true},
		{"ok\n\n### **b** [a](data:text/html,x)", true},
		{"1. [a](https://example.com)\n### [b](http://example.com)", false},
		{"### **[a](javascript:1)**", false}, // inside bold a link is literal text
	} {
		spec := `{"kind":"comparison","title":"T","blocks":[{"type":"text","text":` + mustJSON(t, tc.text) + `}]}`
		errs := Validate([]byte(spec))
		if tc.bad != (len(errs) == 1 && errs[0].Path == "blocks[0].text") || (!tc.bad && errs != nil) {
			t.Errorf("%q: errs = %v, want bad=%v", tc.text, errs, tc.bad)
		}
	}
}

func mustJSON(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
