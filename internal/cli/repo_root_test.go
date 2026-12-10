package cli

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// modulePath is the agentctl module; its root holds the main.go stub.
const modulePath = "github.com/blsmth/agentctl"

// repoRoot walks up from the package dir to the directory whose go.mod
// declares the agentctl module. testenv.Main does not chdir, so the walk
// starts in internal/cli.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if data, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil && declaresModule(data, modulePath) {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("go.mod for %s not found above the package dir", modulePath)
		}
		dir = parent
	}
}

func declaresModule(gomod []byte, mod string) bool {
	sc := bufio.NewScanner(bytes.NewReader(gomod))
	for sc.Scan() {
		if f := strings.Fields(sc.Text()); len(f) == 2 && f[0] == "module" {
			return strings.Trim(f[1], `"`) == mod
		}
	}
	return false
}
