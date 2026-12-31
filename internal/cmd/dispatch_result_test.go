package cmd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/blsmth/agentctl/internal/dispatch"
)

func stubResultSeams(t *testing.T) {
	t.Helper()
	prevHandle, prevPane, prevValidate := resultHandle, findMainPane, validateAgentName
	t.Cleanup(func() { resultHandle, findMainPane, validateAgentName = prevHandle, prevPane, prevValidate })
	validateAgentName = func(string, string) error { return nil }
	resultHandle = func(id string) string { return id[:4] }
	findMainPane = func(string) string { return "%77" }
}

func parseResultLine(t *testing.T, out string) map[string]any {
	t.Helper()
	line := strings.TrimSpace(out)
	if strings.Count(line, "\n") != 0 || !strings.HasPrefix(line, dispatchResultPrefix) {
		t.Fatalf("want exactly one result line, got %q", out)
	}
	if strings.Contains(line, "\x1b") {
		t.Errorf("result line has escape sequences: %q", line)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(strings.TrimPrefix(line, dispatchResultPrefix)), &m); err != nil {
		t.Fatalf("bad JSON in %q: %v", line, err)
	}
	return m
}

func TestPrintDispatchResult(t *testing.T) {
	stubResultSeams(t)
	base := dispatch.Result{
		WindowID: "@9", AgentName: "go-engineer", SessionID: "abcd1234-0000", SessionName: "agent-go-engineer-issue-7-proud-raven",
		Nick: "proud-raven", Mode: "dispatch", Branch: "agent/go-engineer/issue-7", WorkDir: "/r/.worktrees/x", Model: "sonnet", Account: "work", Harness: "claude",
	}
	tests := []struct {
		name   string
		res    dispatch.Result
		review bool
		want   map[string]any
		absent []string
	}{
		{name: "issue", res: base, want: map[string]any{
			"window": "@9", "pane": "%77", "handle": "abcd", "session_name": "agent-go-engineer-issue-7-proud-raven", "nick": "proud-raven", "agent": "go-engineer",
			"mode": "dispatch", "branch": "agent/go-engineer/issue-7", "worktree": "/r/.worktrees/x", "shared_checkout": false,
			"model": "sonnet", "account": "work", "harness": "claude",
		}, absent: []string{"review_pr", "author_window", "author_found"}},
		{name: "adhoc shared checkout", res: dispatch.Result{
			WindowID: "@3", AgentName: "a", SessionID: "ffff0000", SessionName: "a-proj-2", Mode: "adhoc", WorkDir: "/r", SharedCheckout: true,
		}, want: map[string]any{"mode": "adhoc", "shared_checkout": true, "branch": "", "model": "", "session_name": "a-proj-2", "worktree": "/r"},
			absent: []string{"review_pr"}},
		{name: "review with author", review: true, res: dispatch.Result{
			WindowID: "@5", AgentName: "code-reviewer", SessionID: "1234abcd", Mode: "review-pr", ReviewPR: 42, ReviewAuthorWindow: "@2",
		}, want: map[string]any{"review_pr": float64(42), "author_window": "@2", "author_found": true}},
		{name: "review author missing", review: true, res: dispatch.Result{
			WindowID: "@5", AgentName: "code-reviewer", SessionID: "1234abcd", Mode: "review-pr", ReviewPR: 42,
		}, want: map[string]any{"review_pr": float64(42), "author_window": nil, "author_found": false}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			printDispatchResult(&buf, tt.res, tt.review)
			got := parseResultLine(t, buf.String())
			for k, want := range tt.want {
				v, ok := got[k]
				if !ok || v != want {
					t.Errorf("%s = %v (present %v), want %v", k, v, ok, want)
				}
			}
			for _, k := range tt.absent {
				if _, ok := got[k]; ok {
					t.Errorf("%s present, want absent", k)
				}
			}
		})
	}
}

func TestRunDispatchPrintsResultLine(t *testing.T) {
	stubResultSeams(t)
	dir := t.TempDir()
	t.Run("issue", func(t *testing.T) {
		stubIssue(t)
		prev := launchIssue
		t.Cleanup(func() { launchIssue = prev })
		launchIssue = func(r dispatch.Request) (dispatch.Result, error) {
			return dispatch.Result{WindowID: "@9", AgentName: r.AgentName, SessionID: "abcd1234", SessionName: "sess-7", Mode: "dispatch"}, nil
		}
		out := captureStdout(t, func() {
			RunDispatch(DispatchOptions{Issue: 7, Agent: "go-engineer", Dir: dir})
		})
		human, rest, _ := strings.Cut(out, "\n")
		if !strings.HasPrefix(human, "Dispatched #7") {
			t.Errorf("human line = %q", human)
		}
		if m := parseResultLine(t, rest); m["session_name"] != "sess-7" || m["window"] != "@9" {
			t.Errorf("result = %v", m)
		}
	})
	t.Run("adhoc", func(t *testing.T) {
		prev := launchAdhoc
		t.Cleanup(func() { launchAdhoc = prev })
		launchAdhoc = func(dispatch.AdhocRequest) (dispatch.Result, error) {
			return dispatch.Result{WindowID: "@4", AgentName: "go-engineer", SessionID: "beef0000", SessionName: "s", Mode: "adhoc", SharedCheckout: true}, nil
		}
		out := captureStdout(t, func() {
			RunDispatch(DispatchOptions{Prompt: "x", Agent: "go-engineer", Dir: dir})
		})
		_, rest, _ := strings.Cut(out, "\n")
		if m := parseResultLine(t, rest); m["mode"] != "adhoc" || m["shared_checkout"] != true {
			t.Errorf("result = %v", m)
		}
	})
	t.Run("review author missing", func(t *testing.T) {
		s := &reviewStubs{pr: dispatch.PullRequest{HeadRef: "feature", State: "OPEN"}, result: dispatch.Result{WindowID: "@40", SessionID: "cafe0000", Mode: "review-pr", ReviewPR: 42}}
		stubReviewDispatch(t, s)
		stubReviewerGate(t, &gateStubs{})
		out := captureStdout(t, func() {
			RunDispatch(DispatchOptions{ReviewPR: 42, Dir: dir})
		})
		_, rest, _ := strings.Cut(out, "\n")
		m := parseResultLine(t, rest)
		if m["author_found"] != false || m["author_window"] != nil || m["review_pr"] != float64(42) {
			t.Errorf("result = %v", m)
		}
	})
	t.Run("print-prompt prints none", func(t *testing.T) {
		stubIssue(t)
		capturePreviews(t)
		out := captureStdout(t, func() {
			RunDispatch(DispatchOptions{Issue: 7, Agent: "go-engineer", Dir: dir, PrintPrompt: true})
		})
		if strings.Contains(out, dispatchResultPrefix) {
			t.Errorf("--print-prompt printed a result line: %q", out)
		}
	})
}
