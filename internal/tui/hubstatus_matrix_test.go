package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/blsmth/agentctl/internal/fleet"
)

// matrixStatuses are the cases the pane is checked against at every width and
// height.
func matrixStatuses() map[string]*hubStatus {
	working := layoutStatus()
	blocked := layoutStatus()
	blocked.State, blocked.Glyph = "blocked", "⏸"
	blocked.PendingTool, blocked.PendingToolDetail = "Bash", "rm -rf node_modules \x1b[31m&&\x1b[0m\npnpm install --frozen-lockfile"
	yourTurn := &hubStatus{Version: hubStatusVersion, Glyph: "✓", Title: "Writing Backend Rollback Runbook", Project: "apppack",
		State: "your turn", StateSince: statusNow.Add(-14 * time.Hour), Agent: "ll-lead", Extra: []string{"acct ll"}}
	cron := &hubStatus{Version: hubStatusVersion, Glyph: "○", Title: "nightly", State: "idle",
		StateSince: statusNow.Add(-3 * time.Hour), SchedBy: "nightly", SchedAt: statusNow.Add(-3 * time.Hour)}
	kids := layoutStatus()
	kids.Kids, kids.KidsBlocked, kids.KidsWorking = 2, 1, 1
	return map[string]*hubStatus{"working": working, "blocked with tool": blocked, "your turn no recap": yourTurn, "cron": cron, "sub-agents": kids}
}

func TestHubStatusMatrix(t *testing.T) {
	InitStyles()
	// Statusline fields never appear in the pane.
	banned := []string{"opus", "sonnet", "ctx", "context", "cost", "$", "branch", "agent/", "usage", "apppack", "agentctl"}
	for name, st := range matrixStatuses() {
		for _, w := range []int{20, 40, 70, 100, 170} {
			for h := 1; h <= 3; h++ {
				t.Run(fmt.Sprintf("%s/w%d/h%d", name, w, h), func(t *testing.T) {
					lines := renderPlain(st, w, h)
					if len(lines) != h {
						t.Fatalf("%d lines, want %d", len(lines), h)
					}
					for i, l := range lines {
						if lipgloss.Width(l) > w {
							t.Errorf("line %d is %d wide, over %d: %q", i, lipgloss.Width(l), w, l)
						}
						if i > 0 && strings.TrimSpace(l) != "" {
							t.Errorf("line %d not blank: %q", i, l)
						}
					}
					first := lines[0]
					if !strings.HasPrefix(first, " "+st.Glyph) && !strings.HasPrefix(first, st.Glyph) {
						t.Errorf("state pill not first: %q", first)
					}
					for _, b := range banned {
						if strings.Contains(strings.ToLower(first), b) {
							t.Errorf("dropped or statusline field %q in %q", b, first)
						}
					}
					if strings.Contains(first, "nothing to summarise") || strings.Contains(first, "\x1b") {
						t.Errorf("filler or raw escape in %q", first)
					}
					if w >= 100 && st.PendingTool != "" && !strings.Contains(first, "▸ Bash") {
						t.Errorf("needs-you lost: %q", first)
					}
					if w >= 100 && name == "your turn no recap" && !strings.Contains(first, "Waiting on you") {
						t.Errorf("waiting text missing: %q", first)
					}
				})
			}
		}
	}
}

// TestHubStatusClickSpans checks that the PR and ticket click spans are on row 0
// and cover exactly what is drawn, at every width.
func TestHubStatusClickSpans(t *testing.T) {
	InitStyles()
	for name, st := range matrixStatuses() {
		for w := 30; w <= 180; w += 3 {
			t.Run(fmt.Sprintf("%s/w%d", name, w), func(t *testing.T) {
				sel := HubSelection{Session: "s", WindowID: "@1", RuntimeDir: "/p", Status: st}
				out, spans := renderHubStatusLayout(sel, false, w, 1, statusNow)
				line := ansi.Strip(out)
				for _, sp := range spans {
					if sp.y != 0 {
						t.Errorf("span %+v not on row 0", sp)
					}
					cells := ansi.Cut(line, sp.x0, sp.x1)
					if sp.url == st.PRURL && !strings.HasPrefix(strings.TrimSpace(cells), "PR #") {
						t.Errorf("PR span %+v covers %q in %q", sp, cells, line)
					}
					if sp.url == st.TicketURL && st.TicketURL != "" && !strings.HasPrefix(strings.TrimSpace(cells), "#") {
						t.Errorf("ticket span %+v covers %q in %q", sp, cells, line)
					}
				}
			})
		}
	}
	// A PR link survives at a width where only the title and facts fit.
	st := layoutStatus()
	sel := HubSelection{Session: "s", WindowID: "@1", RuntimeDir: "/p", Status: st}
	_, spans := renderHubStatusLayout(sel, false, 62, 1, statusNow)
	if len(spans) == 0 || spans[0].url != st.PRURL {
		t.Errorf("no PR span at w=62: %+v", spans)
	}
}

func TestHubStatusNeedsWinsMiddleSlot(t *testing.T) {
	InitStyles()
	st := matrixStatuses()["blocked with tool"]
	st.Detail.Recap = "A recap that must lose to the needs-you text."
	got := renderPlain(st, 190, 1)[0]
	if !strings.Contains(got, "▸ Bash  rm -rf node_modules && pnpm") || strings.Contains(got, "A recap") {
		t.Errorf("blocked line = %q", got)
	}
	// Needs-you text is bold, the recap is not.
	sel := HubSelection{Session: "s", WindowID: "@1", RuntimeDir: "/p", Status: st}
	if raw := renderHubStatus(sel, false, 190, 1, statusNow); !strings.Contains(raw, fleetBlockedStyle.Bold(true).Render("▸ Bash")) {
		t.Errorf("needs-you not bold: %q", raw)
	}
	// Attention without a pending tool is the same slot.
	att := layoutStatus()
	att.Attention = "ci failing: build"
	if got := renderPlain(att, 190, 1)[0]; !strings.Contains(got, "▸ ci failing: build") || strings.Contains(got, "Moving") {
		t.Errorf("attention line = %q", got)
	}
	// The slot is cut with an ellipsis, never wrapped.
	if got := renderPlain(st, 60, 2); lipgloss.Width(got[0]) > 60 || strings.TrimSpace(got[1]) != "" {
		t.Errorf("wrapped or overflowed: %q", got)
	}
}

func TestHubStatusWaitingSince(t *testing.T) {
	InitStyles()
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	for name, tt := range map[string]struct {
		since time.Time
		want  string
	}{
		"today":     {time.Date(2026, 11, 23, 9, 4, 0, 0, time.UTC), "Waiting on you since 09:04"},
		"yesterday": {time.Date(2026, 11, 22, 4, 10, 0, 0, time.UTC), "Waiting on you since yesterday 04:10"},
		"older":     {time.Date(2026, 11, 10, 4, 10, 0, 0, time.UTC), "Waiting on you since Nov 10"},
		"last year": {time.Date(2025, 11, 10, 4, 10, 0, 0, time.UTC), "Waiting on you since Nov 10, 2025"},
	} {
		t.Run(name, func(t *testing.T) {
			st := &hubStatus{Version: hubStatusVersion, Glyph: "○", Title: "T", State: "idle", StateSince: tt.since}
			text, _ := hubStatusBody(st, false, now)
			if text != tt.want {
				t.Errorf("got %q, want %q", text, tt.want)
			}
		})
	}
	// Working with no recap: the note, else nothing.
	w := &hubStatus{Version: hubStatusVersion, State: "working", StateSince: now}
	if text, _ := hubStatusBody(w, false, now); text != "" {
		t.Errorf("working no recap = %q", text)
	}
	w.Note = "no prompt yet"
	if text, _ := hubStatusBody(w, false, now); text != "no prompt yet" {
		t.Errorf("working with note = %q", text)
	}
}

func TestHubStatusAgeEscalates(t *testing.T) {
	InitStyles()
	waiting := &hubStatus{State: "your turn", StateSince: statusNow.Add(-59 * time.Minute)}
	if got := hubStatusAgeStyle(waiting, statusNow).Render("x"); got != hubStatusDim.Render("x") {
		t.Errorf("under 1h should stay dim")
	}
	waiting.StateSince = statusNow.Add(-time.Hour)
	if got := hubStatusAgeStyle(waiting, statusNow).Render("x"); got != fleetAttentionStyle.Render("x") {
		t.Errorf("1h should escalate")
	}
	waiting.State = "working"
	if got := hubStatusAgeStyle(waiting, statusNow).Render("x"); got != hubStatusDim.Render("x") {
		t.Errorf("a long working age is normal")
	}
}

func TestHubStatusKidsDots(t *testing.T) {
	InitStyles()
	plain := func(st *hubStatus) string { return ansi.Strip(kidsSeg(st).text) }
	tests := []struct {
		name string
		st   hubStatus
		want string
	}{
		{"worst first", hubStatus{Kids: 4, KidsWorking: 2, KidsBlocked: 1}, "⏸ ● ● ○"},
		{"all states", hubStatus{Kids: 5, KidsWorking: 1, KidsBlocked: 1, KidsAttention: 1, KidsDone: 1}, "⏸ " + fleet.AttentionGlyph + " ● ✓ ○"},
		{"exactly eight", hubStatus{Kids: 8, KidsWorking: 8}, "● ● ● ● ● ● ● ●"},
		{"overflow", hubStatus{Kids: 11, KidsBlocked: 2, KidsWorking: 9}, "⏸ ⏸ ● ● ● ● ● ● +3"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			st := tt.st
			seg := kidsSeg(&st)
			if got := plain(&st); got != tt.want {
				t.Errorf("dots = %q, want %q", got, tt.want)
			}
			if seg.w != lipgloss.Width(tt.want) {
				t.Errorf("width = %d, want %d", seg.w, lipgloss.Width(tt.want))
			}
		})
	}
	st := &hubStatus{Kids: 2, KidsBlocked: 1, KidsWorking: 1}
	want := fleetBlockedStyle.Render("⏸") + " " + fleetWorkingStyle.Render("●")
	if got := kidsSeg(st).text; got != want {
		t.Errorf("coloured %q, want %q", got, want)
	}
}

func TestHubStatusLegacyHasNoFiller(t *testing.T) {
	InitStyles()
	st := &hubStatus{Glyph: "●", Title: "Old"}
	if all := strings.Join(renderPlain(st, 60, 1), "\n"); strings.Contains(all, "nothing to summarise") {
		t.Errorf("legacy filler:\n%s", all)
	}
}

// TestHubStatusNeedsSizedBeforeFacts checks a blocked row's reason is laid out
// before the facts: tight, the facts go and the reason stays; wide, the full
// reason shows before any fact appears.
func TestHubStatusNeedsSizedBeforeFacts(t *testing.T) {
	InitStyles()
	st := matrixStatuses()["blocked with tool"]
	st.PendingToolDetail = "rm -rf node_modules && pnpm install --frozen-lockfile"
	got := renderPlain(st, 70, 1)[0]
	if !strings.Contains(got, "▸ Bash  rm -rf") || strings.Contains(got, "#42") || strings.Contains(got, "PR #7") {
		t.Errorf("70 cols: %q, want the tool and some detail and no facts", got)
	}
	// The reason's full width is shown before any fact appears.
	full := lipgloss.Width("▸ Bash  " + st.PendingToolDetail)
	for w := 1; w <= 190; w++ {
		line := renderPlain(st, w, 1)[0]
		if strings.Contains(line, "PR #7") && !strings.Contains(line, st.PendingToolDetail) {
			t.Fatalf("w=%d: a fact before the full reason (need %d cols for it): %q", w, full, line)
		}
	}
	if got := renderPlain(st, 190, 1)[0]; !strings.Contains(got, "PR #7") {
		t.Errorf("190 cols: facts lost: %q", got)
	}
}

func TestHubStatusPillAgeSeparated(t *testing.T) {
	InitStyles()
	for _, w := range []int{40, 100} {
		if got := renderPlain(layoutStatus(), w, 1)[0]; !strings.Contains(got, "WORKING  4m") && !strings.Contains(got, "●  4m") {
			t.Errorf("w=%d: age not set off from the pill: %q", w, got)
		}
	}
	pill, wid := hubStatusPill(layoutStatus(), 100, statusNow)
	if wid != lipgloss.Width(ansi.Strip(pill)) {
		t.Errorf("pill width %d, drawn %d", wid, lipgloss.Width(ansi.Strip(pill)))
	}
}
