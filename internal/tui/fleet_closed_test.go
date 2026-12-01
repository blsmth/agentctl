package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/blsmth/agentctl/internal/closedlog"
	"github.com/blsmth/agentctl/internal/fleet"
)

// closedFixture stubs the ledger read and the resume helper. calls records
// every resume; loads counts ledger reads.
type closedFixture struct {
	mu    sync.Mutex
	recs  []closedlog.Record
	loads int
	calls []closedlog.Record
}

func newClosedFixture(t *testing.T, recs []closedlog.Record) *closedFixture {
	t.Helper()
	f := &closedFixture{recs: recs}
	oldL, oldR, oldN := fleetClosedLoad, fleetResumeRun, fleetNow
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	fleetNow = func() time.Time { return now }
	fleetClosedLoad = func(_ *closedlog.Cache, since time.Time) ([]closedlog.Record, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.loads++
		if !since.Equal(now.Add(-fleetClosedWindow)) {
			t.Errorf("since = %v", since)
		}
		return f.recs, nil
	}
	fleetResumeRun = func(r closedlog.Record, env []string) (string, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls = append(f.calls, r)
		joined := strings.Join(env, "\n")
		if !strings.Contains(joined, "AGENTCTL_RUNTIME_DIR="+filepath.Join(r.ProjectDir, ".agentctl")) {
			t.Errorf("resume env not bound to the project: %v", env)
		}
		return "@99\n", nil
	}
	t.Cleanup(func() { fleetClosedLoad, fleetResumeRun, fleetNow = oldL, oldR, oldN })
	return f
}

func closedRecs(t *testing.T) []closedlog.Record {
	t.Helper()
	log := filepath.Join(t.TempDir(), "u1.jsonl")
	if err := os.WriteFile(log, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	p1 := filepath.Join(t.TempDir(), "p1")
	if err := os.MkdirAll(p1, 0o700); err != nil {
		t.Fatal(err)
	}
	return []closedlog.Record{
		{ClosedAt: now.Add(-2 * time.Hour), WindowID: "@5", Session: "agentctl-p1", ProjectDir: p1, Agent: "go-engineer", Instance: "go-engineer-2", SessionID: "u1", LogPath: log, ShortTitle: "Fix login", PRURL: "https://x/pull/1"},
		{ClosedAt: now.Add(-3 * time.Hour), WindowID: "@6", Session: "agentctl-p2", ProjectDir: "/x/p2", Agent: "reviewer", Instance: "reviewer", SessionID: "u2"},
		{ClosedAt: now.Add(-4 * time.Hour), WindowID: "@7", Session: "agentctl-p1", ProjectDir: "/x/p1", Agent: "go-engineer", Instance: "go-engineer", ShortTitle: "No session"},
	}
}

func closedModel(t *testing.T) FleetModel {
	t.Helper()
	InitStyles()
	m := newFleetModel()
	m.termWidth, m.termHeight = 80, 40
	m.configureSplitPane()
	m.loaded = true
	a := testRow("a", "s1", "idle", "")
	a.WindowID = "@1"
	m.groups = []fleet.Group{{Session: "s1", Project: "p1", Rows: []fleet.Row{a}}}
	m.rebuildLines()
	m.resolveSelection()
	return m
}

// closedKeys is lineKeys plus the Closed view's lines.
func closedKeys(m FleetModel) []string {
	var out []string
	for _, l := range m.lines {
		switch l.kind {
		case fleetLineClosedLabel:
			out = append(out, "L:"+l.label)
		case fleetLineClosed:
			out = append(out, "C:"+l.closed.WindowID)
		case fleetLineClosedMore:
			out = append(out, "MORE:"+l.label)
		case fleetLineHeader:
			out = append(out, "H:"+l.group.Session)
		case fleetLineRow:
			out = append(out, "R:"+l.row.Name)
		case fleetLineDivider:
			out = append(out, "-")
		}
	}
	return out
}

func toggleClosedOn(t *testing.T, m FleetModel) FleetModel {
	t.Helper()
	next, _ := m.Update(tea.KeyPressMsg{Code: 'C', Text: fleetClosedKey})
	m = next.(FleetModel)
	if !m.showClosed {
		t.Fatal("C did not switch to the Closed view")
	}
	return loadClosed(t, m)
}

// loadClosed runs the ledger read the Closed view schedules.
func loadClosed(t *testing.T, m FleetModel) FleetModel {
	t.Helper()
	cmd := m.closedLoadCmd()
	if cmd == nil {
		t.Fatal("no ledger read in the Closed view")
	}
	next, _ := m.Update(cmd())
	return next.(FleetModel)
}

// manyClosed is n records, record 0 the newest, in a scrambled ledger order.
func manyClosed(n int) []closedlog.Record {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	recs := make([]closedlog.Record, n)
	for i := range recs {
		recs[i] = closedlog.Record{ClosedAt: now.Add(-time.Duration(i+1) * time.Minute), WindowID: fmt.Sprintf("@%d", 100+i), Session: "agentctl-p1", ProjectDir: "/x/p1", Instance: fmt.Sprintf("agent-%d", i), SessionID: fmt.Sprintf("u%d", i)}
	}
	slices.Reverse(recs)
	return recs
}

func TestClosedViewReplacesActiveList(t *testing.T) {
	f := newClosedFixture(t, closedRecs(t))
	m := closedModel(t)
	if m.closedLoadCmd() != nil {
		t.Fatal("ledger read in the Active view")
	}
	m = toggleClosedOn(t, m)
	want := "C:@5 C:@6 C:@7"
	if got := strings.Join(closedKeys(m), " "); got != want {
		t.Errorf("lines = %q, want %q", got, want)
	}
	if f.loads != 1 {
		t.Errorf("loads = %d", f.loads)
	}
	out := ansi.Strip(m.renderList())
	t.Logf("closed view:\n%s", out)
	m.liveLeft = 0
	for _, w := range []int{90, 56, 44} {
		m.termWidth = w
		t.Logf("width %d:\n%s", w, ansi.Strip(m.renderList()))
	}
	m.liveLeft, m.termWidth = 0, 80
	if strings.Contains(out, "closed 2h ago") || strings.Contains(out, "✗") {
		t.Errorf("constant words or glyph still drawn:\n%s", out)
	}
	for _, s := range []string{"○ Fix login", "p1", "#1", "2h"} {
		if !strings.Contains(out, s) {
			t.Errorf("list missing %q:\n%s", s, out)
		}
	}
	if strings.Contains(out, "Closed (") || strings.Contains(out, "s1") {
		t.Errorf("old section or live rows still drawn:\n%s", out)
	}
	for _, w := range []int{80, 40, 24} {
		for i := range m.lines {
			if got := lipgloss.Width(m.renderLine(i, w)); got > w {
				t.Errorf("width %d: line %d is %d wide", w, i, got)
			}
		}
	}

	// Back to Active: the live list returns and the cached records go.
	next, _ := m.Update(tea.KeyPressMsg{Code: 'C', Text: fleetClosedKey})
	m = next.(FleetModel)
	if got := strings.Join(closedKeys(m), " "); got != "H:s1 R:a" {
		t.Errorf("lines after switching back = %q", got)
	}
	if m.closedLoadCmd() != nil {
		t.Error("ledger read in the Active view")
	}
	if s := m.viewState(); s.Closed {
		t.Error("view state still Closed")
	}
}

func TestClosedViewEmptyLedger(t *testing.T) {
	newClosedFixture(t, nil)
	m := toggleClosedOn(t, closedModel(t))
	if got := strings.Join(closedKeys(m), " "); got != "L:no sessions closed in the last 30 days" {
		t.Errorf("lines = %q", got)
	}
	if !strings.Contains(ansi.Strip(m.renderList()), "no sessions closed in the last 30 days") {
		t.Error("empty view not labelled")
	}
	m.moveCursor(1) // nothing selectable: must not panic or wander
	if m.selectedClosed() != nil {
		t.Error("a closed row is selected")
	}
}

func TestClosedViewLimitAndShowMore(t *testing.T) {
	newClosedFixture(t, manyClosed(25))
	m := toggleClosedOn(t, closedModel(t))
	keys := closedKeys(m)
	if len(keys) != 11 || keys[0] != "C:@100" || keys[9] != "C:@109" || keys[10] != "MORE:show 10 more (15 left)" {
		t.Fatalf("first page = %v", keys)
	}
	if !strings.Contains(ansi.Strip(m.renderList()), "show 10 more") {
		t.Error("show more line not drawn")
	}
	t.Run("m key", func(t *testing.T) {
		n, _ := m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
		got := n.(FleetModel)
		keys := closedKeys(got)
		if len(keys) != 21 || keys[20] != "MORE:show 5 more (5 left)" {
			t.Fatalf("after m = %v", keys)
		}
		if r := got.selectedClosed(); r == nil || r.WindowID != "@110" {
			t.Errorf("cursor not on the first new row: %+v", r)
		}
		n, _ = got.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
		keys = closedKeys(n.(FleetModel))
		if len(keys) != 25 || strings.HasPrefix(keys[len(keys)-1], "MORE") {
			t.Errorf("last page = %v (show more must hide when nothing is left)", keys)
		}
	})
	t.Run("enter on the line", func(t *testing.T) {
		m := m
		m.selectLine(10)
		n, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		if got := len(closedKeys(n.(FleetModel))); got != 21 {
			t.Errorf("lines after enter = %d", got)
		}
	})
	t.Run("click", func(t *testing.T) {
		y := m.fleetListTop() + 10
		n := clickAt(t, m, 4, y)
		if got := len(closedKeys(n)); got != 21 {
			t.Errorf("lines after click = %d", got)
		}
	})
	t.Run("exactly one page hides it", func(t *testing.T) {
		newClosedFixture(t, manyClosed(10))
		m := toggleClosedOn(t, closedModel(t))
		if keys := closedKeys(m); len(keys) != 10 {
			t.Errorf("lines = %v", keys)
		}
	})
}

func TestClosedViewSelectorKeyAndClick(t *testing.T) {
	newClosedFixture(t, closedRecs(t))
	m := closedModel(t)
	m.termWidth = 120
	m.liveLeft = 0 // the whole 120 columns: room for anything
	l := m.titleLayout(m.contentWidth())
	if l.views[0][1] == 0 || l.views[1][1] == 0 {
		t.Fatalf("selector missing at width 120: %+v (%q)", l.views, ansi.Strip(l.line))
	}
	if got := ansi.Strip(l.line); !strings.Contains(got, "Active | Closed") {
		t.Errorf("title = %q", got)
	}
	// Click Closed, then Active.
	m = clickAt(t, m, l.views[1][0], 0)
	if !m.showClosed {
		t.Fatal("click on Closed did not switch")
	}
	m = loadClosed(t, m)
	if got := strings.Join(closedKeys(m), " "); got != "C:@5 C:@6 C:@7" {
		t.Errorf("lines = %q", got)
	}
	l = m.titleLayout(m.contentWidth())
	m = clickAt(t, m, l.views[0][0], 0)
	if m.showClosed || strings.Join(closedKeys(m), " ") != "H:s1 R:a" {
		t.Errorf("click on Active: closed=%v lines=%v", m.showClosed, closedKeys(m))
	}
	// Narrow panes drop the selector; C still works.
	for _, w := range []int{40, 24} {
		if l := m.titleLayout(w); l.views != [2][2]int{} {
			t.Errorf("width %d keeps the selector: %+v", w, l.views)
		}
	}
}

func TestClosedViewRestoresActiveSelection(t *testing.T) {
	newClosedFixture(t, closedRecs(t))
	m := closedModel(t)
	b := testRow("b", "s1", "idle", "")
	b.WindowID = "@2"
	m.groups[0].Rows = append(m.groups[0].Rows, b)
	m.rebuildLines()
	for i, l := range m.lines {
		if l.kind == fleetLineRow && l.row.Name == "b" {
			m.selectLine(i)
		}
	}
	if m.selWindowID != "@2" {
		t.Fatalf("setup: selected %q", m.selWindowID)
	}
	m = toggleClosedOn(t, m)
	selectClosed(t, &m, "@6")
	next, _ := m.Update(tea.KeyPressMsg{Code: 'C', Text: fleetClosedKey})
	m = next.(FleetModel)
	if r := m.selectedRow(); r == nil || r.WindowID != "@2" {
		t.Errorf("selection after switching back = %+v", r)
	}
}

func TestClosedViewSearch(t *testing.T) {
	newClosedFixture(t, closedRecs(t))
	m := toggleClosedOn(t, closedModel(t))
	m = searchFor(t, m, "reviewer")
	if got := strings.Join(closedKeys(m), " "); got != "C:@6" {
		t.Errorf("filtered = %q", got)
	}
	m, _ = pressCode(m, tea.KeyEscape)
	m = searchFor(t, m, "zzzz-nothing")
	for _, l := range m.lines {
		if l.kind == fleetLineClosed {
			t.Errorf("row %s survived a non-matching search", l.closed.WindowID)
		}
	}
}

func TestClosedViewFooterHints(t *testing.T) {
	newClosedFixture(t, closedRecs(t))
	m := toggleClosedOn(t, closedModel(t))
	var keys []string
	for _, h := range m.footerHints() {
		keys = append(keys, h.key)
	}
	if got := strings.Join(keys, " "); got != "⏎ p / C ?" {
		t.Errorf("hints = %q", got)
	}
}

func selectClosed(t *testing.T, m *FleetModel, windowID string) {
	t.Helper()
	for i, l := range m.lines {
		if l.kind == fleetLineClosed && l.closed.WindowID == windowID {
			m.selectLine(i)
			return
		}
	}
	t.Fatalf("no closed line %s", windowID)
}

func TestClosedRowSelectionNeverShowsLive(t *testing.T) {
	newClosedFixture(t, closedRecs(t))
	m := toggleClosedOn(t, closedModel(t))
	selectClosed(t, &m, "@5")
	if m.selSession != "" || m.selWindowID != "" || m.selClosed == "" {
		t.Fatalf("selection = %q %q %q", m.selSession, m.selWindowID, m.selClosed)
	}
	if m.maybeShowCmd() != nil {
		t.Error("a closed row was handed to the live viewer")
	}
	if m.SelectionEnv() != "" {
		t.Error("a closed row is carried as a live selection")
	}
	// tab has nothing to focus.
	old := focusLivePane
	focusLivePane = func() error { t.Error("tab focused the live pane on a closed row"); return nil }
	t.Cleanup(func() { focusLivePane = old })
	m.runKey("tab")

	// A reload keeps the closed row selected.
	next, _ := m.Update(fleetLoadedMsg{groups: m.groups})
	m = next.(FleetModel)
	if r := m.selectedClosed(); r == nil || r.WindowID != "@5" {
		t.Errorf("after reload selected = %+v", r)
	}
}

func TestClosedEnterResumes(t *testing.T) {
	recs := closedRecs(t)
	f := newClosedFixture(t, recs)
	m := toggleClosedOn(t, closedModel(t))
	selectClosed(t, &m, "@5")
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(FleetModel)
	if cmd == nil {
		t.Fatalf("no resume command (err %q)", m.jumpErr)
	}
	msg, ok := cmd().(fleetLaunchedMsg)
	if !ok || msg.err != nil || msg.windowID != "@99" || msg.session != "agentctl-p1" {
		t.Fatalf("msg = %+v", msg)
	}
	if len(f.calls) != 1 || f.calls[0].SessionID != "u1" || f.calls[0].Agent != "go-engineer" || f.calls[0].ProjectDir != recs[0].ProjectDir {
		t.Errorf("resume calls = %+v", f.calls)
	}
}

func TestClosedEnterRefusesUnresumable(t *testing.T) {
	recs := closedRecs(t)
	missing := recs[1]
	missing.LogPath = "/nonexistent/u2.jsonl"
	// A dispatched worker whose worktree SessionEnd reclaimed.
	reclaimed := recs[0]
	reclaimed.WorkDir = filepath.Join(reclaimed.ProjectDir, ".worktrees", "agent-go-engineer-issue-7")
	gone := recs[0]
	gone.WorkDir = filepath.Join(gone.ProjectDir, "elsewhere")
	tests := []struct {
		name string
		rec  closedlog.Record
		want string
	}{
		{"no session id", recs[2], "no session id"},
		{"log missing", missing, "missing"},
		{"worktree reclaimed", reclaimed, "worktree agent-go-engineer-issue-7 was reclaimed"},
		{"work dir gone", gone, "is gone"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newClosedFixture(t, []closedlog.Record{tt.rec})
			m := toggleClosedOn(t, closedModel(t))
			selectClosed(t, &m, tt.rec.WindowID)
			next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			m = next.(FleetModel)
			if cmd != nil {
				cmd()
			}
			if len(f.calls) != 0 {
				t.Errorf("resumed anyway: %+v", f.calls)
			}
			if !strings.Contains(m.jumpErr, tt.want) {
				t.Errorf("jumpErr = %q, want %q", m.jumpErr, tt.want)
			}
		})
	}
}

func TestClosedRowMenuResumes(t *testing.T) {
	f := newClosedFixture(t, closedRecs(t))
	m := toggleClosedOn(t, closedModel(t))
	selectClosed(t, &m, "@5")
	m.openMenu(m.splitPane.Cursor())
	items := m.fleetMenuItems(m.menuLine)
	if len(items) != 2 || items[0].key != "enter" || items[0].label != "resume" || items[1].key != "p" {
		t.Fatalf("menu = %+v", items)
	}
	cmd := m.runMenuKey("enter")
	if cmd == nil {
		t.Fatal("menu resume returned no command")
	}
	cmd()
	if len(f.calls) != 1 {
		t.Errorf("resume calls = %d", len(f.calls))
	}
}

func TestClosedViewNotPersisted(t *testing.T) {
	newClosedFixture(t, closedRecs(t))
	m := toggleClosedOn(t, closedModel(t))
	data, err := json.Marshal(m.viewState())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "closed") {
		t.Errorf("Closed view written to the state file: %s", data)
	}
	s, ok := parseHubView(data)
	if !ok {
		t.Fatalf("parse %s", data)
	}
	var back FleetModel
	back.applyViewState(s)
	if back.showClosed {
		t.Error("the hub reopened in the Closed view")
	}
	// An old file's closed:true still loads and is ignored.
	var old FleetModel
	if s, ok := parseHubView([]byte(`{"closed":true,"focus":true}`)); !ok || !s.Focus {
		t.Errorf("old closed:true file = %+v ok=%v", s, ok)
	} else if old.applyViewState(s); old.showClosed {
		t.Error("old closed:true opened the Closed view")
	}
	if s, ok := parseHubView([]byte(`{"focus":true}`)); !ok || s.Closed {
		t.Errorf("file without closed = %+v ok=%v", s, ok)
	}
	for _, key := range []string{fleetClosedKey, fleetClosedMoreKey} {
		found := false
		for _, it := range fleetHelpItems() {
			if it.keys == key && it.action == key {
				found = true
			}
		}
		if !found {
			t.Errorf("? reference lacks %q", key)
		}
	}
}

func TestClosedAge(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		ago  time.Duration
		want string
	}{{10 * time.Second, "now"}, {4 * time.Minute, "4m"}, {11 * time.Hour, "11h"}, {24 * time.Hour, "1d"}, {47 * time.Hour, "1d"}, {22 * 24 * time.Hour, "22d"}} {
		if got := closedAge(now, now.Add(-tt.ago)); got != tt.want {
			t.Errorf("age %v = %q, want %q", tt.ago, got, tt.want)
		}
	}
}

func TestClosedRowColumns(t *testing.T) {
	newClosedFixture(t, closedRecs(t))
	m := toggleClosedOn(t, closedModel(t))
	// Done glyph, and columns that line up across rows.
	m.lines[0].closed.Done = true
	wide := ansi.Strip(m.renderLine(0, 90))
	if !strings.Contains(wide, "✓ Fix login") {
		t.Errorf("done row lacks ✓: %q", wide)
	}
	col := func(w int, i int, sub string) int {
		return utf8.RuneCountInString(ansi.Strip(m.renderLine(i, w))[:strings.Index(ansi.Strip(m.renderLine(i, w)), sub)])
	}
	if a, b := col(90, 0, "p1"), col(90, 2, "p1"); a < 0 || a != b {
		t.Errorf("project column ragged: %d vs %d", a, b)
	}
	for i := range m.lines {
		if got := ansi.Strip(m.renderLine(i, 90)); !strings.HasSuffix(strings.TrimRight(got, " "), "h") {
			t.Errorf("row %d does not end in the age: %q", i, got)
		}
	}
	// Narrow: project goes first, then the PR; the age stays.
	narrow := ansi.Strip(m.renderLine(0, 40))
	if strings.Contains(narrow, "p1") || !strings.Contains(narrow, "2h") {
		t.Errorf("narrow row = %q", narrow)
	}
	tiny := ansi.Strip(m.renderLine(0, 22))
	if strings.Contains(tiny, "#1") || !strings.Contains(tiny, "2h") {
		t.Errorf("tiny row = %q", tiny)
	}
}

func TestClosedTitleSelectorMandatory(t *testing.T) {
	newClosedFixture(t, closedRecs(t))
	m := toggleClosedOn(t, closedModel(t))
	for w := 120; w >= 24; w -= 4 {
		l := m.titleLayout(w)
		if l.views[1][1] == 0 {
			t.Errorf("width %d: no Closed label: %q", w, ansi.Strip(l.line))
		}
		if l.sort[1] != 0 || l.open[1] != 0 {
			t.Errorf("width %d: sort or + open shown in the Closed view", w)
		}
		if w >= 56 && l.counts[2][1] == 0 && l.counts[3][1] == 0 {
			t.Errorf("width %d: counts dropped: %q", w, ansi.Strip(l.line))
		}
	}
	if l := m.titleLayout(60); !strings.Contains(ansi.Strip(l.line), "Active | Closed") {
		t.Errorf("60: %q", ansi.Strip(l.line))
	}
	if l := m.titleLayout(30); l.views[0][1] != 0 || !strings.Contains(ansi.Strip(l.line), "Closed") {
		t.Errorf("30 should show Closed alone: %q", ansi.Strip(l.line))
	}
}

func TestClosedSelectionPublishedForStatusPane(t *testing.T) {
	newClosedFixture(t, closedRecs(t))
	m := toggleClosedOn(t, closedModel(t))
	selectClosed(t, &m, "@5")
	sel := m.hubSelection()
	if sel.valid() || sel.Closed == nil || sel.Closed.Title != "Fix login" || sel.Closed.Project != "p1" {
		t.Fatalf("selection = %+v", sel)
	}
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	got := ansi.Strip(hubClosedLine(sel.Closed, 80, now))
	for _, s := range []string{"closed 2h ago", "go-engineer", "Fix login", "⏎ resume"} {
		if !strings.Contains(got, s) {
			t.Errorf("status line %q lacks %q", got, s)
		}
	}
	if got := ansi.Strip(hubClosedLine(&hubClosed{}, 80, now)); !strings.Contains(got, "C back to active") {
		t.Errorf("no-selection line = %q", got)
	}
	if out := renderHubStatus(sel, false, 80, 1, now); !strings.Contains(ansi.Strip(out), "closed 2h ago") {
		t.Errorf("status pane = %q", ansi.Strip(out))
	}
}
