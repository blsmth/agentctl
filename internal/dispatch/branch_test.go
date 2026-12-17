package dispatch

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/tmux/launchtest"
)

func TestRenderBranchTemplate(t *testing.T) {
	issue := branchVars{Agent: "python-engineer", Repo: "apppack-backend", Issue: 275, Slug: "83588f6f"}
	adhoc := branchVars{Agent: "python-engineer", Repo: "apppack-backend", Slug: "83588f6f"}
	tests := []struct {
		name    string
		tmpl    string
		v       branchVars
		want    string
		wantErr string
	}{
		{"issue", "feature/{repo}-{issue}", issue, "feature/apppack-backend-275", ""},
		{"all placeholders", "{agent}/{repo}/{issue}-{slug}", issue, "python-engineer/apppack-backend/275-83588f6f", ""},
		{"adhoc slug", "feature/{repo}-{slug}", adhoc, "feature/apppack-backend-83588f6f", ""},
		{"issue in a ticketless launch renders the slug", "feature/{repo}-{issue}", adhoc, "feature/apppack-backend-83588f6f", ""},
		{"no placeholders", "fix/codebuild-oidc", issue, "fix/codebuild-oidc", ""},
		{"repo name sanitized", "feature/{repo}", branchVars{Repo: "my repo;$(id)"}, "feature/my-repo-id", ""},
		{"unknown placeholder", "feature/{title}", issue, "", "unknown placeholder {title}"},
		{"unbalanced brace", "feature/{repo", issue, "", "not allowed"},
		{"empty repo leaves an empty component", "feature/{repo}", branchVars{Repo: "..."}, "", "empty path component"},
		{"leading dash", "-{repo}", issue, "", "must not start with '-'"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := renderBranchTemplate(tc.tmpl, tc.v)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("renderBranchTemplate(%q) = %q, %v; want error containing %q", tc.tmpl, got, err, tc.wantErr)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("renderBranchTemplate(%q) = %q, %v; want %q", tc.tmpl, got, err, tc.want)
			}
		})
	}
}

// stubBranchSeams pins the repo root, slug and templates planBranch reads.
func stubBranchSeams(t *testing.T, tmpls config.BranchTemplates) {
	t.Helper()
	prevT, prevRoot, prevSlug := branchTemplatesFn, repoRootFn, newBranchSlug
	branchTemplatesFn = func(root string) config.BranchTemplates {
		if root != "/code/apppack-backend" {
			t.Errorf("branch templates read for %q", root)
		}
		return tmpls
	}
	repoRootFn = func(string) string { return "/code/apppack-backend" }
	newBranchSlug = func() string { return "83588f6f" }
	t.Cleanup(func() { branchTemplatesFn, repoRootFn, newBranchSlug = prevT, prevRoot, prevSlug })
}

func TestPlanBranch(t *testing.T) {
	pr := samplePullRequest()
	both := config.BranchTemplates{Issue: "feature/{repo}-{issue}", Adhoc: "chore/{repo}-{slug}"}
	issueOnly := config.BranchTemplates{Issue: "feature/{repo}-{issue}"}
	tests := []struct {
		name    string
		tmpls   config.BranchTemplates
		req     Request
		want    branchPlan
		wantErr string
	}{
		{"no config: issue", config.BranchTemplates{}, Request{AgentName: "eng", Mode: ModeDispatch, Ticket: 12},
			branchPlan{name: "agent/eng/issue-12", dirKey: "agent/eng/issue-12"}, ""},
		{"no config: adhoc", config.BranchTemplates{}, Request{AgentName: "eng", Mode: ModeAdhoc},
			branchPlan{name: "agent/eng/adhoc-83588f6f", dirKey: "agent/eng/adhoc-83588f6f"}, ""},
		{"no config: session", config.BranchTemplates{}, Request{AgentName: "eng", Mode: ModeBare},
			branchPlan{name: "agent/eng/session-83588f6f", dirKey: "agent/eng/session-83588f6f"}, ""},
		{"template: issue", both, Request{AgentName: "eng", Mode: ModeDispatch, Ticket: 12},
			branchPlan{name: "feature/apppack-backend-12", dirKey: "agent/eng/issue-12", mustBeNew: true}, ""},
		{"template: adhoc uses the adhoc template", both, Request{AgentName: "eng", Mode: ModeAdhoc},
			branchPlan{name: "chore/apppack-backend-83588f6f", dirKey: "agent/eng/adhoc-83588f6f", mustBeNew: true}, ""},
		{"template: session falls back to the issue template", issueOnly, Request{AgentName: "eng", Mode: ModeBare},
			branchPlan{name: "feature/apppack-backend-83588f6f", dirKey: "agent/eng/session-83588f6f", mustBeNew: true}, ""},
		{"template: review keeps the agent scheme", both, Request{AgentName: "code-reviewer", Mode: ModeReviewPR, ReviewPR: &pr},
			branchPlan{name: "agent/code-reviewer/review-pr-42-83588f6f", dirKey: "agent/code-reviewer/review-pr-42-83588f6f"}, ""},
		{"--branch wins over the template", both, Request{AgentName: "eng", Mode: ModeDispatch, Ticket: 12, NewBranch: "fix/foo"},
			branchPlan{name: "fix/foo", dirKey: "agent/eng/issue-12", mustBeNew: true}, ""},
		{"--branch without config", config.BranchTemplates{}, Request{AgentName: "eng", Mode: ModeAdhoc, NewBranch: "fix/foo"},
			branchPlan{name: "fix/foo", dirKey: "agent/eng/adhoc-83588f6f", mustBeNew: true}, ""},
		{"--branch invalid", both, Request{AgentName: "eng", Mode: ModeAdhoc, NewBranch: "fix/$(id)"},
			branchPlan{}, "--branch: branch name"},
		{"--branch on a review", both, Request{AgentName: "code-reviewer", Mode: ModeReviewPR, ReviewPR: &pr, NewBranch: "fix/foo"},
			branchPlan{}, "does not apply to a PR review"},
		{"cron Branch names the dir too", both, Request{AgentName: "eng", Mode: ModeAdhoc, Branch: "cron/nightly-20261217-0300"},
			branchPlan{name: "cron/nightly-20261217-0300", dirKey: "cron/nightly-20261217-0300"}, ""},
		{"bad template fails the launch", config.BranchTemplates{Issue: "feature/{nope}"}, Request{AgentName: "eng", Mode: ModeDispatch, Ticket: 12},
			branchPlan{}, `dispatch.branch_template "feature/{nope}": unknown placeholder`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stubBranchSeams(t, tc.tmpls)
			got, err := planBranch(tc.req)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("planBranch = %+v, %v; want error containing %q", got, err, tc.wantErr)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("planBranch = %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}

func TestCheckNewBranch(t *testing.T) {
	repo := t.TempDir()
	existingDir := filepath.Join(repo, ".worktrees", "agent-eng-issue-7")
	if err := os.MkdirAll(existingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	prevExists, prevPlanned := branchExistsFn, plannedWorktreeFn
	branchExistsFn = func(_, b string) string {
		if b == "feature/taken" {
			return "on origin"
		}
		return ""
	}
	plannedWorktreeFn = func(_, key string) (string, bool) {
		return filepath.Join(repo, ".worktrees", strings.ReplaceAll(key, "/", "-")), true
	}
	t.Cleanup(func() { branchExistsFn, plannedWorktreeFn = prevExists, prevPlanned })

	tests := []struct {
		name    string
		b       branchPlan
		wantErr string
	}{
		{"default scheme is never checked", branchPlan{name: "feature/taken", dirKey: "agent/eng/issue-7"}, ""},
		{"new name", branchPlan{name: "feature/new", dirKey: "agent/eng/issue-8", mustBeNew: true}, ""},
		{"branch exists", branchPlan{name: "feature/taken", dirKey: "agent/eng/issue-8", mustBeNew: true}, "branch feature/taken already exists on origin"},
		{"worktree dir exists", branchPlan{name: "feature/new", dirKey: "agent/eng/issue-7", mustBeNew: true}, "already exists from an earlier launch"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := checkNewBranch(repo, tc.b)
			if tc.wantErr == "" {
				if err != nil {
					t.Errorf("checkNewBranch = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("checkNewBranch = %v, want error containing %q", err, tc.wantErr)
			}
		})
	}
}

// gitInitProject makes dir a git repository with one commit.
func gitInitProject(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.email=t@example.com", "-c", "user.name=T", "commit", "-q", "--allow-empty", "-m", "init"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// TestLaunchBranchTemplate is the end-to-end check: a repo's
// dispatch.branch_template names the worktree branch, the worktree keeps
// its agent-<agent>-issue-<N> directory, the finishing steps push the
// configured name, a second launch onto the same name fails, and --branch
// overrides the template.
func TestLaunchBranchTemplate(t *testing.T) {
	env := setupGolden(t, goldenConfig)
	setContextStore(t)
	gitInitProject(t, env.Project)
	if err := os.WriteFile(filepath.Join(env.Project, ".agentctl", "config.json"),
		[]byte(`{"dispatch":{"branch_template":"feature/{repo}-{issue}"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Base(env.Project)
	yes := true
	issueReq := Request{
		AgentName: "golden", Mode: ModeDispatch, Ticket: 12, TicketTitle: "Fix it", TicketBody: "body",
		WorkDir: env.Project, RepoSlug: "o/r", UseWorktree: &yes, Background: true,
	}

	rec := launchtest.Capture(t)
	res, err := Launch(issueReq)
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	wantBranch := "feature/" + repo + "-12"
	if res.Branch != wantBranch {
		t.Errorf("Result.Branch = %q, want %q", res.Branch, wantBranch)
	}
	if filepath.Base(res.WorkDir) != "agent-golden-issue-12" {
		t.Errorf("worktree dir = %q, want .../agent-golden-issue-12", res.WorkDir)
	}
	out, err := exec.Command("git", "-C", res.WorkDir, "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil || strings.TrimSpace(string(out)) != wantBranch {
		t.Errorf("worktree HEAD = %q (%v), want %q", out, err, wantBranch)
	}
	l := rec.Only()
	prompt := launchedSystemFile(t, l) + launchedMessage(t, l)
	if !strings.Contains(prompt, "git push -u origin "+wantBranch) {
		t.Errorf("finishing steps do not push %s:\n%s", wantBranch, prompt)
	}
	if strings.Contains(prompt, "agent/golden/issue-12") {
		t.Errorf("prompt still names the agent/ branch:\n%s", prompt)
	}

	// The same issue again: the configured name exists, so no reuse.
	if _, err := Launch(issueReq); err == nil || !strings.Contains(err.Error(), "already exists locally") {
		t.Errorf("second Launch = %v, want a branch-exists error", err)
	}

	// --branch overrides the template outright.
	adhoc := Request{
		AgentName: "golden", Mode: ModeAdhoc, CustomPrompt: "hi", NewBranch: "fix/foo",
		WorkDir: env.Project, RepoSlug: "o/r", UseWorktree: &yes, Background: true,
	}
	res, err = Launch(adhoc)
	if err != nil {
		t.Fatalf("Launch --branch: %v", err)
	}
	if res.Branch != "fix/foo" || !strings.HasPrefix(filepath.Base(res.WorkDir), "agent-golden-adhoc-") {
		t.Errorf("--branch launch: branch %q dir %q", res.Branch, res.WorkDir)
	}
}

// TestLaunchNoBranchTemplateUnchanged pins today's names when nothing is
// configured.
func TestLaunchNoBranchTemplateUnchanged(t *testing.T) {
	env := setupGolden(t, goldenConfig)
	setContextStore(t)
	gitInitProject(t, env.Project)
	yes := true
	launchtest.Capture(t)
	res, err := Launch(Request{
		AgentName: "golden", Mode: ModeDispatch, Ticket: 12, TicketTitle: "Fix it", TicketBody: "body",
		WorkDir: env.Project, RepoSlug: "o/r", UseWorktree: &yes, Background: true,
	})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if res.Branch != "agent/golden/issue-12" || filepath.Base(res.WorkDir) != "agent-golden-issue-12" {
		t.Errorf("branch %q dir %q", res.Branch, res.WorkDir)
	}
}
