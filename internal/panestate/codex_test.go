package panestate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func codexPane(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestClassifyCodexCaptured pins the verdict for panes captured from a real
// codex 0.178 TUI (a fresh CODEX_HOME in an isolated tmux server, 120x40).
func TestClassifyCodexCaptured(t *testing.T) {
	tests := []struct {
		file string
		want Verdict
	}{
		{"codex-idle.txt", Idle},
		{"codex-idle-after-turn.txt", Idle},
		{"codex-idle-interrupted.txt", Idle},
		{"codex-submitted-not-yet-busy.txt", Idle},
		{"codex-idle-norules.txt", Idle},
		{"codex-idle-norules-copyhint.txt", Idle},
		{"codex-busy.txt", Busy},
		{"codex-approval.txt", AwaitingInput},
		{"codex-trust.txt", AwaitingInput},
		{"codex-hooks-review.txt", AwaitingInput},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			if got := ClassifyCodex(codexPane(t, tt.file)); got != tt.want {
				t.Errorf("ClassifyCodex = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestClassifyCodexSynthetic(t *testing.T) {
	rule := strings.Repeat("─", 40)
	box := rule + "\n› Ask Codex to do anything\n" + rule + "\n  GPT-6.3-Astra low\n"
	footer := "  GPT-6.3-Astra low · ~/code/proj · Some title\n  ← for agents · ? for shortcuts\n"
	tests := []struct {
		name, pane string
		want       Verdict
	}{
		{"empty", "  \n\n", Unknown},
		{"running hook", "• Running SessionStart hook (2s • esc to interrupt)\n" + box, Busy},
		{"rotated spinner glyph", "◦ Working (1m 3s • esc to interrupt)\n" + box, Busy},
		{"dialog beats the status line", "• Working (3s • esc to interrupt)\n  Would you like to run the following command?\n› 1. Yes, proceed (y)\n  3. No (esc)\n" + box, AwaitingInput},
		{"hint quoted mid-line is prose", "the footer says (3s • esc to interrupt) while busy\n" + box, Idle},
		{"heading quoted mid-line is prose", "I asked: Would you like to run the following command?\n  1. first point\n" + box, Idle},
		{"echoed prompt without an input box", "› Run the shell command\n• Done.\n", Unknown},
		{"multi-line draft", rule + "\n› line one\n  line two\n" + rule + "\n", Idle},
		{"norules busy", "• Working (12s • esc to interrupt)\n\n› Ask Codex to do anything\n\n" + footer, Busy},
		{"norules dialog", "  Would you like to run the following command?\n› 1. Yes, proceed (y)\n  2. No (esc)\n\n" + footer, AwaitingInput},
		{"norules option row is not the box", "› 1. Yes, proceed\n\n" + footer, Unknown},
		{"norules echoed prompt, transcript after, no footer", "› do the thing\n\n• Working on it\n  more output\n", Unknown},
		{"norules echoed prompt then reply then box", "› do the thing\n\n• Done.\n\n› Ask Codex to do anything\n\n" + footer, Idle},
		{"norules echoed prompt with reply and no footer", "› do the thing\n\n• Done.\n  GPT · a · b\n", Unknown},
		{"norules multi-line draft", "› first line\n  second line\n\n" + footer, Idle},
		{"norules untitled footer with hint", "› Ask Codex to do anything\n\n  GPT-6.3-Astra low · ~/code/proj\n  ← for agents · ? for shortcuts\n", Idle},
		{"norules untitled footer without hint", "› Ask Codex to do anything\n\n  GPT-6.3-Astra low · ~/code/proj\n", Unknown},
		{"norules echoed prompt then foo bar", "› do the thing\n  some text\n  foo · bar\n", Unknown},
		{"norules echoed prompt then foo bar and text", "› do the thing\n  foo · bar\n  more text\n", Unknown},
		{"norules box without footer", "› Ask Codex to do anything\n", Unknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ClassifyCodex(tt.pane); got != tt.want {
				t.Errorf("ClassifyCodex = %v, want %v", got, tt.want)
			}
		})
	}
}
