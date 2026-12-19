package serve

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/dispatch"
	"github.com/blsmth/agentctl/internal/harness"
	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/paths"
	"github.com/blsmth/agentctl/internal/reconcile"
	"github.com/blsmth/agentctl/internal/serve/fleetwatch"
	"github.com/blsmth/agentctl/internal/tmux"
	"github.com/blsmth/agentctl/internal/windowstate"
)

// WindowTarget is a window resolved through the fleet. Write handlers build
// it only from a fleetwatch.Find result, never from request text, so no
// arbitrary tmux target reaches a tmux call.
type WindowTarget struct {
	Session    string
	RuntimeDir string
	WindowID   string
	// Pane is the window's main (agent) pane, resolved through MainPanes:
	// the pane a write captured and checked, and the one it types into.
	Pane string
	// Harness is the window's recorded harness name ("" = claude). The
	// tmux injector reads the pane with that harness's PaneReader.
	Harness string
	// Unclassified is set for a harness whose pane agentctl cannot read
	// (pi): the inject path then skips the pane-classification guard.
	Unclassified bool
}

// KeySender sends one tmux key name to a window's main pane (t.Pane).
type KeySender interface {
	SendKey(t WindowTarget, key string) error
}

// Injector types text into a window's main pane (t.Pane) and submits it,
// through the guarded tmux inject path (dialog and long-paste checks
// included).
type Injector interface {
	Inject(t WindowTarget, text string) error
}

// Queuer is optionally implemented by an Injector that delivers a message
// queued for a working agent differently from a reply. The tmux injector
// does not: typing mid-turn is how Claude Code queues input, and the guarded
// inject path already accepts a busy pane. In Codex (0.178) an Enter mid-turn
// steers: the message is held and sent at the turn's next tool call, or when
// the turn ends ("Messages to be submitted after next tool call"), and the
// input box empties, so the same verified Enter delivers it. (Tab would hold
// it until the turn ends instead.)
type Queuer interface {
	Queue(t WindowTarget, text string) error
}

// Commander is optionally implemented by an Injector that runs a slash
// command with a send-once path (no staged-input retry: a command's picker
// must never receive a second Enter).
type Commander interface {
	Command(t WindowTarget, text string) error
}

// WindowCloser kills a window.
type WindowCloser interface {
	CloseWindow(t WindowTarget) error
}

// MainPanes finds and captures a window's main pane: the pane that is
// neither the chrome bar nor the HUD, the one Claude Code runs in. Writes
// check this pane, not the window's active pane, because that is where they
// type.
type MainPanes interface {
	// MainPane returns the pane ID ("%12") of session:windowID's main pane,
	// given the window's recorded chrome bar and HUD panes.
	MainPane(session, windowID, chromeBarPane, hudPane string) (string, error)
	// CapturePane captures one pane by ID, with ANSI escapes.
	CapturePane(paneID string, lines int) (string, error)
}

// Shells opens plain shell windows (the hub's shell selector) and recognises
// them: they are not fleet windows, so the live terminal asks here.
type Shells interface {
	// SessionRunning reports whether the tmux session exists.
	SessionRunning(session string) bool
	// NewShell opens a detached shell window in session rooted at dir and
	// returns its window ID.
	NewShell(session, dir string) (string, error)
	// IsShell reports whether windowID is a "shell" window of session.
	IsShell(session, windowID string) bool
}

type tmuxShells struct{}

func (tmuxShells) SessionRunning(session string) bool { return tmux.HasSessionNamed(session) }

func (tmuxShells) NewShell(session, dir string) (string, error) {
	return tmux.NewShellWindow(session, dir)
}

func (tmuxShells) IsShell(session, windowID string) bool {
	for _, w := range tmux.ListWindowsIn(session) {
		if w.ID == windowID && tmux.StripAgentPrefix(w.Name) == tmux.ShellWindowName {
			return true
		}
	}
	return false
}

// Dispatcher launches an ad-hoc agent, as `agentctl dispatch --agent A
// --prompt P --dir D` does.
type Dispatcher interface {
	Dispatch(req DispatchRequest) (DispatchResult, error)
}

// DispatchRequest is a validated POST /v1/dispatch, with the target session
// resolved from the fleet.
type DispatchRequest struct {
	Agent  string
	Prompt string
	// Instructions is optional standing guidance for the agent's system prompt.
	Instructions string
	// SkipReview launches as if config pr_review were off.
	SkipReview bool
	// Template is the display-only name of the template the prompt came from.
	Template string
	Model    string
	// Backend and Effort are the launch overrides, already resolved the way
	// the launch popup does ("" = agent config).
	Backend string
	Effort  string
	// Harness is the validated harness override ("" = the agent's own).
	Harness    string
	Dir        string
	Session    string
	RuntimeDir string
}

// DispatchResult is the POST /v1/dispatch response.
type DispatchResult struct {
	WindowID string `json:"window_id"`
	Session  string `json:"session"`
	Branch   string `json:"branch"`
}

// globalsMu guards the process-global session state that tmux, windowstate,
// config and paths derive from one runtime dir (see withSession). Writers
// bind a session under the write lock; serve's readers of that state (fleet
// loading, agent discovery) take the read lock. A waiting writer blocks new
// readers, so nothing slow (network, git) may run under the write lock.
var globalsMu sync.RWMutex

// errBadTarget is returned when a fleet group does not look like a session
// serve may act on.
var errBadTarget = errors.New("invalid session target")

// withSession runs fn with the process-global session state (paths runtime
// dir, windowstate dir, config project layer, tmux.SessionName) pointed at
// one session, then restores it. tmux's kill and launch helpers and
// dispatch.Launch target that global state; serve, the one process acting on
// many sessions, binds it per action. Calls are serialized.
func withSession(session, runtimeDir string, fn func() error) error {
	if err := checkSessionTarget(session, runtimeDir); err != nil {
		return err
	}
	globalsMu.Lock()
	defer globalsMu.Unlock()

	prevSession := tmux.SessionName
	restore := paths.Bind(runtimeDir)
	tmux.SessionName = session
	windowstate.Init()
	cfgErr := config.Init()
	defer func() {
		restore()
		tmux.SessionName = prevSession
		windowstate.Init()
		_ = config.Init()
	}()
	if cfgErr != nil {
		return cfgErr
	}
	return fn()
}

// checkSessionTarget rejects a fleet group that does not look like a
// session serve may act on.
func checkSessionTarget(session, runtimeDir string) error {
	if session == "" || strings.ContainsAny(session, ":.") ||
		!filepath.IsAbs(runtimeDir) || filepath.Base(runtimeDir) != ".agentctl" {
		return fmt.Errorf("%w: session %q, runtime dir %q", errBadTarget, session, runtimeDir)
	}
	return nil
}

// lockedFleet reads the fleet under globalsMu's read lock: fleet loading may
// consult config, which a concurrent withSession rebinds.
type lockedFleet struct{ src FleetSource }

func (l lockedFleet) Fleet() ([]fleetwatch.Group, error) {
	globalsMu.RLock()
	defer globalsMu.RUnlock()
	return l.src.Fleet()
}

type tmuxMainPanes struct{}

func (tmuxMainPanes) MainPane(session, windowID, chromeBarPane, hudPane string) (string, error) {
	return tmux.MainPaneOf(session, windowID, chromeBarPane, hudPane)
}

func (tmuxMainPanes) CapturePane(paneID string, lines int) (string, error) {
	return tmux.CapturePaneByIDANSI(paneID, lines)
}

type tmuxKeys struct{}

func (tmuxKeys) SendKey(t WindowTarget, key string) error {
	return tmux.SendKeyToPane(t.Pane, key)
}

// tmuxInjector types into the resolved main pane. The inject path is
// pane-addressed and reads no session globals, so it does not take
// globalsMu.
type tmuxInjector struct{}

func (tmuxInjector) Inject(t WindowTarget, text string) error {
	if t.Unclassified {
		return tmux.InjectUnclassifiedToPane(t.Pane, text)
	}
	r, ok := paneReaderFor(t.Harness)
	if !ok {
		return fmt.Errorf("%w: no pane reader for harness %q", tmux.ErrCannotVerify, t.Harness)
	}
	return tmux.InjectPromptToPane(r, t.Pane, text)
}

// Command types a slash command and presses Enter once. Slash commands are
// Claude Code's; deliverText refuses them for other harnesses, and so does
// this.
func (tmuxInjector) Command(t WindowTarget, text string) error {
	if t.Harness != "" && t.Harness != harness.Claude {
		return fmt.Errorf("slash commands are only supported for Claude Code windows (harness %q)", t.Harness)
	}
	return tmux.InjectCommandToPane(t.Pane, text)
}

// paneReaderFor is the tmux inject reader for a recorded harness name. Only
// harnesses whose pane agentctl can read have one; anything else fails
// closed.
func paneReaderFor(name string) (tmux.PaneReader, bool) {
	switch name {
	case "", harness.Claude:
		return tmux.ClaudePane, true
	case harness.Codex:
		return tmux.CodexPane, true
	}
	return tmux.PaneReader{}, false
}

// ChildCloser closes the sub-sessions of a window ahead of the window.
type ChildCloser interface {
	// CloseChildren closes the windows dispatched by the window with the
	// given ID and Claude session ID, deepest first, and returns the ones it
	// closed. It never fails: a window it cannot close is skipped.
	CloseChildren(windowID, sessionID string) []WindowKey
}

// WindowKey identifies a window across sessions.
type WindowKey struct {
	Session  string `json:"session"`
	WindowID string `json:"window_id"`
}

// liveChildren closes real sub-sessions when close_children is enabled. The
// seams let tests run without tmux.
type liveChildren struct {
	enabled func() bool
	list    func() ([]reconcile.LiveWindow, error)
	kill    func(reconcile.LiveWindow) error
}

func tmuxChildren() liveChildren {
	d := reconcile.DefaultChildCloser()
	return liveChildren{enabled: d.Enabled, list: d.List, kill: d.Kill}
}

func (c liveChildren) CloseChildren(windowID, sessionID string) []WindowKey {
	closer := reconcile.ChildCloser{Enabled: c.enabled, List: c.list, Kill: c.kill}
	var keys []WindowKey
	for _, w := range closer.Close(windowID, sessionID) {
		keys = append(keys, WindowKey{Session: w.Session, WindowID: w.WindowID})
	}
	return keys
}

type tmuxCloser struct{}

func (tmuxCloser) CloseWindow(t WindowTarget) error {
	return withSession(t.Session, t.RuntimeDir, func() error {
		return tmux.KillWindow(t.WindowID)
	})
}

// launchDispatcher runs the CLI's ad-hoc dispatch core in process, inside
// the target session. The window is Detached: it records no spawned_by, since
// the dispatcher is a phone, not a window.
//
// Everything slow runs before the session is bound: the GitHub repo lookup
// (`gh repo view`, network, bounded by dispatch's own timeout) and the
// runtime dir git check. Only agent validation and the launch itself (which
// creates the worktree) run under globalsMu, so a hung gh never stalls the
// fleet readers, SSE and push.
type launchDispatcher struct {
	repoSlug        func(dir string) (string, error)
	checkRuntimeDir func(runtimeDir string) error
	validateAgent   func(name, dir string) error
	launch          func(req dispatch.AdhocRequest) (dispatch.Result, error)
}

func newLaunchDispatcher() launchDispatcher {
	return launchDispatcher{
		repoSlug:        dispatch.RepoSlug,
		checkRuntimeDir: func(dir string) error { return paths.CheckRuntimeDirAt(dir, true) },
		validateAgent:   dispatch.ValidateAgentName,
		launch:          dispatch.LaunchAdhoc,
	}
}

func (d launchDispatcher) Dispatch(req DispatchRequest) (DispatchResult, error) {
	if err := checkSessionTarget(req.Session, req.RuntimeDir); err != nil {
		return DispatchResult{}, err
	}
	// The CLI refuses a planted or tracked runtime dir before writing
	// anything (main's CheckRuntimeDir); so does this path.
	if err := d.checkRuntimeDir(req.RuntimeDir); err != nil {
		return DispatchResult{}, err
	}
	// For ad-hoc dispatch the slug is informational; a directory with no
	// GitHub repo is legitimate (see dispatch.LaunchAdhoc).
	slug, err := d.repoSlug(req.Dir)
	if err != nil {
		logging.Warn("serve: dispatch: no GitHub repo for %s, continuing without repo slug: %v", req.Dir, err)
		slug = ""
	}

	var out DispatchResult
	err = withSession(req.Session, req.RuntimeDir, func() error {
		if err := d.validateAgent(req.Agent, req.Dir); err != nil {
			return err
		}
		prReview := ""
		if req.SkipReview {
			prReview = config.PRReviewOff
		}
		res, err := d.launch(dispatch.AdhocRequest{
			PRReview:          prReview,
			Prompt:            req.Prompt,
			ExtraInstructions: req.Instructions,
			Template:          req.Template,
			AgentName:         req.Agent,
			WorkDir:           req.Dir,
			Model:             req.Model,
			Backend:           req.Backend,
			Effort:            req.Effort,
			Harness:           req.Harness,
			UseWorktree:       true,
			Detached:          true,
			RepoSlug:          slug,
			RepoSlugKnown:     true,
		})
		if err != nil {
			return err
		}
		out = DispatchResult{WindowID: res.WindowID, Session: req.Session, Branch: res.Branch}
		return nil
	})
	return out, err
}
