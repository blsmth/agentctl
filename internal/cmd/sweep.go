package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/table"

	"github.com/blsmth/agentctl/internal/cleanup"
	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/paths"
	"github.com/blsmth/agentctl/internal/reconcile"
	"github.com/blsmth/agentctl/internal/state"
	"github.com/blsmth/agentctl/internal/sweeprun"
	"github.com/blsmth/agentctl/internal/tmux"
	"github.com/blsmth/agentctl/internal/tui"
	"github.com/blsmth/agentctl/internal/windowstate"
	"github.com/blsmth/agentctl/internal/worktree"
)

// SweepOptions holds the flags for `agentctl sweep`.
type SweepOptions struct {
	Session     string
	DryRun      bool
	IncludeBare bool
	JSON        bool
}

// sweepRow and sweepReport are the JSON report shared with the hub and serve,
// which run sweep as a subprocess (see internal/sweeprun).
type (
	sweepRow    = sweeprun.Row
	sweepReport = sweeprun.Report
)

// errSweepNoTmux is returned when sweep cannot tell which session to scope to.
var errSweepNoTmux = errors.New("not inside tmux ($TMUX_PANE unset): run from an agentctl window or pass --session <name>")

// resolveSweepSession picks the one session sweep may touch: the explicit
// --session override, else the session owning the pane in $TMUX_PANE. It never
// falls back to the global tmux.SessionName or lists other sessions.
func resolveSweepSession(flag, pane string, paneSession func(string) string) (string, error) {
	if flag != "" {
		return flag, nil
	}
	if pane == "" {
		return "", errSweepNoTmux
	}
	name := paneSession(pane)
	if name == "" {
		return "", fmt.Errorf("could not resolve the tmux session of pane %s", pane)
	}
	return name, nil
}

// isOwnSweepSession reports whether session is the tmux session owning pane.
func isOwnSweepSession(session, pane string, paneSession func(string) string) bool {
	return pane != "" && session != "" && paneSession(pane) == session
}

// checkSweepSession fails when session does not exist, so a session that died
// (or a mistyped --session) is an error rather than an empty "closed 0".
func checkSweepSession(session string, exists func(string) bool) error {
	if !exists(session) {
		return fmt.Errorf("no tmux session %q", session)
	}
	return nil
}

// sweepDeps are the side-effecting operations sweep performs, injected so the
// walk can be tested without tmux, git, or gh.
type sweepDeps struct {
	Windows      func() []tmux.WindowInfo
	States       func() map[string]windowstate.WindowState
	ReadState    func(id string) (windowstate.WindowState, bool)
	Capture      func(id string) string
	Agent        func(id string) (agent, activity string)
	DirExists    func(path string) bool
	WorktreeInfo func(ws windowstate.WindowState) (cleanup.Facts, cleanup.PRInfo, string)
	BranchPR     func(branch string) cleanup.PRInfo
	CloseWindow  func(id string) error
	Reclaim      func(c *cleanup.Candidate)
	// LiveChildren counts live windows (any state) dispatched by the
	// window with this ID and session ID (any tmux session).
	LiveChildren func(id, sessionID string) int
	// LastMsg, when non-nil, checks a bare close candidate's final message
	// for a question (see checkLastMessages). Nil skips the check.
	LastMsg lastMsgDeps
	// CheckLastMsg enables the check; HeuristicOnly is called once when it ran
	// without an LLM.
	CheckLastMsg  bool
	HeuristicOnly func()
}

func paneVerdict(text string) string {
	switch fleet.ClassifyPane(text) {
	case fleet.PaneAwaitingInput:
		return "awaiting"
	case fleet.PaneBusy:
		return "busy"
	case fleet.PaneIdle:
		return "idle"
	}
	return ""
}

// applyDynamic refreshes the fields that can change while sweep runs.
func (d sweepDeps) applyDynamic(f *cleanup.SweepFacts, ws windowstate.WindowState) {
	f.State, f.Done, f.Mode = ws.State, ws.Done, ws.Mode
	f.PendingTool, f.PendingToolDetail = ws.PendingTool, ws.PendingToolDetail
	f.TurnCount = ws.TurnCount
	f.Attention, f.AttentionDetail = "", ""
	if ws.Attention != nil {
		f.Attention, f.AttentionDetail = ws.Attention.Reason, ws.Attention.Detail
		if f.Attention == "" {
			f.Attention = "attention"
		}
	}
}

func (d sweepDeps) refresh(f *cleanup.SweepFacts, id string) bool {
	ws, ok := d.ReadState(id)
	if !ok {
		return false
	}
	d.applyDynamic(f, ws)
	f.Pane = paneVerdict(d.Capture(id))
	if d.LiveChildren != nil && ((f.IncludeBare && ws.Mode == "bare") || ws.Mode == "improve") {
		f.LiveChildren = d.LiveChildren(id, ws.SessionID)
	}
	return true
}

// sweepItem is one window after fact gathering and first classification.
type sweepItem struct {
	w       tmux.WindowInfo
	ws      windowstate.WindowState
	row     sweepRow
	f       cleanup.SweepFacts
	repoDir string
	v       cleanup.SweepVerdict
}

// checkBareCandidates runs the last-message check on every bare window that
// would otherwise close and reclassifies it with the result, so a dry run
// plans what a real run does. A real run's re-check keeps the same facts.
func (d sweepDeps) checkBareCandidates(items []sweepItem, opts SweepOptions) {
	if !d.CheckLastMsg || !opts.IncludeBare {
		return
	}
	paths := map[string]string{}
	for _, it := range items {
		if it.v.Kind == cleanup.SweepClose && it.ws.Mode == "bare" {
			paths[it.w.ID] = it.ws.LogPath
		}
	}
	if len(paths) == 0 {
		return
	}
	if d.LastMsg.LLM == nil && d.HeuristicOnly != nil {
		d.HeuristicOnly()
	}
	res := checkLastMessages(context.Background(), d.LastMsg, paths)
	for i := range items {
		c, ok := res[items[i].w.ID]
		if !ok {
			continue
		}
		items[i].f.LastMsgAsk, items[i].f.LastMsgErr = c.Ask, c.Err
		items[i].v = cleanup.ClassifyWindow(items[i].f)
	}
}

// runSweep walks windows, classifies each, and (unless dryRun) closes the
// ones that are finished. selfID is excluded unconditionally.
func runSweep(d sweepDeps, session, selfID string, opts SweepOptions) sweepReport {
	rep := sweepReport{Session: session, DryRun: opts.DryRun,
		Closed: []sweepRow{}, Attention: []sweepRow{}, InProgress: []sweepRow{}, Skipped: []sweepRow{}}
	states := d.States()

	var items []sweepItem
	for _, w := range d.Windows() {
		ws, tracked := states[w.ID]
		agentName, activity := d.Agent(w.ID)
		if agentName == "" {
			agentName = w.Name
		}
		row := sweepRow{WindowID: w.ID, Name: w.Name, Agent: agentName}

		f := cleanup.SweepFacts{
			IsSelf:      w.ID == selfID,
			NonAgent:    fleet.IsNonAgentWindow(w.Name),
			Tracked:     tracked,
			IncludeBare: opts.IncludeBare,
			Activity:    activity,
			Branch:      ws.Branch,
		}
		if tracked && !f.IsSelf && !f.NonAgent {
			d.refresh(&f, w.ID)
		}
		var repoDir string
		if tracked && !f.IsSelf && !f.NonAgent && (ws.Done || (opts.IncludeBare && ws.Mode == "bare")) {
			// Only gather git/gh facts for windows that could actually close.
			if ws.WorktreeDir != "" && d.DirExists(ws.WorktreeDir) {
				f.HasWorktree = true
				f.WT, f.WTPR, repoDir = d.WorktreeInfo(ws)
			} else if ws.Branch != "" {
				f.BranchPR = d.BranchPR(ws.Branch)
			}
		}

		items = append(items, sweepItem{w: w, ws: ws, row: row, f: f, repoDir: repoDir, v: cleanup.ClassifyWindow(f)})
	}

	d.checkBareCandidates(items, opts)

	for _, it := range items {
		w, ws, row, f, repoDir := it.w, it.ws, it.row, it.f, it.repoDir
		v := it.v
		var candidate cleanup.Candidate
		row.Status = v.Reason
		switch v.Kind {
		case cleanup.SweepSkip:
			rep.Skipped = append(rep.Skipped, row)
		case cleanup.SweepWorking:
			rep.InProgress = append(rep.InProgress, row)
		case cleanup.SweepAction:
			row.Detail = v.Action
			rep.Attention = append(rep.Attention, row)
		case cleanup.SweepClose:
			row.Detail = v.Reason
			if opts.DryRun {
				rep.Closed = append(rep.Closed, row)
				continue
			}
			// Re-check right before killing: state may have flipped.
			checkedTurns := f.TurnCount
			if !d.refresh(&f, w.ID) {
				row.Status, row.Detail = "unknown", "window state disappeared before close"
				rep.Attention = append(rep.Attention, row)
				continue
			}
			if d.CheckLastMsg && ws.Mode == "bare" && f.TurnCount != checkedTurns {
				// A new turn finished while the checks ran: its final message
				// was never read, so keep the window.
				row.Status, row.Detail = "idle", "could not check last message: new turn during sweep"
				rep.Attention = append(rep.Attention, row)
				continue
			}
			if v2 := cleanup.ClassifyWindow(f); v2.Kind != cleanup.SweepClose {
				row.Status = v2.Reason
				if v2.Kind == cleanup.SweepWorking {
					rep.InProgress = append(rep.InProgress, row)
				} else {
					row.Detail = v2.Action
					rep.Attention = append(rep.Attention, row)
				}
				continue
			}
			if v.Worktree {
				candidate = cleanup.Candidate{
					WorktreePath: ws.WorktreeDir, Branch: ws.Branch, RepoDir: repoDir,
					WindowID: w.ID, Disposition: v.Disposition, PreserveBranch: v.PreserveBranch,
				}
				d.Reclaim(&candidate)
				row.Errors = candidate.Errors
			} else {
				if err := d.CloseWindow(w.ID); err != nil {
					row.Errors = append(row.Errors, err.Error())
				}
				// The record is left for the reconcile spawned by the kill,
				// which claims it and fires the Gone handlers once.
			}
			rep.Closed = append(rep.Closed, row)
		}
	}
	return rep
}

// countLiveChildren counts live windows in any session that reconcile.IsChild
// matches (the close_children cascade would kill each, whatever its state). It
// needs a non-empty sessionID (spawned_by alone is untrustworthy: @N is
// recycled), matching reconcile's close_children rule. A failed listing counts
// as one child so the window is kept.
func countLiveChildren(list func() ([]reconcile.LiveWindow, error), id, sessionID string) int {
	if sessionID == "" {
		return 0
	}
	live, err := list()
	if err != nil {
		return 1
	}
	n := 0
	for _, w := range live {
		if reconcile.IsChild(w, id, sessionID) {
			n++
		}
	}
	return n
}

// RunSweep implements `agentctl sweep`.
func RunSweep(opts SweepOptions) error {
	pane := os.Getenv("TMUX_PANE")
	session, err := resolveSweepSession(opts.Session, pane, tmux.SessionNameForPane)
	if err != nil {
		return err
	}
	if err := checkSweepSession(session, tmux.HasSessionNamed); err != nil {
		return err
	}
	var rep sweepReport
	// The caller's own session needs no fleet lookup: sweep it in process,
	// even when fleet.Load does not know the session (no agentctl- prefix).
	if !isOwnSweepSession(session, pane, tmux.SessionNameForPane) {
		var delegated bool
		rep, delegated, err = delegateSweep(context.Background(), sweepDelegation{
			Session: session, OwnRuntimeDir: paths.RuntimeDir(), IsChild: os.Getenv(sweeprun.ChildEnv) != "",
			Load: fleet.Load, Run: sweepRunFunc,
		}, opts)
		if err != nil {
			return err
		}
		if delegated {
			printSweepReport(rep, opts.JSON)
			return nil
		}
	}
	// Self is resolved from the pane first; AGENTCTL_SESSION_ID can be inherited.
	selfID := tmux.WindowIDForPane(pane)

	// KillWindow and cleanup.Reclaim target the package-global session; pin
	// it to the one sweep is scoped to.
	tmux.SessionName = session

	cwd, _ := os.Getwd()
	cwdRoot, _ := worktree.Toplevel(cwd)
	built, _ := fleet.LoadAgents(session, paths.RuntimeDir())
	byWindow := make(map[string]*state.AgentState, len(built))
	for i := range built {
		byWindow[built[i].WindowID] = &built[i]
	}

	d := sweepDeps{
		Windows: func() []tmux.WindowInfo { return tmux.ListWindowsIn(session) },
		States:  windowstate.All,
		ReadState: func(id string) (windowstate.WindowState, bool) {
			ws, err := windowstate.Read(id)
			return ws, err == nil
		},
		Capture: func(id string) string {
			text, _ := tmux.CapturePane(session, id, 60)
			return text
		},
		Agent: func(id string) (string, string) {
			a := byWindow[id]
			if a == nil {
				return "", ""
			}
			name := a.AgentName
			if name == "" {
				name = a.Name
			}
			return name, fleet.ActivityLine(fleet.Row{AgentState: *a})
		},
		DirExists: func(p string) bool { st, err := os.Stat(p); return err == nil && st.IsDir() },
		WorktreeInfo: func(ws windowstate.WindowState) (cleanup.Facts, cleanup.PRInfo, string) {
			repoDir := cwdRoot
			if filepath.Base(filepath.Dir(ws.WorktreeDir)) == ".worktrees" {
				repoDir = filepath.Dir(filepath.Dir(ws.WorktreeDir))
			}
			slug := tui.TLRepoSlug(repoDir)
			facts := cleanup.WorktreeFacts(repoDir, slug, ws.WorktreeDir, ws.Branch)
			var pr cleanup.PRInfo
			if facts.PR == cleanup.PROpen {
				pr = cleanup.LookupPR(slug, ws.Branch)
			}
			return facts, pr, repoDir
		},
		BranchPR: func(branch string) cleanup.PRInfo {
			if cwdRoot == "" {
				return cleanup.PRInfo{State: cleanup.PRUnknown}
			}
			return cleanup.LookupPR(tui.TLRepoSlug(cwdRoot), branch)
		},
		CloseWindow: tmux.KillWindow,
		Reclaim:     cleanup.Reclaim,
		LiveChildren: func(id, sessionID string) int {
			return countLiveChildren(reconcile.ListLiveWindows, id, sessionID)
		},
	}

	heuristicOnly := false
	d.CheckLastMsg = true
	d.LastMsg = lastMsgDeps{Text: readLastText, LLM: sweepCompleter()}
	d.HeuristicOnly = func() { heuristicOnly = true }

	rep = runSweep(d, session, selfID, opts)
	if heuristicOnly {
		rep.Notes = append(rep.Notes, heuristicOnlyNote)
	}
	printSweepReport(rep, opts.JSON)
	return nil
}

// sweepRunFunc is the seam for sweeping another project's session in a
// subprocess; tests stub it and must never reach sweeprun.Run.
var sweepRunFunc sweeprun.Func = sweeprun.Run

// sweepDelegation is the input to delegateSweep.
type sweepDelegation struct {
	Session       string
	OwnRuntimeDir string
	// IsChild is true inside a sweeprun subprocess, which never re-execs.
	IsChild bool
	Load    func() ([]fleet.Group, error)
	Run     sweeprun.Func
}

// isHubSession reports whether name is the hub or a hub view session, which
// are never sweep targets.
func isHubSession(name string) bool {
	return name == sweeprun.HubSession || strings.HasPrefix(name, tmux.ViewerSessionPrefix)
}

// sameDir compares two directories after resolving symlinks.
func sameDir(a, b string) bool {
	resolve := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return filepath.Clean(p)
	}
	return resolve(a) == resolve(b)
}

// delegateSweep sweeps d.Session through d.Run when its runtime dir differs
// from the caller's (delegated is true then and rep is the child's report).
// For the caller's own project it returns delegated=false and the caller
// sweeps in process. A sweeprun child never delegates: if its pinned runtime
// dir is not the target's, that is an error rather than another exec.
func delegateSweep(ctx context.Context, d sweepDelegation, opts SweepOptions) (rep sweepReport, delegated bool, err error) {
	if isHubSession(d.Session) {
		return rep, false, fmt.Errorf("cannot sweep %q: the hub is not a project session", d.Session)
	}
	groups, err := d.Load()
	if err != nil {
		return rep, false, fmt.Errorf("loading sessions: %w", err)
	}
	var g *fleet.Group
	remoteHost := ""
	for i := range groups {
		if groups[i].Session != d.Session {
			continue
		}
		if groups[i].Host != "" {
			remoteHost = groups[i].Host
			continue
		}
		g = &groups[i]
		break
	}
	if g == nil && remoteHost != "" {
		return rep, false, fmt.Errorf("%s runs on host %s; sweep only works on this machine's sessions", d.Session, remoteHost)
	}
	if g == nil || g.RuntimeDir == "" {
		return rep, false, fmt.Errorf("%q is not a known agentctl project session", d.Session)
	}
	if st, err := os.Stat(g.RuntimeDir); err != nil || !st.IsDir() {
		return rep, false, fmt.Errorf("%q has no runtime dir on this machine (%s)", d.Session, g.RuntimeDir)
	}
	if sameDir(g.RuntimeDir, d.OwnRuntimeDir) {
		return rep, false, nil
	}
	if d.IsChild {
		return rep, false, fmt.Errorf("sweep %s: pinned runtime dir %s is not the session's (%s)", d.Session, d.OwnRuntimeDir, g.RuntimeDir)
	}
	t := sweeprun.Target{Session: g.Session, RuntimeDir: g.RuntimeDir, ProjectDir: g.ProjectDir, IncludeBare: opts.IncludeBare}
	if err := t.Validate(); err != nil {
		return rep, false, err
	}
	rep, err = d.Run(ctx, t, opts.DryRun)
	if err != nil {
		return rep, false, err
	}
	return rep, true, nil
}

func printSweepReport(rep sweepReport, jsonOut bool) {
	if jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		enc.Encode(rep) //nolint:errcheck
		return
	}
	muted := cliMuted()
	verb := "Closed"
	if rep.DryRun {
		verb = "Would close"
	}
	if len(rep.Closed) > 0 {
		fmt.Println(cliHeaderStyle().Render(verb))
		sort.SliceStable(rep.Closed, func(i, j int) bool { return rep.Closed[i].WindowID < rep.Closed[j].WindowID })
		for _, r := range rep.Closed {
			line := fmt.Sprintf("  %s  %s", linkWindow(r.WindowID, r.Name), muted.Render("("+r.Detail+")"))
			if len(r.Errors) > 0 {
				line += "  FAILED: " + strings.Join(r.Errors, "; ")
			}
			fmt.Println(line)
		}
		fmt.Println()
	}
	if len(rep.Attention) > 0 {
		fmt.Println(cliHeaderStyle().Render("Needs attention"))
		t := table.New().
			Border(lipgloss.RoundedBorder()).
			BorderStyle(muted).
			Headers("NAME", "AGENT", "STATUS", "ACTION").
			StyleFunc(func(row, _ int) lipgloss.Style {
				if row == table.HeaderRow {
					return cliHeaderStyle()
				}
				return lipgloss.NewStyle()
			})
		for _, r := range rep.Attention {
			t.Row(linkWindow(r.WindowID, r.Name), r.Agent, r.Status, r.Detail)
		}
		fmt.Println(t.Render())
		fmt.Println()
	}
	if len(rep.Skipped) > 0 {
		names := make([]string, 0, len(rep.Skipped))
		for _, r := range rep.Skipped {
			names = append(names, r.Name+" ("+r.Status+")")
		}
		fmt.Println(muted.Render("Skipped: " + strings.Join(names, ", ")))
	}
	fmt.Printf("%s %d, need attention %d, in progress %d\n",
		strings.ToLower(verb), len(rep.Closed), len(rep.Attention), len(rep.InProgress))
	for _, n := range rep.Notes {
		fmt.Println(muted.Render(n))
	}
}
