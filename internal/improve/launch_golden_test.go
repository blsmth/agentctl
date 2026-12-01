package improve

import (
	"errors"
	"github.com/blsmth/agentctl/internal/dispatch"
	"github.com/blsmth/agentctl/internal/improverun"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blsmth/agentctl/internal/sessions"
	"github.com/blsmth/agentctl/internal/tmux/launchtest"
)

// TestLaunchSessionGolden pins the claude command line and window env of an
// improvement session . It exists to
// prove the harness refactor changed nothing for Claude; regenerate with
// AGENTCTL_UPDATE_GOLDEN=1 only for an intended change.
func TestLaunchSessionGolden(t *testing.T) {
	t.Cleanup(dispatch.SetRandomWordsForTest(func() string { return "jolly-clarke" }))
	env := launchtest.Setup(t, "", map[string]string{
		"golden": "---\nname: golden\ndescription: golden test agent\n---\nYou are the golden test agent.\n",
	})
	launchtest.WriteConfig(t, `{"agents": {"golden": {"model": "opus", "effort_level": "high", "dir": "`+env.Project+`"}}}`)
	rec := launchtest.Capture(t)
	if err := LaunchSession("golden", "", ""); err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}
	l := rec.Only()
	got := env.Normalize(l.Render()+launchtest.WindowRecord("@9001"), launchtest.BinPair(l)...)
	launchtest.CheckGolden(t, filepath.Join("testdata", "golden", "improve.txt"), got)
	if w := rec.Watches(); !slices.Equal(w, []string{"@9001"}) {
		t.Errorf("launch watcher started for %v, want [@9001]", w)
	}
}

// TestLaunchSessionWorkDir pins where the session starts when the agent has no
// dir of its own: the caller's directory, never the agent file's folder.
func TestLaunchSessionWorkDir(t *testing.T) {
	env := launchtest.Setup(t, "", map[string]string{
		"golden": "---\nname: golden\ndescription: golden test agent\n---\nYou are the golden test agent.\n",
	})
	launchtest.WriteConfig(t, `{"agents": {"golden": {"model": "opus"}}}`)
	caller := t.TempDir()
	rec := launchtest.Capture(t)
	if err := LaunchSession("golden", "", caller); err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}
	l := rec.Only()
	i := slices.Index(l.Argv, "-c")
	if i < 0 || i+1 >= len(l.Argv) || l.Argv[i+1] != caller {
		t.Fatalf("new-window -c = %v, want %q", l.Argv, caller)
	}
	if got := l.Env["AGENTCTL_WORKING_DIR"]; got != caller {
		t.Errorf("AGENTCTL_WORKING_DIR = %q, want %q", got, caller)
	}
	_ = env
}

// TestRunUnfocusedModelOverrideGolden pins `agentctl improve --model sonnet`
// as the CLI runs it: the window opens unfocused (no focus switch) and the
// launch passes the override as `--model` after `--agent`, replacing the
// agent's configured "opus". Compared with improve.txt (the popup, focused),
// the only differences are the new-window focus flag and the model.
func TestRunUnfocusedModelOverrideGolden(t *testing.T) {
	t.Cleanup(dispatch.SetRandomWordsForTest(func() string { return "jolly-clarke" }))
	env := launchtest.Setup(t, "", map[string]string{
		"golden": "---\nname: golden\ndescription: golden test agent\nmodel: haiku\n---\nYou are the golden test agent.\n",
	})
	launchtest.WriteConfig(t, `{"agents": {"golden": {"model": "opus", "effort_level": "high", "dir": "`+env.Project+`"}}}`)
	rec := launchtest.Capture(t)
	if err := Run(Options{Agent: "golden", Model: "sonnet"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	l := rec.Only()
	got := env.Normalize(l.Render()+launchtest.WindowRecord("@9001"), launchtest.BinPair(l)...)
	launchtest.CheckGolden(t, filepath.Join("testdata", "golden", "improve_cli.txt"), got)
	if !strings.Contains(l.AgentCommand(), "--model 'sonnet'") || strings.Contains(l.AgentCommand(), "opus") {
		t.Errorf("command = %s, want --model sonnet only", l.AgentCommand())
	}
}

func TestRunDryRunLaunchesNothing(t *testing.T) {
	env := launchtest.Setup(t, "", map[string]string{
		"golden": "---\nname: golden\ndescription: golden test agent\n---\nYou are the golden test agent.\n",
	})
	launchtest.WriteConfig(t, `{"agents": {"golden": {"dir": "`+env.Project+`"}}}`)
	rec := launchtest.Capture(t)
	var out strings.Builder
	if err := Run(Options{Agent: "golden", Theme: "terse replies", DryRun: true, Out: &out}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if n := len(rec.Launches()); n != 0 {
		t.Errorf("dry run launched %d window(s)", n)
	}
	for _, want := range []string{"EVIDENCE (agent golden", "--- PROMPT ---", sessions.ImprovePromptHeader, "terse replies"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("dry-run output missing %q", want)
		}
	}
}

func TestRunFleetDryRunUsesFleetHeader(t *testing.T) {
	env := launchtest.Setup(t, "", map[string]string{
		"fleet-improver": "---\nname: fleet-improver\ndescription: orchestrator\n---\nYou orchestrate.\n",
	})
	launchtest.WriteConfig(t, `{"agents": {"fleet-improver": {"dir": "`+env.Project+`"}}}`)
	var out strings.Builder
	if err := Run(Options{Fleet: true, DryRun: true, Out: &out}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(out.String(), sessions.FleetImprovePromptHeader) || !strings.Contains(out.String(), "every agent") {
		t.Errorf("fleet output:\n%s", out.String())
	}
}

// TestCronFleetImproveGolden pins the invocation a cron improve job produces:
// fleet mode on the default fleet-improver agent, unattended (worker permission
// mode auto), unfocused, in the job's directory, with the job's model.
func TestCronFleetImproveGolden(t *testing.T) {
	t.Cleanup(dispatch.SetRandomWordsForTest(func() string { return "jolly-clarke" }))
	env := launchtest.Setup(t, "", map[string]string{
		"fleet-improver": "---\nname: fleet-improver\ndescription: fleet review\nrole: orchestrator\nmodel: opus\n---\nYou review the fleet.\n",
	})
	launchtest.WriteConfig(t, `{}`)
	rec := launchtest.Capture(t)
	res, err := Launch(Options{
		Fleet: true, Since: 24 * time.Hour, Model: "opus", Dir: env.Project, CallerDir: env.Project,
		Unattended: true, ScheduledBy: "fleet-improve",
	})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if res.WindowID != "@9001" || res.SessionID == "" || res.Agent != DefaultFleetAgent {
		t.Errorf("result = %+v", res)
	}
	l := rec.Only()
	got := env.Normalize(l.Render()+launchtest.WindowRecord("@9001"), launchtest.BinPair(l)...)
	launchtest.CheckGolden(t, filepath.Join("testdata", "golden", "improve_cron_fleet.txt"), got)
	cmdline := l.AgentCommand()
	for _, want := range []string{"--agent 'fleet-improver'", "--permission-mode 'auto'", "--model 'opus'"} {
		if !strings.Contains(cmdline, want) {
			t.Errorf("command missing %s:\n%s", want, cmdline)
		}
	}
	if !slices.Contains(l.Argv, "-d") {
		t.Errorf("window not unfocused: %v", l.Argv)
	}
	if l.Env["CLAUDE_CODE_SUBPROCESS_ENV_SCRUB"] != "0" {
		t.Errorf("auto mode needs SUBPROCESS_ENV_SCRUB=0, got %q", l.Env["CLAUDE_CODE_SUBPROCESS_ENV_SCRUB"])
	}
}

func TestLaunchRefusesSecondLiveRun(t *testing.T) {
	env := launchtest.Setup(t, "", map[string]string{
		"golden": "---\nname: golden\ndescription: golden test agent\n---\nYou are the golden test agent.\n",
	})
	launchtest.WriteConfig(t, `{"agents": {"golden": {"dir": "`+env.Project+`"}}}`)
	rec := launchtest.Capture(t)
	old := checkLive
	checkLive = func() error { return improverun.ErrRunActive }
	t.Cleanup(func() { checkLive = old })
	if _, err := Launch(Options{Agent: "golden"}); !errors.Is(err, improverun.ErrRunActive) {
		t.Fatalf("err = %v, want ErrRunActive", err)
	}
	if n := len(rec.Launches()); n != 0 {
		t.Errorf("launched %d window(s) despite a live run", n)
	}
	// A dry run is allowed: it starts nothing.
	var out strings.Builder
	if _, err := Launch(Options{Agent: "golden", DryRun: true, Out: &out}); err != nil {
		t.Errorf("dry run: %v", err)
	}
}

// TestLaunchSessionInjectsBaseAgent checks an improvement session of an agent
// that extends a base gets the base body in its system prompt file: --agent
// loads only the agent's own file.
func TestLaunchSessionInjectsBaseAgent(t *testing.T) {
	env := launchtest.Setup(t, "", map[string]string{
		"base-eng": "---\nname: base-eng\ndescription: base\n---\nBASE-TEXT\n",
		"child":    "---\nname: child\ndescription: child\nextends: base-eng\n---\nCHILD-TEXT\n",
	})
	launchtest.WriteConfig(t, `{"agents": {"child": {"dir": "`+env.Project+`"}}}`)
	rec := launchtest.Capture(t)
	if err := LaunchSession("child", "", ""); err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}
	m := regexp.MustCompile(`--append-system-prompt-file '([^']+)'`).FindStringSubmatch(rec.Only().Command)
	if m == nil {
		t.Fatalf("no system prompt file in %q", rec.Only().Command)
	}
	data, err := os.ReadFile(m[1])
	if err != nil {
		t.Fatal(err)
	}
	if sys := string(data); !strings.Contains(sys, "## Base agent: base-eng") || !strings.Contains(sys, "BASE-TEXT") || strings.Contains(sys, "CHILD-TEXT") {
		t.Errorf("system prompt file:\n%s", sys)
	}
}
