package tui

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/blsmth/agentctl/internal/closedlog"
	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/theme"
	"github.com/blsmth/agentctl/internal/tmux"
)

// The Closed tab: a project group with closed sessions in the last 30 days
// gets a "Closed N" header tab (after Sessions, Schedules and Artifacts, see
// fleet_schedgroup.go) that lists that project's closed agent windows, newest
// first, a page at a time. They come from the closed ledger
// (internal/closedlog), read in the background through a Cache that re-reads
// on a file change, never on the render path. A record belongs to a group the
// way a job does: its ProjectDir (else WorkDir) is the group's project dir or
// below it, longest match first; records of a project with no group are not
// listed. Closed rows never drive the live viewer; Enter, a click on its "⏎ resume" button (or the row menu's
// resume) relaunches the agent resuming its recorded session through the
// hidden `agentctl hub-resume` helper, run like hub-new-session. The tab is
// never persisted.

// fleetClosedKey jumps the cursor's project to its Closed tab, or back to
// Sessions when it is already there.
const fleetClosedKey = "C"

// fleetClosedMoreKey extends the Closed tab by fleetClosedPage rows.
const fleetClosedMoreKey = "m"

// fleetClosedWindow bounds the ledger read; the tab shows a page at a time.
const fleetClosedWindow = 30 * 24 * time.Hour

// fleetClosedPage is how many closed rows a tab shows, and how many each
// "show more" adds.
const fleetClosedPage = 10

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

// closedLoadCmd reads the ledger in the background (the Cache re-reads only
// when the files change).
func (m FleetModel) closedLoadCmd() tea.Cmd {
	if m.closedCache == nil {
		return nil
	}
	c := m.closedCache
	since := fleetNow().Add(-fleetClosedWindow)
	return func() tea.Msg {
		recs, err := fleetClosedLoad(c, since)
		return fleetClosedLoadedMsg{recs: recs, err: err}
	}
}

// applyClosedLoaded stores a ledger read (newest first) and re-lays out the
// list when it changed. A load error shows once in the footer, not per tick.
func (m *FleetModel) applyClosedLoaded(msg fleetClosedLoadedMsg) {
	if msg.err != nil {
		text := "closed agents: " + msg.err.Error()
		if m.closedErr != text {
			m.closedErr = text
			m.jumpErr = text
		} else {
			m.noRedraw()
		}
		return
	}
	m.closedErr = ""
	recs := slices.Clone(msg.recs)
	slices.SortStableFunc(recs, func(a, b closedlog.Record) int { return b.ClosedAt.Compare(a.ClosedAt) })
	if m.closedLoaded && slices.EqualFunc(recs, m.closed, func(a, b closedlog.Record) bool { return a.Key() == b.Key() && a.PRURL == b.PRURL && a.Done == b.Done }) {
		m.noRedraw()
		return
	}
	m.closed = recs
	m.closedLoaded = true
	m.searchReset()
	m.relayout()
}

// placeClosed assigns the closed records to the groups that host a block
// (keys, see schedGroupKeys), newest first. A record's project is its
// ProjectDir, else its WorkDir.
func (m *FleetModel) placeClosed(keys map[int]string) map[int][]closedlog.Record {
	if len(m.closed) == 0 {
		return nil
	}
	if m.schedDirs == nil {
		m.schedDirs = newFleetDirCache()
	}
	out := make(map[int][]closedlog.Record)
	for _, r := range m.closed {
		dir := r.ProjectDir
		if dir == "" {
			dir = r.WorkDir
		}
		if dir == "" {
			continue
		}
		dir = m.schedDirs.resolve(dir)
		best, bestLen := -1, -1
		for i := range m.groups {
			key, ok := keys[i]
			if ok && pathWithin(dir, key) && len(key) > bestLen {
				best, bestLen = i, len(key)
			}
		}
		if best >= 0 {
			out[best] = append(out[best], r)
		}
	}
	return out
}

// closedMoreKey is the selection key of a Closed tab's "show more" line,
// distinct from any record key.
func closedMoreKey(l fleetLine) string { return "\x00more:" + l.schedBlock }

// closedLineKey is the selection key of a closed row or "show more" line.
func closedLineKey(l fleetLine) string {
	if l.kind == fleetLineClosedMore {
		return closedMoreKey(l)
	}
	return l.closed.Key()
}

// closedLimitOf is how many closed rows the project's tab lists.
func (m FleetModel) closedLimitOf(key string) int {
	return max(m.closedLimits[key], fleetClosedPage)
}

// closedMore is fleetClosedMoreKey (or ⏎ / a click on the "show more" line):
// extend the cursor's project's Closed tab by one page, leaving the cursor on
// the first new row.
func (m *FleetModel) closedMore() {
	g, t, ok := m.tabGroupOfLine(m.splitPane.Cursor())
	if !ok || t.tab != tabKindClosed {
		return
	}
	first := min(len(m.closedMatches(m.closedOf(g))), m.closedLimitOf(t.key))
	if m.closedLimits == nil {
		m.closedLimits = make(map[string]int)
	}
	m.closedLimits[t.key] = m.closedLimitOf(t.key) + fleetClosedPage
	m.rebuildLines()
	for i, l := range m.lines {
		if l.kind == fleetLineClosed && l.group.Session == g.Session && l.closedIdx == first {
			m.splitPane.SetListContent(m.splitPane.listContent, len(m.lines))
			m.splitPane.SetCursor(i)
			m.syncSelectionFromCursor()
			m.ensureCursorVisible()
			return
		}
	}
	m.resolveSelection()
}

// closedOf is g's closed records.
func (m *FleetModel) closedOf(g fleet.Group) []closedlog.Record {
	for i, gg := range m.groups {
		if gg.Session == g.Session {
			return m.placeClosed(m.schedGroupKeys())[i]
		}
	}
	return nil
}

// closedMatches is the records the search keeps (all without one).
func (m FleetModel) closedMatches(recs []closedlog.Record) []closedlog.Record {
	if !m.searching() {
		return recs
	}
	var out []closedlog.Record
	for _, r := range recs {
		if m.searchClosed(r) {
			out = append(out, r)
		}
	}
	return out
}

// closedGroupLines is group g's Closed tab body: its newest closed records,
// then a "show more" line while some are left.
func (m *FleetModel) closedGroupLines(g fleet.Group, key string, all []closedlog.Record) []fleetLine {
	recs := m.closedMatches(all)
	if len(recs) == 0 {
		return nil
	}
	n := min(len(recs), m.closedLimitOf(key))
	lines := make([]fleetLine, 0, n+1)
	prW := closedPRWidth(recs[:n])
	for i, r := range recs[:n] {
		lines = append(lines, fleetLine{kind: fleetLineClosed, group: g, schedBlock: key, closed: r, closedIdx: i, prW: prW})
	}
	if n < len(recs) {
		left := len(recs) - n
		next := min(fleetClosedPage, left)
		label := fmt.Sprintf("show %d more", next)
		if left != next {
			label += fmt.Sprintf(" (%d left)", left)
		}
		lines = append(lines, fleetLine{kind: fleetLineClosedMore, group: g, schedBlock: key, label: label})
	}
	return lines
}

// toggleClosedTab is fleetClosedKey: jump the cursor's project to its Closed
// tab, or back to Sessions when it is already there.
func (m *FleetModel) toggleClosedTab() tea.Cmd {
	idx := m.splitPane.Cursor()
	g, t, ok := m.tabGroupOfLine(idx)
	if !ok || !t.has(tabKindClosed) {
		m.jumpErr = ""
		m.setSuccess("no closed sessions in this project in the last 30 days")
		return nil
	}
	k := tabKindClosed
	if t.tab == tabKindClosed {
		k = tabKindSessions
	}
	return m.switchTab(g, t, k, m.lines[idx].kind != fleetLineHeader)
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

// renderClosedMore renders the "show more" line.
func renderClosedMore(l fleetLine, selected bool, cw int) string {
	cursor := "  "
	if selected {
		cursor = cursorActiveStyle.Render("▸") + " "
	}
	return fleetFitLine(fleetProjectBar(l.group.Project)+cursor+fleetDimStyle.Render("↳ "+l.label+" · "+fleetClosedMoreKey), selected, cw)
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

// closedAge is the row's 3-column age: "now", "4m", "11h", "2d".
func closedAge(now, at time.Time) string {
	d := now.Sub(at)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + "m"
	case d < 24*time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + "h"
	}
	return strconv.Itoa(int(d/(24*time.Hour))) + "d"
}

// closedGlyph is a dim ✓ for a finished session, ○ for any other.
func closedGlyph(r closedlog.Record) string {
	if r.Done {
		return "✓"
	}
	return "○"
}

// Closed row columns.
const (
	fleetClosedAgeW      = 3
	fleetClosedTitleLeft = 12 // the PR column goes when the title would get less
)

// closedPRWidth is the width of a tab's PR column, from the rows shown (so
// every row lines up).
func closedPRWidth(recs []closedlog.Record) int {
	w := 0
	for _, r := range recs {
		w = max(w, lipgloss.Width(closedPRLabel(r.PRURL)))
	}
	return w
}

// Resume button labels, widest first.
const (
	closedBtnResume   = "⏎ resume"
	closedBtnResuming = "resuming"
	closedBtnCompact  = "⏎"
)

// closedBtnGap is the blank run between the button and the columns after it.
const closedBtnGap = 2

// closedCantResume is the footer hint label of a row that cannot be resumed;
// renderHint draws it dim.
const closedCantResume = "can't resume"

// closedBtnState is what a closed row's resume button needs to draw: show is
// whether the row is selected or hovered and its record resumable, hover
// whether the pointer is on the button itself.
type closedBtnState struct {
	show, hover, resuming bool
}

// closedButtonState is the button state of line i. A record that cannot be
// resumed gets no button.
func (m FleetModel) closedButtonState(i int, selected bool) closedBtnState {
	r := m.lines[i].closed
	reg := m.hover.region(i)
	st := closedBtnState{
		show:     selected || reg == fleetHoverClosed || reg == fleetHoverClosedBtn,
		hover:    reg == fleetHoverClosedBtn,
		resuming: m.resuming[r.Key()],
	}
	if st.show && !st.resuming && resumeCheck(r) != nil {
		st.show = false
	}
	return st
}

// closedRowPrefix is a closed row's left part: bars, cursor and state glyph.
func closedRowPrefix(l fleetLine, selected bool) string {
	cursor := "  "
	if selected {
		cursor = cursorActiveStyle.Render("▸") + " "
	}
	return fleetProjectBar(l.group.Project) + cursor + fleetDimStyle.Render(closedGlyph(l.closed)+" ")
}

// closedLayout is a closed row's right side at list width cw. label is the
// button ("" when the row has none or it does not fit), tail the PR and age
// columns that stay where they always were, span the button's [start,end)
// columns and room the title's width. It degrades `⏎ resume  #PR age`,
// `⏎ resume  age`, `⏎  age`, `⏎` alone, the title keeping fleetClosedTitleLeft
// columns until the last step.
func closedLayout(l fleetLine, cw int, withBtn, resuming bool) (label, tail string, span [2]int, room int) {
	r := l.closed
	inner := cw - fleetSidebarRightGutter
	prefixW := lipgloss.Width(closedRowPrefix(l, false))
	age := fmt.Sprintf("%*s", fleetClosedAgeW, closedAge(fleetNow(), r.ClosedAt))
	withPR := age
	if l.prW > 0 {
		withPR = fmt.Sprintf("%*s", l.prW, closedPRLabel(r.PRURL)) + " " + age
	}
	if !withBtn {
		room = inner - prefixW - fleetClosedAgeW - 1
		if l.prW > 0 && room-l.prW-1 >= fleetClosedTitleLeft {
			return "", withPR, [2]int{}, room - l.prW - 1
		}
		return "", age, [2]int{}, room
	}
	full := closedBtnResume
	if resuming {
		full = closedBtnResuming
	}
	try := func(lab, t string) (int, bool) {
		room := inner - prefixW - 1 - lipgloss.Width(lab) - closedBtnGap - lipgloss.Width(t)
		return room, room >= fleetClosedTitleLeft
	}
	for _, c := range []struct{ lab, t string }{
		{full, withPR}, {full, age}, {closedBtnCompact, age},
	} {
		if room, ok := try(c.lab, c.t); ok {
			end := inner - lipgloss.Width(c.t) - closedBtnGap
			return c.lab, c.t, [2]int{end - lipgloss.Width(c.lab), end}, room
		}
	}
	if room = inner - prefixW - 1 - lipgloss.Width(closedBtnCompact); room >= 0 {
		return closedBtnCompact, "", [2]int{inner - lipgloss.Width(closedBtnCompact), inner}, room
	}
	return "", age, [2]int{}, max(inner-prefixW-fleetClosedAgeW-1, 0)
}

// closedButtonStyle styles the resume button: dim while a resume is in
// flight, accented under the pointer, plain text otherwise.
func closedButtonStyle(st closedBtnState) lipgloss.Style {
	switch {
	case st.resuming:
		return fleetDimStyle
	case st.hover:
		return fleetNewHoverStyle
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color(theme.Current().Text))
}

// renderClosedRow renders a closed row: dim state glyph, title, a right-aligned
// PR column and a right-aligned 3-column age. The PR column goes first on
// narrow panes, never the age. While a resumable row is selected or hovered a
// "⏎ resume" button sits two columns left of those columns (see closedLayout).
func renderClosedRow(l fleetLine, selected bool, cw int, btn closedBtnState) string {
	prefix := closedRowPrefix(l, selected)
	inner := cw - fleetSidebarRightGutter
	label, tail, span, room := closedLayout(l, cw, btn.show, btn.resuming)
	if nk := truncateToWidth(l.closed.Nick, min(fleetNickMaxW, room-2-fleetClosedTitleLeft)); nk != "" {
		prefix += fleetNickStyle.Render(nk) + "  "
		room -= lipgloss.Width(nk) + 2
	}
	body := prefix + fleetRecapIdleStyle.Render(truncateToWidth(l.closed.Title(), max(room, 0)))
	if label == "" {
		gap := inner - lipgloss.Width(body) - lipgloss.Width(tail)
		if gap < 1 {
			return fleetFitLine(body, selected, cw)
		}
		return fleetFitLine(body+strings.Repeat(" ", gap)+fleetDimStyle.Render(tail), selected, cw)
	}
	out := body + strings.Repeat(" ", max(span[0]-lipgloss.Width(body), 0)) + closedButtonStyle(btn).Render(label)
	if tail != "" {
		out += strings.Repeat(" ", closedBtnGap) + fleetDimStyle.Render(tail)
	}
	return fleetFitLine(out, selected, cw)
}

// onClosedButton reports whether column x hits closed line idx's resume
// button as drawn: its label plus one column each side. The button is only a
// target while the row is selected or hovered, i.e. while it is drawn.
func (m FleetModel) onClosedButton(idx, x int) bool {
	if idx != m.splitPane.Cursor() && m.hover.region(idx) == fleetHoverNone {
		return false
	}
	return m.closedButtonAt(idx, x)
}

// closedButtonAt is onClosedButton's geometry alone: the pointer being on a
// row is what makes its button visible, so hover uses this directly. A
// record that cannot be resumed has no button.
func (m FleetModel) closedButtonAt(idx, x int) bool {
	l := m.lines[idx]
	if !m.resuming[l.closed.Key()] && resumeCheck(l.closed) != nil {
		return false
	}
	_, _, span, _ := closedLayout(l, m.listColWidth(), true, m.resuming[l.closed.Key()])
	return span[1] > 0 && x >= span[0]-1 && x < span[1]+1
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
	key := r.Key()
	if m.resuming[key] {
		return nil // already on its way: a second click or ⏎ never launches twice
	}
	if err := resumeCheck(r); err != nil {
		m.jumpErr = "cannot resume: " + err.Error()
		return nil
	}
	m.jumpErr = ""
	m.setProgress("resuming " + r.Title() + " in " + r.Project() + "…")
	if m.resuming == nil {
		m.resuming = make(map[string]bool)
	}
	m.resuming[key] = true
	session := r.Session
	if session == "" {
		session = tmux.SessionNameForProjectRoot(r.ProjectDir)
	}
	return func() tea.Msg {
		out, err := fleetResumeRun(r, closedlog.ResumeEnv(r.ProjectDir, os.Environ()))
		if err != nil {
			return fleetLaunchedMsg{session: session, resumeKey: key, err: fmt.Errorf("resume %s: %w", r.Title(), err)}
		}
		return fleetLaunchedMsg{session: session, resumeKey: key, windowID: parseLaunchWindowID(out)}
	}
}

// runHubResumeHelper runs `agentctl hub-resume <project> ...` with cwd = the
// project, like the new-session helper.
func runHubResumeHelper(r closedlog.Record, env []string) (string, error) {
	return runAgentctlHelper(r.ProjectDir, env, closedlog.ResumeArgs(r)...)
}

// closedHints are the footer's hints on a closed row (or its "show more"
// line), in display order; closedHintDrop is the order a narrow footer drops
// them in.
func (m FleetModel) closedHints() []fleetHint {
	end := []fleetHint{{fleetClosedKey, "sessions"}, {"?", "more"}}
	if m.selectedClosedMore() {
		return append([]fleetHint{{"⏎", "show more"}, {fleetSearchKey, "search"}}, end...)
	}
	r := m.selectedClosed()
	if r == nil {
		return end
	}
	hints := []fleetHint{{"⏎", "resume"}}
	if resumeCheck(*r) != nil {
		hints[0].label = closedCantResume
	}
	if r.PRURL != "" {
		hints = append(hints, fleetHint{"p", "PR"})
	}
	return append(append(hints, fleetHint{fleetSearchKey, "search"}), end...)
}

// closedHintDrop is the keys a narrow footer drops first to last on a closed
// row; "? more" and ⏎ stay.
var closedHintDrop = []string{"p", fleetSearchKey, fleetClosedKey}
