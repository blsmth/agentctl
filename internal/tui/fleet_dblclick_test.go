package tui

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// dblClick sends two left clicks 100ms apart on a fake clock and returns the
// model after the second.
func dblClick(t *testing.T, m FleetModel, x, y int) FleetModel {
	t.Helper()
	orig := fleetNow
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	fleetNow = func() time.Time { return now }
	defer func() { fleetNow = orig }()
	next, _ := m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: x, Y: y})
	now = now.Add(100 * time.Millisecond)
	next, _ = next.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: x, Y: y})
	return next.(FleetModel)
}

func TestDoubleClickClosedRowOpensMenu(t *testing.T) {
	_, m, _, _ := closedSetup(t)
	m = openClosedTab(t, m, "s1")
	selectClosed(t, &m, "@5")
	y, idx := closedBtnLine(t, m, "@5")
	got := dblClick(t, m, 5, y)
	if !got.menuOpen || got.menuLine != idx {
		t.Errorf("closed row: menu=%v line=%d, want menu on %d", got.menuOpen, got.menuLine, idx)
	}
}

func TestDoubleClickScheduleRowOpensMenu(t *testing.T) {
	f := newSchedFixture(t)
	f.seedFour(t)
	m := showSchedules(t, f.model(t))
	for i, l := range m.lines {
		if l.kind != fleetLineSchedule || l.schedNew {
			continue
		}
		m.selectLine(i)
		y := m.fleetListTop()
		for j := m.scrollOffset; j < i; j++ {
			y += m.lineHeight(j, m.listColWidth())
		}
		got := dblClick(t, m, 5, y)
		if !got.menuOpen || got.menuLine != i {
			t.Fatalf("schedule row %d: menu=%v line=%d", i, got.menuOpen, got.menuLine)
		}
		return
	}
	t.Fatal("no schedule row")
}

func TestRightClickCollapsibleRowTitleRenames(t *testing.T) {
	m := collapseModel(t)
	p := lineIndex(t, m, "R:p")
	if !m.rowCanRenameAt(p) {
		t.Skip("fixture row is not renamable")
	}
	y := lineY(m, p)
	l := m.lines[p]
	span := m.rowLayout(l, p == m.splitPane.Cursor(), fleetHoverBody, m.listColWidth()).title
	if span[1] <= span[0] {
		t.Skip("fixture row shows no title")
	}
	if _, act := m.buttonDecision(span[0], y, tea.MouseRight); act != fleetClickRename {
		t.Errorf("right click on the title = %v, want rename", act)
	}
	if _, act := m.buttonDecision(span[1]+1, y, tea.MouseRight); act != fleetClickCollapse {
		t.Errorf("right click off the title = %v, want collapse", act)
	}
}

// The first click of a double click selects the row, which collapses the
// previously selected row's detail lines and moves the target up; the second
// click lands on its new position and must still open the menu.
func TestDoubleClickRowThatMovesOpensMenu(t *testing.T) {
	f := newRenameFixture(t, 120)
	a, b := f.lineOf(t, "@1"), f.lineOf(t, "@2")
	f.m.selectLine(a)
	if f.m.lineHeight(a, f.m.listColWidth()) < 2 {
		t.Skip("selected row has no detail lines")
	}
	oldY := f.yOf(b)
	f.withClock(t, func(advance func(time.Duration)) {
		f.leftClick(t, 5, oldY)
		newY := f.yOf(b)
		if newY >= oldY {
			t.Fatalf("row did not move: %d -> %d", oldY, newY)
		}
		advance(100 * time.Millisecond)
		f.leftClick(t, 5, newY)
	})
	if !f.m.menuOpen || f.m.menuLine != b {
		t.Errorf("menu=%v line=%d, want menu on %d", f.m.menuOpen, f.m.menuLine, b)
	}
}
