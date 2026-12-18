package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/blsmth/agentctl/internal/agent"
	"github.com/blsmth/agentctl/internal/claudehome"
	"github.com/blsmth/agentctl/internal/closedlog"
	"github.com/blsmth/agentctl/internal/config"
	ctxstore "github.com/blsmth/agentctl/internal/context"
	"github.com/blsmth/agentctl/internal/dispatchplan"
	"github.com/blsmth/agentctl/internal/harness"
	"github.com/blsmth/agentctl/internal/hosts"
	"github.com/blsmth/agentctl/internal/launchopts"
	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/prompttemplate"
	"github.com/blsmth/agentctl/internal/remoteapproval"
	"github.com/blsmth/agentctl/internal/remotedispatch"
	"github.com/blsmth/agentctl/internal/selfpath"
	"github.com/blsmth/agentctl/internal/tmux"
	"github.com/blsmth/agentctl/internal/windowstate"
)

// Remote dispatch is the host side of `dispatch --host`: a paired controller
// (the laptop's agentctl) with the dispatch scope sends an issue or ad-hoc
// dispatch, which the laptop's own gate already approved. Both routes are
// rt.Dispatch (dispatch scope and serve.allow_write; a phone never reaches
// them) and audited with the approval reference the controller claims.
//
//   - POST /v1/remote/dispatch/plan resolves what the dispatch would run on
//     this host, for the laptop's approval popup. It changes nothing.
//   - POST /v1/remote/dispatch launches it: the repo is found among this
//     host's clones under serve.dispatch_roots and the launch runs in the
//     `agentctl remote-dispatch-run` helper, bound to that project.
//
// Prompt and ticket spec travel in the request: nothing is read from this
// host's context store by key. --review-pr is not supported.

const (
	codeUnsupportedMode = "unsupported_mode"
	codeRepoNotCloned   = "repo_not_cloned"

	// remoteDispatchTimeout bounds the helper (session start, gh issue
	// fetch, worktree, launch).
	remoteDispatchTimeout = 120 * time.Second
	// remoteDispatchWriteDeadline is how long the dispatch route may take to
	// answer, past the server's 30s WriteTimeout.
	remoteDispatchWriteDeadline = remoteDispatchTimeout + 15*time.Second
	// maxRepoBytes bounds the repo slug.
	maxRepoBytes = 140
	// maxIssueNumber bounds an issue number.
	maxIssueNumber = 1 << 30
)

var (
	// remoteRepoRE is a GitHub owner/name slug.
	remoteRepoRE = regexp.MustCompile(`^[A-Za-z0-9-]+/[A-Za-z0-9._-]+$`)
	// launchNameRE is a backend, account or harness name: these are looked
	// up in this host's config by the launch, which refuses an unknown one.
	launchNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	// remoteSessionIDRE is a Claude session ID.
	remoteSessionIDRE = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
	// approvalIDRE is a laptop approval reference.
	approvalIDRE = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
)

// Approval sources a controller may claim.
const (
	approvalLaptop = "laptop"
	approvalPhone  = "phone"
	approvalShell  = "shell"
)

// remoteDispatchSpawn is the production helper run: the `agentctl
// remote-dispatch-run` subprocess. A var so TestMain can make an unstubbed
// test fail instead of spawning.
var remoteDispatchSpawn = runRemoteDispatchHelper

func spawnRemoteDispatch(ctx context.Context, root, jobID string) (string, error) {
	return remoteDispatchSpawn(ctx, root, jobID)
}

func (s *Server) registerRemoteDispatch(rt *Router) {
	if rt.allowWrite {
		rt.Feature("remote-dispatch")
	}
	rt.Dispatch("POST /v1/remote/dispatch/plan", writeRoute(s, "remote-dispatch-plan", s.handleRemoteDispatchPlan))
	rt.Dispatch("POST /v1/remote/dispatch", withWriteDeadline(remoteDispatchWriteDeadline,
		writeRoute(s, "remote-dispatch", s.handleRemoteDispatch)))
}

// withWriteDeadline extends a route's write deadline to d, so a slow helper
// still delivers its response instead of the client seeing a network error
// after the launch ran.
func withWriteDeadline(d time.Duration, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(d)); err != nil {
			logging.Debug("serve: extending write deadline: %v", err)
		}
		h(w, r)
	}
}

// remoteDispatchIn is the body of both remote dispatch routes. The plan
// route ignores Approval.
type remoteDispatchIn struct {
	Repo string `json:"repo"`
	// Mode is "issue" or "adhoc".
	Mode  string `json:"mode"`
	Issue int    `json:"issue,omitempty"`
	// ReviewPR is accepted only to be refused (unsupported_mode).
	ReviewPR     int           `json:"review_pr,omitempty"`
	Prompt       string        `json:"prompt,omitempty"`
	Spec         *remoteSpecIn `json:"spec,omitempty"`
	Agent        string        `json:"agent,omitempty"`
	Model        string        `json:"model,omitempty"`
	Backend      string        `json:"backend,omitempty"`
	Effort       string        `json:"effort,omitempty"`
	Account      string        `json:"account,omitempty"`
	Harness      string        `json:"harness,omitempty"`
	NoWorktree   bool          `json:"no_worktree,omitempty"`
	Template     string        `json:"template,omitempty"`
	Instructions string        `json:"instructions,omitempty"`
	Parent       remoteParent  `json:"parent"`
	Approval     remoteApprove `json:"approval"`
}

// remoteSpecIn is the ticket spec the controller's approval showed.
type remoteSpecIn struct {
	Key     string `json:"key"`
	Agent   string `json:"agent,omitempty"`
	Content string `json:"content"`
}

// remoteParent is the controller window that asked for the dispatch.
type remoteParent struct {
	ControllerWindow string `json:"controller_window,omitempty"`
	SessionID        string `json:"session_id,omitempty"`
	Agent            string `json:"agent,omitempty"`
}

// remoteApprove is the approval the controller claims: where it was given,
// its reference and the SHA-256 of the payload it showed. It is audited,
// not verified (docs/permissions.md).
type remoteApprove struct {
	Source        string `json:"source"`
	ID            string `json:"id,omitempty"`
	PayloadSHA256 string `json:"payload_sha256,omitempty"`
}

// ref is the audit's approval_ref: "source" or "source:id".
func (a remoteApprove) ref() string {
	if a.ID == "" {
		return a.Source
	}
	return a.Source + ":" + a.ID
}

// RemoteDispatchPlan is the answer of POST /v1/remote/dispatch/plan: what
// the laptop's approval shows, resolved on this host. Without a clone
// (RepoCloned false) only the request's own fields are filled.
type RemoteDispatchPlan struct {
	remoteapproval.Details
	ResolvedDir string `json:"resolved_dir"`
	RepoCloned  bool   `json:"repo_cloned"`
}

// RemoteDispatchResult is the answer of POST /v1/remote/dispatch: the
// helper's dispatch-result JSON, the tmux session it launched in, and the
// window and Claude session.
type RemoteDispatchResult struct {
	Result      json.RawMessage `json:"result"`
	HostSession string          `json:"host_session"`
	WindowID    string          `json:"window_id"`
	SessionID   string          `json:"session_id"`
}

func bad(msg string) (remotedispatch.Job, outcome, bool) {
	return remotedispatch.Job{}, failure(http.StatusBadRequest, codeBadRequest, msg), false
}

// validateRemoteDispatch checks a request and returns the job it launches
// (Dir not yet set). withApproval requires the approval claim (the dispatch
// route; the plan precedes approval).
func validateRemoteDispatch(in remoteDispatchIn, withApproval bool) (remotedispatch.Job, outcome, bool) {
	if in.ReviewPR != 0 || strings.Contains(strings.ToLower(in.Mode), "review") {
		return remotedispatch.Job{}, failure(http.StatusBadRequest, codeUnsupportedMode,
			"--review-pr is not supported on a remote host"), false
	}
	if len(in.Repo) > maxRepoBytes || !remoteRepoRE.MatchString(in.Repo) {
		return bad("repo must be a GitHub owner/name")
	}
	j := remotedispatch.Job{
		Repo: in.Repo, Mode: in.Mode, Agent: in.Agent, Model: in.Model, Backend: in.Backend, Effort: in.Effort,
		Account: in.Account, Harness: in.Harness, NoWorktree: in.NoWorktree, Template: in.Template,
	}
	switch in.Mode {
	case remotedispatch.ModeIssue:
		if in.Issue <= 0 || in.Issue > maxIssueNumber {
			return bad("issue must be a positive issue number")
		}
		if in.Prompt != "" {
			return bad("an issue dispatch takes no prompt")
		}
		j.Issue = in.Issue
		if in.Spec != nil {
			spec, out, ok := validateRemoteSpec(*in.Spec, in.Repo, in.Issue)
			if !ok {
				return remotedispatch.Job{}, out, false
			}
			j.Spec = &spec
		}
	case remotedispatch.ModeAdhoc:
		if in.Issue != 0 || in.Spec != nil {
			return bad("an ad-hoc dispatch takes no issue or spec")
		}
		if utf8.RuneCountInString(in.Prompt) > maxPromptRunes {
			return remotedispatch.Job{}, failure(http.StatusRequestEntityTooLarge, codeTooLarge, fmt.Sprintf("prompt exceeds %d characters", maxPromptRunes)), false
		}
		if out, ok := checkText("prompt", in.Prompt); !ok {
			return remotedispatch.Job{}, out, false
		}
		if in.Agent == "" {
			return remotedispatch.Job{}, failure(http.StatusBadRequest, codeUnknownAgent, "an ad-hoc dispatch needs an agent"), false
		}
		j.Prompt = in.Prompt
	default:
		return bad(`mode must be "issue" or "adhoc"`)
	}
	if in.Agent != "" && !agent.ValidLaunchName(in.Agent) {
		return remotedispatch.Job{}, failure(http.StatusBadRequest, codeUnknownAgent, "invalid agent name"), false
	}
	if in.Model != "" && !launchopts.ValidModel(in.Model) {
		return bad("invalid model")
	}
	if in.Effort != "" {
		if err := launchopts.ValidateEffort(in.Effort); err != nil {
			return bad(err.Error())
		}
	}
	for field, v := range map[string]string{"backend": in.Backend, "account": in.Account, "harness": in.Harness} {
		if v != "" && !launchNameRE.MatchString(v) {
			return bad("invalid " + field)
		}
	}
	if in.Template != "" && !prompttemplate.ValidName(in.Template) {
		return bad("invalid template name")
	}
	instructions := strings.TrimSpace(in.Instructions)
	if utf8.RuneCountInString(instructions) > maxInstructionsRunes {
		return remotedispatch.Job{}, failure(http.StatusRequestEntityTooLarge, codeTooLarge, fmt.Sprintf("instructions exceed %d characters", maxInstructionsRunes)), false
	}
	if instructions != "" {
		if out, ok := checkText("instructions", instructions); !ok {
			return remotedispatch.Job{}, out, false
		}
	}
	j.Instructions = instructions
	p := in.Parent
	switch {
	case p.ControllerWindow != "" && !hosts.ValidWindowID(p.ControllerWindow):
		return bad("parent.controller_window must be a tmux window ID such as @12")
	case p.SessionID != "" && !remoteSessionIDRE.MatchString(p.SessionID):
		return bad("invalid parent.session_id")
	case p.Agent != "" && !agent.ValidLaunchName(p.Agent):
		return bad("invalid parent.agent")
	}
	j.Parent = windowstate.RemoteParent{Window: p.ControllerWindow, SessionID: p.SessionID, Agent: p.Agent}
	if withApproval {
		if out, ok := validateApprovalClaim(in.Approval); !ok {
			return remotedispatch.Job{}, out, false
		}
	}
	return j, outcome{}, true
}

// validateRemoteSpec checks a ticket spec: it must be issue's repo-scoped
// spec key (anything else would not be injected) with plain text content.
func validateRemoteSpec(in remoteSpecIn, repo string, issue int) (ctxstore.Entry, outcome, bool) {
	fail := func(msg string) (ctxstore.Entry, outcome, bool) {
		return ctxstore.Entry{}, failure(http.StatusBadRequest, codeBadRequest, msg), false
	}
	if want := ctxstore.TicketSpecKey(repo, issue); in.Key != want {
		return fail("spec.key must be " + want)
	}
	if len(in.Content) > ctxstore.MaxEntryBytes {
		return ctxstore.Entry{}, failure(http.StatusRequestEntityTooLarge, codeTooLarge, fmt.Sprintf("spec.content exceeds %d bytes", ctxstore.MaxEntryBytes)), false
	}
	if in.Agent != "" && !agent.ValidLaunchName(in.Agent) {
		return fail("invalid spec.agent")
	}
	if out, ok := checkText("spec.content", in.Content); !ok {
		return ctxstore.Entry{}, out, false
	}
	return ctxstore.Entry{Key: in.Key, Agent: in.Agent, Content: in.Content}, outcome{}, true
}

// validateApprovalClaim checks the approval a controller claims. A laptop
// or phone approval names the payload it showed; a plain shell (no popup)
// may not.
func validateApprovalClaim(a remoteApprove) (outcome, bool) {
	fail := func(msg string) (outcome, bool) { return failure(http.StatusBadRequest, codeBadRequest, msg), false }
	switch a.Source {
	case approvalLaptop, approvalPhone:
		if !dialogHashRE.MatchString(a.PayloadSHA256) {
			return fail("approval.payload_sha256 must be the hex SHA-256 of the approved payload")
		}
	case approvalShell:
		if a.PayloadSHA256 != "" && !dialogHashRE.MatchString(a.PayloadSHA256) {
			return fail("invalid approval.payload_sha256")
		}
	default:
		return fail(`approval.source must be "laptop", "phone" or "shell"`)
	}
	if a.ID != "" && !approvalIDRE.MatchString(a.ID) {
		return fail("invalid approval.id")
	}
	return outcome{}, true
}

// auditRemote fills the audit fields of a remote dispatch request.
func auditRemote(a *auditEntry, in remoteDispatchIn, withApproval bool) {
	a.Agent, a.Project = clip(in.Agent), clip(in.Repo)
	a.Backend, a.Model, a.Effort = clip(in.Backend), clip(in.Model), clip(in.Effort)
	if withApproval {
		a.ApprovalRef = clip(in.Approval.ref())
		a.PayloadSHA256 = clip(in.Approval.PayloadSHA256)
	}
}

// notClonedMsg is the repo_not_cloned message.
func (s *Server) notClonedMsg(repo string) string {
	return fmt.Sprintf("%s has no clone of %s under %s; clone it there and retry", hostLabel(), repo, s.repos.rootLabels())
}

// hostLabel is this machine's short host name, for messages.
func hostLabel() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "this host"
	}
	h, _, _ = strings.Cut(h, ".")
	return h
}

func (s *Server) handleRemoteDispatchPlan(_ *http.Request, in remoteDispatchIn, a *auditEntry) outcome {
	auditRemote(a, in, false)
	j, out, ok := validateRemoteDispatch(in, false)
	if !ok {
		return out
	}
	dir, found := s.findRepo(j.Repo)
	if !found {
		return success(RemoteDispatchPlan{Details: remoteapproval.Details{
			Agent: j.Agent, Model: j.Model, Backend: j.Backend, Mode: planMode(j), Template: j.Template,
		}})
	}
	a.Project = clip(dir)
	return success(RemoteDispatchPlan{Details: s.remotePlan(dir, j), ResolvedDir: dir, RepoCloned: true})
}

func (s *Server) handleRemoteDispatch(r *http.Request, in remoteDispatchIn, a *auditEntry) outcome {
	auditRemote(a, in, true)
	j, out, ok := validateRemoteDispatch(in, true)
	if !ok {
		return out
	}
	d, _ := DeviceFrom(r.Context())
	j.Parent.ControllerID, j.Parent.ControllerName = d.ID, d.Name
	dir, found := s.findRepo(j.Repo)
	if !found {
		return failure(http.StatusConflict, codeRepoNotCloned, s.notClonedMsg(j.Repo))
	}
	j.Dir = dir
	a.Project = clip(dir)
	release, ok := s.remoteDispatches.acquire(strings.ToLower(j.Repo))
	if !ok {
		return failure(http.StatusConflict, codeBusy, "a dispatch to this repo is already running; retry when it is done")
	}
	defer release()
	id, err := remotedispatch.WriteJob(s.opts.Dir, j)
	if err != nil {
		logging.Warn("serve: remote dispatch: %v", err)
		return failure(http.StatusInternalServerError, codeInternal, "writing the dispatch job")
	}
	defer func() {
		if err := remotedispatch.RemoveJob(s.opts.Dir, id); err != nil {
			logging.Warn("serve: remote dispatch: removing job %s: %v", id, err)
		}
	}()
	s.auditAttempt(*a)
	// Not the request context: a launch cut short by a dropped connection
	// would leave a half-made worktree. The timeout bounds it.
	ctx, cancel := context.WithTimeout(context.Background(), remoteDispatchTimeout)
	defer cancel()
	stdout, err := s.remoteDispatch(ctx, dir, id)
	if err != nil {
		logging.Warn("serve: remote dispatch of %s in %s: %v", j.Repo, dir, err)
		return failure(http.StatusBadGateway, codeActionFailed, "remote dispatch failed: "+err.Error())
	}
	l, result, err := remotedispatch.ParseOutput(stdout)
	if err != nil {
		logging.Warn("serve: remote dispatch of %s in %s: %v", j.Repo, dir, err)
		return failure(http.StatusBadGateway, codeActionFailed, "remote dispatch failed: "+err.Error())
	}
	a.Session, a.Window = clip(l.HostSession), clip(l.WindowID)
	s.bus.Refresh()
	return success(RemoteDispatchResult{Result: result, HostSession: l.HostSession, WindowID: l.WindowID, SessionID: l.SessionID})
}

// planMode is the Details mode text of a job.
func planMode(j remotedispatch.Job) string {
	if j.Mode == remotedispatch.ModeIssue {
		return fmt.Sprintf("issue #%d", j.Issue)
	}
	return "ad-hoc"
}

// hostCloneSource is the Details DirSource of a remote dispatch.
const hostCloneSource = "host clone"

// livePlanDetails resolves a job's plan in its clone at root under that
// project's config (bound like an action, withSession). It reads config and
// agent definitions and changes nothing.
func livePlanDetails(root string, j remotedispatch.Job) remoteapproval.Details {
	var d remoteapproval.Details
	err := withSession(tmux.SessionNameForProjectRoot(root), filepath.Join(root, ".agentctl"), func() error {
		d = planDetails(config.Load(), root, j)
		return nil
	})
	if err != nil {
		logging.Warn("serve: remote dispatch plan for %s: %v", root, err)
		return remoteapproval.Details{Agent: j.Agent, Mode: planMode(j), Template: j.Template, Project: filepath.Base(root), Dir: dispatchplan.AbbrevHome(root), DirSource: hostCloneSource}
	}
	return d
}

// planDetails is what a job will run in its clone at root under cfg, with
// the rules the launch uses (dispatchplan.Resolve).
func planDetails(cfg *config.Config, root string, j remotedispatch.Job) remoteapproval.Details {
	p := dispatchplan.Resolve(cfg, dispatchplan.Input{
		Agent: j.Agent, Issue: j.Issue, Dir: root, Model: j.Model, Backend: j.Backend, Harness: j.Harness,
		NoWorktree: j.NoWorktree, Cwd: root,
	})
	d := remoteapproval.Details{
		Project: filepath.Base(root), Dir: dispatchplan.AbbrevHome(root), DirSource: hostCloneSource,
		Agent: p.Agent, AgentSource: p.AgentSource, Model: p.Model, ModelSource: p.ModelSource,
		Backend: p.Backend, PermissionMode: p.PermissionMode, Mode: planMode(j), Worktree: "worktree",
		Template: j.Template,
	}
	if !p.Worktree {
		d.Worktree = "no worktree"
	}
	if d.Model == "" {
		d.Model = "default"
	}
	if p.BackendErr != "" {
		d.Backend += " (not configured)"
	}
	switch {
	case p.HarnessErr != "":
		d.Harness = p.Harness + " (unknown)"
	case p.Harness != harness.Claude:
		d.Harness = p.Harness
	}
	if p.Accounts && cfg.HasAccounts() {
		r, err := claudehome.Resolve(cfg, claudehome.Request{Flag: j.Account, Agent: cfg.ForAgent(p.Agent).Account, RepoRoot: root})
		switch {
		case err != nil:
			d.Account = "error: " + err.Error()
		case cfg.Accounts[r.Name].Label != "":
			d.Account = r.Name + " (" + cfg.Accounts[r.Name].Label + ")"
		default:
			d.Account = r.Name
		}
	}
	return d
}

// remoteDispatchCommand is the helper invocation for job jobID in root: cwd
// and runtime dir pinned to the project (closedlog.ResumeEnv), as the hub
// runs hub-resume.
func remoteDispatchCommand(ctx context.Context, exe, root, jobID string, environ []string) *exec.Cmd {
	c := exec.CommandContext(ctx, exe, "remote-dispatch-run", jobID)
	c.Dir = root
	c.Env = closedlog.ResumeEnv(root, environ)
	return c
}

// runRemoteDispatchHelper runs `agentctl remote-dispatch-run` and returns
// its stdout. A failure is the helper's last stderr line.
func runRemoteDispatchHelper(ctx context.Context, root, jobID string) (string, error) {
	exe, err := selfpath.Spawnable()
	if err != nil {
		return "", fmt.Errorf("locating agentctl: %w", err)
	}
	c := remoteDispatchCommand(ctx, exe, root, jobID, os.Environ())
	var stdout, stderr bytes.Buffer
	c.Stdout, c.Stderr = &stdout, &stderr
	if err := c.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("timed out after %s", remoteDispatchTimeout)
		}
		return "", subprocessError(stderr.String(), err)
	}
	return stdout.String(), nil
}
