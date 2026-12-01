package tui

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/pidfile"
	"github.com/blsmth/agentctl/internal/reaper"
	"github.com/blsmth/agentctl/internal/tmux"
)

// The project panel: a right click on a project header opens a small panel
// anchored at the click, drawn like the "+ open" dropdown (fleet_panel.go).
// It offers the header's project actions, one per line: new (arms the
// shell | cron | agent selector), sweep, detach (detach every client attached
// to the project session; its agents keep running) and kill (end the session
// and every process in it, after an inline y/n confirm whose default is no).
// The hub's own session is never a target.

const (
	// fleetPPPanelW is the panel's preferred width including its border.
	fleetPPPanelW = 42
	// fleetPPMonitorPID is the pidfile name of a project's monitor.
	fleetPPMonitorPID = "monitor.pid"
)

// fleetPPAction is what a project panel item does.
type fleetPPAction int

const (
	ppActNew fleetPPAction = iota
	ppActSweep
	ppActDetach
	ppActKill
	ppActKillYes // confirm step: kill
	ppActKillNo  // confirm step: back out
)

// fleetPPItem is one line of the panel: a label, a dim note right-aligned
// beside it and the action it runs.
type fleetPPItem struct {
	label, note string
	act         fleetPPAction
}

// fleetProjPanel is the open project panel. It targets its group by session
// name, so a reload that moves the header never retargets it.
type fleetProjPanel struct {
	session string
	// anchorX/headerY: the click column and the clicked header's screen row.
	anchorX, headerY int
	// hl is the highlighted item; confirm marks the kill confirmation step.
	hl      int
	confirm bool
	fleetPanelAnim
}

// Footer hints while the panel is open.
var (
	fleetPPHints        = []fleetHint{{"↑↓", "pick"}, {"⏎", "run"}, {"esc", "close"}}
	fleetPPConfirmHints = []fleetHint{{"y", "kill"}, {"n", "cancel"}}
)

// Seams so tests never touch tmux, pidfiles or processes.
var (
	projectServerPID   = reaper.ServerPID
	projectStopMonitor = func(runtimeDir string) { pidfile.Kill(runtimeDir, fleetPPMonitorPID) }
	projectSaveRestore = tmux.SaveRestoreIn
	projectKillSession = tmux.KillProjectSession
	projectReap        = reaper.ReapOrphansUnderServer
	projectDetach      = tmux.DetachSessionClients
)

// ppDropTickMsg is one frame of the panel's slide-in; gen guards against
// ticks of an earlier open.
type ppDropTickMsg struct{ gen int }

// ppDropTick schedules a frame; a seam so tests drive ticks by message.
var ppDropTick = func(gen int) tea.Cmd {
	return tea.Tick(fleetNsSlideEvery, func(time.Time) tea.Msg { return ppDropTickMsg{gen: gen} })
}

// fleetProjDetachedMsg reports a detach: n clients were attached.
type fleetProjDetachedMsg struct {
	project string
	n       int
	err     error
}

// fleetProjKilledMsg reports a project kill.
type fleetProjKilledMsg struct {
	project string
	err     error
}

// projectCanDetach reports whether the hub may detach g's clients.
func projectCanDetach(g fleet.Group) bool {
	return g.Session != "" && g.Session != tmux.HubSessionName && !tmux.IsAnyViewerSession(g.Session)
}

// projectCanKill reports whether the hub may kill g's session: an agentctl
// project session (the sweep target rules: a plain session name and an
// absolute .agentctl runtime dir) that is not the hub or a viewer.
func projectCanKill(g fleet.Group) bool {
	return projectCanDetach(g) && groupCanSweep(g)
}

// groupAgentCount is how many agent (non-shell) windows g has.
func groupAgentCount(g fleet.Group) int {
	n := 0
	for _, r := range g.Rows {
		if !r.Shell {
			n++
		}
	}
	return n
}

// killProject stops g's monitor, saves its restore state, kills its session
// and reaps the agent processes left behind, like `agentctl quit` does for
// the current project. The server PID is captured before the kill: once the
// session is gone it can no longer be resolved. The reap is scoped to g's
// settings dir and spares anything under a live pane, so other projects on
// the same tmux server and the hub are untouched.
func killProject(g fleet.Group) error {
	if !projectCanKill(g) {
		return errors.New("not a project session")
	}
	// Stop the monitor first so it cannot observe the dying session and
	// overwrite state.json with zero agents (see relaunch-prep).
	projectStopMonitor(g.RuntimeDir)
	projectSaveRestore(g.Session, g.RuntimeDir)
	serverPID := projectServerPID(g.Session)
	if err := projectKillSession(g.Session); err != nil {
		return err
	}
	projectReap(serverPID, filepath.Join(g.RuntimeDir, "settings"))
	return nil
}

func fleetKillProjectCmd(g fleet.Group, project string) tea.Cmd {
	return func() tea.Msg {
		return fleetProjKilledMsg{project: project, err: killProject(g)}
	}
}

func fleetDetachProjectCmd(g fleet.Group, project string) tea.Cmd {
	return func() tea.Msg {
		n, err := projectDetach(g.Session)
		return fleetProjDetachedMsg{project: project, n: n, err: err}
	}
}

// ── State ────────────────────────────────────────────────────────────────────

func (m FleetModel) projPanelOpen() bool { return m.projPanel != nil }

// projPanelGroup is the panel's group, or nil once it is gone.
func (m *FleetModel) projPanelGroup() *fleet.Group {
	if m.projPanel == nil {
		return nil
	}
	return m.groupForSession(m.projPanel.session)
}

// headerLineOf is the line index of session's header, or -1.
func (m FleetModel) headerLineOf(session string) int {
	for i, l := range m.lines {
		if l.kind == fleetLineHeader && l.group.Session == session {
			return i
		}
	}
	return -1
}

// openProjPanel opens the panel for the header at line idx, anchored at the
// click column x. Every other inline state closes first.
func (m *FleetModel) openProjPanel(idx, x int) tea.Cmd {
	m.closeMenu()
	m.cancelRename()
	m.cancelClose()
	m.cancelNew()
	m.cancelNewSession()
	m.cancelSweep()
	m.closeProjPanel()
	if idx < 0 || idx >= len(m.lines) || m.lines[idx].kind != fleetLineHeader {
		return nil
	}
	m.selectLine(idx)
	g := m.groupForSession(m.lines[idx].group.Session)
	if g == nil || len(m.projItems(*g, false)) == 0 {
		return nil
	}
	y, ok := m.lineScreenY(idx)
	if !ok {
		y = m.fleetListTop()
	}
	m.projPanel = &fleetProjPanel{session: g.Session, anchorX: x, headerY: y}
	m.ppAnimGen++
	m.projPanel.startSlide()
	return ppDropTick(m.ppAnimGen)
}

// closeProjPanel closes the panel (instantly); late slide ticks go stale.
func (m *FleetModel) closeProjPanel() {
	if m.projPanel != nil {
		m.ppAnimGen++
	}
	m.projPanel = nil
}

// validateProjPanel closes the panel when its group is gone (after a reload,
// a kill or a detach that ended the session).
func (m *FleetModel) validateProjPanel() {
	if m.projPanel == nil {
		return
	}
	if g := m.projPanelGroup(); g == nil || m.headerLineOf(g.Session) < 0 {
		m.closeProjPanel()
		return
	}
	if n := len(m.projItemsNow()); m.projPanel.hl >= n {
		m.projPanel.hl = max(n-1, 0)
	}
}

// applyProjPanelTick advances the slide-in; stale ticks are ignored.
func (m *FleetModel) applyProjPanelTick(msg ppDropTickMsg) tea.Cmd {
	p := m.projPanel
	if p == nil || msg.gen != m.ppAnimGen || !p.advanceSlide() {
		return nil
	}
	return ppDropTick(msg.gen)
}

// projItems lists the panel's items for g: the item list, or the kill
// confirmation's no / yes when confirm is set.
func (m FleetModel) projItems(g fleet.Group, confirm bool) []fleetPPItem {
	if confirm {
		// Bottom-aligned when drawn: "no" lands on the row "kill" was on,
		// so a double click on kill never confirms it.
		return []fleetPPItem{{label: "yes, kill", act: ppActKillYes}, {label: "no", act: ppActKillNo}}
	}
	var items []fleetPPItem
	if groupCanLaunch(g) {
		items = append(items, fleetPPItem{label: "new", note: "shell | cron | agent", act: ppActNew})
	}
	if groupCanSweep(g) {
		note := "nothing done"
		if n := groupSweepable(g); n > 0 {
			note = fmt.Sprintf("%d done", n)
		}
		items = append(items, fleetPPItem{label: fleetSweepLabel, note: note, act: ppActSweep})
	}
	if projectCanDetach(g) {
		items = append(items, fleetPPItem{label: "detach", note: "agents keep running", act: ppActDetach})
	}
	if projectCanKill(g) {
		items = append(items, fleetPPItem{label: "kill", note: "ends every agent", act: ppActKill})
	}
	return items
}

// projItemsNow is projItems for the open panel ("" when it has no group).
func (m *FleetModel) projItemsNow() []fleetPPItem {
	g := m.projPanelGroup()
	if g == nil {
		return nil
	}
	return m.projItems(*g, m.projPanel.confirm)
}

// projPanelHints are the footer hints while the panel is open.
func (m FleetModel) projPanelHints() []fleetHint {
	if m.projPanel.confirm {
		return fleetPPConfirmHints
	}
	return fleetPPHints
}

// ── Actions ──────────────────────────────────────────────────────────────────

// runProjItem runs the panel item act. Every item but kill (which only
// switches to its confirmation) closes the panel.
func (m *FleetModel) runProjItem(act fleetPPAction) tea.Cmd {
	g := m.projPanelGroup()
	if g == nil {
		m.closeProjPanel()
		return nil
	}
	switch act {
	case ppActKill:
		m.projPanel.confirm, m.projPanel.hl = true, 1 // default: no
		return nil
	case ppActKillNo:
		m.projPanel.confirm = false
		m.projPanel.hl = len(m.projItems(*g, false)) - 1 // back on kill
		return nil
	}
	gv, project := *g, m.projectLabel(g.Session)
	idx := m.headerLineOf(g.Session)
	m.closeProjPanel()
	switch act {
	case ppActNew:
		m.selectLine(idx)
		m.armNew(idx)
	case ppActSweep:
		m.selectLine(idx)
		return m.startSweep(idx)
	case ppActDetach:
		m.jumpErr = ""
		m.setProgress("detaching " + project + "…")
		return fleetDetachProjectCmd(gv, project)
	case ppActKillYes:
		if !projectCanKill(gv) {
			m.jumpErr = "cannot kill " + project
			return nil
		}
		m.jumpErr = ""
		m.setProgress("killing " + project + "…")
		return fleetKillProjectCmd(gv, project)
	}
	return nil
}

// applyProjDetached reports a detach and reloads.
func (m *FleetModel) applyProjDetached(msg fleetProjDetachedMsg) tea.Cmd {
	m.clearInfo()
	switch {
	case msg.err != nil:
		m.jumpErr = "detach " + msg.project + ": " + msg.err.Error()
	case msg.n == 0:
		m.setSuccess("nothing attached to " + msg.project)
	default:
		m.setSuccess(fmt.Sprintf("detached %d client%s from %s (agents keep running)", msg.n, plural(msg.n), msg.project))
	}
	return fleetLoadCmd()
}

// applyProjKilled reports a kill and reloads; the group drops out then.
func (m *FleetModel) applyProjKilled(msg fleetProjKilledMsg) tea.Cmd {
	m.clearInfo()
	if msg.err != nil {
		m.jumpErr = "kill " + msg.project + ": " + msg.err.Error()
	} else {
		m.setSuccess("killed " + msg.project)
	}
	return fleetLoadCmd()
}

// handleProjPanelKey owns every key while the panel is open.
func (m *FleetModel) handleProjPanelKey(key string) tea.Cmd {
	p := m.projPanel
	items := m.projItemsNow()
	if len(items) == 0 {
		m.closeProjPanel()
		return nil
	}
	switch key {
	case "up", "k":
		p.hl = max(p.hl-1, 0)
	case "down", "j":
		p.hl = min(p.hl+1, len(items)-1)
	case "enter", " ", "space":
		return m.runProjItem(items[min(p.hl, len(items)-1)].act)
	case "y", "Y":
		if p.confirm {
			return m.runProjItem(ppActKillYes)
		}
	case "n", "N":
		if p.confirm {
			return m.runProjItem(ppActKillNo)
		}
	case "esc":
		if p.confirm {
			return m.runProjItem(ppActKillNo)
		}
		m.closeProjPanel()
	case "q":
		m.closeProjPanel()
	case "ctrl+c":
		m.quitting = true
		return tea.Quit
	}
	return nil
}

// ── Layout and drawing ──────────────────────────────────────────────────────

// ppRow is one inner row of the panel: rendered text and the item it shows
// (-1 for the title, the kill question and filler rows).
type ppRow struct {
	text string
	item int
}

// ppWantRows is how many inner rows the panel wants: the project name and
// one per item. The kill confirmation keeps that height.
func (m FleetModel) ppWantRows() int {
	g := m.groupForSession(m.projPanel.session)
	if g == nil {
		return 0
	}
	return 1 + len(m.projItems(*g, false))
}

// projPanelRows lays out the panel's inner rows in at most maxRows rows of
// width iw. Items: the project name, then the items; when they do not fit
// the name goes, then the items scroll so the highlighted one shows. Kill
// confirmation: "kill <project>?", a dim tally of what ends, blank filler
// and the answers bottom-aligned, "no" last (on the row "kill" was on).
func (m FleetModel) projPanelRows(iw, maxRows int) []ppRow {
	p := m.projPanel
	g := m.groupForSession(p.session)
	if g == nil || maxRows <= 0 {
		return nil
	}
	items := m.projItems(*g, p.confirm)
	project := m.projectLabel(g.Session)
	if p.confirm {
		return ppConfirmRows(*g, project, items, p.hl, iw, min(m.ppWantRows(), maxRows))
	}
	var rows []ppRow
	if 1+len(items) <= maxRows {
		rows = append(rows, ppRow{fleetDimStyle.Render(padToWidth(truncateToWidth(project, iw), iw)), -1})
	}
	room := maxRows - len(rows)
	first := 0
	if len(items) > room {
		first = max(min(p.hl-room+1, len(items)-room), 0)
	}
	for i := first; i < len(items) && i < first+room; i++ {
		rows = append(rows, ppRow{ppItemRow(items[i], iw, i == p.hl), i})
	}
	return rows
}

// ppConfirmRows lays out the kill confirmation in exactly h rows (fewer
// only below the two answers).
func ppConfirmRows(g fleet.Group, project string, answers []fleetPPItem, hl, iw, h int) []ppRow {
	var rows []ppRow
	if h >= len(answers)+1 {
		rows = append(rows, ppRow{fleetErrStyle.Render(padToWidth(ppKillQuestion(project, iw), iw)), -1})
	}
	if h >= len(answers)+2 {
		rows = append(rows, ppRow{fleetDimStyle.Render(padToWidth(truncateToWidth(ppKillTally(g), iw), iw)), -1})
	}
	for len(rows) < h-len(answers) {
		rows = append(rows, ppRow{strings.Repeat(" ", iw), -1})
	}
	if h < len(answers) {
		// No room for both: the highlighted answer alone (y/n still work).
		i := min(max(hl, 0), len(answers)-1)
		return append(rows, ppRow{ppItemRow(answers[i], iw, true), i})
	}
	for i, a := range answers {
		rows = append(rows, ppRow{ppItemRow(a, iw, i == hl), i})
	}
	return rows
}

// ppKillQuestion is "kill <project>?" in iw columns: the name is truncated,
// the question mark always stays.
func ppKillQuestion(project string, iw int) string {
	const pre, post = "kill ", "?"
	room := iw - lipgloss.Width(pre) - lipgloss.Width(post)
	if room < 1 {
		return truncateToWidth(pre+project+post, iw)
	}
	return pre + truncateToWidth(project, room) + post
}

// ppKillTally says what a kill ends: "ends 3 agents · 2 working, 1 blocked"
// (zero states left out), "ends 1 agent", or "no agents running".
func ppKillTally(g fleet.Group) string {
	n := groupAgentCount(g)
	if n == 0 {
		return "no agents running"
	}
	out := fmt.Sprintf("ends %d agent%s", n, plural(n))
	c := groupStateCounts(g, 1, 1)
	var parts []string
	for _, st := range []struct {
		n    int
		name string
	}{{c.working, "working"}, {c.blocked, "blocked"}, {c.attention, "need attention"}, {c.done, "done"}, {c.idle, "idle"}} {
		if st.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", st.n, st.name))
		}
	}
	if len(parts) > 0 {
		out += " · " + strings.Join(parts, ", ")
	}
	return out
}

// ppItemRow renders one item: the label, and its note right-aligned when it
// fits (dropped on narrow panels). Kill and its yes keep their red when
// highlighted.
func ppItemRow(it fleetPPItem, iw int, hl bool) string {
	danger := it.act == ppActKill || it.act == ppActKillYes
	label := truncateToWidth(it.label, iw)
	text := label
	if it.note != "" {
		if gap := iw - lipgloss.Width(label) - lipgloss.Width(it.note); gap >= 2 {
			text = label + strings.Repeat(" ", gap) + it.note
		}
	}
	text = padToWidth(text, iw)
	if hl {
		if danger {
			return fleetErrStyle.Reverse(true).Render(text)
		}
		return fleetBlockedStyle.Reverse(true).Render(text)
	}
	st := lipgloss.NewStyle()
	if danger {
		st = fleetErrStyle
	}
	if text == padToWidth(label, iw) {
		return st.Render(text)
	}
	return st.Render(label) + fleetDimStyle.Render(text[len(label):])
}

// ppLayout is the placed panel: its full rectangle (before the slide-in
// clips it) and its inner rows.
type ppLayout struct {
	rect fleetPanelRect
	rows []ppRow
}

// projPanelLayout places the panel: below the clicked header at the click
// column, clamped to the content width; above the header when it fits only
// there. When it fits on neither side it shrinks to the larger side (the
// rows drop the title and scroll), so it never covers its own header while
// a side has room for the border and one row.
func (m FleetModel) projPanelLayout() ppLayout {
	p := m.projPanel
	cw := m.contentWidth()
	w := fleetPanelWidth(cw, fleetPPPanelW)
	x := max(min(p.anchorX, cw-w), 0)
	top := fleetNsPanelTop
	bottom := m.fleetListTop() + m.fleetListRows() // first row past the list
	full := m.ppWantRows() + 2
	below := bottom - (p.headerY + 1)
	above := p.headerY - top
	y, h := p.headerY+1, full
	switch {
	case full <= below:
	case full <= above:
		y = p.headerY - full
	case below >= above && below >= 3:
		h = below
	case above >= 3:
		y, h = top, above
	default:
		y, h = top, max(min(full, bottom-top), 3)
	}
	iw := max(w-fleetNsChrome, 1)
	rows := m.projPanelRows(iw, h-2)
	return ppLayout{rect: fleetPanelRect{x: x, y: y, w: w, h: len(rows) + 2}, rows: rows}
}

// lines renders the whole panel, border included.
func (l ppLayout) lines() []string {
	texts := make([]string, len(l.rows))
	for i, r := range l.rows {
		texts[i] = r.text
	}
	return fleetPanelBox(texts)
}

// projPanelRect is the panel's visible rectangle: the slide-in clips its
// height.
func (m FleetModel) projPanelRect() fleetPanelRect {
	r := m.projPanelLayout().rect
	r.h = m.projPanel.slideRows(r.h)
	return r
}

// withProjPanel draws the panel over the rendered hub.
func (m FleetModel) withProjPanel(out string) string {
	if !m.projPanelOpen() || m.groupForSession(m.projPanel.session) == nil {
		return out
	}
	l := m.projPanelLayout()
	r := l.rect
	r.h = m.projPanel.slideRows(r.h)
	return m.withPanel(out, l.lines(), r)
}

// projItemAt maps a screen cell to the panel item drawn there, or -1.
func (m FleetModel) projItemAt(x, y int) int {
	if !m.projPanelOpen() || m.groupForSession(m.projPanel.session) == nil {
		return -1
	}
	l := m.projPanelLayout()
	r := l.rect
	r.h = m.projPanel.slideRows(r.h)
	if !r.contains(x, y) {
		return -1
	}
	i := y - r.y - 1 // top border
	if i < 0 || i >= len(l.rows) {
		return -1
	}
	return l.rows[i].item
}

// clickProjPanel handles a click while the panel is open. A left click on an
// item runs it; any other click inside does nothing; a click outside closes
// the panel and is swallowed.
func (m *FleetModel) clickProjPanel(x, y int, left bool) tea.Cmd {
	if m.groupForSession(m.projPanel.session) == nil {
		m.closeProjPanel()
		return nil
	}
	if !m.projPanelRect().contains(x, y) {
		m.closeProjPanel()
		return nil
	}
	if !left {
		return nil
	}
	if i := m.projItemAt(x, y); i >= 0 {
		m.projPanel.hl = i
		return m.runProjItem(m.projItemsNow()[i].act)
	}
	return nil
}

// hoverProjPanel highlights the item under the pointer.
func (m *FleetModel) hoverProjPanel(x, y int) {
	if i := m.projItemAt(x, y); i >= 0 {
		m.projPanel.hl = i
	}
}
