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
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ClassifyCodex(tt.pane); got != tt.want {
				t.Errorf("ClassifyCodex = %v, want %v", got, tt.want)
			}
		})
	}
}
