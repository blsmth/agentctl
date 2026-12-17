package tui

// Remote host groups in the hub: the paired hosts' cached fleets
// (hosts.RemoteGroups) are drawn after this machine's groups, under a host
// chip. A remote row is selectable, but its window ID names the host's tmux,
// not ours: every action on it goes through the host's API with the
// credential's scope (fleet_remote_actions.go), never a local tmux target.
// Headers and labels are not selectable.

import (
	"strings"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/hosts"
	"github.com/blsmth/agentctl/internal/theme"
)

// fleetRemoteGroups loads the remote groups; a var so tests can stub it.
var fleetRemoteGroups = hosts.RemoteGroups

// fleetRemoteTZ is the zone "unreachable since" times are shown in (tests pin
// it).
var fleetRemoteTZ = time.Local

// fleetRemoteBusy keeps one remote load in flight: a down host can take the
// direct-fetch timeout, longer than the poll interval.
var fleetRemoteBusy atomic.Bool

// fleetRemoteLoadedMsg carries the remote hosts' groups and records (their
// granted scopes). It is loaded apart from fleetLoadedMsg so a slow host never
// delays the local rows.
type fleetRemoteLoadedMsg struct {
	groups []fleet.Group
	hosts  []hosts.Host
}

// fleetRemoteLoadCmd loads the remote groups, or is nil while a load is
// already running.
func fleetRemoteLoadCmd() tea.Cmd {
	if !fleetRemoteBusy.CompareAndSwap(false, true) {
		return nil
	}
	return func() tea.Msg {
		defer fleetRemoteBusy.Store(false)
		return fleetRemoteLoadedMsg{groups: fleetRemoteGroups(), hosts: fleetRemoteHosts()}
	}
}

// applyRemote stores freshly loaded remote groups and redraws the list. The
// remote lines come last, so the local lines (and the cursor) keep their
// indexes.
func (m *FleetModel) applyRemote(groups []fleet.Group) {
	m.remote = groups
	m.rebuildLines()
	m.clampScroll()
	if _, ok := m.selectedRemoteLine(); ok || m.remoteSelected() {
		m.resolveSelection() // the selected remote row may have moved or gone
	}
}

// remoteSelected reports whether the selection is a host-qualified row, which
// may be gone from the new lines.
func (m *FleetModel) remoteSelected() bool {
	return !m.selIsHeader && m.selSession != "" && strings.Contains(m.selSession, ":")
}

// remoteLines are the lines of the remote groups: a header per group, then
// its rows (under the attention filter, matching rows and their ancestors).
// None while a search is active.
func (m *FleetModel) remoteLines(after bool) []fleetLine {
	if len(m.remote) == 0 || m.searching() {
		return nil
	}
	var lines []fleetLine
	for _, g := range m.remote {
		if after || len(lines) > 0 {
			lines = append(lines, fleetLine{kind: fleetLineDivider})
		}
		lines = append(lines, fleetLine{kind: fleetLineRemoteHeader, group: g})
		rows, context := filterRows(g.Rows, m.filter)
		for _, t := range treeRows(rows) {
			if t.Label != "" {
				// A "dispatched (N)" label: a remote row line with no row.
				lines = append(lines, fleetLine{kind: fleetLineRemoteRow, group: g, label: t.Label})
				continue
			}
			r := t.Row
			// Qualified so no per-row hub state (close, rename, collapse)
			// keyed on a local session can ever match it.
			r.Session = g.Host + ":" + r.Session
			lines = append(lines, fleetLine{kind: fleetLineRemoteRow, group: g, row: r, treePrefix: t.Prefix, dimmed: context[t.Row.WindowID] || !g.Live()})
		}
	}
	return lines
}

// fleetHostChipStyle is the host chip on a remote group header.
func fleetHostChipStyle() lipgloss.Style {
	t := theme.Current()
	return lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(t.Base)).Background(lipgloss.Color(t.Sky))
}

// renderRemoteHeader draws a remote group's header: the project bar, the
// host chip, the project, then the state counts, or why the rows are last
// known ("unreachable since 14:02").
func (m FleetModel) renderRemoteHeader(g fleet.Group, cw int) string {
	limit := cw - fleetSidebarRightGutter
	lead := fleetProjectBar(g.Project) + strings.Repeat(" ", fleetHeaderNameCol-1)
	chip := fleetHostChipStyle().Render(" " + g.Host + " ")
	left := lead + chip
	if g.Project != "" {
		left += " " + fleetProjectChipStyle(g.Project, false).Render(g.Project)
	}
	var right string
	if g.HostState != nil {
		right = fleetDimStyle.Render(remoteStateText(*g.HostState, fleetNow()))
	} else {
		right = groupStateCountsWith(g, m.countDigits(), fleetCountGap(cw), m.anyAttention()).text
	}
	gap := limit - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 1 {
		// Too narrow for both: the state text gives way to the names.
		return truncateToWidth(left, limit)
	}
	return left + strings.Repeat(" ", gap) + right
}

// remoteStateText says why a remote group's rows are last known.
func remoteStateText(hs fleet.HostState, now time.Time) string {
	var s string
	switch {
	case hs.Revoked:
		s = "revoked"
	case hs.Connected:
		s = "no update"
	default:
		s = "unreachable"
	}
	if !hs.Since.IsZero() {
		t, n := hs.Since.In(fleetRemoteTZ), now.In(fleetRemoteTZ)
		if t.Year() == n.Year() && t.YearDay() == n.YearDay() {
			s += " since " + t.Format("15:04")
		} else {
			s += " since " + t.Format("2 Jan")
		}
	}
	return s
}

// renderRemoteRow draws a remote row like a local one, muted when the host's
// rows are last known.
func (m FleetModel) renderRemoteRow(l fleetLine, selected bool, cw int) string {
	if l.label != "" {
		return fleetProjectBar(l.group.Project) + strings.Repeat(" ", fleetDetailIndent-1) + fleetDimStyle.Render(l.label)
	}
	row := l.row
	row.Stale = !l.group.Live()
	out := m.rowLayout(fleetLine{kind: fleetLineRow, row: row, treePrefix: l.treePrefix}, selected, fleetHoverNone, cw).line
	if l.dimmed && !selected {
		out = dimContextRow(l.row, out)
	}
	return out
}
