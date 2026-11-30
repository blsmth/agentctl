package tui

import (
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/blsmth/agentctl/internal/theme"
	"github.com/blsmth/agentctl/internal/verdicts"
)

const (
	r2PRURL     = "https://github.com/acme/app/pull/418"
	r2TicketURL = "https://github.com/acme/app/issues/42"
)

func r2Selection() HubSelection {
	st := layoutStatus()
	st.Ticket, st.TicketURL = 42, r2TicketURL
	st.PRNumber, st.PRURL = 418, r2PRURL
	st.Verdict = verdicts.Blocked
	return HubSelection{Session: "s", WindowID: "@1", RuntimeDir: "/p/.agentctl", Status: st}
}

// stubOpener replaces the browser opener and returns what it was asked to open.
func stubOpener(t *testing.T) *[]string {
	t.Helper()
	var got []string
	old := openURL
	openURL = func(u string) error { got = append(got, u); return nil }
	t.Cleanup(func() { openURL = old })
	return &got
}

// colOf is the display column of the first occurrence of sub on line y.
func colOf(t *testing.T, out string, y int, sub string) int {
	t.Helper()
	line := strings.Split(ansi.Strip(out), "\n")[y]
	i := strings.Index(line, sub)
	if i < 0 {
		t.Fatalf("%q not on line %d: %q", sub, y, line)
	}
	return lipgloss.Width(line[:i])
}

func TestHubStatusClickOpensLinks(t *testing.T) {
	InitStyles()
	for _, w := range []int{140, 100, 70} {
		t.Run("w"+strconv.Itoa(w), func(t *testing.T) {
			opened := stubOpener(t)
			focused := 0
			m := HubStatusModel{sel: r2Selection(), width: w, height: 1, focusViewer: func() error { focused++; return nil }}
			out, spans := renderHubStatusLayout(m.sel, false, w, 1, statusNow)
			plain := strings.Split(ansi.Strip(out), "\n")
			y := 0
			if len(plain) != 1 || !strings.Contains(plain[0], "PR #418") {
				t.Fatalf("no PR fact at w=%d:\n%s", w, ansi.Strip(out))
			}
			click := func(x, y int, b tea.MouseButton) {
				_, cmd := m.Update(tea.MouseClickMsg{X: x, Y: y, Button: b})
				if cmd != nil {
					cmd()
				}
			}
			px := colOf(t, out, y, "PR #418")
			click(px, y, tea.MouseLeft)
			click(px+6, y, tea.MouseLeft)
			if len(*opened) != 2 || (*opened)[0] != r2PRURL || (*opened)[1] != r2PRURL {
				t.Fatalf("opened = %v, want the PR URL twice", *opened)
			}
			tx := colOf(t, out, y, "#42")
			click(tx, y, tea.MouseLeft)
			if got := (*opened)[len(*opened)-1]; got != r2TicketURL {
				t.Fatalf("ticket click opened %q", got)
			}
			if focused != 0 {
				t.Fatalf("link clicks moved focus (%d)", focused)
			}
			n := len(*opened)
			click(px-1, y, tea.MouseLeft) // the separator before the PR fact
			click(px, y, tea.MouseRight)  // not a left click
			click(0, 0, tea.MouseLeft)    // the state pill
			if len(*opened) != n || focused != 3 {
				t.Fatalf("elsewhere: opened %v, focused %d; want focus x3 and no open", *opened, focused)
			}
			for _, sp := range spans {
				if sp.y != 0 || sp.x1 > w || sp.x0 < 0 {
					t.Errorf("span %+v outside the pane (w=%d)", sp, w)
				}
			}
		})
	}
}

func TestHubStatusSpansFollowTruncation(t *testing.T) {
	InitStyles()
	st := r2Selection().Status
	// Squeeze until the line is end-truncated: spans must never run past it.
	for w := 60; w >= 8; w-- {
		line, spans := hubStatusFooterSpans(st, w, statusNow)
		for _, sp := range spans {
			if sp.x1 > w || sp.x0 >= sp.x1 {
				t.Fatalf("w=%d: span %+v over line %q", w, sp, ansi.Strip(line))
			}
			if lipgloss.Width(line) < sp.x1 {
				t.Fatalf("w=%d: span %+v past the %d-wide line", w, sp, lipgloss.Width(line))
			}
		}
	}
}

func TestHubStatusVerdictLabels(t *testing.T) {
	InitStyles()
	tests := []struct {
		verdict, want string
		style         lipgloss.Style
	}{
		{verdicts.Merge, "PR #418", hubStatusDim},
		{verdicts.MergeWithFollowup, "PR #418", hubStatusDim},
		{verdicts.Blocked, "PR #418 · changes", fleetAttentionStyle},
		{verdicts.NeedsBrendan, "PR #418 · needs you", fleetBlockedStyle},
		{"", "PR #418", hubStatusDim},
		{"WHAT", "PR #418", hubStatusDim},
	}
	for _, tt := range tests {
		t.Run(tt.verdict, func(t *testing.T) {
			st := &hubStatus{PRNumber: 418, PRURL: r2PRURL, Verdict: tt.verdict}
			seg := prSeg(st, footPlan{})
			if got := ansi.Strip(strings.ReplaceAll(strings.ReplaceAll(seg.text, ansi.SetHyperlink(r2PRURL), ""), ansi.ResetHyperlink(), "")); got != tt.want {
				t.Errorf("text = %q, want %q", got, tt.want)
			}
			if seg.w != lipgloss.Width(tt.want) || seg.link != r2PRURL {
				t.Errorf("w=%d link=%q", seg.w, seg.link)
			}
			if label, style := hubStatusVerdict(tt.verdict); label != "" && style.Render("x") != tt.style.Render("x") {
				t.Errorf("style for %s", tt.verdict)
			}
		})
	}
	// Dropped before anything else is lost when the line is narrow.
	st := &hubStatus{Version: hubStatusVersion, PRNumber: 418, PRURL: r2PRURL, Verdict: verdicts.Blocked}
	if got := ansi.Strip(hubStatusFooter(st, 10, statusNow)); got != "PR #418" {
		t.Errorf("narrow footer = %q", got)
	}
}

func TestHubStatusPollLooksUpVerdict(t *testing.T) {
	InitStyles()
	var gotPR int
	var gotRepo string
	m := HubStatusModel{
		read: func() (HubSelection, error) { return r2Selection(), nil },
		lookupVerdict: func(pr int, repo string) string {
			gotPR, gotRepo = pr, repo
			return verdicts.Blocked
		},
	}
	m.poll()
	if gotPR != 418 || gotRepo != "acme/app" || m.sel.Status.Verdict != verdicts.Blocked {
		t.Fatalf("lookup got %d %q, verdict %q", gotPR, gotRepo, m.sel.Status.Verdict)
	}
}

func TestTicketURLFor(t *testing.T) {
	old := ticketRepoSlug
	t.Cleanup(func() { ticketRepoSlug = old })
	calls := 0
	ticketRepoSlug = func(dir string) string { calls++; return "acme/other" }
	if got := ticketURLFor(&hubStatus{Ticket: 5, PRURL: r2PRURL}, "/x/.agentctl"); got != "https://github.com/acme/app/issues/5" {
		t.Errorf("from PR url = %q", got)
	}
	if calls != 0 {
		t.Errorf("git consulted despite a PR URL")
	}
	for range 3 {
		if got := ticketURLFor(&hubStatus{Ticket: 5}, "/r2-remote/.agentctl"); got != "https://github.com/acme/other/issues/5" {
			t.Errorf("from remote = %q", got)
		}
	}
	if calls != 1 {
		t.Errorf("remote resolved %d times, want 1 (cached)", calls)
	}
	if got := ticketURLFor(&hubStatus{}, "/x/.agentctl"); got != "" {
		t.Errorf("no ticket = %q", got)
	}
}

// TestHubStatusNoTint checks the pane is padded to the full width with no
// background colour, whatever the theme's surface colour.
func TestHubStatusNoTint(t *testing.T) {
	InitStyles()
	for _, w := range []int{20, 40, 70, 100} {
		t.Run(strconv.Itoa(w), func(t *testing.T) {
			lines, spans := hubStatusLayout(r2Selection().Status, w, 1, statusNow)
			out, _ := renderHubStatusLines(lines, spans, w, 1)
			if got := lipgloss.Width(out); got != w {
				t.Errorf("line is %d wide, want %d", got, w)
			}
			// SGR 48 sets a background; 40-47 and 100-107 are the basic ones.
			for _, seq := range []string{"\x1b[48;", ";48;", "\x1b[4" + "0m"} {
				if strings.Contains(out, seq) {
					t.Errorf("background colour %q in %q", seq, out)
				}
			}
		})
	}
}

func TestHubStatusPollNoVerdictWithoutRepo(t *testing.T) {
	InitStyles()
	calls := 0
	m := HubStatusModel{
		read: func() (HubSelection, error) {
			sel := r2Selection()
			sel.Status.PRURL = ""
			return sel, nil
		},
		lookupVerdict: func(int, string) string { calls++; return verdicts.Merge },
	}
	m.poll()
	if calls != 0 || m.sel.Status.Verdict != "" {
		t.Fatalf("no pr_url: lookups=%d verdict=%q, want none", calls, m.sel.Status.Verdict)
	}
	m.read = func() (HubSelection, error) { return r2Selection(), nil }
	m.poll()
	if calls != 1 || m.sel.Status.Verdict != verdicts.Merge {
		t.Fatalf("with pr_url: lookups=%d verdict=%q", calls, m.sel.Status.Verdict)
	}
}

func TestHubStatusDimReadsOnBase(t *testing.T) {
	palettes := []theme.Theme{
		{Name: "dark", Base: "#1e1e2e", Surface: "#313244", Subtle: "#6c7086", Text: "#cdd6f4"},
		{Name: "light", Base: "#eff1f5", Surface: "#ccd0da", Subtle: "#8c8fa1", Text: "#4c4f69"},
	}
	for _, th := range palettes {
		t.Run(th.Name, func(t *testing.T) {
			c, ok := contrastRatio(hubStatusDimColor(th), th.Base)
			if !ok || c < hubStatusMinContrast {
				t.Errorf("dim %s on %s: contrast %.2f < %.1f", hubStatusDimColor(th), th.Base, c, hubStatusMinContrast)
			}
		})
	}
}

func TestHubStatusLinksAreMarked(t *testing.T) {
	InitStyles()
	st := r2Selection().Status
	plain := *st
	plain.TicketURL, plain.PRURL = "", ""
	linked, _ := hubStatusFooterSpans(st, 120, statusNow)
	unlinked, _ := hubStatusFooterSpans(&plain, 120, statusNow)
	if !strings.Contains(linked, "\x1b[4;") && !strings.Contains(linked, ";4;") && !strings.Contains(linked, "[4m") {
		t.Errorf("linked facts are not underlined: %q", linked)
	}
	if strings.Contains(unlinked, hubStatusLink.Render("PR #418")) || strings.Contains(unlinked, hubStatusLink.Render("#42")) {
		t.Errorf("facts without a URL must not look clickable: %q", unlinked)
	}
	if ansi.Strip(linked) != ansi.Strip(unlinked) && lipgloss.Width(linked) != lipgloss.Width(unlinked) {
		t.Errorf("styling changed the width")
	}
}

func TestHubStatusTitleWinsOverEverything(t *testing.T) {
	InitStyles()
	st := layoutStatus()
	st.Title = "A long and descriptive title for the row"
	st.Detail.Recap = "A recap that is not needed when the line is short."
	// The title is whole at every width where it fits beside the pill; the
	// middle slot and the facts go first.
	for w := 100; w >= 60; w-- {
		got := renderPlain(st, w, 1)[0]
		if !strings.Contains(got, st.Title) {
			t.Errorf("w=%d: title cut while room remained: %q", w, got)
		}
	}
	// Only when even the title does not fit is it cut, with an ellipsis, and
	// by then nothing else is on the line.
	got := renderPlain(st, 30, 1)[0]
	if !strings.Contains(got, "…") || strings.Contains(got, "PR #") || strings.Contains(got, "recap") {
		t.Errorf("w=30: %q", got)
	}
}
