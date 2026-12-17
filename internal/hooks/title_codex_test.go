package hooks

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/blsmth/agentctl/internal/codexhome"
	"github.com/blsmth/agentctl/internal/harness"
	"github.com/blsmth/agentctl/internal/windowstate"
)

// Codex-shaped payloads, as Codex 0.178 sends them (see
// internal/harness/testdata/codex).
const (
	codexPromptPayload = `{"session_id":"01a2847a-2187-78f1-96c5-e1d6773a281a","turn_id":"01a2847a-5936-7551-8b90-3808e0c4810e",` +
		`"transcript_path":"/c/sessions/rollout.jsonl","cwd":"/w","hook_event_name":"UserPromptSubmit","model":"gpt-6.3-astra",` +
		`"permission_mode":"default","prompt":"sort my photo library by year"}`
	codexStopPayload = `{"session_id":"01a2847a-2187-78f1-96c5-e1d6773a281a","turn_id":"01a2847a-5936-7551-8b90-3808e0c4810e",` +
		`"transcript_path":"/c/sessions/rollout.jsonl","cwd":"/w","hook_event_name":"Stop","model":"gpt-6.3-astra",` +
		`"permission_mode":"default","stop_hook_active":false,"last_assistant_message":"Sorted 2019 into its own folder."}`
)

func TestTitleTimeoutMatchesCodex(t *testing.T) {
	if codexhome.TitleTimeout != titleHookTimeoutSeconds {
		t.Errorf("codexhome.TitleTimeout = %d, hooks uses %d", codexhome.TitleTimeout, titleHookTimeoutSeconds)
	}
}

// stubDetach records detached hook runs; detachErr makes the spawn fail.
func stubDetach(t *testing.T, detachErr error) *[][]string {
	t.Helper()
	var calls [][]string
	prev := detachHookFn
	detachHookFn = func(args, env []string) error {
		calls = append(calls, args)
		if detachErr == nil && !slices.Contains(env, envHookDetached+"=1") {
			t.Errorf("detached env lacks %s=1", envHookDetached)
		}
		return detachErr
	}
	t.Cleanup(func() { detachHookFn = prev; stdinOverride = nil })
	return &calls
}

// TestTitle_CodexDetaches: Codex runs hooks synchronously, so hook-title
// hands the payload to a detached copy and makes no request itself.
func TestTitle_CodexDetaches(t *testing.T) {
	e := setupTitle(t)
	useCodex(t, "")
	t.Setenv("AGENTCTL_WINDOW_ID", "@7")
	seedWindow(t, "@7", windowstate.WindowState{State: "working"})
	var gotEnv []string
	calls := stubDetach(t, nil)
	prev := detachHookFn
	detachHookFn = func(args, env []string) error { gotEnv = env; return prev(args, env) }

	withStdin(t, codexPromptPayload, func() { Dispatch("hook-title") })
	if len(*calls) != 1 || !slices.Equal((*calls)[0], []string{"hook-title", "--harness", "codex"}) {
		t.Fatalf("detached runs = %q", *calls)
	}
	if !slices.Contains(gotEnv, envHookPayload+"="+codexPromptPayload) {
		t.Error("detached env lacks the payload")
	}
	if e.built.Load() != 0 || e.fake.calls != 0 {
		t.Errorf("Codex-side hook made a request: built %d calls %d", e.built.Load(), e.fake.calls)
	}
	if ws, _ := windowstate.Read("@7"); ws.FirstPrompt != "" {
		t.Errorf("Codex-side hook wrote the first prompt %q", ws.FirstPrompt)
	}
}

// TestTitle_CodexSkipsWithoutDetaching: with nothing to do the Codex-side
// hook returns without spawning anything.
func TestTitle_CodexSkipsWithoutDetaching(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, e *titleEnv)
	}{
		{"titles disabled", func(t *testing.T, e *titleEnv) { e.settings.Enabled = false }},
		{"not an agentctl window", func(t *testing.T, e *titleEnv) { t.Setenv("AGENTCTL", "") }},
		{"user's own codex session", func(t *testing.T, e *titleEnv) { t.Setenv(harness.EnvHarness, "") }},
		{"title final", func(t *testing.T, e *titleEnv) {
			seedWindow(t, "@7", windowstate.WindowState{ShortTitle: windowstate.ShortTitle{Title: "Done", Final: true}})
		}},
		{"manual title", func(t *testing.T, e *titleEnv) {
			seedWindow(t, "@7", windowstate.WindowState{ShortTitle: windowstate.ShortTitle{Title: "Mine", Manual: true}})
		}},
		{"no window", func(t *testing.T, e *titleEnv) { t.Setenv("AGENTCTL_WINDOW_ID", "") }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := setupTitle(t)
			useCodex(t, "")
			t.Setenv("AGENTCTL_WINDOW_ID", "@7")
			seedWindow(t, "@7", windowstate.WindowState{State: "working"})
			tt.setup(t, e)
			calls := stubDetach(t, nil)
			withStdin(t, codexStopPayload, func() { Dispatch("hook-title") })
			if len(*calls) != 0 {
				t.Errorf("detached %q", *calls)
			}
			if e.built.Load() != 0 {
				t.Error("completer built")
			}
		})
	}
}

// TestTitle_CodexDetachedCopyTitlesThenRefines drives the detached copy with
// a Codex UserPromptSubmit and then a Stop payload from its environment: the
// bare window records its first prompt and gets a first title, then the
// refinement from the last assistant message, which freezes it.
func TestTitle_CodexDetachedCopyTitlesThenRefines(t *testing.T) {
	e := setupTitle(t)
	useCodex(t, "")
	t.Setenv("AGENTCTL_WINDOW_ID", "@7")
	seedWindow(t, "@7", windowstate.WindowState{State: "working"})
	calls := stubDetach(t, nil)
	t.Setenv(envHookDetached, "1")

	t.Setenv(envHookPayload, codexPromptPayload)
	withStdin(t, "", func() { Dispatch("hook-title") })
	ws, err := windowstate.Read("@7")
	if err != nil {
		t.Fatal(err)
	}
	if ws.FirstPrompt != "sort my photo library by year" {
		t.Errorf("first prompt = %q", ws.FirstPrompt)
	}
	if e.fake.calls != 1 || ws.ShortTitle.Title != "Organizing your Photos" || ws.ShortTitle.Final {
		t.Fatalf("after prompt: calls %d title %+v", e.fake.calls, ws.ShortTitle)
	}

	t.Setenv(envHookPayload, codexStopPayload)
	withStdin(t, "", func() { Dispatch("hook-title") })
	if st := readTitle(t, "@7"); e.fake.calls != 2 || !st.Final {
		t.Fatalf("after Stop: calls %d title %+v", e.fake.calls, st)
	}
	if p := e.fake.prompts[1]; !strings.Contains(p, "sort my photo library by year") || !strings.Contains(p, "Sorted 2019 into its own folder.") {
		t.Errorf("refinement prompt = %q", p)
	}
	if len(*calls) != 0 {
		t.Errorf("detached copy detached again: %q", *calls)
	}
}

// TestTitle_CodexDetachFailureRunsInline: a failed spawn runs the title
// inline with the payload already read from stdin.
func TestTitle_CodexDetachFailureRunsInline(t *testing.T) {
	e := setupTitle(t)
	useCodex(t, "")
	t.Setenv("AGENTCTL_WINDOW_ID", "@7")
	seedWindow(t, "@7", windowstate.WindowState{State: "working"})
	calls := stubDetach(t, errors.New("no exe"))
	withStdin(t, codexPromptPayload, func() { Dispatch("hook-title") })
	if len(*calls) != 1 {
		t.Fatalf("detach attempts = %d", len(*calls))
	}
	ws, _ := windowstate.Read("@7")
	if e.fake.calls != 1 || ws.FirstPrompt != "sort my photo library by year" || ws.ShortTitle.Title == "" {
		t.Errorf("inline run: calls %d first prompt %q title %+v", e.fake.calls, ws.FirstPrompt, ws.ShortTitle)
	}
}

// TestTitle_ClaudeNeverDetaches: Claude Code runs hook-title async itself.
func TestTitle_ClaudeNeverDetaches(t *testing.T) {
	e := setupTitle(t)
	t.Setenv("AGENTCTL", "1")
	t.Setenv("AGENTCTL_WINDOW_ID", "@7")
	t.Setenv("TMUX_PANE", "")
	t.Setenv("AGENTCTL_SESSION_ID", "")
	seedWindow(t, "@7", windowstate.WindowState{State: "working", Task: "fix hub sort"})
	calls := stubDetach(t, nil)
	withStdin(t, `{"session_id":"s","prompt":"go"}`, func() { Dispatch("hook-title") })
	if len(*calls) != 0 || e.fake.calls != 1 {
		t.Errorf("detached %q, calls %d", *calls, e.fake.calls)
	}
}
