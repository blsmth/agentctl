package cmd

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"

	ctxstore "github.com/blsmth/agentctl/internal/context"
	"github.com/blsmth/agentctl/internal/dispatch"
	"github.com/blsmth/agentctl/internal/dispatchapproval"
)

// capturePreviews records the requests --print-prompt previews.
func capturePreviews(t *testing.T) (launch *dispatch.Request, adhoc *dispatch.AdhocRequest) {
	t.Helper()
	launch, adhoc = &dispatch.Request{}, &dispatch.AdhocRequest{}
	prevL, prevA := previewLaunch, previewAdhoc
	t.Cleanup(func() { previewLaunch, previewAdhoc = prevL, prevA })
	previewLaunch = func(r dispatch.Request) (dispatch.Preview, error) {
		*launch = r
		return dispatch.Preview{AgentName: r.AgentName, System: "SYS", Message: "MSG"}, nil
	}
	previewAdhoc = func(r dispatch.AdhocRequest) (dispatch.Preview, error) {
		*adhoc = r
		return dispatch.Preview{AgentName: r.AgentName, System: "SYS", Message: "MSG"}, nil
	}
	return launch, adhoc
}

// stubIssue serves issue 7 to issueRequest and records issue launches.
func stubIssue(t *testing.T) *dispatch.Request {
	t.Helper()
	prevFetch, prevLaunch, prevSlug := fetchIssue, launchIssue, resolveRepoSlug
	t.Cleanup(func() { fetchIssue, launchIssue, resolveRepoSlug = prevFetch, prevLaunch, prevSlug })
	resolveRepoSlug = func(string) (string, error) { return "o/r", nil }
	fetchIssue = func(repo string, n int) ([]byte, error) {
		if repo != "o/r" || n != 7 {
			t.Errorf("fetchIssue(%q, %d)", repo, n)
		}
		return []byte(`{"title":"Fix it","body":"issue body","labels":[{"name":"go"}]}`), nil
	}
	launched := &dispatch.Request{}
	launchIssue = func(r dispatch.Request) (dispatch.Result, error) {
		*launched = r
		return dispatch.Result{WindowID: "@9", AgentName: r.AgentName}, nil
	}
	return launched
}

// withoutVerify drops the launch-only approval hook so requests compare.
func withoutVerify(r dispatch.Request) dispatch.Request {
	r.VerifyAgent = nil
	return r
}

// TestPreviewDispatchSharesLaunchRequest checks --print-prompt previews the
// very request each launch path builds, so the printed prompt cannot drift
// from a launch: issue, review and ad-hoc.
func TestPreviewDispatchSharesLaunchRequest(t *testing.T) {
	t.Run("issue", func(t *testing.T) {
		launched := stubIssue(t)
		previewed, _ := capturePreviews(t)
		dir := t.TempDir()
		opts := DispatchOptions{Issue: 7, Agent: "go-engineer", Dir: dir, Model: "sonnet", Backend: "none", Account: "work", Harness: "claude", NewBranch: "feature/r-7"}
		if _, err := previewDispatch(opts); err != nil {
			t.Fatal(err)
		}
		if _, err := dispatchIssueOptions(opts); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(*previewed, *launched) {
			t.Errorf("preview request = %+v\nlaunch request  = %+v", *previewed, *launched)
		}
		if previewed.TicketBody != "issue body" || previewed.Mode != dispatch.ModeDispatch || previewed.NewBranch != "feature/r-7" {
			t.Errorf("preview request = %+v", *previewed)
		}
	})
	t.Run("review", func(t *testing.T) {
		s := &reviewStubs{pr: dispatch.PullRequest{Title: "Add widgets", HeadRef: "feature", State: "OPEN"}, result: dispatch.Result{WindowID: "@40"}}
		stubReviewDispatch(t, s)
		stubReviewerGate(t, &gateStubs{})
		previewed, _ := capturePreviews(t)
		opts := DispatchOptions{ReviewPR: 42, Prompt: "focus", PromptKey: "k", Dir: t.TempDir(), Model: "sonnet"}
		if _, err := previewDispatch(opts); err != nil {
			t.Fatal(err)
		}
		if _, _, err := dispatchReviewPR(opts); err != nil {
			t.Fatal(err)
		}
		if previewed.VerifyAgent != nil {
			t.Error("preview request carries the launch's approval check")
		}
		if got, want := withoutVerify(*previewed), withoutVerify(*s.launched); !reflect.DeepEqual(got, want) {
			t.Errorf("preview request = %+v\nlaunch request  = %+v", got, want)
		}
	})
	t.Run("adhoc", func(t *testing.T) {
		_, previewed := capturePreviews(t)
		prev := launchAdhoc
		t.Cleanup(func() { launchAdhoc = prev })
		var launched dispatch.AdhocRequest
		launchAdhoc = func(r dispatch.AdhocRequest) (dispatch.Result, error) {
			launched = r
			return dispatch.Result{WindowID: "@9"}, nil
		}
		opts := DispatchOptions{Prompt: "do it", PromptKey: "k", Agent: "go-engineer", Dir: t.TempDir(), Model: "opus", Effort: "low", NewBranch: "fix/foo"}
		if _, err := previewDispatch(opts); err != nil {
			t.Fatal(err)
		}
		if _, err := dispatchPromptResult(opts); err != nil {
			t.Fatal(err)
		}
		if *previewed != launched || launched.NewBranch != "fix/foo" {
			t.Errorf("preview request = %+v\nlaunch request  = %+v", *previewed, launched)
		}
	})
}

// TestRunDispatchPrintPromptLaunchesNothing runs the CLI entry point with
// --print-prompt and checks it previews without launching, consuming an
// approval marker or marking the prompt key used.
func TestRunDispatchPrintPromptLaunchesNothing(t *testing.T) {
	prevStore := ctxstore.Dir()
	ctxstore.SetPathForTest(t.TempDir())
	t.Cleanup(func() { ctxstore.SetPathForTest(prevStore) })
	if err := ctxstore.Set("spec", ctxstore.Entry{Content: "the stored prompt"}); err != nil {
		t.Fatal(err)
	}
	prevValidate, prevMark, prevAdhoc, prevConsume := validateAgentName, markPromptKeyUsed, launchAdhoc, consumeApproval
	t.Cleanup(func() {
		validateAgentName, markPromptKeyUsed, launchAdhoc, consumeApproval = prevValidate, prevMark, prevAdhoc, prevConsume
	})
	validateAgentName = func(string, string) error { return nil }
	markPromptKeyUsed = func(key string) { t.Errorf("marked %q used", key) }
	launchAdhoc = func(dispatch.AdhocRequest) (dispatch.Result, error) {
		t.Error("launched")
		return dispatch.Result{}, errors.New("launched")
	}
	consumeApproval = func(string, []string) error {
		t.Error("consumed an approval marker")
		return dispatchapproval.ErrNotApproved
	}
	launch, adhoc := capturePreviews(t)
	stubIssue(t)
	stubReviewDispatch(t, &reviewStubs{pr: dispatch.PullRequest{HeadRef: "feature", State: "OPEN"}})
	stubReviewerGate(t, &gateStubs{agentSession: true, local: []string{"*"}})
	prevLaunchReview, prevLaunchIssue := launchReview, launchIssue
	t.Cleanup(func() { launchReview, launchIssue = prevLaunchReview, prevLaunchIssue })
	launchReview = func(dispatch.Request) (dispatch.Result, error) { t.Error("review launched"); return dispatch.Result{}, nil }
	launchIssue = func(dispatch.Request) (dispatch.Result, error) { t.Error("issue launched"); return dispatch.Result{}, nil }

	RunDispatch(DispatchOptions{PromptKey: "spec", Agent: "go-engineer", Dir: t.TempDir(), PrintPrompt: true})
	if adhoc.Prompt != "the stored prompt" || adhoc.PromptKey != "spec" {
		t.Errorf("previewed ad-hoc request = %+v", *adhoc)
	}
	RunDispatch(DispatchOptions{Issue: 7, Agent: "go-engineer", Dir: t.TempDir(), PrintPrompt: true})
	if launch.Ticket != 7 {
		t.Errorf("previewed issue request = %+v", *launch)
	}
	RunDispatch(DispatchOptions{ReviewPR: 42, Dir: t.TempDir(), PrintPrompt: true})
	if launch.Mode != dispatch.ModeReviewPR || launch.AgentName != "code-reviewer" {
		t.Errorf("previewed review request = %+v", *launch)
	}
	if e, _, _ := ctxstore.Get("spec"); !e.Used.IsZero() {
		t.Errorf("prompt key marked used at %v", e.Used)
	}
}

func TestValidateDispatchOptionsPrintPrompt(t *testing.T) {
	for _, opts := range []DispatchOptions{
		{Issue: 1, PrintPrompt: true, Wait: true},
		{Issue: 1, PrintPrompt: true, Timeout: 5},
	} {
		if err := validateDispatchOptions(opts); err == nil || !strings.Contains(err.Error(), "--print-prompt launches nothing") {
			t.Errorf("validate(%+v) = %v", opts, err)
		}
	}
	if err := validateDispatchOptions(DispatchOptions{Issue: 1, PrintPrompt: true}); err != nil {
		t.Errorf("plain --print-prompt: %v", err)
	}
}

func TestWritePreview(t *testing.T) {
	tests := []struct {
		name    string
		p       dispatch.Preview
		want    []string
		notWant []string
	}{
		{
			name: "worktree launch",
			p: dispatch.Preview{
				AgentName: "go-engineer", AgentFile: "/h/.claude/agents/go-engineer.md", Base: "base-eng",
				Mode: dispatch.ModeDispatch, Role: dispatch.RoleWorker, Model: "opus", Harness: "claude", Account: "work",
				WorkDir: "/r/.worktrees/x", Branch: "agent/go-engineer/issue-7", Worktree: true,
				System: "SYSTEM TEXT\n", Message: "FIRST MESSAGE",
			},
			want: []string{
				"=== dispatch preview: nothing was launched ===",
				"agent:      go-engineer\n", "agent file: /h/.claude/agents/go-engineer.md\n", "base:       base-eng\n",
				"mode:       dispatch\n", "role:       worker\n", "model:      opus\n", "harness:    claude\n", "account:    work\n",
				"workdir:    /r/.worktrees/x (worktree to create, branch agent/go-engineer/issue-7)\n",
				"=== system prompt ===\nSYSTEM TEXT\n\n=== first message ===\nFIRST MESSAGE\n",
			},
			notWant: []string{"backend:", "note:"},
		},
		{
			name: "built-in agent, interactive, task in system",
			p: dispatch.Preview{
				AgentName: "general-purpose", Mode: dispatch.ModeBare, Role: dispatch.RoleOrchestrator, Harness: "claude",
				WorkDir: "/r", System: "S", TaskInSystem: true, Backend: "ollama",
			},
			want: []string{
				"agent file: (none found: built-in or plugin agent)", "base:       (none)", "model:      (harness default)",
				"backend:    ollama", "workdir:    /r (no worktree)", "note:", "=== first message ===\n(none: the agent starts interactively)\n",
			},
			notWant: []string{"account:"},
		},
		{
			name: "legacy ticket spec",
			p: dispatch.Preview{
				AgentName: "go-engineer", Mode: dispatch.ModeDispatch, Harness: "claude", WorkDir: "/r", System: "S", Message: "M",
				SpecNote: "legacy ticket-275-spec not injected (not repo-scoped); re-set it as ticket-blsmth__agentctl-275-spec",
			},
			want: []string{"note:       legacy ticket-275-spec not injected (not repo-scoped); re-set it as ticket-blsmth__agentctl-275-spec\n"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var b bytes.Buffer
			writePreview(&b, tt.p)
			out := b.String()
			for _, w := range tt.want {
				if !strings.Contains(out, w) {
					t.Errorf("output lacks %q:\n%s", w, out)
				}
			}
			for _, w := range tt.notWant {
				if strings.Contains(out, w) {
					t.Errorf("output has %q:\n%s", w, out)
				}
			}
		})
	}
}

func TestCheckPrintPromptArgs(t *testing.T) {
	tests := []struct {
		argv    []string
		wantErr bool
	}{
		{[]string{"agentctl", "dispatch", "--print-prompt", "-p", "x"}, false},
		{[]string{"agentctl", "dispatch", "-p", "x"}, false},
		{[]string{"agentctl", "dispatch", "--print-prompt", "-p", "x", "--print-prompt=false"}, true},
		{[]string{"agentctl", "dispatch", "--print-prompt=true", "-p", "x"}, true},
		{[]string{"agentctl", "dispatch", "-p", "x", "--print-prompt="}, true},
		{[]string{"agentctl", "status"}, false},
	}
	for _, tt := range tests {
		err := CheckPrintPromptArgs(tt.argv)
		if (err != nil) != tt.wantErr {
			t.Errorf("CheckPrintPromptArgs(%q) = %v, want error %v", tt.argv, err, tt.wantErr)
		}
	}
}
