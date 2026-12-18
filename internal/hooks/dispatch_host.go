package hooks

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/dispatchapproval"
	"github.com/blsmth/agentctl/internal/dispatchplan"
	"github.com/blsmth/agentctl/internal/hosts"
	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/paths"
	"github.com/blsmth/agentctl/internal/prompttemplate"
	"github.com/blsmth/agentctl/internal/remoteapproval"
	"github.com/blsmth/agentctl/internal/textutil"
)

// `agentctl dispatch --host <name>` sends the dispatch to a paired remote
// host. It is gated whatever dispatch_approval says (dispatchNeedsApproval):
// the popup names the host and shows the plan the host resolved (POST
// /v1/remote/dispatch/plan), and on approval the hook records what it
// showed (dispatchapproval.RecordHostDispatch). The CLI sends exactly that
// from an agent session and refuses to launch without it
// (internal/cmd/dispatch_host.go), so the CLI is the enforcement and these
// checks only make the popup show, or say early why it cannot.

// hostPlanTimeout bounds the plan request the popup waits for.
var hostPlanTimeout = 3 * time.Second

// Seams for tests: the paired host records and the plan request. TestMain
// keeps them off the network.
var (
	hostRecord = func(name string) (hosts.Host, error) {
		store, err := hosts.DefaultStore()
		if err != nil {
			return hosts.Host{}, err
		}
		return store.Load(name)
	}
	hostPlan = func(ctx context.Context, h hosts.Host, req hosts.DispatchRequest) (hosts.DispatchPlan, error) {
		c, err := hosts.NewClient(h)
		if err != nil {
			return hosts.DispatchPlan{}, err
		}
		return c.DispatchPlan(ctx, req)
	}
	// hostRepoOf is the GitHub repo of a checkout dir, read from its git
	// config (no network), as the CLI resolves it first.
	hostRepoOf = func(dir string) string { return dispatchplan.RepoSlugOf(dispatchplan.ProjectRoot(dir)) }
	// hostIssueFetch fetches issue n of repo for the popup.
	hostIssueFetch = func(repo string, n int) (ghIssueJSON, error) { return fetchIssueJSON(repo, "", n) }
)

// hostDispatchGate is the seam ValidateBash shows a --host dispatch through.
var hostDispatchGate = hostDispatchPreviewGate

// hostPin is what an approved --host popup showed, recorded for the CLI.
type hostPin struct {
	// args are the dispatch's words after "dispatch", the marker key.
	args    []string
	payload dispatchapproval.HostDispatch
}

// recordHostPinFn is the seam recordHostPin records through.
var recordHostPinFn = dispatchapproval.RecordHostDispatch

// recordHostPin records an approved --host dispatch's payload with where
// it was approved (source: "laptop" or "phone").
func recordHostPin(windowID string, pin *hostPin, source string) {
	if pin == nil {
		return
	}
	if windowID == "" {
		logging.Log("hook-validate-bash: approved dispatch --host has no window; no pin recorded")
		return
	}
	p := pin.payload
	p.Source = source
	if p.Source == "" {
		p.Source = hosts.ApprovalLaptop
	}
	if err := recordHostPinFn(windowID, pin.args, p); err != nil {
		logging.Warn("hook-validate-bash: recording dispatch --host pin: %v", err)
		return
	}
	logging.Log("host-dispatch-pin: recorded window=%s args=%s", windowID, dispatchapproval.ShortKey(windowID, pin.args))
}

// dispatchTargetsHost reports whether any dispatch in command that launches
// something carries --host (in flag position: a prompt that mentions it is
// not the flag).
func dispatchTargetsHost(command string) bool {
	for _, inv := range dispatchInvocations(command) {
		if !inv.readOnly() && segmentHasHost(inv.seg) {
			return true
		}
	}
	return false
}

// segmentHasHost reports whether a dispatch segment has a --host flag.
func segmentHasHost(seg []cmdToken) bool {
	for i := 0; i < len(seg); i++ {
		t := seg[i].text
		switch {
		case t == "--host" || strings.HasPrefix(t, "--host="):
			return true
		case isDispatchValueFlag(t):
			i++
		}
	}
	return false
}

// hostFlags are the words of a --host dispatch, last value winning as in
// the CLI.
type hostFlags struct {
	host, repo, dir, prompt, promptKey, template, agent, model, backend, account, harness string
	issue, reviewPR                                                                       int
	noWorktree, author, branch, printPrompt                                               bool
}

// parseHostFlags reads a --host dispatch segment.
func parseHostFlags(seg []cmdToken) hostFlags {
	var f hostFlags
	str := map[string]*string{
		"--host": &f.host, "--repo": &f.repo, "--dir": &f.dir, "--prompt": &f.prompt, "-p": &f.prompt,
		"--prompt-key": &f.promptKey, "-k": &f.promptKey, "--template": &f.template,
		"--agent": &f.agent, "-a": &f.agent, "--model": &f.model, "-m": &f.model,
		"--backend": &f.backend, "--account": &f.account, "--harness": &f.harness,
	}
	set := func(name, value string) {
		switch name {
		case "--issue", "-i":
			f.issue, _ = strconv.Atoi(value)
		case "--review-pr":
			f.reviewPR, _ = strconv.Atoi(value)
		case "--author":
			f.author = true
		case "--branch":
			f.branch = true
		default:
			if p, ok := str[name]; ok {
				*p = value
			}
		}
	}
	for i := 0; i < len(seg); i++ {
		tok := seg[i].text
		switch {
		case tok == "--no-worktree":
			f.noWorktree = true
		case strings.HasPrefix(tok, "--no-worktree="):
			// Kong parses the value; the last one wins, and a value it
			// rejects fails the CLI, so it changes nothing here.
			if b, err := strconv.ParseBool(strings.TrimPrefix(tok, "--no-worktree=")); err == nil {
				f.noWorktree = b
			}
		case tok == printPromptFlag || strings.HasPrefix(tok, printPromptFlag+"="):
			f.printPrompt = true
		case strings.HasPrefix(tok, "--") && strings.Contains(tok, "="):
			name, value, _ := strings.Cut(tok, "=")
			set(name, value)
		case isDispatchValueFlag(tok) && i+1 < len(seg):
			set(tok, seg[i+1].text)
			i++
		}
	}
	return f
}

// hostDispatchDeny checks a --host dispatch line for what the popup cannot
// show faithfully, or the CLI would refuse anyway. It returns the deny
// reason ("" = show the popup), and the gated invocation.
func hostDispatchDeny(command string) (string, dispatchInvocation) {
	var gated []dispatchInvocation
	for _, inv := range dispatchInvocations(command) {
		if !inv.readOnly() {
			gated = append(gated, inv)
		}
	}
	if len(gated) != 1 {
		return "dispatch --host: run it as the only agentctl dispatch in its Bash call, so the approval popup shows exactly what is sent to the host.", dispatchInvocation{}
	}
	inv := gated[0]
	if !inv.leads {
		return "dispatch --host: start the command with agentctl (no xargs, find -exec, env, timeout or other wrapper in front), " +
			"so the approval popup sees every word sent to the host.", inv
	}
	if !dispatchParsed(command) {
		return "dispatch --host: run it as a plain command, not inside a script, heredoc or -c string, " +
			"so the approval popup can show what is sent to the host.", inv
	}
	for _, t := range inv.seg {
		if t.expands || t.pattern {
			return fmt.Sprintf("dispatch --host: %q is expanded by the shell, so the approval popup cannot show it. "+
				"Write every word out (use --prompt-key for a long prompt).", t.text), inv
		}
	}
	f := parseHostFlags(inv.seg)
	switch {
	case f.reviewPR != 0:
		return "dispatch --host: --review-pr is not supported on a remote host; review the PR on this machine (drop --host).", inv
	case f.author:
		return "dispatch --host: --author applies only to --review-pr, which a remote host does not run.", inv
	case f.branch:
		return "dispatch --host: --branch is not supported on a remote host; the host names the branch.", inv
	case f.printPrompt:
		return "dispatch --host: --print-prompt is not supported on a remote host.", inv
	}
	if err := hosts.ValidateName(f.host); err != nil {
		return "dispatch --host: " + err.Error(), inv
	}
	if _, err := hostRecord(f.host); err != nil {
		logging.Log("hook-validate-bash: dispatch --host %s: %v", f.host, err)
		return fmt.Sprintf("dispatch --host: %s is not a paired host (agentctl host list).", f.host), inv
	}
	return "", inv
}

// hostDispatchRepo is the repo a --host dispatch targets, resolved like the
// CLI: --repo, else the GitHub repo of --dir (or the template's dir), else
// of cwd. "" with a deny reason when it cannot be known here.
func hostDispatchRepo(command, cwd string, f hostFlags, tmpl *prompttemplate.Template) (string, string) {
	const pass = " Pass --repo owner/name."
	if f.repo != "" {
		if !repoSlugRE.MatchString(f.repo) {
			return "", fmt.Sprintf("dispatch --host: invalid --repo %q: want owner/name.", f.repo)
		}
		return f.repo, ""
	}
	dir := f.dir
	if dir == "" && tmpl != nil {
		dir = tmpl.ExpandedDir()
	}
	dir = paths.ExpandHome(dir)
	if dir == "" || !filepath.IsAbs(dir) {
		if lineChangesContext(command) {
			return "", "dispatch --host: the command changes directory before dispatching, so the approval popup cannot tell which repo is sent to the host." + pass
		}
		dir = filepath.Join(cwd, dir)
	}
	if repo := hostRepoOf(dir); repo != "" {
		return repo, ""
	}
	return "", fmt.Sprintf("dispatch --host needs a GitHub repo, and %s is not a GitHub checkout.%s", dispatchplan.AbbrevHome(dir), pass)
}

// hostDispatchPreviewGate is dispatchPreviewGate for a --host dispatch: the
// popup names the host and shows the plan the host resolved; pin is what it
// showed, for recordHostPin on approval (nil when nothing can be recorded).
func hostDispatchPreviewGate(agentName, command, cwd string) (approved, decided bool, denyReason string, pin *hostPin) {
	deny, inv := hostDispatchDeny(command)
	if deny != "" {
		return false, false, deny, nil
	}
	f := parseHostFlags(inv.seg)
	bashCwd := askingCwd(cwd)

	tmpl, deny := resolveDispatchTemplate(command, bashCwd)
	if deny != "" {
		return false, false, deny, nil
	}
	agent, model, effort, prompt := f.agent, f.model, "", f.prompt
	if tmpl != nil {
		prompt = prompttemplate.Compose(tmpl.Prompt, prompt)
		if agent == "" {
			agent = tmpl.Agent
		}
		if model == "" {
			model = tmpl.Model
		}
		effort = tmpl.Effort
	}
	if f.promptKey != "" {
		content, ok := resolvePromptKey(f.promptKey, command)
		if !ok {
			return false, false, promptKeyDenyReason(f.promptKey), nil
		}
		prompt = content
	}
	repo, deny := hostDispatchRepo(command, bashCwd, f, tmpl)
	if deny != "" {
		return false, false, deny, nil
	}

	if os.Getenv("TMUX") == "" {
		logging.Log("hook-validate-bash: not in tmux session, passing through dispatch --host")
		return false, false, "", nil
	}
	release, ok := acquireGateLock(command)
	if !ok {
		logging.Log("hook-validate-bash: dispatch gate already owned by another invocation, staying silent")
		return false, false, "", nil
	}
	defer release()

	contentWidth, vpHeight := dispatchPreviewFit()
	target := resolvePopupTarget()
	cfg := config.Load()

	// The issue the host will fetch itself, read here for the popup, and
	// the ticket spec sent with it.
	var ip issuePreview
	if f.issue > 0 {
		ip = hostIssuePreview(cfg, repo, f.issue, agent)
		if agent == "" {
			// No --agent: the labels pick it here, and that agent is what
			// the host is asked to launch, so the plan matches the popup.
			agent = ip.Agent
		}
		prompt = ip.Prompt
	}

	req := hosts.DispatchRequest{
		Repo: repo, Mode: hosts.DispatchModeAdhoc, Agent: agent, Model: model, Effort: effort,
		Backend: f.backend, Account: f.account, Harness: f.harness, NoWorktree: f.noWorktree, Template: templateName(tmpl),
	}
	if f.issue > 0 {
		req.Mode, req.Issue = hosts.DispatchModeIssue, f.issue
	} else {
		req.Prompt = prompt
	}
	details := hostPlanDetails(f.host, req)
	if f.issue > 0 {
		details.Issue = &ip.Info
	}

	targetAgent := details.Agent
	if targetAgent == "" {
		targetAgent = agent
	}
	args := DispatchPreviewArgs{
		AgentName:    target.label(agentName),
		TargetAgent:  targetAgent,
		Issue:        f.issue,
		Prompt:       prompt,
		PromptKey:    f.promptKey,
		Template:     templateName(tmpl),
		Command:      command,
		Kind:         PreviewKindDispatch,
		ContentWidth: contentWidth,
		VPHeight:     dispatchPreviewVPHeight(vpHeight, details),
		Account:      details.Account,
		Project:      details.Project,
		Details:      details,
	}

	words, ok := segmentArgs(inv.seg)
	if ok {
		payload := dispatchapproval.HostDispatch{Repo: repo, Agent: agent, Model: model, Effort: effort}
		if f.issue > 0 {
			payload.Spec = ip.Spec
		} else {
			payload.Prompt = prompt
		}
		pin = &hostPin{args: words, payload: payload}
	}

	notice := dispatchPopupNotice(agentName, targetAgent, f.issue, prompt)
	notice.Action += " on " + f.host
	if details.Issue != nil && details.Issue.Title != "" {
		notice.Detail += ": " + textutil.Truncate(details.Issue.Title, 80, "...")
	}
	notice.Detail += " (on " + f.host + ")"
	approved, decided, denyReason = showDispatchPopup(target, agentName, args, notice)
	return approved, decided, denyReason, pin
}

// hostIssuePreview is the issue preview of a --host dispatch: issue n of
// repo fetched here (bounded like a local dispatch's), with repo's ticket
// spec. It never panics.
func hostIssuePreview(cfg *config.Config, repo string, n int, agent string) (p issuePreview) {
	defer func() {
		if r := recover(); r != nil {
			logging.Log("hook-validate-bash: host issue preview panicked: %v", r)
			p = issuePreview{Info: remoteapproval.IssueInfo{Unavailable: "internal error"}}
		}
	}()
	issue, err := hostIssueFetch(repo, n)
	return buildIssuePreview(cfg, issue, repo, false, err, n, agent)
}

// hostPlanDetails asks host what req would run there, within
// hostPlanTimeout. It fails soft: the details then carry the request's own
// fields and why the plan is missing (Unavailable), and the popup still
// asks.
func hostPlanDetails(host string, req hosts.DispatchRequest) (d remoteapproval.Details) {
	defer func() {
		if r := recover(); r != nil {
			logging.Log("hook-validate-bash: host plan panicked: %v", r)
			d = remoteapproval.Details{Host: host, Agent: req.Agent, Unavailable: "internal error"}
		}
	}()
	fallback := remoteapproval.Details{
		Agent: req.Agent, Model: req.Model, Backend: req.Backend, Harness: req.Harness,
		Mode: hostPlanMode(req), Template: req.Template,
	}
	if req.NoWorktree {
		fallback.Worktree = "no worktree"
	}
	h, err := hostRecord(host)
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), hostPlanTimeout)
		defer cancel()
		var plan hosts.DispatchPlan
		plan, err = hostPlan(ctx, h, req)
		if err == nil {
			d = plan.Details
			if !plan.RepoCloned {
				merged := fallback
				merged.Unavailable = fmt.Sprintf("%s has no clone of %s", host, req.Repo)
				d = merged
			}
		}
	}
	if err != nil {
		logging.Log("hook-validate-bash: dispatch --host %s plan: %v", host, err)
		d = fallback
		d.Unavailable = hostPlanReason(host, err)
	}
	// The host resolves on its own machine: these never apply.
	d.Host, d.AskingProject, d.OtherProject, d.Unparsed, d.Issue = host, "", false, false, nil
	if d.Mode == "" {
		d.Mode = fallback.Mode
	}
	if d.Template == "" {
		d.Template = req.Template
	}
	return d
}

// hostPlanMode is the Mode row of a request.
func hostPlanMode(req hosts.DispatchRequest) string {
	if req.Mode == hosts.DispatchModeIssue {
		return fmt.Sprintf("issue #%d", req.Issue)
	}
	return "ad-hoc"
}

// hostPlanReason is the short reason a host's plan is missing.
func hostPlanReason(host string, err error) string {
	if errors.Is(err, hosts.ErrNoDispatchScope) {
		return "this machine lacks the dispatch scope on " + host
	}
	if e, ok := errors.AsType[*hosts.APIError](err); ok {
		return textutil.Truncate(host+": "+e.Error(), 80, "…")
	}
	return host + " unreachable"
}
