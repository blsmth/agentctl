package fleet

import (
	"testing"
	"time"

	"github.com/blsmth/agentctl/internal/state"
	"github.com/blsmth/agentctl/internal/windowstate"
)

func TestToWindow(t *testing.T) {
	since := time.Date(2026, 11, 16, 11, 0, 0, 0, time.UTC)
	row := Row{Session: "agentctl-p", Project: "p", AgentState: state.AgentState{
		Name: "a", WindowID: "@1", State: "blocked", Ticket: 7, LastText: "hello",
	}}
	meta := Meta{Mode: "dispatch", SpawnedBy: "@9", SpawnedBySession: "u", PendingTool: "Bash", PendingToolDetail: "go test ./...", BlockedSince: since}

	w := ToWindow(row, meta)
	if w.Parent != "@9" || w.PendingTool != "Bash" || w.BlockedSince != "2026-11-16T11:00:00Z" || w.Issue != 7 || w.Activity != "hello" || w.PendingToolDetail != "go test ./..." {
		t.Errorf("blocked = %+v", w)
	}

	row.State = "working"
	meta.SpawnedBySession = ""
	w = ToWindow(row, meta)
	if w.PendingTool != "" || w.PendingToolDetail != "" || w.BlockedSince != "" {
		t.Errorf("pending tool must only show while blocked: %+v", w)
	}
	if w.Parent != "" {
		t.Errorf("untrusted parent leaked: %q", w.Parent)
	}
}

func TestToWindowPR(t *testing.T) {
	row := Row{AgentState: state.AgentState{Name: "a", WindowID: "@1", State: "idle", Done: true}}
	w := ToWindow(row, Meta{PRNumber: 61, PRURL: "https://github.com/o/r/pull/61"})
	if w.PRNumber != 61 || w.PRURL != "https://github.com/o/r/pull/61" {
		t.Errorf("PR fields not mapped: %+v", w)
	}
	if w := ToWindow(row, Meta{}); w.PRNumber != 0 || w.PRURL != "" {
		t.Errorf("empty meta produced PR: %+v", w)
	}
}

func TestToWindowRecap(t *testing.T) {
	for _, tc := range []struct {
		name       string
		line       RecapLine
		wantText   string
		wantSource string
	}{
		{"none", RecapLine{}, "", ""},
		{"summary", RecapLine{Text: "Building the app.", Source: RecapSummary}, "Building the app.", "summary"},
		{"task", RecapLine{Text: "#7 Add retry", Source: RecapTask}, "#7 Add retry", "task"},
		{"title", RecapLine{Text: "Fix bug", Source: RecapTitle}, "Fix bug", "title"},
		{"activity", RecapLine{Text: "go test", Source: RecapActivity}, "go test", "activity"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := Row{AgentState: state.AgentState{Name: "a", WindowID: "@1", State: "idle"}, Recap: tc.line}
			w := ToWindow(row, Meta{})
			if w.Recap != tc.wantText || w.RecapSource != tc.wantSource {
				t.Errorf("got %q/%q, want %q/%q", w.Recap, w.RecapSource, tc.wantText, tc.wantSource)
			}
		})
	}
}

func TestCleanRecapStripsHint(t *testing.T) {
	for in, want := range map[string]string{
		"Building it.\n (disable recaps in /config)":          "Building it.",
		"Building it. (disable recaps in /config)":            "Building it.",
		"Building it. (turn off recaps in /config)":           "Building it.",
		"Fixed (the thing) now. (turn off recaps in /config)": "Fixed (the thing) now.",
		"Plain recap": "Plain recap",
	} {
		if got := cleanRecap(in); got != want {
			t.Errorf("cleanRecap(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestToWindowRole(t *testing.T) {
	r := Row{Recap: RecapLine{Text: "full", Source: RecapSummary, Title: "Fixing X", Role: "build"}}
	if w := ToWindow(r, Meta{}); w.Role != "build" || w.Title != "Fixing X" {
		t.Fatalf("window = %+v", w)
	}
	r.Recap.Role = ""
	if w := ToWindow(r, Meta{}); w.Role != "" {
		t.Fatalf("role = %q", w.Role)
	}
}

func TestToWindowModel(t *testing.T) {
	row := Row{AgentState: state.AgentState{Name: "a", WindowID: "@1", State: "idle", ModelName: "claude-x"}}
	if w := ToWindow(row, Meta{}); w.Model != "claude-x" {
		t.Errorf("Model = %q", w.Model)
	}
	if w := ToWindow(Row{}, Meta{}); w.Model != "" {
		t.Errorf("empty row Model = %q", w.Model)
	}
}

func TestTagMetaPendingToolOnlyWhenBlocked(t *testing.T) {
	meta := map[string]Meta{
		"@1": {PendingTool: "Bash", PendingToolDetail: "ls"},
		"@2": {PendingTool: "Read", PendingToolDetail: "/x"},
	}
	rows := []Row{{AgentState: state.AgentState{WindowID: "@1", State: "blocked"}}, {AgentState: state.AgentState{WindowID: "@2", State: "working"}}}
	TagMeta(rows, meta)
	if rows[0].PendingTool != "Bash" || rows[0].PendingToolDetail != "ls" {
		t.Errorf("blocked row = %+v", rows[0])
	}
	if rows[1].PendingTool != "" || rows[1].PendingToolDetail != "" {
		t.Errorf("working row leaked pending tool: %+v", rows[1])
	}
}

func TestToWindowLaunch(t *testing.T) {
	row := Row{AgentState: state.AgentState{Name: "a", WindowID: "@1", State: "idle"}}
	tests := []struct {
		name                         string
		meta                         Meta
		wantLaunch, wantErr, wantLog string
		wantLastError                string
	}{
		{name: "unknown", meta: Meta{}},
		{name: "pending", meta: Meta{Launch: windowstate.LaunchPending, LaunchLog: "/l.log"}, wantLaunch: "pending"},
		{name: "legacy record with a session", meta: Meta{SessionID: "sid"}, wantLaunch: "started"},
		{
			name:       "failed",
			meta:       Meta{Launch: windowstate.LaunchFailed, LaunchError: "boom", LaunchLog: "/l.log"},
			wantLaunch: "failed", wantErr: "boom", wantLog: "/l.log",
		},
		{
			name:       "api error",
			meta:       Meta{SessionID: "sid", Launch: windowstate.LaunchStarted, APIError: "rate_limit"},
			wantLaunch: "started", wantLastError: "rate_limit",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := ToWindow(row, tt.meta)
			if w.Launch != tt.wantLaunch || w.LaunchError != tt.wantErr || w.LaunchLog != tt.wantLog || w.LastError != tt.wantLastError {
				t.Errorf("launch=%q error=%q log=%q last_error=%q", w.Launch, w.LaunchError, w.LaunchLog, w.LastError)
			}
		})
	}
}

func TestToWindowNick(t *testing.T) {
	row := Row{AgentState: state.AgentState{Name: "a", WindowID: "@1", Nick: "proud-raven"}}
	if w := ToWindow(row, Meta{}); w.Nick != "proud-raven" {
		t.Errorf("Nick = %q", w.Nick)
	}
	if w := ToWindow(row, Meta{Nick: "calm-otter"}); w.Nick != "calm-otter" {
		t.Errorf("meta Nick = %q", w.Nick)
	}
	if w := ToWindow(Row{}, Meta{}); w.Nick != "" {
		t.Errorf("empty Nick = %q", w.Nick)
	}
	if r := RowFromWindow(Window{WindowID: "@1", Nick: "proud-raven"}); r.Nick != "proud-raven" {
		t.Errorf("remote row Nick = %q", r.Nick)
	}
}
