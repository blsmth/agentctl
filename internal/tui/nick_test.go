package tui

import (
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/blsmth/agentctl/internal/closedlog"
	"github.com/blsmth/agentctl/internal/tmux"
)

func TestRenderRowShowsNick(t *testing.T) {
	InitStyles()
	m := FleetModel{}
	for _, tt := range []struct {
		name     string
		cw       int
		selected bool
		nick     string
		wantNick bool
	}{
		{"narrow 80", 80, false, "proud-raven", true},
		{"narrow 40", 40, false, "proud-raven", true},
		{"wide 400", 400, false, "proud-raven", true},
		{"selected", 60, true, "proud-raven", true},
		{"no nick", 80, false, "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := testRow("worker", "agentctl-myproj", "working", "Editing a file with a long path that keeps going and going")
			r.Nick = tt.nick
			r.ShortTitle = "Fix the flaky scheduler test in the hub"
			line := strings.Split(m.renderRow(r, tt.selected, tt.cw), "\n")[0]
			if w := lipgloss.Width(line); w > tt.cw {
				t.Fatalf("width %d > %d: %q", w, tt.cw, ansi.Strip(line))
			}
			plain := ansi.Strip(line)
			if got := strings.Contains(plain, "proud-raven"); got != tt.wantNick {
				t.Errorf("nick shown = %v, want %v: %q", got, tt.wantNick, plain)
			}
			if !tt.wantNick && strings.Contains(plain, " - ") {
				t.Errorf("a row without a nick shows a placeholder: %q", plain)
			}
		})
	}
}

func TestRenderRowNickSurvivesTitleTruncation(t *testing.T) {
	InitStyles()
	r := testRow("worker", "agentctl-myproj", "working", "")
	r.Nick = "proud-raven"
	r.ShortTitle = strings.Repeat("a very long title ", 10)
	plain := ansi.Strip(FleetModel{}.renderRow(r, false, 40))
	if !strings.Contains(plain, "proud-raven") {
		t.Fatalf("nick lost at 40 columns: %q", plain)
	}
}

func TestRowHaystackHasNick(t *testing.T) {
	r := testRow("worker", "s", "idle", "")
	r.Nick = "proud-raven"
	if !searchMatch(parseQuery("raven"), rowHaystack(r)) {
		t.Error("live row not found by nick")
	}
	rec := closedlog.Record{Nick: "proud-raven"}
	if !searchMatch(parseQuery("raven"), closedHaystack(rec)) {
		t.Error("closed record not found by nick")
	}
}

func TestCardShowsNick(t *testing.T) {
	InitStyles()
	r := testRow("worker", "s1", "idle", "")
	r.Nick = "proud-raven"
	out := ansi.Strip(strings.Join(cardContent(r, nil, "", time.Unix(1_000_000, 0), 40, newCardStyles()), "\n"))
	if !strings.Contains(out, "nick") || !strings.Contains(out, "proud-raven") {
		t.Errorf("card lacks the nick line: %q", out)
	}
}

func TestClosedRowShowsNick(t *testing.T) {
	InitStyles()
	l := fleetLine{kind: fleetLineClosed, closed: closedlog.Record{
		Nick: "proud-raven", ShortTitle: "Fix the flaky scheduler test in the hub", ClosedAt: time.Now().Add(-2 * time.Hour),
	}}
	for _, cw := range []int{40, 80, 200} {
		out := ansi.Strip(renderClosedRow(l, false, cw, closedBtnState{}))
		if !strings.Contains(out, "proud-raven") {
			t.Errorf("cw=%d: closed row lacks the nick: %q", cw, out)
		}
		if lipgloss.Width(out) > cw {
			t.Errorf("cw=%d: width %d", cw, lipgloss.Width(out))
		}
	}
}

func TestChromeBarShowsOwnNick(t *testing.T) {
	isolateConfig(t)
	f := newChromeFixture(t, []tmux.WindowInfo{{ID: "@1", Name: "● go-engineer"}, {ID: "@2", Name: "python-eng"}})
	f.writeRecord(t, "@1", `{"state":"working","instance":"go-engineer","nick":"proud-raven"}`)
	f.writeRecord(t, "@2", `{"state":"working","instance":"python-eng","nick":"calm-otter"}`)
	m := f.model("@1")
	m.rebuild(true)
	m.width = 120
	line := ansi.Strip(m.renderTabLine(120))
	if !strings.Contains(line, "proud-raven") || strings.Contains(line, "calm-otter") {
		t.Errorf("tab line = %q", line)
	}
	if w := lipgloss.Width(m.renderTabLine(120)); w != 120 {
		t.Errorf("tab line width = %d, want 120", w)
	}
	// Too narrow for the segment: tabs win.
	if narrow := ansi.Strip(m.renderTabLine(30)); strings.Contains(narrow, "proud-raven") {
		t.Errorf("nick drawn without room: %q", narrow)
	}
}

func TestHudHeaderAndStreamShowNick(t *testing.T) {
	InitStyles()
	m := newTestHud()
	m.agentName = "go-engineer"
	m.nick = "proud-raven"
	if h := ansi.Strip(m.renderHeader(80)); !strings.Contains(h, "proud-raven") {
		t.Errorf("header = %q", h)
	}
	m.nick = ""
	if h := ansi.Strip(m.renderHeader(80)); strings.Contains(h, "raven") {
		t.Errorf("header = %q", h)
	}

	e, ok := outgoingMessage(time.Unix(1, 0), "id", map[string]any{"to": "brandon-agentctl-265-proud-raven", "message": "hi"})
	if !ok || !strings.Contains(e.Summary, "→ proud-raven ") || strings.Contains(e.Summary, "brandon") {
		t.Errorf("summary = %q", e.Summary)
	}
	if e.Peer != "brandon-agentctl-265-proud-raven" {
		t.Errorf("peer must keep the full name, got %q", e.Peer)
	}
	e, _ = outgoingMessage(time.Unix(1, 0), "id", map[string]any{"to": "some-plain-name", "message": "hi"})
	if !strings.Contains(e.Summary, "→ some-plain-name ") {
		t.Errorf("summary = %q", e.Summary)
	}
}
