package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/blsmth/agentctl/internal/closedlog"
)

// The empty hub: no sessions, no schedule jobs and no search. The list area
// shows a centred panel with the recent project dirs (the new-session
// dropdown's candidates) and the N action, instead of a bare status line.
// The candidates load once at startup (and again when the hub goes empty),
// off the render path.

// emptyState reports whether the hub is loaded, error-free and has nothing to
// list: the condition renderStatusOrEmpty shows the empty panel under.
func (m FleetModel) emptyState() bool {
	return m.loaded && m.loadErr == nil && len(m.groups) == 0 && len(m.sched.ov.Jobs) == 0 && !m.searching()
}

// fleetEmptyLoadCmd loads the empty panel's candidates (the same load the
// new-session prompt does).
func fleetEmptyLoadCmd() tea.Cmd {
	origin, _ := fleetHubOrigin()
	return recentDirsCmd(origin)
}

// emptyEntries are the listed recent dirs, at most fleetRecentMax.
func (m FleetModel) emptyEntries() []string {
	return m.emptyDirs[:min(len(m.emptyDirs), fleetRecentMax)]
}

// emptyHints are the footer hints with nothing to list: only keys that work.
// "? more" stays last, the one hint a narrow footer never drops.
func (m FleetModel) emptyHints() []fleetHint {
	if len(m.emptyEntries()) == 0 {
		return []fleetHint{{fleetNewSessionKey, "new session"}, {"q", "leave"}, {"?", "more"}}
	}
	return []fleetHint{{"j/k", "move"}, {"⏎", "start"}, {"q", "leave"}, {"?", "more"}}
}

// fleetEmptyHelpItems is the "?" reference with nothing to list.
func fleetEmptyHelpItems() []fleetHelpItem {
	return []fleetHelpItem{
		{fleetNewSessionKey, "new session", fleetNewSessionKey},
		{"j/k", "move", "j"},
		{"⏎", "open selected", "enter"},
		{"1-8", "open recent project", ""},
		{"r", "refresh", "r"},
		{"c", "status bar", "c"},
		{fleetServeKey, "phone on/off", fleetServeKey},
		{"q", "leave", "q"},
		{"esc", "close help", "?"},
	}
}

// helpItems is the key reference for the hub's current state.
func (m FleetModel) helpItems() []fleetHelpItem {
	if m.emptyState() {
		return fleetEmptyHelpItems()
	}
	return fleetHelpItems()
}

// emptyRow is one line of the panel: its text (already styled, without the
// left offset) and the recent entry it opens (-1 = none, -2 = the N action).
type emptyRow struct {
	text string
	idx  int
}

const emptyActionIdx = -2

// emptyPanel lays the panel out for a list area of cw columns and h rows. It
// returns the rows, the first screen row (within the list area) and the left
// column of the block. Short areas drop the recent list first, then the
// title, never the N action.
func (m FleetModel) emptyPanel(cw, h int) (rows []emptyRow, top, left, bw int) {
	home, _ := fleetUserHome()
	entries := m.emptyEntries()
	title := "no agentctl sessions running"
	actionLabel := "start a session in a directory…"
	if len(entries) > 0 {
		actionLabel = "other directory…"
	}
	const heading = "start a session in"

	// Block width: the widest line, capped to the pane.
	bw = max(lipgloss.Width(title), 3+lipgloss.Width(actionLabel))
	paths := make([]string, len(entries))
	for i, d := range entries {
		paths[i] = tildePath(d, home)
		bw = max(bw, 3+lipgloss.Width(paths[i]))
	}
	if !m.emptyLoaded {
		bw = max(bw, lipgloss.Width("loading recent projects…"))
	}
	bw = min(bw, max(cw-4, 10))

	titleRow := emptyRow{fleetDimStyle.Render(truncateToWidth(title, bw)), -1}
	actionRow := emptyRow{menuHintKeyStyle.Render(fleetNewSessionKey) + "  " + menuHintLabelStyle.Render(truncateToWidth(actionLabel, bw-3)), emptyActionIdx}
	headRow := emptyRow{fleetDimStyle.Render(heading), -1}
	blank := emptyRow{"", -1}

	entryRows := make([]emptyRow, len(paths))
	for i, p := range paths {
		hover := m.hasPointer && m.emptyAt(m.hoverX, m.hoverY) == i
		text := menuHintKeyStyle.Render(fmt.Sprint(i+1)) + "  " + leftTruncate(p, bw-3)
		if pad := bw - lipgloss.Width(text); pad > 0 {
			text += strings.Repeat(" ", pad)
		}
		switch {
		case i == m.emptyHl:
			text = fleetSelectedStyle.Render(text)
		case hover:
			text = fleetHoverStyle.Render(text)
		}
		entryRows[i] = emptyRow{text, i}
	}
	var loading []emptyRow
	if !m.emptyLoaded {
		loading = []emptyRow{{fleetDimStyle.Render("loading recent projects…"), -1}}
	}

	// build assembles the panel from the parts that are kept.
	build := func(blanks, withTitle, withHead bool, n int) []emptyRow {
		var out []emptyRow
		sep := func() {
			if blanks && len(out) > 0 {
				out = append(out, blank)
			}
		}
		if withTitle {
			out = append(out, titleRow)
		}
		if len(loading) > 0 {
			sep()
			out = append(out, loading...)
		}
		if n > 0 {
			sep()
			if withHead {
				out = append(out, headRow)
			}
			out = append(out, entryRows[:n]...)
		}
		sep()
		return append(out, actionRow)
	}
	// Short panes drop the blank lines, then the title, then the heading,
	// then entries from the bottom up. The N action always stays.
	n := len(entryRows)
	rows = build(true, true, true, n)
	for _, c := range [][3]bool{{false, true, true}, {false, false, true}, {false, false, false}} {
		if len(rows) <= h {
			break
		}
		rows = build(c[0], c[1], c[2], n)
	}
	for len(rows) > h && n > 0 {
		n--
		rows = build(false, false, false, n)
	}
	top = max((h-len(rows))/2, 0)
	left = max((cw-bw)/2, 0)
	return rows, top, left, bw
}

// leftTruncate shortens s to w columns by cutting the left, with a leading
// ellipsis.
func leftTruncate(s string, w int) string {
	if w <= 0 {
		return ""
	}
	sw := lipgloss.Width(s)
	if sw <= w {
		return s
	}
	if w == 1 {
		return "…"
	}
	return ansi.TruncateLeft(s, sw-(w-1), "…")
}

// renderEmpty draws the panel into the list area: exactly visibleLines rows,
// each ending in a line break.
func (m FleetModel) renderEmpty(cw int) string {
	h := m.visibleLines()
	rows, top, left, _ := m.emptyPanel(cw, h)
	var b strings.Builder
	pad := strings.Repeat(" ", left)
	for y := 0; y < h; y++ {
		if i := y - top; i >= 0 && i < len(rows) && rows[i].text != "" {
			b.WriteString(pad + rows[i].text)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// emptyAt maps a screen cell to the panel row it hits: a recent entry index,
// emptyActionIdx, or -1.
func (m FleetModel) emptyAt(x, y int) int {
	if !m.emptyState() {
		return -1
	}
	cw := m.contentWidth()
	rows, top, left, bw := m.emptyPanel(cw, m.visibleLines())
	i := y - m.fleetListTop() - top
	if i < 0 || i >= len(rows) || x < left || x >= left+bw {
		return -1
	}
	return rows[i].idx
}

// emptyKey handles the empty panel's own keys. handled is false for every
// other key, which falls through to the normal bindings.
func (m *FleetModel) emptyKey(key string) (tea.Cmd, bool) {
	if !m.emptyState() {
		return nil, false
	}
	n := len(m.emptyEntries())
	switch key {
	case "j", "down":
		m.emptyHl = min(m.emptyHl+1, n-1)
		m.emptyHl = max(m.emptyHl, 0)
		return nil, true
	case "k", "up":
		m.emptyHl = max(m.emptyHl-1, 0)
		return nil, true
	case "enter":
		if m.emptyHl >= 0 && m.emptyHl < n {
			return m.emptyOpen(m.emptyEntries()[m.emptyHl]), true
		}
		return m.openNewSession(), true
	}
	if len(key) == 1 && key[0] >= '1' && key[0] <= '9' {
		if i := int(key[0] - '1'); i < n {
			return m.emptyOpen(m.emptyEntries()[i]), true
		}
		return nil, true
	}
	return nil, false
}

// emptyClick acts on a left click at (x, y) on the panel.
func (m *FleetModel) emptyClick(x, y int) (tea.Cmd, bool) {
	switch i := m.emptyAt(x, y); {
	case i == emptyActionIdx:
		return m.openNewSession(), true
	case i >= 0 && i < len(m.emptyEntries()):
		m.emptyHl = i
		return m.emptyOpen(m.emptyEntries()[i]), true
	}
	return nil, false
}

// emptyOpen starts a session in dir through the N prompt's own submit path. A
// dir that vanished since the load, or that the prompt refuses, leaves the
// prompt open on that path instead.
func (m *FleetModel) emptyOpen(dir string) tea.Cmd {
	open := m.openNewSession()
	if !fleetRecentIsDir(dir) {
		m.dirPrompt.input.SetValue(dir)
		m.dirPrompt.input.CursorEnd()
		m.dirPrompt.edited = true
		return open
	}
	start := m.openRecent(dir)
	if m.newSessionOpen() {
		return tea.Batch(open, start)
	}
	return start
}

// emptyReset forgets the panel's selection (the hub left or entered the empty
// state), so it never leaks into the normal list.
func (m *FleetModel) emptyReset() {
	m.emptyHl = 0
}

// storeEmptyDirs keeps the candidates for the empty panel, minus dirs with a
// live group.
func (m *FleetModel) storeEmptyDirs(dirs []string) {
	var live []string
	for _, g := range m.groups {
		live = append(live, g.ProjectDir)
	}
	m.emptyDirs = closedlog.WithoutDirs(dirs, live)
	m.emptyLoaded = true
	m.emptyHl = min(m.emptyHl, max(len(m.emptyEntries())-1, 0))
}
