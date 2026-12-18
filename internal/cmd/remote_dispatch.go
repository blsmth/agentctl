package cmd

import (
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/blsmth/agentctl/internal/dispatch"
	"github.com/blsmth/agentctl/internal/remotedispatch"
	"github.com/blsmth/agentctl/internal/servectl"
	"github.com/blsmth/agentctl/internal/tmux"
)

// remoteDispatchDeps are the side effects of RunRemoteDispatch, injectable
// so tests never touch the serve dir, tmux or a launch.
type remoteDispatchDeps struct {
	serveDir      func() (string, error)
	now           func() time.Time
	ensureSession func(dir string) error
	sessionName   func() string
	validateAgent func(name, dir string) error
	launchIssue   func(opts DispatchOptions) (dispatch.Result, error)
	launchAdhoc   func(req dispatch.AdhocRequest) (dispatch.Result, error)
	printResult   func(w io.Writer, res dispatch.Result)
}

var remoteDispatchLive = remoteDispatchDeps{
	serveDir:      servectl.Dir,
	now:           time.Now,
	ensureSession: func(dir string) error { return ensureHubSession(dir, hubNewSessionLive) },
	sessionName:   func() string { return tmux.SessionName },
	validateAgent: func(name, dir string) error { return validateAgentName(name, dir) },
	launchIssue:   dispatchIssueOptions,
	launchAdhoc:   func(req dispatch.AdhocRequest) (dispatch.Result, error) { return launchAdhoc(req) },
	printResult:   func(w io.Writer, res dispatch.Result) { printDispatchResult(w, res, false) },
}

// RunRemoteDispatch is the hidden `agentctl remote-dispatch-run <job>`:
// agentctl serve runs it for a paired controller's POST /v1/remote/dispatch,
// with cwd and AGENTCTL_RUNTIME_DIR pinned to the target project (like
// hub-resume). It consumes the job serve wrote under its state dir (see
// internal/remotedispatch; a job it did not write is refused), starts the
// project's tmux session detached when it is not running, and launches the
// dispatch with no parent window on this machine. It prints the
// remote-dispatch line (session, window, Claude session) and the
// dispatch-result line.
func RunRemoteDispatch(out io.Writer, jobID string) error {
	return runRemoteDispatch(out, jobID, remoteDispatchLive)
}

func runRemoteDispatch(out io.Writer, jobID string, d remoteDispatchDeps) error {
	serveDir, err := d.serveDir()
	if err != nil {
		return fmt.Errorf("locating the serve state dir: %w", err)
	}
	job, err := remotedispatch.ConsumeJob(serveDir, jobID, d.now())
	if err != nil {
		return err
	}
	opts, err := remoteDispatchOptions(job)
	if err != nil {
		return err
	}
	if err := d.ensureSession(job.Dir); err != nil {
		return err
	}
	if opts.Agent != "" {
		if err := d.validateAgent(opts.Agent, job.Dir); err != nil {
			return err
		}
	}
	var res dispatch.Result
	switch job.Mode {
	case remotedispatch.ModeIssue:
		res, err = d.launchIssue(opts)
	default:
		req := adhocRequest(opts)
		// The slug is the one serve matched the clone by: no gh lookup.
		req.RepoSlug, req.RepoSlugKnown = job.Repo, true
		res, err = d.launchAdhoc(req)
	}
	if err != nil {
		return err
	}
	if err := remotedispatch.WriteLaunched(out, remotedispatch.Launched{
		HostSession: d.sessionName(), WindowID: res.WindowID, SessionID: res.SessionID,
	}); err != nil {
		return err
	}
	d.printResult(out, res)
	return nil
}

// remoteDispatchOptions maps a job to the dispatch options it launches with:
// detached (no window on this machine dispatched it), in the job's clone,
// with the controller's spec and parent passed through.
func remoteDispatchOptions(job remotedispatch.Job) (DispatchOptions, error) {
	opts := DispatchOptions{
		Agent: job.Agent, Dir: job.Dir, Repo: job.Repo,
		Model: job.Model, Backend: job.Backend, Effort: job.Effort, Account: job.Account, Harness: job.Harness,
		NoWorktree: job.NoWorktree, Template: job.Template, Instructions: job.Instructions,
		Detached: true, TicketSpec: job.Spec,
	}
	parent := job.Parent
	opts.RemoteParent = &parent
	switch job.Mode {
	case remotedispatch.ModeIssue:
		if job.Issue <= 0 {
			return DispatchOptions{}, errors.New("issue dispatch without an issue number")
		}
		opts.Issue = job.Issue
	case remotedispatch.ModeAdhoc:
		if job.Agent == "" || job.Prompt == "" {
			return DispatchOptions{}, errors.New("ad-hoc dispatch needs an agent and a prompt")
		}
		opts.Prompt = job.Prompt
		// The template was applied on the controller: the prompt is its
		// composed text, and Template stays display-only.
	default:
		return DispatchOptions{}, fmt.Errorf("unknown mode %q", job.Mode)
	}
	return opts, nil
}
