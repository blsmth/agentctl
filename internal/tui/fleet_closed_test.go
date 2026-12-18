package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/blsmth/agentctl/internal/artifacts"
	"github.com/blsmth/agentctl/internal/closedlog"
	"github.com/blsmth/agentctl/internal/cron"
	"github.com/blsmth/agentctl/internal/cronedit"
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

// closedDirs are two project dirs (resolved, so symlinked temp roots match).
func closedDirs(t *testing.T) (p1, p2 string) {
	t.Helper()
	root := t.TempDir()
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	p1, p2 = filepath.Join(root, "p1"), filepath.Join(root, "p2")
	for _, d := range []string{p1, p2} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return p1, p2
}

func closedRecs(t *testing.T, p1, p2 string) []closedlog.Record {
	t.Helper()
	log := filepath.Join(t.TempDir(), "u1.jsonl")
	if err := os.WriteFile(log, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	return []closedlog.Record{
		{ClosedAt: now.Add(-2 * time.Hour), WindowID: "@5", Session: "s1", ProjectDir: p1, Agent: "go-engineer", Instance: "go-engineer-2", SessionID: "u1", LogPath: log, ShortTitle: "Fix login", PRURL: "https://x/pull/1"},
		{ClosedAt: now.Add(-3 * time.Hour), WindowID: "@6", Session: "s2", ProjectDir: p2, Agent: "reviewer", Instance: "reviewer", SessionID: "u2"},
		{ClosedAt: now.Add(-4 * time.Hour), WindowID: "@7", Session: "s1", ProjectDir: p1, Agent: "go-engineer", Instance: "go-engineer", ShortTitle: "No session"},
	}
}

// closedModel is a hub with two projects, s1 (p1) and s2 (p2), one idle row
// each. The ledger is not read until loadClosed.
func closedModel(t *testing.T, p1, p2 string) FleetModel {
	t.Helper()
	InitStyles()
	m := newFleetModel()
	m.termWidth, m.termHeight = 140, 40
	m.liveLeft = 0 // the whole width is the list
	m.configureSplitPane()
	m.loaded = true
	a := testRow("a", "s1", "idle", "")
	a.WindowID = "@1"
	b := testRow("b", "s2", "idle", "")
	b.WindowID = "@2"
	m.groups = []fleet.Group{
		{Session: "s1", Project: "p1", ProjectDir: p1, Rows: []fleet.Row{a}},
		{Session: "s2", Project: "p2", ProjectDir: p2, Rows: []fleet.Row{b}},
	}
	m.rebuildLines()
	m.resolveSelection()
	return m
}

// closedSetup is the fixture ledger plus a model with its read applied.
func closedSetup(t *testing.T) (*closedFixture, FleetModel, string, string) {
	t.Helper()
	p1, p2 := closedDirs(t)
	f := newClosedFixture(t, closedRecs(t, p1, p2))
	return f, loadClosed(t, closedModel(t, p1, p2)), p1, p2
}

// closedKeys is lineKeys plus the Closed tab's lines.
func closedKeys(m FleetModel) []string {
	var out []string
	for _, l := range m.lines {
		switch l.kind {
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

// loadClosed runs the background ledger read and applies it.
func loadClosed(t *testing.T, m FleetModel) FleetModel {
	t.Helper()
	cmd := m.closedLoadCmd()
	if cmd == nil {
		t.Fatal("no ledger read scheduled")
	}
	next, _ := m.Update(cmd())
	return next.(FleetModel)
}

// selectHeader puts the cursor on session's header.
func closedSelectHeader(t *testing.T, m *FleetModel, session string) {
	t.Helper()
	for i, l := range m.lines {
		if l.kind == fleetLineHeader && l.group.Session == session {
			m.selectLine(i)
			return
		}
	}
	t.Fatalf("no header %s", session)
}

// openClosedTab selects session's header and presses C.
func openClosedTab(t *testing.T, m FleetModel, session string) FleetModel {
	t.Helper()
	closedSelectHeader(t, &m, session)
	m, _ = pressHub(m, fleetClosedKey)
	if m.tabOf(m.groupKey(session)) != tabKindClosed {
		t.Fatalf("C did not open %s's Closed tab", session)
	}
	return m
}

// groupKey is the block key of the group with this session.
func (m FleetModel) groupKey(session string) string {
	for i, g := range m.groups {
		if g.Session == session {
			return m.schedGroupKeys()[i]
		}
	}
	return ""
}

// manyClosed is n records of dir, record 0 the newest, in a scrambled ledger order.
func manyClosed(n int, dir string) []closedlog.Record {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	recs := make([]closedlog.Record, n)
	for i := range recs {
		recs[i] = closedlog.Record{ClosedAt: now.Add(-time.Duration(i+1) * time.Minute), WindowID: fmt.Sprintf("@%d", 100+i), Session: "s1", ProjectDir: dir, Instance: fmt.Sprintf("agent-%d", i), SessionID: fmt.Sprintf("u%d", i)}
	}
	slices.Reverse(recs)
	return recs
}

func TestClosedTabOnlyForProjectsWithClosedSessions(t *testing.T) {
	p1, p2 := closedDirs(t)
	recs := closedRecs(t, p1, p2)
	newClosedFixture(t, recs[:1]) // only p1 has a closed session
	m := loadClosed(t, closedModel(t, p1, p2))
	if tab, ok := m.groupTab(m.groups[0]); !ok || tab.closed != 1 || !tab.has(tabKindClosed) {
		t.Fatalf("p1 tab = %+v ok=%v", tab, ok)
	}
	if _, ok := m.groupTab(m.groups[1]); ok {
		t.Error("p2 has no closed session but got tabs")
	}
	out := ansi.Strip(m.renderList())
	if !strings.Contains(out, "Sessions") || !strings.Contains(out, "Closed 1") {
		t.Errorf("p1 header lacks its tabs:\n%s", out)
	}
	if strings.Count(out, "Closed 1") != 1 || strings.Contains(out, "Closed 0") {
		t.Errorf("tabs drawn where there is nothing closed:\n%s", out)
	}
	// Sessions is still the body until the tab is picked.
	if got := strings.Join(closedKeys(m), " "); got != "H:s1 R:a - H:s2 R:b" {
		t.Errorf("lines = %q", got)
	}
}

func TestClosedLedgerReadInBackgroundWithoutTab(t *testing.T) {
	p1, p2 := closedDirs(t)
	f := newClosedFixture(t, closedRecs(t, p1, p2))
	m := closedModel(t, p1, p2)
	if m.closedLoadCmd() == nil {
		t.Fatal("no ledger read scheduled: header counts need it")
	}
	if f.loads != 0 {
		t.Errorf("the ledger was read on the render path: %d", f.loads)
	}
	m.View()
	m.renderList()
	if f.loads != 0 {
		t.Errorf("rendering read the ledger: %d", f.loads)
	}
	m = loadClosed(t, m)
	if f.loads != 1 || !m.closedLoaded {
		t.Errorf("loads = %d loaded = %v", f.loads, m.closedLoaded)
	}
	// An unchanged read does not re-lay out the list.
	before := m.lines
	m = loadClosed(t, m)
	if len(m.lines) != len(before) {
		t.Error("lines changed on an identical read")
	}
}

func TestClosedLoadErrorShownOnce(t *testing.T) {
	p1, p2 := closedDirs(t)
	newClosedFixture(t, nil)
	fleetClosedLoad = func(*closedlog.Cache, time.Time) ([]closedlog.Record, error) { return nil, errors.New("boom") }
	m := closedModel(t, p1, p2)
	m = loadClosed(t, m)
	if !strings.Contains(m.jumpErr, "boom") {
		t.Fatalf("jumpErr = %q", m.jumpErr)
	}
	m.jumpErr = "" // the user moved on
	m = loadClosed(t, m)
	if m.jumpErr != "" {
		t.Errorf("the same error came back on the next tick: %q", m.jumpErr)
	}
}

func TestClosedRecordsGoToTheirProject(t *testing.T) {
	root := t.TempDir()
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	outer := filepath.Join(root, "outer")
	inner := filepath.Join(outer, "inner")
	solo := filepath.Join(root, "solo")
	for _, d := range []string{filepath.Join(inner, "pkg"), filepath.Join(inner, ".worktrees", "agent-x"), solo, filepath.Join(root, "ungrouped")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(solo, link); err != nil {
		t.Skipf("no symlinks: %v", err)
	}
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	rec := func(id, project, work string) closedlog.Record {
		return closedlog.Record{ClosedAt: now.Add(-time.Hour), WindowID: id, ProjectDir: project, WorkDir: work, SessionID: id}
	}
	newClosedFixture(t, []closedlog.Record{
		rec("@exact", outer, ""),
		rec("@sub", filepath.Join(outer, "pkg"), ""),                     // a subdir of outer (no inner group claims it)
		rec("@wt", inner, filepath.Join(inner, ".worktrees", "agent-x")), // a worktree of inner
		rec("@inner-sub", filepath.Join(inner, "pkg"), ""),               // longest match: inner, not outer
		rec("@link", link, ""),                                           // symlink to solo
		rec("@workdir", "", filepath.Join(solo, "sub")),                  // no ProjectDir: WorkDir decides
		rec("@nogroup", filepath.Join(root, "ungrouped"), ""),            // no group: hidden
		rec("@nodir", "", ""),
	})
	InitStyles()
	m := newFleetModel()
	m.termWidth, m.termHeight = 80, 60
	m.configureSplitPane()
	m.loaded = true
	m.groups = []fleet.Group{
		{Session: "so", Project: "outer", ProjectDir: outer},
		{Session: "si", Project: "inner", ProjectDir: inner},
		{Session: "ss", Project: "solo", ProjectDir: solo},
		{Session: "dup", Project: "solo2", ProjectDir: solo}, // same dir as ss: no tab
	}
	m = loadClosed(t, m)
	ids := func(session string) string {
		var out []string
		for i, g := range m.groups {
			if g.Session == session {
				for _, r := range m.placeClosed(m.schedGroupKeys())[i] {
					out = append(out, r.WindowID)
				}
			}
		}
		slices.Sort(out)
		return strings.Join(out, ",")
	}
	for session, want := range map[string]string{
		"so":  "@exact,@sub",
		"si":  "@inner-sub,@wt",
		"ss":  "@link,@workdir",
		"dup": "",
	} {
		if got := ids(session); got != want {
			t.Errorf("%s: closed = %q, want %q", session, got, want)
		}
	}
	for i, g := range m.groups {
		_, ok := m.groupTab(g)
		if want := i != 3; ok != want {
			t.Errorf("%s: tab drawn = %v, want %v", g.Session, ok, want)
		}
	}
	for _, l := range m.lines {
		if l.closed.WindowID == "@nogroup" || l.closed.WindowID == "@nodir" {
			t.Errorf("record %s listed", l.closed.WindowID)
		}
	}
}

func TestClosedTabCycleKeyAndJump(t *testing.T) {
	_, m, _, _ := closedSetup(t)
	closedSelectHeader(t, &m, "s1")
	// T: Sessions -> Closed -> Sessions (the only other tab).
	m, _ = pressHub(m, fleetSchedulesKey)
	if got := strings.Join(closedKeys(m), " "); got != "H:s1 C:@5 C:@7 - H:s2 C:@6" && got != "H:s1 C:@5 C:@7 - H:s2 R:b" {
		t.Errorf("after T = %q", got)
	}
	if m.tabOf(m.groupKey("s1")) != tabKindClosed {
		t.Fatal("T did not reach the Closed tab")
	}
	m, _ = pressHub(m, fleetSchedulesKey)
	if m.tabOf(m.groupKey("s1")) != tabKindSessions {
		t.Fatal("T did not wrap to Sessions")
	}
	// C jumps straight there from a session row, landing on its first closed row.
	for i, l := range m.lines {
		if l.kind == fleetLineRow && l.row.Name == "a" {
			m.selectLine(i)
		}
	}
	m, _ = pressHub(m, fleetClosedKey)
	if r := m.selectedClosed(); r == nil || r.WindowID != "@5" {
		t.Fatalf("C did not land on the newest closed row: %+v", r)
	}
	if got := strings.Join(closedKeys(m), " "); !strings.HasPrefix(got, "H:s1 C:@5 C:@7 - H:s2") {
		t.Errorf("lines = %q", got)
	}
	// C again goes back to Sessions.
	m, _ = pressHub(m, fleetClosedKey)
	if m.tabOf(m.groupKey("s1")) != tabKindSessions {
		t.Error("C on the Closed tab did not go back to Sessions")
	}
	// Other projects are untouched.
	if m.tabOf(m.groupKey("s2")) != tabKindSessions {
		t.Error("another project switched")
	}
}

func TestClosedKeyWithoutClosedSessions(t *testing.T) {
	p1, p2 := closedDirs(t)
	newClosedFixture(t, closedRecs(t, p1, p2)[:1])
	m := loadClosed(t, closedModel(t, p1, p2))
	closedSelectHeader(t, &m, "s2")
	m, _ = pressHub(m, fleetClosedKey)
	if m.tabOf(m.groupKey("s2")) != tabKindSessions || !strings.Contains(m.infoMsg, "no closed sessions") {
		t.Errorf("tab = %v info = %q", m.tabOf(m.groupKey("s2")), m.infoMsg)
	}
}

func TestClosedTabClickOnLabel(t *testing.T) {
	_, m, _, _ := closedSetup(t)
	idx := -1
	for i, l := range m.lines {
		if l.kind == fleetLineHeader && l.group.Session == "s1" {
			idx = i
		}
	}
	spans := m.pointerHeaderSpans(m.groups[0], m.listColWidth())
	if spans.tabClosed[1] == 0 {
		t.Fatalf("no Closed label: %+v", spans)
	}
	y := -1
	for yy := 0; yy < m.termHeight; yy++ {
		if got, _, ok := m.lineAtSub(4, yy); ok && got == idx {
			y = yy
			break
		}
	}
	if h := m.hoverAt(spans.tabClosed[0], y); h.reg != fleetHoverTabClosed {
		t.Errorf("hover = %v", h.reg)
	}
	m = clickAt(t, m, spans.tabClosed[0], y)
	if m.tabOf(m.groupKey("s1")) != tabKindClosed {
		t.Fatal("click on Closed did not switch")
	}
	spans = m.pointerHeaderSpans(m.groups[0], m.listColWidth())
	m = clickAt(t, m, spans.tabSessions[0], y)
	if m.tabOf(m.groupKey("s1")) != tabKindSessions {
		t.Error("click on Sessions did not switch back")
	}
}

func TestClosedTabDrawsRowsWithoutProjectColumn(t *testing.T) {
	_, m, _, _ := closedSetup(t)
	m = openClosedTab(t, m, "s1")
	out := ansi.Strip(m.renderList())
	t.Logf("closed tab:\n%s", out)
	for _, s := range []string{"○ Fix login", "#1", "2h", "○ No session", "4h"} {
		if !strings.Contains(out, s) {
			t.Errorf("list missing %q:\n%s", s, out)
		}
	}
	for i, l := range m.lines {
		if l.kind != fleetLineClosed {
			continue
		}
		row := ansi.Strip(m.renderLine(i, 80))
		if strings.Contains(row, "p1") {
			t.Errorf("row repeats its project: %q", row)
		}
		if !strings.HasSuffix(strings.TrimRight(row, " "), "h") {
			t.Errorf("row does not end in the age: %q", row)
		}
	}
	for _, w := range []int{80, 40, 24} {
		for i := range m.lines {
			if got := lipgloss.Width(m.renderLine(i, w)); got > w {
				t.Errorf("width %d: line %d is %d wide", w, i, got)
			}
		}
	}
	// Done sessions get a ✓.
	for i := range m.lines {
		if m.lines[i].kind == fleetLineClosed && m.lines[i].closed.WindowID == "@5" {
			m.lines[i].closed.Done = true
			if got := ansi.Strip(m.renderLine(i, 80)); !strings.Contains(got, "✓ Fix login") {
				t.Errorf("done row lacks ✓: %q", got)
			}
		}
	}
	// The search and a project's other group never mix.
	if strings.Contains(out, "reviewer") {
		t.Errorf("another project's session listed:\n%s", out)
	}
}

func TestClosedTabLimitAndShowMore(t *testing.T) {
	p1, p2 := closedDirs(t)
	newClosedFixture(t, manyClosed(25, p1))
	m := loadClosed(t, closedModel(t, p1, p2))
	m = openClosedTab(t, m, "s1")
	keys := closedKeys(m)
	if keys[0] != "H:s1" || keys[1] != "C:@100" || keys[10] != "C:@109" || keys[11] != "MORE:show 10 more (15 left)" {
		t.Fatalf("first page = %v", keys)
	}
	if !strings.Contains(ansi.Strip(m.renderList()), "↳ show 10 more (15 left) · m") {
		t.Errorf("show more line not drawn:\n%s", ansi.Strip(m.renderList()))
	}
	t.Run("m key", func(t *testing.T) {
		n, _ := pressHub(m, fleetClosedMoreKey)
		keys := closedKeys(n)
		if keys[21] != "MORE:show 5 more" {
			t.Fatalf("after m = %v", keys)
		}
		if r := n.selectedClosed(); r == nil || r.WindowID != "@110" {
			t.Errorf("cursor not on the first new row: %+v", r)
		}
		n, _ = pressHub(n, fleetClosedMoreKey)
		keys = closedKeys(n)
		if last := keys[len(keys)-1]; strings.HasPrefix(last, "MORE") || len(keys) != 1+25+1+2 {
			t.Errorf("last page = %v (show more must hide when nothing is left)", keys)
		}
	})
	t.Run("enter on the line", func(t *testing.T) {
		m := m
		for i, l := range m.lines {
			if l.kind == fleetLineClosedMore {
				m.selectLine(i)
			}
		}
		n, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		if got := len(closedKeys(n.(FleetModel))); got != len(keys)+10 {
			t.Errorf("lines after enter = %d", got)
		}
	})
	t.Run("click", func(t *testing.T) {
		more := -1
		for i, l := range m.lines {
			if l.kind == fleetLineClosedMore {
				more = i
			}
		}
		y := -1
		for yy := 0; yy < m.termHeight; yy++ {
			if got, _, ok := m.lineAtSub(4, yy); ok && got == more {
				y = yy
			}
		}
		n := clickAt(t, m, 4, y)
		if got := len(closedKeys(n)); got != len(keys)+10 {
			t.Errorf("lines after click = %d", got)
		}
	})
	t.Run("exactly one page hides it", func(t *testing.T) {
		newClosedFixture(t, manyClosed(10, p1))
		m := openClosedTab(t, loadClosed(t, closedModel(t, p1, p2)), "s1")
		for _, k := range closedKeys(m) {
			if strings.HasPrefix(k, "MORE") {
				t.Errorf("show more with nothing left: %v", closedKeys(m))
			}
		}
	})
	t.Run("count omitted when it equals the page", func(t *testing.T) {
		newClosedFixture(t, manyClosed(20, p1))
		m := openClosedTab(t, loadClosed(t, closedModel(t, p1, p2)), "s1")
		if got := closedKeys(m)[11]; got != "MORE:show 10 more" {
			t.Errorf("more line = %q", got)
		}
	})
}

func TestClosedTabSearch(t *testing.T) {
	_, m, _, _ := closedSetup(t)
	m = openClosedTab(t, m, "s1")
	m = searchFor(t, m, "login")
	var closed []string
	for _, k := range closedKeys(m) {
		if strings.HasPrefix(k, "C:") {
			closed = append(closed, k)
		}
	}
	if strings.Join(closed, " ") != "C:@5" {
		t.Errorf("filtered = %v", closedKeys(m))
	}
	m, _ = pressCode(m, tea.KeyEscape)
	m = searchFor(t, m, "zzzz-nothing")
	for _, l := range m.lines {
		if l.kind == fleetLineClosed {
			t.Errorf("row %s survived a non-matching search", l.closed.WindowID)
		}
	}
}

func TestClosedFooterHintsAndDropOrder(t *testing.T) {
	_, m, _, _ := closedSetup(t)
	m = openClosedTab(t, m, "s1")
	selectClosed(t, &m, "@5")
	var keys []string
	for _, h := range m.footerHints() {
		keys = append(keys, h.key)
	}
	if got := strings.Join(keys, " "); got != "⏎ p / C ?" {
		t.Errorf("hints = %q", got)
	}
	if got := ansi.Strip(m.renderFooter(100)); !strings.Contains(got, "⏎ resume · p PR · / search · C sessions · ? more") {
		t.Errorf("footer = %q", got)
	}
	// A row without a PR has no p PR.
	selectClosed(t, &m, "@7")
	if got := ansi.Strip(m.renderFooter(100)); !strings.Contains(got, "⏎ can't resume · / search · C sessions · ? more") || strings.Contains(got, "PR") {
		t.Errorf("no-PR footer = %q", got)
	}
	selectClosed(t, &m, "@5")
	hint := func(w int) string {
		lines := strings.Split(ansi.Strip(m.renderFooter(w)), "\n")
		return strings.TrimSpace(lines[len(lines)-1])
	}
	full := "⏎ resume · p PR · / search · C sessions · ? more"
	for w, want := range map[int]string{
		lipgloss.Width(full):     full,
		lipgloss.Width(full) - 1: "⏎ resume · / search · C sessions · ? more",
		lipgloss.Width("⏎ resume · / search · C sessions · ? more") - 1: "⏎ resume · C sessions · ? more",
		lipgloss.Width("⏎ resume · C sessions · ? more") - 1:            "⏎ resume · ? more",
	} {
		if got := hint(w); got != want {
			t.Errorf("width %d: footer = %q, want %q", w, got, want)
		}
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
	_, m, _, _ := closedSetup(t)
	m = openClosedTab(t, m, "s1")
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
	f, m, p1, _ := closedSetup(t)
	m = openClosedTab(t, m, "s1")
	selectClosed(t, &m, "@5")
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(FleetModel)
	if cmd == nil {
		t.Fatalf("no resume command (err %q)", m.jumpErr)
	}
	msg, ok := cmd().(fleetLaunchedMsg)
	if !ok || msg.err != nil || msg.windowID != "@99" || msg.session != "s1" {
		t.Fatalf("msg = %+v", msg)
	}
	if len(f.calls) != 1 || f.calls[0].SessionID != "u1" || f.calls[0].Agent != "go-engineer" || f.calls[0].ProjectDir != p1 {
		t.Errorf("resume calls = %+v", f.calls)
	}
}

func TestClosedEnterRefusesUnresumable(t *testing.T) {
	p1, p2 := closedDirs(t)
	recs := closedRecs(t, p1, p2)
	missing := recs[0]
	missing.WindowID, missing.LogPath = "@8", "/nonexistent/u2.jsonl"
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
			m := openClosedTab(t, loadClosed(t, closedModel(t, p1, p2)), "s1")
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
	f, m, _, _ := closedSetup(t)
	m = openClosedTab(t, m, "s1")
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

func TestClosedTabNotPersisted(t *testing.T) {
	_, m, _, _ := closedSetup(t)
	m = openClosedTab(t, m, "s1")
	data, err := json.Marshal(m.viewState())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "closed") || strings.Contains(string(data), "Closed") {
		t.Errorf("Closed tab written to the state file: %s", data)
	}
	s, ok := parseHubView(data)
	if !ok {
		t.Fatalf("parse %s", data)
	}
	var back FleetModel
	back.applyViewState(s)
	if len(back.closedTabs) != 0 || back.tabOf(m.groupKey("s1")) != tabKindSessions {
		t.Error("the hub reopened on a Closed tab")
	}
	// An old file's closed:true still loads and is ignored.
	if s, ok := parseHubView([]byte(`{"closed":true,"focus":true}`)); !ok || !s.Focus {
		t.Errorf("old closed:true file = %+v ok=%v", s, ok)
	} else {
		var old FleetModel
		old.applyViewState(s)
		if len(old.closedTabs) != 0 {
			t.Error("old closed:true opened a Closed tab")
		}
	}
	if s, ok := parseHubView([]byte(`{"focus":true}`)); !ok || s.Closed {
		t.Errorf("file without closed = %+v ok=%v", s, ok)
	}
	// Switching to another tab and back to Sessions also clears it.
	m, _ = pressHub(m, fleetClosedKey)
	if len(m.closedTabs) != 0 {
		t.Errorf("closedTabs = %v after going back", m.closedTabs)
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

func TestTitleRowHasNoViewSelector(t *testing.T) {
	_, m, _, _ := closedSetup(t)
	m.termWidth = 120
	m.liveLeft = 0
	l := m.titleLayout(m.contentWidth())
	plain := ansi.Strip(l.line)
	if strings.Contains(plain, "Active") || strings.Contains(plain, "Closed") || strings.Contains(plain, " | ") {
		t.Errorf("title = %q", plain)
	}
	if l.sort[1] == 0 || l.open[1] == 0 {
		t.Errorf("sort or + open missing from the title: %q", plain)
	}
	// A click on the title row where the selector used to sit is a no-op.
	m = openClosedTab(t, m, "s1")
	if got := ansi.Strip(m.titleLayout(m.contentWidth()).line); strings.Contains(got, "Closed") {
		t.Errorf("title on the Closed tab = %q", got)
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

func TestClosedRowNarrowDropsPR(t *testing.T) {
	_, m, _, _ := closedSetup(t)
	m = openClosedTab(t, m, "s1")
	selectClosed(t, &m, "@5")
	idx := m.splitPane.Cursor()
	narrow := ansi.Strip(renderClosedRow(m.lines[idx], true, 40, closedBtnState{}))
	if !strings.Contains(narrow, "#1") || !strings.Contains(narrow, "2h") {
		t.Errorf("narrow row = %q", narrow)
	}
	tiny := ansi.Strip(renderClosedRow(m.lines[idx], true, 22, closedBtnState{}))
	if strings.Contains(tiny, "#1") || !strings.Contains(tiny, "2h") {
		t.Errorf("tiny row = %q", tiny)
	}
}

func TestClosedSelectionPublishedForStatusPane(t *testing.T) {
	_, m, _, _ := closedSetup(t)
	m = openClosedTab(t, m, "s1")
	selectClosed(t, &m, "@5")
	sel := m.hubSelection()
	if sel.valid() || sel.Closed == nil || sel.Closed.Title != "Fix login" {
		t.Fatalf("selection = %+v", sel)
	}
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	got := ansi.Strip(hubClosedLine(sel.Closed, 80, now))
	if !strings.HasPrefix(strings.TrimSpace(got), "○ CLOSED  2h  Fix login  go-engineer") || strings.Contains(got, "p1") || strings.Contains(got, "resume") {
		t.Errorf("status line = %q", got)
	}
	if out := renderHubStatus(sel, false, 80, 1, now); !strings.Contains(ansi.Strip(out), "CLOSED  2h") {
		t.Errorf("status pane = %q", ansi.Strip(out))
	}
	// Off a closed row nothing closed is published.
	closedSelectHeader(t, &m, "s1")
	if m.hubSelection().Closed != nil {
		t.Error("closed selection published for a header")
	}
}

func TestGroupTabsLadder(t *testing.T) {
	InitStyles()
	tab := fleetGroupTab{key: "k", sessions: 4, jobs: 2, arts: 2, closed: 11, tab: tabKindClosed}
	for _, tt := range []struct {
		room int
		want string
	}{
		{60, "Sessions · Schedules 2 · Artifacts 2 · Closed 11"},
		{lipgloss.Width("Sessions · Schedules 2 · Artifacts 2 · Closed 11") - 1, "Sessions · Schedules · Artifacts · Closed 11"},
		{43, "Closed 11 +3"},
		{11, "Closed"},
		{5, ""},
	} {
		text, spans := renderGroupTabs(tab, fleetHoverNone, 10, tt.room)
		got := ansi.Strip(text)
		if got != tt.want {
			t.Errorf("room %d: %q, want %q", tt.room, got, tt.want)
		}
		if lipgloss.Width(got) > tt.room {
			t.Errorf("room %d: %q overflows", tt.room, got)
		}
		if strings.Contains(got, "…") {
			t.Errorf("room %d: ellipsis in %q", tt.room, got)
		}
		// Click spans cover only labels drawn in full, at their columns.
		for k, sp := range spans {
			if sp[1] == 0 {
				continue
			}
			if lab := string([]rune(got)[sp[0]-10 : sp[1]-10]); !strings.HasPrefix(lab, []string{"Sessions", "Schedules", "Artifacts", "Closed"}[k]) {
				t.Errorf("room %d: span of tab %d covers %q", tt.room, k, lab)
			}
		}
		if tt.room <= 43 && tt.room >= 6 && (spans[tabKindClosed][1] == 0 || spans[tabKindSessions][1] != 0) {
			t.Errorf("room %d: spans = %v", tt.room, spans)
		}
	}
	tab.tab = tabKindSessions
	if text, _ := renderGroupTabs(tab, fleetHoverNone, 0, 20); ansi.Strip(text) != "Sessions +3" {
		t.Errorf("sessions active: %q", ansi.Strip(text))
	}
}

func TestClosedTabVisibleAtNarrowWidths(t *testing.T) {
	_, m, _, _ := closedSetup(t)
	m = openClosedTab(t, m, "s1")
	for _, w := range []int{56, 44} {
		m.termWidth = w + 40
		m.liveLeft = w
		for _, sel := range []bool{false, true} {
			if sel {
				closedSelectHeader(t, &m, "s1")
			}
			var head string
			for i, l := range m.lines {
				if l.kind == fleetLineHeader && l.group.Session == "s1" {
					head = ansi.Strip(m.renderLine(i, w))
				}
			}
			if !strings.Contains(head, "Closed") {
				t.Errorf("width %d (selected %v): active tab missing: %q", w, sel, head)
			}
		}
	}
}

func TestClosedMoreLineHoldsCursor(t *testing.T) {
	p1, p2 := closedDirs(t)
	f := newClosedFixture(t, manyClosed(15, p1))
	m := openClosedTab(t, loadClosed(t, closedModel(t, p1, p2)), "s1")
	more := func(m FleetModel) bool { return m.selectedClosedMore() }
	// j from the last closed row lands on the more line, and k comes back.
	selectClosed(t, &m, "@109")
	m, _ = pressHub(m, "j")
	if !more(m) {
		t.Fatalf("j from the tenth row: cursor on %v", m.lines[m.splitPane.Cursor()].kind)
	}
	m, _ = pressHub(m, "j")
	if l := m.lines[m.splitPane.Cursor()]; l.kind != fleetLineHeader || l.group.Session != "s2" {
		t.Fatalf("j from the more line: %v", l.kind)
	}
	m, _ = pressHub(m, "k")
	if !more(m) {
		t.Fatal("k from the next header did not land on the more line")
	}
	m, _ = pressHub(m, "k")
	if r := m.selectedClosed(); r == nil || r.WindowID != "@109" {
		t.Fatalf("k from the more line: %+v", r)
	}
	m, _ = pressHub(m, "j")
	// Relayouts: an identical read, then a changed one, and a reload.
	m = loadClosed(t, m)
	if !more(m) {
		t.Error("cursor left the more line on an identical read")
	}
	f.recs = append(slices.Clone(f.recs), closedlog.Record{ClosedAt: time.Date(2026, 11, 20, 11, 0, 0, 0, time.UTC), WindowID: "@300", ProjectDir: p1, SessionID: "u300"})
	m = loadClosed(t, m)
	if !more(m) {
		t.Error("cursor left the more line on a changed read")
	}
	next, _ := m.Update(fleetLoadedMsg{groups: m.groups})
	if m = next.(FleetModel); !more(m) {
		t.Error("cursor left the more line on a reload")
	}
	if got := ansi.Strip(m.renderLine(m.splitPane.Cursor(), 60)); !strings.HasPrefix(got, "▎") || !strings.Contains(got, "show") {
		t.Errorf("more line = %q (no stripe)", got)
	}
}

func TestClosedTabSearchIgnoresMatchingSchedule(t *testing.T) {
	p1, p2 := closedDirs(t)
	recs := []closedlog.Record{
		{ClosedAt: time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC), WindowID: "@1", ProjectDir: p1, ShortTitle: "Review Orders", SessionID: "a"},
		{ClosedAt: time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC), WindowID: "@2", ProjectDir: p1, ShortTitle: "Review Auth", SessionID: "b"},
		{ClosedAt: time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC), WindowID: "@3", ProjectDir: p1, ShortTitle: "Other", SessionID: "c"},
	}
	newClosedFixture(t, recs)
	m := loadClosed(t, closedModel(t, p1, p2))
	m.sched.loaded = true
	m.sched.ov = cronedit.Overview{SchedulerInstalled: true, Enabled: true, Jobs: []cronedit.Status{
		{Name: "review-babysit", Enabled: true, Job: cron.Job{Name: "review-babysit", Dir: p1, Schedule: "0 * * * *"}},
	}}
	m.rebuildLines()
	m = openClosedTab(t, m, "s1")
	m = searchFor(t, m, "review")
	var closed, jobs int
	for _, l := range m.lines {
		switch l.kind {
		case fleetLineClosed:
			closed++
		case fleetLineSchedule:
			jobs++
		}
	}
	if closed != 2 || jobs != 0 {
		t.Errorf("closed rows = %d, jobs = %d; want 2 and 0 (%v)", closed, jobs, closedKeys(m))
	}
	if n := m.searchMatchCount(); n != 2 {
		t.Errorf("match count = %d, want 2", n)
	}
}

func TestClosedStatusLineShape(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	c := &hubClosed{At: now.Add(-14 * time.Minute), Done: true, Agent: "go-engineer", Title: "Webhook Retry Backoff"}
	if got := ansi.Strip(hubClosedLine(c, 80, now)); strings.TrimRight(got, " ") != " ✓ CLOSED 14m  Webhook Retry Backoff  go-engineer" {
		t.Errorf("line = %q", got)
	}
	c2 := &hubClosed{At: now.Add(-2 * time.Hour), Agent: "code-reviewer", Title: "Review Orders Pagination And Cursor Stability Under Load"}
	if got := ansi.Strip(hubClosedLine(c2, 70, now)); !strings.HasPrefix(got, " ○ CLOSED  2h  Review") || !strings.HasSuffix(strings.TrimRight(got, " "), "code-reviewer") || strings.Contains(got, "resume") {
		t.Errorf("line = %q", got)
	}
	// Narrow: the agent goes once the title would drop under 12 columns; the badge stays.
	got := ansi.Strip(hubClosedLine(c2, 36, now))
	if strings.Contains(got, "code-reviewer") || !strings.HasPrefix(got, " ○ CLOSED  2h") || lipgloss.Width(got) > 36 {
		t.Errorf("narrow line = %q", got)
	}
}

func TestGroupHeaderNeverOverflowsOrClipsRightSide(t *testing.T) {
	p1, p2 := closedDirs(t)
	newClosedFixture(t, closedRecs(t, p1, p2))
	m := closedModel(t, p1, p2)
	m.groups[0].RuntimeDir = filepath.Join(p1, ".agentctl")
	w1 := testRow("w", "s1", "working", "")
	w1.WindowID = "@3"
	m.groups[0].Rows = append(m.groups[0].Rows, w1)
	m.groups[1].RuntimeDir = filepath.Join(p2, ".agentctl")
	m = loadClosed(t, m)
	m.sched.loaded = true
	m.sched.ov = cronedit.Overview{SchedulerInstalled: true, Enabled: true, Jobs: []cronedit.Status{
		{Name: "nightly", Enabled: true, Job: cron.Job{Name: "nightly", Dir: p1, Schedule: "0 * * * *"}},
		{Name: "weekly", Enabled: true, Job: cron.Job{Name: "weekly", Dir: p1, Schedule: "0 9 * * 1"}},
	}}
	m.applyArtifacts(fleetArtifactsMsg{stamp: time.Now(), list: []artifacts.Meta{{ID: "a1", Title: "Report", ProjectDir: p1}}})
	m.rebuildLines()
	for _, w := range []int{80, 56, 44} {
		for _, sel := range []bool{false, true} {
			for _, tab := range []fleetTab{tabKindSessions, tabKindSched, tabKindArtifacts, tabKindClosed} {
				for gi, g := range m.groups {
					key := m.schedGroupKeys()[gi]
					if gi == 1 && tab != tabKindClosed && tab != tabKindSessions {
						continue // p2 has only Sessions and Closed
					}
					m.setTab(key, tab)
					m.rebuildLines()
					idx := -1
					for i, l := range m.lines {
						if l.kind == fleetLineHeader && l.group.Session == g.Session {
							idx = i
						}
					}
					if sel {
						m.selectLine(idx)
					} else {
						closedSelectHeader(t, &m, "s2")
						if gi == 1 {
							closedSelectHeader(t, &m, "s1")
						}
					}
					head := ansi.Strip(m.renderLine(idx, w))
					name := fmt.Sprintf("w=%d sel=%v tab=%d %s: %q", w, sel, tab, g.Session, head)
					if got := lipgloss.Width(head); got > w {
						t.Errorf("%s: %d wide", name, got)
					}
					want := map[string]int{"○ 1": 1}
					if gi == 0 {
						want["● 1"] = 1
					}
					for c := range want {
						if !strings.Contains(head, c) {
							t.Errorf("%s: lost count %q", name, c)
						}
					}
					if strings.Contains(head, "+") && !strings.Contains(head, "+ new") && !strings.Contains(head, "+1") && !strings.Contains(head, "+2") && !strings.Contains(head, "+3") {
						t.Errorf("%s: clipped + new", name)
					}
					if strings.Contains(head, "…") && strings.Contains(head, "Sessi…") {
						t.Errorf("%s: clipped label", name)
					}
				}
			}
		}
	}
}

// closedBtnLine is the screen row of the closed line with windowID, and the
// rendered row.
func closedBtnLine(t *testing.T, m FleetModel, windowID string) (y, idx int) {
	t.Helper()
	for i, l := range m.lines {
		if l.kind == fleetLineClosed && l.closed.WindowID == windowID {
			row := 0
			for j := m.scrollOffset; j < i; j++ {
				row += m.lineHeight(j, m.listColWidth())
			}
			return m.fleetListTop() + row, i
		}
	}
	t.Fatalf("no closed line %s", windowID)
	return 0, 0
}

func closedBtnX(t *testing.T, m FleetModel, idx int) int {
	t.Helper()
	l := m.lines[idx]
	_, _, sp, _ := closedLayout(l, m.listColWidth(), true, m.resuming[l.closed.Key()])
	if sp[1] == 0 {
		t.Fatal("no button span")
	}
	return sp[0]
}

func TestClosedResumeButtonDrawnOnSelectedOrHovered(t *testing.T) {
	_, m, _, _ := closedSetup(t)
	m = openClosedTab(t, m, "s1")
	selectClosed(t, &m, "@5")
	_, sel := closedBtnLine(t, m, "@5")
	if got := ansi.Strip(m.renderLine(sel, 95)); !strings.Contains(got, closedBtnResume+"  #1") {
		t.Errorf("selected row = %q", got)
	}
	// Select the other row: @5 is now neither selected nor hovered.
	selectClosed(t, &m, "@7")
	if got := ansi.Strip(m.renderLine(sel, 95)); strings.Contains(got, "⏎") || !strings.Contains(got, "#1") {
		t.Errorf("unselected row = %q", got)
	}
	m.hover = fleetHover{line: sel, reg: fleetHoverClosed}
	if got := ansi.Strip(m.renderLine(sel, 95)); !strings.Contains(got, closedBtnResume+"  #1") {
		t.Errorf("hovered row = %q", got)
	}
}

func TestClosedResumeButtonClick(t *testing.T) {
	f, m, p1, _ := closedSetup(t)
	m = openClosedTab(t, m, "s1")
	selectClosed(t, &m, "@5")
	// A click elsewhere on the row only selects.
	oy, oidx := closedBtnLine(t, m, "@7")
	next, cmd := m.Update(tea.MouseClickMsg{X: 8, Y: oy, Button: tea.MouseLeft})
	m = next.(FleetModel)
	if cmd != nil && len(f.calls) != 0 {
		t.Fatalf("elsewhere click resumed: %+v", f.calls)
	}
	if m.splitPane.Cursor() != oidx {
		t.Errorf("cursor = %d, want %d", m.splitPane.Cursor(), oidx)
	}
	selectClosed(t, &m, "@5")
	y, idx := closedBtnLine(t, m, "@5")
	x := closedBtnX(t, m, idx)

	next, cmd = m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	m = next.(FleetModel)
	if cmd == nil {
		t.Fatalf("no resume command (err %q)", m.jumpErr)
	}
	if !strings.Contains(ansi.Strip(m.renderLine(idx, 95)), closedBtnResuming) {
		t.Errorf("button not resuming: %q", ansi.Strip(m.renderLine(idx, 95)))
	}
	// In flight: another click and ⏎ launch nothing.
	if _, c2 := m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}); c2 != nil {
		t.Error("second click launched again")
	}
	if _, c2 := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter}); c2 != nil {
		t.Error("enter launched again")
	}
	msg, ok := cmd().(fleetLaunchedMsg)
	if !ok || msg.err != nil || msg.resumeKey != m.lines[idx].closed.Key() {
		t.Fatalf("msg = %+v", msg)
	}
	if len(f.calls) != 1 || f.calls[0].SessionID != "u1" || f.calls[0].ProjectDir != p1 {
		t.Errorf("resume calls = %+v", f.calls)
	}
	next, _ = m.Update(msg)
	m = next.(FleetModel)
	if m.resuming[msg.resumeKey] {
		t.Error("in-flight mark not cleared")
	}
}

func TestClosedResumeFailureClearsInFlight(t *testing.T) {
	f, m, _, _ := closedSetup(t)
	_ = f
	fleetResumeRun = func(closedlog.Record, []string) (string, error) { return "", errors.New("boom") }
	m = openClosedTab(t, m, "s1")
	selectClosed(t, &m, "@5")
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(FleetModel)
	msg := cmd().(fleetLaunchedMsg)
	next, _ = m.Update(msg)
	m = next.(FleetModel)
	if len(m.resuming) != 0 || !strings.Contains(m.jumpErr, "boom") {
		t.Errorf("resuming %v, err %q", m.resuming, m.jumpErr)
	}
	if _, c := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter}); c == nil {
		t.Error("retry after failure ignored")
	}
}

func TestClosedResumeButtonUnresumable(t *testing.T) {
	f, m, _, _ := closedSetup(t)
	m = openClosedTab(t, m, "s1")
	selectClosed(t, &m, "@7") // no session ID
	y, idx := closedBtnLine(t, m, "@7")
	row := ansi.Strip(m.renderLine(idx, 95))
	if strings.Contains(row, "⏎") || !strings.Contains(row, "4h") {
		t.Errorf("unresumable row = %q", row)
	}
	if st := m.closedButtonState(idx, true); st.show {
		t.Error("button shown for unresumable record")
	}
	// A click at the right edge only selects; ⏎ says why.
	next, cmd := m.Update(tea.MouseClickMsg{X: m.listColWidth() - 6, Y: y, Button: tea.MouseLeft})
	m = next.(FleetModel)
	if cmd != nil && len(f.calls) != 0 {
		t.Errorf("click launched: %v", f.calls)
	}
	next, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(FleetModel)
	if cmd != nil || len(f.calls) != 0 || !strings.HasPrefix(m.jumpErr, "cannot resume: ") {
		t.Errorf("cmd %v calls %v err %q", cmd, f.calls, m.jumpErr)
	}
	var cant bool
	for _, h := range m.closedHints() {
		cant = cant || h.label == closedCantResume
	}
	if !cant {
		t.Errorf("hints = %v", m.closedHints())
	}
}

func TestClosedResumeButtonRightClickDoesNothing(t *testing.T) {
	_, m, _, _ := closedSetup(t)
	m = openClosedTab(t, m, "s1")
	selectClosed(t, &m, "@5")
	y, idx := closedBtnLine(t, m, "@5")
	x := closedBtnX(t, m, idx)
	if i, a := m.buttonDecision(x, y, tea.MouseRight); i != idx || a != fleetClickIgnore {
		t.Errorf("right click = %d %v, want ignore", i, a)
	}
}

func TestClosedResumeButtonWidths(t *testing.T) {
	_, m, _, _ := closedSetup(t)
	m = openClosedTab(t, m, "s1")
	selectClosed(t, &m, "@5")
	_, idx := closedBtnLine(t, m, "@5")
	l := m.lines[idx]
	for _, w := range []int{95, 56, 44, 30, 27, 24, 20} {
		for _, resuming := range []bool{false, true} {
			got := renderClosedRow(l, true, w, closedBtnState{show: true, resuming: resuming})
			if lw := lipgloss.Width(got); lw > w {
				t.Errorf("width %d resuming %v: row is %d wide", w, resuming, lw)
			}
			_, _, sp, _ := closedLayout(l, w, true, resuming)
			if sp[1] > w-fleetSidebarRightGutter {
				t.Errorf("width %d: span %v overflows", w, sp)
			}
		}
	}
	for _, tt := range []struct {
		w    int
		want string
		not  string
	}{
		{95, "⏎ resume  #1  2h", ""},
		{34, "⏎ resume", "#1"},
		{30, "⏎   2h", "resume"},
		{20, "⏎", "2h"},
	} {
		got := ansi.Strip(renderClosedRow(l, true, tt.w, closedBtnState{show: true}))
		if !strings.Contains(got, tt.want) || (tt.not != "" && strings.Contains(got, tt.not)) {
			t.Errorf("%d: %q (want %q, not %q)", tt.w, got, tt.want, tt.not)
		}
	}
	got := ansi.Strip(renderClosedRow(l, true, 95, closedBtnState{show: true, resuming: true}))
	if !strings.Contains(got, "resuming  #1") || strings.Contains(got, "…") {
		t.Errorf("resuming: %q", got)
	}
}

func TestClosedResumeButtonClickOnHoveredUnselectedRow(t *testing.T) {
	f, m, _, _ := closedSetup(t)
	m = openClosedTab(t, m, "s1")
	selectClosed(t, &m, "@7")
	y, idx := closedBtnLine(t, m, "@5")
	x := closedBtnX(t, m, idx)
	// Not hovered, not selected: no button, so the click only selects.
	if _, a := m.buttonDecision(x, y, tea.MouseLeft); a != fleetClickSelect {
		t.Errorf("no hover: action %v", a)
	}
	next, _ := m.Update(tea.MouseMotionMsg{X: x, Y: y})
	m = next.(FleetModel)
	next, cmd := m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
	m = next.(FleetModel)
	if cmd == nil {
		t.Fatalf("hovered click did not resume (err %q)", m.jumpErr)
	}
	cmd()
	if len(f.calls) != 1 || f.calls[0].WindowID != "@5" {
		t.Errorf("calls = %+v", f.calls)
	}
}
