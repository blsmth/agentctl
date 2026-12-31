package dispatch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	ctxstore "github.com/blsmth/agentctl/internal/context"
	"github.com/blsmth/agentctl/internal/tmux/launchtest"
)

// launchedMessage returns the first user message a captured Claude launch
// passes: the agent command's last word, which the harness appends.
func launchedMessage(t *testing.T, l launchtest.Launch) string {
	t.Helper()
	argv := fields(t, l.AgentCommand())
	return argv[len(argv)-1]
}

// setContextStore points the context store at a temp dir for one test.
func setContextStore(t *testing.T) {
	t.Helper()
	prev := ctxstore.Dir()
	ctxstore.SetPathForTest(t.TempDir())
	t.Cleanup(func() { ctxstore.SetPathForTest(prev) })
}

// TestPreviewLaunchMatchesLaunch checks `dispatch --print-prompt` cannot
// drift from a real launch: for the same request, PreviewLaunch returns the
// exact system prompt file and first message Launch sends, in every mode,
// with an extended base, shared includes and a ticket spec in play.
func TestPreviewLaunchMatchesLaunch(t *testing.T) {
	no := false
	pr := samplePullRequest()
	reqs := map[string]Request{
		"dispatch":  {Mode: ModeDispatch, Ticket: 7, TicketTitle: "Fix it", TicketBody: "issue body"},
		"adhoc":     {Mode: ModeAdhoc, CustomPrompt: "say hi", PromptKey: "k", ExtraInstructions: "be brief"},
		"cron":      {Mode: ModeAdhoc, CustomPrompt: "nightly", ScheduledBy: "nightly"},
		"review-pr": {Mode: ModeReviewPR, ReviewPR: &pr},
		"bare":      {Mode: ModeBare, CustomPrompt: "hello"},
	}
	for name, r := range reqs {
		t.Run(name, func(t *testing.T) {
			env := setupGolden(t, `{"agents": {"child": {"cross_context": true}}}`)
			setContextStore(t)
			if err := ctxstore.Set(ctxstore.TicketSpecKey("o/r", 7), ctxstore.Entry{Content: "SPEC-TEXT"}); err != nil {
				t.Fatal(err)
			}
			writeFiles(t, filepath.Join(env.Home, ".claude", "agents"), map[string]string{
				"base-eng.md": agentMD("base-eng", "", "", "BASE-TEXT\n@shared/common.md"),
				"child.md":    agentMD("child", "base-eng", "", "CHILD-TEXT"),
			})
			writeFiles(t, filepath.Join(env.Home, ".claude", "shared"), map[string]string{"common.md": "COMMON"})
			req := r
			req.AgentName, req.WorkDir, req.UseWorktree, req.Background, req.RepoSlug = "child", env.Project, &no, true, "o/r"

			rec := launchtest.Capture(t)
			p, err := PreviewLaunch(req)
			if err != nil {
				t.Fatalf("PreviewLaunch: %v", err)
			}
			if n := len(rec.Launches()); n != 0 {
				t.Fatalf("PreviewLaunch launched %d windows", n)
			}
			if _, err := Launch(req); err != nil {
				t.Fatalf("Launch: %v", err)
			}
			l := rec.Only()
			sys := launchedSystemFile(t, l)
			// The nick is the one per-launch value in the system prompt: it
			// is picked at launch (unique among the windows live then), so
			// the preview shows a placeholder in its place.
			if !strings.Contains(p.System, "- Name: "+previewNick+"\n") {
				t.Errorf("preview Session block lacks the nick placeholder:\n%s", p.System)
			}
			p.System = strings.Replace(p.System, "- Name: "+previewNick, "- Name: "+l.Env[EnvNick], 1)
			if p.System != sys {
				t.Errorf("preview system prompt differs from the launch's:\n--- preview\n%s\n--- launch\n%s", p.System, sys)
			}
			if !strings.Contains(p.System, "## Base agent: base-eng") || !strings.Contains(p.System, "COMMON") {
				t.Errorf("system prompt lacks the base or the shared include:\n%s", p.System)
			}
			if p.Message == "" {
				t.Fatal("preview has no first message")
			}
			if got := launchedMessage(t, l); got != p.Message {
				t.Errorf("preview first message differs from the launch's:\n--- preview\n%s\n--- launch\n%s", p.Message, got)
			}
			if name == "dispatch" && !strings.Contains(p.Message, "SPEC-TEXT") {
				t.Errorf("dispatch preview lacks the ticket spec:\n%s", p.Message)
			}
			if p.Base != "base-eng" || p.Harness != "claude" || p.AgentName != "child" ||
				!strings.HasSuffix(p.AgentFile, filepath.Join(".claude", "agents", "child.md")) {
				t.Errorf("preview header = %+v", p)
			}
		})
	}
}

// TestPreviewLaunchWritesNothing checks a worktree preview creates no
// worktree, settings file or prompt file and reports the planned path.
func TestPreviewLaunchWritesNothing(t *testing.T) {
	env := setupGolden(t, goldenConfig)
	setContextStore(t)
	planned := filepath.Join(env.Project, ".worktrees", "agent-golden-issue-7")
	prev := plannedWorktreeFn
	plannedWorktreeFn = func(repoDir, branch string) (string, bool) {
		if repoDir != env.Project || branch != "agent/golden/issue-7" {
			t.Errorf("plannedWorktree(%q, %q)", repoDir, branch)
		}
		return planned, true
	}
	t.Cleanup(func() { plannedWorktreeFn = prev })
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)

	rec := launchtest.Capture(t)
	p, err := PreviewLaunch(Request{
		AgentName: "golden", Mode: ModeDispatch, Ticket: 7, TicketTitle: "Fix it", TicketBody: "body",
		WorkDir: env.Project, RepoSlug: "o/r", Background: true,
	})
	if err != nil {
		t.Fatalf("PreviewLaunch: %v", err)
	}
	if n := len(rec.Launches()); n != 0 {
		t.Errorf("launched %d windows", n)
	}
	if !p.Worktree || p.WorkDir != planned || p.Branch != "agent/golden/issue-7" {
		t.Errorf("site = %q %q worktree=%v", p.WorkDir, p.Branch, p.Worktree)
	}
	if !strings.Contains(p.Message, planned) {
		t.Errorf("first message does not name the planned worktree:\n%s", p.Message)
	}
	if p.Model != "opus" || p.Role != RoleWorker || p.Mode != ModeDispatch {
		t.Errorf("header = %+v", p)
	}
	for _, dir := range []string{planned, filepath.Join(env.Project, ".agentctl", "settings")} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("%s exists after a preview (err %v)", dir, err)
		}
	}
	if entries, _ := os.ReadDir(tmp); len(entries) != 0 {
		t.Errorf("preview wrote temp files: %v", entries)
	}
}
