package artifactkit

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestKitJSHeaderVariants runs kit.js's header variants, decisions.place and
// ask chip against a stub DOM.
func TestKitJSHeaderVariants(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	out, err := exec.Command(node, filepath.Join(kitDir, "testdata", "header_variants.js"), filepath.Join(kitDir, "kit.js")).CombinedOutput()
	if err != nil {
		t.Fatalf("header_variants.js: %v\n%s", err, out)
	}
	var bad [][]any
	if err := json.Unmarshal(out, &bad); err != nil {
		t.Fatalf("node output: %v\n%s", err, out)
	}
	for _, b := range bad {
		t.Errorf("%v: want %v, got %v", b[0], b[1], b[2])
	}
}
