package tmux

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/blsmth/agentctl/internal/panestate"
)

// PaneReader is how the guarded inject path reads one harness's pane: what
// state the agent is in, whether a dialog is up, and whether the text it just
// typed is still sitting in the input box. The zero value reads nothing, and
// every guard refuses it (fail closed).
type PaneReader struct {
	name string
	// ansi captures with escape sequences kept (tmux capture-pane -e).
	ansi bool
	// classify is the pane verdict; only Idle and Busy admit keystrokes.
	classify func(captured string) panestate.Verdict
	// dialog reports a dialog on screen (used to explain a failed verify).
	dialog func(captured string) bool
	// staged reads a post-Enter capture already classified Idle or Busy:
	// confirmed (box empty), staged (content still in the box) or
	// unverifiable.
	staged func(captured, content string) submission
	// ready, when set, must report the typed content in the input box
	// before Enter is sent. A harness whose input buffers fast typing
	// (Codex's paste-burst detection) can show an empty box for a moment
	// after the keys land, and an Enter then is absorbed as a newline or
	// verified against a box that has not caught up.
	ready func(captured, content string) bool
}

// ClaudePane reads Claude Code's TUI: the reader every inject path used
// before harnesses had their own.
var ClaudePane = PaneReader{
	name:     "claude",
	classify: panestate.Classify,
	dialog:   panestate.DialogShowing,
	staged: func(captured, _ string) submission {
		if promptStillStaged(captured) {
			return submissionStaged
		}
		return submissionConfirmed
	},
}

// CodexPane reads the Codex CLI TUI. Its empty input box shows a rotating
// placeholder ("Ask Codex to do anything", ...), so "box not empty" cannot
// mean staged. The placeholder is drawn dim and typed text plain, so the
// reader captures with escapes and compares the box's plain text
// (panestate.CodexDraft) against what was typed.
var CodexPane = PaneReader{
	name:     "codex",
	ansi:     true,
	classify: panestate.ClassifyCodex,
	dialog:   panestate.CodexDialogShowing,
	staged:   codexStaged,
	ready:    codexReady,
}

// Name is the harness r reads ("" for the zero reader).
func (r PaneReader) Name() string { return r.name }

// valid reports whether r can read a pane at all.
func (r PaneReader) valid() bool {
	return r.classify != nil && r.dialog != nil && r.staged != nil
}

// capture captures paneID the way r reads it.
func (r PaneReader) capture(paneID string) (string, error) {
	if r.ansi {
		return injectCapturePaneANSI(paneID)
	}
	return injectCapturePane(paneID)
}

// compactText drops all whitespace, so typed text compares equal to its
// rendering in a box that wraps long lines and (in Codex) drops the newlines
// of text typed through send-keys.
func compactText(s string) string {
	return strings.Map(func(r rune) rune {
		if isBlank(r) {
			return -1
		}
		return r
	}, s)
}

// isBlank is whitespace as a captured pane draws it, including the braille
// blank some TUIs pad with.
func isBlank(r rune) bool { return unicode.IsSpace(r) || r == '\u2800' }

// codexStaged reads Codex's input box after Enter. An empty box (only the dim
// placeholder) is confirmed; a box showing the typed text (codexShowsTyped)
// is staged. Any other text (a draft someone else typed, text the reader
// cannot place) is unverifiable, so no further Enter is sent. The echoed
// "› text" a submitted message leaves in the history is above the box and is
// never read.
func codexStaged(captured, content string) submission {
	draft, ok := panestate.CodexDraft(captured)
	switch {
	case !ok:
		return submissionUnverifiable
	case compactText(draft) == "":
		return submissionConfirmed
	case codexShowsTyped(draft, content):
		return submissionStaged
	}
	return submissionUnverifiable
}

// codexReady reports the typed text fully drawn in Codex's input box, so an
// Enter now submits it. A frame still catching up shows the placeholder or
// only the draft's start.
func codexReady(captured, content string) bool {
	draft, ok := panestate.CodexDraft(captured)
	return ok && codexShowsTyped(draft, content)
}

// codexTailMin is how much of a draft taller than the box the box must show:
// a box at its height cap (about 24 rows) shows far more than this.
const codexTailMin = 200

// codexShowsTyped reports whether the box's draft is exactly the typed
// content (codexDraftIs), or, for a draft taller than the box, which scrolls
// to keep the cursor in view, ends the way the content does over at least
// codexTailMin bytes.
func codexShowsTyped(draft, content string) bool {
	if codexDraftIs(draft, content) {
		return true
	}
	d, c := compactText(draft), compactText(content)
	return !codexChip.MatchString(draft) && len(d) >= codexTailMin && strings.HasSuffix(c, d)
}

// codexChip is the placeholder Codex draws for part of a burst of typed text
// too long to show: "[Pasted Content 1190 chars]" stands for that many
// characters of the draft.
var codexChip = regexp.MustCompile(`\[Pasted Content (\d+) chars\]`)

// codexDraftIs reports whether draft, as the box shows it, is exactly
// content: its text matches content's, ignoring whitespace (the box wraps
// lines, and drops the newlines of text typed through send-keys), and each
// paste chip stands for exactly its count of content's characters, with the
// draft ending where the content does.
func codexDraftIs(draft, content string) bool {
	c := []rune(content)
	pos := 0
	literal := func(lit string) bool {
		for _, r := range lit {
			if isBlank(r) {
				continue
			}
			for pos < len(c) && isBlank(c[pos]) {
				pos++
			}
			if pos >= len(c) || c[pos] != r {
				return false
			}
			pos++
		}
		return true
	}
	last := 0
	for _, m := range codexChip.FindAllStringSubmatchIndex(draft, -1) {
		if !literal(draft[last:m[0]]) {
			return false
		}
		n, err := strconv.Atoi(draft[m[2]:m[3]])
		if err != nil || n <= 0 || n > len(c)-pos {
			return false
		}
		pos += n
		last = m[1]
	}
	if !literal(draft[last:]) {
		return false
	}
	for pos < len(c) && isBlank(c[pos]) {
		pos++
	}
	return pos == len(c) && pos > 0
}
