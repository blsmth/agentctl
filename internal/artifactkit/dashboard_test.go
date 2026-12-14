package artifactkit

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func readExample(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(kitDir, "examples", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestDashboardKindSwap: the dashboard example is built from general pieces,
// so the same spec with another kind validates and renders.
func TestDashboardKindSwap(t *testing.T) {
	var spec map[string]any
	if err := json.Unmarshal(readExample(t, "dashboard.json"), &spec); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"dashboard", "report", "comparison", "diagram"} {
		t.Run(kind, func(t *testing.T) {
			delete(spec, "shape")
			spec["kind"] = kind
			data, _ := json.Marshal(spec)
			if errs := Validate(data); errs != nil {
				t.Fatalf("kind %s: %v", kind, errs)
			}
			if _, err := Render(data); err != nil {
				t.Fatalf("kind %s: %v", kind, err)
			}
		})
	}
	if _, ok := spec["blocks"]; !ok || strings.Contains(string(readExample(t, "dashboard.json")), `"type": "html"`) {
		t.Error("the dashboard example must not use html blocks")
	}
}

// TestKindOnlyAddsSourcesRule keeps both validators from branching on kind
// beyond the sources rule (and kit.js's one CSS class on main).
func TestKindOnlyAddsSourcesRule(t *testing.T) {
	src, err := os.ReadFile("validate.go")
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range strings.Split(string(src), "\n") {
		if strings.Contains(line, "dashboard") && !strings.Contains(line, "hasSources") {
			t.Errorf("validate.go:%d mentions dashboard outside the sources rule: %s", i+1, line)
		}
	}
	js, err := os.ReadFile(filepath.Join(kitDir, "kit.js"))
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range strings.Split(string(js), "\n") {
		if strings.Contains(line, "dashboard") && !strings.Contains(line, "hasSources") && !strings.Contains(line, `kind: {`) && !strings.Contains(line, "KIND_SHAPE") &&
			!strings.Contains(line, `main.className`) && !strings.Contains(line, "//") {
			t.Errorf("kit.js:%d mentions dashboard outside the sources rule and the main class: %s", i+1, line)
		}
	}
}

// TestKitJSDashboard runs kit.js's dashboard pieces (tabs, counts, lists,
// kind swap) against a stub DOM.
func TestKitJSDashboard(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	out, err := exec.Command(node, filepath.Join(kitDir, "testdata", "dashboard.js"), filepath.Join(kitDir, "kit.js"),
		filepath.Join(kitDir, "examples", "dashboard.json")).CombinedOutput()
	if err != nil {
		t.Fatalf("dashboard.js: %v\n%s", err, out)
	}
	var bad [][]any
	if err := json.Unmarshal(out, &bad); err != nil {
		t.Fatalf("node output: %v\n%s", err, out)
	}
	for _, b := range bad {
		t.Errorf("%v: want %v, got %v", b[0], b[1], b[2])
	}
}

// TestNewFieldsOutsideDashboard: every field the table and dashboard work added
// shows up in a valid fixture or example that is not the dashboard one, so a
// kit change cannot hide behind the dashboard example.
func TestNewFieldsOutsideDashboard(t *testing.T) {
	seen := map[string]bool{}
	var walk func(v any, parent string)
	walk = func(v any, parent string) {
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				walk(e, parent)
			}
		case map[string]any:
			if x["type"] == "list" {
				seen["list block"] = true
				if _, ok := x["empty"]; ok {
					seen["list empty"] = true
				}
				if items, _ := x["items"].([]any); len(items) == 0 {
					seen["list with no items"] = true
				}
			}
			if _, ok := x["tone"]; ok && parent == "kpis" {
				seen["kpi tone"] = true
			}
			if _, ok := x["text"]; ok && x["tone"] != nil && x["url"] == nil && parent == "row" {
				seen["badge tone"] = true
			}
			if _, ok := x["url"]; ok && parent == "row" && x["text"] != nil && x["tone"] != nil {
				seen["badge url"] = true
			}
			for _, k := range []string{"count", "tab", "relative", "hidden", "row_tone", "empty", "tone_after"} {
				if _, ok := x[k]; ok {
					seen[k] = true
				}
			}
			if m, ok := x["mode"].(string); ok {
				seen["toggle mode "+m] = true
			}
			for k, c := range x {
				switch {
				case x["type"] == "kpis" && k == "items":
					walk(c, "kpis")
				case k == "rows":
					walk(c, "row")
				default:
					if parent == "row" {
						walk(c, "row")
					} else {
						walk(c, "")
					}
				}
			}
		}
	}
	files, _ := filepath.Glob(filepath.Join(kitDir, "testdata", "valid", "*.json"))
	ex, _ := filepath.Glob(filepath.Join(kitDir, "examples", "*.json"))
	for _, f := range append(files, ex...) {
		if strings.HasSuffix(f, "dashboard.json") || strings.HasSuffix(f, "dashboard-status.json") {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var v any
		if err := json.Unmarshal(data, &v); err != nil {
			t.Fatal(err)
		}
		walk(v, "")
	}
	for _, want := range []string{"list block", "list empty", "list with no items", "kpi tone", "badge tone", "count", "tab", "relative", "hidden", "row_tone", "empty", "tone_after", "badge url", "toggle mode only", "toggle mode include"} {
		if !seen[want] {
			t.Errorf("no non-dashboard valid fixture or example uses %q", want)
		}
	}
}

// TestDashboardPrintResets: every .dashboard rule that clips (max-height or
// overflow) needs a print reset, or a long table is cut off in a PDF.
func TestDashboardPrintResets(t *testing.T) {
	css, err := os.ReadFile(filepath.Join(kitDir, "kit.css"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(css)
	i := strings.Index(s, "@media print{")
	if i < 0 {
		t.Fatal("no print block")
	}
	screen, print := s[:i], s[i:]
	for _, line := range strings.Split(screen, "\n") {
		if !strings.HasPrefix(line, ".dashboard ") || !(strings.Contains(line, "max-height:") || strings.Contains(line, "overflow:")) {
			continue
		}
		sel := line[:strings.Index(line, "{")]
		if !strings.Contains(print, sel+"{") {
			t.Errorf("print block lacks a reset for %q", sel)
		}
	}
}

// TestKitJSHeader runs kit.js's page header (age and stale logic with an
// injected clock, eyebrow, revision line, print) against a stub DOM.
func TestKitJSHeader(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	out, err := exec.Command(node, filepath.Join(kitDir, "testdata", "header.js"), filepath.Join(kitDir, "kit.js")).CombinedOutput()
	if err != nil {
		t.Fatalf("header.js: %v\n%s", err, out)
	}
	var bad [][]any
	if err := json.Unmarshal(out, &bad); err != nil {
		t.Fatalf("node output: %v\n%s", err, out)
	}
	for _, b := range bad {
		t.Errorf("%v: want %v, got %v", b[0], b[1], b[2])
	}
}
