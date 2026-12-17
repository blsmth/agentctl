package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/blsmth/agentctl/internal/remoteapproval"
)

const issueCmd = "agentctl dispatch --issue 427 --agent go-engineer"

func issueModel(info *remoteapproval.IssueInfo, prompt string, opts ...DispatchPreviewOption) DispatchPreviewModel {
	d := remoteapproval.Details{Issue: info}
	opts = append([]DispatchPreviewOption{WithDetails(d)}, opts...)
	return NewDispatchPreview("lead", "go-engineer", 427, prompt, "", issueCmd, opts...)
}

func viewLines(m DispatchPreviewModel) []string {
	return strings.Split(ansi.Strip(m.View().Content), "\n")
}

func lineWith(t *testing.T, lines []string, sub string) string {
	t.Helper()
	for _, l := range lines {
		if strings.Contains(l, sub) {
			return l
		}
	}
	t.Fatalf("no line contains %q:\n%s", sub, strings.Join(lines, "\n"))
	return ""
}

func TestDispatchPreviewIssue_Row(t *testing.T) {
	tests := []struct {
		name    string
		info    *remoteapproval.IssueInfo
		want    []string
		notWant []string
	}{
		{"no details (older hook)", nil, []string{"Issue        #427"}, []string{"unavailable"}},
		{"open", &remoteapproval.IssueInfo{Title: "Show the issue", State: "OPEN", Labels: []string{"go", "ux"}},
			[]string{"Issue        #427 Show the issue · go, ux"}, []string{"closed"}},
		{"closed", &remoteapproval.IssueInfo{Title: "Old work", State: "CLOSED", Labels: []string{"go"}},
			[]string{"#427 closed · Old work · go"}, nil},
		{"unavailable", &remoteapproval.IssueInfo{Unavailable: "timed out after 3s"},
			[]string{"#427 details unavailable: timed out after 3s"}, []string{"(issue details"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := ansi.Strip(issueModel(tt.info, "## Issue #427: x\n\nbody").View().Content)
			for _, w := range tt.want {
				if !strings.Contains(v, w) {
					t.Errorf("view missing %q:\n%s", w, v)
				}
			}
			for _, w := range tt.notWant {
				if strings.Contains(v, w) {
					t.Errorf("view has %q:\n%s", w, v)
				}
			}
		})
	}
}

// TestDispatchPreviewIssue_RowOneLine pins that a long (and wide) title is
// cut to the content width, so PopupSize's line budget holds.
func TestDispatchPreviewIssue_RowOneLine(t *testing.T) {
	info := &remoteapproval.IssueInfo{Title: strings.Repeat("宽 emoji 🎉 ", 30), State: "OPEN", Labels: []string{"a", "b"}}
	for _, w := range []int{50, 88} {
		m := issueModel(info, "body", WithContentWidth(w))
		row := lineWith(t, viewLines(m), "#427")
		// Box border + padding: 3 cells each side.
		if got := lipgloss.Width(row); got > w+6 {
			t.Errorf("width %d: row is %d cells:\n%s", w, got, row)
		}
		if !strings.Contains(row, "…") {
			t.Errorf("width %d: row not truncated: %s", w, row)
		}
	}
}

func TestDispatchPreviewIssue_ControlCharsStripped(t *testing.T) {
	info := &remoteapproval.IssueInfo{Title: "evil\x1b]0;pwned\x07 \x1b[31mred", Labels: []string{"\x1b[5mblink"}}
	m := issueModel(info, "## Issue #427: x\n\n\x1b]52;c;AAAA\x07body")
	raw := m.View().Content
	for _, bad := range []string{"\x1b]0;", "\x1b]52;", "\x07", "\x1b[5m", "\x1b[31mred"} {
		if strings.Contains(raw, bad) {
			t.Errorf("view carries %q", bad)
		}
	}
	m.rawMode = true
	if strings.ContainsAny(m.currentViewportContent(), "\x1b\x07") {
		t.Errorf("raw view carries control characters: %q", m.currentViewportContent())
	}
}

func TestDispatchPreviewIssue_Toggle(t *testing.T) {
	tests := []struct {
		name string
		info *remoteapproval.IssueInfo
		want string
	}{
		{"issue only", &remoteapproval.IssueInfo{Title: "T", PromptLines: 3}, "View prompt (issue, 3 lines)"},
		{"with spec", &remoteapproval.IssueInfo{Title: "T", PromptLines: 84, SpecKey: "ticket-o__r-427-spec", SpecBytes: 3277},
			"View prompt (issue + ticket-o__r-427-spec 3.2 KB, 84 lines)"},
		{"spec only", &remoteapproval.IssueInfo{Unavailable: "offline", PromptLines: 5, SpecKey: "ticket-o__r-427-spec", SpecBytes: 10},
			"View prompt (spec only: ticket-o__r-427-spec 10 B, 5 lines)"},
		{"truncated", &remoteapproval.IssueInfo{Title: "T", PromptLines: 900, Truncated: true}, "(issue, 900 lines)  shown truncated"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ansi.Strip(issueModel(tt.info, "## Issue #427: T\n\nbody").toggleText())
			if !strings.Contains(got, tt.want) {
				t.Errorf("toggle = %q, want %q", got, tt.want)
			}
		})
	}
	// Narrow: the spec marker drops rather than wrapping.
	m := issueModel(&remoteapproval.IssueInfo{PromptLines: 84, SpecKey: "ticket-o__r-427-spec", SpecBytes: 3277}, "x", WithContentWidth(40))
	if got := lipgloss.Width(m.toggleText()); got > 40 {
		t.Errorf("narrow toggle is %d cells: %q", got, ansi.Strip(m.toggleText()))
	}
	// No prompt (fetch failed, no spec): the command is shown, and the
	// toggle and its hint say so.
	m = issueModel(&remoteapproval.IssueInfo{Unavailable: "offline"}, "")
	if got := ansi.Strip(m.toggleText()); got != "▼ View command" {
		t.Errorf("toggle without prompt = %q", got)
	}
	if got := ansi.Strip(m.hintLine()); !strings.Contains(got, "v toggle command") {
		t.Errorf("hint without prompt = %q", got)
	}
	if got := ansi.Strip(issueModel(&remoteapproval.IssueInfo{Title: "T"}, "x").hintLine()); !strings.Contains(got, "v toggle prompt") {
		t.Errorf("hint with prompt = %q", got)
	}
}

// TestDispatchPreviewIssue_RawShowsCommand pins that r still reaches the
// raw command for an issue prompt.
func TestDispatchPreviewIssue_RawShowsCommand(t *testing.T) {
	m := issueModel(&remoteapproval.IssueInfo{Title: "T"}, "## Issue #427: T\n\nbody")
	if strings.Contains(ansi.Strip(m.currentViewportContent()), issueCmd) {
		t.Errorf("rendered view should be the prompt, not the command")
	}
	next, _ := m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	m = next.(DispatchPreviewModel)
	got := m.currentViewportContent()
	if !strings.HasPrefix(got, "$ "+issueCmd+"\n\n## Issue #427: T") {
		t.Errorf("raw view = %q", got)
	}
}

// TestDispatchPreviewIssue_NarrowToggle pins the fallbacks: the spec is
// named once, the short form replaces it, and "shown truncated" outlasts
// the spec key.
func TestDispatchPreviewIssue_NarrowToggle(t *testing.T) {
	info := &remoteapproval.IssueInfo{Title: "T", PromptLines: 84, SpecKey: "ticket-o__r-427-spec", SpecBytes: 3277, Truncated: true}
	tests := []struct {
		width   int
		want    string
		notWant string
	}{
		{100, "(issue + ticket-o__r-427-spec 3.2 KB, 84 lines)  shown truncated", ""},
		{70, "(issue + spec, 84 lines)  shown truncated", "ticket-o__r-427-spec"},
		{40, "(issue + spec, 84 lines)", "shown truncated"},
	}
	for _, tt := range tests {
		m := issueModel(info, "x", WithContentWidth(tt.width))
		got := ansi.Strip(m.toggleText())
		if !strings.Contains(got, tt.want) || tt.notWant != "" && strings.Contains(got, tt.notWant) {
			t.Errorf("width %d: toggle = %q, want %q without %q", tt.width, got, tt.want, tt.notWant)
		}
		if w := lipgloss.Width(m.toggleText()); w > tt.width {
			t.Errorf("width %d: toggle is %d cells", tt.width, w)
		}
	}
}

// TestDispatchPreviewIssue_ClosedSurvivesLongTitle pins that "closed" sits
// ahead of the title, so a long title is cut instead of the marker.
func TestDispatchPreviewIssue_ClosedSurvivesLongTitle(t *testing.T) {
	info := &remoteapproval.IssueInfo{Title: strings.Repeat("long title ", 20)[:200], State: "CLOSED", Labels: []string{"go"}}
	row := lineWith(t, viewLines(issueModel(info, "x", WithContentWidth(60))), "#427")
	if !strings.Contains(row, "#427 closed · long title") || !strings.Contains(row, "…") {
		t.Errorf("row = %q", row)
	}
}

func TestFitLabels(t *testing.T) {
	labels := []string{"go", "backend", "ux", "priority:high"}
	tests := []struct {
		width int
		want  string
	}{
		{100, "go, backend, ux, priority:high"},
		{20, "go, backend, ux +1"},
		{14, "go, backend +2"},
		{6, "go +3"},
		{3, "+4"},
		{1, ""},
	}
	for _, tt := range tests {
		if got := fitLabels(labels, tt.width); got != tt.want {
			t.Errorf("fitLabels(%d) = %q, want %q", tt.width, got, tt.want)
		}
	}
	if got := fitLabels([]string{"\x1b[31mred"}, 10); got != "red" {
		t.Errorf("labels not cleaned: %q", got)
	}
}
