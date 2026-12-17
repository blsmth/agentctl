package tui

// Actions on remote host windows. A remote row is selectable; what it can do
// goes only through hosts.Client (with the credential's scope), never a local
// tmux target: its window ID is the host's, and its Session is host-qualified
// ("homelab:agentctl-x") so no local per-row state can match it.
//
//	⏎  live terminal popup (agentctl host term)
//	s  message popup (agentctl host send: queue)
//	i  interrupt (Escape)
//	x  close; a working window offers "interrupt, then close"
//
// What the credential cannot do (no act scope) and what the host reserves for
// paired phones (sweep, new session, ...) is shown disabled, with its reason.
// Selecting a row also shows the window in the live pane, through the hidden
// agentctl-remote mirror session (tmux.EnsureRemoteMirror).

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/hosts"
	"github.com/blsmth/agentctl/internal/selfpath"
	"github.com/blsmth/agentctl/internal/tmux"
)

// Seams, replaced in tests.
var (
	// fleetRemoteHosts loads the paired hosts' records (scopes are what the
	// hub reads from them).
	fleetRemoteHosts = func() []hosts.Host {
		store, err := hosts.DefaultStore()
		if err != nil {
			return nil
		}
		list, _ := store.List()
		return list
	}
	// remoteActorFor is the API client for a paired host.
	remoteActorFor = func(name string) (remoteActor, error) {
		store, err := hosts.DefaultStore()
		if err != nil {
			return nil, err
		}
		h, err := store.Load(name)
		if err != nil {
			return nil, err
		}
		return hosts.NewClient(h)
	}
	remoteMirrorEnsure = tmux.EnsureRemoteMirror
	remoteMirrorPrune  = tmux.PruneRemoteMirror
	// remoteExe is the agentctl binary the mirror windows and popups run.
	remoteExe = selfpath.Spawnable
	// remotePopup shows a tmux popup running shell; blocks until it closes.
	remotePopup = runRemotePopup
	// remoteRetryWait paces the close retries after an interrupt.
	remoteRetryWait = 500 * time.Millisecond
)

// remoteCallTimeout bounds one action call to a host.
const remoteCallTimeout = 15 * time.Second

// remoteActor is the part of hosts.Client the hub's actions use.
type remoteActor interface {
	Close(ctx context.Context, session, windowID string) error
	Interrupt(ctx context.Context, session, windowID string) error
}

// remoteConfirm is a pending close of a remote window: asked first as a
// plain close; when the host refuses a working window, as "interrupt, then
// close".
type remoteConfirm struct {
	host, session, windowID string // the host's own session and window
	selSession, selWindow   string // the row's hub selection key
	name                    string
	interrupt               bool
}

// remoteLine is the remote row line under the cursor or the selection.
func (m *FleetModel) cursorRemoteLine() (fleetLine, bool) {
	idx := m.splitPane.Cursor()
	if idx < 0 || idx >= len(m.lines) {
		return fleetLine{}, false
	}
	l := m.lines[idx]
	return l, l.kind == fleetLineRemoteRow && l.row.WindowID != ""
}

// selectedRemoteLine is the remote row line the selection names.
func (m *FleetModel) selectedRemoteLine() (fleetLine, bool) {
	if m.selSession == "" || m.selWindowID == "" {
		return fleetLine{}, false
	}
	for _, l := range m.lines {
		if l.kind == fleetLineRemoteRow && l.row.WindowID == m.selWindowID && l.row.Session == m.selSession {
			return l, true
		}
	}
	return fleetLine{}, false
}

// remoteRef is the host-qualified ref the CLI commands take.
func remoteRef(l fleetLine) string { return l.group.Host + ":" + l.row.WindowID }

// remoteName is how a remote row is named in notices.
func remoteName(l fleetLine) string {
	name := fleet.Label(l.row, fleet.Scope{})
	if name == "" {
		name = l.row.Name
	}
	return l.group.Host + ":" + name
}

// remoteCan reports why action is unavailable on host ("" when it is). A
// host whose record is unknown is treated as read-only.
func (m *FleetModel) remoteCan(host string, a hosts.Action) string {
	h := hosts.Host{Name: host, Scopes: m.remoteScopes[host]}
	if err := h.Can(a); err != nil {
		if de, ok := errors.AsType[*hosts.DisabledError](err); ok {
			return de.Reason
		}
		return err.Error()
	}
	return ""
}

// applyRemoteHosts remembers each host's granted scopes.
func (m *FleetModel) applyRemoteHosts(list []hosts.Host) {
	m.remoteScopes = make(map[string][]string, len(list))
	for _, h := range list {
		m.remoteScopes[h.Name] = h.Scopes
	}
}

// remoteKey runs a key pressed with the cursor on a remote row. handled is
// false for keys the remote row does not own (they run as usual: moving,
// searching, leaving, ...).
func (m *FleetModel) remoteKey(key string) (cmd tea.Cmd, handled bool) {
	l, ok := m.cursorRemoteLine()
	if !ok {
		return nil, false
	}
	host := l.group.Host
	deny := func(a hosts.Action) (tea.Cmd, bool) {
		if reason := remoteDownReason(l.group); reason != "" {
			m.jumpErr = reason
			return nil, true
		}
		if reason := m.remoteCan(host, a); reason != "" {
			m.jumpErr = fmt.Sprintf("%s: %s", host, reason)
			return nil, true
		}
		return nil, false
	}
	switch key {
	case "enter":
		if c, done := deny(hosts.ActionView); done {
			return c, true
		}
		return m.remotePopupCmd(l, false), true
	case "s":
		if c, done := deny(hosts.ActionInput); done {
			return c, true
		}
		return m.remotePopupCmd(l, true), true
	case "i":
		if c, done := deny(hosts.ActionInterrupt); done {
			return c, true
		}
		m.jumpErr = ""
		m.setProgress("interrupting " + remoteName(l) + "…")
		return remoteInterruptCmd(l), true
	case "x":
		if c, done := deny(hosts.ActionClose); done {
			return c, true
		}
		m.jumpErr = ""
		m.cancelClose()
		m.remoteConfirm = &remoteConfirm{
			host: host, session: l.group.Session, windowID: l.row.WindowID,
			selSession: l.row.Session, selWindow: l.row.WindowID, name: remoteName(l),
		}
		return nil, true
	case fleetSweepKey:
		return nil, m.remoteNotAvailable(host, "sweep", hosts.ActionSweep)
	case "n":
		return nil, m.remoteNotAvailable(host, "new agent", hosts.ActionDispatch)
	case fleetNewSessionKey:
		return nil, m.remoteNotAvailable(host, "new session", hosts.ActionDispatch)
	case "$":
		return nil, m.remoteNotAvailable(host, "shells", hosts.ActionShell)
	case fleetCronKey, fleetRenameKey, "J", "p":
		what := map[string]string{fleetCronKey: "cron", fleetRenameKey: "rename", "J": "home", "p": "open PR"}[key]
		m.jumpErr = fmt.Sprintf("%s: not available for a window on %s", what, host)
		return nil, true
	}
	return nil, false
}

// remoteDownReason says why a host's windows cannot be acted on right now (it
// is down or refused this machine), "" while it is live. Nothing is called.
func remoteDownReason(g fleet.Group) string {
	if g.Live() {
		return ""
	}
	hs := g.HostState
	if hs.Revoked {
		return g.Host + " refused this machine's credential: pair it again (agentctl host add)"
	}
	if hs.Connected {
		return g.Host + " has not updated lately: actions resume when it does"
	}
	s := g.Host + " unreachable"
	if !hs.Since.IsZero() {
		s += " since " + hs.Since.In(fleetRemoteTZ).Format("15:04")
	}
	return s + ": actions resume when it reconnects"
}

// remoteNotAvailable shows why a phone-only action is disabled.
func (m *FleetModel) remoteNotAvailable(host, what string, a hosts.Action) bool {
	reason := m.remoteCan(host, a)
	if reason == "" {
		reason = "not available for remote windows"
	}
	m.jumpErr = fmt.Sprintf("%s on %s: %s", what, host, reason)
	return true
}

// remoteConfirmKey answers a pending remote close.
func (m *FleetModel) remoteConfirmKey(key string) (cmd tea.Cmd, handled bool) {
	rc := m.remoteConfirm
	if rc == nil {
		return nil, false
	}
	switch key {
	case "y", "Y":
		m.remoteConfirm = nil
		m.setProgress("closing " + rc.name + "…")
		return remoteCloseCmd(*rc), true
	case "n", "N", "esc":
		m.remoteConfirm = nil
		return nil, true
	}
	return nil, false
}

// remoteConfirmPrompt is the footer line of a pending remote close.
func (m FleetModel) remoteConfirmPrompt() string {
	rc := m.remoteConfirm
	if rc.interrupt {
		return fmt.Sprintf("%s is busy: interrupt it, then close? y/n", rc.name)
	}
	return fmt.Sprintf("close %s? y/n", rc.name)
}

// fleetRemoteActionMsg is the outcome of an interrupt or close on a host.
type fleetRemoteActionMsg struct {
	confirm  remoteConfirm
	verb     string // "closed", "interrupted"
	name     string
	needsInt bool // the host refused a close: the window is busy
	err      error
}

func remoteInterruptCmd(l fleetLine) tea.Cmd {
	host, session, win, name := l.group.Host, l.group.Session, l.row.WindowID, remoteName(l)
	return func() tea.Msg {
		c, err := remoteActorFor(host)
		if err != nil {
			return fleetRemoteActionMsg{verb: "interrupted", name: name, err: err}
		}
		ctx, cancel := context.WithTimeout(context.Background(), remoteCallTimeout)
		defer cancel()
		return fleetRemoteActionMsg{verb: "interrupted", name: name, err: c.Interrupt(ctx, session, win)}
	}
}

// remoteCloseCmd closes a remote window; with rc.interrupt it sends Escape
// first and retries the close while the host still calls the window busy.
func remoteCloseCmd(rc remoteConfirm) tea.Cmd {
	return func() tea.Msg {
		msg := fleetRemoteActionMsg{confirm: rc, verb: "closed", name: rc.name}
		c, err := remoteActorFor(rc.host)
		if err != nil {
			msg.err = err
			return msg
		}
		ctx, cancel := context.WithTimeout(context.Background(), remoteCallTimeout)
		defer cancel()
		if rc.interrupt {
			if err := c.Interrupt(ctx, rc.session, rc.windowID); err != nil {
				msg.err = err
				return msg
			}
			for range 6 {
				time.Sleep(remoteRetryWait)
				if err = c.Close(ctx, rc.session, rc.windowID); err == nil || !hosts.IsNotClosable(err) {
					break
				}
			}
			msg.err = err
			return msg
		}
		err = c.Close(ctx, rc.session, rc.windowID)
		if hosts.IsNotClosable(err) {
			msg.needsInt = true
			return msg
		}
		msg.err = err
		return msg
	}
}

// handleRemoteAction applies the outcome of a remote action.
func (m *FleetModel) handleRemoteAction(msg fleetRemoteActionMsg) tea.Cmd {
	switch {
	case msg.needsInt:
		m.clearInfo()
		rc := msg.confirm
		rc.interrupt = true
		m.remoteConfirm = &rc
		return nil
	case msg.err != nil:
		m.clearInfo()
		m.jumpErr = fmt.Sprintf("%s: %v", msg.name, msg.err)
		return nil
	}
	m.setSuccess(msg.verb + " " + msg.name)
	return fleetRemoteLoadCmd()
}

// remotePopupCmd opens a tmux popup over the hub: the live terminal, or the
// message prompt.
func (m *FleetModel) remotePopupCmd(l fleetLine, send bool) tea.Cmd {
	ref := remoteRef(l)
	return func() tea.Msg {
		exe, err := remoteExe()
		if err != nil {
			return fleetRemoteActionMsg{name: remoteName(l), err: fmt.Errorf("locating agentctl: %w", err)}
		}
		var args []string
		if send {
			// -EE keeps the popup (and its error) open unless the send worked.
			args = []string{"display-popup", "-EE", "-w", "70", "-h", "5", "-T", " message " + tmux.FormatEscape(ref) + " "}
		} else {
			args = []string{"display-popup", "-E", "-w", "95%", "-h", "90%", "-T", " " + tmux.FormatEscape(ref) + " "}
		}
		verb := "term"
		if send {
			verb = "send"
		}
		cmdline := tmux.ShellQuote(exe) + " host " + verb + " " + tmux.ShellQuote(ref)
		if err := remotePopup(args, cmdline); err != nil {
			return fleetRemoteActionMsg{name: remoteName(l), err: err}
		}
		return nil
	}
}

// runRemotePopup runs tmux display-popup on the client of the hub's pane.
func runRemotePopup(args []string, shellCmd string) error {
	if pane := os.Getenv("TMUX_PANE"); pane != "" {
		args = append(args, "-t", pane)
	}
	out, err := exec.Command("tmux", append(args, shellCmd)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("tmux popup: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

// ── Live view through the mirror session ─────────────────────────────────────

// fleetRemoteMirrorMsg reports the mirror window made for a selected remote
// row.
type fleetRemoteMirrorMsg struct {
	selSession, selWindow string
	mirrorID              string
	err                   error
}

// remoteShowCmd makes sure the row's mirror window exists, then hands it to
// the live viewer (handleRemoteMirror). Nothing when the credential cannot
// view, or while the row's mirror is already the one shown.
func (m *FleetModel) remoteShowCmd(l fleetLine) tea.Cmd {
	if m.activity.hidesViewer || m.remoteCan(l.group.Host, hosts.ActionView) != "" {
		return nil
	}
	sel := l.row.Session + "|" + l.row.WindowID
	if sel == m.remoteShownSel && strings.HasPrefix(m.liveShown, tmux.RemoteMirrorSession+"|") {
		return nil
	}
	m.remoteShownSel = sel
	host, session, win := l.group.Host, l.group.Session, l.row.WindowID
	selSession := l.row.Session
	return func() tea.Msg {
		msg := fleetRemoteMirrorMsg{selSession: selSession, selWindow: win}
		exe, err := remoteExe()
		if err != nil {
			msg.err = err
			return msg
		}
		name := tmux.RemoteMirrorWindowName(host, session, win)
		cmdline := tmux.ShellQuote(exe) + " host term " + tmux.ShellQuote(host+":"+win)
		msg.mirrorID, msg.err = remoteMirrorEnsure(name, cmdline)
		if msg.err == nil {
			// Only the shown mirror stays: each one holds a terminal stream
			// open on the host.
			_ = remoteMirrorPrune(map[string]bool{name: true})
		}
		return msg
	}
}

// handleRemoteMirror shows a mirror window in the live pane, unless the
// selection moved on meanwhile.
func (m *FleetModel) handleRemoteMirror(msg fleetRemoteMirrorMsg) tea.Cmd {
	if msg.err != nil {
		m.remoteShownSel = ""
		m.jumpErr = "live view: " + msg.err.Error()
		return nil
	}
	if msg.selSession != m.selSession || msg.selWindow != m.selWindowID {
		return nil
	}
	return m.liveShowFor(tmux.RemoteMirrorSession, msg.mirrorID)
}

// remotePruneCmd kills the mirror windows whose row is no longer listed.
func remotePruneCmd(groups []fleet.Group) tea.Cmd {
	keep := map[string]bool{}
	for _, g := range groups {
		for _, r := range g.Rows {
			keep[tmux.RemoteMirrorWindowName(g.Host, g.Session, r.WindowID)] = true
		}
	}
	return func() tea.Msg {
		_ = remoteMirrorPrune(keep)
		return nil
	}
}

// ── Footer ───────────────────────────────────────────────────────────────────

// fleetDisabledMark leads the label of a footer hint that is shown disabled.
const fleetDisabledMark = "✗ "

// remoteHints are the footer hints with the cursor on a remote row: what the
// row does, and what it cannot, dimmed with a reason in the "?" reference.
func (m FleetModel) remoteHints(g fleet.Group) []fleetHint {
	down := remoteDownReason(g) != ""
	hint := func(key, label string, a hosts.Action) fleetHint {
		if down || m.remoteCan(g.Host, a) != "" {
			return fleetHint{key, fleetDisabledMark + label}
		}
		return fleetHint{key, label}
	}
	return []fleetHint{
		{"j/k", "move"},
		hint("⏎", "live", hosts.ActionView),
		hint("s", "message", hosts.ActionInput),
		hint("i", "interrupt", hosts.ActionInterrupt),
		hint("x", "close", hosts.ActionClose),
		{fleetSweepKey, fleetDisabledMark + "sweep"},
		{"q", "leave"},
		{"?", "more"},
	}
}

var fleetRemoteConfirmHints = []fleetHint{{"y", "confirm"}, {"n", "cancel"}}
