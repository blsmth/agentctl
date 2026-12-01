package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/blsmth/agentctl/internal/sweeprun"
	"github.com/blsmth/agentctl/internal/tmux"
)

// sweepCall is one stubbed sweep subprocess run.
type sweepCall struct {
	target sweeprun.Target
	dryRun bool
}

// stubSweep replaces the sweep subprocess seam. preview and apply are the
// reports (or errors) the stub returns.
type stubSweep struct {
	mu       sync.Mutex
	calls    []sweepCall
	preview  sweeprun.Report
	apply    sweeprun.Report
	errPrev  error
	errApply error
}

func installSweepStub(t *testing.T) *stubSweep {
	t.Helper()
	s := &stubSweep{}
	orig := fleetSweep
	t.Cleanup(func() { fleetSweep = orig })
	fleetSweep = func(_ context.Context, tg sweeprun.Target, dryRun bool) (sweeprun.Report, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.calls = append(s.calls, sweepCall{tg, dryRun})
		if dryRun {
			r := s.preview
			r.Session, r.DryRun = tg.Session, true
			return r, s.errPrev
		}
		r := s.apply
		r.Session = tg.Session
		return r, s.errApply
	}
	return s
}

func (s *stubSweep) all() []sweepCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sweepCall(nil), s.calls...)
}

func rows(names ...string) []sweeprun.Row {
	out := make([]sweeprun.Row, len(names))
	for i, n := range names {
		out[i] = sweeprun.Row{Name: n, WindowID: "@" + n}
	}
	return out
}

// runSweepCmd runs a cmd that must be a sweep and feeds its message back.
func runSweepCmd(t *testing.T, m FleetModel, cmd tea.Cmd) (FleetModel, tea.Cmd) {
	t.Helper()
	if cmd == nil {
		t.Fatal("expected a sweep command")
	}
	msg, ok := cmd().(fleetSweptMsg)
	if !ok {
		t.Fatal("command did not produce a fleetSweptMsg")
	}
	next, after := m.Update(msg)
	return next.(FleetModel), after
}

func sweepKey(m FleetModel, key string) (FleetModel, tea.Cmd) {
	var msg tea.KeyPressMsg
	if len(key) == 1 {
		msg = tea.KeyPressMsg{Code: rune(key[0]), Text: key}
	} else if key == "esc" {
		msg = tea.KeyPressMsg{Code: tea.KeyEscape}
	}
	next, cmd := m.Update(msg)
	return next.(FleetModel), cmd
}

func footerText(m FleetModel) string {
	return ansi.Strip(m.footerBody(m.contentWidth()))
}

func TestSweepHubSessionMatchesTmux(t *testing.T) {
	if sweeprun.HubSession != tmux.HubSessionName {
		t.Fatalf("sweeprun.HubSession = %q, tmux.HubSessionName = %q", sweeprun.HubSession, tmux.HubSessionName)
	}
}

func TestGroupCanSweep(t *testing.T) {
	m := buttonTestModel(t)
	if !groupCanSweep(m.groups[0]) || !groupCanSweep(m.groups[1]) {
		t.Error("groups with a runtime dir should be sweepable")
	}
	g := m.groups[0]
	g.RuntimeDir = ""
	if groupCanSweep(g) {
		t.Error("group without runtime dir is sweepable")
	}
	g = m.groups[0]
	g.Session = tmux.HubSessionName
	if groupCanSweep(g) {
		t.Error("the hub session is sweepable")
	}
}

// markSweepable makes the first group's row b done, so its header offers
// "sweep 1".
func markSweepable(m *FleetModel) {
	m.groups[0].Rows[1].Done = true
	m.rebuildLines()
	m.resolveSelection()
}

func TestHeaderNewOnlySelectedOrHovered(t *testing.T) {
	m := buttonTestModel(t)
	m.selectLine(3) // a row: the header is neither selected nor hovered
	cw := m.listColWidth()
	g := m.lines[0].group
	tests := []struct {
		name     string
		selected bool
		hover    fleetHoverRegion
		want     bool
	}{
		{"plain", false, fleetHoverNone, false},
		{"selected", true, fleetHoverNone, true},
		{"hovered", false, fleetHoverHeader, true},
		{"hovering the name", false, fleetHoverFold, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hdr := ansi.Strip(m.renderGroupHeaderHover(g, tt.selected, tt.hover, cw))
			if got := strings.Contains(hdr, fleetNewLabel); got != tt.want {
				t.Errorf("shows + new = %v, want %v: %q", got, tt.want, hdr)
			}
		})
	}
	// Hit testing lays the header out as drawn under the pointer: "+ new"
	// is there, so its columns click.
	span := m.headerNewSpan(g, cw)
	if span[1] != cw-fleetSidebarRightGutter || span[1]-span[0] != len(fleetNewLabel) {
		t.Errorf("new span = %v", span)
	}
	if _, a := m.buttonDecision(span[0], 2, tea.MouseLeft); a != fleetClickNew {
		t.Errorf("click on + new = %v", a)
	}
	if h := m.hoverAt(span[0]-5, 2); h.reg != fleetHoverHeader || h.line != 0 {
		t.Errorf("hover on the header body = %+v", h)
	}
}

func TestSweepKeyPreviewThenApply(t *testing.T) {
	stub := installSweepStub(t)
	stub.preview = sweeprun.Report{Closed: rows("a", "b"), Attention: rows("c"), InProgress: rows("d")}
	stub.apply = sweeprun.Report{Closed: rows("a")}
	m := buttonTestModel(t)
	m.selectLine(0)

	m, cmd := sweepKey(m, fleetSweepKey)
	if m.sweepBusy != "s1" || !strings.Contains(m.infoMsg, "checking what to sweep") {
		t.Fatalf("busy=%q info=%q", m.sweepBusy, m.infoMsg)
	}
	// A second press while the preview runs starts nothing.
	m2, again := sweepKey(m, fleetSweepKey)
	if again != nil {
		t.Error("second sweep started while one is running")
	}
	m = m2
	m, _ = runSweepCmd(t, m, cmd)
	if !m.sweepArmed() || m.sweepBusy != "" {
		t.Fatalf("preview should arm the confirm: armed=%v busy=%q", m.sweepArmed(), m.sweepBusy)
	}
	want := "sweep s1: close 2 (a, b), 1 needs attention, 1 in progress  y/n"
	if got := m.sweepPrompt(200); got != want {
		t.Errorf("prompt %q, want %q", got, want)
	}
	if f := footerText(m); !strings.Contains(f, "sweep s1: close 2") || !strings.Contains(f, "  y/n") {
		t.Errorf("footer %q lacks the prompt", f)
	}
	if got := m.sweepPrompt(20); lipgloss.Width(got) > 20 || !strings.HasSuffix(got, "y/n") {
		t.Errorf("narrow prompt %q", got)
	}
	if f := footerText(m); !strings.Contains(f, "y sweep") || !strings.Contains(f, "n cancel") {
		t.Errorf("footer hints %q", f)
	}

	m, cmd = sweepKey(m, "y")
	if m.sweepArmed() || m.sweepBusy != "s1" || !strings.Contains(m.infoMsg, "sweeping s1") {
		t.Fatalf("after y: armed=%v busy=%q info=%q", m.sweepArmed(), m.sweepBusy, m.infoMsg)
	}
	m, reload := runSweepCmd(t, m, cmd)
	if !m.infoOK || m.infoMsg != "swept 1 in s1" || reload == nil {
		t.Errorf("after apply: info=%q ok=%v reload=%v", m.infoMsg, m.infoOK, reload != nil)
	}
	calls := stub.all()
	if len(calls) != 2 || !calls[0].dryRun || calls[1].dryRun {
		t.Fatalf("calls = %+v", calls)
	}
	wantT := sweeprun.Target{Session: "s1", RuntimeDir: "/p/one/.agentctl", ProjectDir: "/p/one"}
	if calls[0].target != wantT || calls[1].target != wantT {
		t.Errorf("targets = %+v, want %+v", calls, wantT)
	}
}

func TestSweepCancel(t *testing.T) {
	for _, key := range []string{"n", "esc", "j", "k"} {
		t.Run(key, func(t *testing.T) {
			stub := installSweepStub(t)
			stub.preview = sweeprun.Report{Closed: rows("a")}
			m := buttonTestModel(t)
			m.selectLine(0)
			m, cmd := sweepKey(m, fleetSweepKey)
			m, _ = runSweepCmd(t, m, cmd)
			if !m.sweepArmed() {
				t.Fatal("not armed")
			}
			m, cmd = sweepKey(m, key)
			if m.sweepArmed() {
				t.Error("still armed")
			}
			if cmd != nil {
				if _, isSweep := cmd().(fleetSweptMsg); isSweep {
					t.Error("cancel key applied the sweep")
				}
			}
			if n := len(stub.all()); n != 1 {
				t.Errorf("%d sweep runs, want only the preview", n)
			}
		})
	}
}

func TestSweepNothingToSweep(t *testing.T) {
	stub := installSweepStub(t)
	stub.preview = sweeprun.Report{Attention: rows("c", "d")}
	m := buttonTestModel(t)
	m.selectLine(0)
	m, cmd := sweepKey(m, fleetSweepKey)
	m, _ = runSweepCmd(t, m, cmd)
	if m.sweepArmed() {
		t.Error("nothing to close armed a confirm")
	}
	if want := "sweep s1: nothing to sweep (2 need attention)"; m.infoMsg != want {
		t.Errorf("info = %q, want %q", m.infoMsg, want)
	}
	// y now does nothing sweep-related.
	m, cmd = sweepKey(m, "y")
	if cmd != nil || len(stub.all()) != 1 {
		t.Error("y without an armed confirm ran a sweep")
	}
}

func TestSweepErrors(t *testing.T) {
	t.Run("preview fails", func(t *testing.T) {
		stub := installSweepStub(t)
		stub.errPrev = errors.New(`sweep s1: no tmux session "s1"`)
		m := buttonTestModel(t)
		m.selectLine(0)
		m, cmd := sweepKey(m, fleetSweepKey)
		m, _ = runSweepCmd(t, m, cmd)
		if m.sweepArmed() || m.sweepBusy != "" || !strings.Contains(m.jumpErr, "no tmux session") || m.infoMsg != "" {
			t.Errorf("armed=%v busy=%q err=%q info=%q", m.sweepArmed(), m.sweepBusy, m.jumpErr, m.infoMsg)
		}
	})
	t.Run("apply fails", func(t *testing.T) {
		stub := installSweepStub(t)
		stub.preview = sweeprun.Report{Closed: rows("a")}
		stub.errApply = errors.New("sweep s1: exit status 1")
		m := buttonTestModel(t)
		m.selectLine(0)
		m, cmd := sweepKey(m, fleetSweepKey)
		m, _ = runSweepCmd(t, m, cmd)
		m, cmd = sweepKey(m, "y")
		m, _ = runSweepCmd(t, m, cmd)
		if m.sweepBusy != "" || !strings.Contains(m.jumpErr, "exit status 1") {
			t.Errorf("busy=%q err=%q", m.sweepBusy, m.jumpErr)
		}
	})
	t.Run("a window fails to close", func(t *testing.T) {
		stub := installSweepStub(t)
		stub.preview = sweeprun.Report{Closed: rows("a", "b")}
		stub.apply = sweeprun.Report{Closed: []sweeprun.Row{{Name: "a"}, {Name: "b", Errors: []string{"kill failed"}}}}
		m := buttonTestModel(t)
		m.selectLine(0)
		m, cmd := sweepKey(m, fleetSweepKey)
		m, _ = runSweepCmd(t, m, cmd)
		m, cmd = sweepKey(m, "y")
		m, _ = runSweepCmd(t, m, cmd)
		if want := "swept 1 in s1; 1 failed: b: kill failed"; m.jumpErr != want {
			t.Errorf("err = %q, want %q", m.jumpErr, want)
		}
	})
	t.Run("session gone before apply", func(t *testing.T) {
		stub := installSweepStub(t)
		stub.preview = sweeprun.Report{Closed: rows("a")}
		m := buttonTestModel(t)
		m.selectLine(0)
		m, cmd := sweepKey(m, fleetSweepKey)
		m, _ = runSweepCmd(t, m, cmd)
		m.groups = m.groups[1:] // the session died; no reload yet
		m, cmd = sweepKey(m, "y")
		if cmd != nil || !strings.Contains(m.jumpErr, "gone") || len(stub.all()) != 1 {
			t.Errorf("cmd=%v err=%q calls=%d", cmd != nil, m.jumpErr, len(stub.all()))
		}
	})
}

func TestSweepPreviewDroppedWhenSelectionMoved(t *testing.T) {
	stub := installSweepStub(t)
	stub.preview = sweeprun.Report{Closed: rows("a")}
	m := buttonTestModel(t)
	m.selectLine(0)
	m, cmd := sweepKey(m, fleetSweepKey)
	m.selectLine(5) // header s2, while the preview runs
	m, _ = runSweepCmd(t, m, cmd)
	if m.sweepArmed() || m.infoMsg != "" {
		t.Errorf("armed=%v info=%q", m.sweepArmed(), m.infoMsg)
	}
}

func TestSweepInHelp(t *testing.T) {
	for _, it := range fleetHelpItems() {
		if it.keys == fleetSweepKey && it.action == fleetSweepKey {
			return
		}
	}
	t.Error("key reference lacks the sweep key")
}

// Sweep lives in the project panel: no header draws a sweep button, at any
// width, selected or hovered, however many rows are done; the counts (and
// "+ new" after them) sit flush right as before.
func TestHeaderHasNoSweepButton(t *testing.T) {
	for _, width := range []int{20, 28, 36, 44, 56, 80, 120} {
		t.Run(fmt.Sprintf("width%d", width), func(t *testing.T) {
			m := mouseTestModel(t, width, 40)
			m.groups[0].ProjectDir, m.groups[0].RuntimeDir = "/p/one", "/p/one/.agentctl"
			m.groups[0].Rows[0].Done = true
			m.groups[0].Rows[1].Done = true
			m.rebuildLines()
			m.resolveSelection()
			cw := m.listColWidth()
			g := m.lines[0].group
			for _, st := range []struct {
				selected bool
				hover    fleetHoverRegion
			}{{false, fleetHoverNone}, {false, fleetHoverHeader}, {true, fleetHoverNone}} {
				line, spans := m.groupHeaderLayout(g, st.selected, st.hover, cw)
				plain := ansi.Strip(line)
				if strings.Contains(plain, fleetSweepLabel) {
					t.Errorf("header draws sweep: %q", plain)
				}
				if w := lipgloss.Width(line); w > cw {
					t.Errorf("header %d wide > %d", w, cw)
				}
				if spans.add != [2]int{} {
					if got := ansi.Cut(plain, spans.add[0], spans.add[1]); got != fleetNewLabel {
						t.Errorf("new span %v holds %q in %q", spans.add, got, plain)
					}
				}
			}
			for x := 0; x < cw; x++ {
				if _, a := m.buttonDecision(x, 2, tea.MouseLeft); a == fleetClickNew || a == fleetClickSelect || a == fleetClickFold || a == fleetClickCount || a >= fleetClickTabSessions {
					continue
				} else if a != fleetClickIgnore {
					t.Errorf("x=%d: header click action %v", x, a)
				}
			}
		})
	}
	m := buttonTestModel(t)
	markSweepable(&m)
	m.hover = fleetHover{}
	m.selectLine(3)
	if plain := strings.TrimRight(ansi.Strip(m.renderLine(0, m.listColWidth())), " "); !strings.HasSuffix(plain, "○ 1") {
		t.Errorf("counts not flush right: %q", plain)
	}
}
