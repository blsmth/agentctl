package tui

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/tmux"
)

// projStub records every project action the panel runs.
type projStub struct {
	calls   []string
	detachN int
	killErr error
}

func installProjStub(t *testing.T) *projStub {
	t.Helper()
	s := &projStub{}
	prev := []any{projectServerPID, projectStopMonitor, projectSaveRestore, projectKillSession, projectReap, projectDetach}
	projectServerPID = func(session string) int { s.calls = append(s.calls, "pid "+session); return 4242 }
	projectStopMonitor = func(rd string) { s.calls = append(s.calls, "monitor "+rd) }
	projectSaveRestore = func(session, rd string) int { s.calls = append(s.calls, "save "+session+" "+rd); return 0 }
	projectKillSession = func(session string) error { s.calls = append(s.calls, "kill "+session); return s.killErr }
	projectReap = func(pid int, dir string) int {
		s.calls = append(s.calls, fmt.Sprintf("reap %d %s", pid, dir))
		return 0
	}
	projectDetach = func(session string) (int, error) { s.calls = append(s.calls, "detach "+session); return s.detachN, nil }
	t.Cleanup(func() {
		projectServerPID = prev[0].(func(string) int)
		projectStopMonitor = prev[1].(func(string))
		projectSaveRestore = prev[2].(func(string, string) int)
		projectKillSession = prev[3].(func(string) error)
		projectReap = prev[4].(func(int, string) int)
		projectDetach = prev[5].(func(string) (int, error))
	})
	return s
}

// projPanelModel is buttonTestModel with s1's panel opened by a right click
// on its header at column x, settled (no slide).
func projPanelModel(t *testing.T, x int) FleetModel {
	t.Helper()
	m := buttonTestModel(t)
	next, _ := m.Update(tea.MouseClickMsg{Button: tea.MouseRight, X: x, Y: 2})
	m = next.(FleetModel)
	if !m.projPanelOpen() {
		t.Fatal("right click on the header did not open the panel")
	}
	m.projPanel.animOn, m.projPanel.animP = false, 1
	return m
}

func ppKey(t *testing.T, m FleetModel, key string) (FleetModel, tea.Cmd) {
	t.Helper()
	return hubKey(t, m, key)
}

func ppLabels(items []fleetPPItem) []string {
	var out []string
	for _, it := range items {
		out = append(out, it.label)
	}
	return out
}

// ppItemY is the screen row of item i of the open panel.
func ppItemY(m FleetModel, i int) int {
	l := m.projPanelLayout()
	for j, row := range l.rows {
		if row.item == i {
			return l.rect.y + 1 + j
		}
	}
	return -1
}

func TestProjPanelOpensOnHeaderRightClick(t *testing.T) {
	m := projPanelModel(t, 10)
	if m.menuOpen {
		t.Error("the footer menu opened too")
	}
	if m.projPanel.session != "s1" || m.splitPane.Cursor() != 0 {
		t.Errorf("panel for %q, cursor %d", m.projPanel.session, m.splitPane.Cursor())
	}
	r := m.projPanelRect()
	if wantX := min(10, m.contentWidth()-r.w); r.x != wantX || r.y != 3 {
		t.Errorf("panel at (%d,%d), want under the click (%d,3)", r.x, r.y, wantX)
	}
	out := ansi.Strip(m.render())
	for _, want := range []string{"new", "detach", "agents keep running", "kill"} {
		if !strings.Contains(out, want) {
			t.Errorf("panel lacks %q:\n%s", want, out)
		}
	}
	// A row right click renames; it opens neither the menu nor the panel.
	next, _ := buttonTestModel(t).Update(tea.MouseClickMsg{Button: tea.MouseRight, X: 5, Y: 4})
	if got := next.(FleetModel); got.menuOpen || got.projPanelOpen() || !got.renameOpen() {
		t.Errorf("row right click: menu=%v panel=%v rename=%v", got.menuOpen, got.projPanelOpen(), got.renameOpen())
	}
}

func TestProjPanelItems(t *testing.T) {
	m := buttonTestModel(t)
	tests := []struct {
		name string
		g    fleet.Group
		want []string
	}{
		{"launchable project", m.groups[0], []string{"new", "sweep", "detach", "kill"}},
		{"no project dir", m.groups[1], []string{"sweep", "detach", "kill"}},
		{"no runtime dir", fleet.Group{Session: "s3"}, []string{"detach"}},
		{"hub session", fleet.Group{Session: tmux.HubSessionName, ProjectDir: "/h", RuntimeDir: "/h/.agentctl"}, []string{"new"}},
		{"viewer session", fleet.Group{Session: tmux.ViewerSessionName, RuntimeDir: "/v/.agentctl"}, []string{"sweep"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ppLabels(m.projItems(tt.g, false))
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("items = %v, want %v", got, tt.want)
			}
			for _, l := range got {
				if (l == "kill" || l == "detach") && (tt.g.Session == tmux.HubSessionName || tmux.IsAnyViewerSession(tt.g.Session)) {
					t.Errorf("%s offered for %s", l, tt.g.Session)
				}
			}
		})
	}
	if got := ppLabels(m.projItems(m.groups[0], true)); !reflect.DeepEqual(got, []string{"yes, kill", "no"}) {
		t.Errorf("confirm items = %v", got)
	}
}

func TestProjPanelClamp(t *testing.T) {
	t.Run("right edge", func(t *testing.T) {
		m := projPanelModel(t, 500)
		r := m.projPanelRect()
		if cw := m.contentWidth(); r.x+r.w != cw || r.w != fleetPPPanelW {
			t.Errorf("rect %+v on %d columns", r, cw)
		}
	})
	t.Run("narrow takes the full width", func(t *testing.T) {
		for _, tt := range []struct{ cw, want int }{{20, 20}, {fleetNsNarrow - 1, fleetNsNarrow - 1}, {40, 40}, {80, fleetPPPanelW}} {
			if got := fleetPanelWidth(tt.cw, fleetPPPanelW); got != tt.want {
				t.Errorf("fleetPanelWidth(%d) = %d, want %d", tt.cw, got, tt.want)
			}
		}
		m := mouseTestModel(t, 24, 40) // the hub list is never under 40 columns
		m.groups[0].ProjectDir, m.groups[0].RuntimeDir = "/p/one", "/p/one/.agentctl"
		m.rebuildLines()
		next, _ := m.Update(tea.MouseClickMsg{Button: tea.MouseRight, X: 7, Y: 2})
		m = next.(FleetModel)
		if !m.projPanelOpen() {
			t.Fatal("not open")
		}
		m.projPanel.animOn = false
		cw := m.contentWidth()
		r := m.projPanelRect()
		if r.x != 0 || r.w != cw {
			t.Errorf("cw=%d rect %+v", cw, r)
		}
		for i, l := range strings.Split(m.render(), "\n") {
			if w := ansi.StringWidth(l); w > cw {
				t.Errorf("row %d is %d wide", i, w)
			}
		}
	})
	t.Run("no room below goes above the header", func(t *testing.T) {
		m := buttonTestModel(t)
		m.termHeight = 14
		m.configureSplitPane()
		m.rebuildLines()
		m.resolveSelection()
		y, ok := m.lineScreenY(5) // header s2
		if !ok {
			t.Fatal("s2 header off screen")
		}
		next, _ := m.Update(tea.MouseClickMsg{Button: tea.MouseRight, X: 3, Y: y})
		m = next.(FleetModel)
		m.projPanel.animOn = false
		r := m.projPanelRect()
		bottom := m.fleetListTop() + m.fleetListRows()
		if r.y+r.h > bottom || r.y < fleetNsPanelTop {
			t.Errorf("rect %+v outside rows [%d,%d)", r, fleetNsPanelTop, bottom)
		}
		if r.y <= y && r.y+r.h > y {
			t.Errorf("panel %+v covers its header at %d", r, y)
		}
	})
}

func TestProjPanelSlide(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	orig := fleetNow
	t.Cleanup(func() { fleetNow = orig })
	fleetNow = func() time.Time { return now }
	m := buttonTestModel(t)
	next, _ := m.Update(tea.MouseClickMsg{Button: tea.MouseRight, X: 5, Y: 2})
	m = next.(FleetModel)
	gen := m.ppAnimGen
	full := m.ppWantRows() + 2
	if r := m.projPanelRect(); !m.projPanel.animOn || r.h != 0 {
		t.Fatalf("not sliding from 0: %+v", r)
	}
	now = now.Add(fleetNsSlideDur / 3)
	next, cmd := m.Update(ppDropTickMsg{gen: gen - 1})
	if m2 := next.(FleetModel); cmd != nil || m2.projPanel.animP != 0 {
		t.Error("stale tick advanced the slide")
	}
	next, _ = m.Update(ppDropTickMsg{gen: gen})
	m = next.(FleetModel)
	if h := m.projPanelRect().h; h <= 0 || h >= full {
		t.Errorf("mid-slide rows %d of %d", h, full)
	}
	now = now.Add(fleetNsSlideDur)
	next, cmd = m.Update(ppDropTickMsg{gen: gen})
	m = next.(FleetModel)
	if cmd != nil || m.projPanel.animOn || m.projPanelRect().h != full {
		t.Errorf("not settled: %+v", m.projPanel)
	}
	m, _ = ppKey(t, m, "esc")
	if m.projPanelOpen() {
		t.Fatal("esc did not close")
	}
	next, _ = m.Update(ppDropTickMsg{gen: gen})
	if next.(FleetModel).projPanelOpen() {
		t.Error("a stale tick reopened the panel")
	}
}

func TestProjPanelKeysNavigate(t *testing.T) {
	stub := installProjStub(t)
	m := projPanelModel(t, 5)
	m, _ = ppKey(t, m, "up")
	if m.projPanel.hl != 0 {
		t.Errorf("hl = %d", m.projPanel.hl)
	}
	for range 10 {
		m, _ = ppKey(t, m, "down")
	}
	if items := m.projItemsNow(); items[m.projPanel.hl].act != ppActKill {
		t.Errorf("down stops at %q", items[m.projPanel.hl].label)
	}
	// Keys never reach hub bindings while the panel is open.
	m, _ = ppKey(t, m, "x")
	if !m.projPanelOpen() || m.closeArmed() || len(stub.calls) != 0 {
		t.Errorf("x leaked: open=%v armed=%v calls=%v", m.projPanelOpen(), m.closeArmed(), stub.calls)
	}
	m, _ = ppKey(t, m, "q")
	if m.projPanelOpen() {
		t.Error("q did not close")
	}
}

func TestProjPanelKillConfirm(t *testing.T) {
	killIdx := func(m FleetModel) int {
		for i, it := range m.projItemsNow() {
			if it.act == ppActKill {
				return i
			}
		}
		t.Fatal("no kill item")
		return -1
	}
	armed := func(t *testing.T) FleetModel {
		m := projPanelModel(t, 5)
		m.projPanel.hl = killIdx(m)
		m, cmd := ppKey(t, m, "enter")
		if cmd != nil || !m.projPanel.confirm || m.projItemsNow()[m.projPanel.hl].act != ppActKillNo {
			t.Fatalf("enter on kill: cmd=%v confirm=%v hl=%d", cmd != nil, m.projPanel.confirm, m.projPanel.hl)
		}
		if out := ansi.Strip(m.render()); !strings.Contains(out, "kill s1?") || !strings.Contains(out, "ends 2 agents · 2 idle") {
			t.Errorf("no question:\n%s", out)
		}
		return m
	}
	for _, key := range []string{"enter", "n", "esc"} {
		t.Run("no via "+key, func(t *testing.T) {
			stub := installProjStub(t)
			m, cmd := ppKey(t, armed(t), key)
			if cmd != nil || len(stub.calls) != 0 {
				t.Errorf("ran %v", stub.calls)
			}
			if !m.projPanelOpen() || m.projPanel.confirm || m.projItemsNow()[m.projPanel.hl].act != ppActKill {
				t.Errorf("not back on the kill item: %+v", m.projPanel)
			}
		})
	}
	t.Run("click outside cancels", func(t *testing.T) {
		stub := installProjStub(t)
		next, cmd := armed(t).Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 100, Y: 10})
		if next.(FleetModel).projPanelOpen() || cmd != nil || len(stub.calls) != 0 {
			t.Errorf("open=%v calls=%v", next.(FleetModel).projPanelOpen(), stub.calls)
		}
	})
	t.Run("y kills", func(t *testing.T) {
		stub := installProjStub(t)
		m, cmd := ppKey(t, armed(t), "y")
		if cmd == nil || m.projPanelOpen() || !strings.Contains(m.infoMsg, "killing s1") {
			t.Fatalf("cmd=%v open=%v info=%q", cmd != nil, m.projPanelOpen(), m.infoMsg)
		}
		msg := cmd()
		want := []string{
			"monitor /p/one/.agentctl",
			"save s1 /p/one/.agentctl",
			"pid s1",
			"kill s1",
			"reap 4242 /p/one/.agentctl/settings",
		}
		if !reflect.DeepEqual(stub.calls, want) {
			t.Errorf("calls:\n got %v\nwant %v", stub.calls, want)
		}
		next, _ := m.Update(msg)
		if got := next.(FleetModel); !strings.Contains(got.infoMsg, "killed s1") {
			t.Errorf("info %q", got.infoMsg)
		}
	})
	t.Run("click yes kills", func(t *testing.T) {
		stub := installProjStub(t)
		m := armed(t)
		r := m.projPanelRect()
		next, cmd := m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: r.x + 3, Y: ppItemY(m, 0)})
		if cmd == nil || next.(FleetModel).projPanelOpen() {
			t.Fatal("yes did not run")
		}
		cmd()
		if len(stub.calls) == 0 || stub.calls[len(stub.calls)-2] != "kill s1" {
			t.Errorf("calls %v", stub.calls)
		}
	})
	t.Run("failed kill reaps nothing", func(t *testing.T) {
		stub := installProjStub(t)
		stub.killErr = errors.New("boom")
		_, cmd := ppKey(t, armed(t), "y")
		msg := cmd().(fleetProjKilledMsg)
		if msg.err == nil || strings.HasPrefix(stub.calls[len(stub.calls)-1], "reap") {
			t.Errorf("err=%v calls=%v", msg.err, stub.calls)
		}
	})
}

func TestKillProjectRefusesHub(t *testing.T) {
	stub := installProjStub(t)
	for _, g := range []fleet.Group{
		{Session: tmux.HubSessionName, ProjectDir: "/h", RuntimeDir: "/h/.agentctl"},
		{Session: tmux.ViewerSessionName, RuntimeDir: "/v/.agentctl"},
		{Session: "s1", RuntimeDir: "relative/.agentctl"},
	} {
		if err := killProject(g); err == nil {
			t.Errorf("%s: killed", g.Session)
		}
	}
	if len(stub.calls) != 0 {
		t.Errorf("calls %v", stub.calls)
	}
}

func TestProjPanelDetach(t *testing.T) {
	for _, tt := range []struct {
		n    int
		want string
	}{
		{0, "nothing attached to s1"},
		{2, "detached 2 clients from s1 (agents keep running)"},
	} {
		t.Run(fmt.Sprint(tt.n), func(t *testing.T) {
			stub := installProjStub(t)
			stub.detachN = tt.n
			m := projPanelModel(t, 5)
			idx := -1
			for i, it := range m.projItemsNow() {
				if it.act == ppActDetach {
					idx = i
				}
			}
			r := m.projPanelRect()
			next, cmd := m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: r.x + 2, Y: ppItemY(m, idx)})
			m = next.(FleetModel)
			if cmd == nil || m.projPanelOpen() {
				t.Fatal("close item did not run")
			}
			next, _ = m.Update(cmd())
			m = next.(FleetModel)
			if !reflect.DeepEqual(stub.calls, []string{"detach s1"}) {
				t.Errorf("calls %v", stub.calls)
			}
			if !strings.Contains(m.infoMsg, tt.want) {
				t.Errorf("info %q, want %q", m.infoMsg, tt.want)
			}
		})
	}
}

func TestProjPanelNewAndSweepItems(t *testing.T) {
	t.Run("new arms the selector", func(t *testing.T) {
		m := projPanelModel(t, 5)
		m, _ = ppKey(t, m, "enter") // first item: new
		if m.projPanelOpen() || m.newSession != "s1" {
			t.Errorf("open=%v armed=%q", m.projPanelOpen(), m.newSession)
		}
	})
	t.Run("sweep previews", func(t *testing.T) {
		stub := installSweepStub(t)
		m := projPanelModel(t, 5)
		m, _ = ppKey(t, m, "down")
		m, cmd := ppKey(t, m, "enter")
		if cmd == nil || m.projPanelOpen() || m.sweepBusy != "s1" {
			t.Fatalf("cmd=%v open=%v busy=%q", cmd != nil, m.projPanelOpen(), m.sweepBusy)
		}
		if _, _ = runSweepCmd(t, m, cmd); len(stub.all()) != 1 || !stub.all()[0].dryRun {
			t.Errorf("runs %+v", stub.all())
		}
	})
}

func TestProjPanelMouse(t *testing.T) {
	t.Run("hover highlights, list hover cleared", func(t *testing.T) {
		m := projPanelModel(t, 5)
		r := m.projPanelRect()
		next, _ := m.Update(tea.MouseMotionMsg{X: r.x + 2, Y: ppItemY(m, 2)})
		m = next.(FleetModel)
		if m.projPanel.hl != 2 || m.hover != (fleetHover{}) {
			t.Errorf("hl=%d hover=%+v", m.projPanel.hl, m.hover)
		}
	})
	t.Run("click outside closes and is swallowed", func(t *testing.T) {
		m := projPanelModel(t, 5)
		before := m.splitPane.Cursor()
		next, cmd := m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 100, Y: 4})
		m = next.(FleetModel)
		if m.projPanelOpen() || cmd != nil || m.splitPane.Cursor() != before || m.drag != nil {
			t.Errorf("open=%v cmd=%v cursor %d->%d drag=%v", m.projPanelOpen(), cmd != nil, before, m.splitPane.Cursor(), m.drag)
		}
	})
	t.Run("right click on another header only closes", func(t *testing.T) {
		m := projPanelModel(t, 5)
		next, _ := m.Update(tea.MouseClickMsg{Button: tea.MouseRight, X: 100, Y: 8})
		if got := next.(FleetModel); got.projPanelOpen() || got.splitPane.Cursor() != 0 {
			t.Errorf("open=%v cursor=%d", got.projPanelOpen(), got.splitPane.Cursor())
		}
	})
	t.Run("click on the project name row does nothing", func(t *testing.T) {
		m := projPanelModel(t, 5)
		r := m.projPanelRect()
		next, cmd := m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: r.x + 2, Y: r.y + 1})
		if !next.(FleetModel).projPanelOpen() || cmd != nil {
			t.Error("title row click acted")
		}
	})
	t.Run("wheel closes", func(t *testing.T) {
		m := projPanelModel(t, 5)
		next, _ := m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown, X: 5, Y: 5})
		if next.(FleetModel).projPanelOpen() {
			t.Error("still open")
		}
	})
}

// After a kill the group drops out on the next load: the panel closes, the
// selection lands in range and nothing panics.
func TestProjPanelGroupGoneOnReload(t *testing.T) {
	m := projPanelModel(t, 5)
	m.projPanel.hl = 4
	gone := []fleet.Group{m.groups[1]}
	next, _ := m.Update(fleetLoadedMsg{groups: gone})
	m = next.(FleetModel)
	if m.projPanelOpen() {
		t.Error("panel survived its group")
	}
	if c := m.splitPane.Cursor(); c < 0 || c >= len(m.lines) {
		t.Errorf("cursor %d of %d lines", c, len(m.lines))
	}
	_ = m.render()
	// A reload that keeps the group keeps the panel, hl clamped.
	m = projPanelModel(t, 5)
	m.projPanel.hl = 4
	g := m.groups[0]
	g.ProjectDir = "" // now only sweep, close, kill
	next, _ = m.Update(fleetLoadedMsg{groups: []fleet.Group{g, m.groups[1]}})
	m = next.(FleetModel)
	if !m.projPanelOpen() || m.projPanel.hl != 2 {
		t.Errorf("open=%v hl=%d", m.projPanelOpen(), m.projPanel.hl)
	}
	_ = m.render()
}

func TestProjPanelFooterHints(t *testing.T) {
	m := projPanelModel(t, 5)
	if f := footerText(m); !strings.Contains(f, "esc close") {
		t.Errorf("footer %q", f)
	}
	m.projPanel.confirm = true
	if f := footerText(m); !strings.Contains(f, "y kill") || !strings.Contains(f, "n cancel") {
		t.Errorf("confirm footer %q", f)
	}
}

// A double click on "kill" must never confirm it: the second click lands on
// "no", whatever the item count or pane height.
func TestProjPanelDoubleClickKillIsNo(t *testing.T) {
	for _, tt := range []struct {
		name   string
		header int // line of the header to open
		height int
	}{
		{"3 items", 5, 40},
		{"4 items", 0, 40},
		{"4 items, short pane", 0, 9},
		{"3 items, short pane", 5, 10},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stub := installProjStub(t)
			m := buttonTestModel(t)
			m.termHeight = tt.height
			m.configureSplitPane()
			m.rebuildLines()
			m.resolveSelection()
			m.selectLine(tt.header)
			y, ok := m.lineScreenY(tt.header)
			if !ok {
				t.Fatal("header off screen")
			}
			next, _ := m.Update(tea.MouseClickMsg{Button: tea.MouseRight, X: 3, Y: y})
			m = next.(FleetModel)
			if !m.projPanelOpen() {
				t.Fatal("not open")
			}
			m.projPanel.animOn = false
			kill := -1
			for i, it := range m.projItemsNow() {
				if it.act == ppActKill {
					kill = i
				}
			}
			m.projPanel.hl = kill // keyboard or hover brought it into view
			ky := ppItemY(m, kill)
			if ky < 0 {
				t.Fatalf("kill not drawn: %+v", m.projPanelLayout())
			}
			x := m.projPanelRect().x + 2
			for range 2 {
				next, cmd := m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: x, Y: ky})
				m = next.(FleetModel)
				if cmd != nil {
					cmd()
				}
			}
			for _, c := range stub.calls {
				if strings.HasPrefix(c, "kill") {
					t.Fatalf("double click killed: %v", stub.calls)
				}
			}
			if !m.projPanelOpen() || m.projPanel.confirm {
				t.Errorf("want back on the item list: %+v", m.projPanel)
			}
		})
	}
}

// On a 9-row pane the panel still draws its bottom border inside the list,
// and every item the keys can reach is drawn.
func TestProjPanelShortPane(t *testing.T) {
	m := buttonTestModel(t)
	m.termHeight = 9
	m.configureSplitPane()
	m.rebuildLines()
	m.resolveSelection()
	m.selectLine(0)
	y, ok := m.lineScreenY(0)
	if !ok {
		t.Fatal("header off screen")
	}
	next, _ := m.Update(tea.MouseClickMsg{Button: tea.MouseRight, X: 3, Y: y})
	m = next.(FleetModel)
	if !m.projPanelOpen() {
		t.Fatal("not open")
	}
	m.projPanel.animOn = false
	bottom := m.fleetListTop() + m.fleetListRows()
	for i := range m.projItemsNow() {
		m.projPanel.hl = i
		l := m.projPanelLayout()
		if l.rect.y+l.rect.h > bottom {
			t.Errorf("hl %d: panel %+v past the list bottom %d", i, l.rect, bottom)
		}
		lines := l.lines()
		if last := ansi.Strip(lines[len(lines)-1]); !strings.HasPrefix(last, "╰") {
			t.Errorf("hl %d: no bottom border: %q", i, last)
		}
		if ppItemY(m, i) < 0 {
			t.Errorf("hl %d: highlighted item not drawn", i)
		}
		out := strings.Split(ansi.Strip(m.render()), "\n")
		if row := out[l.rect.y+l.rect.h-1]; !strings.Contains(row, "╰") {
			t.Errorf("hl %d: rendered bottom row %q", i, row)
		}
	}
}

func TestPPKillText(t *testing.T) {
	if got := ppKillQuestion("a-very-long-project-name-indeed", 20); !strings.HasSuffix(got, "?") || ansi.StringWidth(got) > 20 || !strings.HasPrefix(got, "kill ") {
		t.Errorf("question %q", got)
	}
	row := func(st string) fleet.Row { return testRow("a", "s", st, "") }
	for _, tt := range []struct {
		rows []fleet.Row
		want string
	}{
		{nil, "no agents running"},
		{[]fleet.Row{row("idle")}, "ends 1 agent · 1 idle"},
		{[]fleet.Row{row("working"), row("working"), row("blocked")}, "ends 3 agents · 2 working, 1 blocked"},
	} {
		if got := ppKillTally(fleet.Group{Rows: tt.rows}); got != tt.want {
			t.Errorf("tally = %q, want %q", got, tt.want)
		}
	}
}
