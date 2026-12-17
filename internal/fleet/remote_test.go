package fleet

import (
	"testing"
	"time"

	"github.com/blsmth/agentctl/internal/state"
)

func TestRowFromWindowRoundTrip(t *testing.T) {
	since := time.Date(2026, 12, 17, 14, 2, 0, 0, time.UTC)
	w := Window{
		Session: "agentctl-proj", Project: "proj", WindowID: "@12", WindowIndex: 3,
		Agent: "go-engineer~2", State: "blocked", ContextPct: 41, Ticket: "#42",
		Branch: "agent/go-engineer/issue-42", WorktreePath: "/w/t", Parent: "@1",
		Activity: "Editing x.go", PRURL: "https://github.com/o/r/pull/7", PRNumber: 7,
		Issue: 42, StateSince: since.Format(time.RFC3339), PendingTool: "Bash", PendingToolDetail: "go test",
		Recap: "Fixing the thing. More.", RecapSource: "summary", Title: "Fix thing", Role: "build",
		Model: "claude-opus", Label: "#42 · Fix thing", Harness: "pi", Mode: "dispatch",
		Host: "homelab", RemoteParent: RemoteParent{ControllerID: "c1", Window: "@9", SessionID: "s", Agent: "lead"},
	}
	r := RowFromWindow(w)
	if r.Host != "homelab" || r.Remote == nil || *r.Remote != w {
		t.Fatalf("host/remote not kept: %q %+v", r.Host, r.Remote)
	}
	if got := Label(r, Scope{}); got != w.Label {
		t.Errorf("Label = %q, want the host's %q", got, w.Label)
	}
	if !r.StateSince.Equal(since) {
		t.Errorf("StateSince = %v", r.StateSince)
	}
	if r.Recap.Source != RecapSummary || r.Recap.Title != "Fix thing" {
		t.Errorf("recap = %+v", r.Recap)
	}
	if r.PendingTool != "Bash" || r.PendingToolDetail != "go test" {
		t.Errorf("pending = %q %q", r.PendingTool, r.PendingToolDetail)
	}
	if !r.Dispatched || r.Parent != "@1" {
		t.Errorf("dispatched %v parent %q", r.Dispatched, r.Parent)
	}
	// ToWindow of the row reproduces the rendered fields.
	back := ToWindow(r, Meta{Mode: w.Mode, Ticket: w.Ticket, Branch: w.Branch})
	for name, pair := range map[string][2]any{
		"state":    {back.State, w.State},
		"context":  {back.ContextPct, w.ContextPct},
		"activity": {back.Activity, w.Activity},
		"recap":    {back.Recap, w.Recap},
		"source":   {back.RecapSource, w.RecapSource},
		"pr":       {back.PRURL, w.PRURL},
		"pr#":      {back.PRNumber, w.PRNumber},
		"issue":    {back.Issue, w.Issue},
		"model":    {back.Model, w.Model},
		"harness":  {back.Harness, w.Harness},
		"window":   {back.WindowID, w.WindowID},
	} {
		if pair[0] != pair[1] {
			t.Errorf("%s: round trip %v, want %v", name, pair[0], pair[1])
		}
	}
}

func TestRowFromWindowTicketFromRef(t *testing.T) {
	r := RowFromWindow(Window{Ticket: "o/r#17", State: "idle"})
	if r.Ticket != 17 {
		t.Errorf("Ticket = %d", r.Ticket)
	}
	if r.PendingTool != "" {
		t.Error("pending tool set on a non-blocked row")
	}
}

func TestGroupKeyHostPrefix(t *testing.T) {
	tests := []struct {
		g    Group
		want string
	}{
		{Group{Session: "agentctl-x", ProjectDir: "/code/x"}, "/code/x"},
		{Group{Session: "agentctl-x"}, "agentctl-x"},
		{Group{Session: "agentctl-x", ProjectDir: "/code/x", Host: "homelab"}, "homelab:/code/x"},
		{Group{Session: "agentctl-x", Host: "homelab"}, "homelab:agentctl-x"},
	}
	for _, tc := range tests {
		t.Run(tc.want, func(t *testing.T) {
			if got := GroupKey(tc.g); got != tc.want {
				t.Errorf("GroupKey = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFirstBlockedSkipsRemote(t *testing.T) {
	blocked := func(id string) Row { return Row{AgentState: state.AgentState{WindowID: id, State: "blocked"}} }
	groups := []Group{
		{Host: "homelab", Rows: []Row{blocked("@1")}},
		{Rows: []Row{blocked("@2")}},
	}
	if r := FirstBlocked(groups); r == nil || r.WindowID != "@2" {
		t.Fatalf("FirstBlocked = %+v, want the local @2", r)
	}
	if r := FirstBlocked(groups[:1]); r != nil {
		t.Fatalf("FirstBlocked on remote only = %+v", r)
	}
}

func TestLoadMetaRemoteIsEmpty(t *testing.T) {
	if m := LoadMeta(Group{Host: "homelab", RuntimeDir: t.TempDir()}); m == nil || len(m) != 0 {
		t.Fatalf("LoadMeta(remote) = %v", m)
	}
}

func TestParseRollupRoundTrip(t *testing.T) {
	for _, r := range []RollupStatus{RollupBlocked, RollupWorking, RollupDone, RollupIdle} {
		if got := ParseRollup(r.String()); got != r {
			t.Errorf("ParseRollup(%q) = %v", r, got)
		}
	}
}
