package tui

import (
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// ── Transient info messages ──────────────────────────────────────────────────

// fleetInfoTTL is how long a success notice stays in the footer. The hub's
// poll tick (fleetPollInterval) clears it, so it lasts about this long.
const fleetInfoTTL = 4 * time.Second

// fleetInfoGlyph leads a success notice.
const fleetInfoGlyph = "✓ "

// setProgress shows an in-flight notice ("launching agent in x…"). It does
// not expire: the outcome replaces it.
func (m *FleetModel) setProgress(msg string) {
	m.infoMsg, m.infoOK, m.infoUntil = msg, false, time.Time{}
}

// setSuccess shows a finished notice that expires after fleetInfoTTL.
func (m *FleetModel) setSuccess(msg string) {
	m.infoMsg, m.infoOK, m.infoUntil = msg, true, fleetNow().Add(fleetInfoTTL)
}

// clearInfo drops any info notice.
func (m *FleetModel) clearInfo() {
	m.infoMsg, m.infoOK, m.infoUntil = "", false, time.Time{}
}

// expireInfo clears a success notice whose time is up; run on every poll tick.
func (m *FleetModel) expireInfo(now time.Time) {
	if m.infoOK && !now.Before(m.infoUntil) {
		m.clearInfo()
	}
}

// projectLabel names session's group by its project for notices, falling
// back to the tmux session name when the group or its project is unknown.
func (m *FleetModel) projectLabel(session string) string {
	if g := m.groupForSession(session); g != nil && g.Project != "" {
		return g.Project
	}
	return session
}

// ── Footer ───────────────────────────────────────────────────────────────────

// fleetHint is one footer hint: the key as shown and its label.
type fleetHint struct{ key, label string }

// fleetFooterHints are the footer's hints, most important first; the last one
// ("? more") is never dropped. fleetHelpItems lists everything else.
var fleetFooterHints = []fleetHint{
	{"j/k", "move"},
	{"⏎", "focus"},
	{"b", "blocked"},
	{"n", "new"},
	{fleetSweepKey, "sweep"},
	{"x", "close"},
	{"q", "leave"},
	{"?", "more"},
}

// fleetNewHints replace the footer while the shell | cron | agent selector is armed.
var fleetNewHints = []fleetHint{
	{"s", "shell"},
	{"a", "agent"},
	{fleetCronKey, "cron"},
	{"esc", "cancel"},
}

// fleetHarnessHints replace the footer on the selector's second step.
var fleetHarnessHints = []fleetHint{
	{"⏎", "launch"},
	{"←→", "choose"},
	{"1-3", "pick"},
	{"esc", "back"},
}

// harnessStepHints are fleetHarnessHints plus, when a harness failed
// preflight, a plain-text note (strikethrough alone is unreliable under
// NO_COLOR or some tmux setups).
func (m FleetModel) harnessStepHints() []fleetHint {
	var missing []string
	for _, n := range harnessChoices() {
		if !m.newHarnessOK[n] {
			missing = append(missing, n)
		}
	}
	if len(missing) == 0 {
		return fleetHarnessHints
	}
	out := append([]fleetHint(nil), fleetHarnessHints...)
	return append(out, fleetHint{"⚠", strings.Join(missing, ", ") + " not installed"})
}

const fleetHintSep = " · "

func renderHint(h fleetHint) string {
	if h.label == closedCantResume || strings.HasPrefix(h.label, fleetDisabledMark) {
		return fleetDimStyle.Render(h.key + " " + h.label)
	}
	return menuHintKeyStyle.Render(h.key) + " " + menuHintLabelStyle.Render(h.label)
}

// fitHints renders hints on one line no wider than cw, dropping hints from
// the right (but never the last one) until it fits, and centres it.
func fitHints(hints []fleetHint, cw int) string {
	return fitHintsDropping(hints, nil, cw)
}

// fitHintsDropping is fitHints that, while too wide, first drops the hints
// whose keys are in dropFirst (in that order), then falls back to dropping
// from the end.
func fitHintsDropping(hints []fleetHint, dropFirst []string, cw int) string {
	keep := append([]fleetHint(nil), hints...)
	join := func(hs []fleetHint) string {
		parts := make([]string, len(hs))
		for i, h := range hs {
			parts[i] = renderHint(h)
		}
		return strings.Join(parts, menuHintDotStyle.Render(fleetHintSep))
	}
	line := join(keep)
	for lipgloss.Width(line) > cw && len(keep) > 1 {
		drop := len(keep) - 2
		for len(dropFirst) > 0 {
			i := slices.IndexFunc(keep, func(h fleetHint) bool { return h.key == dropFirst[0] })
			dropFirst = dropFirst[1:]
			if i >= 0 && i < len(keep)-1 {
				drop = i
				break
			}
		}
		keep = slices.Delete(keep, drop, drop+1)
		line = join(keep)
	}
	line = truncateToWidth(line, cw)
	return tableStyles.HintBar.MarginTop(0).Width(cw).Render(line)
}

// renderFooter renders the message line(s) and the one-line hint bar. The
// message line is the context menu, the "?" key reference (which may take
// several lines; liveHintRows accounts for them), an error, or a notice.
func (m FleetModel) renderFooter(cw int) string {
	return m.renderOverflowBelow(cw) + m.footerBody(cw)
}

// footerBody is the footer without the overflow indicator: a line break, the
// message line(s) and the hint bar.
func (m FleetModel) footerBody(cw int) string {
	var b strings.Builder
	b.WriteString("\n")
	switch {
	case m.searchEditing():
		b.WriteString(m.searchView(cw))
	case m.newSessionOpen():
		// The dropdown holds the prompt and its errors; the hints are below.
	case m.menuOpen && m.menuHelp:
		lines, _ := fleetHelpLayout(m.helpItems(), cw)
		b.WriteString(strings.Join(lines, "\n"))
	case m.menuOpen:
		text, _ := menuItemSpans(m.fleetMenuItems(m.menuLine))
		b.WriteString(fleetBlockedStyle.Render(truncateToWidth(text+"   esc", cw)))
	case m.remoteConfirm != nil:
		b.WriteString(fleetBlockedStyle.Render("  " + truncateToWidth(m.remoteConfirmPrompt(), cw-2)))
	case m.sweepArmed():
		b.WriteString(fleetBlockedStyle.Render("  " + m.sweepPrompt(cw-2)))
	case m.schedConfirm != nil:
		b.WriteString(fleetBlockedStyle.Render("  " + truncateToWidth(m.schedConfirmPrompt(), cw-2)))
	case m.jumpErr != "":
		b.WriteString(fleetErrStyle.Render("  " + truncateToWidth(m.jumpErr, cw-2)))
	case m.infoMsg != "" && m.infoOK:
		b.WriteString(fleetSuccessStyle.Render("  " + truncateToWidth(fleetInfoGlyph+m.infoMsg, cw-2)))
	case m.infoMsg != "":
		b.WriteString(fleetDimStyle.Render("  " + truncateToWidth(m.infoMsg, cw-2)))
	case m.search != nil:
		b.WriteString(m.searchCommittedLine(cw))
	}
	b.WriteString("\n")
	var dropFirst []string
	if m.selectedClosed() != nil || m.selectedClosedMore() {
		dropFirst = closedHintDrop
	}
	b.WriteString(fitHintsDropping(m.footerHints(), dropFirst, cw))
	return b.String()
}

// footerHints are the hints the hint bar offers in the current state.
func (m FleetModel) footerHints() []fleetHint {
	hints := fleetFooterHints
	if m.selectedArtifactRow() {
		// After "x close", before "q leave".
		hints = append(append(append([]fleetHint(nil), hints[:len(hints)-2]...), fleetHint{fleetArtifactKey, "artifact"}), hints[len(hints)-2:]...)
	}
	if _, t, ok := m.tabGroupOfLine(m.splitPane.Cursor()); ok {
		label := [...]string{"sessions", "schedules", "artifacts", "closed"}[t.next()]
		hints = append(append(append([]fleetHint(nil), hints[:len(hints)-2]...), fleetHint{fleetSchedulesKey, label}), hints[len(hints)-2:]...)
	}
	if m.emptyState() {
		hints = m.emptyHints() // nothing to search either
	} else {
		hints = m.searchHints(hints)
	}
	switch {
	case m.searchEditing():
		hints = fleetSearchHints
	case m.newSessionOpen():
		hints = m.newSessionHints()
	case m.projPanelOpen():
		hints = m.projPanelHints()
	case m.renameOpen():
		hints = fleetRenameHints
	case m.newArmed() && m.newHarness:
		hints = m.harnessStepHints()
	case m.newArmed():
		hints = fleetNewHints
	case m.sweepArmed():
		hints = fleetSweepHints
	case m.schedFormOpen() && m.schedForm.editor != nil:
		hints = m.schedForm.editor.Hints()
	case m.schedFormOpen() && (m.schedForm.review || m.schedForm.discard || m.schedForm.startAsk != ""):
		hints = fleetSchedYesNoHints
		if m.schedForm.review {
			hints = fleetSchedReviewHints
		}
	case m.schedFormOpen():
		hints = fleetSchedFormHints
	case m.schedConfirm != nil:
		hints = fleetSchedYesNoHints
	case m.selectedSchedLineValue() != nil || m.selectedSchedHead() != nil:
		hints = m.schedHints()
	case m.selectedArtLine() != nil:
		hints = m.artifactHints(*m.selectedArtLine())
	case m.selectedClosed() != nil || m.selectedClosedMore():
		hints = m.closedHints()
	case m.remoteConfirm != nil:
		hints = fleetRemoteConfirmHints
	default:
		if l, ok := m.cursorRemoteLine(); ok {
			hints = m.remoteHints(l.group)
		}
	}
	return hints
}

// liveHintRows is how many rows the footer occupies beyond the rows the
// chrome budget (fleetChromeRows) already reserves: the open key reference's
// extra lines. The hint bar itself is always one line.
func (m FleetModel) liveHintRows() int {
	// footer = overflow/blank line + "\n" + message line(s) + "\n" + hint bar
	extra := strings.Count(m.footerBody(m.contentWidth()), "\n") - 2
	return max(extra, 0)
}

// ── "?" key reference ────────────────────────────────────────────────────────

// fleetHelpItem is one binding in the key reference. action is the key runKey
// runs when the entry is clicked ("" for bindings the hub does not own).
type fleetHelpItem struct {
	keys, label, action string
}

// fleetHelpItems lists every hub binding, including the ones the footer drops.
func fleetHelpItems() []fleetHelpItem {
	return []fleetHelpItem{
		{"j/k", "move", "j"},
		{"⏎/tab", "focus live", "enter"},
		{"^b o", "back to list", ""},
		{"b", "next blocked", "b"},
		{"n", "new", "n"},
		{fleetCronKey, "new cron (project)", fleetCronKey},
		{fleetNewSessionKey, "new session", fleetNewSessionKey},
		{"x", "close", "x"},
		{"⏎ s i x", "remote row: live / message / interrupt / close (s i x need the act scope; w n $ R p are not available there)", ""},
		{fleetRenameKey, "rename", fleetRenameKey},
		{"dbl-click", "rename title", ""},
		{"r-click", "fold parent / menu", ""},
		{fleetSweepKey, "sweep project", fleetSweepKey},
		{"J", "home", "J"},
		{"p", "open PR", "p"},
		{"r", "refresh", "r"},
		{"c", "chrome", "c"},
		{fleetActivityKey, "activity pane", fleetActivityKey},
		{"⇧↑/⇧↓", "move project", "shift+up"},
		{"z", "fold / collapse", "z"},
		{"Z", "focus mode", "Z"},
		{"f", "filter", "f"},
		{"click count", "filter by state (click again clears)", ""},
		{"o", "sort: recent / window", "o"},
		{fleetSearchKey, "search (⏎ keep, esc clear)", fleetSearchKey},
		{fleetArtifactKey, "open newest ◆ artifact", fleetArtifactKey},
		{fleetShellsKey, "shells", fleetShellsKey},
		{fleetClosedKey, "project's Closed tab / back to Sessions", fleetClosedKey},
		{fleetClosedMoreKey, "Closed tab: show 10 more", fleetClosedMoreKey},
		{fleetSchedulesKey, "Sessions / Schedules / Artifacts / Closed tab (project)", fleetSchedulesKey},
		{"⏎/p/x", "artifact row: open in browser / pin / delete", ""},
		{"e/space/g/d/x", "schedule row: edit/pause/run/dup/delete", ""},
		{fleetServeKey, "phone on/off", fleetServeKey},
		{"q", "leave", "q"},
		{"esc", "close help", "?"},
	}
}

// fleetHelpSpan is the clickable extent of one key-reference entry: its line
// (0 = the footer's message line) and [start, end) columns.
type fleetHelpSpan struct {
	line, start, end int
}

// fleetHelpLayout wraps the key reference into lines no wider than cw (two
// columns of indent, " · " between entries) and returns each entry's span.
func fleetHelpLayout(items []fleetHelpItem, cw int) (lines []string, spans []fleetHelpSpan) {
	const indent = 2
	sepW := lipgloss.Width(fleetHintSep)
	var cur strings.Builder
	col := indent
	line := 0
	cur.WriteString(strings.Repeat(" ", indent))
	for i, it := range items {
		w := lipgloss.Width(it.keys) + 1 + lipgloss.Width(it.label)
		if i > 0 {
			if col+sepW+w > cw-fleetSidebarRightGutter {
				lines = append(lines, cur.String())
				cur.Reset()
				cur.WriteString(strings.Repeat(" ", indent))
				col = indent
				line++
			} else {
				cur.WriteString(menuHintDotStyle.Render(fleetHintSep))
				col += sepW
			}
		}
		cur.WriteString(renderHint(fleetHint{it.keys, it.label}))
		spans = append(spans, fleetHelpSpan{line: line, start: col, end: col + w})
		col += w
	}
	lines = append(lines, cur.String())
	return lines, spans
}

// openHelp opens the "?" key reference in the footer.
func (m *FleetModel) openHelp() {
	m.cancelNewSession()
	m.closeProjPanel()
	m.cancelRename()
	m.cancelClose()
	m.cancelNew()
	m.cancelSweep()
	if m.searchEditing() {
		m.search.editing = false
	}
	m.menuOpen, m.menuHelp, m.menuLine = true, true, m.splitPane.Cursor()
	m.ensureCursorVisible() // the footer grew; keep the cursor on screen
}

// closeMenu closes the context menu or key reference.
func (m *FleetModel) closeMenu() {
	m.menuOpen, m.menuHelp = false, false
}

// helpLineAt reports which key-reference line screen row y is, when the
// reference is open.
func (m FleetModel) helpLineAt(y int) (int, bool) {
	if !m.menuOpen || !m.menuHelp {
		return 0, false
	}
	lines, _ := fleetHelpLayout(m.helpItems(), m.contentWidth())
	line := y - m.footerMessageY()
	return line, line >= 0 && line < len(lines)
}

// clickHelp runs the key-reference entry under (x, line), closing the
// reference either way.
func (m FleetModel) clickHelp(x, line int) (tea.Model, tea.Cmd) {
	items := m.helpItems()
	_, spans := fleetHelpLayout(items, m.contentWidth())
	m.closeMenu()
	m.ensureCursorVisible()
	for i, sp := range spans {
		if sp.line == line && x >= sp.start && x < sp.end && items[i].action != "" && items[i].action != "?" {
			return m.runKey(items[i].action)
		}
	}
	return m, nil
}
