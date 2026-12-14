package artifactkit

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestResolveShape(t *testing.T) {
	tests := []struct {
		name string
		spec string
		want string
	}{
		{"briefing", `{"shape":"briefing"}`, "briefing"},
		{"story", `{"shape":"story"}`, "story"},
		{"scorecard", `{"shape":"scorecard"}`, "scorecard"},
		{"comparison", `{"shape":"comparison"}`, "comparison"},
		{"board", `{"shape":"board"}`, "board"},
		{"timeline", `{"shape":"timeline"}`, "timeline"},
		{"gallery", `{"shape":"gallery"}`, "gallery"},
		{"kind report", `{"kind":"report"}`, "briefing"},
		{"kind dashboard", `{"kind":"dashboard"}`, "board"},
		{"kind comparison", `{"kind":"comparison"}`, "comparison"},
		{"kind diagram", `{"kind":"diagram"}`, "gallery"},
		{"both matching", `{"kind":"report","shape":"briefing"}`, "briefing"},
		{"shape wins over a mismatching kind", `{"shape":"story","kind":"dashboard"}`, "story"},
		{"bad shape falls back to kind", `{"shape":"bogus","kind":"report"}`, "briefing"},
		{"bad shape alone", `{"shape":"bogus"}`, ""},
		{"neither", `{}`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var spec map[string]any
			if err := json.Unmarshal([]byte(tt.spec), &spec); err != nil {
				t.Fatal(err)
			}
			if got := ResolveShape(spec); got != tt.want {
				t.Errorf("ResolveShape(%s) = %q, want %q", tt.spec, got, tt.want)
			}
		})
	}
}

func TestShapeErrors(t *testing.T) {
	blocks := `"title":"T","blocks":[{"type":"text","text":"x"},{"type":"sources","items":[{"label":"s"}]}]`
	tests := []struct {
		name string
		spec string
		want string // "path: message", or "" for valid
	}{
		{"neither", `{` + blocks + `}`, "shape: shape is required (or the older kind)"},
		{"mismatch names both", `{"shape":"story","kind":"dashboard",` + blocks + `}`, `shape: shape "story" does not match kind "dashboard"; remove kind`},
		{"matching pair", `{"shape":"briefing","kind":"report",` + blocks + `}`, ""},
		{"kind alone", `{"kind":"diagram",` + blocks + `}`, ""},
		{"shape alone", `{"shape":"gallery",` + blocks + `}`, ""},
		{"briefing needs sources", `{"shape":"briefing","title":"T","blocks":[{"type":"text","text":"x"}]}`, "blocks: a briefing needs a sources block (every number must trace to a source)"},
		{"report still names kind", `{"kind":"report","title":"T","blocks":[{"type":"text","text":"x"}]}`, "blocks: a report needs a sources block (every number must trace to a source)"},
		{"story needs none", `{"shape":"story","title":"T","blocks":[{"type":"text","text":"x"}]}`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			errs := Validate([]byte(tt.spec))
			var got []string
			for _, e := range errs {
				got = append(got, e.String())
			}
			if tt.want == "" {
				if len(got) != 0 {
					t.Fatalf("want valid, got %v", got)
				}
				return
			}
			if !slices.Contains(got, tt.want) {
				t.Errorf("errors = %v, want %q", got, tt.want)
			}
		})
	}
}

// TestKitJSShape runs kit.js's resolver and shape defaults against a stub DOM.
func TestKitJSShape(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	out, err := exec.Command(node, filepath.Join(kitDir, "testdata", "shape.js"), filepath.Join(kitDir, "kit.js")).CombinedOutput()
	if err != nil {
		t.Fatalf("shape.js: %v\n%s", err, out)
	}
	var bad [][]any
	if err := json.Unmarshal(out, &bad); err != nil {
		t.Fatalf("node output: %v\n%s", err, out)
	}
	for _, b := range bad {
		t.Errorf("%v: want %v, got %v", b[0], b[1], b[2])
	}
}

// TestShapeFixturesCoverEveryShape keeps one valid fixture per shape.
func TestShapeFixturesCoverEveryShape(t *testing.T) {
	valid := fixtures(t, "valid")
	for _, s := range shapes {
		data, ok := valid["shape-"+s]
		if !ok {
			t.Errorf("no valid/shape-%s.json", s)
			continue
		}
		if !strings.Contains(string(data), `"shape": "`+s+`"`) {
			t.Errorf("valid/shape-%s.json does not declare shape %s", s, s)
		}
	}
}
