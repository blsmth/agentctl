package worktree

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidateBranchName(t *testing.T) {
	tests := []struct {
		name string
		ok   bool
	}{
		{"feature/summit-k2-1593", true},
		{"fix/PODS-4558-opensearch", true},
		{"agent/go-engineer/issue-42", true},
		{"v1.2_x", true},
		{"", false},
		{"HEAD", false},
		{"-x", false},
		{"/x", false},
		{"x/", false},
		{"a//b", false},
		{"a..b", false},
		{"a.", false},
		{"a/.b", false},
		{"a/b.lock", false},
		{"a b", false},
		{"a;b", false},
		{"a$(id)", false},
		{"a`id`", false},
		{"a'b", false},
		{"a@{1}", false},
		{"a~1", false},
		{"a\nb", false},
		{"feature/ü", false},
		{string(make([]byte, 201)), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateBranchName(tc.name); (err == nil) != tc.ok {
				t.Errorf("ValidateBranchName(%q) = %v, want ok=%v", tc.name, err, tc.ok)
			}
		})
	}
}

func TestBranchExists(t *testing.T) {
	local := setupFakeRemote(t)
	// The clone has no local branch when the remote's HEAD names a branch
	// that was never pushed (init.defaultBranch=master on CI runners).
	gitRun(t, local, "checkout", "-q", "-B", "main", "origin/main")
	gitRun(t, local, "branch", "feature/local-only")
	// A branch only on origin, never fetched into this clone.
	other := filepath.Join(t.TempDir(), "other")
	gitRun(t, filepath.Dir(other), "clone", gitOutput(t, local, "remote", "get-url", "origin"), other)
	gitRun(t, other, "config", "user.email", "test@example.com")
	gitRun(t, other, "config", "user.name", "Test")
	gitRun(t, other, "push", "origin", "origin/main:refs/heads/feature/remote-only")

	tests := []struct {
		branch, want string
	}{
		{"feature/local-only", "locally"},
		{"feature/remote-only", "on origin"},
		{"main", "locally"},
		{"feature/new", ""},
	}
	for _, tc := range tests {
		t.Run(tc.branch, func(t *testing.T) {
			if got := BranchExists(local, tc.branch); got != tc.want {
				t.Errorf("BranchExists(%q) = %q, want %q", tc.branch, got, tc.want)
			}
		})
	}

	t.Run("not a repo", func(t *testing.T) {
		if got := BranchExists(t.TempDir(), "main"); got != "" {
			t.Errorf("BranchExists in a plain dir = %q, want \"\"", got)
		}
	})
}

func TestCreateAt_NamesDirAfterKey(t *testing.T) {
	local := setupFakeRemote(t)
	path, err := CreateAt(local, "agent/go-engineer/issue-12", "feature/local-12")
	if err != nil {
		t.Fatalf("CreateAt: %v", err)
	}
	if want := filepath.Join(MainRepoRoot(local), ".worktrees", "agent-go-engineer-issue-12"); path != want {
		t.Errorf("path = %q, want %q", path, want)
	}
	if got := gitOutput(t, path, "rev-parse", "--abbrev-ref", "HEAD"); got != "feature/local-12" {
		t.Errorf("worktree branch = %q, want feature/local-12", got)
	}
	planned, ok := PlannedPathAt(local, "agent/go-engineer/issue-12")
	if !ok || planned != path {
		t.Errorf("PlannedPathAt = %q, %v; want %q", planned, ok, path)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}
