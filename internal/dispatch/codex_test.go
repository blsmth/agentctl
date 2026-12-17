package dispatch

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/blsmth/agentctl/internal/codexhome"
	"github.com/blsmth/agentctl/internal/harness"
	"github.com/blsmth/agentctl/internal/tmux/launchtest"
	"github.com/blsmth/agentctl/internal/windowstate"
)

const codexAgentMD = "---\nname: golden\ndescription: golden test agent\nharness: codex\nmodel: sonnet\n---\nYou are the golden test agent.\n@shared/conv.md\n"

// setupCodex is setupPi with a Codex agent, CODEX_HOME in a temp dir and
// the codex binary lookup and hook prefix stubbed.
func setupCodex(t *testing.T, cfg string, haveCodex bool) *launchtest.Env {
	t.Helper()
	env := setupPi(t, cfg)
	if err := os.WriteFile(filepath.Join(env.Home, ".claude", "agents", "golden.md"), []byte(codexAgentMD), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(codexhome.EnvHome, filepath.Join(env.Home, "codex-home"))
	look := func(string) (string, error) { return "/opt/homebrew/bin/codex", nil }
	if !haveCodex {
		look = func(string) (string, error) { return "", errors.New("executable file not found in $PATH") }
	}
	t.Cleanup(harness.SetCodexSeamsForTest(look, func() string { return "agentctl" }))
	return env
}

// TestLaunch_CodexHarness checks a Codex worker dispatch end to end (minus
// tmux): the command line, the system prompt as developer_instructions,
// hooks and folder trust in CODEX_HOME, no session ID before Codex reports
// one, and the harness in the window env.
func TestLaunch_CodexHarness(t *testing.T) {
	no := false
	env := setupCodex(t, `{}`, true)
	rec := launchtest.Capture(t)
	res, err := Launch(Request{
		AgentName: "golden", Mode: ModeAdhoc, CustomPrompt: "say hi", WorkDir: env.Project,
		UseWorktree: &no, Background: true,
	})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if res.Harness != harness.Codex || res.SessionID != "" {
		t.Errorf("Result harness %q session %q, want codex and no session yet", res.Harness, res.SessionID)
	}
	l := rec.Only()
	argv := fields(t, l.AgentCommand())
	if argv[0] != "codex" || argv[1] != "--no-daemon" {
		t.Fatalf("command = %q", argv)
	}
	// TTY exec sessions would let write_stdin type commands past the gate.
	if i := slices.Index(argv, "--disable"); i < 0 || argv[i+1] != "unified_exec_tty" {
		t.Errorf("worker launch lacks --disable unified_exec_tty: %q", argv)
	}
	for _, want := range [][]string{{"-a", "never"}, {"-s", "danger-full-access"}} {
		i := slices.Index(argv, want[0])
		if i < 0 || argv[i+1] != want[1] {
			t.Errorf("command lacks %q: %q", want, argv)
		}
	}
	if slices.Contains(argv, "-m") {
		t.Errorf("a Claude model alias reached codex: %q", argv)
	}
	for _, unwanted := range []string{"--agent", "--permission-mode", "--settings", "--append-system-prompt-file", "--session-id"} {
		if slices.Contains(argv, unwanted) {
			t.Errorf("codex command has %s: %q", unwanted, argv)
		}
	}

	var dev string
	for i, a := range argv {
		if a == "-c" && strings.HasPrefix(argv[i+1], "developer_instructions=") {
			dev = argv[i+1]
		}
	}
	var doc map[string]any
	if _, err := toml.Decode(dev, &doc); err != nil {
		t.Fatalf("developer_instructions does not parse as TOML: %v\n%s", err, dev)
	}
	sys, _ := doc["developer_instructions"].(string)
	for _, want := range []string{"You are the golden test agent.", "Always write tests.", "agentctl context get"} {
		if !strings.Contains(sys, want) {
			t.Errorf("developer instructions lack %q", want)
		}
	}
	for _, unwanted := range []string{"SendMessage", "ListAgents"} {
		if strings.Contains(sys, unwanted) {
			t.Errorf("developer instructions mention %q", unwanted)
		}
	}
	if i := slices.Index(argv, "--"); i != len(argv)-2 || !strings.HasPrefix(argv[i+1], "## Task\n\nsay hi") {
		t.Errorf("first message is not last after --: %q", argv)
	}

	if l.Env[harness.EnvHarness] != harness.Codex {
		t.Errorf("%s = %q", harness.EnvHarness, l.Env[harness.EnvHarness])
	}
	if l.Env["AGENTCTL_SESSION_ID"] != "" {
		t.Errorf("AGENTCTL_SESSION_ID = %q, want none until SessionStart", l.Env["AGENTCTL_SESSION_ID"])
	}
	for k := range l.Env {
		if strings.HasPrefix(k, "CLAUDE_CODE_") {
			t.Errorf("codex window got Claude env %s", k)
		}
	}
	ws, _ := windowstate.Read("@9001")
	if ws.Harness != harness.Codex || ws.SessionID != "" {
		t.Errorf("windowstate harness %q session %q", ws.Harness, ws.SessionID)
	}
	if w := rec.Watches(); !slices.Equal(w, []string{"@9001"}) {
		t.Errorf("launch watcher = %v, want [@9001]", w)
	}

	home := os.Getenv(codexhome.EnvHome)
	if problems, err := codexhome.Check(home, harness.CodexHooks()); err != nil || len(problems) != 0 {
		t.Errorf("hooks after launch: %v, %v", problems, err)
	}
	cfg, _ := os.ReadFile(filepath.Join(home, codexhome.ConfigFile))
	real, _ := filepath.EvalSymlinks(env.Project)
	if !strings.Contains(string(cfg), `[projects."`+real+`"]`) {
		t.Errorf("launch dir not trusted:\n%s", cfg)
	}
	if _, err := os.Stat(filepath.Join(env.Project, ".agentctl", "settings", "golden.json")); err == nil {
		t.Error("Claude settings written for a codex launch")
	}
}

// TestLaunch_CodexMissing: no codex on PATH fails the dispatch before a
// window (or a worktree) exists.
func TestLaunch_CodexMissing(t *testing.T) {
	no := false
	env := setupCodex(t, `{}`, false)
	rec := launchtest.Capture(t)
	_, err := Launch(Request{AgentName: "golden", Mode: ModeAdhoc, CustomPrompt: "x", WorkDir: env.Project, UseWorktree: &no, Background: true})
	if err == nil || !strings.Contains(err.Error(), "codex binary is not on PATH") {
		t.Fatalf("Launch err = %v", err)
	}
	if n := len(rec.Launches()); n != 0 {
		t.Errorf("%d windows launched", n)
	}
}

// TestRestore_CodexWithoutSession: a Codex window whose first prompt never
// came has no session ID; restore starts it fresh instead of resuming.
func TestRestore_CodexWithoutSession(t *testing.T) {
	env := setupCodex(t, `{}`, true)
	rec := launchtest.Capture(t)
	if _, err := Restore(RestoreRequest{AgentName: "golden", InstanceName: "golden:2", WorkDir: env.Project, Harness: "codex"}); err != nil {
		t.Fatal(err)
	}
	cmd := rec.Only().AgentCommand()
	if strings.Contains(cmd, "resume") || !strings.HasPrefix(cmd, "codex --no-daemon --disable unified_exec_tty ") {
		t.Errorf("restore command = %q", cmd)
	}

	rec2 := launchtest.Capture(t)
	if _, err := Restore(RestoreRequest{AgentName: "golden", InstanceName: "golden:3", WorkDir: env.Project, Harness: "codex", SessionID: "01a2847a-2187-78f1-96c5-e1d6773a281a"}); err != nil {
		t.Fatal(err)
	}
	if cmd := rec2.Only().AgentCommand(); !strings.HasPrefix(cmd, "codex resume --no-daemon --disable unified_exec_tty ") || !strings.Contains(cmd, "|| codex --no-daemon --disable unified_exec_tty ") {
		t.Errorf("restore command = %q", cmd)
	}
}
