package tui

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/blsmth/agentctl/internal/closedlog"
	"github.com/blsmth/agentctl/internal/tmux"
)

// The hub's Closed view (fleetClosedKey, or a click on the title row's
// Active | Closed selector): the list shows the most recently closed agent
// windows across all projects instead of the live sessions. They come from
// the closed ledger (internal/closedlog), read only while the view is up,
// through a Cache that re-reads on a file change. Closed rows never drive the
// live viewer; Enter (or the row menu's resume) relaunches the agent resuming
// its recorded session through the hidden `agentctl hub-resume` helper, run
// like hub-new-session.

// fleetClosedKey switches between the Active and Closed views.
const fleetClosedKey = "C"

// fleetClosedMoreKey extends the Closed view by fleetClosedPage rows.
const fleetClosedMoreKey = "m"

// fleetClosedWindow bounds the ledger read; the view shows a page at a time.
const fleetClosedWindow = 30 * 24 * time.Hour

// fleetClosedPage is how many closed rows the view shows, and how many each
// "show more" adds.
const fleetClosedPage = 10

// fleetClosedGlyph marks a closed row.
const fleetClosedGlyph = "✗"

// The title row's view selector: "Active | Closed".
const (
	fleetViewActive = "Active"
	fleetViewClosed = "Closed"
	fleetViewSep    = " | "
)

// Seams so tests never read the real ledger or spawn agentctl.
var (
	fleetClosedLoad = func(c *closedlog.Cache, since time.Time) ([]closedlog.Record, error) {
		return c.Load(since)
	}
	fleetResumeRun = runHubResumeHelper
	fleetStat      = os.Stat
)

// fleetClosedLoadedMsg carries a ledger read.
type fleetClosedLoadedMsg struct {
	recs []closedlog.Record
	err  error
}

// activeSelection is the Active view's selection, kept while the Closed view
// is up so switching back lands on the same row.
type activeSelection struct {
	session, windowID, schedule string
	isHeader                    bool
}

// closedLoadCmd reads the ledger in the background; nil in the Active view,
// so a hub that never shows the Closed view never touches the ledger.
func (m FleetModel) closedLoadCmd() tea.Cmd {
	if !m.showClosed || m.closedCache == nil {
		return nil
	}
	c := m.closedCache
	since := fleetNow().Add(-fleetClosedWindow)
	return func() tea.Msg {
		recs, err := fleetClosedLoad(c, since)
		return fleetClosedLoadedMsg{recs: recs, err: err}
	}
}

// applyClosedLoaded stores a ledger read (newest first) and re-lays out the list.
func (m *FleetModel) applyClosedLoaded(msg fleetClosedLoadedMsg) {
	if !m.showClosed {
		return // switched back meanwhile
	}
	if msg.err != nil {
		m.jumpErr = "closed agents: " + msg.err.Error()
		return
	}
	recs := slices.Clone(msg.recs)
	slices.SortStableFunc(recs, func(a, b closedlog.Record) int { return b.ClosedAt.Compare(a.ClosedAt) })
	m.closed = recs
	m.closedLoaded = true
	m.searchReset()
	m.relayout()
}

// toggleClosed is fleetClosedKey: flip between the Active and Closed views.
func (m *FleetModel) toggleClosed() tea.Cmd {
	return m.setClosedView(!m.showClosed)
}

// setClosedView switches the list to the Closed (true) or Active (false) view.
// Leaving Active remembers its selection; returning restores it.
func (m *FleetModel) setClosedView(closed bool) tea.Cmd {
	if m.showClosed == closed {
		return nil
	}
	m.jumpErr = ""
	m.clearInfo()
	m.cancelNew()
	m.closeMenu()
	if closed {
		m.activeSel = &activeSelection{session: m.selSession, windowID: m.selWindowID, schedule: m.selSchedule, isHeader: m.selIsHeader}
		m.showClosed = true
		m.closedLimit = fleetClosedPage
		m.selClosed, m.selSchedule = "", ""
	} else {
		m.showClosed = false
		m.closed, m.closedLoaded = nil, false
		m.selClosed = ""
		if s := m.activeSel; s != nil {
			m.selSession, m.selWindowID, m.selSchedule, m.selIsHeader = s.session, s.windowID, s.schedule, s.isHeader
		}
		m.activeSel = nil
	}
	m.searchReset()
	m.relayout()
	return tea.Batch(m.saveViewCmd(), m.closedLoadCmd(), m.maybeShowCmd())
}

// closedMore is fleetClosedMoreKey (or ⏎ / a click on the "show more" line):
// extend the Closed view by one page, leaving the cursor on the first new row.
func (m *FleetModel) closedMore() {
	if !m.showClosed {
		return
	}
	first := m.closedShown()
	m.closedLimit += fleetClosedPage
	m.rebuildLines()
	for i, l := range m.lines {
		if l.kind == fleetLineClosed && l.closedIdx == first {
			m.splitPane.SetListContent(m.splitPane.listContent, len(m.lines))
			m.splitPane.SetCursor(i)
			m.syncSelectionFromCursor()
			m.ensureCursorVisible()
			return
		}
	}
	m.resolveSelection()
}

// closedShown is how many closed rows the view currently lists.
func (m FleetModel) closedShown() int {
	return min(len(m.closedMatches()), max(m.closedLimit, fleetClosedPage))
}

// closedMatches is the closed records the search keeps (all without one).
func (m FleetModel) closedMatches() []closedlog.Record {
	if !m.searching() {
		return m.closed
	}
	var recs []closedlog.Record
	for _, r := range m.closed {
		if m.searchClosed(r) {
			recs = append(recs, r)
		}
	}
	return recs
}

// closedViewLines is the Closed view's list: the newest closed records, flat,
// then a "show more" line while some are left.
func (m FleetModel) closedViewLines() []fleetLine {
	if !m.closedLoaded {
		return []fleetLine{{kind: fleetLineClosedLabel, label: "loading closed sessions…"}}
	}
	recs := m.closedMatches()
	if len(recs) == 0 {
		if m.searching() {
			return nil // rebuildLines adds the "no matches" line
		}
		return []fleetLine{{kind: fleetLineClosedLabel, label: "no closed sessions"}}
	}
	n := min(len(recs), max(m.closedLimit, fleetClosedPage))
	lines := make([]fleetLine, 0, n+1)
	for i, r := range recs[:n] {
		lines = append(lines, fleetLine{kind: fleetLineClosed, closed: r, closedIdx: i})
	}
	if n < len(recs) {
		lines = append(lines, fleetLine{kind: fleetLineClosedMore, label: fmt.Sprintf("show %d more", min(fleetClosedPage, len(recs)-n))})
	}
	return lines
}

// selectedClosed is the selected closed row's record, or nil.
func (m *FleetModel) selectedClosed() *closedlog.Record {
	idx := m.splitPane.Cursor()
	if idx < 0 || idx >= len(m.lines) || m.lines[idx].kind != fleetLineClosed {
		return nil
	}
	r := m.lines[idx].closed
	return &r
}

// selectedClosedMore reports whether the cursor is on the "show more" line.
func (m *FleetModel) selectedClosedMore() bool {
	idx := m.splitPane.Cursor()
	return idx >= 0 && idx < len(m.lines) && m.lines[idx].kind == fleetLineClosedMore
}

// resolveClosedSelection is resolveSelection in the Closed view: keep the
// selected record, else the first closed row.
func (m *FleetModel) resolveClosedSelection() {
	pick := func(i int) {
		m.splitPane.SetCursor(i)
		m.syncSelectionFromCursor()
		m.ensureCursorVisible()
	}
	if m.selClosed != "" {
		for i, l := range m.lines {
			if l.kind == fleetLineClosed && l.closed.Key() == m.selClosed {
				pick(i)
				return
			}
		}
	}
	for i, l := range m.lines {
		if l.selectable() {
			pick(i)
			return
		}
	}
	m.selClosed = ""
}

// renderClosedLabel renders a non-selectable Closed view line.
func renderClosedLabel(l fleetLine, cw int) string {
	return fleetFitLine("  "+fleetDimStyle.Render(l.label), false, cw)
}

// renderClosedMore renders the "show more" line.
func renderClosedMore(l fleetLine, selected bool, cw int) string {
	return fleetFitLine("  "+fleetDimStyle.Render("↳ "+l.label+" ⏎"), selected, cw)
}

// closedPRLabel is "#123" for a PR URL ending in its number, else "PR".
func closedPRLabel(url string) string {
	if url == "" {
		return ""
	}
	if i := strings.LastIndex(url, "/"); i >= 0 && i+1 < len(url) {
		if n := url[i+1:]; strings.Trim(n, "0123456789") == "" {
			return "#" + n
		}
	}
	return "PR"
}

// renderClosedRow renders a closed row: dimmed glyph, title, the project
// (dim), the PR, and "closed 2h ago" right-aligned.
func renderClosedRow(r closedlog.Record, selected bool, cw int) string {
	cursor := "  "
	if selected {
		cursor = cursorActiveStyle.Render("▸") + " "
	}
	prefix := fleetProjectBar(r.Project()) + cursor + fleetDimStyle.Render(fleetClosedGlyph+" ")
	right := "closed " + closedlog.Ago(fleetNow(), r.ClosedAt)
	if pr := closedPRLabel(r.PRURL); pr != "" {
		right = pr + "  " + right
	}
	inner := cw - fleetSidebarRightGutter
	avail := inner - lipgloss.Width(prefix) - lipgloss.Width(right) - 2
	project := r.Project()
	if pw := min(lipgloss.Width(project), 16); avail-pw-2 >= 8 {
		project = "  " + truncateToWidth(project, pw)
	} else {
		project = ""
	}
	title := ""
	if room := avail - lipgloss.Width(project); room > 0 {
		title = truncateToWidth(r.Title(), room)
	}
	body := prefix + title + fleetDimStyle.Render(project)
	gap := inner - lipgloss.Width(body) - lipgloss.Width(right)
	if gap < 1 {
		return fleetFitLine(body, selected, cw)
	}
	return fleetFitLine(body+strings.Repeat(" ", gap)+fleetDimStyle.Render(right), selected, cw)
}

// closedMenuItems is the row menu for a closed row.
func closedMenuItems(r closedlog.Record) []fleetMenuItem {
	items := []fleetMenuItem{{"resume", "enter"}}
	if r.PRURL != "" {
		items = append(items, fleetMenuItem{"open PR", "p"})
	}
	return items
}

// resumeCheck reports why r cannot be resumed, or nil.
func resumeCheck(r closedlog.Record) error { return r.ResumeCheck(fleetStat) }

// resumeClosed is Enter on a closed row: relaunch its agent resuming the
// recorded session in the project's tmux session, or say why it cannot.
func (m *FleetModel) resumeClosed(r closedlog.Record) tea.Cmd {
	if err := resumeCheck(r); err != nil {
		m.jumpErr = "cannot resume: " + err.Error()
		return nil
	}
	m.jumpErr = ""
	m.setProgress("resuming " + r.Title() + " in " + r.Project() + "…")
	session := r.Session
	if session == "" {
		session = tmux.SessionNameForProjectRoot(r.ProjectDir)
	}
	return func() tea.Msg {
		out, err := fleetResumeRun(r, closedlog.ResumeEnv(r.ProjectDir, os.Environ()))
		if err != nil {
			return fleetLaunchedMsg{session: session, err: fmt.Errorf("resume %s: %w", r.Title(), err)}
		}
		return fleetLaunchedMsg{session: session, windowID: parseLaunchWindowID(out)}
	}
}

// runHubResumeHelper runs `agentctl hub-resume <project> ...` with cwd = the
// project, like the new-session helper.
func runHubResumeHelper(r closedlog.Record, env []string) (string, error) {
	return runAgentctlHelper(r.ProjectDir, env, closedlog.ResumeArgs(r)...)
}
