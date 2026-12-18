package tmux

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The Codex panes below were captured from codex 0.178 with tmux
// capture-pane -e (escapes kept), 120x40; see internal/panestate/testdata.
const codexPrompt = "Write a 30 line poem about rivers, then say done."

func codexFixture(t *testing.T, name string) string {
	t.Helper()
	return mustReadFixture(t, filepath.Join("..", "panestate", "testdata", name))
}

// codexPanes holds the captured Codex frames the inject tests replay.
type codexPanes struct {
	// empty: idle, box empty, codexPrompt echoed in the history above it.
	empty string
	// staged: idle, codexPrompt typed in the box.
	staged string
	// unflushed: the frame right after typing, before Codex draws the keys.
	unflushed string
	// dialog: a command approval dialog.
	dialog string
	// update: the update prompt, which ClassifyCodex cannot name.
	update string
	// foreign: a box holding text that is not codexPrompt.
	foreign string
}

func loadCodexPanes(t *testing.T) codexPanes {
	t.Helper()
	return codexPanes{
		empty:     codexFixture(t, "codex-ansi-submitted.txt"),
		staged:    codexFixture(t, "codex-ansi-staged.txt"),
		unflushed: codexFixture(t, "codex-ansi-staged-unflushed.txt"),
		dialog:    codexFixture(t, "codex-approval.txt"),
		update:    codexFixture(t, "codex-ansi-update-prompt.txt"),
		foreign:   codexFixture(t, "codex-ansi-foreign-draft.txt"),
	}
}

// codexScript replays a pane per step: before the paste, after the paste
// (until Enter), and after each Enter.
type codexScript struct {
	beforePaste string
	afterPaste  []string // successive captures between paste and Enter; the last repeats
	afterEnter  []string // capture after the Nth Enter; the last repeats
}

func (s codexScript) install(t *testing.T, r *recorder) {
	t.Helper()
	pick := func(list []string, i int) string {
		return list[min(i, len(list)-1)]
	}
	pasteCaptures := 0
	r.install(t, func(_, enters int) (string, error) {
		switch {
		case r.literals == 0:
			return s.beforePaste, nil
		case enters == 0:
			pasteCaptures++
			return pick(s.afterPaste, pasteCaptures-1), nil
		default:
			return pick(s.afterEnter, enters-1), nil
		}
	})
}

func TestCodexInject(t *testing.T) {
	p := loadCodexPanes(t)
	tests := []struct {
		name         string
		script       codexScript
		wantErr      error // nil: success
		wantLiterals int
		wantEnters   int
	}{
		{
			name:         "idle, typed, submitted on the first Enter (prompt echoed in history)",
			script:       codexScript{p.empty, []string{p.staged}, []string{p.empty}},
			wantLiterals: 1, wantEnters: 1,
		},
		{
			name:         "Enter absorbed, still staged, retried once",
			script:       codexScript{p.empty, []string{p.staged}, []string{p.staged, p.empty}},
			wantLiterals: 1, wantEnters: 2,
		},
		{
			name:         "keys drawn late: waits for the draft before Enter",
			script:       codexScript{p.empty, []string{p.unflushed, p.unflushed, p.staged}, []string{p.empty}},
			wantLiterals: 1, wantEnters: 1,
		},
		{
			name:         "keys never drawn: no Enter",
			script:       codexScript{p.empty, []string{p.unflushed}, nil},
			wantErr:      ErrCannotVerify,
			wantLiterals: 1, wantEnters: 0,
		},
		{
			name:         "dialog appears after the paste: no Enter",
			script:       codexScript{p.empty, []string{p.dialog}, nil},
			wantErr:      ErrDialogBlocking,
			wantLiterals: 1, wantEnters: 0,
		},
		{
			name:         "dialog before the paste: nothing typed",
			script:       codexScript{p.dialog, nil, nil},
			wantErr:      ErrDialogBlocking,
			wantLiterals: 0, wantEnters: 0,
		},
		{
			name:         "unrecognised pane (update prompt): nothing typed",
			script:       codexScript{p.update, nil, nil},
			wantErr:      ErrCannotVerify,
			wantLiterals: 0, wantEnters: 0,
		},
		{
			name:         "box already held someone else's draft: no Enter",
			script:       codexScript{p.foreign, []string{p.foreign}, nil},
			wantErr:      ErrCannotVerify,
			wantLiterals: 1, wantEnters: 0,
		},
		{
			name:         "other text in the box after Enter: unverifiable, no second Enter",
			script:       codexScript{p.empty, []string{p.staged}, []string{p.foreign}},
			wantErr:      ErrCannotVerify,
			wantLiterals: 1, wantEnters: 1,
		},
		{
			name:         "dialog after Enter: reported as dialog, no second Enter",
			script:       codexScript{p.empty, []string{p.staged}, []string{p.dialog}},
			wantErr:      ErrDialogBlocking,
			wantLiterals: 1, wantEnters: 1,
		},
		{
			name:         "staged through every retry: bounded",
			script:       codexScript{p.empty, []string{p.staged}, []string{p.staged}},
			wantErr:      errStillStaged,
			wantLiterals: 1, wantEnters: injectMaxRetries + 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var r recorder
			tt.script.install(t, &r)
			err := InjectPromptToPane(CodexPane, "%1", codexPrompt)
			switch {
			case tt.wantErr == nil && err != nil:
				t.Fatalf("err = %v, want success", err)
			case tt.wantErr == errStillStaged:
				if err == nil || !strings.Contains(err.Error(), "still staged") {
					t.Fatalf("err = %v, want still staged", err)
				}
			case tt.wantErr != nil && !errors.Is(err, tt.wantErr):
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if r.literals != tt.wantLiterals || r.enters != tt.wantEnters {
				t.Errorf("literals=%d enters=%d, want %d/%d", r.literals, r.enters, tt.wantLiterals, tt.wantEnters)
			}
		})
	}
}

// errStillStaged marks a case expecting the retry budget's error, which has
// no sentinel.
var errStillStaged = errors.New("still staged")

// The Codex reader must capture with escapes: its placeholder is told from
// typed text by the dim attribute. A capture without them is unverifiable.
func TestCodexInjectUsesANSICapture(t *testing.T) {
	p := loadCodexPanes(t)
	var plain, ansi int
	withInjectSeams(t,
		func(string, string) error { return nil },
		func(string) error { return nil },
		func(string) (string, error) { plain++; return p.empty, nil })
	injectCapturePaneANSI = func(string) (string, error) { ansi++; return p.dialog, nil }
	if err := InjectPromptToPane(CodexPane, "%1", "hi"); !errors.Is(err, ErrDialogBlocking) {
		t.Fatalf("err = %v, want the ANSI capture's dialog", err)
	}
	if plain != 0 || ansi == 0 {
		t.Errorf("plain=%d ansi=%d captures, want only ANSI", plain, ansi)
	}
}

func TestVerifySubmissionCodex(t *testing.T) {
	p := loadCodexPanes(t)
	long := strings.Repeat("word ", 300)
	tests := []struct {
		name, pane, content string
		want                submission
	}{
		{"empty box, prompt echoed in history", p.empty, codexPrompt, submissionConfirmed},
		{"prompt still in the box", p.staged, codexPrompt, submissionStaged},
		{"other text in the box", p.foreign, codexPrompt, submissionUnverifiable},
		{"substring of the typed text is not ours", p.foreign, "Write a 3" + "0 line poem about rivers, then say done.", submissionUnverifiable},
		{"dialog", p.dialog, codexPrompt, submissionUnverifiable},
		{"unrecognised", p.update, codexPrompt, submissionUnverifiable},
		{"plain capture (no escapes)", codexFixture(t, "codex-idle.txt"), codexPrompt, submissionUnverifiable},
		{"zero reader", p.empty, codexPrompt, submissionUnverifiable},
		{"tall draft scrolled to its tail", tallCodexBox(long[len(long)-600:]), long, submissionStaged},
		{"tall draft showing only a short tail", tallCodexBox(long[len(long)-40:]), long, submissionUnverifiable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := CodexPane
			if tt.name == "zero reader" {
				r = PaneReader{}
			}
			if got := verifySubmission(r, tt.pane, tt.content); got != tt.want {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

// tallCodexBox is a ruled Codex input box whose visible draft is shown.
func tallCodexBox(shown string) string {
	rule := strings.Repeat("─", 40)
	return rule + "\n\x1b[1m›\x1b[0m " + shown + "\n" + rule + "\n  GPT · ~/p · t\n  ← for agents · ? for shortcuts\n"
}

func TestInjectZeroReaderRefuses(t *testing.T) {
	var r recorder
	r.install(t, func(_, _ int) (string, error) { return idlePane, nil })
	if err := InjectPromptToPane(PaneReader{}, "%1", "hi"); !errors.Is(err, ErrCannotVerify) {
		t.Fatalf("err = %v, want ErrCannotVerify", err)
	}
	if r.literals != 0 || r.enters != 0 {
		t.Errorf("sent literals=%d enters=%d", r.literals, r.enters)
	}
}

// TestCodexInjectLive runs the real inject path (real delays, real keys)
// against a codex TUI on a throwaway tmux server. Opt in with
// AGENTCTL_TEST_CODEX_TMUX=<socket path>:<pane id>, the pane running codex at
// an idle prompt, e.g. after
//
//	tmux -L cxlive new-session -d -s cx -x 120 -y 40 -c /tmp/dir codex
//
// with AGENTCTL_TEST_CODEX_TMUX=/tmp/tmux-$UID/cxlive:%0 (the socket path:
// the test environment moves tmux's default socket dir), and optionally
// AGENTCTL_TEST_CODEX_TEXT for the message. It types into that pane, so never
// point it at a pane you care about.
func TestCodexInjectLive(t *testing.T) {
	spec := os.Getenv("AGENTCTL_TEST_CODEX_TMUX")
	if spec == "" {
		t.Skip("set AGENTCTL_TEST_CODEX_TMUX=<socket path>:<pane> to run against a live codex pane")
	}
	socket, pane, ok := strings.Cut(spec, ":")
	if !ok || socket == "" || !IsPaneID(pane) {
		t.Fatalf("AGENTCTL_TEST_CODEX_TMUX=%q, want <socket path>:%%<n>", spec)
	}
	text := os.Getenv("AGENTCTL_TEST_CODEX_TEXT")
	if text == "" {
		text = "Reply with only the word pong."
	}
	run := func(args ...string) (string, error) {
		flag := "-L"
		if strings.Contains(socket, "/") {
			flag = "-S" // the test env moves tmux's socket dir; pass the path
		}
		out, err := exec.Command("tmux", append([]string{flag, socket}, args...)...).Output()
		return string(out), err
	}
	origL, origE, origC, origA := injectSendLiteral, injectSendEnter, injectCapturePane, injectCapturePaneANSI
	t.Cleanup(func() {
		injectSendLiteral, injectSendEnter, injectCapturePane, injectCapturePaneANSI = origL, origE, origC, origA
	})
	var enters int
	injectSendLiteral = func(p, c string) error { _, err := run("send-keys", "-t", p, "-l", c); return err }
	injectSendEnter = func(p string) error { enters++; _, err := run("send-keys", "-t", p, "Enter"); return err }
	injectCapturePane = func(p string) (string, error) { return run("capture-pane", "-p", "-t", p) }
	injectCapturePaneANSI = func(p string) (string, error) { return run("capture-pane", "-p", "-e", "-t", p) }

	if err := InjectPromptToPane(CodexPane, pane, text); err != nil {
		t.Fatalf("inject: %v (after %d Enter(s))", err, enters)
	}
	t.Logf("delivered with %d Enter(s)", enters)
}

// codexChipPrompt is the text typed for codex-ansi-paste-chip.txt: Codex drew
// its first 2,494 characters and folded the rest into
// "[Pasted Content 1190 chars]".
func codexChipPrompt() string {
	var b strings.Builder
	b.WriteString("Ignore the following filler and reply with only: ack. ")
	for i := 1; i <= 330; i++ {
		fmt.Fprintf(&b, "filler%04d ", i)
	}
	return b.String()
}

func TestCodexDraftIs(t *testing.T) {
	chip := codexFixture(t, "codex-ansi-paste-chip.txt")
	long := codexChipPrompt()
	tests := []struct {
		name, draft, content string
		want                 bool
	}{
		{"exact", "hello world", "hello world", true},
		{"wrapped and newlines dropped", "line one.Line\ntwo", "line one.\nLine two", true},
		{"prefix only", "hello", "hello world", false},
		{"longer than typed", "hello world!", "hello world", false},
		{"chip covers the rest", "abc[Pasted Content 4 chars]", "abc def", true},
		{"chip count short", "abc[Pasted Content 3 chars]", "abc def", false},
		{"chip count past the end", "abc[Pasted Content 9 chars]", "abc def", false},
		{"chip then text", "ab[Pasted Content 3 chars]ef", "ab cdef", true},
		{"chip text differs", "xb[Pasted Content 5 chars]", "ab cdef", false},
		{"empty", "", "x", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := codexDraftIs(tt.draft, tt.content); got != tt.want {
				t.Errorf("codexDraftIs(%q, %q) = %v, want %v", tt.draft, tt.content, got, tt.want)
			}
		})
	}
	if !codexReady(chip, long) {
		t.Error("captured paste chip: not ready for the text that made it")
	}
	if codexReady(chip, long+"x") || codexReady(chip, strings.Replace(long, "filler0100", "filler0999", 1)) {
		t.Error("captured paste chip: ready for different text")
	}
	if got := verifySubmission(CodexPane, chip, long); got != submissionStaged {
		t.Errorf("captured paste chip after Enter = %v, want staged", got)
	}
}
