package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

func clickStreamModel(terminal bool) HudModel {
	m := newTestHud()
	long := strings.Repeat("alpha beta gamma delta ", 12)
	for _, s := range []string{"first " + long, "second " + long, "third " + long} {
		m.logEntries = append(m.logEntries, LogEntry{Kind: "text", FullText: s, Summary: s, Style: lipgloss.NewStyle()})
	}
	m.terminalMode = terminal
	m.rebuildStreamLineBuffer()
	return m
}

func hudClickAt(t *testing.T, m HudModel, x, y int) HudModel {
	t.Helper()
	m, _ = hudMouse(t, m, selPressAt(x, y))
	m, _ = hudMouse(t, m, selReleaseAt(x, y))
	return m
}

func TestClickTogglesStreamEntry(t *testing.T) {
	for _, terminal := range []bool{false, true} {
		name := "default"
		if terminal {
			name = "terminal"
		}
		t.Run(name, func(t *testing.T) {
			m := clickStreamModel(terminal)
			m.scrollTop = 0
			row := func(entry int) int { return m.bodyTop() + m.streamEntryStart[entry] - m.scrollTop }

			m = hudClickAt(t, m, 5, row(1))
			if !m.expandedEntries[1] || m.streamCursor != 1 {
				t.Fatalf("click should expand entry 1: cursor=%d expanded=%v", m.streamCursor, m.expandedEntries)
			}
			if m.streamAtBottom {
				t.Error("expanding must unpin the bottom")
			}

			// A click on a body line of the expanded entry maps to it (collapses).
			if m.streamEntryStart[2]-m.streamEntryStart[1] < 2 {
				t.Fatal("expanded entry should span several lines")
			}
			m = hudClickAt(t, m, 5, row(1)+1)
			if m.expandedEntries[1] {
				t.Fatalf("click on body line should collapse entry 1: %v", m.expandedEntries)
			}

			// Expand a different entry by clicking.
			m = hudClickAt(t, m, 5, row(2))
			if !m.expandedEntries[2] || m.streamCursor != 2 {
				t.Fatalf("entry 2 not expanded: cursor=%d %v", m.streamCursor, m.expandedEntries)
			}
		})
	}
}

func TestClickDragDoesNotToggle(t *testing.T) {
	stubClipboard(t)
	m := clickStreamModel(true)
	m.scrollTop = 0
	y := m.bodyTop()
	m, _ = hudMouse(t, m, selPressAt(3, y))
	m, _ = hudMouse(t, m, selDragTo(12, y))
	m, _ = hudMouse(t, m, selReleaseAt(12, y))
	if len(m.expandedEntries) != 0 || m.streamCursor != -1 {
		t.Errorf("drag toggled: cursor=%d %v", m.streamCursor, m.expandedEntries)
	}
}

func TestClickBelowLastEntryAndEmptyDoNothing(t *testing.T) {
	m := newTestHud()
	m = hudClickAt(t, m, 5, m.bodyTop())
	if len(m.expandedEntries) != 0 {
		t.Error("empty stream toggled")
	}
	m = newTestHud()
	textStream(&m, "one", "two")
	m = hudClickAt(t, m, 5, m.bodyTop()+5)
	if len(m.expandedEntries) != 0 || m.streamCursor != -1 {
		t.Errorf("click below last entry toggled: %d %v", m.streamCursor, m.expandedEntries)
	}
}

func TestClickScrolledAndTabRow(t *testing.T) {
	m := clickStreamModel(true)
	m.expandedEntries[1] = true
	m.rebuildStreamLineBuffer()
	if m.streamEntryStart[2]-m.streamEntryStart[1] < 2 {
		t.Fatal("expanded entry should span several lines")
	}
	m.scrollTop = m.streamEntryStart[1] + 1 // entry 1's first line is off screen
	m.streamAtBottom = false
	m = hudClickAt(t, m, 5, m.bodyTop())
	if m.expandedEntries[1] || m.streamCursor != 1 {
		t.Fatalf("click on a scrolled body line should toggle entry 1: %d %v", m.streamCursor, m.expandedEntries)
	}

	m = hudClickAt(t, m, 5, m.tabBarRow(80)) // tab row: switches tabs, no toggle
	if m.activeTab != tabStream {
		t.Fatal("stream tab label click moved tab")
	}
	var x int
	for _, sp := range m.hudTabSpans(80) {
		if sp.tab == tabAgentLogs {
			x = sp.x0
		}
	}
	m, _ = hudMouse(t, m, tea.MouseClickMsg{X: x, Y: m.tabBarRow(80), Button: tea.MouseLeft})
	if m.activeTab != tabAgentLogs {
		t.Errorf("tab click: activeTab=%d", m.activeTab)
	}
}
