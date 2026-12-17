package dispatchapproval

import (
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
		{"--review-pr 4 --dir /tmp", false},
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
