package artifactkit

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestKitJSFindings runs kit.js's findings block (stable severity sort, chip
// counts and tones, the limit button, dimming of fixed items) against a stub
// DOM.
func TestKitJSFindings(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	out, err := exec.Command(node, filepath.Join(kitDir, "testdata", "findings.js"), filepath.Join(kitDir, "kit.js")).CombinedOutput()
	if err != nil {
		t.Fatalf("findings.js: %v\n%s", err, out)
	}
	var bad [][]any
	if err := json.Unmarshal(out, &bad); err != nil {
		t.Fatalf("node output: %v\n%s", err, out)
	}
	for _, b := range bad {
		t.Errorf("%v: want %v, got %v", b[0], b[1], b[2])
	}
}
