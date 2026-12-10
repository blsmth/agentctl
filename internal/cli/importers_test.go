package cli

import (
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const cliImportPath = modulePath + "/internal/cli"

// TestOnlyRootImportsCLI keeps the root stub the only committed package that
// reaches internal/cli. The go-run guard (internal/hooks/gorun.go) recognizes
// only the root package as agentctl, so another main package wrapping
// cli.Main would run gated commands under a name the guard does not know.
// Import paths compare exactly: internal/cliout must not match.
func TestOnlyRootImportsCLI(t *testing.T) {
	root := repoRoot(t)

	name := goList(t, root, "-f", "{{.Name}}", modulePath)
	if strings.TrimSpace(name) != "main" {
		t.Fatalf("%s is package %q, want main", modulePath, strings.TrimSpace(name))
	}

	const sep = "|"
	out := goList(t, root, "-f",
		`{{.ImportPath}}`+sep+`{{join .Deps ","}}`+sep+`{{join .TestImports ","}}`+sep+`{{join .XTestImports ","}}`,
		"./...")
	var importers []string
	for line := range strings.Lines(out) {
		fields := strings.Split(strings.TrimSpace(line), sep)
		if len(fields) != 4 {
			t.Fatalf("unexpected go list line %q", line)
		}
		pkg := fields[0]
		if pkg == modulePath || pkg == cliImportPath {
			continue
		}
		for _, list := range fields[1:] {
			if slices.Contains(strings.Split(list, ","), cliImportPath) {
				importers = append(importers, pkg)
				break
			}
		}
	}
	if len(importers) > 0 {
		t.Errorf("only %s may depend on %s; also found: %v", modulePath, cliImportPath, importers)
	}
}

func goList(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("go", append([]string{"list"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := errors.AsType[*exec.ExitError](err); ok {
			t.Fatalf("go list %v: %v\n%s", args, err, ee.Stderr)
		}
		t.Fatalf("go list %v: %v", args, err)
	}
	return string(out)
}
