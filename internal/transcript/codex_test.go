package transcript

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

// rolloutLines reads the scrubbed codex 0.178 rollout (testdata/codex-rollout.jsonl:
// an approval, two hook denials, an interrupted turn).
func rolloutLines(t *testing.T) []map[string]any {
	t.Helper()
	f, err := os.Open("testdata/codex-rollout.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []map[string]any
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 8<<20)
	for sc.Scan() {
		out = append(out, decode(t, sc.Text()))
	}
	return out
}

// summarize renders a normalized record as one stable line.
func summarize(rec map[string]any) string {
	typ, _ := rec["type"].(string)
	ts, _ := rec["timestamp"].(string)
	var parts []string
	if msg, _ := rec["message"].(map[string]any); msg != nil {
		if u, ok := msg["usage"].(map[string]any); ok {
			parts = append(parts, fmt.Sprintf("model=%v in=%v cache_read=%v cache_write=%v out=%v id=%v", msg["model"],
				u["input_tokens"], u["cache_read_input_tokens"], u["cache_creation_input_tokens"], u["output_tokens"], msg["id"]))
		}
		blocks, _ := msg["content"].([]any)
		for _, raw := range blocks {
			b, _ := raw.(map[string]any)
			switch b["type"] {
			case "text":
				parts = append(parts, fmt.Sprintf("text %q", b["text"]))
			case "tool_use":
				in, _ := json.Marshal(b["input"])
				parts = append(parts, fmt.Sprintf("tool_use %v %s", b["name"], in))
			case "tool_result":
				parts = append(parts, fmt.Sprintf("tool_result err=%v %q", b["is_error"] == true, b["content"]))
			case "thinking":
				parts = append(parts, fmt.Sprintf("thinking %q", b["thinking"]))
			}
		}
	}
	if w, ok := rec["contextWindow"]; ok {
		parts = append(parts, fmt.Sprintf("window=%v", w))
	}
	if rec[NoTurnKey] == true {
		parts = append(parts, "noturn")
	}
	if len(ts) >= 19 {
		ts = ts[11:19]
	}
	return fmt.Sprintf("%s %s %s", ts, typ, strings.Join(parts, " | "))
}

func TestNormalizeCodexRolloutGolden(t *testing.T) {
	var lines []string
	for _, rec := range rolloutLines(t) {
		lines = append(lines, summarize(Normalize(rec)))
	}
	got := strings.Join(lines, "\n") + "\n"
	const golden = "testdata/codex-rollout.golden"
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("normalized rollout differs from %s (UPDATE_GOLDEN=1 regenerates):\n%s", golden, got)
	}
}

// TestCodexUsageAddsUpToCumulative: summing the per-request usage records
// gives the cumulative total Codex reports in its last token_count, and
// input is split into uncached + cached (Codex's input_tokens includes the
// cached ones).
func TestCodexUsageAddsUpToCumulative(t *testing.T) {
	var in, read, write, out, requests float64
	var lastTotal map[string]any
	var window float64
	for _, rec := range rolloutLines(t) {
		n := Normalize(rec)
		if m, _ := n["message"].(map[string]any); m != nil {
			if u, ok := m["usage"].(map[string]any); ok {
				in += u["input_tokens"].(float64)
				read += u["cache_read_input_tokens"].(float64)
				write += u["cache_creation_input_tokens"].(float64)
				out += u["output_tokens"].(float64)
				requests++
			}
		}
		if n["type"] == ContextWindowType {
			window = n["contextWindow"].(float64)
		}
		if p, _ := rec["payload"].(map[string]any); rec["type"] == "event_msg" && p["type"] == "token_count" {
			info, _ := p["info"].(map[string]any)
			lastTotal, _ = info["total_token_usage"].(map[string]any)
		}
	}
	if requests != 8 {
		t.Errorf("usage records = %v, want 8", requests)
	}
	if got, want := in+read+write, lastTotal["input_tokens"].(float64); got != want {
		t.Errorf("input+cache = %v, cumulative input_tokens = %v", got, want)
	}
	if read != lastTotal["cached_input_tokens"].(float64) || out != lastTotal["output_tokens"].(float64) {
		t.Errorf("cache read %v out %v, cumulative %v", read, out, lastTotal)
	}
	if in != 3046 || read != 97827 || out != 316 {
		t.Errorf("uncached %v cached %v out %v, want 3046 / 97827 / 316", in, read, out)
	}
	if window != 258400 {
		t.Errorf("context window = %v, want 258400", window)
	}
}

func TestNormalizeCodexEdgeCases(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string // substring of the summary line
	}{
		{"unknown record type is untouched", `{"type":"brand_new","payload":{"x":1},"timestamp":"2026-12-17T14:49:00.000Z"}`, `"type":"brand_new"`},
		{"unknown event is kept, not dropped", `{"type":"event_msg","payload":{"type":"future_event"},"timestamp":"t"}`, `codex:event:future_event`},
		{"unknown response item", `{"type":"response_item","payload":{"type":"future_item","a":1},"timestamp":"t"}`, `codex:response_item:future_item`},
		{"turn_aborted is kept", `{"type":"event_msg","payload":{"type":"turn_aborted","reason":"interrupted"},"timestamp":"t"}`, `codex:event:turn_aborted`},
		{"token_count without info", `{"type":"event_msg","payload":{"type":"token_count","info":null},"timestamp":"2026-12-17T14:49:00.000Z"}`, `codex:event:token_count`},
		{"zero usage is no turn", `{"type":"token_usage_record","payload":{"model":"m","usage":{"input_tokens":0,"output_tokens":0}},"timestamp":"t"}`, `codex:token_usage_record`},
		{"cached above input is clamped", `{"type":"token_usage_record","payload":{"model":"m","response_id":"r","usage":{"input_tokens":10,"cached_input_tokens":99,"output_tokens":1}},"timestamp":"t"}`, `in=0 cache_read=10`},
		{"cache write is part of input", `{"type":"token_usage_record","payload":{"model":"m","response_id":"r","usage":{"input_tokens":100,"cached_input_tokens":60,"cache_write_input_tokens":30,"output_tokens":1}},"timestamp":"t"}`, `in=10 cache_read=60 cache_write=30`},
		{"injected user message is not a prompt", `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context>x</environment_context>"}]},"timestamp":"t"}`, `codex:response_item:message`},
		{"developer message is not shown", `{"type":"response_item","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"secret"}]},"timestamp":"t"}`, `codex:response_item:message`},
		{"exec command", `{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c","input":"text(await tools.exec_command({cmd:\"git status --short\",yield_time_ms:100}))\n"},"timestamp":"t"}`, `tool_use Bash {"command":"git status --short"}`},
		{"exec command with escapes", `{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c","input":"tools.exec_command({cmd:'echo \"a\\tb\" \\'c\\''})"},"timestamp":"t"}`, `"command":"echo \"a\tb\" 'c'"`},
		{"two commands in one script", `{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c","input":"await tools.exec_command({cmd:\"ls\"}); await tools.exec_command({cmd:\"pwd\"})"},"timestamp":"t"}`, `{"command":"ls\npwd"}`},
		{"unterminated command falls back", `{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c","input":"tools.exec_command({cmd:\"ls"},"timestamp":"t"}`, `tool_use exec {"code"`},
		{"other tool in code mode", `{"type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"c","input":"await tools.spawn_agent({task_name:\"x\"})"},"timestamp":"t"}`, `tool_use spawn_agent {"code"`},
		{"apply_patch", `{"type":"response_item","payload":{"type":"custom_tool_call","name":"apply_patch","call_id":"c","input":"*** Begin Patch\n*** End Patch"},"timestamp":"t"}`, `tool_use apply_patch {"command":"*** Begin Patch`},
		{"namespaced function call", `{"type":"response_item","payload":{"type":"function_call","namespace":"collaboration","name":"spawn_agent","call_id":"c","arguments":"{\"task_name\":\"x\"}"},"timestamp":"t"}`, `tool_use collaborationspawn_agent {"task_name":"x"}`},
		{"function call with bad arguments", `{"type":"response_item","payload":{"type":"function_call","name":"wait_agent","call_id":"c","arguments":"not json"},"timestamp":"t"}`, `tool_use wait_agent {"arguments":"not json"}`},
		{"output as a plain string", `{"type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"c","output":"aborted by user after 7.2s"},"timestamp":"t"}`, `tool_result err=true "aborted by user`},
		{"reasoning summary", `{"type":"response_item","payload":{"type":"reasoning","summary":[{"type":"summary_text","text":"thinking about it"}],"encrypted_content":"zzz"},"timestamp":"t"}`, `thinking "thinking about it"`},
		{"reasoning without summary", `{"type":"response_item","payload":{"type":"reasoning","summary":[],"encrypted_content":"zzz"},"timestamp":"t"}`, `codex:response_item:reasoning`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := Normalize(decode(t, tt.in))
			b, _ := json.Marshal(rec)
			if got := summarize(rec) + " " + string(b); !strings.Contains(got, tt.want) {
				t.Errorf("want %q in\n%s", tt.want, got)
			}
		})
	}
}

func TestIsCodexIgnoresClaudeAndPi(t *testing.T) {
	for _, line := range []string{
		`{"type":"assistant","message":{}}`,
		`{"type":"event_msg"}`, // no payload object
		`{"type":"message","id":"a","parentId":null}`,
	} {
		if IsCodex(decode(t, line)) {
			t.Errorf("IsCodex(%s) = true", line)
		}
	}
}

func TestJSString(t *testing.T) {
	tests := []struct {
		in   string
		want string
		n    int
		ok   bool
	}{
		{`"abc" rest`, "abc", 5, true},
		{`'a\'b'`, "a'b", 6, true},
		{"`line\\nnext`", "line\nnext", 12, true},
		{`"é\x41"`, "éA", 8, true},
		{`"open`, "", 0, false},
		{`"trailing\`, "", 0, false},
		{``, "", 0, false},
	}
	for _, tt := range tests {
		got, n, ok := jsString(tt.in)
		if got != tt.want || n != tt.n || ok != tt.ok {
			t.Errorf("jsString(%q) = %q, %d, %v; want %q, %d, %v", tt.in, got, n, ok, tt.want, tt.n, tt.ok)
		}
	}
}
