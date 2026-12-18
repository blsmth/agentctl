package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	ctxstore "github.com/blsmth/agentctl/internal/context"
	"github.com/blsmth/agentctl/internal/dispatchapproval"
	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/hosts"
)

// fakeHostClient records dispatches and answers window polls from windows
// in order (the last one repeats).
type fakeHostClient struct {
	reqs     []hosts.DispatchRequest
	res      hosts.DispatchResult
	err      error
	windows  []fakeWindow
	polls    int
	sessions []string
}

type fakeWindow struct {
	w   fleet.Window
	err error
}

func (f *fakeHostClient) Dispatch(_ context.Context, req hosts.DispatchRequest) (hosts.DispatchResult, error) {
	f.reqs = append(f.reqs, req)
	return f.res, f.err
}

func (f *fakeHostClient) Window(_ context.Context, session, _ string) (fleet.Window, error) {
	f.sessions = append(f.sessions, session)
	i := min(f.polls, len(f.windows)-1)
	f.polls++
	return f.windows[i].w, f.windows[i].err
}

// hostResult is a host's answer to an issue dispatch in window @12.
func hostResult() hosts.DispatchResult {
	return hosts.DispatchResult{
		Result: json.RawMessage(`{"window":"@12","pane":"%40","handle":"a3f9","session_name":"go-engineer","agent":"go-engineer",` +
			`"mode":"dispatch","branch":"agent/go-engineer/issue-42","worktree":"/home/b/code/r/.worktrees/agent-go-engineer-issue-42",` +
			`"shared_checkout":false,"model":"opus","account":"","harness":"claude"}`),
		HostSession: "agentctl-r", WindowID: "@12", SessionID: "s-1",
	}
}

// hostTestDeps are deps for a shell caller with host homelab paired, every
// checkout in o/r, and c as the host.
func hostTestDeps(c *fakeHostClient) hostDispatchDeps {
	return hostDispatchDeps{
		callerIsAgent: func() bool { return false },
		windowID:      func() string { return "@7" },
		args:          func() []string { return nil },
		consume: func(string, []string) (dispatchapproval.HostDispatch, error) {
			return dispatchapproval.HostDispatch{}, dispatchapproval.ErrNotApproved
		},
		hostNames:     func() []string { return []string{"homelab"} },
		client:        func(string) (hostDispatchClient, error) { return c, nil },
		repoOf:        func(string) (string, error) { return "o/r", nil },
		cwd:           func() string { return "/nonexistent/checkout" },
		applyTemplate: func(o DispatchOptions, _ string) (DispatchOptions, error) { return o, nil },
		promptKey:     func(key string) (string, error) { return "", errors.New("no key " + key) },
		ticketSpec:    func(string, int, string) *ctxstore.Entry { return nil },
		parent: func(w string) hosts.DispatchParent {
			return hosts.DispatchParent{ControllerWindow: w, SessionID: "parent-sess", Agent: "lead"}
		},
		markUsed: func(string) {},
		interval: hostWaitInterval,
	}
}

func runHostTest(t *testing.T, opts DispatchOptions, d hostDispatchDeps) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = runHostDispatch(t.Context(), &out, &errOut, opts, d)
	return code, out.String(), errOut.String()
}

func TestCheckHostDispatchOptions(t *testing.T) {
	names := func() []string { return []string{"homelab"} }
	tests := []struct {
		name string
		opts DispatchOptions
		want string
	}{
		{"review", DispatchOptions{Host: "homelab", ReviewPR: 4}, "--review-pr is not supported with --host"},
		{"author", DispatchOptions{Host: "homelab", Issue: 4, Author: "@3"}, "--author"},
		{"branch", DispatchOptions{Host: "homelab", Issue: 4, NewBranch: "b"}, "--branch"},
		{"print prompt", DispatchOptions{Host: "homelab", Issue: 4, PrintPrompt: true}, "--print-prompt"},
		{"bad name", DispatchOptions{Host: "Home", Issue: 4}, "invalid host name"},
		{"local", DispatchOptions{Host: "local", Issue: 4}, "reserved"},
		{"unpaired", DispatchOptions{Host: "elsewhere", Issue: 4}, "no paired host"},
		{"ok", DispatchOptions{Host: "homelab", Issue: 4}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkHostDispatchOptions(tt.opts, names)
			if tt.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

// --review-pr --host is refused before anything else runs.
func TestRunHostDispatch_ReviewRefused(t *testing.T) {
	c := &fakeHostClient{}
	code, _, stderr := runHostTest(t, DispatchOptions{Host: "homelab", ReviewPR: 4}, hostTestDeps(c))
	if code != 1 || !strings.Contains(stderr, "--review-pr is not supported with --host") || len(c.reqs) != 0 {
		t.Fatalf("code=%d stderr=%q reqs=%d", code, stderr, len(c.reqs))
	}
}

// From an agent session no pin means no launch, whatever the words: a
// brace, glob or xargs the hook never saw leaves nothing recorded.
func TestRunHostDispatch_AgentNeedsPin(t *testing.T) {
	for _, argv := range [][]string{
		{"--host", "homelab", "--issue", "4"},
		{"--hos" + "t=homelab", "--issue", "4"},
		{"--issue", "4", "--host", "homelab", "--host", "homelab"},
	} {
		c := &fakeHostClient{res: hostResult()}
		d := hostTestDeps(c)
		d.callerIsAgent = func() bool { return true }
		d.args = func() []string { return argv }
		var consumed [][]string
		d.consume = func(_ string, args []string) (dispatchapproval.HostDispatch, error) {
			consumed = append(consumed, args)
			return dispatchapproval.HostDispatch{}, dispatchapproval.ErrNotApproved
		}
		code, _, stderr := runHostTest(t, DispatchOptions{Host: "homelab", Issue: 4}, d)
		if code != 1 || !strings.Contains(stderr, "no human approval was recorded") || len(c.reqs) != 0 {
			t.Fatalf("%q: code=%d stderr=%q reqs=%d", argv, code, stderr, len(c.reqs))
		}
		if len(consumed) != 1 || !slices.Equal(consumed[0], argv) {
			t.Errorf("consumed %q, want the argv %q", consumed, argv)
		}
	}
}

// From an agent session the pinned text is sent, even when the context key
// changed after the popup, and the approval is named.
func TestRunHostDispatch_PinUsedAfterKeyChanges(t *testing.T) {
	c := &fakeHostClient{res: hostResult()}
	d := hostTestDeps(c)
	d.callerIsAgent = func() bool { return true }
	argv := []string{"--host", "homelab", "-a", "go-engineer", "-k", "brief"}
	d.args = func() []string { return argv }
	pin := dispatchapproval.HostDispatch{Repo: "o/r", Agent: "go-engineer", Model: "opus", Prompt: "approved text", Source: "phone"}
	d.consume = func(w string, args []string) (dispatchapproval.HostDispatch, error) {
		if w != "@7" || !slices.Equal(args, argv) {
			return dispatchapproval.HostDispatch{}, dispatchapproval.ErrNotApproved
		}
		return pin, nil
	}
	d.promptKey = func(string) (string, error) { return "changed after approval", nil }
	var used []string
	d.markUsed = func(k string) { used = append(used, k) }

	code, _, stderr := runHostTest(t, DispatchOptions{Host: "homelab", Agent: "go-engineer", PromptKey: "brief"}, d)
	if code != 0 {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stderr, "changed after approval; sending the approved text") {
		t.Errorf("no warning: %q", stderr)
	}
	r := c.reqs[0]
	if r.Prompt != "approved text" || r.Repo != "o/r" || r.Model != "opus" || r.Mode != hosts.DispatchModeAdhoc || r.Agent != "go-engineer" {
		t.Errorf("request = %+v", r)
	}
	if r.Approval.Source != hosts.ApprovalPhone || r.Approval.PayloadSHA256 != pin.Hash() || r.Approval.ID != dispatchapproval.ShortKey("@7", argv) {
		t.Errorf("approval = %+v", r.Approval)
	}
	if r.Parent != (hosts.DispatchParent{ControllerWindow: "@7", SessionID: "parent-sess", Agent: "lead"}) {
		t.Errorf("parent = %+v", r.Parent)
	}
	if !slices.Equal(used, []string{"brief"}) {
		t.Errorf("marked used = %q", used)
	}
}

func TestRunHostDispatch_PinnedIssueSpec(t *testing.T) {
	c := &fakeHostClient{res: hostResult()}
	d := hostTestDeps(c)
	d.callerIsAgent = func() bool { return true }
	spec := &ctxstore.Entry{Key: ctxstore.TicketSpecKey("o/r", 42), Content: "the approved spec"}
	d.consume = func(string, []string) (dispatchapproval.HostDispatch, error) {
		return dispatchapproval.HostDispatch{Repo: "o/r", Agent: "go-engineer", Spec: spec, Source: "laptop"}, nil
	}
	d.ticketSpec = func(string, int, string) *ctxstore.Entry {
		t.Error("an agent session read the context store")
		return nil
	}
	if code, _, stderr := runHostTest(t, DispatchOptions{Host: "homelab", Issue: 42, Repo: "o/r"}, d); code != 0 {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
	r := c.reqs[0]
	if r.Mode != hosts.DispatchModeIssue || r.Issue != 42 || r.Prompt != "" || r.Spec == nil || r.Spec.Content != "the approved spec" || r.Agent != "go-engineer" {
		t.Errorf("request = %+v (spec %+v)", r, r.Spec)
	}
	if r.Approval.Source != hosts.ApprovalLaptop {
		t.Errorf("source = %q", r.Approval.Source)
	}
}

func TestRunHostDispatch_PinRepoMismatch(t *testing.T) {
	c := &fakeHostClient{res: hostResult()}
	d := hostTestDeps(c)
	d.callerIsAgent = func() bool { return true }
	d.consume = func(string, []string) (dispatchapproval.HostDispatch, error) {
		return dispatchapproval.HostDispatch{Repo: "o/r", Prompt: "p", Agent: "x"}, nil
	}
	code, _, stderr := runHostTest(t, DispatchOptions{Host: "homelab", Agent: "x", Prompt: "p", Repo: "o/other"}, d)
	if code != 1 || !strings.Contains(stderr, "approval was for repo o/r") || len(c.reqs) != 0 {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
}

// A person in a plain shell gets no popup: the key and spec are read here
// and the host records a shell approval.
func TestRunHostDispatch_ShellReadsFresh(t *testing.T) {
	c := &fakeHostClient{res: hostResult()}
	d := hostTestDeps(c)
	d.promptKey = func(string) (string, error) { return "fresh text", nil }
	if code, _, stderr := runHostTest(t, DispatchOptions{Host: "homelab", Agent: "x", PromptKey: "k"}, d); code != 0 {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
	r := c.reqs[0]
	if r.Prompt != "fresh text" || r.Approval.Source != hosts.ApprovalShell || r.Approval.PayloadSHA256 == "" || r.Parent != (hosts.DispatchParent{}) {
		t.Errorf("request = %+v", r)
	}

	c = &fakeHostClient{res: hostResult()}
	d = hostTestDeps(c)
	d.ticketSpec = func(repo string, n int, _ string) *ctxstore.Entry {
		return &ctxstore.Entry{Key: ctxstore.TicketSpecKey(repo, n), Content: "spec"}
	}
	if code, _, _ := runHostTest(t, DispatchOptions{Host: "homelab", Issue: 9}, d); code != 0 {
		t.Fatal("issue dispatch failed")
	}
	if r := c.reqs[0]; r.Spec == nil || r.Spec.Key != "ticket-o__r-9-spec" || r.Agent != "" {
		t.Errorf("request = %+v", r)
	}
}

func TestRunHostDispatch_NotAGitHubRepo(t *testing.T) {
	c := &fakeHostClient{}
	d := hostTestDeps(c)
	d.repoOf = func(string) (string, error) { return "", errors.New("not a repo") }
	code, _, stderr := runHostTest(t, DispatchOptions{Host: "homelab", Issue: 4}, d)
	if code != 1 || !strings.Contains(stderr, "--host needs a GitHub repo (or --repo owner/name)") {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
}

func TestRunHostDispatch_HostRefuses(t *testing.T) {
	c := &fakeHostClient{err: &hosts.APIError{Status: http.StatusConflict, Code: "repo_not_cloned", Message: "homelab has no clone of o/r under ~/code; clone it there and retry"}}
	code, stdout, stderr := runHostTest(t, DispatchOptions{Host: "homelab", Issue: 4}, hostTestDeps(c))
	if code != 1 || !strings.Contains(stderr, "no clone of o/r") || strings.Contains(stdout, "dispatch-result") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

// The human line and the dispatch-result line of a --host launch: window
// and handle host-qualified, no session name or pane.
func TestRunHostDispatch_ResultLineGolden(t *testing.T) {
	c := &fakeHostClient{res: hostResult()}
	code, stdout, stderr := runHostTest(t, DispatchOptions{Host: "homelab", Issue: 42}, hostTestDeps(c))
	if code != 0 {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
	checkGolden(t, "dispatch_host_result.golden", []byte(stdout))
	_, raw, _ := strings.Cut(strings.TrimSpace(stdout), dispatchResultPrefix)
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]any{"window": "homelab:@12", "host": "homelab", "handle": "homelab:a3f9", "session_name": "", "pane": "", "messaging": "agentctl-notice"} {
		if m[k] != want {
			t.Errorf("%s = %v, want %v", k, m[k], want)
		}
	}
}

// --wait polls the host's window with the local exit codes.
func TestRunHostDispatch_Wait(t *testing.T) {
	tests := []struct {
		name    string
		windows []fakeWindow
		timeout time.Duration
		want    int
		polls   int
	}{
		{"done", []fakeWindow{{w: fleet.Window{}}, {w: fleet.Window{Done: true}}}, 0, 0, 2},
		{"gone", []fakeWindow{{err: &hosts.APIError{Status: http.StatusNotFound}}}, 0, 1, 1},
		{"launch failed", []fakeWindow{{w: fleet.Window{Launch: "failed", LaunchError: "boom"}}}, 0, 3, 1},
		{"blip then done", []fakeWindow{{err: errors.New("connection reset")}, {w: fleet.Window{Done: true}}}, 0, 0, 2},
		{"timeout", []fakeWindow{{w: fleet.Window{}}}, 12 * time.Second, 2, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := &fakeHostClient{res: hostResult(), windows: tt.windows}
				code, _, stderr := runHostTest(t, DispatchOptions{Host: "homelab", Issue: 42, Wait: true, Timeout: tt.timeout}, hostTestDeps(c))
				if code != tt.want {
					t.Fatalf("code = %d, want %d (stderr %q)", code, tt.want, stderr)
				}
				if c.polls != tt.polls {
					t.Errorf("polls = %d, want %d", c.polls, tt.polls)
				}
				if c.sessions[0] != "agentctl-r" {
					t.Errorf("polled session %q", c.sessions[0])
				}
				if tt.want == 3 && !strings.Contains(stderr, "launch failed: boom") {
					t.Errorf("stderr = %q", stderr)
				}
			})
		})
	}
}
