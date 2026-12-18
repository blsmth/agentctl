package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	ctxstore "github.com/blsmth/agentctl/internal/context"
	"github.com/blsmth/agentctl/internal/dispatch"
	"github.com/blsmth/agentctl/internal/remotedispatch"
	"github.com/blsmth/agentctl/internal/windowstate"
)

// fakeRemoteDispatch records what runRemoteDispatch launches.
type fakeRemoteDispatch struct {
	ensured   []string
	validated []string
	issue     *DispatchOptions
	adhoc     *dispatch.AdhocRequest
}

func (f *fakeRemoteDispatch) deps(serveDir string) remoteDispatchDeps {
	res := dispatch.Result{WindowID: "@31", SessionID: "u-31", AgentName: "go-engineer"}
	return remoteDispatchDeps{
		serveDir:      func() (string, error) { return serveDir, nil },
		now:           time.Now,
		ensureSession: func(dir string) error { f.ensured = append(f.ensured, dir); return nil },
		sessionName:   func() string { return "agentctl-agentctl" },
		validateAgent: func(name, _ string) error {
			f.validated = append(f.validated, name)
			if name == "nope" {
				return errors.New(`unknown agent "nope"`)
			}
			return nil
		},
		launchIssue: func(o DispatchOptions) (dispatch.Result, error) { f.issue = &o; return res, nil },
		launchAdhoc: func(r dispatch.AdhocRequest) (dispatch.Result, error) { f.adhoc = &r; return res, nil },
		printResult: func(w io.Writer, r dispatch.Result) {
			fmt.Fprintf(w, `dispatch-result: {"window":%q}`+"\n", r.WindowID)
		},
	}
}

func TestRunRemoteDispatch(t *testing.T) {
	const dir = "/home/u/code/agentctl"
	parent := windowstate.RemoteParent{ControllerID: "c0ffee", ControllerName: "macbook", Window: "@12", SessionID: "s-1", Agent: "orch"}
	spec := &ctxstore.Entry{Key: "ticket-blsmth__agentctl-42-spec", Content: "the spec"}
	tests := []struct {
		name    string
		job     remotedispatch.Job
		wantErr string
		check   func(t *testing.T, f *fakeRemoteDispatch)
	}{
		{
			name: "issue",
			job: remotedispatch.Job{Dir: dir, Repo: "blsmth/agentctl", Mode: remotedispatch.ModeIssue, Issue: 42, Spec: spec,
				Agent: "go-engineer", Model: "opus", Effort: "high", Instructions: "be brief", Parent: parent},
			check: func(t *testing.T, f *fakeRemoteDispatch) {
				o := f.issue
				if o == nil || f.adhoc != nil {
					t.Fatalf("issue %v adhoc %v", o, f.adhoc)
				}
				if o.Issue != 42 || o.Dir != dir || o.Repo != "blsmth/agentctl" || !o.Detached || o.Agent != "go-engineer" ||
					o.Model != "opus" || o.Effort != "high" || o.Instructions != "be brief" || o.Prompt != "" || o.PromptKey != "" {
					t.Errorf("options = %+v", *o)
				}
				if o.TicketSpec == nil || o.TicketSpec.Key != spec.Key || o.TicketSpec.Content != spec.Content || o.RemoteParent == nil || *o.RemoteParent != parent {
					t.Errorf("spec %+v parent %+v", o.TicketSpec, o.RemoteParent)
				}
				// The options build the request the launch gets.
				prev := fetchIssue
				t.Cleanup(func() { fetchIssue = prev })
				fetchIssue = func(string, int) ([]byte, error) { return []byte(`{"title":"T","body":"B","labels":[]}`), nil }
				req, err := issueRequestOptions(*o)
				if err != nil {
					t.Fatal(err)
				}
				if !req.Detached || req.TicketSpec != o.TicketSpec || req.RemoteParent == nil || req.ExtraInstructions != "be brief" || req.Effort != "high" {
					t.Errorf("request = %+v", req)
				}
			},
		},
		{
			name: "adhoc",
			job: remotedispatch.Job{Dir: dir, Repo: "blsmth/agentctl", Mode: remotedispatch.ModeAdhoc, Prompt: "fix it", Agent: "go-engineer",
				NoWorktree: true, Template: "fix", Instructions: "x", Parent: parent},
			check: func(t *testing.T, f *fakeRemoteDispatch) {
				r := f.adhoc
				if r == nil || f.issue != nil {
					t.Fatalf("adhoc %v issue %v", r, f.issue)
				}
				if r.Prompt != "fix it" || r.WorkDir != dir || r.UseWorktree || !r.Detached || r.Template != "fix" ||
					r.ExtraInstructions != "x" || r.RepoSlug != "blsmth/agentctl" || !r.RepoSlugKnown || r.PromptKey != "" {
					t.Errorf("request = %+v", *r)
				}
				if r.RemoteParent == nil || *r.RemoteParent != parent {
					t.Errorf("parent = %+v", r.RemoteParent)
				}
			},
		},
		{
			name:    "unknown agent",
			job:     remotedispatch.Job{Dir: dir, Repo: "o/r", Mode: remotedispatch.ModeAdhoc, Prompt: "p", Agent: "nope"},
			wantErr: `unknown agent "nope"`,
		},
		{
			name:    "adhoc without prompt",
			job:     remotedispatch.Job{Dir: dir, Repo: "o/r", Mode: remotedispatch.ModeAdhoc, Agent: "go-engineer"},
			wantErr: "needs an agent and a prompt",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			serveDir := t.TempDir()
			id, err := remotedispatch.WriteJob(serveDir, tt.job)
			if err != nil {
				t.Fatal(err)
			}
			f := &fakeRemoteDispatch{}
			var out bytes.Buffer
			err = runRemoteDispatch(&out, id, f.deps(serveDir))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				if f.issue != nil || f.adhoc != nil {
					t.Error("launched")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(f.ensured) != 1 || f.ensured[0] != dir {
				t.Errorf("session ensured for %v", f.ensured)
			}
			l, res, err := remotedispatch.ParseOutput(out.String())
			if err != nil {
				t.Fatalf("output %q: %v", out.String(), err)
			}
			if l != (remotedispatch.Launched{HostSession: "agentctl-agentctl", WindowID: "@31", SessionID: "u-31"}) || string(res) != `{"window":"@31"}` {
				t.Errorf("launched %+v result %s", l, res)
			}
			tt.check(t, f)
		})
	}
}

// TestRunRemoteDispatchRefusesForgedJobs: the helper launches only a job
// serve wrote in its own state dir; a made-up ID or a replayed one launches
// nothing.
func TestRunRemoteDispatchRefusesForgedJobs(t *testing.T) {
	serveDir := t.TempDir()
	f := &fakeRemoteDispatch{}
	for _, id := range []string{strings.Repeat("a", 32), "../../tmp/job", ""} {
		if err := runRemoteDispatch(io.Discard, id, f.deps(serveDir)); err == nil {
			t.Errorf("job %q accepted", id)
		}
	}
	id, err := remotedispatch.WriteJob(serveDir, remotedispatch.Job{Dir: "/p", Repo: "o/r", Mode: remotedispatch.ModeAdhoc, Prompt: "p", Agent: "go-engineer"})
	if err != nil {
		t.Fatal(err)
	}
	if err := runRemoteDispatch(io.Discard, id, f.deps(serveDir)); err != nil {
		t.Fatal(err)
	}
	if err := runRemoteDispatch(io.Discard, id, f.deps(serveDir)); err == nil {
		t.Error("a job ran twice")
	}
	if len(f.ensured) != 1 {
		t.Errorf("ensured %d sessions, want 1", len(f.ensured))
	}
}
