package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/blsmth/agentctl/internal/fleet"
)

// stubHarnessLaunch records the harness each hub launch asked for and installs
// preflight (missing lists the harnesses that fail it).
func stubHarnessLaunch(t *testing.T, missing ...string) *[]string {
	t.Helper()
	origL, origP := fleetLaunch, fleetHarnessPreflight
	t.Cleanup(func() { fleetLaunch, fleetHarnessPreflight = origL, origP })
	var got []string
	fleetLaunch = func(g fleet.Group, h string) tea.Cmd {
		got = append(got, h)
		return func() tea.Msg { return fleetLaunchedMsg{session: g.Session} }
	}
	fleetHarnessPreflight = func(n string) error {
		if slices.Contains(missing, n) {
			return errors.New("not installed")
		}
		return nil
	}
	return &got
}

func keyMsg(key string) tea.KeyPressMsg {
	switch key {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "right":
		return tea.KeyPressMsg{Code: tea.KeyRight}
	case "left":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	}
	return tea.KeyPressMsg{Code: rune(key[0]), Text: key}
}

func hubPress(t *testing.T, m FleetModel, keys ...string) (FleetModel, tea.Cmd) {
	t.Helper()
	var cmd tea.Cmd
	for _, k := range keys {
		var next tea.Model
		next, cmd = m.Update(keyMsg(k))
		m = next.(FleetModel)
	}
	return m, cmd
}

func TestFleetLaunchArgsHarness(t *testing.T) {
	tests := []struct {
		harness string
		want    []string
	}{
		{"", []string{"launch", "--background", "--permission-mode", "auto"}},
		{"claude", []string{"launch", "--background", "--permission-mode", "auto"}},
		{"codex", []string{"launch", "--background", "--permission-mode", "auto", "--harness", "codex"}},
		{"pi", []string{"launch", "--background", "--permission-mode", "auto", "--harness", "pi"}},
	}
	for _, tt := range tests {
		t.Run(tt.harness, func(t *testing.T) {
			if got := fleetLaunchArgs(tt.harness); !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestHarnessStepKeys(t *testing.T) {
	tests := []struct {
		name    string
		keys    []string
		missing []string
		want    []string // harness values passed to fleetLaunch
		armed   bool
	}{
		{"enter enter launches claude", []string{"enter", "enter"}, nil, []string{""}, false},
		{"a a launches claude", []string{"a", "a"}, nil, []string{""}, false},
		{"right enter is codex", []string{"a", "right", "enter"}, nil, []string{"codex"}, false},
		{"two right is pi", []string{"a", "right", "right", "enter"}, nil, []string{"pi"}, false},
		{"left wraps to pi", []string{"a", "left", "enter"}, nil, []string{"pi"}, false},
		{"digit picks", []string{"a", "2"}, nil, []string{"codex"}, false},
		{"missing codex is inert", []string{"a", "2"}, []string{"codex"}, nil, true},
		{"arrows skip a missing codex", []string{"a", "right", "enter"}, []string{"codex"}, []string{"pi"}, false},
		{"left skips a missing codex", []string{"a", "left", "left", "enter"}, []string{"codex"}, []string{""}, false},
		{"esc goes back", []string{"a", "esc"}, nil, nil, true},
		{"esc esc cancels", []string{"a", "esc", "esc"}, nil, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := stubHarnessLaunch(t, tt.missing...)
			m := armedHeaderModel(t)
			m, _ = hubPress(t, m, tt.keys...)
			if !slices.Equal(*got, tt.want) {
				t.Errorf("launched %v, want %v", *got, tt.want)
			}
			if m.newArmed() != tt.armed {
				t.Errorf("armed = %v, want %v", m.newArmed(), tt.armed)
			}
		})
	}
	t.Run("inert pick says why", func(t *testing.T) {
		stubHarnessLaunch(t, "codex")
		m, _ := hubPress(t, armedHeaderModel(t), "a", "2")
		if !strings.Contains(m.jumpErr, "codex not installed: install Codex CLI or pick claude") {
			t.Errorf("jumpErr = %q", m.jumpErr)
		}
	})
	t.Run("esc back returns to first step", func(t *testing.T) {
		stubHarnessLaunch(t)
		m, _ := hubPress(t, armedHeaderModel(t), "a", "right", "esc")
		if m.newHarness || m.newHarnessHL != 0 {
			t.Errorf("step=%v hl=%d", m.newHarness, m.newHarnessHL)
		}
		if f := ansi.Strip(m.renderFooter(80)); !strings.Contains(f, "esc cancel") {
			t.Errorf("footer = %q", f)
		}
	})
}

func TestHarnessPreflightRunsOncePerStep(t *testing.T) {
	stubHarnessLaunch(t)
	calls := 0
	fleetHarnessPreflight = func(string) error { calls++; return nil }
	m, _ := hubPress(t, armedHeaderModel(t), "a")
	m.termWidth = 80
	m.configureSplitPane()
	for range 3 {
		m.renderLine(0, m.listColWidth())
		m, _ = hubPress(t, m, "right")
	}
	if calls != len(harnessChoices()) {
		t.Errorf("preflight ran %d times, want %d", calls, len(harnessChoices()))
	}
}

func TestHarnessStepMouse(t *testing.T) {
	setup := func(t *testing.T, missing ...string) (FleetModel, *[]string) {
		got := stubHarnessLaunch(t, missing...)
		m := armedHeaderModel(t)
		m, _ = hubPress(t, m, "a")
		return m, got
	}
	click := func(m FleetModel, x int) (FleetModel, bool) {
		next, cmd := m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: x, Y: 2})
		return next.(FleetModel), cmd != nil
	}
	t.Run("agent click opens step", func(t *testing.T) {
		stubHarnessLaunch(t)
		m := armedHeaderModel(t)
		_, agent, _ := m.selectorSpans(m.groups[0])
		got, cmd := click(m, agent[0])
		if cmd || !got.newHarness || !got.newArmed() {
			t.Errorf("cmd=%v step=%v armed=%v", cmd, got.newHarness, got.newArmed())
		}
	})
	for i, want := range []string{"", "codex", "pi"} {
		t.Run("click "+harnessChoices()[i], func(t *testing.T) {
			m, got := setup(t)
			sp := m.pointerHeaderSpans(m.groups[0], m.listColWidth()).harness
			next, cmd := click(m, sp[i][0])
			if !cmd || next.newArmed() || !slices.Equal(*got, []string{want}) {
				t.Errorf("cmd=%v armed=%v launched=%v", cmd, next.newArmed(), *got)
			}
		})
	}
	t.Run("dimmed click is inert", func(t *testing.T) {
		m, got := setup(t, "pi")
		sp := m.pointerHeaderSpans(m.groups[0], m.listColWidth()).harness
		next, cmd := click(m, sp[2][0])
		if cmd || len(*got) != 0 || !next.newArmed() || !strings.Contains(next.jumpErr, "pi not installed") {
			t.Errorf("cmd=%v launched=%v armed=%v err=%q", cmd, *got, next.newArmed(), next.jumpErr)
		}
	})
	t.Run("elsewhere cancels", func(t *testing.T) {
		m, got := setup(t)
		next, _ := click(m, 5)
		if next.newArmed() || len(*got) != 0 {
			t.Errorf("armed=%v launched=%v", next.newArmed(), *got)
		}
	})
}

func TestHarnessStepRenderingAndReload(t *testing.T) {
	for _, width := range []int{30, 44, 80, 120} {
		stubHarnessLaunch(t, "pi")
		m := armedHeaderModel(t)
		m, _ = hubPress(t, m, "a")
		m.termWidth = width
		m.configureSplitPane()
		cw := m.listColWidth()
		out := m.renderLine(0, cw)
		plain := strings.TrimRight(ansi.Strip(out), " ")
		if !strings.HasSuffix(plain, "claude"+fleetSelSep+"codex"+fleetSelSep+"pi") {
			t.Errorf("width %d: step truncated: %q", width, plain)
		}
		sp := m.pointerHeaderSpans(m.groups[0], cw).harness
		runes := []rune(ansi.Strip(out))
		for i, n := range harnessChoices() {
			if got := string(runes[sp[i][0]:sp[i][1]]); got != n {
				t.Errorf("width %d: span %d = %q, want %q", width, i, got, n)
			}
		}
	}
	t.Run("reload cancels the step", func(t *testing.T) {
		stubHarnessLaunch(t)
		m, _ := hubPress(t, armedHeaderModel(t), "a")
		m.groups = m.groups[1:]
		m.rebuildLines()
		m.validateNew()
		if m.newArmed() || m.newHarness || m.newHarnessOK != nil {
			t.Errorf("armed=%v step=%v", m.newArmed(), m.newHarness)
		}
	})
}

func TestHarnessStepHighlightAndFooter(t *testing.T) {
	stubHarnessLaunch(t, "codex")
	m, _ := hubPress(t, armedHeaderModel(t), "a", "right")
	if m.newHarnessHL != 2 {
		t.Errorf("highlight = %d, want pi (2)", m.newHarnessHL)
	}
	f := ansi.Strip(m.renderFooter(120))
	if !strings.Contains(f, "codex not installed") || !strings.Contains(f, "1-3 pick") {
		t.Errorf("footer = %q", f)
	}
}
