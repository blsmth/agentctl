package panestate

import (
	"regexp"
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
// interrupt", so only a turn in flight reads busy.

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
