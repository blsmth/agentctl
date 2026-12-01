package cmd

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/state"
)

func stubDuplicate(t *testing.T, groups []fleet.Group, prs string, prErr error) {
	t.Helper()
	og, op := duplicateGroups, duplicateOpenPRs
	duplicateGroups = func() []fleet.Group { return groups }
	duplicateOpenPRs = func(string) ([]byte, error) { return []byte(prs), prErr }
	t.Cleanup(func() { duplicateGroups, duplicateOpenPRs = og, op })
}

func TestWarnDuplicateIssue(t *testing.T) {
	live := fleet.Group{Rows: []fleet.Row{
		{AgentState: state.AgentState{WindowID: "@4", Name: "go-engineer", State: "working", Ticket: 12}},
		{AgentState: state.AgentState{WindowID: "@5", Name: "old", State: "idle", Ticket: 12, Done: true}},
		{AgentState: state.AgentState{WindowID: "@6", Name: "other", State: "working", Ticket: 13}},
	}}
	const prs = `[{"number":30,"headRefName":"agent/go-engineer/issue-12","url":"https://x/30"},
		{"number":31,"headRefName":"agent/go-engineer/issue-123","url":"https://x/31"},
		{"number":32,"headRefName":"feature/issue-12","url":"https://x/32"}]`

	tests := []struct {
		name    string
		groups  []fleet.Group
		prs     string
		prErr   error
		want    []string
		notWant []string
	}{
		{"live window and PR", []fleet.Group{live}, prs, nil, []string{"window @4", "PR #30"}, []string{"@5", "#31", "#32", "@6"}},
		{"gh failure is silent", []fleet.Group{live}, "", errors.New("boom"), []string{"window @4"}, []string{"PR #"}},
		{"nothing", nil, `[]`, nil, nil, []string{"warning"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stubDuplicate(t, tc.groups, tc.prs, tc.prErr)
			var buf bytes.Buffer
			warnDuplicateIssue(&buf, 12, "o/r")
			out := buf.String()
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("missing %q in %q", w, out)
				}
			}
			for _, w := range tc.notWant {
				if strings.Contains(out, w) {
					t.Errorf("unexpected %q in %q", w, out)
				}
			}
		})
	}
}
