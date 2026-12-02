package tui

import (
	"os"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/blsmth/agentctl/internal/fleet"
)

// emptyModel is a loaded hub with no sessions whose recent dirs have loaded.
func emptyModel(t *testing.T, w, h int, dirs ...string) FleetModel {
	t.Helper()
	InitStyles()
	m := newFleetModel()
	m.termWidth, m.termHeight = w, h
	m.liveLeft = 0 // the whole width is the panel
	m.configureSplitPane()
	m.loaded = true
	m.rebuildLines()
	m.resolveSelection()
	if dirs != nil {
		m.storeEmptyDirs(dirs)
	}
	return m
}

func emptyPlain(m FleetModel) string { return ansi.Strip(m.render()) }

func TestEmptyRenderWithRecent(t *testing.T) {
	home := t.TempDir()
	stubNewSession(t, "", home)
	ds := mkdirs(t, "alpha", "beta")
	m := emptyModel(t, 200, 30, ds...)
	out := emptyPlain(m)
	for _, want := range []string{"no agentctl sessions running", "start a session in", "1  " + ds[0], "2  " + ds[1], "N  other directory…"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "● 0") {
		t.Errorf("zero counts still shown:\n%s", out)
	}
	if got := strings.Count(m.renderList(), "\n"); got != strings.Count(m.renderList(), "\n") || got < m.visibleLines() {
		t.Errorf("panel does not fill the list area")
	}
}

func TestEmptyRenderLoadingAndNoCandidates(t *testing.T) {
	m := emptyModel(t, 100, 30)
	if out := emptyPlain(m); !strings.Contains(out, "loading recent projects") || !strings.Contains(out, "N  start a session in a directory…") {
		t.Errorf("loading view:\n%s", out)
	}
	m.storeEmptyDirs(nil)
	out := emptyPlain(m)
	if strings.Contains(out, "start a session in\n") || !strings.Contains(out, "N  start a session in a directory…") {
		t.Errorf("no-candidate view:\n%s", out)
	}
}

func TestEmptyRenderNarrowTruncatesFromLeft(t *testing.T) {
	stubNewSession(t, "", "/nohome")
	long := "/very/long/path/that/keeps/going/on/and/on/projects/agentctl-demo"
	m := emptyModel(t, 40, 30, long)
	for i, l := range strings.Split(m.render(), "\n") {
		if w := lipgloss.Width(l); w > 40 {
			t.Errorf("line %d is %d wide: %q", i, w, ansi.Strip(l))
		}
	}
	out := emptyPlain(m)
	if !strings.Contains(out, "…") || !strings.Contains(out, "agentctl-demo") {
		t.Errorf("path not cut from the left:\n%s", out)
	}
}

func TestEmptyRenderShortHeightKeepsAction(t *testing.T) {
	stubNewSession(t, "", t.TempDir())
	ds := mkdirs(t, "a", "b", "c")
	for _, h := range []int{20, 14, 10} {
		m := emptyModel(t, 80, h, ds...)
		out := emptyPlain(m)
		if !strings.Contains(out, "N  other directory…") {
			t.Errorf("h=%d lost the N action:\n%s", h, out)
		}
		if n := strings.Count(m.render(), "\n") + 1; n > h {
			t.Errorf("h=%d: render is %d rows", h, n)
		}
	}
	tall := emptyPlain(emptyModel(t, 200, 40, ds...))
	short := emptyPlain(emptyModel(t, 200, 8, ds...))
	if !strings.Contains(tall, ds[2]) || strings.Contains(short, ds[2]) {
		t.Errorf("recent list should shrink from the bottom before the action")
	}
}

func TestEmptyFooterAndHelpTrimmed(t *testing.T) {
	m := emptyModel(t, 100, 30)
	foot := ansi.Strip(m.footerBody(m.contentWidth()))
	for _, gone := range []string{"j/k", "blocked", "sweep", "close", "⏎"} {
		if strings.Contains(foot, gone) {
			t.Errorf("footer still offers %q: %s", gone, foot)
		}
	}
	for _, want := range []string{"N new session", "q leave", "? more"} {
		if !strings.Contains(foot, want) {
			t.Errorf("footer missing %q: %s", want, foot)
		}
	}
	if n := len(m.helpItems()); n >= len(fleetHelpItems())/2 {
		t.Errorf("help has %d items, want a trimmed set", n)
	}
	m.groups = foldGroups()
	m.rebuildLines()
	if len(m.helpItems()) != len(fleetHelpItems()) || m.emptyState() {
		t.Errorf("normal hub must keep the full help")
	}
}

func TestEmptyCountsHidden(t *testing.T) {
	m := emptyModel(t, 100, 30)
	if got := ansi.Strip(m.renderTitle(m.contentWidth())); strings.TrimSpace(got) != "agentctl hub" {
		t.Errorf("title shows counts: %q", got)
	}
}

func TestEmptyKeysSelectAndOpen(t *testing.T) {
	stubNewSession(t, "", t.TempDir())
	ds := mkdirs(t, "a", "b", "c")
	m := emptyModel(t, 100, 30, ds...)
	m, _ = hubKey(t, m, "j")
	m, _ = hubKey(t, m, "j")
	m, _ = hubKey(t, m, "j")
	m, _ = hubKey(t, m, "j") // clamps
	if m.emptyHl != 2 {
		t.Fatalf("hl = %d, want 2", m.emptyHl)
	}
	m, _ = hubKey(t, m, "k")
	if m.emptyHl != 1 {
		t.Fatalf("hl = %d, want 1", m.emptyHl)
	}
	calls := stubNewSession(t, "", t.TempDir())
	m, cmd := hubKey(t, m, "enter")
	if cmd == nil || m.newSessionOpen() {
		t.Fatalf("enter should start a session: cmd=%v open=%v", cmd, m.newSessionOpen())
	}
	cmd()
	if !slices.Equal(calls.dirs, []string{ds[1]}) {
		t.Errorf("started %v, want [%s]", calls.dirs, ds[1])
	}
}

func TestEmptyNumberKey(t *testing.T) {
	ds := mkdirs(t, "a", "b")
	calls := stubNewSession(t, "", t.TempDir())
	m := emptyModel(t, 100, 30, ds...)
	m, cmd := hubKey(t, m, "2")
	if cmd == nil {
		t.Fatal("no command")
	}
	cmd()
	if !slices.Equal(calls.dirs, []string{ds[1]}) {
		t.Errorf("started %v, want [%s]", calls.dirs, ds[1])
	}
	if _, cmd := hubKey(t, m, "9"); cmd != nil {
		t.Errorf("9 with two entries must do nothing")
	}
}

func TestEmptyEnterWithoutCandidatesOpensPrompt(t *testing.T) {
	stubNewSession(t, "/start", t.TempDir())
	m := emptyModel(t, 100, 30)
	m.storeEmptyDirs(nil)
	m, _ = hubKey(t, m, "enter")
	if !m.newSessionOpen() {
		t.Errorf("enter with nothing listed should open the N prompt")
	}
}

func TestEmptyVanishedDirFallsBackToPrompt(t *testing.T) {
	stubNewSession(t, "", t.TempDir())
	gone := t.TempDir() + "/gone"
	m := emptyModel(t, 100, 30, gone)
	m, cmd := hubKey(t, m, "enter")
	if !m.newSessionOpen() || m.dirPrompt.input.Value() != gone {
		t.Fatalf("want the prompt prefilled with %s, open=%v", gone, m.newSessionOpen())
	}
	if cmd == nil {
		t.Errorf("prompt should load its own candidates")
	}
}

func TestEmptyClick(t *testing.T) {
	stubNewSession(t, "", t.TempDir())
	ds := mkdirs(t, "a", "b")
	calls := stubNewSession(t, "", t.TempDir())
	m := emptyModel(t, 100, 30, ds...)
	rows, top, left, _ := m.emptyPanel(m.contentWidth(), m.visibleLines())
	var y int
	for i, r := range rows {
		if r.idx == 1 {
			y = m.fleetListTop() + top + i
		}
	}
	next, cmd := m.Update(tea.MouseClickMsg{X: left + 1, Y: y, Button: tea.MouseLeft})
	if cmd == nil {
		t.Fatal("click on an entry returned no command")
	}
	_ = next
	cmd()
	if !slices.Equal(calls.dirs, []string{ds[1]}) {
		t.Errorf("started %v, want [%s]", calls.dirs, ds[1])
	}
	if got := m.emptyAt(0, 0); got != -1 {
		t.Errorf("title row hit %d", got)
	}
}

func TestEmptySelectionResetsWhenSessionsAppear(t *testing.T) {
	stubNewSession(t, "", t.TempDir())
	ds := mkdirs(t, "a", "b")
	m := emptyModel(t, 100, 30, ds...)
	m, _ = hubKey(t, m, "j")
	next, _ := m.Update(fleetLoadedMsg{groups: []fleet.Group{foldGroups()[0]}})
	m = next.(FleetModel)
	if m.emptyState() || m.emptyHl != 0 {
		t.Errorf("emptyState=%v hl=%d after a session appeared", m.emptyState(), m.emptyHl)
	}
	// And j now moves the normal cursor, not the panel.
	before := m.emptyHl
	m, _ = hubKey(t, m, "j")
	if m.emptyHl != before {
		t.Errorf("j leaked into the empty selection")
	}
}

func TestEmptyReloadsCandidatesWhenHubGoesEmpty(t *testing.T) {
	stubNewSession(t, "", t.TempDir())
	m := foldModel(t)
	m.emptyLoaded = true
	next, cmd := m.Update(fleetLoadedMsg{})
	m = next.(FleetModel)
	if !m.emptyState() || m.emptyLoaded || cmd == nil {
		t.Errorf("going empty should reload: empty=%v loaded=%v", m.emptyState(), m.emptyLoaded)
	}
}

// TestEmptyDump prints the empty hub for the PR description:
// EMPTY_DUMP=1 go test ./internal/tui -run TestEmptyDump -v
func TestEmptyDump(t *testing.T) {
	if os.Getenv("EMPTY_DUMP") == "" {
		t.Skip("set EMPTY_DUMP=1 to print the empty hub")
	}
	stubNewSession(t, "", "/Users/me")
	for _, wh := range [][2]int{{100, 20}, {44, 20}, {44, 9}} {
		w := wh[0]
		m := emptyModel(t, w, wh[1], "/Users/me/code/agentctl", "/Users/me/code/blog", "/Users/me/work/client-site/some/deep/dir")
		t.Logf("width %d:\n%s", w, emptyPlain(m))
	}
}

func TestEmptyShortPaneKeepsEntriesBeforeHeading(t *testing.T) {
	stubNewSession(t, "", "/h")
	m := emptyModel(t, 200, 9, "/h/a", "/h/b", "/h/c", "/h/d", "/h/e")
	out := emptyPlain(m)
	if !strings.Contains(out, "1  ~") && !strings.Contains(out, "/h/a") {
		t.Fatalf("no entries:\n%s", out)
	}
	if !strings.Contains(out, "N  other directory…") || strings.Contains(out, "no agentctl sessions running") {
		t.Errorf("title should go before entries and N stay:\n%s", out)
	}
}

func TestEmptyFooterWithRecent(t *testing.T) {
	stubNewSession(t, "", "/h")
	m := emptyModel(t, 100, 30, "/h/a")
	foot := ansi.Strip(m.footerBody(m.contentWidth()))
	for _, want := range []string{"j/k move", "⏎ start", "q leave", "? more"} {
		if !strings.Contains(foot, want) {
			t.Errorf("footer missing %q: %s", want, foot)
		}
	}
}
