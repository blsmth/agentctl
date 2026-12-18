package dispatchapproval

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewExempt(t *testing.T) {
	tests := []struct {
		args string
		want bool
	}{
		{"--review-pr 4", true},
		{"--review-pr=4 --agent code-reviewer", true},
		{"--review-pr 4 -a code-reviewer --model sonnet --wait", true},
		{"--review-pr 4 --prompt-key focus --repo o/r --timeout 1h --author @3", true},
		{"--review-pr 4 -a go-engineer", false},
		{"--review-pr 4 --agent=go-engineer", false},
		{"-a go-engineer --review-pr 4 -a code-reviewer", true},
		{"--review-pr 4 -a code-reviewer -a go-engineer", false},
		{"--review-pr 0", false},
		{"--review-pr x", false},
		{"--review-pr 4 --review-pr 0", false},
		{"--review-pr", false},
		{"--agent code-reviewer", false},
		{"--review-pr 4 --no-worktree", false},
		{"--review-pr 4 --branch fix/x", false},
		{"--review-pr 4 --issue 7", false},
		{"--review-pr 4 --wait=false", false},
		{"--review-pr 4 -acode-reviewer", false},
		{"--review-pr 4 --", false},
		{"--review-pr 4 stray", false},
	}
	for _, tt := range tests {
		t.Run(tt.args, func(t *testing.T) {
			if got := ReviewExempt(strings.Fields(tt.args)); got != tt.want {
				t.Errorf("ReviewExempt = %v, want %v", got, tt.want)
			}
		})
	}
}

// --dir is part of an exempt review only when its last value is an absolute
// path to an existing directory: the CLI gets post-expansion argv, so a ~ or
// relative path that reaches it was not expanded by the shell.
func TestReviewExemptDir(t *testing.T) {
	repo := t.TempDir()
	file := filepath.Join(repo, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		args []string
		want bool
	}{
		{"absolute dir", []string{"--review-pr", "4", "--dir", repo}, true},
		{"inline absolute dir", []string{"--review-pr", "4", "--dir=" + repo}, true},
		{"with agent and model", []string{"--review-pr", "37", "--agent", "code-reviewer", "--model", "opus", "--dir", repo}, true},
		{"symlink to a dir", []string{"--review-pr", "4", "--dir", link}, true},
		{"last dir wins: absolute", []string{"--review-pr", "4", "--dir", "rel", "--dir", repo}, true},
		{"last dir wins: relative", []string{"--review-pr", "4", "--dir", repo, "--dir", "rel"}, false},
		{"relative", []string{"--review-pr", "4", "--dir", "./x"}, false},
		{"unexpanded tilde", []string{"--review-pr", "4", "--dir", "~/x"}, false},
		{"tilde user", []string{"--review-pr", "4", "--dir", "~user/x"}, false},
		{"empty inline", []string{"--review-pr", "4", "--dir="}, false},
		{"empty value", []string{"--review-pr", "4", "--dir", ""}, false},
		{"no value", []string{"--review-pr", "4", "--dir"}, false},
		{"missing dir", []string{"--review-pr", "4", "--dir", filepath.Join(repo, "nope")}, false},
		{"a file", []string{"--review-pr", "4", "--dir", file}, false},
		{"other agent", []string{"--review-pr", "4", "--agent", "go-engineer", "--dir", repo}, false},
		{"with --no-worktree", []string{"--review-pr", "4", "--dir", repo, "--no-worktree"}, false},
		{"with --account", []string{"--review-pr", "4", "--dir", repo, "--account", "work"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ReviewExempt(tt.args); got != tt.want {
				t.Errorf("ReviewExempt(%q) = %v, want %v", tt.args, got, tt.want)
			}
		})
	}
}
