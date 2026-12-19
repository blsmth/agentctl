package tmux

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/panestate"
)

// pasteSettleDelay is how long InjectPromptToWindow waits between sending
// literal content via `tmux send-keys -l` and sending the follow-up Enter
// that submits it.
//
// `send-keys -l` writes the entire payload to the pty in one shot. For
// multi-line content, Claude Code's input handling detects that burst of
// text -- several newlines arriving with no human-typing gaps between them
// -- and buffers it into a bracketed-paste attachment ("[Pasted text #1
// +N lines]") rather than treating each line as a submitted prompt. An
// Enter that arrives while that buffering window is still open gets
// absorbed into the paste instead of submitting it, which is exactly the
// silent-staging bug this file exists to fix. Waiting here gives the paste
// time to settle before Enter is sent, so Enter is recognized as the
// deliberate submit keystroke it is.
//
// A package-level var, not a const, so tests can shrink it and avoid
// sleeping in real wall-clock time through the retry loop below.
var pasteSettleDelay = 150 * time.Millisecond

// injectVerifyDelay is how long InjectPromptToWindow waits after sending an
// Enter before capturing the pane to check whether it submitted. Claude
// Code's render loop is not instantaneous; capturing immediately after
// send-keys can observe a stale frame.
//
// A package-level var for the same test-speed reason as pasteSettleDelay.
var injectVerifyDelay = 200 * time.Millisecond

// injectMaxRetries bounds how many additional Enters InjectPromptToWindow
// will send if the pane capture still shows the content staged
// (unsubmitted) in the input box. Bounded so a genuinely broken pane (dead
// process, wedged UI) fails loudly after a short, fixed window instead of
// retrying forever and never returning.
const injectMaxRetries = 3

// promptGlyph is the prompt glyph Claude Code renders at the start of its
// input box. Staged, unsubmitted content -- literal text or a bracketed-paste
// placeholder like "[Pasted text #1 +6 lines]" -- renders on the same line.
// tmux may trim the trailing space of an empty box, so no space is included.
const promptGlyph = "❯"

// promptBoxBorder is the set of box-drawing and whitespace characters that
// can trail real content on the prompt-marker line (the input box's right
// border, and the padding tmux pads capture-pane output with). Trimmed off
// before deciding whether anything meaningful follows the marker.
const promptBoxBorder = "│╮╯╭╰─ \t"

// Seams for testing -- these shell out to real tmux in production; tests
// substitute fakes so the retry/verification loop can be exercised without
// a live tmux session. Mirrors the clientDimensions pattern in
// internal/hooks/popup_clamp.go.
var (
	injectSendLiteral     = tmuxSendKeysLiteral
	injectSendEnter       = tmuxSendKeysEnter
	injectCapturePane     = tmuxCaptureMainPane
	injectCapturePaneANSI = tmuxCaptureMainPaneANSI
)

// tmuxSendKeysLiteral sends content to paneID literally (no tmux key-name
// lookup, no shell interpretation of its bytes).
func tmuxSendKeysLiteral(paneID, content string) error {
	return exec.Command("tmux", "send-keys", "-t", paneID, "-l", content).Run()
}

// tmuxSendKeysEnter sends a single Enter keypress to paneID.
func tmuxSendKeysEnter(paneID string) error {
	return exec.Command("tmux", "send-keys", "-t", paneID, "Enter").Run()
}

// tmuxCaptureMainPane captures paneID's FULL current on-screen contents (no
// scrollback, no line cap -- a bounded tail could cut a dialog off and cause
// a false negative, which here means an unreviewed approval), so a paste marker or prompt text from an
// already-submitted, already-scrolled-off earlier turn cannot be mistaken
// for still-staged content.
func tmuxCaptureMainPane(paneID string) (string, error) {
	out, err := exec.Command("tmux", "capture-pane", "-p", "-t", paneID).Output()
	if err != nil {
		return "", fmt.Errorf("capture-pane %s: %w", paneID, err)
	}
	return string(out), nil
}

// tmuxCaptureMainPaneANSI is tmuxCaptureMainPane with escape sequences kept
// (-e), for a reader that tells text apart by how it is drawn.
func tmuxCaptureMainPaneANSI(paneID string) (string, error) {
	out, err := exec.Command("tmux", "capture-pane", "-p", "-e", "-t", paneID).Output()
	if err != nil {
		return "", fmt.Errorf("capture-pane -e %s: %w", paneID, err)
	}
	return string(out), nil
}

// InjectPromptToWindow sends content into windowID's main pane exactly as if
// the operator had typed it, then presses Enter, and VERIFIES the content
// actually submitted before returning success.
//
// Verification exists because of a real, observed failure mode: for
// multi-line content, Claude Code stages the pasted text as a
// "[Pasted text #1 +N lines]" attachment (see pasteSettleDelay's doc
// comment), and an Enter sent immediately afterward can be absorbed into
// that paste instead of submitting it. Both send-keys calls still succeed
// in that case -- there is no tmux-level error -- so a caller that trusts
// "no error" as "delivered" is wrong. This function instead captures the
// pane after sending Enter and checks whether the input box still shows
// staged content; if so, it retries the Enter a bounded number of times,
// and only returns success once a capture confirms the box emptied out.
// If it is still staged after the retry budget, it returns an error so
// callers can treat the content as undelivered.
//
// Unlike InjectPromptToAgent, this addresses an exact tmux window ID rather
// than resolving an ambiguous agent name to whichever running window happens
// to match first. Callers that already hold a concrete window ID must use this, not
// InjectPromptToAgent's arbitrary-first-match name lookup.
func InjectPromptToWindow(windowID, content string) error {
	mainPane := findMainPane(windowID)
	if mainPane == "" {
		return fmt.Errorf("could not find main pane for window %s", windowID)
	}

	if err := sendAndVerifySubmission(ClaudePane, mainPane, content); err != nil {
		return fmt.Errorf("window %s: %w", windowID, err)
	}
	return nil
}

// InjectPromptToPane is InjectPromptToWindow for a main pane the caller
// already resolved (MainPaneOf), read with the pane's harness reader (r),
// with the same guards and verification. It reads no package-global session
// state.
func InjectPromptToPane(r PaneReader, paneID, content string) error {
	if !IsPaneID(paneID) {
		return fmt.Errorf("inject: invalid pane id %q", paneID)
	}
	if err := sendAndVerifySubmission(r, paneID, content); err != nil {
		return fmt.Errorf("pane %s: %w", paneID, err)
	}
	return nil
}

// ErrDialogBlocking is returned (wrapped) when a permission/confirmation
// dialog is on screen in the target pane. Injecting then would type into the
// dialog and the Enter would hit its focused option -- approving a tool call
// no human reviewed. Callers should defer delivery, not retry blindly.
var ErrDialogBlocking = errors.New("permission dialog is showing in the target pane")

// ErrCannotVerify is returned (wrapped) when the pane's state cannot be
// established well enough to know that sending keys is safe, or that a send
// landed. Delivery is treated as FAILED, never as success.
var ErrCannotVerify = errors.New("could not establish pane state")

// ErrUnconfirmed is joined to every inject error returned after the text was
// typed into the pane: the keys reached the agent, and only whether they were
// submitted is uncertain. A caller must not type the same text again (it
// would arrive twice); it reports the delivery as unconfirmed instead. An
// error without it means nothing was typed, so a retry is safe.
var ErrUnconfirmed = errors.New("text was typed but its submission was not confirmed")

// typedErr marks err, returned after the content was typed, as
// ErrUnconfirmed while keeping its own sentinels (ErrDialogBlocking, ...).
func typedErr(err error) error {
	return fmt.Errorf("%w: %w", ErrUnconfirmed, err)
}

// checkInjectable is the fail-CLOSED gate in front of every keystroke sent to
// a pane. It returns nil only when the full visible pane is positively
// classified as an agent at a prompt (idle, or busy -- Claude Code queues
// input typed mid-turn). A dialog, an unclassifiable pane, an empty capture,
// and a capture error all refuse.
//
// The error directions are asymmetric: refusing a healthy pane defers a
// delivery (recoverable); sending into a dialog approves an unreviewed tool
// call. Hence the allowlist shape -- uncertainty falls through to refusal
// rather than to a send. r is the pane's harness reader; one that reads
// nothing refuses.
func checkInjectable(r PaneReader, paneID string) error {
	if !r.valid() {
		return fmt.Errorf("%w: pane %s: no pane reader for this harness", ErrCannotVerify, paneID)
	}
	captured, err := r.capture(paneID)
	if err != nil {
		return fmt.Errorf("%w: pane %s: %v", ErrCannotVerify, paneID, err)
	}
	switch r.classify(captured) {
	case panestate.Idle, panestate.Busy:
		return nil
	case panestate.AwaitingInput:
		return fmt.Errorf("%w (pane %s)", ErrDialogBlocking, paneID)
	default:
		return fmt.Errorf("%w: pane %s is empty or unrecognised", ErrCannotVerify, paneID)
	}
}

// guardedLiteral and guardedEnter are the ONLY call sites of the raw send
// seams: each re-checks the pane immediately before sending, so no path
// reaches send-keys without passing checkInjectable. A dialog can appear
// between any two steps (e.g. a tool call finishing while content settles).
func guardedLiteral(r PaneReader, paneID, content string) error {
	if err := checkInjectable(r, paneID); err != nil {
		return err
	}
	return injectSendLiteral(paneID, content)
}

func guardedEnter(r PaneReader, paneID string) error {
	if err := checkInjectable(r, paneID); err != nil {
		return err
	}
	return injectSendEnter(paneID)
}

// submission is the tri-state outcome of verifying a send.
type submission int

const (
	// submissionConfirmed: the input box emptied; the content went through.
	submissionConfirmed submission = iota
	// submissionStaged: content is still sitting unsubmitted in the input box.
	submissionStaged
	// submissionUnverifiable: the pane shows a dialog, or is empty or
	// unrecognised. The absence of a staged "❯ " line here does NOT mean
	// success -- a dialog swallows input and hides the input box entirely.
	submissionUnverifiable
)

// verifySubmission classifies a post-Enter capture of content sent with
// reader r. Only a positively recognised prompt/busy pane with an empty input
// box counts as confirmed.
func verifySubmission(r PaneReader, captured, content string) submission {
	if !r.valid() {
		return submissionUnverifiable
	}
	switch r.classify(captured) {
	case panestate.Idle, panestate.Busy:
		return r.staged(captured, content)
	default:
		return submissionUnverifiable
	}
}

// InjectUnclassifiedToPane types content into a pane of a harness whose
// screen agentctl cannot classify (pi) and presses Enter, which submits there.
// There is no dialog guard and no staged-input verification: there is no
// PaneReader for its screen. The caller has checked the recorded state.
func InjectUnclassifiedToPane(paneID, content string) error {
	if !IsPaneID(paneID) {
		return fmt.Errorf("inject: invalid pane id %q", paneID)
	}
	if err := injectSendLiteral(paneID, content); err != nil {
		return fmt.Errorf("pane %s: send content: %w", paneID, err)
	}
	time.Sleep(pasteSettleDelay)
	if err := injectSendEnter(paneID); err != nil {
		return fmt.Errorf("pane %s: send enter: %w", paneID, typedErr(err))
	}
	return nil
}

// InjectCommandToPane types a slash command into an idle pane and presses
// Enter exactly once. Unlike InjectPromptToPane it never verifies or retries:
// an interactive command (/model, /resume, /memory) answers with a picker
// whose cursor row is drawn with the prompt glyph, which the staged-input
// check would read as unsubmitted text and answer with more Enters, selecting
// an option nobody chose. Both sends are still guarded by checkInjectable.
// Slash commands are Claude Code's, so the pane is read as Claude's.
func InjectCommandToPane(paneID, content string) error {
	if !IsPaneID(paneID) {
		return fmt.Errorf("inject: invalid pane id %q", paneID)
	}
	if err := guardedLiteral(ClaudePane, paneID, content); err != nil {
		return fmt.Errorf("pane %s: send content: %w", paneID, err)
	}
	time.Sleep(pasteSettleDelay)
	if err := guardedEnter(ClaudePane, paneID); err != nil {
		return fmt.Errorf("pane %s: send enter: %w", paneID, typedErr(err))
	}
	return nil
}

// sendAndVerifySubmission does the actual literal-send, settle-delay,
// Enter, and verify-or-retry work for InjectPromptToWindow, addressed at an
// already-resolved paneID. Split out from InjectPromptToWindow so tests can
// exercise the loop through the injectSendLiteral / injectSendEnter /
// injectCapturePane seams without needing a real tmux window.
//
// Every send is gated by checkInjectable (fail closed), and an unverifiable
// outcome is a delivery failure, not a success. Once the content is typed,
// every error is ErrUnconfirmed: the text is in the pane and must not be
// typed again.
func sendAndVerifySubmission(r PaneReader, paneID, content string) error {
	if err := guardedLiteral(r, paneID, content); err != nil {
		return fmt.Errorf("send content: %w", err)
	}
	if err := submitTyped(r, paneID, content); err != nil {
		return typedErr(err)
	}
	return nil
}

// submitTyped is sendAndVerifySubmission after the content was typed: wait
// for it to show, then Enter and verify, re-sending only Enter.
func submitTyped(r PaneReader, paneID, content string) error {
	time.Sleep(pasteSettleDelay)

	if err := awaitTyped(r, paneID, content); err != nil {
		return err
	}

	for attempt := 0; ; attempt++ {
		if err := guardedEnter(r, paneID); err != nil {
			return fmt.Errorf("send enter: %w", err)
		}

		time.Sleep(injectVerifyDelay)

		captured, err := r.capture(paneID)
		if err != nil {
			return fmt.Errorf("%w: pane %s after Enter: %v", ErrCannotVerify, paneID, err)
		}
		switch verifySubmission(r, captured, content) {
		case submissionConfirmed:
			return nil
		case submissionUnverifiable:
			if r.dialog(captured) {
				return fmt.Errorf("%w after Enter: message may have been swallowed", ErrDialogBlocking)
			}
			return fmt.Errorf("%w: pane %s after Enter is empty or unrecognised", ErrCannotVerify, paneID)
		}
		if attempt >= injectMaxRetries {
			return fmt.Errorf(
				"content still staged in input box after %d Enter attempt(s) -- submission could not be confirmed",
				attempt+1)
		}
		logging.Warn("sendAndVerifySubmission: pane %s still shows staged content after Enter (attempt %d/%d), retrying",
			paneID, attempt+1, injectMaxRetries)
	}
}

// injectReadyPolls bounds how many settle delays awaitTyped waits for the
// typed text to show in the input box before giving up, plus one per
// injectReadyPollChars of content: Codex draws a long burst of typed text
// over seconds (a 3,700-character reply took about 2s to settle).
const (
	injectReadyPolls     = 10
	injectReadyPollChars = 100
)

// awaitTyped waits, for a reader with a ready check, until the input box
// shows the typed content, so the Enter that follows submits it rather than
// landing in an input still buffering the keys. It never sends a key. If the
// text never shows, delivery fails with the text left in the box unsent.
func awaitTyped(r PaneReader, paneID, content string) error {
	if r.ready == nil {
		return nil
	}
	for poll := 0; ; poll++ {
		captured, err := r.capture(paneID)
		if err != nil {
			return fmt.Errorf("%w: pane %s before Enter: %v", ErrCannotVerify, paneID, err)
		}
		if r.dialog(captured) {
			return fmt.Errorf("%w (pane %s) before Enter", ErrDialogBlocking, paneID)
		}
		if r.ready(captured, content) {
			return nil
		}
		if poll >= injectReadyPolls+len(content)/injectReadyPollChars {
			return fmt.Errorf("%w: pane %s: the typed text never showed in the input box; Enter not sent", ErrCannotVerify, paneID)
		}
		time.Sleep(pasteSettleDelay)
	}
}

// promptStillStaged is a pure function over a tmux pane capture that
// decides whether Claude Code's input box still holds unsubmitted content.
//
// The transcript-echo trap: Claude Code renders every submitted user message
// in the transcript with the same "❯" glyph as the input box
// ("❯ <message>"). Scanning every marker line therefore reports a message as
// "staged" the instant it is successfully submitted, because it now appears
// in the transcript. So only the real input box is inspected: the LAST
// marker line that is immediately preceded by a horizontal-rule line (a run
// of "─", possibly carrying a label like "──── name ─"). If no
// rule-anchored marker line exists (older side-bordered "│ ❯ ... │" boxes),
// fall back to the last marker line in the capture -- never an earlier one.
//
// The marker is "❯" with an optional trailing space, since tmux may trim the
// trailing space of an empty box. Staged content -- literal text, or a
// bracketed-paste placeholder like "[Pasted text #1 +6 lines]" -- always
// renders on the marker line (multi-line text shows its first line there).
// Text elsewhere in the capture that merely mentions such a placeholder must
// not count as staged. An empty box shows only border/whitespace after the
// marker.
func promptStillStaged(captured string) bool {
	lines := strings.Split(captured, "\n")
	anchored, last := -1, -1
	for i, line := range lines {
		if !strings.Contains(line, promptGlyph) {
			continue
		}
		last = i
		if i > 0 && isRuleLine(lines[i-1]) {
			anchored = i
		}
	}
	idx := anchored
	if idx == -1 {
		idx = last
	}
	if idx == -1 {
		return false
	}
	line := lines[idx]
	after := line[strings.Index(line, promptGlyph)+len(promptGlyph):]
	// Real captures render the box's padding as U+00A0 after the glyph, so
	// treat any Unicode space (and U+2800 padding) as blank, not just ASCII.
	text := strings.TrimFunc(after, func(r rune) bool {
		return unicode.IsSpace(r) || r == '\u2800' || strings.ContainsRune(promptBoxBorder, r)
	})
	return text != "" && text != claudeQueuedHint
}

// claudeQueuedHint is the dim placeholder Claude Code (2.1.x) draws in its
// otherwise empty input box once a message typed mid-turn is queued:
//
//	\u276f probe line
//	  \u23bf  Queued \u00b7 ctrl+x ctrl+s to send now
//	\u2026
//	\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500
//	\u276f Press up to edit queued messages
//	\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500\u2500
//
// The box is empty, so the Enter that queued the message submitted it.
const claudeQueuedHint = "Press up to edit queued messages"

// isRuleLine reports whether line is a horizontal rule: non-space content
// that is mostly "─", optionally with a short label.
func isRuleLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	total := utf8.RuneCountInString(trimmed)
	if total == 0 {
		return false
	}
	rules := strings.Count(trimmed, "─")
	return rules >= 3 && rules*2 >= total
}
