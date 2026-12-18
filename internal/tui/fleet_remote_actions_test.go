package tui

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/hosts"
	"github.com/blsmth/agentctl/internal/tmux"
)

// fakeActor records the calls a hub action makes to a host.
type fakeActor struct {
	mu        sync.Mutex
	calls     []string
	closeErrs []error // returned by successive Close calls, then nil
}

func (f *fakeActor) record(s string) { f.mu.Lock(); f.calls = append(f.calls, s); f.mu.Unlock() }
func (f *fakeActor) Interrupt(_ context.Context, session, win string) error {
	f.record("interrupt " + session + " " + win)
	return nil
}
func (f *fakeActor) Close(_ context.Context, session, win string) error {
	f.record("close " + session + " " + win)
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.closeErrs) == 0 {
		return nil
	}
	err := f.closeErrs[0]
	f.closeErrs = f.closeErrs[1:]
	return err
}

type remoteFakes struct {
	actor   *fakeActor
	popups  [][]string // args + shell command
	ensured []string   // "name -> command"
	pruned  []map[string]bool
	shown   []string // showLiveViewer session|window
}

// remoteActionModel is the hub model with the remote groups loaded, the host
// scopes set and every outside seam recorded.
func remoteActionModel(t *testing.T, scopes ...string) (FleetModel, *remoteFakes) {
	t.Helper()
	pinRemoteClock(t)
	f := &remoteFakes{actor: &fakeActor{}}
	oldActor, oldEnsure, oldPrune, oldExe, oldPopup, oldWait := remoteActorFor, remoteMirrorEnsure, remoteMirrorPrune, remoteExe, remotePopup, remoteRetryWait
	oldShow, oldWidth, oldZoom := showLiveViewer, hubWindowWidth, hubZoomSync
	t.Cleanup(func() {
		remoteActorFor, remoteMirrorEnsure, remoteMirrorPrune, remoteExe, remotePopup, remoteRetryWait = oldActor, oldEnsure, oldPrune, oldExe, oldPopup, oldWait
		showLiveViewer, hubWindowWidth, hubZoomSync = oldShow, oldWidth, oldZoom
	})
	remoteActorFor = func(string) (remoteActor, error) { return f.actor, nil }
	remoteMirrorEnsure = func(name, cmd string) (string, error) {
		f.ensured = append(f.ensured, name+" -> "+cmd)
		return "@77", nil
	}
	remoteMirrorPrune = func(keep map[string]bool) error { f.pruned = append(f.pruned, keep); return nil }
	remoteExe = func() (string, error) { return "/usr/bin/agentctl", nil }
	remotePopup = func(args []string, shell string) error {
		f.popups = append(f.popups, append(slices.Clone(args), shell))
		return nil
	}
	remoteRetryWait = 0
	showLiveViewer = func(sess, win string, _ int) error { f.shown = append(f.shown, sess+"|"+win); return nil }
	hubWindowWidth = func() (int, error) { return 200, nil }
	hubZoomSync = func(bool) {}

	m := mouseTestModel(t, 90, 40)
	m.applyRemoteHosts([]hosts.Host{{Name: "homelab", Scopes: scopes}, {Name: "nas", Scopes: []string{hosts.ScopeRead}}})
	m.applyRemote(remoteHubGroups())
	m.selectRemote(t, "homelab:s1", "@1")
	return m, f
}

// selectRemote puts the cursor on the remote row (session is host-qualified).
func (m *FleetModel) selectRemote(t *testing.T, session, win string) {
	t.Helper()
	for i, l := range m.lines {
		if l.kind == fleetLineRemoteRow && l.row.Session == session && l.row.WindowID == win {
			m.selectLine(i)
			return
		}
	}
	t.Fatalf("no remote row %s %s", session, win)
}

// press runs one key and every command it returns to completion, feeding the
// resulting messages back (as Bubble Tea would).
func rpress(t *testing.T, m FleetModel, key string) FleetModel {
	t.Helper()
	next, cmd := m.Update(rkeyPress(key))
	m = next.(FleetModel)
	return rdrain(t, m, cmd)
}

func rdrain(t *testing.T, m FleetModel, cmd tea.Cmd) FleetModel {
	t.Helper()
	for _, msg := range rrunCmd(cmd) {
		next, c := m.Update(msg)
		m = next.(FleetModel)
		m = rdrain(t, m, c)
	}
	return m
}

// runCmd runs cmd (flattening batches) and returns the messages it produced.
func rrunCmd(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if b, ok := msg.(tea.BatchMsg); ok {
		var out []tea.Msg
		for _, c := range b {
			out = append(out, rrunCmd(c)...)
		}
		return out
	}
	if msg == nil {
		return nil
	}
	switch msg.(type) {
	case fleetRemoteMirrorMsg, fleetRemoteActionMsg, fleetRemoteLoadedMsg:
		return []tea.Msg{msg}
	}
	return nil // timers, local loads and the like are not under test here
}

func rkeyPress(key string) tea.KeyPressMsg {
	switch key {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	}
	r := []rune(key)
	return tea.KeyPressMsg{Code: r[0], Text: key}
}

func TestRemoteSelectionShowsMirrorWindow(t *testing.T) {
	m, f := remoteActionModel(t, hosts.ScopeRead, hosts.ScopeAct)
	m.liveShown = ""
	m.remoteShownSel = ""
	cmd := m.showSelectedCmd()
	if cmd == nil {
		t.Fatal("selecting a remote row shows nothing")
	}
	m = rdrain(t, m, cmd)
	if len(f.ensured) != 1 || f.ensured[0] != "homelab:s1:@1 -> '/usr/bin/agentctl' host term 'homelab:@1'" {
		t.Fatalf("mirror window = %v", f.ensured)
	}
	// The live viewer is handed the mirror session's window, never the
	// host's window ID in a local session.
	if !slices.Equal(f.shown, []string{tmux.RemoteMirrorSession + "|@77"}) {
		t.Fatalf("shown = %v", f.shown)
	}
	// Only the shown mirror is kept: the others hold streams open on the host.
	if len(f.pruned) != 1 || len(f.pruned[0]) != 1 || !f.pruned[0]["homelab:s1:@1"] {
		t.Fatalf("pruned = %v", f.pruned)
	}
	// Asking again while it is shown does not touch tmux again.
	if again := m.showSelectedCmd(); again != nil {
		t.Errorf("shown mirror re-ensured: %v", rrunCmd(again))
	}
}

func TestRemoteMirrorMsgForMovedSelectionIsIgnored(t *testing.T) {
	m, f := remoteActionModel(t, hosts.ScopeRead)
	cmd := m.handleRemoteMirror(fleetRemoteMirrorMsg{selSession: "homelab:s1", selWindow: "@2", mirrorID: "@9"})
	if cmd != nil || len(f.shown) != 0 {
		t.Fatal("a stale mirror window was shown")
	}
}

func TestRemoteRowSelectionIsNotLocal(t *testing.T) {
	m, _ := remoteActionModel(t, hosts.ScopeRead, hosts.ScopeAct)
	if r := m.selectedRow(); r != nil {
		t.Fatalf("a remote row is a local selectedRow: %+v", r)
	}
	if m.selectedGroup() != nil {
		t.Error("selectedGroup on a remote row")
	}
	if g := m.groupOfLine(m.splitPane.Cursor()); g != nil {
		t.Errorf("groupOfLine resolved a local group for a remote row: %+v", g)
	}
	m = rpress(t, m, "x")
	if m.closeArmed() {
		t.Fatal("x armed a local close on a remote row")
	}
}

func TestRemoteEnterAndSendOpenPopups(t *testing.T) {
	m, f := remoteActionModel(t, hosts.ScopeRead, hosts.ScopeAct)
	m = rpress(t, m, "enter")
	_ = rpress(t, m, "s")
	if len(f.popups) != 2 {
		t.Fatalf("popups = %v", f.popups)
	}
	term, send := strings.Join(f.popups[0], " "), strings.Join(f.popups[1], " ")
	if !strings.Contains(term, "display-popup -E -w 95% -h 90%") || !strings.HasSuffix(term, "'/usr/bin/agentctl' host term 'homelab:@1'") {
		t.Errorf("term popup = %q", term)
	}
	if !strings.Contains(send, "display-popup -EE") || !strings.HasSuffix(send, "host send 'homelab:@1'") {
		t.Errorf("send popup = %q", send)
	}
}

func TestRemoteReadOnlyHostShowsActionsDisabled(t *testing.T) {
	m, f := remoteActionModel(t, hosts.ScopeRead)
	for _, key := range []string{"s", "i", "x"} {
		m.jumpErr = ""
		m = rpress(t, m, key)
		if !strings.Contains(m.jumpErr, "act scope") || !strings.Contains(m.jumpErr, "homelab") {
			t.Errorf("%s: jumpErr = %q, want the missing act scope named", key, m.jumpErr)
		}
	}
	if m.remoteConfirm != nil {
		t.Error("x armed a close on a read-only host")
	}
	if len(f.actor.calls) != 0 || len(f.popups) != 0 {
		t.Fatalf("a refused action reached the host or popped up: %v %v", f.actor.calls, f.popups)
	}
	// Viewing still works.
	m = rpress(t, m, "enter")
	if len(f.popups) != 1 {
		t.Errorf("enter on a read-only host: popups = %v", f.popups)
	}

	out := ansi.Strip(m.footerBody(100))
	for _, want := range []string{"✗ message", "✗ interrupt", "✗ close", "✗ sweep", "⏎ live"} {
		if !strings.Contains(out, want) {
			t.Errorf("footer lacks %q:\n%s", want, out)
		}
	}
}

func TestRemotePhoneOnlyActionsAreDisabledWithReason(t *testing.T) {
	m, f := remoteActionModel(t, hosts.ScopeRead, hosts.ScopeAct)
	for key, want := range map[string]string{
		"w": "sweep on homelab: not allowed from this laptop", "n": "new agent on homelab: not allowed from this laptop",
		"N": "new session on homelab: not allowed from this laptop", "R": "rename", "J": "home", "t": "cron", "p": "open PR",
	} {
		m.jumpErr = ""
		m = rpress(t, m, key)
		if !strings.Contains(m.jumpErr, want) {
			t.Errorf("%s: jumpErr = %q, want %q", key, m.jumpErr, want)
		}
	}
	if m.sweepArmed() || m.newArmed() || m.newSessionOpen() || m.renameOpen() {
		t.Error("a local action armed on a remote row")
	}
	if len(f.actor.calls) != 0 {
		t.Errorf("calls = %v", f.actor.calls)
	}
	// With act, only the phone-only action is dimmed.
	out := ansi.Strip(m.footerBody(100))
	if strings.Contains(out, "✗ close") || !strings.Contains(out, "✗ sweep") {
		t.Errorf("footer = %s", out)
	}
}

func TestRemoteCloseFlow(t *testing.T) {
	m, f := remoteActionModel(t, hosts.ScopeRead, hosts.ScopeAct)
	f.actor.closeErrs = []error{&hosts.APIError{Status: http.StatusConflict, Code: "not_closable", Message: "working"}}

	m = rpress(t, m, "x")
	if m.remoteConfirm == nil || !strings.Contains(ansi.Strip(m.footerBody(100)), "close homelab:") {
		t.Fatalf("no close prompt: %+v", m.remoteConfirm)
	}
	m = rpress(t, m, "y")
	// The host refused a busy window: offer interrupt, then close.
	if m.remoteConfirm == nil || !m.remoteConfirm.interrupt || !strings.Contains(ansi.Strip(m.footerBody(100)), "interrupt it, then close") {
		t.Fatalf("no interrupt offer: %+v", m.remoteConfirm)
	}
	if want := []string{"close s1 @1"}; !slices.Equal(f.actor.calls, want) {
		t.Fatalf("calls before confirming = %v", f.actor.calls)
	}
	m = rpress(t, m, "y")
	want := []string{"close s1 @1", "interrupt s1 @1", "close s1 @1"}
	if !slices.Equal(f.actor.calls, want) {
		t.Fatalf("calls = %v, want %v", f.actor.calls, want)
	}
	if m.remoteConfirm != nil || !strings.Contains(m.infoMsg, "closed homelab:") {
		t.Errorf("confirm=%v info=%q", m.remoteConfirm, m.infoMsg)
	}
}

func TestRemoteCloseCancelAndSelectionMove(t *testing.T) {
	m, f := remoteActionModel(t, hosts.ScopeRead, hosts.ScopeAct)
	m = rpress(t, m, "x")
	m = rpress(t, m, "n")
	if m.remoteConfirm != nil {
		t.Fatal("n did not cancel")
	}
	m = rpress(t, m, "x")
	m.selectRemote(t, "homelab:s1", "@2")
	if m.remoteConfirm != nil {
		t.Fatal("moving the selection kept the close armed")
	}
	m = rpress(t, m, "y") // nothing armed: y does nothing
	if len(f.actor.calls) != 0 {
		t.Fatalf("calls = %v", f.actor.calls)
	}
}

func TestRemoteCloseErrorIsShown(t *testing.T) {
	m, f := remoteActionModel(t, hosts.ScopeRead, hosts.ScopeAct)
	f.actor.closeErrs = []error{errors.New("connection refused")}
	m = rpress(t, m, "x")
	m = rpress(t, m, "y")
	if !strings.Contains(m.jumpErr, "connection refused") || m.remoteConfirm != nil {
		t.Errorf("jumpErr=%q confirm=%v", m.jumpErr, m.remoteConfirm)
	}
}

func TestRemoteInterrupt(t *testing.T) {
	m, f := remoteActionModel(t, hosts.ScopeRead, hosts.ScopeAct)
	m = rpress(t, m, "i")
	if !slices.Equal(f.actor.calls, []string{"interrupt s1 @1"}) {
		t.Fatalf("calls = %v", f.actor.calls)
	}
	if !strings.Contains(m.infoMsg, "interrupted homelab:") {
		t.Errorf("info = %q", m.infoMsg)
	}
}

func TestRemotePruneKeepsListedRows(t *testing.T) {
	m, f := remoteActionModel(t, hosts.ScopeRead)
	groups := remoteHubGroups()
	groups[0].Rows = groups[0].Rows[:1] // @2 is gone
	_, cmd := m.Update(fleetRemoteLoadedMsg{groups: groups, hosts: []hosts.Host{{Name: "homelab", Scopes: []string{hosts.ScopeRead}}}})
	_ = rrunCmd(cmd)
	if len(f.pruned) == 0 {
		t.Fatal("no prune after a remote load")
	}
	keep := f.pruned[0]
	if !keep["homelab:s1:@1"] || keep["homelab:s1:@2"] || !keep["nas:s9:@3"] {
		t.Errorf("keep = %v", keep)
	}
}

func TestRemoteSelectionFollowsAReorder(t *testing.T) {
	m, _ := remoteActionModel(t, hosts.ScopeRead)
	m.selectRemote(t, "homelab:s1", "@2")
	groups := remoteHubGroups()
	groups[0].Rows[0], groups[0].Rows[1] = groups[0].Rows[1], groups[0].Rows[0]
	m.applyRemote(groups)
	if l, ok := m.cursorRemoteLine(); !ok || l.row.WindowID != "@2" {
		t.Fatalf("cursor left @2 after a reorder: %+v %v", l.row.WindowID, ok)
	}
}

// screenYOf finds the screen row line idx is drawn on.
func screenYOf(t *testing.T, m FleetModel, idx int) int {
	t.Helper()
	for y := range m.termHeight {
		if i, ok := m.lineAt(5, y); ok && i == idx {
			return y
		}
	}
	t.Fatalf("line %d is not on screen", idx)
	return 0
}

func TestRemoteMouse(t *testing.T) {
	m, f := remoteActionModel(t, hosts.ScopeRead, hosts.ScopeAct)
	var rowIdx, headerIdx, labelIdx int
	for i, l := range m.lines {
		switch {
		case l.kind == fleetLineRemoteHeader && headerIdx == 0:
			headerIdx = i
		case l.kind == fleetLineRemoteRow && l.label != "" && labelIdx == 0:
			labelIdx = i
		case l.kind == fleetLineRemoteRow && l.row.WindowID == "@2":
			rowIdx = i
		}
	}
	w := m.listColWidth()
	if _, act := m.clickDecision(5, screenYOf(t, m, headerIdx)); act != fleetClickIgnore {
		t.Errorf("remote header click = %v, want ignore", act)
	}
	if labelIdx != 0 {
		if _, act := m.clickDecision(5, screenYOf(t, m, labelIdx)); act != fleetClickIgnore {
			t.Errorf("label click = %v, want ignore", act)
		}
	}
	y := screenYOf(t, m, rowIdx)
	if idx, act := m.clickDecision(5, y); idx != rowIdx || act != fleetClickSelect {
		t.Errorf("row click = (%d,%v)", idx, act)
	}
	if idx, act := m.clickDecision(w-fleetSidebarRightGutter-1, y); idx != rowIdx || act != fleetClickClose {
		t.Errorf("✕ click = (%d,%v)", idx, act)
	}
	if _, act := m.buttonDecision(5, y, tea.MouseRight); act != fleetClickIgnore {
		t.Errorf("right click = %v, want ignore", act)
	}
	// A double click opens the row menu.
	orig := fleetNow
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	fleetNow = func() time.Time { return now }
	defer func() { fleetNow = orig }()
	dn, _ := m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 5, Y: y})
	now = now.Add(100 * time.Millisecond)
	dn, _ = dn.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 5, Y: y})
	if dm := dn.(FleetModel); !dm.menuOpen || dm.menuLine != rowIdx {
		t.Errorf("double click: menu=%v line=%d, want menu on %d", dm.menuOpen, dm.menuLine, rowIdx)
	}
	if items := m.fleetMenuItems(rowIdx); len(items) != 4 || items[3].key != "x" {
		t.Errorf("menu = %+v", items)
	}

	// The ✕ arms a close on the host (never a local one); a second click confirms.
	next, _ := m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: w - fleetSidebarRightGutter - 1, Y: y})
	m = next.(FleetModel)
	if m.remoteConfirm == nil || m.remoteConfirm.windowID != "@2" || m.closeArmed() {
		t.Fatalf("✕ did not arm a remote close: %+v", m.remoteConfirm)
	}
	_, cmd := m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: w - fleetSidebarRightGutter - 1, Y: y})
	rdrain(t, m, cmd)
	if !slices.Equal(f.actor.calls, []string{"close s1 @2"}) {
		t.Errorf("calls = %v", f.actor.calls)
	}
}

func TestRemoteMenuRunsRemoteKeys(t *testing.T) {
	m, f := remoteActionModel(t, hosts.ScopeRead, hosts.ScopeAct)
	m.openMenu(m.splitPane.Cursor())
	if !m.menuOpen {
		t.Fatal("no menu on a remote row")
	}
	cmd := m.runMenuKey("i")
	rdrain(t, m, cmd)
	if !slices.Equal(f.actor.calls, []string{"interrupt s1 @1"}) {
		t.Errorf("calls = %v", f.actor.calls)
	}
}

func TestRemoteLocalSelectionDropsMirrors(t *testing.T) {
	m, f := remoteActionModel(t, hosts.ScopeRead)
	m.liveShown, m.remoteShownSel = tmux.RemoteMirrorSession+"|@77", "homelab:s1|@1"
	for i, l := range m.lines {
		if l.kind == fleetLineRow {
			m.selectLine(i)
			break
		}
	}
	_ = rrunCmd(m.showSelectedCmd())
	if len(f.pruned) != 1 || len(f.pruned[0]) != 0 {
		t.Fatalf("mirrors not pruned on a local selection: %v", f.pruned)
	}
	if m.remoteShownSel != "" {
		t.Error("remoteShownSel kept")
	}
}

func TestRemoteDownHostRefusesActionsWithoutCalling(t *testing.T) {
	for name, hs := range map[string]fleet.HostState{
		"unreachable": {Since: time.Date(2026, 12, 17, 16, 44, 0, 0, time.UTC)},
		"revoked":     {Revoked: true},
	} {
		t.Run(name, func(t *testing.T) {
			m, f := remoteActionModel(t, hosts.ScopeRead, hosts.ScopeAct)
			gs := remoteHubGroups()
			for i := range gs {
				if gs[i].Host == "homelab" {
					h := hs
					gs[i].HostState = &h
				}
			}
			m.applyRemote(gs)
			m.selectRemote(t, "homelab:s1", "@1")
			for _, key := range []string{"enter", "s", "i", "x"} {
				m.jumpErr = ""
				m = rpress(t, m, key)
				want := "unreachable"
				if hs.Revoked {
					want = "pair it again"
				}
				if !strings.Contains(m.jumpErr, "homelab") || !strings.Contains(m.jumpErr, want) {
					t.Errorf("%s: jumpErr = %q, want %q", key, m.jumpErr, want)
				}
			}
			if m.remoteConfirm != nil || len(f.actor.calls) != 0 || len(f.popups) != 0 {
				t.Fatalf("a down host was acted on: %v %v", f.actor.calls, f.popups)
			}
			out := ansi.Strip(m.footerBody(100))
			for _, want := range []string{"✗ live", "✗ message", "✗ interrupt", "✗ close"} {
				if !strings.Contains(out, want) {
					t.Errorf("footer lacks %q:\n%s", want, out)
				}
			}
		})
	}
}
