package panestate

import (
	"regexp"
	"slices"
	"strings"
)

// Codex CLI (0.178) draws its TUI with these anchors, captured from a real
// session (testdata/codex-*.txt):
//
//	• Working (5s • esc to interrupt)           a turn in flight
//	────────────────────────────────────────
//	› Ask Codex to do anything                   the input box, between rules
//	────────────────────────────────────────
//
// The rules are often absent: the box is then a bare › line followed by a
// two-line footer (status: model · path · title, then a hint):
//
//	› Ask Codex to do anything
//
//	  GPT-6.3-Astra low · ~/code/proj · Some title
//	  ← for agents · ? for shortcuts        (or "⌃c copy · ... · esc clear")
//
// and, in place of the input box, numbered-choice dialogs:
//
//	Would you like to run the following command?    command approval
//	Trust this folder? Codex can read, edit, ...    folder trust
//	Hooks need review                                hooks review
//	› 1. Yes, proceed (y)                            options: "N. text", the
//	  2. ...                                         selected one led by ›
//
// The "Worked for 5s" line left after a turn has no "esc to
// interrupt", so only a turn in flight reads busy. While the reply streams
// there is no status line at all; the footer hint then ends in "esc to
// interrupt" ("← for agents · esc to interrupt", or "tab to queue message ·
// esc to interrupt" with a draft typed), which also reads busy.

// codexDialogHeads are the dialog headings, each counting only at the start
// of a line (after indentation), so prose quoting them mid-line is not one.
var codexDialogHeads = []string{
	"Would you like to ",
	"Trust this folder?",
	"Hooks need review",
}

var (
	// codexOption is a numbered choice row, selected (›) or not.
	codexOption = regexp.MustCompile(`^(›\s*)?\d+\.\s+\S`)
	// codexStatus is the in-flight status line: a bullet glyph (the frame
	// rotates between • and ◦), the activity ("Working", "Running ... hook"),
	// then the elapsed time and the interrupt hint in parentheses.
	codexStatus = regexp.MustCompile(`^[^\x00-\x7f]\s+\S.*\(\d+[hms][^)]*esc to interrupt\)$`)
)

// ClassifyCodex derives a verdict from captured Codex TUI pane text. A
// dialog wins over busy, as for Claude: a turn waiting on an approval still
// shows its status line. Idle needs the input box itself (a › line right
// under a rule with another rule below it), not just a › in the history,
// where the user's earlier prompts are echoed.
func ClassifyCodex(text string) Verdict {
	if strings.TrimSpace(text) == "" {
		return Unknown
	}
	lines := strings.Split(StripANSI(text), "\n")
	if codexDialogShowing(lines) {
		return AwaitingInput
	}
	for _, raw := range lines {
		if codexStatus.MatchString(strings.TrimSpace(raw)) {
			return Busy
		}
	}
	if codexInterruptFooter(lines) {
		return Busy
	}
	if codexInputBox(lines) || codexRulelessBox(lines) {
		return Idle
	}
	return Unknown
}

// codexRulelessBox reports the rule-less input box. Anchor: the last non-blank
// › line that is not a numbered option row, followed by nothing but optional
// draft continuation lines and then the footer (a status line with at least
// two " · " separators, then at most one hint line) as the end of the pane.
// An echoed prompt in the history is never last, and one with transcript lines
// after it has no footer at the end, so it does not match. Continuation lines
// may not start with a non-ASCII glyph (a • reply, a rule), which keeps
// transcript output out of a draft; a multi-line draft whose continuation
// begins with such a glyph reads Unknown rather than loosening the rule.
func codexRulelessBox(lines []string) bool {
	last := -1
	for i, raw := range lines {
		t := strings.TrimSpace(raw)
		if strings.HasPrefix(t, "›") && !codexOption.MatchString(t) {
			last = i
		}
	}
	if last < 0 {
		return false
	}
	var rest []string
	for _, raw := range lines[last+1:] {
		if t := strings.TrimSpace(raw); t != "" {
			rest = append(rest, t)
		}
	}
	footer := -1
	switch n := len(rest); {
	case n >= 1 && codexFooterStatus(rest[n-1], 2):
		footer = n - 1
	case n >= 2 && codexFooterStatus(rest[n-2], 1) && codexFooterHint(rest[n-1]):
		footer = n - 2
	}
	if footer < 0 || footer > 8 {
		return false
	}
	for _, t := range rest[:footer] {
		if t[0] >= 0x80 {
			return false
		}
	}
	return true
}

// codexFooterStatus is the footer status line: model · path [· title]. A fresh
// window has no title yet (one separator), accepted only when a hint line
// anchors it (minSeps 1); alone it needs the title (minSeps 2).
func codexFooterStatus(t string, minSeps int) bool {
	return t != "" && t[0] < 0x80 && strings.Count(t, " · ") >= minSeps
}

// codexFooterHint is the short key-hint line under the status line.
func codexFooterHint(t string) bool {
	if len(t) > 100 {
		return false
	}
	for _, k := range []string{"shortcuts", "esc ", "copy"} {
		if strings.Contains(t, k) {
			return true
		}
	}
	return false
}

// codexDialogShowing reports a dialog heading with a numbered option row
// below it.
func codexDialogShowing(lines []string) bool {
	head := false
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if !head {
			for _, h := range codexDialogHeads {
				if strings.HasPrefix(line, h) {
					head = true
				}
			}
			continue
		}
		if codexOption.MatchString(line) {
			return true
		}
	}
	return false
}

// codexInputBox reports the input box: a rule, a › line, then another rule
// (a multi-line draft puts more lines between).
func codexInputBox(lines []string) bool {
	for i := 0; i+2 < len(lines); i++ {
		if !isRule(lines[i]) || !strings.HasPrefix(strings.TrimSpace(lines[i+1]), "›") {
			continue
		}
		for _, l := range lines[i+2:] {
			if isRule(l) {
				return true
			}
		}
	}
	return false
}

// CodexDialogShowing reports a Codex dialog (approval, folder trust, hooks
// review) in captured pane text, ANSI escapes allowed.
func CodexDialogShowing(text string) bool {
	return codexDialogShowing(strings.Split(StripANSI(text), "\n"))
}

// codexInterruptHint is the footer hint shown while a turn is in flight,
// including while the reply streams and no status line is drawn.
const codexInterruptHint = "esc to interrupt"

// codexInterruptFooter reports a pane whose last non-blank line is the footer
// hint of a turn in flight ("← for agents · esc to interrupt", "tab to queue
// message · esc to interrupt"). Codex drops the "• Working" status line while
// a reply streams, so this is the only busy signal then.
func codexInterruptFooter(lines []string) bool {
	for i := len(lines) - 1; i >= 0; i-- {
		t := strings.TrimSpace(lines[i])
		if t == "" {
			continue
		}
		return strings.HasSuffix(t, codexInterruptHint) && codexFooterHint(t)
	}
	return false
}

// CodexDraft returns the text typed into Codex's input box, read from a
// capture WITH ANSI escapes (tmux capture-pane -e). An empty box shows a
// rotating placeholder ("Ask Codex to do anything", ...) drawn dim (SGR 2),
// and typed text is drawn plain, so the draft is the box's non-dim text.
// Lines are trimmed and joined with "\n"; "" means an empty box.
//
// The box is the one ClassifyCodex anchors on: the › line between two rules,
// or the rule-less box's last › line, never an echoed "› prompt" in the
// history (those sit above the box and are drawn on a grey background, but
// position alone already excludes them). ok is false when there is no box, or
// when the › line carries no escape at all: the capture was taken without -e
// and the placeholder cannot be told from typed text.
func CodexDraft(text string) (draft string, ok bool) {
	raw := strings.Split(text, "\n")
	lines := make([]string, len(raw))
	for i, l := range raw {
		lines[i] = StripANSI(l)
	}
	start, end := codexBoxLines(lines)
	if start < 0 || !strings.Contains(raw[start], "\x1b") {
		return "", false
	}
	var out []string
	for i := start; i < end; i++ {
		t := strings.TrimSpace(nonDim(raw[i]))
		if i == start {
			t = strings.TrimSpace(strings.TrimPrefix(t, "›"))
		}
		if t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, "\n"), true
}

// codexBoxLines returns the input box's line range [start, end): start is the
// › line, end the closing rule, the first blank line or the end of the pane.
// start is -1 when neither box shape is present.
func codexBoxLines(lines []string) (start, end int) {
	start = -1
	for i := 0; i+2 < len(lines); i++ {
		if !isRule(lines[i]) || !strings.HasPrefix(strings.TrimSpace(lines[i+1]), "›") {
			continue
		}
		if slices.ContainsFunc(lines[i+2:], isRule) {
			start = i + 1
		}
	}
	if start < 0 {
		if !codexRulelessBox(lines) {
			return -1, -1
		}
		for i, raw := range lines {
			t := strings.TrimSpace(raw)
			if strings.HasPrefix(t, "›") && !codexOption.MatchString(t) {
				start = i
			}
		}
	}
	end = start + 1
	for end < len(lines) && strings.TrimSpace(lines[end]) != "" && !isRule(lines[end]) {
		end++
	}
	return start, end
}

// nonDim returns line's text with every run drawn dim (SGR 2) removed and
// all escape sequences stripped.
func nonDim(line string) string {
	var b strings.Builder
	dim := false
	for i := 0; i < len(line); {
		if line[i] != 0x1b {
			if !dim {
				b.WriteByte(line[i])
			}
			i++
			continue
		}
		loc := ansiEscape.FindStringIndex(line[i:])
		if loc == nil || loc[0] != 0 {
			i++ // a lone ESC: drop it
			continue
		}
		seq := line[i : i+loc[1]]
		i += loc[1]
		if strings.HasPrefix(seq, "\x1b[") && strings.HasSuffix(seq, "m") {
			dim = sgrDim(seq[2:len(seq)-1], dim)
		}
	}
	return b.String()
}

// sgrDim applies one SGR parameter list to the dim state.
func sgrDim(params string, dim bool) bool {
	ps := strings.Split(params, ";")
	for i := 0; i < len(ps); i++ {
		switch ps[i] {
		case "", "0", "22":
			dim = false
		case "2":
			dim = true
		case "38", "48", "58": // extended colour: skip its arguments
			if i+1 < len(ps) && ps[i+1] == "5" {
				i += 2
			} else if i+1 < len(ps) && ps[i+1] == "2" {
				i += 4
			}
		}
	}
	return dim
}
