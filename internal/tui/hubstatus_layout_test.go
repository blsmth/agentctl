package tui

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/windowstate"
)

func layoutStatus() *hubStatus {
	return &hubStatus{
		Version: hubStatusVersion, Glyph: "●", Title: "Status pane", Project: "agentctl",
		State: "working", StateSince: statusNow.Add(-4 * time.Minute),
		Detail: rowDetailParts{Recap: "Moving the detail out of the hub list into a pane."},
		Ticket: 42, Agent: "go-engineer",
		PRNumber: 7, PRURL: "https://example.test/pull/7", ParentTitle: "Fleet view overhaul work",
	}
}

func renderPlain(st *hubStatus, w, h int) []string {
	sel := HubSelection{Session: "s", WindowID: "@1", RuntimeDir: "/p", Status: st}
	return strings.Split(ansi.Strip(renderHubStatus(sel, false, w, h, statusNow)), "\n")
}

func TestHubStatusLayout(t *testing.T) {
	InitStyles()
	blocked := layoutStatus()
	blocked.State, blocked.Glyph = "blocked", "⏸"
	blocked.PendingTool, blocked.PendingToolDetail = "Bash", "rm -rf node_modules && npm install --legacy-peer-deps --foreground-scripts"
	trust := layoutStatus()
	trust.State, trust.Glyph = "blocked", "⏸"
	trust.PendingTool, trust.PendingToolDetail = windowstate.PendingTrust, "/repo/.worktrees/agent-x"
	blockedNoTool := layoutStatus()
	blockedNoTool.State, blockedNoTool.Glyph = "blocked", "⏸"
	cron := &hubStatus{Version: hubStatusVersion, Glyph: "○", Title: "nightly", State: "idle",
		SchedBy: "nightly", SchedAt: statusNow.Add(-3 * time.Hour), Note: "no prompt yet · 3h"}
	fresh := &hubStatus{Version: hubStatusVersion, Glyph: "○", Title: "go-engineer", State: "idle", Agent: "go-engineer"}

	donePR := layoutStatus()
	donePR.State, donePR.Glyph, donePR.StateSince, donePR.PRNumber = "done", "✓", statusNow.Add(-time.Hour), 12
	kids := layoutStatus()
	kids.Kids, kids.KidsBlocked, kids.KidsWorking, kids.Extra = 3, 1, 2, []string{"acct work"}
	agentOnly := &hubStatus{Version: hubStatusVersion, Glyph: "●", Title: "Status pane", Project: "agentctl", Agent: "go-engineer",
		State: "working", StateSince: statusNow.Add(-4 * time.Minute), Detail: rowDetailParts{Recap: "Recap sentence."}}
	untitled := &hubStatus{Version: hubStatusVersion, Glyph: "●", Title: "Fixed the build", TitleFromRecap: true, State: "working",
		Detail: rowDetailParts{Recap: "Fixed the build. Then added tests."}}

	idleRecap := layoutStatus()
	idleRecap.State, idleRecap.Glyph, idleRecap.PRNumber, idleRecap.PRURL = "idle", "○", 0, ""
	idleRecap.Detail.Recap = "Moving the detail out of the hub list. Then it kept going."
	withRole := layoutStatus()
	withRole.Role = "review"
	noPR := layoutStatus()
	noPR.PRNumber, noPR.PRURL, noPR.Ticket, noPR.Agent, noPR.ParentTitle = 0, "", 0, "", ""

	tests := []struct {
		name    string
		st      *hubStatus
		w       int
		want    []string // substrings of the plain line, in order
		wantNot []string
	}{
		{"working wide", layoutStatus(), 190,
			[]string{"● WORKING  4m", "Status pane", "Moving the detail out of the hub list into a pane", "#42 │ PR #7 │ ← Fleet view overhaul work"},
			[]string{"go-engineer", "agentctl", "opus", "ctx", "$1", "▌"}},
		{"blocked: needs-you beats the recap", blocked, 190,
			[]string{"⏸ BLOCKED", "Status pane", "▸ Bash  rm -rf node_modules", "PR #7"}, []string{"Moving"}},
		{"blocked on folder trust", trust, 190,
			[]string{"▸ folder trust  /repo/.worktrees/agent-x"}, []string{"Moving"}},
		{"blocked without a tool shows the recap", blockedNoTool, 190, []string{"BLOCKED", "Moving the detail"}, []string{"▸"}},
		{"idle with recap", idleRecap, 150, []string{"IDLE", "Status pane", "Moving the detail out of the hub list"}, []string{"Then it kept going", "▸"}},
		{"role chip", withRole, 100, []string{"WORKING", "review · Status pane"}, nil},
		{"cron no recap", cron, 100, []string{"nightly", "no prompt yet", "⏲ nightly │ fired 3h"}, nil},
		{"done with PR", donePR, 100, []string{"DONE", "PR #12"}, nil},
		{"child tally", kids, 100, []string{"⏸ ● ● │ acct work"}, nil},
		{"no PR", noPR, 100, []string{"WORKING", "Status pane", "Moving the detail"}, []string{"PR #"}},
		{"agent only shows its name", fresh, 60, []string{"IDLE"}, []string{"ctx", "$", "│  │"}},
		{"agent name is not a fact on the line", agentOnly, 100, []string{"WORKING  4m", "Recap sentence"}, []string{"go-engineer"}},
		{"untitled recap not repeated", untitled, 100, []string{"Fixed the build", "Then added tests"}, nil},
		// Narrow: the middle slot goes first, then facts, the title last.
		{"narrow 1: middle slot dropped first", layoutStatus(), 62,
			[]string{"WORKING  4m", "Status pane", "#42 │ PR #7"}, []string{"Moving", "go-engineer"}},
		{"narrow 2: facts drop whole segments", layoutStatus(), 52,
			[]string{"WORKING", "Status pane", "#42 │ PR #7"}, []string{"Moving", "go-engineer", "←"}},
		{"narrow 3: then all facts, title kept", layoutStatus(), 30,
			[]string{"WORKING", "Status pane"}, []string{"Moving", "PR #7", "#42"}},
		{"narrow 4: title cut last", layoutStatus(), 12, []string{"…"}, []string{"Moving", "PR #7"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lines := renderPlain(tt.st, tt.w, 1)
			if len(lines) != 1 {
				t.Fatalf("%d lines, want 1", len(lines))
			}
			if lipgloss.Width(lines[0]) > tt.w {
				t.Errorf("line is %d wide, over %d: %q", lipgloss.Width(lines[0]), tt.w, lines[0])
			}
			at := 0
			for _, w := range tt.want {
				i := strings.Index(lines[0][at:], w)
				if i < 0 {
					t.Errorf("missing %q (in order) in:\n%s", w, lines[0])
					continue
				}
				at += i + len(w)
			}
			for _, w := range tt.wantNot {
				if strings.Contains(lines[0], w) {
					t.Errorf("unexpected %q in:\n%s", w, lines[0])
				}
			}
		})
	}
}

func TestHubStatusLayoutTallerPaneStaysOneLine(t *testing.T) {
	InitStyles()
	lines := renderPlain(layoutStatus(), 100, 4)
	if len(lines) != 4 || !strings.Contains(lines[0], "WORKING") {
		t.Fatalf("lines = %q", lines)
	}
	for _, l := range lines[1:] {
		if strings.TrimSpace(l) != "" {
			t.Errorf("content below the line: %q", lines)
		}
	}
}

func TestHubStatusFooterDropOrder(t *testing.T) {
	InitStyles()
	st := layoutStatus()
	st.Kids, st.KidsBlocked, st.KidsWorking = 3, 1, 2
	st.Extra = []string{"acct work"}
	full := ansi.Strip(hubStatusFooter(st, 400, statusNow))
	if !strings.Contains(full, "⏸ ● ● │ acct work") {
		t.Fatalf("full footer = %q", full)
	}
	// Whole facts go, never half of one: the parent, then the account; each stays gone as the width shrinks.
	markers := []string{"←", "acct work"}
	gone := make([]int, len(markers)) // widest width at which each is absent
	for w := 400; w >= 40; w-- {
		got := ansi.Strip(hubStatusFooter(st, w, statusNow))
		if lipgloss.Width(got) > w {
			t.Fatalf("w=%d: footer is %d wide: %q", w, lipgloss.Width(got), got)
		}
		for i, m := range markers {
			if !strings.Contains(got, m) && gone[i] == 0 {
				gone[i] = w
			}
			if strings.Contains(got, m) && gone[i] != 0 {
				t.Fatalf("w=%d: %q came back after dropping at %d", w, m, gone[i])
			}
		}
		for _, keep := range []string{"PR #7", "#42", "⏸"} {
			if !strings.Contains(got, keep) {
				t.Fatalf("w=%d: never-dropped %q missing in %q", w, keep, got)
			}
		}
	}
	if gone[0] == 0 || gone[0] < gone[1] {
		t.Errorf("drop widths parent=%d account=%d, want the parent first, then the account", gone[0], gone[1])
	}
	if strings.Contains(full, "go-engineer") {
		t.Errorf("agent name in the one-line facts: %q", full)
	}
	// Overflowing never-drop facts are end-truncated.
	st3 := &hubStatus{Version: hubStatusVersion, PRNumber: 1234, Ticket: 99, Extra: []string{"acct a-very-long-account-name"}}
	if got := ansi.Strip(hubStatusFooter(st3, 10, statusNow)); lipgloss.Width(got) > 10 || !strings.HasSuffix(got, "…") {
		t.Errorf("not truncated: %q", got)
	}
	// Nothing to show: no footer at all.
	if got := hubStatusFooter(&hubStatus{Version: hubStatusVersion}, 80, statusNow); got != "" {
		t.Errorf("empty footer = %q", got)
	}
	// An agent name that repeats the title adds nothing.
	if got := hubStatusFooter(&hubStatus{Version: hubStatusVersion, Agent: "x", Title: "x"}, 80, statusNow); got != "" {
		t.Errorf("repeated agent footer = %q", got)
	}
}

func TestAfterFirstSentence(t *testing.T) {
	for in, want := range map[string]string{
		"One. Two three.":      "Two three.",
		"Only one sentence.":   "",
		"No end":               "",
		"See a.b.c now. Next!": "Next!",
		"  A!  B ":             "B",
	} {
		if got := afterFirstSentence(in); got != want {
			t.Errorf("afterFirstSentence(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHubStatusPRHyperlink(t *testing.T) {
	InitStyles()
	got := hubStatusFooter(layoutStatus(), 200, statusNow)
	if !strings.Contains(got, "\x1b]8;;https://example.test/pull/7") {
		t.Errorf("no OSC 8 link in %q", got)
	}
}

func TestHubStatusLegacyBlockStillRenders(t *testing.T) {
	InitStyles()
	st := &hubStatus{Glyph: "●", Title: "Old", Project: "p", Chips: []string{"#1", "go-engineer"},
		Detail: rowDetailParts{Recap: "recap text. More."}}
	lines := renderPlain(st, 60, 1)
	if len(lines) != 1 || !strings.Contains(lines[0], "● Old") || !strings.Contains(lines[0], "recap text") ||
		strings.Contains(lines[0], "More") || strings.Contains(lines[0], "[#1]") {
		t.Errorf("legacy block: %q", lines)
	}
	if narrow := renderPlain(st, 14, 1); lipgloss.Width(narrow[0]) > 14 || !strings.Contains(narrow[0], "Old") {
		t.Errorf("narrow legacy block: %q", narrow)
	}
}

func TestHubStatusJSONRoundTrip(t *testing.T) {
	st := layoutStatus()
	data, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "sched_at") || strings.Contains(string(data), "pending_tool") {
		t.Errorf("zero fields not omitted: %s", data)
	}
	var back hubStatus
	if err := json.Unmarshal(data, &back); err != nil || !back.StateSince.Equal(st.StateSince) || back.PRURL != st.PRURL {
		t.Errorf("round trip: %v %+v", err, back)
	}
	// A file from the previous layout (branch, model, cost) still decodes.
	var prev hubStatus
	if err := json.Unmarshal([]byte(`{"v":2,"glyph":"●","branch":"b","model":"opus","ctx_pct":5,"cost_usd":1,"start_time":9}`), &prev); err != nil || prev.Version != 2 {
		t.Fatalf("previous file: %v %+v", err, prev)
	}
	// An old file (no new fields) decodes and renders.
	var old hubStatus
	if err := json.Unmarshal([]byte(`{"glyph":"●","title":"T","detail":{},"chips":["#1"]}`), &old); err != nil || old.Version != 0 {
		t.Fatalf("old file: %v %+v", err, old)
	}
}

func TestHubStatusForPublishes(t *testing.T) {
	InitStyles()
	mk := func(id, parent, state string) fleet.Row {
		r := testRow("w"+id, "s", state, "")
		r.Session, r.WindowID, r.Parent = "s", id, parent
		return r
	}
	parent := mk("@1", "", "idle")
	parent.Recap = fleet.RecapLine{Title: "Orchestrating", Text: "x", Source: fleet.RecapSummary}
	parent.TurnDone = true
	b, w, d := mk("@2", "@1", "blocked"), mk("@3", "@1", "working"), mk("@4", "@1", "idle")
	b.Dispatched, b.Detached = true, false
	b.Branch, b.PendingTool, b.PendingToolDetail = "agent/x/1", "Bash", "ls"
	b.ModelName, b.CostUSD, b.ContextPct, b.PRNumber, b.PRURL = "claude-opus-4-7[1m]", 2.5, 55, 9, "https://x/9"
	b.Backend, b.Account = "nous", "work"
	b.StateSince = statusNow
	groups := []fleet.Group{{Session: "s", Rows: []fleet.Row{parent, b, w, d}}}

	if st := hubStatusFor(parent, fleetDisplay{}, groups); st.State != "your turn" || st.Kids != 3 || st.KidsBlocked != 1 || st.KidsWorking != 1 {
		t.Errorf("parent status = %+v", st)
	}
	st := hubStatusFor(b, fleetDisplay{defaultAccount: "personal"}, groups)
	if st.State != "blocked" || st.PendingTool != "Bash" || st.ParentTitle != "Orchestrating" ||
		st.PRURL != "https://x/9" || !st.StateSince.Equal(statusNow) || st.Version != hubStatusVersion {
		t.Errorf("child status = %+v", st)
	}
	if len(st.Extra) != 2 || st.Extra[0] != "nous" || st.Extra[1] != "acct work" {
		t.Errorf("extra = %v", st.Extra)
	}
	// Pending tool is meaningless unless blocked.
	w.PendingTool = "Read"
	if st := hubStatusFor(w, fleetDisplay{}, groups); st.PendingTool != "" || st.State != "working" {
		t.Errorf("working status = %+v", st)
	}
	done := mk("@5", "", "idle")
	done.Done = true
	if st := hubStatusFor(done, fleetDisplay{}, nil); st.State != "done" {
		t.Errorf("done state = %q", st.State)
	}
}
