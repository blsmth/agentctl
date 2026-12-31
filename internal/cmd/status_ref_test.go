package cmd

import (
	"strings"
	"testing"
	"time"

	"github.com/blsmth/agentctl/internal/closedlog"
	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/state"
)

// refFixture is two live agent windows (@1260 with a verified session name,
// @7 whose name is ambiguous with @8) plus a closed session.
func refFixture(t *testing.T) ([]statusRow, *fleet.Index) {
	t.Helper()
	old, oldNames, oldPane := closedLoad, hostNamesFn, paneWindowFn
	t.Cleanup(func() { closedLoad, hostNamesFn, paneWindowFn = old, oldNames, oldPane })
	hostNamesFn = func() []string { return []string{"homelab", "agentctl-hubview"} }
	paneWindowFn = func(p string) string {
		return map[string]string{"%929": "@1260", "%50": "@99", "%1": "@7"}[p]
	}

	mk := func(win, sid, name string) fleet.Row {
		return fleet.Row{AgentState: state.AgentState{WindowID: win, SessionID: sid, Name: name}}
	}
	g := fleet.Group{Session: "agentctl-apppack", Project: "apppack", Rows: []fleet.Row{
		mk("@1260", "58a7aaaa-1", "go-engineer"),
		mk("@7", "7777aaaa-2", "qa"),
		mk("@8", "8888aaaa-3", "qa~2"),
	}}
	meta := map[string]fleet.Meta{
		"@1260": {MainPane: "%1280", SessionName: "agent-go-engineer-adhoc-6f9f0565", RequestedSessionName: "agent-go-engineer-adhoc", Nick: "proud-raven"},
		"@7":    {MainPane: "%70", SessionName: "dup-name", Nick: "warm-wren"},
		"@8":    {SessionName: "dup-name"},
	}
	var rows []statusRow
	for _, r := range g.Rows {
		rows = append(rows, statusRow{row: r, group: g, meta: meta[r.WindowID]})
	}
	closedLoad = func(time.Time) ([]closedlog.Record, error) {
		return []closedlog.Record{{SessionID: "c10c0ddd-9", WindowID: "@50", Agent: "go-engineer", ClosedAt: time.Now()}}, nil
	}
	return rows, fleet.NewIndex([]fleet.Group{g}, mustClosed(t))
}

func mustClosed(t *testing.T) []closedlog.Record {
	t.Helper()
	recs, err := closedLoad(time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

func TestResolveTargetForms(t *testing.T) {
	rows, ix := refFixture(t)
	tests := []struct {
		name, ref string
		wantWin   string // "" with wantErr
		wantPane  string
		closed    bool
		wantErr   string
	}{
		{name: "@N", ref: "@1260", wantWin: "@1260"},
		{name: "bare number", ref: "1260", wantWin: "@1260"},
		{name: "handle", ref: "58a7", wantWin: "@1260"},
		{name: "window name", ref: "go-engineer", wantWin: "@1260"},
		{name: "closed handle", ref: "c10c", closed: true},
		{name: "surrounding whitespace", ref: "  @1260 \n", wantWin: "@1260"},
		{name: "session name", ref: "agent-go-engineer-adhoc-6f9f0565", wantWin: "@1260"},
		{name: "requested session name", ref: "agent-go-engineer-adhoc", wantWin: "@1260"},
		{name: "session name with ref suffix", ref: "agent-go-engineer-adhoc-6f9f0565 [11317e]", wantWin: "@1260"},
		{name: "ambiguous session name", ref: "dup-name", wantErr: "ambiguous"},
		{name: "nick", ref: "proud-raven", wantWin: "@1260"},
		{name: "nick with ref suffix", ref: "warm-wren [abc123]", wantWin: "@7"},
		{name: "prefix and nick", ref: "agentctl-hub:warm-wren", wantWin: "@7"},
		{name: "nick no live window holds", ref: "tidy-tulip", wantErr: "accepted: @N"},
		{name: "pane by main_pane", ref: "%1280", wantWin: "@1260", wantPane: "%1280"},
		{name: "pane via tmux", ref: "%929", wantWin: "@1260", wantPane: "%929"},
		{name: "pane in a non-agent window", ref: "%50", wantErr: "not an agent window"},
		{name: "pane that does not exist", ref: "%404", wantErr: "no such pane"},
		{name: "window and pane", ref: "@1260.%1280", wantWin: "@1260", wantPane: "%1280"},
		{name: "window and side pane", ref: "@1260.%929", wantWin: "@1260", wantPane: "%929"},
		{name: "window and pane of another window", ref: "@1260.%1", wantErr: "is in window @7, not @1260"},
		{name: "window and missing pane", ref: "@1260.%404", wantErr: "does not exist"},
		{name: "tmux session prefix", ref: "agentctl-apppack:@1260", wantWin: "@1260"},
		{name: "hub view location", ref: "agentctl-hubview-2:@1260.%1280", wantWin: "@1260", wantPane: "%1280"},
		{name: "host-named session with pane is local", ref: "agentctl-hubview:@1260.%1280", wantWin: "@1260", wantPane: "%1280"},
		{name: "location with ref suffix", ref: "agentctl-hubview:@1260.%929 [abc123]", wantWin: "@1260", wantPane: "%929"},
		{name: "prefix and handle", ref: "agentctl-hub:58a7", wantWin: "@1260"},
		{name: "colon in a window name is not a prefix", ref: "qa:5", wantErr: "no agent window matches"},
		{name: "configured host is refused", ref: "homelab:@12", wantErr: "remote window"},
		{name: "host-named session with @N is remote", ref: "agentctl-hubview:@1260", wantErr: "remote window"},
		{name: "unknown", ref: "nothing-here", wantErr: "accepted: @N"},
		{name: "empty", ref: " ", wantErr: "no window specified"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveTarget(rows, ix, tt.ref)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tt.closed != (got.closed != nil) {
				t.Fatalf("closed = %v", got.closed != nil)
			}
			if !tt.closed && got.row.row.WindowID != tt.wantWin {
				t.Errorf("window = %q, want %q", got.row.row.WindowID, tt.wantWin)
			}
			if got.pane != tt.wantPane {
				t.Errorf("pane = %q, want %q", got.pane, tt.wantPane)
			}
		})
	}
}

func TestFindByNick(t *testing.T) {
	g := fleet.Group{Session: "agentctl-p", Project: "p"}
	remote := fleet.Group{Session: "agentctl-r", Project: "r", Host: "homelab"}
	mk := func(win, nk string, grp fleet.Group, closed bool) statusRow {
		return statusRow{row: fleet.Row{AgentState: state.AgentState{WindowID: win}}, group: grp, meta: fleet.Meta{Nick: nk}, closed: closed}
	}
	tests := []struct {
		name    string
		rows    []statusRow
		ref     string
		wantWin string
		wantErr string
	}{
		{"live beats closed", []statusRow{mk("@1", "proud-raven", g, true), mk("@2", "proud-raven", g, false)}, "proud-raven", "@2", ""},
		{"closed only does not match", []statusRow{mk("@1", "proud-raven", g, true)}, "proud-raven", "", ""},
		{"remote rows never match", []statusRow{mk("@1", "proud-raven", remote, false)}, "proud-raven", "", ""},
		{"two live windows are ambiguous", []statusRow{mk("@1", "proud-raven", g, false), mk("@2", "proud-raven", g, false)}, "proud-raven", "", "ambiguous — matches @1 in p, @2 in p"},
		{"not a word pair", []statusRow{mk("@1", "x-y", g, false)}, "x-y", "", ""},
		{"row's own nick when the record has none", []statusRow{{row: fleet.Row{AgentState: state.AgentState{WindowID: "@3", Nick: "tidy-tulip"}}, group: g}}, "tidy-tulip", "@3", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sr, ok, err := findByNick(tt.rows, tt.ref)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if ok != (tt.wantWin != "") || sr.row.WindowID != tt.wantWin {
				t.Errorf("got %q ok=%v, want %q", sr.row.WindowID, ok, tt.wantWin)
			}
		})
	}
}

func TestParseHostRefLocation(t *testing.T) {
	refFixture(t)
	for ref, want := range map[string]bool{
		"homelab:@12":            true,
		"homelab:@12.%3":         false, // a tmux location, even if a session shares the host's name
		"agentctl-hubview:@1.%2": false,
		"agentctl-x:@12":         false,
	} {
		if _, _, ok := parseHostRef(ref); ok != want {
			t.Errorf("parseHostRef(%q) ok = %v, want %v", ref, ok, want)
		}
	}
}

func TestLastLines(t *testing.T) {
	for _, tt := range []struct {
		name, in string
		n        int
		want     string
	}{
		{"fewer lines than asked", "a\nb", 5, "a\nb"},
		{"tail", "a\nb\nc\nd", 2, "c\nd"},
		{"trailing newline ignored", "a\nb\nc\n", 2, "b\nc"},
		{"zero keeps all", "a\nb", 0, "a\nb"},
		{"empty", "", 3, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := lastLines(tt.in, tt.n); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestJSONRowIdentifiers(t *testing.T) {
	g := fleet.Group{Session: "agentctl-p", Project: "p", ProjectDir: "/code/p", RuntimeDir: "/code/p/.agentctl"}
	sr := statusRow{group: g, row: fleet.Row{AgentState: state.AgentState{WindowID: "@5"}}, meta: fleet.Meta{
		MainPane: "%9", SessionName: "agent-x-1", SessionNameVerified: true, LogPath: "/logs/s.jsonl", Nick: "proud-raven"}}
	j := sr.jsonRow()
	if j.Pane != "%9" || j.SessionName != "agent-x-1" || j.ProjectDir != "/code/p" || j.RuntimeDir != "/code/p/.agentctl" || j.LogPath != "/logs/s.jsonl" || j.Nick != "proud-raven" {
		t.Errorf("identifiers = %+v", j)
	}
	sr.meta.SessionNameVerified = false
	if got := sr.jsonRow().SessionName; got != "" {
		t.Errorf("unverified session name leaked: %q", got)
	}
}

func TestResolveParentForms(t *testing.T) {
	rows, ix := refFixture(t)
	_ = rows
	_ = ix
	groups := []fleet.Group{{Session: "agentctl-apppack", Project: "apppack", Rows: []fleet.Row{
		{AgentState: state.AgentState{WindowID: "@1260", SessionID: "58a7aaaa-1", Name: "go-engineer"}},
	}}}
	for _, ref := range []string{"58a7", "@1260", "go-engineer", "agentctl-hubview-2:@1260"} {
		wid, sid, err := resolveParent(groups, ref)
		if err != nil || wid != "@1260" || sid != "58a7aaaa-1" {
			t.Errorf("resolveParent(%q) = %q %q %v", ref, wid, sid, err)
		}
	}
	// A closed handle resolves to the closed window and session.
	if wid, sid, err := resolveParent(groups, "c10c"); err != nil || wid != "@50" || sid != "c10c0ddd-9" {
		t.Errorf("closed handle = %q %q %v", wid, sid, err)
	}
	// A vanished @N still resolves; a host ref does not become a local window.
	if wid, _, err := resolveParent(groups, "@4"); err != nil || wid != "@4" {
		t.Errorf("gone window = %q %v", wid, err)
	}
	if _, _, err := resolveParent(groups, "homelab:@1260"); err == nil || !strings.Contains(err.Error(), "remote window") {
		t.Errorf("host ref err = %v", err)
	}
}

func TestChildRowsByHandle(t *testing.T) {
	refFixture(t)
	groups := []fleet.Group{{Session: "agentctl-p", Project: "p", Rows: []fleet.Row{
		{AgentState: state.AgentState{WindowID: "@1", Name: "orch", SessionID: "91b7aaaa-1"}},
	}}}
	rows := []statusRow{childRow("@2", "@1", "91b7aaaa-1"), childRow("@3", "@1", "other")}
	got, err := childRows(rows, groups, StatusOptions{ChildrenOf: "91b7"})
	if err != nil || len(got) != 1 || got[0].row.WindowID != "@2" {
		t.Fatalf("children of handle = %v, %v", ids(got), err)
	}
}

func TestAuditWindowScope(t *testing.T) {
	rows, ix := refFixture(t)
	for i := range rows {
		rows[i].group.RuntimeDir = "/other/.agentctl"
	}
	tests := []struct {
		ref, cur   string
		wantWindow string
		wantWide   bool
	}{
		{"@1260", "/here/.agentctl", "@1260", true},
		{"%1280", "/here/.agentctl", "@1260", true},
		{"agentctl-hubview:@1260.%1280", "/here/.agentctl", "@1260", true},
		{"agent-go-engineer-adhoc-6f9f0565", "/other/.agentctl", "@1260", false},
		{"@999", "/here/.agentctl", "@999", false}, // no live window: filter as typed
	}
	for _, tt := range tests {
		w, wide, err := auditWindowScope(rows, ix, tt.ref, tt.cur)
		if err != nil || w != tt.wantWindow || wide != tt.wantWide {
			t.Errorf("auditWindowScope(%q) = %q %v %v, want %q %v", tt.ref, w, wide, err, tt.wantWindow, tt.wantWide)
		}
	}
	if _, _, err := auditWindowScope(rows, ix, "dup-name", "/x"); err == nil {
		t.Error("ambiguous name should be an error")
	}
}

func TestNoSessionHint(t *testing.T) {
	groups := []fleet.Group{{Session: "agentctl-a"}, {Session: "agentctl-hubview"}}
	if anySessionMatches(groups, "agentctl-hubview") != true || anySessionMatches(groups, "zzz") {
		t.Error("anySessionMatches")
	}
	h := noSessionHint(groups, "zzz")
	for _, want := range []string{"agentctl-a, agentctl-hubview", "agentctl-hub*", "filter by project"} {
		if !strings.Contains(h, want) {
			t.Errorf("hint %q lacks %q", h, want)
		}
	}
}
