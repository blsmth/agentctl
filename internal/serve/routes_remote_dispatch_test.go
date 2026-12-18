package serve

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/blsmth/agentctl/internal/remoteapproval"
	"github.com/blsmth/agentctl/internal/remotedispatch"
)

const testPayloadSHA = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// remoteEnv is a write env with allow_write on, a dispatch controller, and
// fake repo lookup, plan and helper run.
type remoteEnv struct {
	*writeEnv
	ctl  Device
	tok  string
	mu   sync.Mutex
	runs []remoteRun
	// out and err are what the fake helper answers.
	out string
	err error
}

// remoteRun is one fake helper run: its root and the job serve wrote.
type remoteRun struct {
	root string
	job  remotedispatch.Job
}

const remoteClone = "/home/u/code/agentctl"

func newRemoteEnv(t *testing.T, allowWrite bool) *remoteEnv {
	t.Helper()
	re := &remoteEnv{out: remotedispatch.LaunchedPrefix + `{"host_session":"agentctl-agentctl","window_id":"@31","session_id":"u-31"}` + "\n" +
		`dispatch-result: {"window":"@31","agent":"go-engineer","mode":"dispatch"}` + "\n"}
	var serveDir string
	re.writeEnv = newWriteEnvWith(t, allowWrite, func(o *Options) {
		serveDir = o.Dir
		o.FindRepo = func(repo string) (string, bool) {
			if strings.EqualFold(repo, "blsmth/agentctl") {
				return remoteClone, true
			}
			return "", false
		}
		o.RemoteDispatchPlan = func(root string, j remotedispatch.Job) remoteapproval.Details {
			return remoteapproval.Details{Project: "agentctl", Dir: root, Agent: j.Agent, Mode: planMode(j)}
		}
		o.RemoteDispatchRun = func(_ context.Context, root, jobID string) (string, error) {
			// Consume the job the way the helper does: it must be in the
			// serve dir, single use.
			job, err := remotedispatch.ConsumeJob(serveDir, jobID, time.Now())
			if err != nil {
				return "", err
			}
			re.mu.Lock()
			defer re.mu.Unlock()
			re.runs = append(re.runs, remoteRun{root: root, job: job})
			return re.out, re.err
		}
	})
	re.ctl, re.tok = re.pairController(t, "macbook", ScopeRead, ScopeDispatch)
	return re
}

func (re *remoteEnv) dispatch(body string, opts ...reqOpt) (int, apiError, []byte) {
	opts = append([]reqOpt{withBearer(re.tok)}, opts...)
	w := send(re.Handler(), http.MethodPost, "/v1/remote/dispatch", body, opts...)
	var e apiError
	_ = json.Unmarshal(w.Body.Bytes(), &e)
	return w.Code, e, w.Body.Bytes()
}

const issueBody = `{"repo":"blsmth/agentctl","mode":"issue","issue":42,"agent":"go-engineer",` +
	`"spec":{"key":"ticket-blsmth__agentctl-42-spec","agent":"go-engineer","content":"## Spec\n\nDo the thing.\n"},` +
	`"parent":{"controller_window":"@12","session_id":"0b1c-22","agent":"orchestrator"},` +
	`"approval":{"source":"laptop","id":"a3f9","payload_sha256":"` + testPayloadSHA + `"}}`

func TestRemoteDispatchIssue(t *testing.T) {
	re := newRemoteEnv(t, true)
	code, e, body := re.dispatch(issueBody, withHeader(OnBehalfOfHeader, "orchestrator @12"))
	if code != http.StatusOK {
		t.Fatalf("status %d (%+v)", code, e)
	}
	var res RemoteDispatchResult
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatal(err)
	}
	if res.HostSession != "agentctl-agentctl" || res.WindowID != "@31" || res.SessionID != "u-31" ||
		!strings.Contains(string(res.Result), `"window":"@31"`) {
		t.Errorf("result = %+v (%s)", res, res.Result)
	}
	if len(re.runs) != 1 {
		t.Fatalf("runs = %d", len(re.runs))
	}
	run := re.runs[0]
	j := run.job
	if run.root != remoteClone || j.Dir != remoteClone || j.Mode != remotedispatch.ModeIssue || j.Issue != 42 || j.Agent != "go-engineer" {
		t.Errorf("job = %+v in %s", j, run.root)
	}
	// The spec travels verbatim; nothing is looked up by key.
	if j.Spec == nil || j.Spec.Key != "ticket-blsmth__agentctl-42-spec" || j.Spec.Content != "## Spec\n\nDo the thing.\n" {
		t.Errorf("spec = %+v", j.Spec)
	}
	if p := j.Parent; p.ControllerID != re.ctl.ID || p.ControllerName != "macbook" || p.Window != "@12" || p.SessionID != "0b1c-22" || p.Agent != "orchestrator" {
		t.Errorf("parent = %+v", p)
	}
	lines := re.auditLines(t)
	if len(lines) != 2 || lines[0].Result != auditAttemptResult {
		t.Fatalf("audit = %+v", lines)
	}
	a := lines[1]
	if a.Action != "remote-dispatch" || a.Result != "ok" || a.ApprovalRef != "laptop:a3f9" || a.PayloadSHA256 != testPayloadSHA ||
		a.OnBehalfOf != "orchestrator @12" || a.ClientKind != KindController || a.Agent != "go-engineer" ||
		a.Project != remoteClone || a.Window != "@31" || a.Session != "agentctl-agentctl" || a.BodySHA256 == "" {
		t.Errorf("audit line = %+v", a)
	}
	// The job file is gone once the dispatch answered.
	if _, err := remotedispatch.ConsumeJob(re.dir, strings.Repeat("0", 32), time.Now()); err == nil {
		t.Error("a job is left")
	}
}

func TestRemoteDispatchAdhoc(t *testing.T) {
	re := newRemoteEnv(t, true)
	body := `{"repo":"BLSMTH/agentctl","mode":"adhoc","prompt":"Fix the flaky test","agent":"go-engineer","no_worktree":true,` +
		`"template":"fix-test","instructions":"  be brief  ","model":"sonnet","effort":"high",` +
		`"approval":{"source":"shell"}}`
	code, e, _ := re.dispatch(body)
	if code != http.StatusOK {
		t.Fatalf("status %d (%+v)", code, e)
	}
	j := re.runs[0].job
	if j.Mode != remotedispatch.ModeAdhoc || j.Prompt != "Fix the flaky test" || !j.NoWorktree || j.Template != "fix-test" ||
		j.Instructions != "be brief" || j.Model != "sonnet" || j.Effort != "high" || j.Spec != nil || j.Repo != "BLSMTH/agentctl" {
		t.Errorf("job = %+v", j)
	}
	if a := re.auditLines(t)[1]; a.ApprovalRef != "shell" || a.PayloadSHA256 != "" {
		t.Errorf("audit = %+v", a)
	}
}

func TestRemoteDispatchRefusals(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		setup    func(re *remoteEnv) func()
		helper   error
		want     int
		wantCode string
		wantMsg  string
	}{
		{name: "review pr", body: `{"repo":"blsmth/agentctl","mode":"issue","issue":1,"review_pr":7,"approval":{"source":"shell"}}`,
			want: http.StatusBadRequest, wantCode: codeUnsupportedMode},
		{name: "review mode", body: `{"repo":"blsmth/agentctl","mode":"review-pr","approval":{"source":"shell"}}`,
			want: http.StatusBadRequest, wantCode: codeUnsupportedMode},
		{name: "not cloned", body: `{"repo":"blsmth/other","mode":"issue","issue":1,"approval":{"source":"shell"}}`,
			want: http.StatusConflict, wantCode: codeRepoNotCloned, wantMsg: "has no clone of blsmth/other under ~/code; clone it there and retry"},
		{name: "busy", body: issueBody, setup: func(re *remoteEnv) func() {
			release, _ := re.remoteDispatches.acquire("blsmth/agentctl")
			return release
		}, want: http.StatusConflict, wantCode: codeBusy},
		{name: "helper fails", body: issueBody, helper: errors.New(`unknown agent "nope"`),
			want: http.StatusBadGateway, wantCode: codeActionFailed, wantMsg: `unknown agent "nope"`},
		{name: "no approval", body: `{"repo":"blsmth/agentctl","mode":"issue","issue":1}`,
			want: http.StatusBadRequest, wantCode: codeBadRequest},
		{name: "unknown field", body: `{"repo":"blsmth/agentctl","mode":"issue","issue":1,"prompt_key":"k","approval":{"source":"shell"}}`,
			want: http.StatusBadRequest, wantCode: codeBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			re := newRemoteEnv(t, true)
			re.err = tt.helper
			if tt.setup != nil {
				defer tt.setup(re)()
			}
			code, e, _ := re.dispatch(tt.body)
			if code != tt.want || e.Code != tt.wantCode || !strings.Contains(e.Error, tt.wantMsg) {
				t.Fatalf("got %d %+v, want %d %s %q", code, e, tt.want, tt.wantCode, tt.wantMsg)
			}
			lines := re.auditLines(t)
			if last := lines[len(lines)-1]; last.Action != "remote-dispatch" || last.Result != tt.wantCode {
				t.Errorf("audit = %+v", last)
			}
			if tt.helper == nil && len(re.runs) != 0 {
				t.Errorf("helper ran %d times", len(re.runs))
			}
		})
	}
}

// TestRemoteDispatchAccess pins who reaches the routes: a controller with
// the dispatch scope and allow_write; never a phone.
func TestRemoteDispatchAccess(t *testing.T) {
	for _, path := range []string{"/v1/remote/dispatch", "/v1/remote/dispatch/plan"} {
		t.Run(path, func(t *testing.T) {
			re := newRemoteEnv(t, true)
			_, act := re.pairController(t, "act", ScopeRead, ScopeAct, ScopeApprove)
			off := newRemoteEnv(t, false)
			tests := []struct {
				name     string
				env      *remoteEnv
				opt      reqOpt
				wantCode string
			}{
				{name: "phone", env: re, opt: withCookie(re.writeEnv.tok), wantCode: codeForbiddenScope},
				{name: "controller without dispatch", env: re, opt: withBearer(act), wantCode: codeForbiddenScope},
				{name: "allow_write off", env: off, opt: withBearer(off.tok), wantCode: codeWriteDisabled},
			}
			for _, tt := range tests {
				w := send(tt.env.Handler(), http.MethodPost, path, issueBody, tt.opt)
				if w.Code != http.StatusForbidden || decodeError(t, w.Body.String()).Code != tt.wantCode {
					t.Errorf("%s: %d %s, want 403 %s", tt.name, w.Code, w.Body, tt.wantCode)
				}
				lines := tt.env.auditLines(t)
				if len(lines) == 0 || lines[len(lines)-1].Result != tt.wantCode || !strings.HasPrefix(lines[len(lines)-1].Action, "remote-dispatch") {
					t.Errorf("%s: audit = %+v", tt.name, lines)
				}
				if len(tt.env.runs) != 0 {
					t.Errorf("%s: helper ran", tt.name)
				}
			}
		})
	}
}

func TestRemoteDispatchPlan(t *testing.T) {
	re := newRemoteEnv(t, true)
	post := func(body string) RemoteDispatchPlan {
		t.Helper()
		w := send(re.Handler(), http.MethodPost, "/v1/remote/dispatch/plan", body, withBearer(re.tok))
		if w.Code != http.StatusOK {
			t.Fatalf("status %d (%s)", w.Code, w.Body)
		}
		var p RemoteDispatchPlan
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// No approval yet: the plan precedes it.
	p := post(`{"repo":"blsmth/agentctl","mode":"issue","issue":42,"agent":"go-engineer"}`)
	if !p.RepoCloned || p.ResolvedDir != remoteClone || p.Project != "agentctl" || p.Mode != "issue #42" || p.Agent != "go-engineer" {
		t.Errorf("plan = %+v", p)
	}
	p = post(`{"repo":"blsmth/other","mode":"adhoc","prompt":"x","agent":"go-engineer"}`)
	if p.RepoCloned || p.ResolvedDir != "" || p.Mode != "ad-hoc" || p.Agent != "go-engineer" {
		t.Errorf("uncloned plan = %+v", p)
	}
	if len(re.runs) != 0 {
		t.Errorf("plan ran the helper")
	}
	w := send(re.Handler(), http.MethodPost, "/v1/remote/dispatch/plan", `{"repo":"blsmth/agentctl","mode":"issue","issue":1,"review_pr":2}`, withBearer(re.tok))
	if e := decodeError(t, w.Body.String()); w.Code != http.StatusBadRequest || e.Code != codeUnsupportedMode {
		t.Errorf("review plan: %d %+v", w.Code, e)
	}
	if lines := re.auditLines(t); len(lines) != 3 || lines[0].Action != "remote-dispatch-plan" || slices.ContainsFunc(lines, func(a auditEntry) bool { return a.Result == auditAttemptResult }) {
		t.Errorf("plan audit = %+v", lines)
	}
}

func TestValidateRemoteDispatch(t *testing.T) {
	base := func() remoteDispatchIn {
		return remoteDispatchIn{
			Repo: "blsmth/agentctl", Mode: "adhoc", Prompt: "do it", Agent: "go-engineer",
			Approval: remoteApprove{Source: approvalLaptop, PayloadSHA256: testPayloadSHA},
		}
	}
	long := strings.Repeat("x", maxPromptRunes+1)
	tests := []struct {
		name     string
		mutate   func(*remoteDispatchIn)
		wantCode string
		wantMsg  string
	}{
		{name: "ok", mutate: func(*remoteDispatchIn) {}},
		{name: "ok issue", mutate: func(in *remoteDispatchIn) { in.Mode, in.Issue, in.Prompt, in.Agent = "issue", 9, "", "" }},
		{name: "ok issue spec", mutate: func(in *remoteDispatchIn) {
			in.Mode, in.Issue, in.Prompt = "issue", 9, ""
			in.Spec = &remoteSpecIn{Key: "ticket-blsmth__agentctl-9-spec", Content: "spec\ttext\n"}
		}},
		{name: "review pr", mutate: func(in *remoteDispatchIn) { in.ReviewPR = 3 }, wantCode: codeUnsupportedMode},
		{name: "bad repo", mutate: func(in *remoteDispatchIn) { in.Repo = "../../etc" }, wantMsg: "repo"},
		{name: "repo with space", mutate: func(in *remoteDispatchIn) { in.Repo = "a/b c" }, wantMsg: "repo"},
		{name: "bad mode", mutate: func(in *remoteDispatchIn) { in.Mode = "bare" }, wantMsg: "mode"},
		{name: "issue zero", mutate: func(in *remoteDispatchIn) { in.Mode, in.Prompt = "issue", "" }, wantMsg: "issue"},
		{name: "issue with prompt", mutate: func(in *remoteDispatchIn) { in.Mode, in.Issue = "issue", 3 }, wantMsg: "no prompt"},
		{name: "spec wrong issue", mutate: func(in *remoteDispatchIn) {
			in.Mode, in.Issue, in.Prompt = "issue", 9, ""
			in.Spec = &remoteSpecIn{Key: "ticket-blsmth__agentctl-8-spec", Content: "x"}
		}, wantMsg: "spec.key"},
		{name: "uppercase spec key", mutate: func(in *remoteDispatchIn) {
			in.Mode, in.Issue, in.Prompt = "issue", 9, ""
			in.Spec = &remoteSpecIn{Key: "ticket-BLSMTH__agentctl-9-spec", Content: "x"}
		}, wantMsg: "spec.key"},
		{name: "spec too large", mutate: func(in *remoteDispatchIn) {
			in.Mode, in.Issue, in.Prompt = "issue", 9, ""
			in.Spec = &remoteSpecIn{Key: "ticket-blsmth__agentctl-9-spec", Content: strings.Repeat("x", 8*1024+1)}
		}, wantCode: codeTooLarge},
		{name: "legacy spec key", mutate: func(in *remoteDispatchIn) {
			in.Mode, in.Issue, in.Prompt = "issue", 9, ""
			in.Spec = &remoteSpecIn{Key: "ticket-9-spec", Content: "x"}
		}, wantMsg: "spec.key"},
		{name: "spec control chars", mutate: func(in *remoteDispatchIn) {
			in.Mode, in.Issue, in.Prompt = "issue", 9, ""
			in.Spec = &remoteSpecIn{Key: "ticket-blsmth__agentctl-9-spec", Content: "x\x1b[2J"}
		}, wantMsg: "control"},
		{name: "adhoc spec", mutate: func(in *remoteDispatchIn) { in.Spec = &remoteSpecIn{Key: "k", Content: "x"} }, wantMsg: "no issue or spec"},
		{name: "adhoc no agent", mutate: func(in *remoteDispatchIn) { in.Agent = "" }, wantCode: codeUnknownAgent},
		{name: "adhoc empty prompt", mutate: func(in *remoteDispatchIn) { in.Prompt = "  " }, wantMsg: "required"},
		{name: "prompt escape", mutate: func(in *remoteDispatchIn) { in.Prompt = "hi\x1b]0;x\a" }, wantMsg: "control"},
		{name: "prompt too long", mutate: func(in *remoteDispatchIn) { in.Prompt = long }, wantCode: codeTooLarge},
		{name: "agent format", mutate: func(in *remoteDispatchIn) { in.Agent = "#(rm -rf ~)" }, wantCode: codeUnknownAgent},
		{name: "model", mutate: func(in *remoteDispatchIn) { in.Model = "sonnet; rm" }, wantMsg: "model"},
		{name: "effort", mutate: func(in *remoteDispatchIn) { in.Effort = "max!" }},
		{name: "backend", mutate: func(in *remoteDispatchIn) { in.Backend = "#(x)" }, wantMsg: "backend"},
		{name: "account", mutate: func(in *remoteDispatchIn) { in.Account = "a b" }, wantMsg: "account"},
		{name: "harness", mutate: func(in *remoteDispatchIn) { in.Harness = "-x" }, wantMsg: "harness"},
		{name: "template", mutate: func(in *remoteDispatchIn) { in.Template = "../t" }, wantMsg: "template"},
		{name: "instructions", mutate: func(in *remoteDispatchIn) { in.Instructions = "a\x07" }, wantMsg: "control"},
		{name: "parent window", mutate: func(in *remoteDispatchIn) { in.Parent.ControllerWindow = "#{pane_id}" }, wantMsg: "controller_window"},
		{name: "parent session", mutate: func(in *remoteDispatchIn) { in.Parent.SessionID = "a b" }, wantMsg: "session_id"},
		{name: "parent agent", mutate: func(in *remoteDispatchIn) { in.Parent.Agent = "a`b`" }, wantMsg: "parent.agent"},
		{name: "approval source", mutate: func(in *remoteDispatchIn) { in.Approval.Source = "self" }, wantMsg: "approval.source"},
		{name: "approval hash missing", mutate: func(in *remoteDispatchIn) { in.Approval.PayloadSHA256 = "" }, wantMsg: "payload_sha256"},
		{name: "approval id", mutate: func(in *remoteDispatchIn) { in.Approval.ID = "a b" }, wantMsg: "approval.id"},
		{name: "shell hash bad", mutate: func(in *remoteDispatchIn) { in.Approval = remoteApprove{Source: approvalShell, PayloadSHA256: "zz"} }, wantMsg: "payload_sha256"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := base()
			tt.mutate(&in)
			_, out, ok := validateRemoteDispatch(in, true)
			if tt.name == "ok" || strings.HasPrefix(tt.name, "ok ") {
				if !ok {
					t.Fatalf("refused: %+v", out)
				}
				return
			}
			if ok {
				t.Fatal("accepted")
			}
			code := tt.wantCode
			if code == "" {
				code = codeBadRequest
			}
			if out.code != code || !strings.Contains(out.msg, tt.wantMsg) {
				t.Errorf("got %s %q, want %s %q", out.code, out.msg, code, tt.wantMsg)
			}
		})
	}
}

func TestRemoteDispatchCommand(t *testing.T) {
	parent := []string{"PATH=/usr/bin", "AGENTCTL_RUNTIME_DIR=/serve/pin/.agentctl", "AGENTCTL_SESSION_ID=leak", "PWD=/"}
	c := remoteDispatchCommand(t.Context(), "/usr/local/bin/agentctl", remoteClone, "abc", parent)
	if !slices.Equal(c.Args, []string{"/usr/local/bin/agentctl", "remote-dispatch-run", "abc"}) || c.Dir != remoteClone {
		t.Errorf("argv = %q in %s", c.Args, c.Dir)
	}
	if !slices.Contains(c.Env, "AGENTCTL_RUNTIME_DIR="+remoteClone+"/.agentctl") || !slices.Contains(c.Env, "PWD="+remoteClone) ||
		slices.Contains(c.Env, "AGENTCTL_SESSION_ID=leak") || !slices.Contains(c.Env, "PATH=/usr/bin") {
		t.Errorf("env = %q", c.Env)
	}
	for _, kv := range c.Env {
		if kv == "AGENTCTL_RUNTIME_DIR=/serve/pin/.agentctl" {
			t.Errorf("serve's runtime pin leaked: %q", c.Env)
		}
	}
}

// TestRemoteDispatchSpawnStubbed guards the TestMain stub: a server built
// without RemoteDispatchRun must not spawn a real helper.
func TestRemoteDispatchSpawnStubbed(t *testing.T) {
	_, err := spawnRemoteDispatch(t.Context(), remoteClone, strings.Repeat("a", 32))
	if err == nil || !strings.Contains(err.Error(), "no remote dispatch spawn stubbed") {
		t.Fatalf("err = %v", err)
	}
}
