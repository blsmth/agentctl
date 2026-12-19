package tui

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/blsmth/agentctl/internal/fleet"
)

// fleetClickAction is what a mouse click on the hub should do. Clicks only
// select (the live pane follows the selection). The only side effects are the
// explicit "+ new" / "sweep" / "✕" buttons, the double-click row menu and the
// right-click rename.
type fleetClickAction int

const (
	fleetClickIgnore      fleetClickAction = iota // nothing happens
	fleetClickSelect                              // move the cursor only, like j/k
	fleetClickNew                                 // header's "+ new" button: arm the shell | cron | agent selector
	fleetClickNewShell                            // armed selector's "shell": open a shell window
	fleetClickNewAgent                            // armed selector's "agent": open the harness step
	fleetClickNewHarness                          // second step: launch the clicked harness
	fleetClickNewCron                             // armed selector's "cron": new schedule in the project
	fleetClickClose                               // row's "✕" button: arm / confirm close
	fleetClickMenu                                // double click on a row: open the context menu
	fleetClickProjPanel                           // right click on a project header: open the project panel
	fleetClickRename                              // right click on a renamable row: open the rename editor
	fleetClickFold                                // header's project name: fold / unfold the group
	fleetClickCollapse                            // a parent row's ▾/▸ marker: collapse / expand its sub-agents
	fleetClickNewSched                            // a "+ new schedule" line: open the new-schedule form
	fleetClickTabSessions                         // header's Sessions tab
	fleetClickTabSched                            // header's Schedules tab
	fleetClickTabArts                             // header's Artifacts tab
	fleetClickTabClosed                           // header's Closed tab
	fleetClickDeleteArt                           // an artifact row's "✕": arm / confirm delete
	fleetClickOpenArt                             // an artifact row: open it in the browser
	fleetClickCount                               // a header's count slot: toggle that state filter
	fleetClickClosedMore                          // a Closed tab's "show more" line
	fleetClickResume                              // a closed row's "⏎ resume" button
)

// fleetListTop returns the screen row where the list (or sidebar) begins: the
// number of rows the header renders. Derived from the rendered header rather
// than hardcoded so style changes cannot skew click targets.
func (m FleetModel) fleetListTop() int {
	return strings.Count(m.renderHeader(m.contentWidth()), "\n")
}

// fleetListRows is the number of screen rows the list area spans.
func (m FleetModel) fleetListRows() int {
	return m.visibleLines()
}

// clickable reports whether the hub is showing real list data (not a
// loading/error/empty state).
func (m FleetModel) clickable() bool {
	_, isStatus := m.renderStatusOrEmpty()
	return !isStatus && len(m.lines) > 0
}

// lineAt maps a screen coordinate to a line index in m.lines. ok is false when
// the point is outside the list area, or the hub is in a loading/error/empty
// state. A returned idx may be a divider line.
func (m FleetModel) lineAt(x, y int) (idx int, ok bool) {
	idx, _, ok = m.lineAtSub(x, y)
	return idx, ok
}

// lineAtSub is lineAt that also reports which screen row of the line was hit:
// 0 for a line's own row, 1.. for a selected row's detail lines.
func (m FleetModel) lineAtSub(x, y int) (idx, sub int, ok bool) {
	if !m.clickable() || x < 0 {
		return -1, 0, false
	}
	row := y - m.fleetListTop()
	if row < 0 || row >= m.fleetListRows() {
		return -1, 0, false
	}
	cw := m.listColWidth()
	for i := m.scrollOffset; i < len(m.lines); i++ {
		h := m.lineHeight(i, cw)
		if row < h {
			return i, row, true
		}
		row -= h
	}
	return -1, 0, false
}

// listColWidth is the width of the list column lines are rendered at.
func (m FleetModel) listColWidth() int {
	return m.contentWidth()
}

// onNewButton reports whether column x hits group g's "+ new" button as
// drawn under the pointer (with one column of slack either side).
func (m FleetModel) onNewButton(g fleet.Group, x int) bool {
	span := m.headerNewSpan(g, m.listColWidth())
	return span[1] > 0 && x >= span[0]-1 && x < span[1]+1
}

// selectorSpans returns the [start,end) columns of group g's armed selector
// labels as drawn (shell, cron, agent left to right; agent is rightmost). The "|" separators belong to none; cron is the zero span
// when the header was too narrow to show it.
func (m FleetModel) selectorSpans(g fleet.Group) (shell, agent, cron [2]int) {
	spans := m.pointerHeaderSpans(g, m.listColWidth())
	end := m.listColWidth() - fleetSidebarRightGutter
	sep := lipgloss.Width(fleetSelSep)
	agent = [2]int{end - lipgloss.Width(fleetAgentLabel), end}
	end = agent[0] - sep
	if spans.cron {
		cron = [2]int{end - lipgloss.Width(fleetCronLabel), end}
		end = cron[0] - sep
	}
	shell = [2]int{end - lipgloss.Width(fleetShellLabel), end}
	return shell, agent, cron
}

// onSelector reports which choice of g's armed selector column x hits: the
// outer edges get one column of slack, the inner separator's spaces go to the
// adjacent label and the "|" itself hits nothing.
func (m FleetModel) onSelector(g fleet.Group, x int) fleetHoverRegion {
	shell, agent, cron := m.selectorSpans(g)
	switch {
	case x >= shell[0]-1 && x < shell[1]+1:
		return fleetHoverNewShell
	case x >= agent[0]-1 && x < agent[1]+1:
		return fleetHoverNewAgent
	case cron[1] > 0 && x >= cron[0]-1 && x < cron[1]+1:
		return fleetHoverNewCron
	}
	return fleetHoverNone
}

// harnessAt returns the index (into harnessChoices) of the harness label of
// g's armed second step at column x, or -1. Labels get one column of slack
// either side, so the separators belong to the neighbour.
func (m FleetModel) harnessAt(g fleet.Group, x int) int {
	spans := m.pointerHeaderSpans(g, m.listColWidth()).harness
	for i, sp := range spans {
		if sp[1] > 0 && x >= sp[0]-1 && x < sp[1]+1 {
			return i
		}
	}
	return -1
}

// onCloseButton reports whether column x hits a row's right-aligned "✕"
// (with slack that includes the gutter).
func (m FleetModel) onCloseButton(x int) bool {
	w := m.listColWidth()
	return x >= w-fleetSidebarRightGutter-lipgloss.Width(fleetCloseLabel)-2 && x < w
}

// clickDecision resolves a left click at (x, y) to a target line and action.
// idx is -1 when the click is ignored.
func (m FleetModel) clickDecision(x, y int) (idx int, action fleetClickAction) {
	return m.buttonDecision(x, y, tea.MouseLeft)
}

// buttonDecision resolves a click with the given button. Right click on a row
// that has sub-agents toggles its collapse (anywhere but its ✕, and except on a
// renamable row's title text, which renames), on a project header it opens the
// project panel, on any other renamable row it opens the rename editor, and on
// a row that cannot be renamed it does nothing. The context menu belongs to the
// double click (see doubleClickRow). Left click on a header's "+ new" or a
// row's "✕" triggers that button, anything else on a line just selects it.
func (m FleetModel) buttonDecision(x, y int, button tea.MouseButton) (idx int, action fleetClickAction) {
	idx, sub, ok := m.lineAtSub(x, y)
	if !ok {
		return -1, fleetClickIgnore
	}
	l := m.lines[idx]
	switch button {
	case tea.MouseRight:
		if l.kind == fleetLineRow && m.lineCollapsible(idx) && !(sub == 0 && m.onCloseButton(x)) {
			if sub == 0 && m.rowCanRenameAt(idx) && m.onRowTitle(idx, x) {
				return idx, fleetClickRename
			}
			return idx, fleetClickCollapse
		}
		if l.kind == fleetLineSchedHead {
			return idx, fleetClickCollapse
		}
		if l.kind == fleetLineHeader {
			return idx, fleetClickProjPanel
		}
		if (l.kind == fleetLineRow || l.kind == fleetLineRemoteRow) && sub == 0 && m.onCloseButton(x) {
			return idx, fleetClickIgnore // the ✕ is a left-click button only
		}
		if m.rowCanRenameAt(idx) {
			return idx, fleetClickRename
		}
		return idx, fleetClickIgnore
	case tea.MouseLeft:
	default:
		return -1, fleetClickIgnore
	}
	switch l.kind {
	case fleetLineHeader:
		if groupCanLaunch(l.group) {
			if m.newArmedFor(l.group) && m.newHarness {
				if m.harnessAt(l.group, x) >= 0 {
					return idx, fleetClickNewHarness
				}
			} else if m.newArmedFor(l.group) {
				switch m.onSelector(l.group, x) {
				case fleetHoverNewShell:
					return idx, fleetClickNewShell
				case fleetHoverNewAgent:
					return idx, fleetClickNewAgent
				case fleetHoverNewCron:
					return idx, fleetClickNewCron
				}
			} else if m.onNewButton(l.group, x) {
				return idx, fleetClickNew
			}
		}
		if _, ok := m.headerCountAt(l.group, x); ok {
			return idx, fleetClickCount
		}
		switch m.onHeaderTab(l.group, x) {
		case fleetHoverTabSessions:
			return idx, fleetClickTabSessions
		case fleetHoverTabSched:
			return idx, fleetClickTabSched
		case fleetHoverTabArts:
			return idx, fleetClickTabArts
		case fleetHoverTabClosed:
			return idx, fleetClickTabClosed
		}
		if m.onHeaderName(l.group, x) {
			return idx, fleetClickFold
		}
		return idx, fleetClickSelect
	case fleetLineRow:
		if sub == 0 && m.onCloseButton(x) { // detail lines have no ✕
			return idx, fleetClickClose
		}
		if sub == 0 && m.onCollapseMarker(idx, x) {
			return idx, fleetClickCollapse
		}
		return idx, fleetClickSelect
	case fleetLineRemoteRow:
		if !l.selectable() {
			return idx, fleetClickIgnore
		}
		if sub == 0 && m.onCloseButton(x) {
			return idx, fleetClickClose
		}
		return idx, fleetClickSelect
	case fleetLineSchedule:
		if l.schedNew {
			return idx, fleetClickNewSched
		}
		return idx, fleetClickSelect
	case fleetLineClosed:
		if sub == 0 && m.onClosedButton(idx, x) {
			return idx, fleetClickResume
		}
		return idx, fleetClickSelect
	case fleetLinePlaceholder:
		return idx, fleetClickSelect
	case fleetLineClosedMore:
		return idx, fleetClickClosedMore
	case fleetLineArtifact:
		if sub == 0 && m.onCloseButton(x) {
			return idx, fleetClickDeleteArt
		}
		return idx, fleetClickOpenArt
	case fleetLineSchedHead:
		// The whole header is the collapse toggle.
		return idx, fleetClickCollapse
	}
	return idx, fleetClickIgnore
}

// selectLine moves the cursor to idx with the same bookkeeping as moveCursor.
func (m *FleetModel) selectLine(idx int) {
	m.pendingFocus = nil // a manual selection beats a pending launch focus
	m.focusOnShow = ""
	m.wheelHold = false
	m.splitPane.SetListContent(m.splitPane.listContent, len(m.lines))
	m.splitPane.SetCursor(idx)
	m.syncSelectionFromCursor()
	m.ensureCursorVisible()
}

func (m FleetModel) handleClick(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	var searchCmd tea.Cmd
	if m.searchEditing() {
		if msg.Y == m.footerMessageY() {
			return m, nil // a click on the input itself keeps it open
		}
		// Any other click commits the query, then acts as usual.
		searchCmd = m.commitSearch()
	} else if msg.Button == tea.MouseLeft && m.onSearchLine(msg.Y) && !m.menuOpen {
		return m, m.openSearch()
	}
	next, cmd := m.handleClickBody(msg)
	return next, tea.Batch(searchCmd, cmd)
}

func (m FleetModel) handleClickBody(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	if line, ok := m.helpLineAt(msg.Y); ok && msg.Button == tea.MouseLeft {
		return m.clickHelp(msg.X, line)
	}
	if msg.Button == tea.MouseLeft && m.menuOpen && !m.menuHelp && msg.Y == m.footerMessageY() {
		return m.clickMenu(msg.X)
	}
	if m.newSessionOpen() {
		if cmd, in := m.clickNewSession(msg.X, msg.Y, msg.Button == tea.MouseLeft); in {
			return m, cmd
		}
		m.cancelNewSession() // any other click dismisses the dropdown
		if msg.Button == tea.MouseLeft && m.onOpenButton(msg.X, msg.Y) {
			return m, nil // the button toggles it
		}
	}
	if m.renameOpen() {
		if idx, sub, ok := m.lineAtSub(msg.X, msg.Y); ok && sub == 0 && m.renamingRow(m.lines[idx].row) && m.onRowTitle(idx, msg.X) {
			return m, nil // a click on the editor itself keeps it open
		}
		m.cancelRename() // any other click cancels the rename
	}
	if msg.Button == tea.MouseLeft && m.onServeBadge(msg.X, msg.Y) {
		m.closeMenu()
		m.cancelNew()
		return m, m.toggleServe()
	}
	if msg.Button == tea.MouseLeft && m.onOpenButton(msg.X, msg.Y) {
		m.closeMenu()
		m.cancelNew()
		return m, m.openNewSession()
	}
	if msg.Button == tea.MouseLeft && !m.menuOpen {
		if cmd, ok := m.emptyClick(msg.X, msg.Y); ok {
			return m, cmd
		}
	}
	if msg.Button == tea.MouseLeft && m.onActivityButton(msg.X, msg.Y) {
		m.closeMenu()
		m.cancelNew()
		return m, m.toggleActivity()
	}
	if msg.Button == tea.MouseLeft {
		if f, ok := m.titleCountAt(msg.X, msg.Y); ok {
			m.closeMenu()
			m.cancelNew()
			m.cancelSweep()
			return m, m.toggleStateFilter(f)
		}
	}
	if msg.Button == tea.MouseLeft && m.onSortTag(msg.X, msg.Y) {
		m.closeMenu()
		m.cancelNew()
		return m, m.toggleSort()
	}
	idx, action := m.buttonDecision(msg.X, msg.Y, msg.Button)
	if msg.Button == tea.MouseLeft {
		if m.doubleClickRow(msg.X, msg.Y, idx, action) {
			action = fleetClickMenu
		}
	}
	if action != fleetClickNewShell && action != fleetClickNewAgent && action != fleetClickNewCron && action != fleetClickNewHarness {
		m.cancelNew() // any other click dismisses the selector
	}
	m.cancelSweep() // any click cancels an armed sweep
	switch action {
	case fleetClickSelect:
		m.closeMenu()
		m.selectLine(idx)
		show := m.maybeShowCmd()
		return m, show
	case fleetClickNewSched:
		m.closeMenu()
		m.selectLine(idx)
		return m, m.openSchedForm(schedFormNew, nil, m.lines[idx].schedDir)
	case fleetClickNew:
		m.closeMenu()
		m.selectLine(idx)
		m.armNew(idx)
		return m, nil
	case fleetClickNewShell:
		m.closeMenu()
		m.cancelNew()
		return m, m.shellForGroup(m.groupForSession(m.lines[idx].group.Session))
	case fleetClickNewAgent:
		m.closeMenu()
		m.openHarnessStep()
		return m, nil
	case fleetClickNewHarness:
		m.closeMenu()
		g := m.groupForSession(m.lines[idx].group.Session)
		cmd := m.pickHarness(g, m.harnessAt(m.lines[idx].group, msg.X))
		return m, cmd
	case fleetClickNewCron:
		m.closeMenu()
		return m, m.cronForGroup(m.groupForSession(m.lines[idx].group.Session))
	case fleetClickClose:
		m.closeMenu()
		if l := m.lines[idx]; l.kind == fleetLineRemoteRow {
			if rc := m.remoteConfirm; rc != nil && rc.selSession == l.row.Session && rc.selWindow == l.row.WindowID {
				cmd, _ := m.remoteConfirmKey("y") // second click on the armed ✕
				return m, cmd
			}
			m.selectLine(idx)
			_, _ = m.remoteKey("x")
			show := m.maybeShowCmd()
			return m, show
		}
		if m.confirmingRow(m.lines[idx].row) {
			return m, m.confirmClose() // second click on the armed ✕
		}
		m.selectLine(idx)
		m.startClose(idx)
		show := m.maybeShowCmd()
		return m, show
	case fleetClickTabSessions, fleetClickTabSched, fleetClickTabArts, fleetClickTabClosed:
		m.closeMenu()
		m.selectLine(idx)
		g, t, ok := m.tabGroupOfLine(idx)
		if !ok {
			return m, nil
		}
		k := tabKindSessions
		switch action {
		case fleetClickTabSched:
			k = tabKindSched
		case fleetClickTabArts:
			k = tabKindArtifacts
		case fleetClickTabClosed:
			k = tabKindClosed
		}
		return m, m.switchTab(g, t, k, false)
	case fleetClickClosedMore:
		m.closeMenu()
		m.selectLine(idx)
		m.closedMore()
		return m, nil
	case fleetClickResume:
		m.closeMenu()
		m.selectLine(idx)
		return m, m.resumeClosed(m.lines[idx].closed)
	case fleetClickDeleteArt:
		m.closeMenu()
		if m.artDeleteArmedFor(m.lines[idx].art) {
			return m, m.confirmArtDelete() // second click on the armed ✕
		}
		m.selectLine(idx)
		m.startArtDelete(m.lines[idx].art.ID)
		return m, nil
	case fleetClickOpenArt:
		m.closeMenu()
		m.cancelArtDelete()
		m.selectLine(idx)
		return m, m.openArtifactTab(m.lines[idx].art)
	case fleetClickCount:
		m.closeMenu()
		f, _ := m.headerCountAt(m.lines[idx].group, msg.X)
		return m, m.toggleStateFilter(f)
	case fleetClickFold:
		m.closeMenu()
		m.selectLine(idx)
		return m, m.toggleFoldAt(idx)
	case fleetClickCollapse:
		m.closeMenu()
		m.selectLine(idx)
		return m, m.toggleCollapseAt(idx)
	case fleetClickRename:
		blink := m.openRename(idx)
		return m, tea.Batch(blink, m.maybeShowCmd())
	case fleetClickMenu:
		m.openMenu(idx)
		show := m.maybeShowCmd()
		return m, show
	case fleetClickProjPanel:
		open := m.openProjPanel(idx, msg.X)
		return m, tea.Batch(open, m.maybeShowCmd())
	}
	m.closeMenu()
	return m, nil
}

// fleetDoubleClickWindow is the longest gap between two left clicks on a row
// that counts as a double click.
const fleetDoubleClickWindow = 400 * time.Millisecond

// fleetLastClick is the previous left click on a menu row, keyed by the row's
// identity rather than its line index so a reorder between clicks does not
// matter.
type fleetLastClick struct {
	key string
	at  time.Time
}

// rowClickKey is a stable identity for a line that has a context menu: the
// window for agent and remote rows, the closed record for a closed row and the
// job in its block for a schedule row. "" means the line has no menu.
func (m FleetModel) rowClickKey(idx int) string {
	if idx < 0 || idx >= len(m.lines) {
		return ""
	}
	l := m.lines[idx]
	switch l.kind {
	case fleetLineRow:
		return "row\x00" + l.row.Session + "\x00" + l.row.WindowID
	case fleetLineRemoteRow:
		if !l.selectable() {
			return ""
		}
		return "remote\x00" + l.row.Session + "\x00" + l.row.WindowID
	case fleetLineClosed:
		c := l.closed
		return "closed\x00" + c.Session + "\x00" + c.WindowID + "\x00" + c.ClosedAt.Format(time.RFC3339Nano)
	case fleetLineSchedule:
		if l.schedNew {
			return ""
		}
		return "sched\x00" + l.schedBlock + "\x00" + l.sched.Name
	}
	return ""
}

// doubleClickRow records a left click and reports whether it completes a
// double click on a row that has a context menu. Only a plain select counts,
// so the ✕, the collapse marker, the resume button and headers never start or
// finish one. A completed double click consumes the record.
func (m *FleetModel) doubleClickRow(x, y, idx int, action fleetClickAction) bool {
	prev := m.lastClick
	m.lastClick = nil
	if action != fleetClickSelect {
		return false
	}
	_, sub, ok := m.lineAtSub(x, y)
	key := m.rowClickKey(idx)
	if !ok || key == "" {
		return false
	}
	now := fleetNow()
	// The first click selects the row, which can move it up the list by the
	// previous selection's detail lines, so the second click may land on one of
	// the row's own detail lines instead of its first line.
	if prev != nil && prev.key == key && now.Sub(prev.at) <= fleetDoubleClickWindow {
		return true
	}
	if sub != 0 {
		return false
	}
	m.lastClick = &fleetLastClick{key: key, at: now}
	return false
}

// clickMenu handles a left click on the footer's context-menu line.
func (m FleetModel) clickMenu(x int) (tea.Model, tea.Cmd) {
	items := m.fleetMenuItems(m.menuLine)
	_, spans := menuItemSpans(items)
	for i, sp := range spans {
		if x >= sp[0] && x < sp[1] {
			return m, m.runMenuKey(items[i].key)
		}
	}
	m.closeMenu()
	return m, nil
}

// fleetHoverRegion is which part of a line the pointer is over.
type fleetHoverRegion int

const (
	fleetHoverNone        fleetHoverRegion = iota
	fleetHoverBody                         // a row's body (not its ✕)
	fleetHoverClose                        // a row's ✕ button
	fleetHoverNew                          // a group header's "+ new" button
	fleetHoverNewShell                     // armed selector's "shell"
	fleetHoverNewAgent                     // armed selector's "agent"
	fleetHoverNewCron                      // armed selector's "cron"
	fleetHoverFold                         // a group header's fold marker and project name
	fleetHoverHeader                       // a group header outside its buttons
	fleetHoverCollapse                     // a parent row's ▾/▸ collapse marker
	fleetHoverTabSessions                  // a group header's Sessions tab
	fleetHoverTabSched                     // a group header's Schedules tab
	fleetHoverTabArts                      // a group header's Artifacts tab
	fleetHoverTabClosed                    // a group header's Closed tab
	fleetHoverArtClose                     // an artifact row's ✕ button
	fleetHoverArt                          // an artifact row
	fleetHoverClosed                       // a closed row outside its resume button
	fleetHoverClosedBtn                    // a closed row's resume button
)

// fleetHover is the hover target: a line index plus the region on it. The zero
// value (region none) hovers nothing.
type fleetHover struct {
	line int
	reg  fleetHoverRegion
}

// region returns the hovered region of line i (none when another line is hovered).
func (h fleetHover) region(i int) fleetHoverRegion {
	if h.reg != fleetHoverNone && h.line == i {
		return h.reg
	}
	return fleetHoverNone
}

// hoverAt resolves the hover target under (x, y) with the same hit-testing as
// clicks, so hover and click can never disagree.
func (m FleetModel) hoverAt(x, y int) fleetHover {
	idx, sub, ok := m.lineAtSub(x, y)
	if !ok {
		return fleetHover{}
	}
	l := m.lines[idx]
	switch l.kind {
	case fleetLineHeader:
		if groupCanLaunch(l.group) {
			if m.newArmedFor(l.group) {
				if r := m.onSelector(l.group, x); r != fleetHoverNone {
					return fleetHover{line: idx, reg: r}
				}
			} else if m.onNewButton(l.group, x) {
				return fleetHover{line: idx, reg: fleetHoverNew}
			}
		}
		if r := m.onHeaderTab(l.group, x); r != fleetHoverNone {
			return fleetHover{line: idx, reg: r}
		}
		if m.onHeaderName(l.group, x) {
			return fleetHover{line: idx, reg: fleetHoverFold}
		}
		// Anywhere else on the header still counts as hovering it: the
		// header then shows its "+ new" button.
		return fleetHover{line: idx, reg: fleetHoverHeader}
	case fleetLineRow:
		if sub != 0 { // detail lines: no hover effect
			break
		}
		if m.onCloseButton(x) {
			return fleetHover{line: idx, reg: fleetHoverClose}
		}
		if m.onCollapseMarker(idx, x) {
			return fleetHover{line: idx, reg: fleetHoverCollapse}
		}
		return fleetHover{line: idx, reg: fleetHoverBody}
	case fleetLineArtifact:
		if sub == 0 && m.onCloseButton(x) {
			return fleetHover{line: idx, reg: fleetHoverArtClose}
		}
		return fleetHover{line: idx, reg: fleetHoverArt}
	case fleetLineClosed:
		if sub == 0 && m.closedButtonAt(idx, x) {
			return fleetHover{line: idx, reg: fleetHoverClosedBtn}
		}
		return fleetHover{line: idx, reg: fleetHoverClosed}
	}
	return fleetHover{}
}

// handleMotion tracks the pointer. All-motion reporting floods events, so a
// move that lands on the same target changes nothing and returns a nil cmd.
func (m FleetModel) handleMotion(msg tea.MouseMotionMsg) (tea.Model, tea.Cmd) {
	m.hoverX, m.hoverY, m.hasPointer = msg.X, msg.Y, true
	if m.projPanelOpen() {
		// The panel owns the pointer: it highlights the item under it and
		// the list beneath shows no hover.
		m.hoverProjPanel(msg.X, msg.Y)
		if m.hover != (fleetHover{}) {
			m.hover = fleetHover{}
			m.hideCard()
		}
		return m, nil
	}
	prev := m.hover
	m.hover = m.hoverAt(msg.X, msg.Y)
	if m.hover == prev {
		return m, nil
	}
	m.hideCard()
	if m.hover.reg == fleetHoverBody {
		return m, fleetCardTickCmd(m.hoverGen, m.hover)
	}
	return m, nil
}

// refreshHover recomputes the hover from the last pointer position, after
// the content under it moved (reload, scroll). Clears it without a pointer.
func (m *FleetModel) refreshHover() {
	if !m.hasPointer {
		m.hover = fleetHover{}
		m.hideCard()
		return
	}
	m.hover = m.hoverAt(m.hoverX, m.hoverY)
	// The card survives a reload only while its row is still under the pointer.
	if r, idx, ok := m.rowForCard(m.card); m.card != nil && (!ok || m.hover.reg != fleetHoverBody || m.hover.line != idx || r.WindowID == "") {
		m.hideCard()
	}
}

// onHeaderName reports whether column x hits group g's fold marker or project
// name on its header (the fold toggle), never overlapping the "+ new" button.
func (m FleetModel) onHeaderName(g fleet.Group, x int) bool {
	span := m.headerNameSpan(g, m.listColWidth())
	return x >= span[0] && x < span[1]
}

// onHeaderTab reports which of group g's header tabs column x hits (one
// column of slack either side of each label).
func (m FleetModel) onHeaderTab(g fleet.Group, x int) fleetHoverRegion {
	spans := m.pointerHeaderSpans(g, m.listColWidth())
	switch {
	case spans.tabSessions[1] > 0 && x >= spans.tabSessions[0]-1 && x < spans.tabSessions[1]+1:
		return fleetHoverTabSessions
	case spans.tabSched[1] > 0 && x >= spans.tabSched[0]-1 && x < spans.tabSched[1]+1:
		return fleetHoverTabSched
	case spans.tabArts[1] > 0 && x >= spans.tabArts[0]-1 && x < spans.tabArts[1]+1:
		return fleetHoverTabArts
	case spans.tabClosed[1] > 0 && x >= spans.tabClosed[0]-1 && x < spans.tabClosed[1]+1:
		return fleetHoverTabClosed
	}
	return fleetHoverNone
}
