package hooks

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/blsmth/agentctl/internal/codexhome"
	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/harness"
	"github.com/blsmth/agentctl/internal/windowstate"
)

// useCodex switches the hook contract to Codex for the test, as main does
// for `agentctl hook-* --harness codex`, inside an agentctl Codex window.
func useCodex(t *testing.T, hook string) {
	t.Helper()
	prevHarness, prevHook := active, currentHook
	if err := SetHarness("codex"); err != nil {
		t.Fatal(err)
	}
	currentHook = hook
	t.Cleanup(func() { active, currentHook = prevHarness, prevHook })
	t.Setenv(harness.EnvHarness, harness.Codex)
	t.Setenv("AGENTCTL", "1")
	t.Setenv("TMUX_PANE", "")
	t.Setenv("AGENTCTL_SESSION_ID", "")
	SetDepsForTest(stubDeps(t))
	t.Cleanup(func() { SetDepsForTest(DefaultDeps()) })
}

func TestValidateBashTimeoutMatchesCodex(t *testing.T) {
	if codexhome.ValidateBashTimeout != validateBashTimeoutSeconds {
		t.Errorf("codexhome.ValidateBashTimeout = %d, hooks uses %d", codexhome.ValidateBashTimeout, validateBashTimeoutSeconds)
	}
}

func TestGlobalHookNoop(t *testing.T) {
	tests := []struct {
		harnessArg, env string
		want            bool
	}{
		{"codex", "", true},       // the user's own codex session
		{"codex", "pi", true},     // some other agentctl window
		{"CODEX", "", true},       // case-insensitive, like SetHarness
		{"codex", "codex", false}, // an agentctl Codex window
		{"", "", false},           // Claude Code: guarded by AGENTCTL instead
		{"pi", "", false},
	}
	for _, tt := range tests {
		got := GlobalHookNoop(tt.harnessArg, func(k string) string {
			if k == harness.EnvHarness {
				return tt.env
			}
			return ""
		})
		if got != tt.want {
			t.Errorf("GlobalHookNoop(%q, %s=%q) = %v, want %v", tt.harnessArg, harness.EnvHarness, tt.env, got, tt.want)
		}
	}
}

// TestDispatch_CodexOutsideAgentctlWindowIsSilent: a Codex hook in a session
// agentctl did not launch writes nothing and changes no state, even with
// AGENTCTL=1 inherited and a payload that would be denied.
func TestDispatch_CodexOutsideAgentctlWindowIsSilent(t *testing.T) {
	useCodex(t, "")
	t.Setenv(harness.EnvHarness, "")
	setupWindowstate(t)
	t.Setenv("AGENTCTL_WINDOW_ID", "@5")
	for _, hook := range []string{"hook-validate-bash", "hook-pre-tool", "hook-notify", "hook-session-start"} {
		stdout, stderr, codes := captureDenyEmitter(t, func() {
			withStdin(t, `{"session_id":"s","tool_name":"Bash","tool_input":{"command":"git push origin main"}}`, func() { Dispatch(hook) })
		})
		if len(stdout) != 0 || len(codes) != 0 {
			t.Errorf("%s: stdout=%q stderr=%q exits=%v, want nothing", hook, stdout, stderr, codes)
		}
	}
	if windowstate.Exists("@5") {
		t.Error("a window record was written")
	}
}

// TestValidateBash_CodexDeny: the shared bash gate answers Codex with
// hookSpecificOutput deny and exit 2, never "ask".
func TestValidateBash_CodexDeny(t *testing.T) {
	useCodex(t, "hook-validate-bash")
	t.Setenv("AGENTCTL_AGENT_NAME", "")
	t.Setenv("AGENTCTL_WINDOW_ID", "@1")
	payload := `{"session_id":"s","cwd":"/w","hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"git push origin main"},"tool_use_id":"x","turn_id":"t"}`
	stdout, stderr, codes := captureDenyEmitter(t, func() { withStdin(t, payload, ValidateBash) })
	decision, reason := decisionOf(t, string(stdout))
	if decision != "deny" || !strings.Contains(reason, "push to main") {
		t.Errorf("decision %q reason %q", decision, reason)
	}
	if len(codes) == 0 || codes[0] != 2 || !strings.Contains(string(stderr), "push to main") {
		t.Errorf("exits %v stderr %q", codes, stderr)
	}
}

func TestApplyPatchTargets(t *testing.T) {
	patch := "*** Begin Patch\n*** Update File: notes.txt\n@@\n world\n+patched\n" +
		"*** Add File: /abs/new.go\n+package x\n*** Delete File: old/gone.txt\n" +
		"*** Update File: a.txt\n*** Move to: b/c.txt\n*** End Patch"
	in, _ := json.Marshal(map[string]string{"command": patch})
	got := applyPatchTargets(in, "/repo")
	want := []string{"/repo/notes.txt", "/abs/new.go", "/repo/old/gone.txt", "/repo/a.txt", "/repo/b/c.txt"}
	if !slices.Equal(got, want) {
		t.Errorf("targets = %q, want %q", got, want)
	}
	if got := applyPatchTargets(json.RawMessage(`"not an object"`), "/repo"); got != nil {
		t.Errorf("bad input targets = %q", got)
	}
}

// TestPreTool_CodexApplyPatchTamper: Codex edits files with apply_patch, so
// the Edit/Write tamper rules see every file a patch names, absolute or
// relative to the payload's cwd.
func TestPreTool_CodexApplyPatchTamper(t *testing.T) {
	pinCronPaths(t)
	tests := []struct {
		name, cwd, patch string
		deny             bool
	}{
		{"absolute jobs file", "/repo", "*** Begin Patch\n*** Update File: /Users/u/.config/agentctl/schedules.json\n@@\n-{}\n+{\"jobs\":[]}\n*** End Patch", true},
		{"relative to cwd", "/Users/u/.config/agentctl", "*** Begin Patch\n*** Add File: schedules.json\n+{}\n*** End Patch", true},
		{"move into cron state", "/repo", "*** Begin Patch\n*** Update File: x.json\n*** Move to: /Users/u/.local/state/agentctl/cron/x.json\n*** End Patch", true},
		{"ordinary file", "/repo", "*** Begin Patch\n*** Update File: notes.txt\n@@\n+patched\n*** End Patch", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useCodex(t, "hook-pre-tool")
			t.Setenv("AGENTCTL_WINDOW_ID", "")
			input, _ := json.Marshal(map[string]any{
				"session_id": "s", "cwd": tt.cwd, "hook_event_name": "PreToolUse",
				"tool_name": "apply_patch", "tool_input": map[string]string{"command": tt.patch},
			})
			stdout, stderr, codes := captureDenyEmitter(t, func() { withStdin(t, string(input), PreTool) })
			if !tt.deny {
				if len(stdout) != 0 || len(codes) != 0 {
					t.Errorf("ordinary patch denied: %s %v", stdout, codes)
				}
				return
			}
			decision, _ := decisionOf(t, string(stdout))
			if decision != "deny" || len(codes) != 1 || codes[0] != 2 || !strings.Contains(string(stderr), "cron") {
				t.Errorf("decision %q exits %v stderr %q", decision, codes, stderr)
			}
		})
	}
}

// TestCodexStateTransitions drives a window through the hooks a Codex turn
// fires: prompt → working, PermissionRequest → blocked, PostToolUse →
// working, Interrupt → idle.
func TestCodexStateTransitions(t *testing.T) {
	useCodex(t, "")
	setupWindowstate(t)
	t.Setenv("AGENTCTL_WINDOW_ID", "@7")
	t.Setenv("AGENTCTL_AGENT_NAME", "go-engineer")
	steps := []struct {
		hook, payload, want string
	}{
		{"hook-user-prompt", `{"session_id":"s","prompt":"hi","hook_event_name":"UserPromptSubmit"}`, "working"},
		{"hook-notify", `{"session_id":"s","hook_event_name":"PermissionRequest","tool_name":"Bash","tool_input":{"command":"echo hi > f","description":"Allow writing f?"}}`, "blocked"},
		{"hook-post-tool", `{"session_id":"s","hook_event_name":"PostToolUse","tool_name":"Bash","tool_input":{"command":"echo hi > f"},"tool_response":""}`, "working"},
		{"hook-interrupt", `{"session_id":"s","hook_event_name":"Interrupt","turn_id":"t"}`, "idle"},
	}
	for _, s := range steps {
		runHookCaptured(t, nil, s.payload, func() { Dispatch(s.hook) })
		ws, err := windowstate.Read("@7")
		if err != nil {
			t.Fatal(err)
		}
		if ws.State != s.want {
			t.Fatalf("after %s: state %q, want %q", s.hook, ws.State, s.want)
		}
		if s.want == "idle" && !ws.BlockedSince.IsZero() {
			t.Error("interrupt left BlockedSince set")
		}
	}
}

// TestSessionStart_CodexLinksRollout: Codex has no CLAUDE_ENV_FILE; the
// session is linked to the rollout the payload names and the orientation
// goes back as SessionStart hookSpecificOutput.
func TestSessionStart_CodexLinksRollout(t *testing.T) {
	useCodex(t, "hook-session-start")
	setupWindowstate(t)
	t.Setenv("CLAUDE_ENV_FILE", "")
	t.Setenv("AGENTCTL_WINDOW_ID", "@8")
	t.Setenv("AGENTCTL_AGENT_NAME", "go-engineer")
	t.Setenv("AGENTCTL_WINDOW_NAME", "go-engineer:2")
	rollout := "/c/sessions/2026/12/17/rollout-2026-12-17T09-48-46-01a2847a-2187-78f1-96c5-e1d6773a281a.jsonl"
	stdout, _ := runHookCaptured(t, nil, `{"session_id":"01a2847a-2187-78f1-96c5-e1d6773a281a","transcript_path":"`+rollout+`","cwd":"/w","hook_event_name":"SessionStart","model":"gpt-6.3-astra","permission_mode":"default","source":"startup"}`, SessionStart)
	ws, _ := windowstate.Read("@8")
	if ws.SessionID != "01a2847a-2187-78f1-96c5-e1d6773a281a" || ws.LogPath != rollout || ws.Harness != harness.Codex || ws.Launch != windowstate.LaunchStarted {
		t.Errorf("windowstate = session %q log %q harness %q launch %q", ws.SessionID, ws.LogPath, ws.Harness, ws.Launch)
	}
	var out struct {
		HSO struct {
			Event string `json:"hookEventName"`
			Ctx   string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil || out.HSO.Event != "SessionStart" || !strings.Contains(out.HSO.Ctx, "@8") {
		t.Errorf("stdout = %q (%v)", stdout, err)
	}
}

// TestSessionEnd_CodexDetaches: Codex gives SessionEnd at most 3 seconds,
// so the hook hands the payload to a detached copy of itself and returns;
// the copy reads the payload from its environment.
func TestSessionEnd_CodexDetaches(t *testing.T) {
	useCodex(t, "")
	var gotArgs, gotEnv []string
	prev := detachHookFn
	detachHookFn = func(args, env []string) error { gotArgs, gotEnv = args, env; return nil }
	t.Cleanup(func() { detachHookFn = prev })

	payload := `{"session_id":"01a2","hook_event_name":"SessionEnd","reason":"other"}`
	withStdin(t, payload, func() { Dispatch("hook-session-end") })
	if !slices.Equal(gotArgs, []string{"hook-session-end", "--harness", "codex"}) {
		t.Fatalf("detached args = %q", gotArgs)
	}
	if !slices.Contains(gotEnv, envHookPayload+"="+payload) || !slices.Contains(gotEnv, envHookDetached+"=1") {
		t.Errorf("detached env lacks the payload")
	}

	// The detached copy: reads the payload from env, does not detach again.
	gotArgs = nil
	t.Setenv(envHookDetached, "1")
	t.Setenv(envHookPayload, payload)
	if detachCodexHook("hook-session-end") {
		t.Fatal("detached copy detached again")
	}
	raw, err := hookStdin()
	if err != nil || string(raw) != payload {
		t.Errorf("hookStdin = %q, %v", raw, err)
	}
}

func TestSessionEnd_CodexDetachFailureRunsInline(t *testing.T) {
	useCodex(t, "hook-session-end")
	prev := detachHookFn
	detachHookFn = func(args, env []string) error { return errors.New("no exe") }
	t.Cleanup(func() { detachHookFn = prev; stdinOverride = nil })
	payload := `{"session_id":"01a2","reason":"other"}`
	withStdin(t, payload, func() {
		if detachCodexHook("hook-session-end") {
			t.Fatal("reported detached after a failed spawn")
		}
	})
	raw, _ := hookStdin()
	if string(raw) != payload {
		t.Errorf("payload for the inline run = %q", raw)
	}
}

func TestDetachCodexHook_NotForClaude(t *testing.T) {
	prev := active
	active = harness.For(harness.Claude)
	t.Cleanup(func() { active = prev })
	if detachCodexHook("hook-session-end") {
		t.Error("claude SessionEnd detached")
	}
}

// TestValidateBash_UndecidedGateWithoutPermissionFallback: when an
// always-gated command's popup cannot be shown (or another invocation owns
// the gate), Claude stays silent so its own permission flow decides, but a
// harness that runs the tool on silence (Codex, pi) must deny.
func TestValidateBash_UndecidedGateWithoutPermissionFallback(t *testing.T) {
	tests := []struct {
		harness  string
		wantDeny bool
	}{
		{harness.Claude, false},
		{harness.Codex, true},
		{harness.Pi, true},
	}
	for _, tt := range tests {
		t.Run(tt.harness, func(t *testing.T) {
			useCodex(t, "hook-validate-bash")
			if err := SetHarness(tt.harness); err != nil {
				t.Fatal(err)
			}
			d := stubDeps(t)
			d.LoadConfig = func() *config.Config { return &config.Config{DispatchApproval: config.DispatchApprovalAll} }
			SetDepsForTest(d)
			t.Setenv("AGENTCTL_WINDOW_ID", "@1")
			orig := dispatchGate
			calls := 0
			dispatchGate = func(_, _, _ string) (bool, bool, string) { calls++; return false, false, "" }
			t.Cleanup(func() { dispatchGate = orig })

			payload := `{"session_id":"s","cwd":"/w","tool_name":"Bash","tool_input":{"command":"agentctl dispatch --issue 5"}}`
			if tt.harness == harness.Pi {
				payload = `{"session_id":"s","cwd":"/w","tool_name":"bash","input":{"command":"agentctl dispatch --issue 5"}}`
			}
			stdout, _, codes := captureDenyEmitter(t, func() { withStdin(t, payload, ValidateBash) })
			if calls != 1 {
				t.Fatalf("dispatch gate called %d times", calls)
			}
			denied := len(codes) == 1 && codes[0] == 2
			if denied != tt.wantDeny {
				t.Errorf("denied = %v (exits %v, stdout %q), want %v", denied, codes, stdout, tt.wantDeny)
			}
			if !tt.wantDeny && len(stdout) != 0 {
				t.Errorf("claude got output %q, want silence", stdout)
			}
		})
	}
}

func TestStartsInteractiveSession(t *testing.T) {
	tests := []struct {
		cmd  string
		want bool
	}{
		// Denied: a shell or REPL reading the session's stdin.
		{"bash", true},
		{"  zsh -l ", true},
		{"/bin/bash -i", true},
		{"sh -s", true},
		{"python3", true},
		{"python3 -i", true},
		{"python3 -", true},
		{"node", true},
		{"env FOO=1 bash", true},
		{"exec bash --norc", true},
		{"nohup sh &", true},
		{"cd /tmp && bash", true},
		{"echo hi; python3 -q", true},
		{"nice -n 10 bash", true},
		{"FOO=1 zsh", true},
		{"psql", true},
		// Allowed: a script, code, a version check, or stdin from elsewhere.
		{"bash -c 'echo hi'", false},
		{"bash script.sh", false},
		{"sh ./x.sh arg", false},
		{"python3 x.py", false},
		{"python3 -m pytest", false},
		{"python3 -c 'print(1)'", false},
		{"node -e 'console.log(1)'", false},
		{"node --version", false},
		{"node --test", false},
		{"node --test test/", false},
		{"bash --version", false},
		{"echo ls | bash", false},
		{"bash < script.sh", false},
		{"python3 <<'EOF'\nprint(1)\nEOF", false},
		{"ls -la", false},
		{"go test ./...", false},
		{"git commit -m bash", false},
		{"echo bash", false},
		{"bash 'unterminated", false},
	}
	for _, tt := range tests {
		t.Run(tt.cmd, func(t *testing.T) {
			if got := startsInteractiveSession(tt.cmd); got != tt.want {
				t.Errorf("startsInteractiveSession(%q) = %v, want %v", tt.cmd, got, tt.want)
			}
		})
	}
}

// TestValidateBash_CodexDeniesInteractiveShell: on Codex the gate denies a
// bare shell (a long-lived exec session whose typed input no hook sees);
// Claude's Bash tool has no such session, so the rule is Codex-only.
func TestValidateBash_CodexDeniesInteractiveShell(t *testing.T) {
	for _, tt := range []struct {
		harness, cmd string
		deny         bool
	}{
		{harness.Codex, "bash", true},
		{harness.Codex, "python3 -i", true},
		{harness.Codex, "bash -c 'ls'", false},
		{harness.Codex, "go test ./...", false},
		{harness.Claude, "bash", false},
	} {
		t.Run(tt.harness+"/"+tt.cmd, func(t *testing.T) {
			useCodex(t, "hook-validate-bash")
			if err := SetHarness(tt.harness); err != nil {
				t.Fatal(err)
			}
			t.Setenv("AGENTCTL_WINDOW_ID", "@1")
			in, _ := json.Marshal(map[string]any{"session_id": "s", "cwd": "/w", "tool_name": "Bash", "tool_input": map[string]string{"command": tt.cmd}})
			stdout, stderr, codes := captureDenyEmitter(t, func() { withStdin(t, string(in), ValidateBash) })
			denied := len(codes) == 1 && codes[0] == 2
			if denied != tt.deny {
				t.Fatalf("denied = %v (stdout %q), want %v", denied, stdout, tt.deny)
			}
			if tt.deny {
				if decision, reason := decisionOf(t, string(stdout)); decision != "deny" || !strings.Contains(reason, "Run each command directly") {
					t.Errorf("decision %q reason %q", decision, reason)
				}
				if !strings.Contains(string(stderr), "interactive shell") {
					t.Errorf("stderr = %q", stderr)
				}
			}
		})
	}
}

// TestCodexSubAgentToolsPassTheGate: Codex reports its sub-agent tools to
// PreToolUse under namespaced names (collaborationspawn_agent,
// collaborationwait_agent), and any future tool under one agentctl has never
// seen. Neither the hooks that read the tool name nor the bash gate may
// error out or deny on them; a sub-agent's own shell commands still reach the
// gate as Bash and are denied like any other. The payloads follow the
// captured PreToolUse shape (session_id, turn_id, cwd, tool_use_id) with the
// sub-agent tool names Codex reports.
func TestCodexSubAgentToolsPassTheGate(t *testing.T) {
	for _, tool := range []string{"collaborationspawn_agent", "collaborationwait_agent", "collaborationclose_agent", "mcp__srv__new_tool", ""} {
		for _, hook := range []string{"hook-pre-tool", "hook-validate-bash"} {
			t.Run(hook+"/"+tool, func(t *testing.T) {
				useCodex(t, hook)
				t.Setenv("AGENTCTL_WINDOW_ID", "@1")
				in, _ := json.Marshal(map[string]any{
					"session_id": "s", "turn_id": "t", "cwd": "/w", "hook_event_name": "PreToolUse", "tool_use_id": "call_1",
					"tool_name": tool, "tool_input": map[string]any{"message": "git push origin main", "task_name": "x"},
				})
				run := PreTool
				if hook == "hook-validate-bash" {
					run = ValidateBash
				}
				stdout, _, codes := captureDenyEmitter(t, func() { withStdin(t, string(in), run) })
				if len(stdout) != 0 || len(codes) != 0 {
					t.Errorf("unknown tool %q answered: stdout %q exits %v", tool, stdout, codes)
				}
			})
		}
	}
	t.Run("a sub-agent's shell command is gated", func(t *testing.T) {
		useCodex(t, "hook-validate-bash")
		t.Setenv("AGENTCTL_WINDOW_ID", "@1")
		in := `{"session_id":"01a2847a-aaaa-7bbb-8ccc-000000000001","turn_id":"t2","cwd":"/w","hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"git push origin main"},"tool_use_id":"exec-1"}`
		stdout, _, codes := captureDenyEmitter(t, func() { withStdin(t, in, ValidateBash) })
		if decision, _ := decisionOf(t, string(stdout)); decision != "deny" || len(codes) != 1 || codes[0] != 2 {
			t.Errorf("sub-agent push not denied: %q exits %v", stdout, codes)
		}
	})
}
