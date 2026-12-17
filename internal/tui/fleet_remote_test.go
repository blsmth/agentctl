package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/blsmth/agentctl/internal/fleet"
)

// remoteHubGroups are a live and an unreachable host group whose session and
// window IDs collide with the local test model's ("s1", "@1").
func remoteHubGroups() []fleet.Group {
	row := func(id, state string) fleet.Row {
		return fleet.RowFromWindow(fleet.Window{Session: "s1", Project: "agentctl", WindowID: id, Agent: "go-engineer", State: state, Label: "#42 · Fix thing",
			Recap: "Fixing the thing.", RecapSource: "summary", Title: "Fix thing", Host: "homelab"})
	}
	return []fleet.Group{
		{Host: "homelab", Session: "s1", Project: "agentctl", Rollup: fleet.RollupWorking, Rows: []fleet.Row{row("@1", "working"), row("@2", "blocked")}},
		{Host: "nas", Session: "s9", Project: "infra", HostState: &fleet.HostState{Since: time.Date(2026, 12, 17, 14, 2, 0, 0, time.UTC)},
			Rows: []fleet.Row{fleet.RowFromWindow(fleet.Window{Session: "s9", Project: "infra", WindowID: "@3", Agent: "qa", State: "idle", Host: "nas"})}},
	}
}

func pinRemoteClock(t *testing.T) {
	t.Helper()
	oldTZ, oldNow := fleetRemoteTZ, fleetNow
	fleetRemoteTZ = time.UTC
	fleetNow = func() time.Time { return time.Date(2026, 12, 17, 15, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { fleetRemoteTZ, fleetNow = oldTZ, oldNow })
}

func TestRemoteGroupsRender(t *testing.T) {
	pinRemoteClock(t)
	m := mouseTestModel(t, 80, 40)
	localLines := len(m.lines)
	mm, _ := m.Update(fleetRemoteLoadedMsg{groups: remoteHubGroups()})
	m = mm.(FleetModel)

	var headers, rows int
	for i, l := range m.lines[localLines:] {
		switch l.kind {
		case fleetLineRemoteHeader:
			headers++
		case fleetLineRemoteRow:
			if l.label != "" {
				break
			}
			rows++
			if !strings.HasPrefix(l.row.Session, l.group.Host+":") {
				t.Errorf("remote row session %q not host-qualified", l.row.Session)
			}
		case fleetLineDivider:
		default:
			t.Errorf("line %d: unexpected kind %v after the local lines", localLines+i, l.kind)
		}
		// Only a row with a window is selectable: not headers or labels.
		if want := l.kind == fleetLineRemoteRow && l.row.WindowID != ""; l.selectable() != want {
			t.Errorf("remote line %d (kind %v) selectable = %v", localLines+i, l.kind, l.selectable())
		}
	}
	if headers != 2 || rows != 3 {
		t.Fatalf("headers %d rows %d", headers, rows)
	}

	// The cursor walks into the remote rows and never rests on a header.
	var landed []string
	for range len(m.lines) + 2 {
		m.moveCursor(1)
		if c := m.splitPane.Cursor(); c >= localLines {
			if k := m.lines[c].kind; k != fleetLineRemoteRow {
				t.Fatalf("cursor rests on a remote line of kind %v", k)
			}
			landed = append(landed, m.selSession+"|"+m.selWindowID)
		}
	}
	if len(landed) == 0 || landed[0] != "homelab:s1|@1" {
		t.Fatalf("cursor never selected a remote row, or it was not host-qualified: %v", landed)
	}

	var out []string
	for i := localLines; i < len(m.lines); i++ {
		line := m.renderLine(i, 60)
		if w := lipgloss.Width(line); w > 60 {
			t.Errorf("line %d width %d > 60: %q", i, w, ansi.Strip(line))
		}
		out = append(out, ansi.Strip(line))
	}
	text := strings.Join(out, "\n")
	for _, want := range []string{" homelab ", "agentctl", "Fix thing", " nas ", "infra", "unreachable since 14:02"} {
		if !strings.Contains(text, want) {
			t.Errorf("remote lines missing %q:\n%s", want, text)
		}
	}
}

func TestRemoteGroupsHiddenWhileSearching(t *testing.T) {
	m := mouseTestModel(t, 80, 40)
	m.remote = remoteHubGroups()
	m.search = &fleetSearch{query: "zzz", q: parseQuery("zzz")}
	if lines := m.remoteLines(true); lines != nil {
		t.Fatalf("remote lines while searching: %d", len(lines))
	}
}

func TestRemoteStateText(t *testing.T) {
	pinRemoteClock(t)
	since := time.Date(2026, 12, 17, 14, 2, 0, 0, time.UTC)
	tests := []struct {
		hs   fleet.HostState
		want string
	}{
		{fleet.HostState{Since: since}, "unreachable since 14:02"},
		{fleet.HostState{Connected: true, Since: since}, "no update since 14:02"},
		{fleet.HostState{Revoked: true, Since: since}, "revoked since 14:02"},
		{fleet.HostState{Since: since.Add(-48 * time.Hour)}, "unreachable since 15 Dec"},
		{fleet.HostState{}, "unreachable"},
	}
	for _, tc := range tests {
		if got := remoteStateText(tc.hs, fleetNow()); got != tc.want {
			t.Errorf("remoteStateText(%+v) = %q, want %q", tc.hs, got, tc.want)
		}
	}
}

func TestFleetRemoteLoadCmdOneInFlight(t *testing.T) {
	old := fleetRemoteGroups
	t.Cleanup(func() { fleetRemoteGroups = old })
	fleetRemoteBusy.Store(false) // another test may have built a load it never ran
	release := make(chan struct{})
	fleetRemoteGroups = func() []fleet.Group { <-release; return remoteHubGroups() }

	first := fleetRemoteLoadCmd()
	if first == nil {
		t.Fatal("no load command")
	}
	if fleetRemoteLoadCmd() != nil {
		t.Fatal("a second load started while one is in flight")
	}
	done := make(chan tea.Msg)
	go func() { done <- first() }()
	close(release)
	msg := (<-done).(fleetRemoteLoadedMsg)
	if len(msg.groups) != 2 {
		t.Fatalf("groups = %d", len(msg.groups))
	}
	if fleetRemoteLoadCmd() == nil {
		t.Fatal("no load after the first finished")
	}
	fleetRemoteBusy.Store(false)
}
