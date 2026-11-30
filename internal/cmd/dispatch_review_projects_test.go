package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blsmth/agentctl/internal/dispatch"
)

// mkCheckout creates a checkout (a .git dir with an origin remote) at dir.
func mkCheckout(t *testing.T, dir, origin string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := "[remote \"origin\"]\n\turl = " + origin + "\n"
	if err := os.WriteFile(filepath.Join(dir, ".git", "config"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// The --review-pr backstop resolves dispatch_approval_projects from its own
// cwd and the reviewer's dir, like the hook: an "off" project needs no
// approval for a local reviewer, but a review into another project, or for
// another --repo, does.
func TestDispatchReviewPR_PerProjectOff(t *testing.T) {
	base := t.TempDir()
	off := mkCheckout(t, filepath.Join(base, "off"), "git@github.com:me/off.git")
	other := mkCheckout(t, filepath.Join(base, "other"), "git@github.com:me/other.git")
	wt := filepath.Join(off, ".worktrees", "agent-x")
	if err := os.MkdirAll(wt, 0o700); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name      string
		cwd       string
		dir       string
		repo      string
		windowDir string
		wantErr   bool
	}{
		{"cwd and dir in the off project", off, off, "", "", false},
		{"window work dir in the off project", off, off, "", wt, false},
		// A script can cd into the off project first: the window's own
		// stricter project still counts.
		{"window work dir in a stricter project", off, off, "", other, true},
		{"session in a worktree of the off project", wt, wt, "", "", false},
		{"--repo of the off project", wt, off, "me/off", "", false},
		{"dir in another project", off, other, "", "", true},
		{"cwd in another project", other, off, "", "", true},
		{"--repo of another repo", off, off, "me/other", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearApprovals(t)
			t.Chdir(tt.cwd)
			s := &reviewStubs{pr: dispatch.PullRequest{State: "OPEN"}, result: dispatch.Result{WindowID: "@40"}}
			stubReviewDispatch(t, s)
			// --repo reaches fetchPR as given (stubReviewDispatch expects
			// the cwd's slug).
			fetchPR = func(_ string, n int) (dispatch.PullRequest, error) {
				return dispatch.PullRequest{Number: n, State: "OPEN"}, nil
			}
			stubReviewerGate(t, &gateStubs{
				agentSession: true, local: []string{"*"},
				projects: map[string]string{off: "off"}, windowDir: tt.windowDir,
			})
			_, _, err := dispatchReviewPR(DispatchOptions{ReviewPR: 42, Dir: tt.dir, Repo: tt.repo})
			if tt.wantErr {
				if err == nil || !strings.Contains(err.Error(), "no human approval was recorded") {
					t.Fatalf("err = %v, want a refusal", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if s.launched == nil {
				t.Fatal("not launched")
			}
		})
	}
}
