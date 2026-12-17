package cmd

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/dispatch"
	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/state"
)

func stubDuplicate(t *testing.T, groups []fleet.Group, prs string, prErr error) {
	t.Helper()
	stubDuplicateTemplate(t, groups, prs, prErr, "")
}

// stubDuplicateTemplate is stubDuplicate with a dispatch.branch_template
// configured for the target repo (named "backend").
func stubDuplicateTemplate(t *testing.T, groups []fleet.Group, prs string, prErr error, tmpl string) {
	t.Helper()
	og, op, ob := duplicateGroups, duplicateOpenPRs, duplicateBranchPattern
	duplicateGroups = func() []fleet.Group { return groups }
	duplicateOpenPRs = func(string) ([]byte, error) { return []byte(prs), prErr }
	t.Cleanup(dispatch.SetBranchTemplatesForTest(func(string) config.BranchTemplates { return config.BranchTemplates{Issue: tmpl} }))
	duplicateBranchPattern = func(_ string, issue int) *regexp.Regexp {
		return dispatch.IssueBranchPattern("/code/backend", issue)
	}
	t.Cleanup(func() { duplicateGroups, duplicateOpenPRs, duplicateBranchPattern = og, op, ob })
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
			warnDuplicateIssue(&buf, 12, "o/r", "")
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

// TestWarnDuplicateIssueCustomBranch finds issue work on branches that do
// not start with agent/: a live window's recorded --branch name, the repo's
// branch_template name, and a PR GitHub links to the issue.
func TestWarnDuplicateIssueCustomBranch(t *testing.T) {
	live := fleet.Group{Rows: []fleet.Row{
		{AgentState: state.AgentState{WindowID: "@4", Name: "go-engineer", State: "idle", Ticket: 12, Done: true, Branch: "fix/codebuild-oidc"}},
		{AgentState: state.AgentState{WindowID: "@6", Name: "other", State: "working", Ticket: 13, Branch: "fix/unrelated"}},
	}}
	const prs = `[{"number":40,"headRefName":"fix/codebuild-oidc","url":"https://x/40"},
		{"number":41,"headRefName":"feature/backend-12","url":"https://x/41"},
		{"number":42,"headRefName":"feature/backend-123","url":"https://x/42"},
		{"number":43,"headRefName":"chore/whatever","url":"https://x/43","closingIssuesReferences":[{"number":12,"url":"https://github.com/o/r/issues/12"}]},
		{"number":44,"headRefName":"chore/other-repo","url":"https://x/44","closingIssuesReferences":[{"number":12,"url":"https://github.com/o/elsewhere/issues/12"}]},
		{"number":45,"headRefName":"fix/unrelated","url":"https://x/45"},
		{"number":46,"headRefName":"agent/go-engineer/issue-12","url":"https://x/46"}]`

	tests := []struct {
		name    string
		tmpl    string
		want    []string
		notWant []string
	}{
		{"template configured", "feature/{repo}-{issue}", []string{"PR #40", "PR #41", "PR #43", "PR #46"}, []string{"#42", "#44", "#45", "window @4", "@6"}},
		{"no template", "", []string{"PR #40", "PR #43", "PR #46"}, []string{"#41", "#42", "#44", "#45"}},
		{"template without {issue} matches nothing extra", "feature/{repo}", []string{"PR #40"}, []string{"#41", "#42"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stubDuplicateTemplate(t, []fleet.Group{live}, prs, nil, tc.tmpl)
			var buf bytes.Buffer
			warnDuplicateIssue(&buf, 12, "o/r", "")
			out := buf.String()
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("missing %q in %q", w, out)
				}
			}
			for _, w := range tc.notWant {
				if strings.Contains(out, w+" ") || strings.HasSuffix(out, w) || strings.Contains(out, w+"\n") {
					t.Errorf("unexpected %q in %q", w, out)
				}
			}
		})
	}
}

// TestDuplicateOpenPRsTimesOut runs the real lookup against a fake gh that
// hangs, and expects it to give up quickly with an error (so the warning is
// skipped) instead of blocking.
func TestDuplicateOpenPRsTimesOut(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\nexec sleep 30\n"
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	old := duplicateGHTimeout
	duplicateGHTimeout = 200 * time.Millisecond
	t.Cleanup(func() { duplicateGHTimeout = old })

	start := time.Now()
	if _, err := duplicateOpenPRs("o/r"); err == nil {
		t.Fatal("want an error from the hung gh")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("lookup took %v", d)
	}
}
