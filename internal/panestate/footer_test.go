package panestate

import (
	"strings"
	"testing"
)

const footRule = "────────────────────────────────────────────────────────────────"

func TestTrimInputFooter(t *testing.T) {
	convo := "● Done with the change.\n\n❯ earlier prompt\n\n● All tests pass."
	idle := convo + "\n" + footRule + "\n❯ \n" + footRule + "\n  Opus 4.7 · ctx 12% · main\n  ⏵⏵ accept edits on (shift+tab to cycle)"
	busy := convo + "\n✻ Working… (12s · esc to interrupt)\n" + footRule + "\n❯ \n" + footRule + "\n  Opus 4.7 · ctx 12%\n  esc to interrupt"
	dialog := convo + "\n" + footRule + "\n Do you want to proceed?\n ❯ 1. Yes\n   2. No\n\n Esc to cancel"
	labelled := convo + "\n──── go-engineer ────\n❯ draft\nmore draft\n" + footRule + "\n  status"

	tests := []struct {
		name, in, want string
	}{
		{"idle", idle, convo},
		{"busy", busy, convo + "\n✻ Working… (12s · esc to interrupt)"},
		{"labelled multi-line draft", labelled, convo},
		{"numbered list above the box", "1. foo\n2. bar\n" + convo + "\n" + footRule + "\n❯ \n" + footRule + "\n  status", "1. foo\n2. bar\n" + convo},
		{"permission dialog kept", dialog, dialog},
		{"shell pane", "$ ls\nfoo\n$ ", "$ ls\nfoo\n$ "},
		{"pane mid-launch", "Welcome\n" + footRule, "Welcome\n" + footRule},
		{"box top rule scrolled off", "❯ \n" + footRule + "\n  status", "❯ \n" + footRule + "\n  status"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := TrimInputFooter(tc.in); got != tc.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
	if strings.Contains(TrimInputFooter(idle), "accept edits") {
		t.Error("mode line survived")
	}
}
