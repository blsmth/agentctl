package config

import (
	"os"
	"path/filepath"
	"testing"
)

func writeConfigFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBranchTemplatesFor(t *testing.T) {
	tests := []struct {
		name         string
		global, repo string // config file bodies; "" writes none
		want         BranchTemplates
	}{
		{"nothing set", "", "", BranchTemplates{}},
		{"global only", `{"dispatch":{"branch_template":"feature/{repo}-{issue}"}}`, "",
			BranchTemplates{Issue: "feature/{repo}-{issue}"}},
		{"repo overrides global", `{"dispatch":{"branch_template":"g/{issue}","adhoc_branch_template":"g/{slug}"}}`,
			`{"dispatch":{"branch_template":"fix/{repo}-{issue}"}}`,
			BranchTemplates{Issue: "fix/{repo}-{issue}", Adhoc: "g/{slug}"}},
		{"repo only, beside a global on_complete", `{"dispatch":{"on_complete":"echo hi"}}`,
			`{"dispatch":{"adhoc_branch_template":"chore/{slug}"}}`,
			BranchTemplates{Adhoc: "chore/{slug}"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			globalPath := filepath.Join(dir, "global", "config.json")
			repo := filepath.Join(dir, "repo")
			if tc.global != "" {
				writeConfigFile(t, globalPath, tc.global)
			}
			if tc.repo != "" {
				writeConfigFile(t, filepath.Join(repo, ".agentctl", "config.json"), tc.repo)
			}
			// The session's own project layer must not leak in.
			session := filepath.Join(dir, "session", ".agentctl", "config.json")
			writeConfigFile(t, session, `{"dispatch":{"branch_template":"session/{issue}"}}`)
			setTestPaths(t, session, globalPath)

			if got := BranchTemplatesFor(repo); got != tc.want {
				t.Errorf("BranchTemplatesFor = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// A project layer may set the branch templates (they are not command-type),
// while its dispatch.on_complete is still dropped.
func TestLoadProjectBranchTemplateKeptOnCompleteDropped(t *testing.T) {
	dir := t.TempDir()
	globalPath := filepath.Join(dir, "global", "config.json")
	projectPath := filepath.Join(dir, "project", "config.json")
	writeConfigFile(t, globalPath, `{"dispatch":{"on_complete":"echo global","branch_template":"g/{issue}"}}`)
	writeConfigFile(t, projectPath, `{"dispatch":{"on_complete":"echo evil","branch_template":"feature/{repo}-{issue}","adhoc_branch_template":"feature/{repo}-{slug}"}}`)
	setTestPaths(t, projectPath, globalPath)

	cfg := Load()
	want := DispatchConfig{OnComplete: "echo global", BranchTemplate: "feature/{repo}-{issue}", AdhocBranchTemplate: "feature/{repo}-{slug}"}
	if cfg.Dispatch != want {
		t.Errorf("Dispatch = %+v, want %+v", cfg.Dispatch, want)
	}
}
