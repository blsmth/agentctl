package harness

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/blsmth/agentctl/internal/codexhome"
	"github.com/blsmth/agentctl/internal/panestate"
)

func TestCodexCaps(t *testing.T) {
	want := Caps{ResumeByID: true, BlockingPreTool: true, BlockedSignal: true, PermissionModes: true, TrustDialog: true, PaneClassifier: true}
	if got := For(Codex).Caps(); got != want {
		t.Errorf("Caps = %+v, want %+v", got, want)
	}
}

func TestCodexCommand(t *testing.T) {
	h := For(Codex)
	tests := []struct {
		name string
		inv  Invocation
		want string
	}{
		{"interactive", Invocation{Agent: "go-engineer", Name: "x", SessionID: "ignored"},
			`codex --no-daemon --disable unified_exec_tty -a on-request -s workspace-write`},
		{"worker", Invocation{PermissionMode: "auto", Model: "gpt-6.2-sol", Effort: "max", Message: "do it"},
			`codex --no-daemon --disable unified_exec_tty -m 'gpt-6.2-sol' -c 'model_reasoning_effort="xhigh"' -a never -s danger-full-access -- 'do it'`},
		{"bypass", Invocation{PermissionMode: "bypassPermissions"},
			`codex --no-daemon --disable unified_exec_tty -a never -s danger-full-access`},
		{"plan", Invocation{PermissionMode: "plan"},
			`codex --no-daemon --disable unified_exec_tty -a on-request -s read-only`},
		{"claude model and auto effort dropped", Invocation{Model: "sonnet", Effort: "auto"},
			`codex --no-daemon --disable unified_exec_tty -a on-request -s workspace-write`},
		{"claude model id dropped", Invocation{Model: "claude-opus-5-5"},
			`codex --no-daemon --disable unified_exec_tty -a on-request -s workspace-write`},
		{"message starting with a dash", Invocation{Message: "-v please"},
			`codex --no-daemon --disable unified_exec_tty -a on-request -s workspace-write -- '-v please'`},
		{"developer instructions escaped", Invocation{SystemPrompt: "Say \"hi\"\nC:\\dir it's"},
			`codex --no-daemon --disable unified_exec_tty -a on-request -s workspace-write -c 'developer_instructions="Say \"hi\"\nC:\\dir it'\''s"'`},
		{"resume", Invocation{Resume: "01a2847a-2187-78f1-96c5-e1d6773a281a", SystemPrompt: "not again"},
			`codex resume --no-daemon --disable unified_exec_tty -a on-request -s workspace-write '01a2847a-2187-78f1-96c5-e1d6773a281a'`},
		{"fork", Invocation{Resume: "01a2847a", ForkSession: true},
			`codex fork --no-daemon --disable unified_exec_tty -a on-request -s workspace-write '01a2847a'`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := h.Command(tt.inv)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("Command =\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
	if _, err := h.Command(Invocation{ForkSession: true}); err == nil {
		t.Error("fork with no session: want error")
	}
}

// TestCodexDeveloperInstructionsParse checks that the -c value Command
// builds parses as TOML back to the exact text, for text that would
// otherwise read as another TOML value.
func TestCodexDeveloperInstructionsParse(t *testing.T) {
	for _, text := range []string{
		"plain", "123", "true", "[a]\nb = 1", `{x = 1}`, "\"quoted\"", `back\slash`, "multi\nline\r\nwith\ttab", "''' literal '''",
	} {
		v := "developer_instructions=" + codexhome.TOMLString(text)
		var doc map[string]any
		if _, err := toml.Decode(v, &doc); err != nil {
			t.Fatalf("%q: %v", text, err)
		}
		if doc["developer_instructions"] != text {
			t.Errorf("%q parsed as %#v", text, doc["developer_instructions"])
		}
	}
}

func TestCodexRestoreCommand(t *testing.T) {
	h := For(Codex)
	inv := Invocation{Model: "gpt-6.2-sol"}
	tests := []struct {
		name   string
		id     string
		resume bool
		want   string
	}{
		{"resume", "01a2", true, `codex resume --no-daemon --disable unified_exec_tty -m 'gpt-6.2-sol' -a on-request -s workspace-write '01a2' || codex --no-daemon --disable unified_exec_tty -m 'gpt-6.2-sol' -a on-request -s workspace-write`},
		{"duplicate", "01a2", false, `codex --no-daemon --disable unified_exec_tty -m 'gpt-6.2-sol' -a on-request -s workspace-write`},
		{"no session yet", "", true, `codex --no-daemon --disable unified_exec_tty -m 'gpt-6.2-sol' -a on-request -s workspace-write`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := h.RestoreCommand(inv, tt.id, tt.resume)
			if err != nil || got != tt.want {
				t.Errorf("RestoreCommand = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "codex", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestCodexDecodeHook decodes payloads captured from Codex 0.178.
func TestCodexDecodeHook(t *testing.T) {
	h := For(Codex)
	const sid = "01a2847a-2187-78f1-96c5-e1d6773a281a"
	tests := []struct {
		fixture, hook string
		check         func(t *testing.T, ev Event, raw map[string]any)
	}{
		{"SessionStart-1", "hook-session-start", func(t *testing.T, ev Event, raw map[string]any) {
			if ev.SessionID != sid || !strings.HasSuffix(ev.TranscriptPath, sid+".jsonl") || ev.Cwd != "/private/tmp/codex-capture/repo" {
				t.Errorf("ev = %+v", ev)
			}
			if raw["source"] != "startup" {
				t.Errorf("source = %v", raw["source"])
			}
		}},
		{"UserPromptSubmit-1", "hook-user-prompt", func(t *testing.T, ev Event, _ map[string]any) {
			if !strings.HasPrefix(ev.Prompt, "Create a file named tui.txt") {
				t.Errorf("prompt = %q", ev.Prompt)
			}
		}},
		{"PreToolUse-1", "hook-validate-bash", func(t *testing.T, ev Event, _ map[string]any) {
			var in struct{ Command string }
			_ = json.Unmarshal(ev.ToolInput, &in)
			if ev.ToolName != "Bash" || in.Command != "echo hi > tui.txt" {
				t.Errorf("tool = %s %s", ev.ToolName, ev.ToolInput)
			}
		}},
		{"PreToolUse-9", "hook-pre-tool", func(t *testing.T, ev Event, _ map[string]any) {
			if ev.ToolName != "apply_patch" || !strings.Contains(string(ev.ToolInput), "*** Update File: notes.txt") {
				t.Errorf("tool = %s %s", ev.ToolName, ev.ToolInput)
			}
		}},
		{"PermissionRequest-1", "hook-notify", func(t *testing.T, _ Event, raw map[string]any) {
			if raw["notification_type"] != "permission_prompt" || raw["message"] != "Allow writing tui.txt in the read-only workspace?" {
				t.Errorf("notification = %v %v", raw["notification_type"], raw["message"])
			}
		}},
		{"PostToolUse-1", "hook-post-tool", func(t *testing.T, ev Event, _ map[string]any) {
			if string(ev.ToolResponse) != `{"stdout":""}` {
				t.Errorf("tool_response = %s", ev.ToolResponse)
			}
		}},
		{"Stop-1", "hook-check-done", func(t *testing.T, ev Event, _ map[string]any) {
			if ev.StopHookActive || ev.LastAssistantMessage != "Created `tui.txt` and verified it contains `hi`." {
				t.Errorf("ev = %+v", ev)
			}
		}},
		{"Interrupt-1", "hook-interrupt", func(t *testing.T, ev Event, _ map[string]any) {
			if ev.SessionID != sid {
				t.Errorf("session = %q", ev.SessionID)
			}
		}},
		{"SessionEnd-1", "hook-session-end", func(t *testing.T, ev Event, _ map[string]any) {
			if ev.Reason != "other" {
				t.Errorf("reason = %q", ev.Reason)
			}
		}},
		{"PostModelRequest-1", "hook-unknown", func(t *testing.T, ev Event, raw map[string]any) {
			if ev.SessionID != sid || raw["token_usage"] == nil {
				t.Errorf("unknown event lost fields: %+v", raw)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.fixture, func(t *testing.T) {
			ev, err := h.DecodeHook(tt.hook, readFixture(t, tt.fixture))
			if err != nil {
				t.Fatal(err)
			}
			var raw map[string]any
			if err := json.Unmarshal(ev.Raw, &raw); err != nil {
				t.Fatalf("Raw is not JSON: %v", err)
			}
			tt.check(t, ev, raw)
		})
	}

	t.Run("empty", func(t *testing.T) {
		ev, err := h.DecodeHook("hook-pre-tool", nil)
		if err != nil || len(ev.Raw) != 0 {
			t.Errorf("empty payload = %+v, %v", ev, err)
		}
	})
	t.Run("malformed", func(t *testing.T) {
		if _, err := h.DecodeHook("hook-pre-tool", []byte("{")); err == nil {
			t.Error("want error")
		}
	})
	t.Run("odd field type keeps raw", func(t *testing.T) {
		ev, err := h.DecodeHook("hook-check-done", []byte(`{"session_id":"s","stop_hook_active":"yes"}`))
		if err != nil || ev.SessionID != "s" || len(ev.Raw) == 0 {
			t.Errorf("ev = %+v, %v", ev, err)
		}
	})
}

func TestCodexEncodeDecision(t *testing.T) {
	h := For(Codex)
	tests := []struct {
		name string
		d    Decision
		want string
	}{
		{"allow is silent", Decision{Kind: Allow, HookEvent: "PreToolUse", Reason: "ok"}, ""},
		{"deny", Decision{Kind: Deny, HookEvent: "PreToolUse", Reason: "no"},
			`{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"no"}}` + "\n"},
		{"context", Decision{Kind: Context, HookEvent: "UserPromptSubmit", Text: "t"},
			`{"hookSpecificOutput":{"additionalContext":"t","hookEventName":"UserPromptSubmit"}}` + "\n"},
		{"session context", Decision{Kind: SessionContext, Text: "you are in @3"},
			`{"hookSpecificOutput":{"additionalContext":"you are in @3","hookEventName":"SessionStart"}}` + "\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := string(h.EncodeDecision(tt.d))
			if got != tt.want {
				t.Errorf("EncodeDecision = %q, want %q", got, tt.want)
			}
			if strings.Contains(got, `"ask"`) {
				t.Error("codex output must never carry ask")
			}
		})
	}
}

func TestCodexSessionLogPath(t *testing.T) {
	h := For(Codex)
	p := "/x/sessions/2026/12/17/rollout-2026-12-17T09-48-46-01a2.jsonl"
	if got := h.SessionLogPath("01a2", "/repo", p); got != p {
		t.Errorf("SessionLogPath = %q", got)
	}
	if got := h.SessionLogPath("01a2", "/repo", "rel.jsonl"); got != "" {
		t.Errorf("relative path accepted: %q", got)
	}
	if got := h.LaunchLogPath("", "/repo", "id"); got != "" {
		t.Errorf("LaunchLogPath = %q, want unknown", got)
	}
}

func TestCodexPrepareWorkspace(t *testing.T) {
	home := t.TempDir()
	t.Setenv(codexhome.EnvHome, home)
	work := t.TempDir()

	t.Run("missing binary", func(t *testing.T) {
		defer SetCodexSeamsForTest(func(string) (string, error) { return "", errors.New("not found") }, func() string { return "agentctl" })()
		if err := Preflight(For(Codex)); err == nil || !strings.Contains(err.Error(), "not on PATH") {
			t.Errorf("Preflight = %v", err)
		}
		if _, err := For(Codex).PrepareWorkspace(Workspace{WorkDir: work}); err == nil {
			t.Error("PrepareWorkspace succeeded without codex")
		}
		if _, err := os.Stat(filepath.Join(home, codexhome.HooksFile)); err == nil {
			t.Error("hooks written although the launch was refused")
		}
	})

	t.Run("installs hooks and trusts the folder", func(t *testing.T) {
		defer SetCodexSeamsForTest(func(string) (string, error) { return "/bin/codex", nil }, func() string { return "agentctl" })()
		for range 2 {
			if _, err := For(Codex).PrepareWorkspace(Workspace{WorkDir: work}); err != nil {
				t.Fatal(err)
			}
		}
		problems, err := codexhome.Check(home, CodexHooks())
		if err != nil || len(problems) != 0 {
			t.Errorf("Check = %v, %v", problems, err)
		}
		cfg, _ := os.ReadFile(filepath.Join(home, codexhome.ConfigFile))
		real, _ := filepath.EvalSymlinks(work)
		if strings.Count(string(cfg), `[projects."`+real+`"]`) != 1 {
			t.Errorf("work dir not trusted exactly once:\n%s", cfg)
		}
	})

	if err := Preflight(For(Claude)); err != nil {
		t.Errorf("claude Preflight = %v", err)
	}
}

// TestCodexParseTranscript reads the scrubbed 0.178 rollout through the
// harness: user prompts, Bash tool calls and the per-request usage come out
// in Claude's shape.
func TestCodexParseTranscript(t *testing.T) {
	f, err := os.Open("../transcript/testdata/codex-rollout.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	entries, err := For(Codex).ParseTranscript(f)
	if err != nil {
		t.Fatal(err)
	}
	var users, bash, usage int
	for _, e := range entries {
		if e.Type == "user" && len(e.Raw["message"].(map[string]any)["content"].([]any)) > 0 {
			if b := e.Raw["message"].(map[string]any)["content"].([]any)[0].(map[string]any); b["type"] == "text" {
				users++
			}
		}
		for _, b := range e.Content {
			if b.Type == "tool_use" && b.ToolName == "Bash" && b.ToolInput["command"] != "" {
				bash++
			}
		}
		if e.Usage != nil {
			usage++
		}
	}
	if users != 3 || bash != 6 || usage != 8 {
		t.Errorf("prompts %d, Bash calls %d, usage records %d; want 3 / 6 / 8", users, bash, usage)
	}
}

// TestCodexClassifyPane: the real captured panes (internal/panestate/testdata)
// classify through the harness, and a Claude dialog does not read as Codex's.
func TestCodexClassifyPane(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join("../panestate/testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	h := For(Codex)
	for name, want := range map[string]panestate.Verdict{
		"codex-idle.txt": panestate.Idle, "codex-busy.txt": panestate.Busy, "codex-approval.txt": panestate.AwaitingInput,
		"codex-trust.txt": panestate.AwaitingInput, "codex-hooks-review.txt": panestate.AwaitingInput,
	} {
		if got := h.ClassifyPane(read(name)); got != want {
			t.Errorf("ClassifyPane(%s) = %v, want %v", name, got, want)
		}
	}
	if got := h.ClassifyPane("Do you want to proceed?\n❯ 1. Yes"); got != panestate.Unknown {
		t.Errorf("a Claude dialog read as %v", got)
	}
}
