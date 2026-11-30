package hooks

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/blsmth/agentctl/internal/agent"
	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/dispatchplan"
	"github.com/blsmth/agentctl/internal/prompttemplate"
)

// projectsFixture is three checkouts under a temp dir: off (listed "off"),
// strict (listed "all") and plain (unlisted), with off's origin remote set
// to me/off.
type projectsFixture struct {
	off, strict, plain, offWorktree string
}

func newProjectsFixture(t *testing.T) projectsFixture {
	t.Helper()
	base := t.TempDir()
	mk := func(name, origin string) string {
		dir := filepath.Join(base, name)
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
		if origin != "" {
			cfg := "[remote \"origin\"]\n\turl = " + origin + "\n"
			if err := os.WriteFile(filepath.Join(dir, ".git", "config"), []byte(cfg), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	f := projectsFixture{
		off:    mk("off", "git@github.com:me/off.git"),
		strict: mk("strict", ""),
		plain:  mk("plain", ""),
	}
	f.offWorktree = filepath.Join(f.off, ".worktrees", "agent-x")
	if err := os.MkdirAll(f.offWorktree, 0o700); err != nil {
		t.Fatal(err)
	}
	return f
}

// stubProjectSeams pins the window work dir, agent discovery and template
// loading the per-project resolution reads.
func stubProjectSeams(t *testing.T, windowDir string, agents []agent.Agent, templates map[string]prompttemplate.Template) {
	t.Helper()
	origWD, origDiscover, origLoad := askingWindowWorkDir, dispatchplan.Discover, templateLoad
	t.Cleanup(func() { askingWindowWorkDir, dispatchplan.Discover, templateLoad = origWD, origDiscover, origLoad })
	askingWindowWorkDir = func() string { return windowDir }
	dispatchplan.Discover = func(*config.Config, []string) ([]agent.Agent, error) { return agents, nil }
	templateLoad = func(name, _ string) (prompttemplate.Template, error) {
		if tm, ok := templates[name]; ok {
			return tm, nil
		}
		return prompttemplate.Template{}, errors.New("no such template")
	}
}

func TestValidateBash_DispatchApprovalProjects(t *testing.T) {
	f := newProjectsFixture(t)
	cfg := func(global string) *config.Config {
		return &config.Config{
			DispatchApproval:         global,
			DispatchApprovalProjects: map[string]string{f.off: "off", f.strict: "all"},
		}
	}
	plain := "agentctl dispatch --agent go-engineer --prompt hi"
	tests := []struct {
		name      string
		global    string
		cwd       string
		windowDir string
		command   string
		agents    []agent.Agent
		wantGated bool
	}{
		{"off project root", "all", f.off, "", plain, nil, false},
		{"session in a worktree of an off project", "all", f.offWorktree, f.offWorktree, plain, nil, false},
		{"subdir of a worktree", "all", filepath.Join(f.offWorktree, "internal"), "", plain, nil, false},
		{"unlisted project uses global", "all", f.plain, "", plain, nil, true},
		{"unlisted project with global off", "off", f.plain, "", plain, nil, false},
		{"listed all over global off", "off", f.strict, "", plain, nil, true},
		{"--dir into a stricter project", "off", f.off, "", plain + " --dir " + f.strict, nil, true},
		{"--dir= into an unlisted project", "all", f.off, "", plain + " --dir=" + f.plain, nil, true},
		{"relative --dir inside the project", "all", f.off, "", plain + " --dir internal", nil, false},
		{"relative --dir escaping the project", "all", f.off, "", plain + " --dir ../plain", nil, true},
		{"--dir into the off project from elsewhere", "all", f.plain, "", plain + " --dir " + f.off, nil, true},
		{"window dir in a stricter project", "off", f.off, f.strict, plain, nil, true},
		{"cd before the dispatch", "all", f.off, "", "cd " + f.off + " && " + plain, nil, true},
		{"env before the dispatch", "all", f.off, "", "env X=1 " + plain, nil, true},
		{"agentctl before the dispatch is fine", "all", f.off, "", "agentctl status && " + plain, nil, false},
		{"expanded --dir", "all", f.off, "", plain + ` --dir "$D"`, nil, true},
		{"glob --dir", "all", f.off, "", plain + " --dir /tmp/*", nil, true},
		{"xargs wrapper", "all", f.off, "", "echo x | xargs " + plain, nil, true},
		{"attached short flag", "all", f.off, "", "agentctl dispatch -ago-engineer --prompt hi", nil, true},
		{"second dispatch into another project", "all", f.off, "", plain + " && " + plain + " --dir " + f.plain, nil, true},
		{"two dispatches inside the project", "all", f.off, "", plain + " && " + plain + " --dir internal", nil, false},
		{"agent with a configured dir elsewhere", "all", f.off, "", "agentctl dispatch --agent pinned --prompt hi",
			[]agent.Agent{{Name: "pinned", Dir: f.strict}}, true},
		{"issue label agent with a dir elsewhere", "all", f.off, "", "agentctl dispatch --issue 5",
			[]agent.Agent{{Name: "python-engineer", Dir: f.plain}}, true},
		{"issue with no pinned agents", "all", f.off, "", "agentctl dispatch --issue 5", nil, false},
		{"--repo of the project", "all", f.off, "", "agentctl dispatch --issue 5 --repo me/off", nil, false},
		{"--repo of another repo", "all", f.off, "", "agentctl dispatch --issue 5 --repo you/other", nil, true},
		{"template dir elsewhere", "all", f.off, "", "agentctl dispatch --template away", nil, true},
		{"template in the project", "all", f.off, "", "agentctl dispatch --template home", nil, false},
		{"unknown template", "all", f.off, "", "agentctl dispatch --template nope --agent go-engineer", nil, true},
		{"read-only dispatch next to a gated one", "all", f.off, "", "agentctl dispatch --help && " + plain, nil, false},
	}
	templates := map[string]prompttemplate.Template{
		"away": {Name: "away", Agent: "go-engineer", Dir: f.strict},
		"home": {Name: "home", Agent: "go-engineer"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stubProjectSeams(t, tt.windowDir, tt.agents, templates)
			stubReviewerGlobal(t, true)
			gated, out := runValidateBashPayload(t, cfg(tt.global), tt.command, tt.cwd)
			if gated != tt.wantGated {
				t.Errorf("dispatch gate called = %v, want %v", gated, tt.wantGated)
			}
			if out != "" {
				t.Errorf("ValidateBash wrote %q, want no output", out)
			}
		})
	}
}

// Under a per-project "non-review" the review exemption works as it does
// globally, and a per-project "all" gates reviews.
func TestValidateBash_DispatchApprovalProjectsReview(t *testing.T) {
	f := newProjectsFixture(t)
	stubProjectSeams(t, "", nil, nil)
	stubReviewerGlobal(t, true)
	cfg := &config.Config{
		DispatchApproval:         "off",
		DispatchApprovalProjects: map[string]string{f.off: "non-review", f.strict: "all"},
	}
	review := "agentctl dispatch --review-pr 42"
	if gated, _ := runValidateBashPayload(t, cfg, review, f.off); gated {
		t.Error("review in a non-review project was gated")
	}
	if gated, _ := runValidateBashPayload(t, cfg, review, f.strict); !gated {
		t.Error("review in an all project was not gated")
	}
	if gated, _ := runValidateBashPayload(t, cfg, review+" --agent go-engineer", f.off); !gated {
		t.Error("non-reviewer review in a non-review project was not gated")
	}
}

// cron and template commands stay gated in an "off" project.
func TestValidateBash_DispatchApprovalProjectsLeavesCronGated(t *testing.T) {
	f := newProjectsFixture(t)
	stubProjectSeams(t, "", nil, nil)
	cfg := &config.Config{DispatchApproval: "off", DispatchApprovalProjects: map[string]string{f.off: "off"}}
	called := false
	orig := templateGate
	templateGate = func(_, _, _ string) (bool, bool, string) { called = true; return false, false, "" }
	t.Cleanup(func() { templateGate = orig })
	runValidateBashPayload(t, cfg, "agentctl template rm x", f.off)
	if !called {
		t.Error("template gate not called in an off project")
	}
}

func TestDispatchApprovalMode_NoProjectsIsGlobal(t *testing.T) {
	// No window, no discovery: must not touch anything.
	origWD := askingWindowWorkDir
	t.Cleanup(func() { askingWindowWorkDir = origWD })
	askingWindowWorkDir = func() string { t.Error("window work dir read without projects"); return "" }
	for _, mode := range []string{"", "off", "all", "bogus"} {
		cfg := &config.Config{DispatchApproval: mode}
		if got, want := dispatchApprovalMode(cfg, "cd /x && agentctl dispatch --dir /y", "/z"), cfg.EffectiveDispatchApproval(); got != want {
			t.Errorf("mode %q: dispatchApprovalMode = %q, want %q", mode, got, want)
		}
	}
}

func TestGlobalConfigEditTarget_DispatchApprovalProjects(t *testing.T) {
	edit := func(oldS, newS string) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"file_path": testGlobalConfig, "old_string": oldS, "new_string": newS})
		return b
	}
	write := func(content string) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"file_path": testGlobalConfig, "content": content})
		return b
	}
	const (
		allNoMap   = `{"dispatch_approval": "all"}`
		withOff    = `{"dispatch_approval": "all", "dispatch_approval_projects": {"/src/a": "off"}}`
		withStrict = `{"dispatch_approval": "off", "dispatch_approval_projects": {"/src/a": "all"}}`
	)
	tests := []struct {
		name     string
		current  string
		tool     string
		input    json.RawMessage
		wantDeny bool
	}{
		{"add entry looser than global", allNoMap, "Write", write(withOff), true},
		{"add entry via edit", allNoMap, "Edit", edit(`"all"}`, `"all", "dispatch_approval_projects": {"~/x": "non-review"}}`), true},
		{"add entry equal to global", allNoMap, "Write", write(`{"dispatch_approval": "all", "dispatch_approval_projects": {"/src/a": "all"}}`), false},
		{"add entry stricter than global", `{"dispatch_approval": "off"}`, "Write", write(withStrict), false},
		{"loosen an entry", withStrict, "Edit", edit(`"/src/a": "all"`, `"/src/a": "non-review"`), true},
		{"tighten an entry", withOff, "Edit", edit(`"/src/a": "off"`, `"/src/a": "all"`), false},
		{"remove a stricter entry", withStrict, "Write", write(`{"dispatch_approval": "off"}`), true},
		{"remove a looser entry", withOff, "Write", write(allNoMap), false},
		{"rename an off entry to another project", withOff, "Edit", edit(`"/src/a"`, `"/src/b"`), true},
		{"unrelated edit beside the map", withOff, "Edit", edit(`"dispatch_approval": "all",`, `"dispatch_approval": "all", "auto_poll": true,`), false},
		{"unparseable result mentioning the map", allNoMap, "Write", write(`{"dispatch_approval_projects": {`), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pinGlobalConfig(t, []byte(tt.current))
			got := globalConfigEditTarget(tt.tool, tt.input)
			if (got != "") != tt.wantDeny {
				t.Errorf("globalConfigEditTarget = %q, want deny %v", got, tt.wantDeny)
			}
		})
	}
}

func TestCheckConfigTamper_DispatchApprovalProjects(t *testing.T) {
	pinGlobalConfig(t, nil)
	pinCronPaths(t)
	tests := []struct {
		name     string
		command  string
		wantDeny bool
	}{
		{"jq with the file", `jq '.dispatch_approval_projects["/x"]="off"' ~/.config/agentctl/config.json > /tmp/c`, true},
		{"cd to the dir", `cd ~/.config/agentctl && jq '.dispatch_approval_projects={}' config.json > t`, true},
		{"absolute path", `python3 -c "print('dispatch_approval_projects')" /Users/u/.config/agentctl/config.json`, true},
		{"read with grep", `grep -n auto_poll ~/.config/agentctl/config.json`, false},
		{"project config mention", `jq '.dispatch_approval_projects' .agentctl/config.json`, false},
		{"agentctl argument text", `agentctl context set k 'dispatch_approval_projects in ~/.config/agentctl/config.json'`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reason := checkGlobalDenyList(tt.command)
			if got := reason == configTamperReason; got != tt.wantDeny {
				t.Errorf("checkGlobalDenyList(%q) = %q, want config deny %v", tt.command, reason, tt.wantDeny)
			}
		})
	}
}

// A --dir under the off project's .worktrees/ that is really another repo
// (here a symlink to it) is judged by that repo.
func TestValidateBash_DispatchApprovalProjectsForeignWorktreeDir(t *testing.T) {
	f := newProjectsFixture(t)
	stubProjectSeams(t, "", nil, nil)
	stubReviewerGlobal(t, true)
	link := filepath.Join(f.off, ".worktrees", "x")
	if err := os.Symlink(f.strict, link); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{DispatchApproval: "all", DispatchApprovalProjects: map[string]string{f.off: "off", f.strict: "all"}}
	if gated, _ := runValidateBashPayload(t, cfg, "agentctl dispatch -a go-engineer -p hi --dir "+link, f.off); !gated {
		t.Error("dispatch into another repo through the off project's .worktrees/ was not gated")
	}
}
