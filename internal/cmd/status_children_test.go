package cmd

import (
	"testing"
	"time"

	"github.com/blsmth/agentctl/internal/closedlog"
	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/state"
	"github.com/blsmth/agentctl/internal/verdicts"
)

func TestIsChildOf(t *testing.T) {
	tests := []struct {
		name               string
		by, bySess         string
		parent, parentSess string
		want               bool
	}{
		{"match with sessions", "@1", "s1", "@1", "s1", true},
		{"match, parent session unknown", "@1", "s1", "@1", "", true},
		{"spawned_by without session is untrusted", "@1", "", "@1", "s1", false},
		{"session mismatch (recycled id)", "@1", "old", "@1", "s1", false},
		{"other parent", "@2", "s1", "@1", "s1", false},
		{"no parent", "", "", "@1", "s1", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isChildOf(tc.by, tc.bySess, tc.parent, tc.parentSess); got != tc.want {
				t.Errorf("got %v want %v", got, tc.want)
			}
		})
	}
}

func childRow(wid, by, bySess string) statusRow {
	return statusRow{
		row:  fleet.Row{AgentState: state.AgentState{WindowID: wid, Name: "w" + wid, SessionID: "sess" + wid}},
		meta: fleet.Meta{SpawnedBy: by, SpawnedBySession: bySess},
	}
}

func TestChildRows(t *testing.T) {
	old := closedLoad
	closedLoad = func(time.Time) ([]closedlog.Record, error) {
		return []closedlog.Record{
			{WindowID: "@8", SessionID: "sess8", SpawnedBy: "@1", SpawnedBySession: "psess", PRNumber: 4, ClosedAt: time.Now()},
			{WindowID: "@9", SessionID: "sess9", SpawnedBy: "@1", ClosedAt: time.Now()},                             // untrusted
			{WindowID: "@3", SessionID: "sess@3", SpawnedBy: "@1", SpawnedBySession: "psess", ClosedAt: time.Now()}, // also live
		}, nil
	}
	t.Cleanup(func() { closedLoad = old })

	parent := fleet.Row{Session: "agentctl-p", AgentState: state.AgentState{WindowID: "@1", Name: "orch", SessionID: "psess"}}
	groups := []fleet.Group{{Session: "agentctl-p", Project: "p", Rows: []fleet.Row{parent}}}
	rows := []statusRow{
		childRow("@2", "@1", "psess"),
		childRow("@3", "@1", "psess"),
		childRow("@4", "@1", ""),      // leaked env, no session
		childRow("@5", "@1", "other"), // other session of a recycled id
		childRow("@6", "@7", "psess"),
	}

	got, err := childRows(rows, groups, StatusOptions{ChildrenOf: "@1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].row.WindowID != "@2" || got[1].row.WindowID != "@3" {
		t.Fatalf("live children = %v", ids(got))
	}

	got, err = childRows(rows, groups, StatusOptions{ChildrenOf: "@1", IncludeClosed: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || !got[2].closed || got[2].row.WindowID != "@8" {
		t.Fatalf("with closed = %v", ids(got))
	}
	j := got[2].jsonRow()
	if !j.Closed || j.PRNumber != 4 || j.ParentSession != "psess" || j.State != "closed" {
		t.Errorf("closed json = %+v", j)
	}
}

func ids(rows []statusRow) []string {
	var out []string
	for _, r := range rows {
		out = append(out, r.row.WindowID)
	}
	return out
}

func TestJSONRowVerdict(t *testing.T) {
	if err := verdicts.Append(verdicts.Record{TS: time.Now(), PR: 7061, Repo: "o/r", Verdict: verdicts.Merge}); err != nil {
		t.Fatal(err)
	}
	review := statusRow{meta: fleet.Meta{ReviewPR: 7061, ReviewRepo: "o/r"}}
	if j := review.jsonRow(); j.Verdict != verdicts.Merge || j.ReviewPR != 7061 {
		t.Errorf("review row: verdict %q review_pr %d", j.Verdict, j.ReviewPR)
	}
	worker := statusRow{meta: fleet.Meta{PRNumber: 7061, PRURL: "https://github.com/o/r/pull/7061"}}
	if j := worker.jsonRow(); j.Verdict != verdicts.Merge {
		t.Errorf("worker row verdict %q", j.Verdict)
	}
	other := statusRow{meta: fleet.Meta{PRNumber: 7061, PRURL: "https://github.com/x/y/pull/7061"}}
	if j := other.jsonRow(); j.Verdict != "" {
		t.Errorf("other repo verdict %q, want none", j.Verdict)
	}
}
