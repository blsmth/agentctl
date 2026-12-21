package agentlint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blsmth/agentctl/internal/agent"
	"github.com/blsmth/agentctl/internal/config"
)

type fixture struct {
	global  map[string]string // file name -> content, in the registry dir
	project map[string]string // in <cwd>/.claude/agents
	shared  map[string]string
	symlink map[string]string // registry entry -> target file (absolute, created in a scratch dir)
}

func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for n, c := range files {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// run builds the fixture dirs under t.TempDir and lints them.
func run(t *testing.T, f fixture) []Finding {
	t.Helper()
	root := t.TempDir()
	reg, shared, cwd := filepath.Join(root, "agents"), filepath.Join(root, "shared"), filepath.Join(root, "proj")
	oldReg, oldShared := agent.RegistryDir, agent.SharedDir
	agent.RegistryDir, agent.SharedDir = reg, shared
	t.Cleanup(func() { agent.RegistryDir, agent.SharedDir = oldReg, oldShared })
	write(t, reg, f.global)
	write(t, shared, f.shared)
	if f.project != nil {
		write(t, filepath.Join(cwd, ".claude", "agents"), f.project)
	} else if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	if len(f.symlink) > 0 {
		scratch := filepath.Join(root, "elsewhere")
		write(t, scratch, f.symlink)
		for n := range f.symlink {
			if err := os.Symlink(filepath.Join(scratch, n), filepath.Join(reg, n)); err != nil {
				t.Fatal(err)
			}
		}
	}
	out, err := Run(&config.Config{}, cwd)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

const regHdr = "| Agent | Use |\n|---|---|\n"

func has(fs []Finding, sev Severity, agentName, substr string) bool {
	for _, f := range fs {
		if f.Severity == sev && f.Agent == agentName && strings.Contains(f.Message, substr) {
			return true
		}
	}
	return false
}

func TestLint(t *testing.T) {
	const orchBody = "Run `agentctl dispatch --issue 3`.\n"
	tests := []struct {
		name    string
		fx      fixture
		sev     Severity
		agent   string
		substr  string
		present bool
	}{
		{"orchestrator without role", fixture{global: map[string]string{
			"lead.md": "---\nname: lead\ntools: Agent, Read\n---\n" + orchBody}},
			Error, "lead", "role: orchestrator", true},
		{"restricted Agent entry", fixture{global: map[string]string{
			"lead.md": "---\nname: lead\ntools: Read, Agent(worker, qa)\n---\n" + orchBody}},
			Error, "lead", "role: orchestrator", true},
		{"orchestrator via SendMessage", fixture{global: map[string]string{
			"lead.md": "---\nname: lead\ntools: SendMessage\n---\n" + orchBody}},
			Error, "lead", "role: orchestrator", true},
		{"orchestrator with role", fixture{global: map[string]string{
			"lead.md": "---\nname: lead\nrole: orchestrator\ntools: Agent\n---\n" + orchBody}},
			Error, "lead", "role: orchestrator", false},
		{"no dispatch in body", fixture{global: map[string]string{
			"w.md": "---\nname: w\ntools: Agent\n---\nJust code.\n"}},
			Error, "w", "role: orchestrator", false},
		{"all tools (no tools: line)", fixture{global: map[string]string{
			"lead.md": "---\nname: lead\n---\n" + orchBody}},
			Error, "lead", "role: orchestrator", true},
		{"qa wording: print-prompt exception", fixture{global: map[string]string{
			"qa.md": "---\nname: qa\ntools: SendMessage, Read\n---\nNever `dispatch` (except `agentctl dispatch ... --print-prompt` written literally, which launches nothing).\n"}},
			Error, "qa", "role: orchestrator", false},
		{"never dispatch prose", fixture{global: map[string]string{
			"qa.md": "---\nname: qa\ntools: SendMessage\n---\nDo not run agentctl dispatch yourself.\n"}},
			Error, "qa", "role: orchestrator", false},
		{"real dispatch next to a prohibition", fixture{global: map[string]string{
			"lead.md": "---\nname: lead\ntools: SendMessage\n---\nNever edit code.\nRun `agentctl dispatch --issue 3`.\n"}},
			Error, "lead", "role: orchestrator", true},
		{"no orchestrating tools",fixture{global: map[string]string{
			"w.md": "---\nname: w\ntools: Read\n---\n" + orchBody}},
			Error, "w", "role: orchestrator", false},

		{"extends missing base", fixture{global: map[string]string{
			"kid.md": "---\nname: kid\nextends: nobody\n---\nx\n"}},
			Error, "kid", `base "nobody" not found`, true},
		{"extends resolves", fixture{global: map[string]string{
			"kid.md": "---\nname: kid\nextends: base\n---\nx\n", "base.md": "---\nname: base\n---\nb\n"}},
			Error, "kid", "base", false},
		{"global extends project base", fixture{
			global:  map[string]string{"kid.md": "---\nname: kid\nextends: base\n---\nx\n"},
			project: map[string]string{"base.md": "---\nname: base\n---\nb\n"}},
			Error, "kid", "outside your global agents dir", true},
		{"global extends symlinked base", fixture{
			global:  map[string]string{"kid.md": "---\nname: kid\nextends: base\n---\nx\n"},
			symlink: map[string]string{"base.md": "---\nname: base\n---\nb\n"}},
			Error, "kid", "base", true},
		{"project extends project base", fixture{project: map[string]string{
			"kid.md": "---\nname: kid\nextends: base\n---\nx\n", "base.md": "---\nname: base\n---\nb\n"}},
			Error, "kid", "base", false},

		{"unknown role", fixture{global: map[string]string{"a.md": "---\nname: a\nrole: boss\n---\nx\n"}},
			Warning, "a", `unknown role "boss"`, true},
		{"known role", fixture{global: map[string]string{"a.md": "---\nname: a\nrole: reporter\n---\nx\n"}},
			Warning, "a", "unknown role", false},
		{"invalid model", fixture{global: map[string]string{"a.md": "---\nname: a\nmodel: bad model!\n---\nx\n"}},
			Warning, "a", "invalid model", true},
		{"valid model", fixture{global: map[string]string{"a.md": "---\nname: a\nmodel: opus\n---\nx\n"}},
			Warning, "a", "invalid model", false},

		{"missing shared include", fixture{global: map[string]string{"a.md": "---\nname: a\n---\n@shared/gone.md\n"}},
			Warning, "a", "shared/gone.md", true},
		{"present shared include", fixture{
			global: map[string]string{"a.md": "---\nname: a\n---\n@shared/here.md\n"},
			shared: map[string]string{"here.md": "hi"}},
			Warning, "a", "shared/here.md", false},

		{"registry row without file", fixture{global: map[string]string{
			"a.md": "---\nname: a\n---\nx\n", "agent-registry.md": regHdr + "| `a` | x |\n| `ghost` | y |\n"}},
			Warning, "ghost", "no file", true},
		{"file without registry row", fixture{global: map[string]string{
			"a.md": "---\nname: a\n---\nx\n", "b.md": "---\nname: b\n---\nx\n", "agent-registry.md": regHdr + "| `a` | x |\n"}},
			Warning, "b", "no row", true},
		{"registry in sync", fixture{global: map[string]string{
			"a.md": "---\nname: a\n---\nx\n", "agent-registry.md": regHdr + "| `a` | x |\n"}},
			Warning, "a", "registry", false},
		{"no registry file", fixture{global: map[string]string{"a.md": "---\nname: a\n---\nx\n"}},
			Warning, "a", "registry", false},

		{"project shadows global", fixture{
			global:  map[string]string{"a.md": "---\nname: a\n---\nx\n"},
			project: map[string]string{"a.md": "---\nname: a\n---\ny\n"}},
			Warning, "a", "shadows your global agent", true},
		{"no shadow", fixture{
			global:  map[string]string{"a.md": "---\nname: a\n---\nx\n"},
			project: map[string]string{"b.md": "---\nname: b\n---\ny\n"}},
			Warning, "b", "shadows", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := run(t, tt.fx)
			if has(got, tt.sev, tt.agent, tt.substr) != tt.present {
				t.Errorf("want present=%v for %s %s %q; findings: %v", tt.present, tt.sev, tt.agent, tt.substr, got)
			}
		})
	}
}

func TestProjectFirstAndCount(t *testing.T) {
	got := run(t, fixture{
		global:  map[string]string{"g.md": "---\nname: g\nrole: boss\n---\nx\n"},
		project: map[string]string{"p.md": "---\nname: p\nrole: boss\n---\nx\n"}})
	if len(got) != 2 || got[0].Agent != "p" || got[1].Agent != "g" {
		t.Fatalf("want project first: %v", got)
	}
	if e, w := Count(got); e != 0 || w != 2 {
		t.Errorf("Count = %d, %d", e, w)
	}
	if s := got[0].String(); !strings.HasPrefix(s, "warning p ") || !strings.Contains(s, "p.md: unknown role") {
		t.Errorf("String = %q", s)
	}
}

func TestRegistryTables(t *testing.T) {
	proj := t.TempDir()
	write(t, filepath.Join(proj, ".claude", "agents"), map[string]string{"qa.md": "---\nname: qa\n---\nx\n"})
	reg := "## Global agents\n\n| Agent | Model | Use for |\n|---|---|---|\n| `a` | inherit | x |\n\n" +
		"## Project-local agents\n\n| Agent | Repo | Use for |\n|---|---|---|\n" +
		"| `qa` (local) | `" + proj + "` | in repo |\n" +
		"| `ghost-proj` | " + proj + " | repo has no such file |\n\n" +
		"## Resolved gaps\n\n| Gap | Resolution |\n|---|---|\n| `removed-agent` | deleted |\n"
	// Repo cells here are bare paths: the lint matches a leading "~" or "/".
	reg = strings.Replace(reg, "`"+proj+"`", proj, 1)
	got := run(t, fixture{global: map[string]string{
		"a.md": "---\nname: a\n---\nx\n", "agent-registry.md": reg}})
	if has(got, Warning, "qa", "") {
		t.Errorf("qa has a file in its repo: %v", got)
	}
	if has(got, Warning, "removed-agent", "") {
		t.Errorf("rows of a non-agent table must be ignored: %v", got)
	}
	if !has(got, Warning, "ghost-proj", "no file") {
		t.Errorf("a repo row without a file should warn: %v", got)
	}
}
