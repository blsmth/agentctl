package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/blsmth/agentctl/internal/fleet"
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
			"--limit", "100", "--json", "number,headRefName,url").Output()
	}
)

// warnDuplicateIssue prints a warning to w when issue already has a live,
// not-done window or an open PR on an agent/*/issue-N branch. It is advisory
// only: it never blocks the dispatch, and a gh failure is skipped silently.
// One `gh pr list` serves the whole check (gh's --head takes an exact branch,
// not a glob, so the agent/*/issue-N match is made on the listing).
func warnDuplicateIssue(w io.Writer, issue int, repoSlug string) {
	for _, line := range duplicateIssueWarnings(issue, repoSlug) {
		fmt.Fprintln(w, "warning: "+line)
	}
}

func duplicateIssueWarnings(issue int, repoSlug string) []string {
	var out []string
	for _, g := range duplicateGroups() {
		meta := fleet.LoadMeta(g)
		for _, r := range g.Rows {
			if r.Shell || r.Done || r.Ticket != issue {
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
		Number      int    `json:"number"`
		HeadRefName string `json:"headRefName"`
		URL         string `json:"url"`
	}
	if json.Unmarshal(raw, &prs) != nil {
		return out
	}
	re := regexp.MustCompile(`^agent/[^/]+/issue-` + fmt.Sprint(issue) + `$`)
	for _, p := range prs {
		if re.MatchString(p.HeadRefName) {
			out = append(out, fmt.Sprintf("issue #%d already has open PR #%d on branch %s (%s)",
				issue, p.Number, p.HeadRefName, strings.TrimSpace(p.URL)))
		}
	}
	return out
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
