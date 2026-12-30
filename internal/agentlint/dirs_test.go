package agentlint

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blsmth/agentctl/internal/agent"
	"github.com/blsmth/agentctl/internal/claudehome"
	"github.com/blsmth/agentctl/internal/config"
)

// strays returns n non-.md file names.
func strays(n int) map[string]string {
	m := map[string]string{}
	for i := range n {
		m[fmt.Sprintf("junk-%d.txt", i)] = "x"
	}
	return m
}

func TestLintDirs(t *testing.T) {
	tests := []struct {
		name    string
		files   map[string]string            // top-level files
		subdirs map[string]map[string]string // subdir -> files (nested paths allowed)
		link    bool                         // add linked/ -> a dir of 3 files outside
		want    []string                     // substrings of the one message; nil = no finding
	}{
		{name: "only agents", files: map[string]string{"a.md": "", "agent-registry.md": ""}},
		{name: "few stray files", files: strays(maxNonMD)},
		{name: "many stray files", files: strays(maxNonMD + 1), want: []string{"21 non-.md files", "3s budget"}},
		{
			name:  "subdirectories, biggest first",
			files: map[string]string{"a.md": "", "notes.txt": "", ".DS_Store": ""},
			subdirs: map[string]map[string]string{
				"skills": {"one.md": ""},
				"logs":   {"a.log": "", "b.log": "", "deep/c.log": ""},
				"empty":  {},
			},
			want: []string{"3 subdirectories: logs/ (3 files), skills/ (1 file), empty/ (0 files)", "and 2 non-.md files", "move these out"},
		},
		{name: "symlinked subdirectory is followed", link: true, want: []string{"1 subdirectory: linked/ (3 files)"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, "agents")
			write(t, dir, tt.files)
			for sub, files := range tt.subdirs {
				if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
					t.Fatal(err)
				}
				for p, c := range files {
					write(t, filepath.Dir(filepath.Join(dir, sub, p)), map[string]string{filepath.Base(p): c})
				}
			}
			if tt.link {
				target := filepath.Join(root, "elsewhere")
				write(t, target, map[string]string{"1": "", "2": "", "3": ""})
				if err := os.Symlink(target, filepath.Join(dir, "linked")); err != nil {
					t.Fatal(err)
				}
			}
			got := LintDirs([]string{dir, filepath.Join(root, "missing")})
			if tt.want == nil {
				if len(got) != 0 {
					t.Fatalf("findings = %v, want none", got)
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("findings = %v, want 1", got)
			}
			f := got[0]
			if f.Severity != Warning || f.Agent != DirAgent || f.File != dir {
				t.Errorf("finding = %+v", f)
			}
			for _, w := range tt.want {
				if !strings.Contains(f.Message, w) {
					t.Errorf("message %q missing %q", f.Message, w)
				}
			}
		})
	}
}

// TestRunLintsAgentDirs: Run checks the global registry, the account config
// dir's agents/ (once, when it links to the registry) and the project's
// .claude/agents, and the findings are warnings only.
func TestRunLintsAgentDirs(t *testing.T) {
	root := t.TempDir()
	reg, cwd := filepath.Join(root, "agents"), filepath.Join(root, "proj")
	oldReg := agent.RegistryDir
	agent.RegistryDir = reg
	t.Cleanup(func() { agent.RegistryDir = oldReg })
	write(t, filepath.Join(reg, "logs"), map[string]string{"a.log": ""})
	write(t, reg, map[string]string{"go-engineer.md": "---\nname: go-engineer\n---\nbody\n", "agent-registry.md": regHdr + "| `go-engineer` | x |\n"})
	projAgents := filepath.Join(cwd, ".claude", "agents")
	write(t, filepath.Join(projAgents, ".git"), map[string]string{"HEAD": ""})

	acct := filepath.Join(root, "acct")
	if err := os.MkdirAll(acct, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(reg, filepath.Join(acct, "agents")); err != nil {
		t.Fatal(err)
	}
	t.Setenv(claudehome.EnvConfigDir, acct)

	out, err := Run(&config.Config{}, cwd)
	if err != nil {
		t.Fatal(err)
	}
	var dirFindings []Finding
	for _, f := range out {
		if f.Agent == DirAgent {
			dirFindings = append(dirFindings, f)
		}
	}
	if len(dirFindings) != 2 {
		t.Fatalf("dir findings = %v, want the registry and the project dir once each", dirFindings)
	}
	if f := dirFindings[0]; f.File != reg || !strings.Contains(f.Message, "logs/ (1 file)") {
		t.Errorf("registry finding = %+v", f)
	}
	if f := dirFindings[1]; f.File != projAgents || !strings.Contains(f.Message, ".git/ (1 file)") {
		t.Errorf("project finding = %+v", f)
	}
	if errs, _ := Count(out); errs != 0 {
		t.Errorf("errors = %d, want 0: %v", errs, out)
	}

	// An account dir with its own agents dir is checked too.
	write(t, filepath.Join(root, "acct2", "agents", "skills"), map[string]string{"s.md": ""})
	t.Setenv(claudehome.EnvConfigDir, filepath.Join(root, "acct2"))
	out, err = Run(&config.Config{}, cwd)
	if err != nil {
		t.Fatal(err)
	}
	if !has(out, Warning, DirAgent, "skills/ (1 file)") {
		t.Errorf("account agents dir not linted: %v", out)
	}
}
