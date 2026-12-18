package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

func upd(t *testing.T, m FleetModel, msg tea.Msg) FleetModel {
	t.Helper()
	next, _ := m.Update(msg)
	return next.(FleetModel)
}

func TestUnchangedLoadSkipsRebuild(t *testing.T) {
	m := foldModel(t)
	m = upd(t, m, fleetLoadedMsg{groups: foldGroups()}) // first load after setup: full path
	gen := m.rc.gen
	before := &m.lines[0]
	m = upd(t, m, fleetLoadedMsg{groups: foldGroups()})
	if m.rc.gen != gen {
		t.Errorf("equal fleet bumped gen %d -> %d", gen, m.rc.gen)
	}
	if &m.lines[0] != before {
		t.Error("equal fleet rebuilt lines")
	}
	changed := foldGroups()
	changed[0].Rows[0].State = "blocked"
	m = upd(t, m, fleetLoadedMsg{groups: changed})
	if m.rc.gen == gen {
		t.Error("changed fleet did not bump gen")
	}
}

func TestViewIsCachedUntilStateChanges(t *testing.T) {
	m := foldModel(t)
	m = upd(t, m, fleetLoadedMsg{groups: foldGroups()})
	a := m.View().Content
	n := m.rc.renders
	if b := m.View().Content; b != a || m.rc.renders != n {
		t.Fatalf("second View re-rendered (renders %d -> %d)", n, m.rc.renders)
	}
	m = upd(t, m, fleetLoadedMsg{groups: foldGroups()}) // no-op message
	_ = m.View()
	if m.rc.renders != n {
		t.Errorf("no-op load re-rendered (renders %d -> %d)", n, m.rc.renders)
	}
	for name, msg := range map[string]tea.Msg{
		"resize": tea.WindowSizeMsg{Width: 90, Height: 30},
		"key":    tea.KeyPressMsg{Code: tea.KeyDown},
		"motion": tea.MouseMotionMsg{X: 5, Y: 6},
		"tick":   fleetTickMsg{},
	} {
		g := m.rc.gen
		m = upd(t, m, msg)
		if m.rc.gen == g {
			t.Errorf("%s did not bump the generation", name)
		}
		r := m.rc.renders
		_ = m.View()
		if m.rc.renders != r+1 {
			t.Errorf("%s: View did not redraw", name)
		}
	}
}

func TestNoopMessagesKeepCache(t *testing.T) {
	m := foldModel(t)
	m = upd(t, m, fleetServeProbedMsg{})
	m = upd(t, m, fleetClosedLoadedMsg{}) // first load marks closed as loaded
	for name, msg := range map[string]tea.Msg{
		"serve probe":   fleetServeProbedMsg{},
		"artifacts":     fleetArtifactsMsg{unchanged: true},
		"viewer":        fleetViewerMsg{},
		"closed (none)": fleetClosedLoadedMsg{},
		"remote (none)": fleetRemoteLoadedMsg{},
	} {
		_ = m.View()
		g := m.rc.gen
		m = upd(t, m, msg)
		if m.rc.gen != g {
			t.Errorf("%s bumped the generation", name)
		}
	}
}

func TestTickAdvancesRelativeTime(t *testing.T) {
	m := foldModel(t)
	_ = m.View()
	g := m.rc.gen
	m = upd(t, m, fleetTickMsg{})
	if m.rc.gen == g {
		t.Fatal("tick must invalidate the cached view so ages advance")
	}
}
