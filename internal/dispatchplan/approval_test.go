package dispatchplan

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/blsmth/agentctl/internal/agent"
	"github.com/blsmth/agentctl/internal/config"
)

// mkRepo creates a checkout at dir (a .git directory, optionally with an
// origin remote) and returns dir.
func mkRepo(t *testing.T, dir, origin string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if origin != "" {
		cfg := "[core]\n\tbare = false\n[remote \"origin\"]\n\turl = " + origin + "\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n"
		if err := os.WriteFile(filepath.Join(dir, ".git", "config"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestApprovalMode(t *testing.T) {
	base := t.TempDir()
	offRepo := mkRepo(t, filepath.Join(base, "off"), "")
	allRepo := mkRepo(t, filepath.Join(base, "strict"), "")
	plain := mkRepo(t, filepath.Join(base, "plain"), "")
	wt := filepath.Join(offRepo, ".worktrees", "agent-x")
	if err := os.MkdirAll(wt, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		DispatchApproval:         config.DispatchApprovalNonReview,
		DispatchApprovalProjects: map[string]string{offRepo: "off", allRepo: "all"},
	}
	tests := []struct {
		name string
		cfg  *config.Config
		dirs []string
		want string
	}{
		{"no dirs is global", cfg, nil, config.DispatchApprovalNonReview},
		{"listed project root", cfg, []string{offRepo}, config.DispatchApprovalOff},
		{"subdir of listed project", cfg, []string{filepath.Join(offRepo, "internal")}, config.DispatchApprovalOff},
		{"worktree of listed project", cfg, []string{wt, filepath.Join(wt, "pkg")}, config.DispatchApprovalOff},
		{"unlisted project", cfg, []string{plain}, config.DispatchApprovalNonReview},
		{"off into unlisted is global", cfg, []string{wt, plain}, config.DispatchApprovalNonReview},
		{"off into stricter is stricter", cfg, []string{offRepo, allRepo}, config.DispatchApprovalAll},
		{"empty dir counts as global", cfg, []string{offRepo, ""}, config.DispatchApprovalNonReview},
		{"no map is merged global", &config.Config{DispatchApproval: "off"}, []string{plain}, config.DispatchApprovalOff},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ApprovalMode(tt.cfg, tt.dirs...); got != tt.want {
				t.Errorf("ApprovalMode(%v) = %q, want %q", tt.dirs, got, tt.want)
			}
		})
	}
}

func TestTargetDirs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cwd := filepath.Join(home, "cwd")
	stubDiscover(t, []agent.Agent{
		{Name: "python-engineer", Dir: "/srv/py"},
		{Name: "pinned", Dir: "/srv/pinned"},
	})
	cfg := &config.Config{}
	tests := []struct {
		name string
		in   Input
		want []string
	}{
		{"prompt from cwd", Input{Agent: "go-engineer", Cwd: cwd}, []string{cwd}},
		{"absolute dir", Input{Agent: "go-engineer", Dir: "/elsewhere", Cwd: cwd}, []string{"/elsewhere"}},
		{"relative dir", Input{Agent: "go-engineer", Dir: "../other", Cwd: cwd}, []string{filepath.Join(home, "other")}},
		{"home dir", Input{Agent: "go-engineer", Dir: "~/x", Cwd: cwd}, []string{filepath.Join(home, "x")}},
		{"agent with configured dir", Input{Agent: "pinned", Cwd: cwd}, []string{"/srv/pinned"}},
		{"template dir and agent", Input{TemplateAgent: "pinned", TemplateDir: "/t", Cwd: cwd}, []string{"/t"}},
		{"template agent", Input{TemplateAgent: "pinned", Cwd: cwd}, []string{"/srv/pinned"}},
		{"review default agent", Input{ReviewPR: 3, Cwd: cwd}, []string{cwd}},
		{"issue without agent covers label agents", Input{Issue: 4, Cwd: cwd}, []string{cwd, "/srv/py", cwd}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := TargetDirs(cfg, tt.in); !slices.Equal(got, tt.want) {
				t.Errorf("TargetDirs = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestGitHubSlug(t *testing.T) {
	tests := map[string]string{
		"git@github.com:blsmth/agentctl.git":       "blsmth/agentctl",
		"https://github.com/Blsmth/AgentCtl":       "blsmth/agentctl",
		"https://github.com/blsmth/agentctl.git/":  "blsmth/agentctl",
		"ssh://git@github.com/blsmth/agentctl.git": "blsmth/agentctl",
		"https://gitlab.com/blsmth/agentctl.git":   "",
		"https://github.com/blsmth":                "",
		"https://github.com/blsmth/agentctl/extra": "",
		"": "",
	}
	for in, want := range tests {
		if got := GitHubSlug(in); got != want {
			t.Errorf("GitHubSlug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRepoSlugOfAndRepoOutside(t *testing.T) {
	base := t.TempDir()
	repo := mkRepo(t, filepath.Join(base, "repo"), "git@github.com:me/repo.git")
	none := mkRepo(t, filepath.Join(base, "none"), "")
	// A linked worktree: .git is a file pointing into the main git dir,
	// whose commondir leads back to it.
	wt := filepath.Join(base, "wt")
	gitdir := filepath.Join(repo, ".git", "worktrees", "wt")
	if err := os.MkdirAll(gitdir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitdir, "commondir"), []byte("../..\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wt, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+gitdir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := RepoSlugOf(repo); got != "me/repo" {
		t.Errorf("RepoSlugOf(repo) = %q", got)
	}
	if got := RepoSlugOf(wt); got != "me/repo" {
		t.Errorf("RepoSlugOf(worktree) = %q", got)
	}
	if got := RepoSlugOf(none); got != "" {
		t.Errorf("RepoSlugOf(no remote) = %q", got)
	}
	tests := []struct {
		name string
		repo string
		dirs []string
		want bool
	}{
		{"no repo", "", []string{none}, false},
		{"same repo", "me/repo", []string{repo}, false},
		{"same repo other case", "Me/Repo", []string{filepath.Join(repo, ".worktrees", "x")}, false},
		{"other repo", "you/other", []string{repo}, true},
		{"no remote", "me/repo", []string{none}, true},
		{"one dir outside", "me/repo", []string{repo, none}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := RepoOutside(tt.repo, tt.dirs...); got != tt.want {
				t.Errorf("RepoOutside(%q, %v) = %v, want %v", tt.repo, tt.dirs, got, tt.want)
			}
		})
	}
}
