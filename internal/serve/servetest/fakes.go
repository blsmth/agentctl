package servetest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/panestate"
	"github.com/blsmth/agentctl/internal/panestate/panesim"
	"github.com/blsmth/agentctl/internal/serve"
	"github.com/blsmth/agentctl/internal/serve/fleetwatch"
	"github.com/blsmth/agentctl/internal/sweeprun"
)

// Action is one side effect the server asked a backend for. Tests read
// them through the control API instead of watching tmux.
type Action struct {
	// Kind is close, key (answer and interrupt), reply, queue, dispatch,
	// approval, shell, open (a project; Dir is the directory), sweep (an
	// applied sweep; Text lists the closed window IDs) or resume (a closed
	// session; ID is its session ID, Dir its project).
	Kind     string `json:"kind"`
	Session  string `json:"session,omitempty"`
	Window   string `json:"window,omitempty"`
	Pane     string `json:"pane,omitempty"`
	Key      string `json:"key,omitempty"`
	Text     string `json:"text,omitempty"`
	Agent    string `json:"agent,omitempty"`
	Dir      string `json:"dir,omitempty"`
	ID       string `json:"id,omitempty"`
	Decision string `json:"decision,omitempty"`
	Device   string `json:"device,omitempty"`
	// Instructions is a dispatch's additional system-prompt text.
	Instructions string `json:"instructions,omitempty"`
	// SkipReview is a dispatch's per-launch skip-code-review flag.
	SkipReview bool `json:"skip_review,omitempty"`
	// Template is a dispatch's display-only template name.
	Template string `json:"template,omitempty"`
	// Harness, Backend, Model and Effort are a dispatch's resolved launch
	// overrides ("" = the agent's own).
	Harness string `json:"harness,omitempty"`
	Backend string `json:"backend,omitempty"`
	Model   string `json:"model,omitempty"`
	Effort  string `json:"effort,omitempty"`
}

// world is the fake machine: the fixture fleet, its panes and the recorded
// actions. Every fake backend reads and writes it under one lock.
type world struct {
	root string
	// orderPath is the saved group order the fleet applies.
	orderPath string
	now       func() time.Time

	mu      sync.Mutex
	groups  []Group
	actions []Action
}

func (w *world) setGroups(g []Group) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.groups = g
}

func (w *world) snapshot() []Group {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]Group, len(w.groups))
	for i, g := range w.groups {
		out[i] = g
		out[i].Windows = slices.Clone(g.Windows)
		out[i].Shells = slices.Clone(g.Shells)
	}
	return out
}

func (w *world) record(a Action) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.actions = append(w.actions, a)
}

func (w *world) recorded() []Action {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]Action{}, w.actions...)
}

func (w *world) clearActions() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.actions = nil
}

// errNoWindow is returned for a window the fixture does not have.
var errNoWindow = errors.New("no such fixture window")

// update applies fn to the window with id in session.
func (w *world) update(session, id string, fn func(*Window)) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	for gi := range w.groups {
		if w.groups[gi].Session != session {
			continue
		}
		for wi := range w.groups[gi].Windows {
			if w.groups[gi].Windows[wi].ID == id {
				fn(&w.groups[gi].Windows[wi])
				return nil
			}
		}
	}
	return fmt.Errorf("%w: %s:%s", errNoWindow, session, id)
}

// remove deletes a window, as killing it in tmux would.
func (w *world) remove(session, id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for gi := range w.groups {
		if w.groups[gi].Session == session {
			w.groups[gi].Windows = slices.DeleteFunc(w.groups[gi].Windows, func(x Window) bool { return x.ID == id })
			w.groups[gi].Shells = slices.DeleteFunc(w.groups[gi].Shells, func(x Shell) bool { return x.ID == id })
		}
	}
}

// find returns the window with the given ID, or the one whose pane it is.
func (w *world) find(match func(Window) bool) (Window, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, g := range w.groups {
		for _, x := range g.Windows {
			if match(x) {
				return x, true
			}
		}
	}
	return Window{}, false
}

// Fleet implements serve.FleetSource.
func (w *world) Fleet() ([]fleetwatch.Group, error) {
	groups := build(w.snapshot(), w.root, w.now())
	// Apply the saved order the way fleet.Load does: saved keys first, in
	// order, the rest in fixture order.
	saved := fleet.ReadGroupOrder(w.orderPath)
	pos := func(g fleetwatch.Group) int {
		if i := slices.Index(saved, g.Key); i >= 0 {
			return i
		}
		return len(saved)
	}
	slices.SortStableFunc(groups, func(a, b fleetwatch.Group) int { return pos(a) - pos(b) })
	return groups, nil
}

// panes is serve.PaneSource, serve.PaneSizer and serve.MainPanes.
type panes struct{ w *world }

// tailLines keeps the last n lines of text, as tmux capture-pane -S -n does.
func tailLines(text string, n int) string {
	if n <= 0 {
		return text
	}
	trimmed := strings.TrimSuffix(text, "\n")
	lines := strings.Split(trimmed, "\n")
	if len(lines) <= n {
		return text
	}
	return strings.Join(lines[len(lines)-n:], "\n") + "\n"
}

func (p panes) Capture(_, windowID string, lines int) (string, error) {
	win, ok := p.w.find(func(x Window) bool { return x.ID == windowID })
	if !ok {
		return "", errNoWindow
	}
	return tailLines(win.paneText(), lines), nil
}

func (p panes) Size(string) (int, int, error) { return 80, 24, nil }

func (p panes) MainPane(_, windowID, _, _ string) (string, error) {
	if _, ok := p.w.find(func(x Window) bool { return x.ID == windowID }); !ok {
		return "", errNoWindow
	}
	return paneID(windowID), nil
}

func (p panes) CapturePane(pane string, _ int) (string, error) {
	win, ok := p.w.find(func(x Window) bool { return paneID(x.ID) == pane })
	if !ok {
		return "", errNoWindow
	}
	return win.paneText(), nil
}

// keys records answers and interrupts. A key sent to a dialog dismisses it,
// so the server's post-answer settle loop returns at once. The
// AskUserQuestion screens step as Claude Code does: a digit on the
// single-select tab picks and moves to the multi-select tab, which redraws
// per key (panesim.Press: digits toggle, arrows move the cursor) until Enter
// on its Submit row moves to the review page. Any answer there, or Escape on
// any of them, ends the dialog. The folder-trust screen steps as
// panesim.PressTrust: arrows move its cursor, Enter on "Yes" goes idle and on
// "No, exit" leaves the exit message.
type keys struct{ w *world }

func (k keys) SendKey(t serve.WindowTarget, key string) error {
	k.w.record(Action{Kind: "key", Session: t.Session, Window: t.WindowID, Pane: t.Pane, Key: key})
	_ = k.w.update(t.Session, t.WindowID, func(x *Window) { stepPane(x, key) })
	return nil
}

// stepPane applies key to the screen x shows.
func stepPane(x *Window, key string) {
	switch {
	case x.Pane == "askuser-multi" && key != "Escape":
		next, submitted := panesim.Press(x.paneText(), key)
		if submitted {
			x.Pane, x.PaneText = "askuser-review", ""
			return
		}
		x.PaneText = next
	case x.Pane == "askuser" && key != "Escape":
		x.Pane, x.PaneText = "askuser-multi", ""
	case x.Pane == "trust":
		next, answered := panesim.PressTrust(x.paneText(), key)
		switch answered {
		case panestate.TrustKeyTrust:
			x.Pane, x.PaneText = "idle", ""
		case panestate.TrustKeyExit:
			x.Pane, x.PaneText = "trust-exited", next+"\n"+TrustExitedPane
		default:
			x.PaneText = next
		}
	case x.paneText() == DialogPane || strings.HasPrefix(x.Pane, "askuser"):
		x.Pane, x.PaneText = "idle", ""
	}
}

type injector struct{ w *world }

func (i injector) Inject(t serve.WindowTarget, text string) error {
	i.w.record(Action{Kind: "reply", Session: t.Session, Window: t.WindowID, Pane: t.Pane, Text: text})
	return nil
}

// Queue implements serve.Queuer, so a message queued for a working agent
// is recorded as its own kind.
func (i injector) Queue(t serve.WindowTarget, text string) error {
	i.w.record(Action{Kind: "queue", Session: t.Session, Window: t.WindowID, Pane: t.Pane, Text: text})
	return nil
}

// closer records the close and drops the window from the fleet, so the bus
// reports it gone as it would after a real kill.
type closer struct{ w *world }

func (c closer) CloseWindow(t serve.WindowTarget) error {
	c.w.record(Action{Kind: "close", Session: t.Session, Window: t.WindowID})
	c.w.remove(t.Session, t.WindowID)
	return nil
}

// noChildren closes no sub-sessions, so the harness never lists or kills
// real tmux windows.
type noChildren struct{}

func (noChildren) CloseChildren(_, _ string) []serve.WindowKey { return nil }

// sweeper fakes `agentctl sweep` over the fixture: finished, idle,
// non-bare windows close; blocked ones need attention; working ones are in
// progress. An apply removes the closed windows and records a sweep action.
type sweeper struct{ w *world }

func (s sweeper) run(_ context.Context, t sweeprun.Target, dryRun bool) (sweeprun.Report, error) {
	rep := sweeprun.Report{Session: t.Session, DryRun: dryRun,
		Closed: []sweeprun.Row{}, Attention: []sweeprun.Row{}, InProgress: []sweeprun.Row{}, Skipped: []sweeprun.Row{}}
	var ids []string
	for _, g := range s.w.snapshot() {
		if g.Session != t.Session {
			continue
		}
		for _, x := range g.Windows {
			row := sweeprun.Row{WindowID: x.ID, Name: x.Agent, Agent: x.Agent, Status: x.State}
			switch {
			case x.State == "blocked":
				row.Detail = "answer the prompt"
				rep.Attention = append(rep.Attention, row)
			case x.State == "working":
				rep.InProgress = append(rep.InProgress, row)
			case x.Done && x.Mode != "" && x.Mode != "bare":
				row.Status, row.Detail = "done", "done"
				rep.Closed = append(rep.Closed, row)
				ids = append(ids, x.ID)
			default:
				rep.Skipped = append(rep.Skipped, row)
			}
		}
	}
	if !dryRun {
		for _, id := range ids {
			s.w.remove(t.Session, id)
		}
		s.w.record(Action{Kind: "sweep", Session: t.Session, Text: strings.Join(ids, ",")})
	}
	return rep, nil
}

type dispatcher struct{ w *world }

func (d dispatcher) Dispatch(req serve.DispatchRequest) (serve.DispatchResult, error) {
	d.w.record(Action{Kind: "dispatch", Session: req.Session, Agent: req.Agent, Text: req.Prompt, Dir: req.Dir, Instructions: req.Instructions, SkipReview: req.SkipReview, Template: req.Template,
		Harness: req.Harness, Backend: req.Backend, Model: req.Model, Effort: req.Effort})
	return serve.DispatchResult{WindowID: "@900", Session: req.Session, Branch: "agent/" + req.Agent + "/adhoc"}, nil
}

// shells records the shell windows the server opens; no tmux is involved.
// Its session is always running; a window is a shell when the fixture lists it
// under its group's shells.
type shells struct{ w *world }

func (shells) SessionRunning(string) bool { return true }
func (s shells) IsShell(session, id string) bool {
	s.w.mu.Lock()
	defer s.w.mu.Unlock()
	for _, g := range s.w.groups {
		if g.Session == session && slices.ContainsFunc(g.Shells, func(x Shell) bool { return x.ID == id }) {
			return true
		}
	}
	return false
}
func (s shells) NewShell(session, dir string) (string, error) {
	s.w.record(Action{Kind: "shell", Session: session, Dir: dir})
	return "@901", nil
}

type agents struct{}

func (agents) Agents([]string) ([]serve.AgentInfo, error) {
	return []serve.AgentInfo{
		{Name: "go-engineer", Description: "Writes Go", Scope: "global"},
		{Name: "lead", Description: "Orchestrates", Scope: "global", Orchestrator: true},
		{Name: "porter", Description: "Ports code on codex", Scope: "global"},
		{Name: "reviewer", Description: "Reviews PRs", Scope: "project", Project: "shop", ProjectDir: "/fixture/shop"},
	}, nil
}

type launchConfig struct{}

func (launchConfig) LaunchConfig(_, _, agent, _ string) (serve.LaunchConfig, error) {
	// Two accounts, so the Schedules form's Account select has something to show.
	lc := serve.LaunchConfig{Accounts: []string{"personal", "work"}, DefaultAccount: "personal"}
	// The reviewer (project) and porter (global) run on codex, so the Harness
	// picker has a non-Claude default. The lead runs on pi, which
	// harnessPreflight reports as not installed: an uninstalled default.
	switch agent {
	case "reviewer", "porter":
		lc.AgentHarness, lc.AgentModel = "codex", "gpt-5.5"
	case "lead":
		lc.AgentHarness = "pi"
	}
	return lc, nil
}

// harnessPreflight reports pi as not installed, so the phone shows a disabled
// harness with its note; no binary is ever looked up.
func harnessPreflight(name string) error {
	if name == "pi" {
		return errors.New("servetest: pi is not installed")
	}
	return nil
}

func noOllama(context.Context, config.BackendConfig) ([]string, error) { return nil, nil }

// errNoTerminal: the live terminal needs tmux, which the harness never runs.
var errNoTerminal = errors.New("servetest: live terminal not available")

type terminal struct{}

func (terminal) CreateViewer(string, string) (string, error) { return "", errNoTerminal }
func (terminal) WindowSize(string) (int, int, error)         { return 80, 24, nil }
func (terminal) KillViewer(string) error                     { return nil }
func (terminal) Viewers() ([]string, error)                  { return nil, nil }

type ptys struct{}

func (ptys) Start(string, []string, int, int) (serve.PTY, error) { return nil, errNoTerminal }

type holder struct{}

func (holder) Start() error { return nil }
func (holder) Stop()        {}

// pusher swallows Web Push: no request leaves the machine.
type pusher struct{}

func (pusher) Push(context.Context, serve.Subscription, []byte, serve.PushOptions) (int, error) {
	return 201, nil
}
