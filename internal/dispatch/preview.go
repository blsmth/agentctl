package dispatch

import (
	"github.com/blsmth/agentctl/internal/agent"
	"github.com/blsmth/agentctl/internal/tmux"
	"github.com/blsmth/agentctl/internal/worktree"
)

// Preview is what a launch would hand its agent, from PreviewLaunch: the
// system prompt file and the first user message, plus the resolved facts a
// reader needs to check them.
type Preview struct {
	AgentName string
	// AgentFile is the agent's definition file, "" when discovery has none
	// (a Claude Code built-in or plugin agent).
	AgentFile string
	// Base is the agent the definition extends, as discovery resolved and
	// trusted it; "" when standalone, unresolved or refused.
	Base    string
	Mode    Mode
	Role    Role
	Model   string // "" means the harness's own default
	Harness string
	Account string // "" without configured accounts
	Backend string // "" means the harness's own provider
	// WorkDir is where the agent would run: for a worktree launch the path
	// the worktree would be created at (Worktree set, on Branch).
	WorkDir  string
	Branch   string
	Worktree bool
	// System is the system prompt file's content; Message the first user
	// message ("" starts the agent interactively).
	System  string
	Message string
	// TaskInSystem is set when the task block was too large for the first
	// message and was appended to System.
	TaskInSystem bool
	// SpecNote says why an issue launch injects no ticket spec when one may
	// be expected (ctxstore.TicketSpecLookup.Note), e.g. only a legacy
	// ticket-<N>-spec exists. "" otherwise.
	SpecNote string
}

// plannedWorktreeFn is where a worktree launch would run. A var for tests.
var plannedWorktreeFn = worktree.PlannedPathAt

// PreviewLaunch resolves req exactly as Launch does (agent role, config,
// harness, model, account, backend, agent definition, shared includes,
// preamble, ticket spec, finishing steps) and returns the prompt it would
// send. It creates no worktree, writes no settings or prompt file, opens no
// tmux window and records nothing; req.VerifyAgent is not called. A
// worktree launch is previewed at the path worktree.Create would use (or
// in the shared checkout, where Create would fail for want of a repo).
func PreviewLaunch(req Request) (Preview, error) {
	p, err := planLaunch(req)
	if err != nil {
		return Preview{}, err
	}
	workDir, repoDir := p.req.WorkDir, p.req.WorkDir
	if p.useWorktree {
		if path, ok := plannedWorktreeFn(repoDir, p.branch.dirKey); ok {
			workDir = path
		}
	}
	site := newLaunchSite(workDir, repoDir, p.branch.name, p.useWorktree)
	lp, _ := p.composeLaunch(site, tmux.NextInstanceName(p.req.AgentName), previewNick)
	return Preview{
		AgentName:    p.req.AgentName,
		AgentFile:    agentFileFor(p, site),
		Base:         p.req.resolvedBase,
		Mode:         p.req.Mode,
		Role:         p.spec.Role,
		Model:        p.ac.Model,
		Harness:      p.h.Name(),
		Account:      p.acct.Name,
		Backend:      p.ac.Backend,
		WorkDir:      site.workDir,
		Branch:       site.ownBranch,
		Worktree:     site.inWorktree,
		System:       lp.System,
		Message:      lp.Message,
		TaskInSystem: lp.TaskInSystem,
		SpecNote:     lp.SpecNote,
	}, nil
}

// agentFileFor is the definition file discovery resolves p's agent to from
// site, as composeLaunch's body resolution sees it; "" when none.
func agentFileFor(p launchPlan, site launchSite) string {
	agents, err := agent.DiscoverAll(p.cfg, projectDirsForBodyResolve(p.cfg, site.workDir, site.repoDir))
	if err != nil {
		return ""
	}
	for _, a := range agents {
		if a.Name == p.req.AgentName {
			return a.FilePath
		}
	}
	return ""
}

// PreviewAdhoc is PreviewLaunch for an ad-hoc request, built the way
// LaunchAdhoc builds it.
func PreviewAdhoc(req AdhocRequest) (Preview, error) {
	r, err := req.launchRequest()
	if err != nil {
		return Preview{}, err
	}
	return PreviewLaunch(r)
}
