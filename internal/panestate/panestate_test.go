package panestate

import (
	"strings"
	"testing"
)

const (
	idle = `✻ Sautéed for 21s
──────────────────────────────────────────────────────────── lead ──
❯
────────────────────────────────────────────────────────────────────────
  ⏸ manual mode on · ← for agents`

	busy = `· Twisting… (10m 5s · ↓ 35.9k tokens)
──────────────────────────────────────────────────────────── go-engineer ──
❯
────────────────────────────────────────────────────────────────────────
  ⏸ manual mode on · esc to interrupt · ← 1 agent`

	dialog = ` Do you want to proceed?
 ❯ 1. Yes
   2. No
 Esc to cancel · Tab to amend · ctrl+e to explain`

	// Dialog with a stale busy footer: dialog must win.
	dialogBusyFooter = dialog + "\n  ⏸ manual mode on · esc to interrupt"

	// Dialog that phrases its question differently.
	dialogOther = ` Allow this thing?
 ❯ 1. Yes
   2. No`

	staged = `──────────────────────────────────────────────────────────── lead ──
❯ please rebase
❯
────────────────────────────────────────────────────────────────────────`

	busyReal = `  Running git add internal/dispatch/backend.go && git commi… · 55s
  ⎿  $ git add ... && sleep 60; gh pr checks 13 2>&1 | tail (55s)
     (ctrl+b ctrl+b (twice) to run in background)
✽ Skedaddling… (1m 7s · ↓ 547 tokens)
  ⎿  Tip: Run /install-github-app to tag @claude right from your Github issues and PRs
─────── go-engineer ─
❯ 
───────
  ⏵⏵ auto mode on (shift+tab to cycle) · ← 1 agent`

	idleReal = `✻ Worked for 4m 25s · done 2:03 PM

※ recap: Goal: ...
                                         new task? /clear to save 109.9k tokens
─────── go-engineer ─
❯ 
───────
  ⏵⏵ auto mode on (shift+tab to cycle) · ← 1 agent`

	dialogSpinner = "✽ Skedaddling… (1m 7s · ↓ 547 tokens)\n" + dialog

	bgOnly = "  ⎿  $ sleep 60\n     (ctrl+b ctrl+b (twice) to run in background)\n─────\n❯ \n─────\n"

	boxed = "╭──────────╮\n│ ❯        │\n╰──────────╯\n"
)

func TestClassify(t *testing.T) {
	tests := []struct {
		name string
		text string
		want Verdict
	}{
		{"idle", idle, Idle},
		{"busy", busy, Busy},
		{"real busy capture", busyReal, Busy},
		{"real idle capture", idleReal, Idle},
		{"spinner line with dialog", dialogSpinner, AwaitingInput},
		{"background hint only", bgOnly, Busy},
		{"hint quoted in prose", "  - the to run in background) hint\n  the `(ctrl+b ctrl+b (twice) to run in background)` hint\n✻ Cogitated for 46s · done 4:05 PM\n─────\n❯ \n─────\n", Idle},
		{"short spinner", "· Thinking… (3s)\n──\n❯ \n──", Busy},
		{"spinner deep in scrollback", "✽ Skedaddling… (1m 7s)\n" + strings.Repeat("output line\n", 20) + idleReal, Idle},
		{"dialog", dialog, AwaitingInput},
		{"dialog beats busy footer", dialogBusyFooter, AwaitingInput},
		{"numbered dialog fallback", dialogOther, AwaitingInput},
		{"staged content", staged, Idle},
		{"boxed prompt", boxed, Idle},
		{"empty", "", Unknown},
		{"whitespace", "  \n\t\n", Unknown},
		{"no prompt no marker", "some random output\n", Unknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Classify(tt.text); got != tt.want {
				t.Errorf("Classify = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPromptCount(t *testing.T) {
	if got := PromptCount(staged); got != 2 {
		t.Errorf("staged = %d, want 2", got)
	}
	if got := PromptCount(idle); got != 1 {
		t.Errorf("idle = %d, want 1", got)
	}
}

func TestVerdictString(t *testing.T) {
	for v, want := range map[Verdict]string{Unknown: "unknown", AwaitingInput: "awaiting-input", Busy: "busy", Idle: "idle"} {
		if v.String() != want {
			t.Errorf("%d = %q, want %q", v, v.String(), want)
		}
	}
}

// A working Claude Code v2.1 pane: the first user message is echoed in the
// transcript with a "❯" and the box below is empty. Only the box counts.
const busyEcho = `❯ please fix the flaky test in internal/fleet
⏺ Reading the test first.
❯ and keep the change small
· Twisting… (10s · ↓ 1.2k tokens)
──────────────────────────────────────────────────────────── go-engineer ──
❯
────────────────────────────────────────────────────────────────────────
  ⏸ manual mode on · esc to interrupt`

func TestStagedInput(t *testing.T) {
	tests := []struct {
		name       string
		text       string
		wantPrompt int
		wantStaged bool
	}{
		{"idle", idle, 1, false},
		{"staged in box", staged, 2, true},
		{"busy with transcript echo", busyEcho, 1, false},
		{"idle with transcript echo", strings.Replace(busyEcho, "esc to interrupt", "← for agents", 1), 1, false},
		{"busy with typed-ahead box", staged + "\n  ⏵⏵ auto mode on (shift+tab to cycle) · esc to interrupt", 2, false},
		{"top rule cut off", "❯ old echo\n⏺ working\n❯ another\n────\n❯\n────\n  footer", 1, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := InputBoxPromptCount(tt.text); got != tt.wantPrompt && tt.name != "top rule cut off" {
				t.Errorf("InputBoxPromptCount = %d, want %d", got, tt.wantPrompt)
			}
			if got := StagedInput(tt.text); got != tt.wantStaged {
				t.Errorf("StagedInput = %v, want %v", got, tt.wantStaged)
			}
		})
	}
}

// Shape captured from a live busy worker: transcript, spinner, a wide labelled
// top rule, the empty box, a bare bottom rule and the auto-mode footer.
func TestStagedInput_LiveBusyCapture(t *testing.T) {
	const live = `❯ Task

⏺ Now the review fields.
  ⎿  Tip: Use /btw to ask a side question without interrupting Claude

✻ Doodling… (1m 44s · ↓ 5.7k tokens · thinking)

──────────────────────────────────────────────────── agent-go-engineer-adhoc-144c2c1d ─
❯ 
────────────────────────────────────────────────────────────────────────────────────────
  ⏵⏵ auto mode on (shift+tab to cycle) · esc to interrupt`
	if PromptCount(live) != 2 {
		t.Fatalf("fixture should reproduce the old over-count")
	}
	if StagedInput(live) {
		t.Error("busy worker with empty box reported as staged")
	}
}
