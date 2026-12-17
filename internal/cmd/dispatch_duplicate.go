package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/blsmth/agentctl/internal/dispatch"
	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/worktree"
)

// duplicateGHTimeout bounds the gh call so a hung gh cannot stall a dispatch.
var duplicateGHTimeout = 8 * time.Second

// Seams for tests: the live fleet and the open-PR lookup.
var (
	duplicateGroups = func() []fleet.Group { return liveGroups() }
	// duplicateOpenPRs returns `gh pr list --json number,headRefName,url`
	// output for the repo's open PRs.
	duplicateOpenPRs = func(repoSlug string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), duplicateGHTimeout)
		defer cancel()
		return exec.CommandContext(ctx, "gh", "pr", "list", "--repo", repoSlug, "--state", "open",
			"--limit", "100", "--json", "number,headRefName,url,closingIssuesReferences").Output()
	}
	// duplicateBranchPattern matches the branch names an issue launch into
	// workDir's repository is created on (dispatch.IssueBranchPattern).
	duplicateBranchPattern = func(workDir string, issue int) *regexp.Regexp {
		if workDir == "" {
			workDir, _ = os.Getwd()
		}
		return dispatch.IssueBranchPattern(worktree.MainRepoRoot(workDir), issue)
	}
)

// warnDuplicateIssue prints a warning to w when issue already has a live,
// not-done window or an open PR (see duplicateIssueWarnings). It is advisory
// only: it never blocks the dispatch, and a gh failure is skipped silently.
func warnDuplicateIssue(w io.Writer, issue int, repoSlug, workDir string) {
	for _, line := range duplicateIssueWarnings(issue, repoSlug, workDir) {
		fmt.Fprintln(w, "warning: "+line)
	}
}

// duplicateIssueWarnings lists issue's existing work: live, not-done windows
// launched for it, and open PRs that are its work. A PR counts when GitHub
// links it to the issue (closingIssuesReferences, from "Closes #N"), when its
// head branch is one a window launched for the issue recorded (so a --branch
// or dispatch.branch_template name is found without parsing it), or when the
// head branch matches the issue's built-in or templated name
// (duplicateBranchPattern). One `gh pr list` serves the whole check (gh's
// --head takes an exact branch, not a pattern).
func duplicateIssueWarnings(issue int, repoSlug, workDir string) []string {
	var out []string
	issueBranches := map[string]bool{}
	for _, g := range duplicateGroups() {
		meta := fleet.LoadMeta(g)
		for _, r := range g.Rows {
			if r.Shell || r.Ticket != issue {
				continue
			}
			if r.Branch != "" {
				issueBranches[r.Branch] = true
			}
			if r.Done {
				continue
			}
			m := meta[r.WindowID]
			msg := fmt.Sprintf("issue #%d already has a live window %s (%s, %s)", issue, r.WindowID, r.Name, r.State)
			if m.ParentTrusted() {
				msg += fmt.Sprintf("; dispatched by %s (session %s)", m.SpawnedBy, m.SpawnedBySession)
			}
			if m.PRURL != "" {
				msg += "; PR " + m.PRURL
			}
			out = append(out, msg)
		}
	}
	if repoSlug == "" {
		return out
	}
	raw, err := duplicateOpenPRs(repoSlug)
	if err != nil {
		return out
	}
	var prs []struct {
		Number      int               `json:"number"`
		HeadRefName string            `json:"headRefName"`
		URL         string            `json:"url"`
		Closes      []closingIssueRef `json:"closingIssuesReferences"`
	}
	if json.Unmarshal(raw, &prs) != nil {
		return out
	}
	re := duplicateBranchPattern(workDir, issue)
	for _, p := range prs {
		if issueBranches[p.HeadRefName] || re.MatchString(p.HeadRefName) || closesIssue(p.Closes, issue, repoSlug) {
			out = append(out, fmt.Sprintf("issue #%d already has open PR #%d on branch %s (%s)",
				issue, p.Number, p.HeadRefName, strings.TrimSpace(p.URL)))
		}
	}
	return out
}

// closingIssueRef is an issue a PR closes, from gh's closingIssuesReferences.
type closingIssueRef struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
}

// closesIssue reports whether refs name issue in repoSlug. A PR may close an
// issue with the same number in another repository, so a URL must match.
func closesIssue(refs []closingIssueRef, issue int, repoSlug string) bool {
	for _, c := range refs {
		if c.Number == issue && (c.URL == "" || strings.Contains(c.URL, "/"+repoSlug+"/issues/")) {
			return true
		}
	}
	return false
}

// duplicateRepoSlug is the repo the dispatch targets, or "" when it cannot be
// resolved (the dispatch itself reports that).
func duplicateRepoSlug(workDir, repo string) string {
	slug, err := resolveDispatchRepo(workDir, repo)
	if err != nil {
		return ""
	}
	return slug
}
