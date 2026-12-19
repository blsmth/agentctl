package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/blsmth/agentctl/internal/agent"
	"github.com/blsmth/agentctl/internal/cliout"
	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/dispatch"
	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/paths"
	"github.com/blsmth/agentctl/internal/sessionname"
	"github.com/blsmth/agentctl/internal/sessions"
	"github.com/blsmth/agentctl/internal/tmux"
	"github.com/blsmth/agentctl/internal/tui"
	"github.com/blsmth/agentctl/internal/windowstate"
)

// RunMenu shows the filter-first launch menu: agent list with a detail strip,
// an options sheet and recent sessions for the highlighted agent.
// writeSettings is injected from internal/cli to avoid a circular import.
// createMenu is called when the user selects "create"; it receives the agent
// name to pre-fill (typically "").
func RunMenu(writeSettings WriteAgentSettingsFn, createMenu func(name string)) {
	done := logging.Timing("RunMenu: agent.DiscoverAll")
	cfg := config.Load()
	agents, err := agent.DiscoverFromCwd(cfg)
	done()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		cliout.Exit(1)
	}

	done = logging.Timing("RunMenu: running agents")
	// runningByID maps windowID → instance name, built from tmux's window
	// list joined with windowstate; falls back to a plain tmux query.
	runningByID := make(map[string]string)
	liveSessions := make(map[string]bool)
	if built, err := fleet.LocalAgents(); err == nil {
		for _, as := range built {
			if as.WindowID != "" {
				runningByID[as.WindowID] = as.Name
			}
			if as.SessionID != "" {
				liveSessions[as.SessionID] = true
			}
		}
	}
	if len(runningByID) == 0 {
		runningByID = tmux.RunningAgents()
	}
	done()

	menuAgents := buildMenuAgents(cfg, agents, runningByID, windowActivity(paths.RuntimeDir()))
	mcfg := tui.MenuConfig{
		Agents:      menuAgents,
		ProjectName: menuProjectName(menuAgents),
		Backends:    cfg.Backends,
		FetchOllama: func(ctx context.Context, name string) ([]string, error) {
			return dispatch.ListOllamaModels(ctx, cfg.Backends[name])
		},
		LoadSessions: newSessionLoader(liveSessions),
	}
	p := tea.NewProgram(tui.NewMenuModel(mcfg))
	finalModel, err := p.Run()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		cliout.Exit(1)
	}

	result := finalModel.(tui.MenuModel).Result()
	if result.Cancelled {
		return
	}

	switch result.Action {
	case "switch":
		// Switch to running agent window by ID when available, fall back to name.
		switchID := ""
		for id, name := range runningByID {
			if name == result.Instance {
				switchID = id
				break
			}
		}
		if switchID != "" {
			if err := tmux.SwitchToWindow(switchID); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				cliout.Exit(1)
			}
		} else {
			if err := tmux.SwitchToAgent(result.Instance); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				cliout.Exit(1)
			}
		}
	case "launch":
		// Clear the terminal so the launch output replaces this TUI instead
		// of rendering below it (we're inside the same display-popup).
		fmt.Print("\033[H\033[2J")
		RunLaunchAgentOpts(result.Agent, result.Dir, menuLaunchOptions(result))
	case "resume":
		fmt.Print("\033[H\033[2J")
		LaunchWithResume(result.Agent, result.SessionID, result.Dir, writeSettings)
	case "create":
		fmt.Print("\033[H\033[2J")
		createMenu(result.Name)
	}
}

// menuLaunchOptions turns a "launch" result of the menu popup into the
// launch overrides; empty fields keep deferring to the agent config.
func menuLaunchOptions(r tui.MenuResult) LaunchOptions {
	return LaunchOptions{
		Harness:    r.Harness,
		Backend:    r.Backend,
		Model:      r.Model,
		Effort:     r.Effort,
		NoWorktree: r.NoWorktree,
	}
}

// menuProjectName is the current project's name when the menu lists any
// agents of its own (so the heading is never empty), else "".
func menuProjectName(agents []tui.MenuAgent) string {
	for _, a := range agents {
		if a.Section == tui.SectionProject {
			cwd, _ := os.Getwd()
			return agent.ProjectLabel(cwd)
		}
	}
	return ""
}

// windowActivity maps window ID to the unix time of its latest recorded
// activity (last tool call or state write), from windowstate.
func windowActivity(runtimeDir string) map[string]int64 {
	out := map[string]int64{}
	for id, ws := range windowstate.AllFrom(windowstate.WindowsDirFor(runtimeDir)) {
		t := ws.UpdatedAt.Unix()
		if ws.LastToolTime > t {
			t = ws.LastToolTime
		}
		out[id] = t
	}
	return out
}

// buildMenuAgents turns discovered agents (plus Claude Code's built-ins) into
// menu entries, prefilled with each agent's effective config. Instances are
// ordered most recently active first (activity is keyed by window ID).
func buildMenuAgents(cfg *config.Config, agents []agent.Agent, runningByID map[string]string, activity map[string]int64) []tui.MenuAgent {
	ids := make([]string, 0, len(runningByID))
	for id := range runningByID {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if ai, aj := activity[ids[i]], activity[ids[j]]; ai != aj {
			return ai > aj
		}
		return windowIDLess(ids[i], ids[j])
	})
	cwd, _ := os.Getwd()
	if cwd == "" {
		cwd, _ = os.UserHomeDir()
	}
	entry := func(name, desc, dir, fmHarness string, section tui.MenuSection) tui.MenuAgent {
		var instances []string
		for _, id := range ids {
			inst := runningByID[id]
			if tmux.BaseAgentName(inst) == name {
				instances = append(instances, inst)
			}
		}
		if name == cfg.DefaultAgent {
			section = tui.SectionPinned
		}
		ac := cfg.ForAgent(name)
		// Same precedence as harness.Resolve: config over frontmatter.
		hName := ac.Harness
		if hName == "" {
			hName = fmHarness
		}
		if dir == "" {
			dir = cwd
		}
		return tui.MenuAgent{
			Name:        name,
			Description: desc,
			Instances:   instances,
			Section:     section,
			Harness:     hName,
			Backend:     ac.Backend,
			Model:       ac.Model,
			Effort:      ac.EffortLevel,
			Dir:         dir,
		}
	}
	var out []tui.MenuAgent
	seen := map[string]bool{}
	for _, a := range agents {
		section := menuSection(a, cwd)
		seen[a.Name] = true
		out = append(out, entry(a.Name, a.Description, a.Dir, a.Harness, section))
	}
	for _, name := range claudeBuiltinAgents {
		if !seen[name] {
			out = append(out, entry(name, "", "", "", tui.SectionBuiltin))
		}
	}
	return out
}

// menuSection picks the list section of a discovered agent. ScopeLocal covers
// both agents defined in the current project's .claude/agents and registry
// symlinks into other repos, so the definition's resolved path decides: only
// a file under cwd's .claude/agents is "Project"; other ScopeLocal agents are
// "Other projects" (their fixed dir is the useful part there).
func menuSection(a agent.Agent, cwd string) tui.MenuSection {
	if a.Scope != agent.ScopeLocal {
		return tui.SectionUser
	}
	if agent.InProject(a, cwd) {
		return tui.SectionProject
	}
	return tui.SectionOther
}

// newSessionLoader returns the menu's lazy session loader. The log scan runs
// once, on first use; live holds session IDs open in a current window.
func newSessionLoader(live map[string]bool) func(agent string) []tui.MenuSession {
	var (
		once  sync.Once
		byAgt map[string][]sessions.Session
	)
	return func(name string) []tui.MenuSession {
		once.Do(func() { byAgt, _ = sessions.FindSessionsByAgent() })
		return menuSessions(byAgt[name], live, sessionLabel)
	}
}

// menuSessions converts sessions to menu entries, flagging the live ones. The
// preview is the first real human text, falling back to label (the session
// name). Only the entries NormalizeSessions will keep pay for a preview.
func menuSessions(all []sessions.Session, live map[string]bool, label func(sessions.Session) string) []tui.MenuSession {
	var out []tui.MenuSession
	for _, s := range all {
		when := s.EndTime
		if when.IsZero() {
			when = s.StartTime
		}
		out = append(out, tui.MenuSession{ID: s.ID, When: when, Project: s.Project, Live: live[s.ID]})
	}
	keep := tui.NormalizeSessions(out, time.Now(), 7*24*time.Hour, 5)
	byID := make(map[string]sessions.Session, len(all))
	for _, s := range all {
		byID[s.ID] = s
	}
	for i := range keep {
		s := byID[keep[i].ID]
		keep[i].Preview = GetSessionPreview(s)
		if keep[i].Preview == "" {
			keep[i].Preview = label(s)
		}
	}
	return keep
}

// sessionLabel is the recorded name of a session, "" when there is none.
func sessionLabel(s sessions.Session) string { return sessionname.Lookup(s.ID) }

// LaunchOptions are the per-launch overrides of a fresh agent launch. The zero
// value defers everything to the agent config and the mode defaults.
type LaunchOptions struct {
	// Backend is the --backend override: a name selects that backend, "none"
	// forces Anthropic, and empty defers to the agent config.
	Backend string
	// Account is the --account override (a name from config accounts); empty
	// resolves through agent setting, account_rules and default_account.
	Account string
	// Harness is the --harness override; empty resolves through the agent
	// config, its frontmatter, then the default (claude).
	Harness string
	// Model and Effort override the agent's configured model / effort_level;
	// dispatch.Inherit clears the configured value.
	Model  string
	Effort string
	// PermissionMode is the claude --permission-mode override; empty defers
	// to the agent config and mode default.
	PermissionMode string
	// NoWorktree is the CLI's --no-worktree escape hatch: when true, the agent
	// launches directly in the checkout instead of an isolated worktree.
	NoWorktree bool
	// Background creates the window without switching the client to it.
	Background bool
}

// RunLaunch launches a fresh interactive agent session for the named agent.
// If name is empty it falls back to the configured default_agent.
func RunLaunch(name string, opts LaunchOptions) {
	if name == "" {
		cfg := config.Load()
		name = usableDefaultAgent(cfg, os.Stderr)
		if name == "" {
			fmt.Fprintln(os.Stderr, "No agent specified and no usable default_agent configured")
			cliout.Exit(1)
		}
	}
	// Resolve base agent name (strip ~N if someone passes an instance name).
	baseName := tmux.BaseAgentName(name)
	if !agent.ValidLaunchName(baseName) {
		fmt.Fprintf(os.Stderr, "Error: invalid agent name %q\n", baseName)
		cliout.Exit(1)
	}
	workDir := resolveAgentDir(baseName)
	RunLaunchAgentOpts(baseName, workDir, opts)
}

// RunLaunchAgentOpts launches a fresh interactive agent session in workDir.
// The agent receives the agentctl preamble but no ticket, no autonomous
// execution instructions, and no initial user message — it starts
// interactively and waits for the user. When opts.NoWorktree is false,
// UseWorktree is left nil so the launch inherits the mode default.
func RunLaunchAgentOpts(name string, workDir string, opts LaunchOptions) {
	req := dispatch.Request{
		Background:     opts.Background,
		AgentName:      name,
		Mode:           dispatch.ModeBare,
		WorkDir:        workDir,
		Backend:        opts.Backend,
		Account:        opts.Account,
		Harness:        opts.Harness,
		Model:          opts.Model,
		Effort:         opts.Effort,
		PermissionMode: opts.PermissionMode,
	}
	if opts.NoWorktree {
		useWorktree := false
		req.UseWorktree = &useWorktree
	}
	res, err := dispatch.Launch(req)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		cliout.Exit(1)
	}
	// Machine-readable: the hub parses the last stdout line to focus the new
	// window. Only emitted for background launches; interactive output is
	// unchanged.
	if opts.Background && res.WindowID != "" {
		fmt.Println(res.WindowID)
	}
}

// discoverUserAgents lists the agents in the user-level registry
// (~/.claude/agents) only, without any project-local .claude/agents. It is a
// package-level var so tests can stub discovery.
var discoverUserAgents = func() ([]agent.Agent, error) {
	return agent.DiscoverAll(config.Load(), nil)
}

// defaultAgentDiscovery routes the shared default_agent rules through this
// package's discovery seams (stubbed in tests).
func defaultAgentDiscovery() dispatch.DefaultAgentDiscovery {
	return dispatch.DefaultAgentDiscovery{
		User:    discoverUserAgents,
		Visible: discoverDispatchAgents,
	}
}

// usableDefaultAgent returns the agent prefix+A should launch, or "" when
// there is none it can safely launch. Every rejection is reported on w and in
// the log. The rules live in dispatch.ResolveDefaultAgent, shared with serve.
func usableDefaultAgent(cfg *config.Config, w io.Writer) string {
	return dispatch.ResolveDefaultAgent(cfg, "", defaultAgentDiscovery(), func(msg string) {
		warnDefaultAgent(w, msg)
	})
}

// projectDefaultRejection returns why a project-local default_agent must not
// be honored, or "" when it is safe (see dispatch.ProjectDefaultRejection).
func projectDefaultRejection(cfg *config.Config, name string) string {
	return dispatch.ProjectDefaultRejection(cfg, "", name, defaultAgentDiscovery())
}

// warnDefaultAgent reports msg on w and in the log.
func warnDefaultAgent(w io.Writer, msg string) {
	msg = "agentctl: warning: " + msg
	fmt.Fprintln(w, msg)
	logging.Warn("%s", msg)
}

// windowIDLess orders tmux window IDs ("@2" before "@10") numerically; IDs that
// do not parse fall back to string order.
func windowIDLess(a, b string) bool {
	na, errA := strconv.Atoi(strings.TrimPrefix(a, "@"))
	nb, errB := strconv.Atoi(strings.TrimPrefix(b, "@"))
	if errA != nil || errB != nil || na == nb {
		return a < b
	}
	return na < nb
}
