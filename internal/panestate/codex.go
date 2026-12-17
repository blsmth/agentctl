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
	if codexInputBox(lines) {
		return Idle
	}
	return Unknown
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
