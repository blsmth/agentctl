package dispatch

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/harness"
	"github.com/blsmth/agentctl/internal/tmux/launchtest"
	"github.com/blsmth/agentctl/internal/windowstate"
)

// pinNick makes PickNick pick want, with taken already held by live windows
// (the random generator offers the taken ones first).
func pinNick(t *testing.T, want string, taken ...string) {
	t.Helper()
	picks := append(append([]string{}, taken...), want)
	n := 0
	t.Cleanup(SetRandomWordsForTest(func() string { p := picks[min(n, len(picks)-1)]; n++; return p }))
	live := map[string]bool{}
	for _, k := range taken {
		live[k] = true
	}
	t.Cleanup(SetLiveNicksForTest(func() map[string]bool { return live }))
}

// TestLaunchWorktreeNick: a worktree dispatch gets a nick free of the live
// ones, its -n name is <worktree-slug>-<nick>, and the nick reaches the
// window env, windowstate, the Result and the prompt's Session block.
func TestLaunchWorktreeNick(t *testing.T) {
	env := setupGolden(t, goldenConfig)
	setContextStore(t)
	gitInitProject(t, env.Project)
	pinNick(t, "proud-raven", "warm-wren")
	yes := true
	rec := launchtest.Capture(t)
	res, err := Launch(Request{
		AgentName: "golden", Mode: ModeDispatch, Ticket: 12, TicketTitle: "Fix it", TicketBody: "body",
		WorkDir: env.Project, RepoSlug: "o/r", UseWorktree: &yes, Background: true,
	})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if filepath.Base(res.WorkDir) != "agent-golden-issue-12" {
		t.Fatalf("worktree dir = %q, want .../agent-golden-issue-12", res.WorkDir)
	}
	const wantName = "agent-golden-issue-12-proud-raven"
	if res.Nick != "proud-raven" || res.SessionName != wantName {
		t.Errorf("Result nick %q name %q, want proud-raven, %s", res.Nick, res.SessionName, wantName)
	}
	l := rec.Only()
	if got := l.Env[EnvNick]; got != "proud-raven" {
		t.Errorf("%s = %q, want proud-raven", EnvNick, got)
	}
	if !strings.Contains(l.Command, "-n '"+wantName+"'") {
		t.Errorf("command does not pass -n %s:\n%s", wantName, l.Command)
	}
	ws, err := windowstate.Read("@9001")
	if err != nil {
		t.Fatal(err)
	}
	if ws.Nick != "proud-raven" || ws.SessionName != wantName {
		t.Errorf("windowstate nick %q name %q", ws.Nick, ws.SessionName)
	}
	if sys := launchedSystemFile(t, l); !strings.Contains(sys, "## Session\n\n- Name: proud-raven\n") {
		t.Errorf("system prompt Session block lacks the nick:\n%s", sys)
	}
}

// TestLaunchNonWorktreeNick: every non-worktree mode (ad-hoc, bare,
// orchestrator/human, scheduled) gets a nick, in env and windowstate, as the
// tail of its <agent>-<project>-<N>-<nick> name.
func TestLaunchNonWorktreeNick(t *testing.T) {
	no := false
	tests := []struct {
		name string
		req  Request
	}{
		{"adhoc", Request{AgentName: "golden", Mode: ModeAdhoc, CustomPrompt: "hi", RepoSlug: "o/r", UseWorktree: &no, Background: true}},
		{"bare", Request{AgentName: "golden", Mode: ModeBare, UseWorktree: &no, Background: true}},
		{"scheduled", Request{AgentName: "golden", Mode: ModeAdhoc, CustomPrompt: "hi", RepoSlug: "o/r", UseWorktree: &no, Background: true, ScheduledBy: "nightly", Detached: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := setupGolden(t, goldenConfig)
			pinNick(t, "tidy-tulip")
			rec := launchtest.Capture(t)
			req := tt.req
			req.WorkDir = env.Project
			res, err := Launch(req)
			if err != nil {
				t.Fatalf("Launch: %v", err)
			}
			if res.Nick != "tidy-tulip" || !strings.HasSuffix(res.SessionName, "-1-tidy-tulip") {
				t.Errorf("Result nick %q name %q", res.Nick, res.SessionName)
			}
			if got := rec.Only().Env[EnvNick]; got != "tidy-tulip" {
				t.Errorf("%s = %q", EnvNick, got)
			}
			if ws, _ := windowstate.Read("@9001"); ws.Nick != "tidy-tulip" {
				t.Errorf("windowstate nick = %q", ws.Nick)
			}
		})
	}
}

// TestLongSessionNameArgv: a worktree slug plus nick past 60 characters
// reaches claude's -n whole: nothing on agentctl's side shortens it.
func TestLongSessionNameArgv(t *testing.T) {
	work := "/r/proj/.worktrees/agent-terraform-engineer-review-pr-1234-5641d6c3"
	name := SessionNameFor("terraform-engineer", "terraform-engineer:4", work, "/r/proj", true, "patient-glacier")
	if len(name) < 60 {
		t.Fatalf("name %q is %d chars, want >= 60 for this test", name, len(name))
	}
	inv := BaseInvocation("terraform-engineer", name, config.AgentConfig{}, harness.Prepared{})
	cmd, err := harness.For(harness.Claude).Command(inv)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(cmd, "-n '"+name+"'") {
		t.Errorf("command does not carry the full -n name %q:\n%s", name, cmd)
	}
}
