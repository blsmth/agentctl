package dispatch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/ids"
	"github.com/blsmth/agentctl/internal/worktree"
)

// Seams for tests.
var (
	// branchTemplatesFn returns the dispatch.branch_template settings for a
	// repository root.
	branchTemplatesFn = config.BranchTemplatesFor
	// branchExistsFn reports where a branch already exists ("" for nowhere).
	branchExistsFn = worktree.BranchExists
	// repoRootFn is the main repository root of a launch dir.
	repoRootFn = worktree.MainRepoRoot
	// newBranchSlug is the 8-hex-char suffix of a ticketless launch.
	newBranchSlug = func() string { return ids.NewUUID()[:8] }
)

// branchPlan is the git branch a worktree launch runs on and where its
// worktree goes.
type branchPlan struct {
	// name is the branch the worktree checks out (and a worker pushes).
	name string
	// dirKey names the worktree directory (worktree.CreateAt): the built-in
	// agent/<agent>/... name even when name is custom, so worktree paths
	// stay agent-<agent>-issue-<N> whatever the pushed branch is called.
	dirKey string
	// mustBeNew is set for a configured or --branch name: the launch fails
	// rather than check out a branch (or worktree) that already exists.
	mustBeNew bool
}

// planBranch resolves the worktree branch for req, in order:
//
//   - req.Branch (cron's cron/<job>-<time> names) as is;
//   - req.NewBranch (dispatch --branch), validated, and never for a PR review;
//   - a PR review keeps agent/<agent>/review-pr-<N>-<slug>: it is never pushed;
//   - dispatch.branch_template (issue) or dispatch.adhoc_branch_template
//     (ticketless, falling back to branch_template) from the target repo's
//     config over the global one (config.BranchTemplatesFor);
//   - otherwise the built-in agent/<agent>/{issue-N,adhoc-<slug>,session-<slug>}.
func planBranch(req Request) (branchPlan, error) {
	if req.Branch != "" {
		return branchPlan{name: req.Branch, dirKey: req.Branch}, nil
	}
	slug := newBranchSlug()
	def := defaultBranch(req, slug)
	if req.NewBranch != "" {
		if req.ReviewPR != nil {
			return branchPlan{}, errors.New("--branch does not apply to a PR review (its branch is never pushed)")
		}
		if err := worktree.ValidateBranchName(req.NewBranch); err != nil {
			return branchPlan{}, fmt.Errorf("--branch: %w", err)
		}
		return branchPlan{name: req.NewBranch, dirKey: def, mustBeNew: true}, nil
	}
	if req.ReviewPR != nil {
		return branchPlan{name: def, dirKey: def}, nil
	}
	root := repoRootFn(req.WorkDir)
	tmpls := branchTemplatesFn(root)
	key, tmpl := "dispatch.branch_template", tmpls.Issue
	if req.Ticket <= 0 && tmpls.Adhoc != "" {
		key, tmpl = "dispatch.adhoc_branch_template", tmpls.Adhoc
	}
	if tmpl == "" {
		return branchPlan{name: def, dirKey: def}, nil
	}
	name, err := renderBranchTemplate(tmpl, branchVars{
		Agent: req.AgentName, Repo: filepath.Base(root), Issue: req.Ticket, Slug: slug,
	})
	if err != nil {
		return branchPlan{}, fmt.Errorf("%s %q: %w", key, tmpl, err)
	}
	return branchPlan{name: name, dirKey: def, mustBeNew: true}, nil
}

// defaultBranch is the built-in branch name for req. Ticket dispatches get a
// stable issue-N name (re-dispatching an issue reuses its worktree); other
// launches get slug, so concurrent ones never share a worktree. A bare
// (interactive) session is named session-<slug>; every other ticketless
// launch keeps the historical "adhoc-" prefix.
func defaultBranch(req Request, slug string) string {
	if req.Ticket > 0 {
		return fmt.Sprintf("agent/%s/issue-%d", req.AgentName, req.Ticket)
	}
	if req.ReviewPR != nil {
		// Suffixed so a second review of the same PR never shares a live
		// reviewer's worktree.
		return fmt.Sprintf("agent/%s/review-pr-%d-%s", req.AgentName, req.ReviewPR.Number, slug)
	}
	if req.Mode == ModeBare {
		return fmt.Sprintf("agent/%s/session-%s", req.AgentName, slug)
	}
	return fmt.Sprintf("agent/%s/adhoc-%s", req.AgentName, slug)
}

// branchVars are the values a branch template's placeholders take.
type branchVars struct {
	Agent string
	Repo  string // the repository directory's base name
	Issue int    // 0 for a ticketless launch
	Slug  string // 8 hex chars, fresh per launch
}

// BranchPlaceholders are the placeholders a dispatch.branch_template may use.
var BranchPlaceholders = []string{"{agent}", "{repo}", "{issue}", "{slug}"}

var placeholderRE = regexp.MustCompile(`\{[^{}]*\}`)

// renderBranchTemplate fills tmpl's placeholders from v and validates the
// result as a branch name (worktree.ValidateBranchName). {issue} in a
// ticketless launch renders as the slug, so "feature/{repo}-{issue}" never
// yields "feature/repo-0" or "feature/repo-". {agent} and {repo} are reduced
// to [A-Za-z0-9._-]: a repo directory name is not trusted to be ref-safe.
// An unknown placeholder is an error.
func renderBranchTemplate(tmpl string, v branchVars) (string, error) {
	issue := v.Slug
	if v.Issue > 0 {
		issue = strconv.Itoa(v.Issue)
	}
	values := map[string]string{
		"{agent}": refComponent(v.Agent),
		"{repo}":  refComponent(v.Repo),
		"{issue}": issue,
		"{slug}":  v.Slug,
	}
	var unknown []string
	out := placeholderRE.ReplaceAllStringFunc(tmpl, func(p string) string {
		if val, ok := values[p]; ok {
			return val
		}
		unknown = append(unknown, p)
		return p
	})
	if len(unknown) > 0 {
		return "", fmt.Errorf("unknown placeholder %s (known: %s)", strings.Join(unknown, ", "), strings.Join(BranchPlaceholders, " "))
	}
	if err := worktree.ValidateBranchName(out); err != nil {
		return "", err
	}
	return out, nil
}

var nonRefRE = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// refComponent reduces s to a ref-safe path component.
func refComponent(s string) string {
	return strings.Trim(nonRefRE.ReplaceAllString(s, "-"), "-.")
}

// checkNewBranch refuses a launch whose custom branch (branchPlan.mustBeNew)
// already exists locally or on origin, or whose worktree directory is already
// there: reusing either would put the worker on someone else's work.
func checkNewBranch(repoDir string, b branchPlan) error {
	if !b.mustBeNew {
		return nil
	}
	if where := branchExistsFn(repoDir, b.name); where != "" {
		return fmt.Errorf("branch %s already exists %s; pass --branch with a new name, or delete the branch first", b.name, where)
	}
	if path, ok := plannedWorktreeFn(repoDir, b.dirKey); ok {
		if _, err := os.Lstat(path); err == nil {
			return fmt.Errorf("worktree %s already exists from an earlier launch (see agentctl cleanup); it is not reused for the new branch %s", path, b.name)
		}
	}
	return nil
}

// IssueBranchPattern matches the branch names an issue launch for issue
// into the repository at repoRoot is created on: the built-in
// agent/<agent>/issue-<N>, and the name the repo's dispatch.branch_template
// renders for issue (any {agent}, any {slug}). Callers that look for an
// issue's existing work (duplicate-dispatch warnings) match on it instead of
// assuming the agent/ prefix. A --branch name cannot be predicted: match
// those on the launch record (windowstate Ticket and Branch) instead.
func IssueBranchPattern(repoRoot string, issue int) *regexp.Regexp {
	alts := []string{`agent/[^/]+/issue-` + strconv.Itoa(issue)}
	// Only a template naming {issue} says which issue a branch is for.
	if tmpl := branchTemplatesFn(repoRoot).Issue; strings.Contains(tmpl, "{issue}") && !placeholderRE.MatchString(strings.NewReplacer("{agent}", "", "{repo}", "", "{issue}", "", "{slug}", "").Replace(tmpl)) {
		values := map[string]string{
			"{agent}": `[A-Za-z0-9._-]+`,
			"{repo}":  regexp.QuoteMeta(refComponent(filepath.Base(repoRoot))),
			"{issue}": strconv.Itoa(issue),
			"{slug}":  `[0-9a-f]{8}`,
		}
		var b strings.Builder
		last := 0
		for _, loc := range placeholderRE.FindAllStringIndex(tmpl, -1) {
			b.WriteString(regexp.QuoteMeta(tmpl[last:loc[0]]))
			b.WriteString(values[tmpl[loc[0]:loc[1]]])
			last = loc[1]
		}
		b.WriteString(regexp.QuoteMeta(tmpl[last:]))
		alts = append(alts, b.String())
	}
	return regexp.MustCompile(`^(?:` + strings.Join(alts, "|") + `)$`)
}

// SetBranchTemplatesForTest replaces the branch-template lookup and returns
// a func restoring it. Only for tests in other packages.
func SetBranchTemplatesForTest(fn func(repoRoot string) config.BranchTemplates) (restore func()) {
	prev := branchTemplatesFn
	branchTemplatesFn = fn
	return func() { branchTemplatesFn = prev }
}
