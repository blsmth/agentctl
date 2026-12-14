package artifactkit

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestKitCSSComments guards against a stray comment terminator: text after an
// early `*/` becomes part of the next rule's selector and drops that rule.
func TestKitCSSComments(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(kitDir, "kit.css"))
	if err != nil {
		t.Fatal(err)
	}
	rest := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(string(data), "")
	if strings.Contains(rest, "*/") || strings.Contains(rest, "/*") {
		t.Errorf("kit.css has an unbalanced comment marker near %q", rest[max(0, strings.Index(rest, "*/")-40):])
	}
	if strings.Count(rest, "{") != strings.Count(rest, "}") {
		t.Errorf("kit.css has unbalanced braces: %d open, %d close", strings.Count(rest, "{"), strings.Count(rest, "}"))
	}
}
