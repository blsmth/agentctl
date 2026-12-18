package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/blsmth/agentctl/internal/agent"
	"github.com/blsmth/agentctl/internal/config"
	ctxstore "github.com/blsmth/agentctl/internal/context"
	"github.com/blsmth/agentctl/internal/dispatchapproval"
	"github.com/blsmth/agentctl/internal/dispatchplan"
	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/hosts"
	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/textutil"
	"github.com/blsmth/agentctl/internal/windowstate"
)

// `agentctl dispatch --host <name>` sends an issue or ad-hoc dispatch to a
// paired remote host (POST /v1/remote/dispatch), which launches it there.
//
// From an agent session it launches only with the pin the dispatch_approval
// hook recorded when a human approved the popup for these exact words
// (dispatchapproval.ConsumeHostDispatch): the repo, agent and the text the
// popup showed are sent as recorded, and the context store and templates
// are not read again. The hook gates every --host dispatch whatever
// dispatch_approval says; this check is what makes that hold when the hook
// did not see the flag (a brace, glob, xargs or a flag spelled another
// way). A person in a plain shell gets no popup, so the CLI reads the
// prompt key, template and spec itself and the host records the dispatch
// as approved in a shell.

// hostWaitInterval is how often --wait polls the host's window.
const hostWaitInterval = 5 * time.Second

// hostMessaging is the result line's messaging for a remote worker: no
// SendMessage route; agentctl types a notice into the dispatching window.
const hostMessaging = "agentctl-notice"

// hostDispatchClient is the part of hosts.Client a --host dispatch uses.
type hostDispatchClient interface {
	Dispatch(ctx context.Context, req hosts.DispatchRequest) (hosts.DispatchResult, error)
	Window(ctx context.Context, session, windowID string) (fleet.Window, error)
}

// hostDispatchDeps are the side effects of a --host dispatch; tests replace
// them.
type hostDispatchDeps struct {
	callerIsAgent func() bool
	windowID      func() string
	args          func() []string
	consume       func(windowID string, args []string) (dispatchapproval.HostDispatch, error)
	hostNames     func() []string
	client        func(host string) (hostDispatchClient, error)
	// repoOf is the GitHub repo of a checkout dir.
	repoOf        func(dir string) (string, error)
	cwd           func() string
	applyTemplate func(opts DispatchOptions, cwd string) (DispatchOptions, error)
	promptKey     func(key string) (string, error)
	ticketSpec    func(repo string, n int, agent string) *ctxstore.Entry
	parent        func(windowID string) hosts.DispatchParent
	markUsed      func(key string)
	interval      time.Duration
}

var hostDispatchLive = hostDispatchDeps{
	callerIsAgent: func() bool { return callerIsAgentSession() },
	windowID:      func() string { return approvalWindowID() },
	args:          func() []string { return dispatchArgs() },
	consume:       dispatchapproval.ConsumeHostDispatch,
	hostNames:     func() []string { return hostNamesFn() },
	client: func(host string) (hostDispatchClient, error) {
		store, err := hosts.DefaultStore()
		if err != nil {
			return nil, err
		}
		h, err := store.Load(host)
		if err != nil {
			return nil, err
		}
		return hosts.NewClient(h)
	},
	repoOf: func(dir string) (string, error) {
		if slug := dispatchplan.RepoSlugOf(dispatchplan.ProjectRoot(dir)); slug != "" {
			return slug, nil
		}
		return resolveRepoSlug(dir)
	},
	cwd: func() string {
		d, _ := os.Getwd()
		return d
	},
	applyTemplate: func(opts DispatchOptions, cwd string) (DispatchOptions, error) {
		return applyDispatchTemplate(opts, cwd)
	},
	promptKey:  func(key string) (string, error) { return resolvePromptKey(key) },
	ticketSpec: lookupHostTicketSpec,
	parent:     hostDispatchParent,
	markUsed:   func(key string) { markPromptKeyUsed(key) },
	interval:   hostWaitInterval,
}

// RunHostDispatch runs `agentctl dispatch --host`, printing to stdout and
// stderr, and returns the exit code (the --wait codes included).
func RunHostDispatch(stdout, stderr io.Writer, opts DispatchOptions) int {
	return runHostDispatch(context.Background(), stdout, stderr, opts, hostDispatchLive)
}

func runHostDispatch(ctx context.Context, stdout, stderr io.Writer, opts DispatchOptions, d hostDispatchDeps) int {
	fail := func(err error) int {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return 1
	}
	if err := checkHostDispatchOptions(opts, d.hostNames); err != nil {
		return fail(err)
	}
	if err := validateDispatchOptions(opts); err != nil {
		fmt.Fprintln(stderr, "Error: "+err.Error()+"\n"+dispatchUsage)
		return 1
	}
	req, promptKey, err := hostDispatchRequest(stderr, opts, d)
	if err != nil {
		return fail(err)
	}
	c, err := d.client(opts.Host)
	if err != nil {
		return fail(fmt.Errorf("host %s: %w", opts.Host, err))
	}
	res, err := c.Dispatch(ctx, req)
	if err != nil {
		return fail(fmt.Errorf("dispatch on %s: %w", opts.Host, err))
	}
	line := hostResultLine(opts.Host, res)
	window := line.Window
	switch {
	case req.Mode == hosts.DispatchModeIssue:
		fmt.Fprintf(stdout, "Dispatched #%d → %s on %s (window %s)\n", req.Issue, line.Agent, opts.Host, window)
	default:
		fmt.Fprintf(stdout, "Dispatched prompt → %s on %s (window %s)\n", line.Agent, opts.Host, window)
	}
	if b, err := json.Marshal(line); err == nil {
		fmt.Fprintf(stdout, "%s%s\n", dispatchResultPrefix, b)
	}
	if promptKey != "" {
		d.markUsed(promptKey)
	}
	if !opts.Wait {
		return 0
	}
	subject := fmt.Sprintf("#%d", req.Issue)
	if req.Mode != hosts.DispatchModeIssue {
		subject = fmt.Sprintf("%q", textutil.Truncate(req.Prompt, 30, "..."))
	}
	return waitHostWindow(ctx, stdout, stderr, c, hostWait{
		session: res.HostSession, windowID: res.WindowID, label: window,
		subject: subject, agent: line.Agent, timeout: opts.Timeout, interval: d.interval,
	})
}

// checkHostDispatchOptions refuses what a remote host does not run, and a
// host that is not paired.
func checkHostDispatchOptions(opts DispatchOptions, names func() []string) error {
	switch {
	case opts.ReviewPR != 0:
		return errors.New("--review-pr is not supported with --host: review the PR on this machine (drop --host)")
	case opts.Author != "":
		return errors.New("--author applies only to --review-pr, which --host does not support")
	case opts.NewBranch != "":
		return errors.New("--branch is not supported with --host: the host names the branch")
	case opts.PrintPrompt:
		return errors.New("--print-prompt is not supported with --host")
	}
	if err := hosts.ValidateName(opts.Host); err != nil {
		return fmt.Errorf("--host: %w", err)
	}
	if !slices.Contains(names(), opts.Host) {
		return fmt.Errorf("--host %s: no paired host of that name (agentctl host list)", opts.Host)
	}
	return nil
}

// hostDispatchRequest builds what is sent to the host, and the prompt key
// to mark used once it launched. From an agent session everything the
// popup showed comes from the approval pin; from a plain shell it is read
// here.
func hostDispatchRequest(stderr io.Writer, opts DispatchOptions, d hostDispatchDeps) (hosts.DispatchRequest, string, error) {
	req := hosts.DispatchRequest{
		Backend: opts.Backend, Account: opts.Account, Harness: opts.Harness,
		NoWorktree: opts.NoWorktree, Template: opts.Template,
	}
	if opts.Issue > 0 {
		req.Mode, req.Issue = hosts.DispatchModeIssue, opts.Issue
	} else {
		req.Mode = hosts.DispatchModeAdhoc
	}

	var p dispatchapproval.HostDispatch
	if d.callerIsAgent() {
		win, args := d.windowID(), d.args()
		pin, err := d.consume(win, args)
		if err != nil {
			logging.Warn("dispatch: refusing --host %s from an agent session: %v", opts.Host, err)
			return req, "", fmt.Errorf("--host %s: no human approval was recorded for this dispatch (%v): "+
				"rerun this exact command as its own Bash call, starting with agentctl (no xargs, find -exec, env, timeout or other wrapper in front, "+
				"no shell-expanded words), so the approval popup is shown", opts.Host, err)
		}
		logging.Log("host-dispatch-pin: consumed window=%s args=%s", win, dispatchapproval.ShortKey(win, args))
		if err := checkPinnedRepo(opts, pin.Repo, d); err != nil {
			return req, "", err
		}
		if opts.PromptKey != "" {
			if cur, err := d.promptKey(opts.PromptKey); err == nil && cur != pin.Prompt {
				fmt.Fprintf(stderr, "warning: context key %s changed after approval; sending the approved text\n", opts.PromptKey)
			}
		}
		p = pin
		req.Parent = d.parent(win)
		req.Approval = hosts.DispatchApproval{Source: pin.Source, ID: dispatchapproval.ShortKey(win, args), PayloadSHA256: pin.Hash()}
		if req.Approval.Source != hosts.ApprovalPhone {
			req.Approval.Source = hosts.ApprovalLaptop
		}
	} else {
		var err error
		if p, err = freshHostPayload(opts, d); err != nil {
			return req, "", err
		}
		req.Approval = hosts.DispatchApproval{Source: hosts.ApprovalShell, PayloadSHA256: p.Hash()}
	}

	req.Repo, req.Agent, req.Model, req.Effort = p.Repo, p.Agent, p.Model, p.Effort
	if req.Mode == hosts.DispatchModeIssue {
		if p.Spec != nil {
			req.Spec = &hosts.DispatchSpec{Key: p.Spec.Key, Agent: p.Spec.Agent, Content: p.Spec.Content}
		}
	} else {
		req.Prompt = p.Prompt
		switch {
		case strings.TrimSpace(req.Prompt) == "":
			return req, "", errors.New("--host: the prompt is empty")
		case req.Agent == "":
			return req, "", errors.New("--host: an ad-hoc dispatch needs --agent (or a template that names one)")
		}
	}
	return req, opts.PromptKey, nil
}

// checkPinnedRepo refuses a launch whose repo, resolved here, is not the
// one the approval showed. With a template and no --repo/--dir the
// template's dir decides, which the pin already reflects.
func checkPinnedRepo(opts DispatchOptions, pinned string, d hostDispatchDeps) error {
	if opts.Repo != "" {
		if !strings.EqualFold(opts.Repo, pinned) {
			return fmt.Errorf("--host: the approval was for repo %s, not %s", pinned, opts.Repo)
		}
		return nil
	}
	if opts.Template != "" && opts.Dir == "" {
		return nil
	}
	dir := opts.Dir
	if dir == "" {
		dir = d.cwd()
	}
	if repo := dispatchplan.RepoSlugOf(dispatchplan.ProjectRoot(dir)); repo != "" && !strings.EqualFold(repo, pinned) {
		return fmt.Errorf("--host: the approval was for repo %s, but %s is %s; run the dispatch again from there", pinned, dispatchplan.AbbrevHome(dir), repo)
	}
	return nil
}

// freshHostPayload reads what a plain-shell --host dispatch sends: the
// template applied, the prompt key resolved, the issue's ticket spec.
func freshHostPayload(opts DispatchOptions, d hostDispatchDeps) (dispatchapproval.HostDispatch, error) {
	cwd := d.cwd()
	if opts.Template != "" {
		var err error
		if opts, err = d.applyTemplate(opts, cwd); err != nil {
			return dispatchapproval.HostDispatch{}, err
		}
	}
	repo, err := hostDispatchRepo(opts, cwd, d)
	if err != nil {
		return dispatchapproval.HostDispatch{}, err
	}
	p := dispatchapproval.HostDispatch{Repo: repo, Agent: opts.Agent, Model: opts.Model, Effort: opts.Effort, Source: hosts.ApprovalShell}
	switch {
	case opts.Issue > 0:
		p.Spec = d.ticketSpec(repo, opts.Issue, opts.Agent)
	case opts.PromptKey != "":
		if p.Prompt, err = d.promptKey(opts.PromptKey); err != nil {
			return dispatchapproval.HostDispatch{}, err
		}
	default:
		p.Prompt = opts.Prompt
	}
	return p, nil
}

// hostDispatchRepo is the repo a --host dispatch targets: --repo, else the
// GitHub repo of --dir (or cwd).
func hostDispatchRepo(opts DispatchOptions, cwd string, d hostDispatchDeps) (string, error) {
	if opts.Repo != "" {
		if !repoFlagRE.MatchString(opts.Repo) {
			return "", fmt.Errorf("invalid --repo %q: want owner/name", opts.Repo)
		}
		return opts.Repo, nil
	}
	dir := opts.Dir
	if dir == "" {
		dir = cwd
	}
	repo, err := d.repoOf(dir)
	if err != nil || !repoFlagRE.MatchString(repo) {
		if err != nil {
			logging.Log("dispatch: --host repo of %s: %v", dir, err)
		}
		return "", errors.New("--host needs a GitHub repo (or --repo owner/name)")
	}
	return repo, nil
}

// lookupHostTicketSpec is issue n's ticket spec in repo when a launch of
// agent injects one (its cross_context setting), else nil.
func lookupHostTicketSpec(repo string, n int, agentName string) *ctxstore.Entry {
	if !config.Load().ForAgent(agentName).CrossContext {
		return nil
	}
	l, err := ctxstore.LookupTicketSpec(repo, n)
	if err != nil {
		logging.Warn("dispatch: reading ticket spec for %s#%d: %v", repo, n, err)
		return nil
	}
	if !l.Found {
		return nil
	}
	return &l.Entry
}

// hostDispatchParent is the dispatching window as the host records it: the
// window, its Claude session and its agent.
func hostDispatchParent(windowID string) hosts.DispatchParent {
	p := hosts.DispatchParent{ControllerWindow: windowID}
	if !hosts.ValidWindowID(windowID) {
		return hosts.DispatchParent{}
	}
	if ws, err := windowstate.Read(windowID); err == nil {
		p.SessionID = ws.SessionID
		if agent.ValidLaunchName(ws.AgentName) {
			p.Agent = ws.AgentName
		}
	}
	return p
}

// hostResultLine is the dispatch-result line of a --host launch: the host's
// own line, its window and handle host-qualified, and no session name or
// pane, since neither SendMessage nor tmux on this machine reaches them.
func hostResultLine(host string, res hosts.DispatchResult) dispatchResultLine {
	var l dispatchResultLine
	if err := json.Unmarshal(res.Result, &l); err != nil {
		logging.Warn("dispatch: --host %s: decoding the host's result line: %v", host, err)
	}
	hosts.CleanStrings(&l)
	l.Window = host + ":" + res.WindowID
	if l.Handle != "" {
		l.Handle = host + ":" + l.Handle
	}
	l.Pane, l.SessionName = "", ""
	l.ReviewPR, l.AuthorWindow, l.AuthorFound = nil, nil, nil
	l.Host, l.Messaging = host, hostMessaging
	return l
}

// hostWait is what waitHostWindow polls.
type hostWait struct {
	session, windowID, label string
	subject, agent           string
	timeout, interval        time.Duration
}

// waitHostWindow polls the host's window until it is done (0), gone (1),
// the timeout elapses (2) or its launch failed (3), like a local --wait. A
// failed poll (the host unreachable for a moment) is retried.
func waitHostWindow(ctx context.Context, stdout, stderr io.Writer, c hostDispatchClient, w hostWait) int {
	var deadline <-chan time.Time
	if w.timeout > 0 {
		t := time.NewTimer(w.timeout)
		defer t.Stop()
		deadline = t.C
	}
	interval := w.interval
	if interval <= 0 {
		interval = hostWaitInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	start := time.Now()
	status := func(suffix string) {
		fmt.Fprintf(stdout, "\rWaiting for %s (%s, window %s)… %s%s", w.subject, w.agent, w.label, formatElapsed(time.Since(start)), suffix)
	}
	status("")
	for {
		select {
		case <-ctx.Done():
			status(" — cancelled\n")
			return 1
		case <-deadline:
			status(" — timeout\n")
			return 2
		case <-ticker.C:
			pctx, cancel := context.WithTimeout(ctx, hostActionTimeout)
			win, err := c.Window(pctx, w.session, w.windowID)
			cancel()
			switch {
			case hosts.IsNotFound(err):
				status(" — window gone\n")
				return 1
			case err != nil:
				logging.Log("dispatch: --wait on %s: %v", w.label, err)
				status(" (host not answering)")
				continue
			case win.Done:
				status(" — done\n")
				return 0
			case win.Launch == windowstate.LaunchFailed && win.SessionID == "":
				status(" — launch failed\n")
				fmt.Fprintf(stderr, "Error: launch failed: %s\n", win.LaunchError)
				return 3
			}
			status("")
		}
	}
}
