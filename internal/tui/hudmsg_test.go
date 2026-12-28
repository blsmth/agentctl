package tui

import (
	"encoding/json"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func jsonLine(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b) + "\n"
}

func sendCall(t *testing.T, id string, input map[string]any) string {
	return jsonLine(t, map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_use", "id": id, "name": "SendMessage", "input": input},
	}}})
}

func userStr(t *testing.T, s string, meta bool) string {
	return jsonLine(t, map[string]any{"type": "user", "isMeta": meta, "message": map[string]any{"role": "user", "content": s}})
}

func userBlocks(t *testing.T, s string) string {
	return jsonLine(t, map[string]any{"type": "user", "message": map[string]any{"content": []any{
		map[string]any{"type": "text", "text": s},
	}}})
}

const crossMsg = "Another Claude session sent a message:\n" +
	`<cross-session-message from="uds:/tmp/cc-socks/1.sock" from-name="agent-code-reviewer-review-pr-500" from-mode="prompting">` +
	"\nREVIEW PR #500 — VERDICT: approve\nsecond line\n</cross-session-message>"

func TestTailLog_Messages(t *testing.T) {
	tests := []struct {
		name     string
		line     string
		kinds    []string
		summary  string // summary of the first entry
		fullText string
		dim      bool
		dir      string
	}{
		{"outgoing summary", sendCall(t, "a", map[string]any{"to": "eng-1", "message": "do the thing\nmore", "summary": "short"}),
			[]string{"message"}, "→ eng-1  short", "do the thing\nmore", false, msgOut},
		{"outgoing first line", sendCall(t, "a", map[string]any{"to": "eng-1", "message": "\nhello\nworld"}),
			[]string{"message"}, "→ eng-1  hello", "hello\nworld", false, msgOut},
		{"idle subscription", sendCall(t, "a", map[string]any{"to": "eng-1", "message": "", "notify_when_idle": true}),
			[]string{"message"}, "→ eng-1  (notify when idle)", "(notify when idle)", true, msgOut},
		{"incoming string", userStr(t, crossMsg, false),
			[]string{"message"}, "← agent-code-reviewer-review-pr-500  REVIEW PR #500 — VERDICT: approve", "REVIEW PR #500 — VERDICT: approve\nsecond line", false, msgIn},
		{"incoming block array", userBlocks(t, crossMsg),
			[]string{"message"}, "← agent-code-reviewer-review-pr-500  REVIEW PR #500 — VERDICT: approve", "REVIEW PR #500 — VERDICT: approve\nsecond line", false, msgIn},
		{"missing from-name", userStr(t, `<cross-session-message from="uds:/tmp/x.sock">hi</cross-session-message>`, false),
			[]string{"message"}, "← uds:/tmp/x.sock  hi", "hi", false, msgIn},
		{"empty body", userStr(t, `<cross-session-message from-name="bob"></cross-session-message>`, false),
			[]string{"message"}, "← bob  (empty)", "", false, msgIn},
		{"two in one turn", userStr(t, `<cross-session-message from-name="a">one</cross-session-message><cross-session-message from-name="b">two</cross-session-message>`, false),
			[]string{"message", "message"}, "← a  one", "one", false, msgIn},
		{"ansi in name and body", userStr(t, "<cross-session-message from-name=\"ev\x1b[31mil\">x\x1b[2Jy</cross-session-message>", false),
			[]string{"message"}, "← evil  xy", "xy", false, msgIn},
		{"idle notice", userStr(t, `[Cross-session idle notice] "eng-1", which you asked to be notified about, is idle now. Its harness reports: «PR: x».`, true),
			[]string{"message"}, "← eng-1  idle", "\"eng-1\", which you asked to be notified about, is idle now. Its harness reports: «PR: x».", true, msgIn},
		{"delivery notice", userStr(t, `[Cross-session delivery notice] "eng-2" refused it`, true),
			[]string{"message"}, "← eng-2  delivery", "\"eng-2\" refused it", true, msgIn},
		{"agentctl notice", userStr(t, "[agentctl] foxden:@2 researcher is done: ok", false),
			[]string{"message"}, "← agentctl  foxden:@2 researcher is done: ok", "foxden:@2 researcher is done: ok", false, msgIn},
		{"malformed unclosed", userStr(t, `<cross-session-message from-name="a">no end`, false),
			[]string{"user"}, "", "", false, ""},
		{"malformed no gt", userStr(t, `<cross-session-message from-name="a"`, false),
			[]string{"user"}, "", "", false, ""},
		{"human string", userStr(t, "please fix the bug", false),
			[]string{"user"}, `👤 "please fix the bug"`, "please fix the bug", false, ""},
		{"human block", userBlocks(t, "please fix the bug"),
			[]string{"user"}, `👤 "please fix the bug"`, "please fix the bug", false, ""},
		{"task-notification hidden", userStr(t, "<task-notification>x</task-notification>", false), nil, "", "", false, ""},
		{"command-name hidden", userStr(t, "<command-name>/effort</command-name>", false), nil, "", "", false, ""},
		{"local stdout hidden", userStr(t, "<local-command-stdout>ok</local-command-stdout>", false), nil, "", "", false, ""},
		{"caveat hidden", userStr(t, "Caveat: The messages below were generated", false), nil, "", "", false, ""},
		{"interrupt hidden", userBlocks(t, "[Request interrupted by user]"), nil, "", "", false, ""},
		{"leading-space reminder hidden", userStr(t, "\n <system-reminder>x</system-reminder>", false), nil, "", "", false, ""},
		{"compact summary hidden", jsonLine(t, map[string]any{"type": "user", "isCompactSummary": true, "message": map[string]any{"content": "This session is being continued from a previous conversation"}}), nil, "", "", false, ""},
		{"unrecognized meta hidden", userStr(t, "<local-command-caveat>x</local-command-caveat>", true),
			nil, "", "", false, ""},
		{"empty SendMessage falls back", sendCall(t, "a", map[string]any{}),
			[]string{"tool_call"}, "▶ SendMessage", "", false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeTestLog(t, t.TempDir(), "s.jsonl", tt.line)
			res, err := TailLog(path, 0)
			if err != nil {
				t.Fatal(err)
			}
			var kinds []string
			for _, e := range res.Entries {
				kinds = append(kinds, e.Kind)
			}
			if strings.Join(kinds, ",") != strings.Join(tt.kinds, ",") {
				t.Fatalf("kinds = %v, want %v", kinds, tt.kinds)
			}
			if len(res.Entries) == 0 {
				return
			}
			e := res.Entries[0]
			if tt.summary != "" && e.Summary != tt.summary {
				t.Errorf("summary = %q, want %q", e.Summary, tt.summary)
			}
			if tt.kinds[0] == "message" {
				if e.FullText != tt.fullText || e.Dim != tt.dim || e.Direction != tt.dir {
					t.Errorf("got FullText=%q Dim=%v Dir=%q", e.FullText, e.Dim, e.Direction)
				}
			}
			if tt.kinds[0] == "user" && tt.fullText != "" && e.FullText != tt.fullText {
				t.Errorf("FullText = %q", e.FullText)
			}
		})
	}
}

func TestTailLog_SendMessageErrorPairs(t *testing.T) {
	call := sendCall(t, "m1", map[string]any{"to": "ghost", "message": "hi"})
	res := jsonLine(t, map[string]any{"type": "user", "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_result", "tool_use_id": "m1", "is_error": true, "content": "no such session"},
	}}})
	path := writeTestLog(t, t.TempDir(), "s.jsonl", call)
	r1, _ := TailLog(path, 0)
	appendFile(t, path, res)
	r2, err := TailLog(path, r1.NewOffset)
	if err != nil {
		t.Fatal(err)
	}
	if !ApplyToolResults(r1.Entries, r2.Results) {
		t.Fatal("result not paired across reads")
	}
	e := r1.Entries[0]
	if !e.IsError || !strings.HasSuffix(e.Summary, "✗") {
		t.Fatalf("entry = %+v", e)
	}
	// Same-read pairing.
	path = writeTestLog(t, t.TempDir(), "s2.jsonl", call+res)
	r3, _ := TailLog(path, 0)
	if len(r3.Entries) != 1 || !r3.Entries[0].IsError {
		t.Fatalf("same-read: %+v", r3.Entries)
	}
	for _, expanded := range []bool{true} {
		got := ansi.Strip(strings.Join(renderTerminalEntry(r3.Entries[0], 60, false, expanded), "\n"))
		if !strings.Contains(got, "no such session") {
			t.Errorf("error output missing from expanded view: %q", got)
		}
	}
}

func TestRenderMessageEntries(t *testing.T) {
	out := LogEntry{Kind: "message", Direction: msgOut, Summary: "→ eng-1  short", FullText: "full text body"}
	in := LogEntry{Kind: "message", Direction: msgIn, Summary: "← rev  verdict", FullText: "full verdict body"}
	for _, width := range []int{30, 80} {
		for _, e := range []LogEntry{out, in} {
			// Terminal mode.
			collapsed := ansi.Strip(strings.Join(renderTerminalEntry(e, width, false, false), "\n"))
			if !strings.Contains(collapsed, e.Summary[:5]) || strings.Contains(collapsed, "body") {
				t.Errorf("collapsed terminal = %q", collapsed)
			}
			expanded := ansi.Strip(strings.Join(renderTerminalEntry(e, width, false, true), "\n"))
			if !strings.Contains(expanded, "body") {
				t.Errorf("expanded terminal missing full text: %q", expanded)
			}
			for _, l := range renderTerminalEntry(e, width, false, true) {
				if w := lipgloss.Width(l); w > width {
					t.Errorf("terminal line width %d > %d", w, width)
				}
			}
			// Default mode.
			m := HudModel{}
			line := ansi.Strip(m.renderEntry(e, width, false))
			if !strings.Contains(line, e.Summary[:5]) {
				t.Errorf("default line = %q", line)
			}
			detail := ansi.Strip(strings.Join(renderExpandedDetail(e, width), "\n"))
			if !strings.Contains(detail, "body") {
				t.Errorf("default expanded missing full text: %q", detail)
			}
		}
	}
}
