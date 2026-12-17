package transcript

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Codex rollouts (codex 0.178, $CODEX_HOME/sessions/YYYY/MM/DD/rollout-*.jsonl)
// are JSONL records {"timestamp", "type", "payload": {...}}. The types
// handled here:
//
//	session_meta        cwd, model provider, git; the base prompt is dropped
//	turn_context        per-turn settings (model, effort, sandbox)
//	response_item       the conversation: message, reasoning, custom_tool_call
//	                    (the code-mode "exec" tool), function_call and their
//	                    outputs
//	token_usage_record  per-request usage (one per model request)
//	event_msg           task_started/complete, turn_aborted, token_count, ...
//
// Normalize rewrites them stateless, one record at a time, into Claude Code's
// shape. Unknown record types and fields are kept under a "codex:" type that
// no reader matches, never an error.

// HarnessCodex is the harness whose rollouts this file rewrites.
const HarnessCodex = "codex"

const codexPrefix = "codex:"

// NoTurnKey marks a normalized assistant record that carries content but
// does not start a model turn: Codex writes the text and tool-call items of
// one request as separate records, and the usage record that ends the
// request is the turn. Readers that count turns skip marked records.
const NoTurnKey = "agentctlNoTurn"

// ContextWindowType is the record type Normalize gives a Codex token_count
// event: {"type": ContextWindowType, "contextWindow": N}.
const ContextWindowType = "context-window"

// IsCodex reports whether rec is a Codex rollout record.
func IsCodex(rec map[string]any) bool {
	t, _ := rec["type"].(string)
	switch t {
	case "session_meta", "turn_context", "response_item", "event_msg", "token_usage_record", "world_state", "compacted":
		_, ok := rec["payload"].(map[string]any)
		return ok
	}
	return false
}

func normalizeCodex(rec map[string]any) map[string]any {
	t, _ := rec["type"].(string)
	p, _ := rec["payload"].(map[string]any)
	switch t {
	case "response_item":
		if out := codexResponseItem(rec, p); out != nil {
			return out
		}
		pt, _ := p["type"].(string)
		return codexOther(rec, "response_item:"+pt)
	case "token_usage_record":
		if out := codexUsage(rec, p); out != nil {
			return out
		}
		return codexOther(rec, t)
	case "event_msg":
		pt, _ := p["type"].(string)
		if pt == "token_count" {
			info, _ := p["info"].(map[string]any)
			if w := int(num(info["model_context_window"])); w > 0 {
				return map[string]any{"type": ContextWindowType, "timestamp": rec["timestamp"], "contextWindow": float64(w)}
			}
		}
		return codexOther(rec, "event:"+pt)
	case "session_meta":
		out := codexOther(rec, t)
		if cwd, _ := p["cwd"].(string); cwd != "" {
			out["cwd"] = cwd
		}
		// The base prompt is ~28KB of boilerplate per session.
		slim := copyMap(p)
		delete(slim, "base_instructions")
		out["payload"] = slim
		return out
	}
	return codexOther(rec, t)
}

// codexOther keeps rec under a type no Claude reader matches.
func codexOther(rec map[string]any, kind string) map[string]any {
	out := copyMap(rec)
	out["type"] = codexPrefix + kind
	return out
}

// codexInjectedTags start the user-role messages Codex itself adds to the
// conversation (environment, instructions), which are not human prompts.
var codexInjectedTags = []string{
	"<environment_context>", "<user_instructions>", "<turn_aborted>", "<permissions",
	"<skills_instructions>", "<subagent_notification>", "<hook_prompt",
}

func codexInjected(blocks []any) bool {
	if len(blocks) == 0 {
		return false
	}
	for _, raw := range blocks {
		b, _ := raw.(map[string]any)
		text, _ := b["text"].(string)
		text = strings.TrimSpace(text)
		ok := false
		for _, tag := range codexInjectedTags {
			if strings.HasPrefix(text, tag) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func codexResponseItem(rec, p map[string]any) map[string]any {
	pt, _ := p["type"].(string)
	id, _ := p["id"].(string)
	base := map[string]any{"timestamp": rec["timestamp"], "uuid": id}
	assistant := func(content []any) map[string]any {
		base["type"] = "assistant"
		base[NoTurnKey] = true
		base["message"] = map[string]any{"id": id, "role": "assistant", "content": content}
		return base
	}
	switch pt {
	case "message":
		role, _ := p["role"].(string)
		blocks, _ := p["content"].([]any)
		switch role {
		case "user":
			if codexInjected(blocks) {
				return nil
			}
			base["type"] = "user"
			base["message"] = map[string]any{"role": "user", "content": codexTextBlocks(blocks)}
			return base
		case "assistant":
			return assistant(codexTextBlocks(blocks))
		}
	case "reasoning":
		var text []string
		sum, _ := p["summary"].([]any)
		for _, raw := range sum {
			if b, ok := raw.(map[string]any); ok {
				if s, _ := b["text"].(string); s != "" {
					text = append(text, s)
				}
			}
		}
		if len(text) == 0 {
			return nil
		}
		return assistant([]any{map[string]any{"type": "thinking", "thinking": strings.Join(text, "\n\n")}})
	case "custom_tool_call":
		name, _ := p["name"].(string)
		input, _ := p["input"].(string)
		tn, ti := codexToolUse(name, input)
		return assistant([]any{map[string]any{"type": "tool_use", "id": p["call_id"], "name": tn, "input": ti}})
	case "function_call":
		name, _ := p["name"].(string)
		if ns, _ := p["namespace"].(string); ns != "" {
			name = ns + name // as PreToolUse reports it: collaborationspawn_agent
		}
		args := map[string]any{}
		if s, _ := p["arguments"].(string); s != "" {
			if json.Unmarshal([]byte(s), &args) != nil || args == nil {
				args = map[string]any{"arguments": s}
			}
		}
		return assistant([]any{map[string]any{"type": "tool_use", "id": p["call_id"], "name": name, "input": args}})
	case "local_shell_call":
		action, _ := p["action"].(map[string]any)
		var parts []string
		cmd, _ := action["command"].([]any)
		for _, c := range cmd {
			if s, ok := c.(string); ok {
				parts = append(parts, s)
			}
		}
		return assistant([]any{map[string]any{"type": "tool_use", "id": p["call_id"], "name": "Bash",
			"input": map[string]any{"command": strings.Join(parts, " ")}}})
	case "custom_tool_call_output", "function_call_output":
		text, failed := codexToolResult(codexOutputText(p["output"]))
		block := map[string]any{"type": "tool_result", "tool_use_id": p["call_id"], "content": text}
		if failed {
			block["is_error"] = true
		}
		base["type"] = "user"
		base["message"] = map[string]any{"role": "user", "content": []any{block}}
		return base
	}
	return nil
}

// codexTextBlocks maps input_text/output_text blocks onto Claude text blocks.
func codexTextBlocks(blocks []any) []any {
	out := make([]any, 0, len(blocks))
	for _, raw := range blocks {
		b, _ := raw.(map[string]any)
		if s, _ := b["text"].(string); s != "" {
			out = append(out, map[string]any{"type": "text", "text": s})
		}
	}
	return out
}

// codexOutputText joins a tool output: a string, or input_text blocks.
func codexOutputText(v any) string {
	switch c := v.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, raw := range c {
			if b, ok := raw.(map[string]any); ok {
				if s, _ := b["text"].(string); s != "" {
					parts = append(parts, s)
				}
			}
		}
		return strings.Join(parts, "")
	}
	return ""
}

// codexUsage turns a token_usage_record into an assistant record carrying the
// request's usage. Codex's input_tokens INCLUDES the cached tokens (and cache
// writes), so input is split into uncached input, cache read and cache write,
// the Claude convention every reader and the cost code expect. usage is the
// single request, not the cumulative thread_token_usage, so totals add up.
func codexUsage(rec, p map[string]any) map[string]any {
	u, _ := p["usage"].(map[string]any)
	if u == nil {
		return nil
	}
	in, cached, write, out := num(u["input_tokens"]), num(u["cached_input_tokens"]), num(u["cache_write_input_tokens"]), num(u["output_tokens"])
	if in+out == 0 {
		return nil
	}
	cached = min(cached, in)
	write = min(write, in-cached)
	id, _ := p["response_id"].(string)
	m := map[string]any{
		"id":      id,
		"role":    "assistant",
		"content": []any{},
		"usage": map[string]any{
			"input_tokens":                in - cached - write,
			"output_tokens":               out,
			"cache_read_input_tokens":     cached,
			"cache_creation_input_tokens": write,
		},
	}
	if model, _ := p["model"].(string); model != "" {
		m["model"] = model
	}
	return map[string]any{"type": "assistant", "timestamp": rec["timestamp"], "uuid": id, "message": m}
}

var (
	codexToolRE = regexp.MustCompile(`\btools\.([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	codexCmdRE  = regexp.MustCompile(`["']?\bcmd["']?\s*:\s*["'` + "`" + `]`)
)

// codexToolUse names a custom_tool_call the Claude way. Codex's code mode
// wraps every tool in an "exec" call whose input is JavaScript such as
// `text(await tools.exec_command({cmd:"ls"}))`; that is a Bash call with the
// command text. Other tools (apply_patch, spawn_agent, ...) keep their own
// name with the script as input.
func codexToolUse(name, input string) (string, map[string]any) {
	if name != "exec" {
		if name == "apply_patch" {
			return name, map[string]any{"command": input}
		}
		return name, map[string]any{"input": input}
	}
	m := codexToolRE.FindStringSubmatch(input)
	if m == nil {
		return "exec", map[string]any{"code": input}
	}
	if m[1] != "exec_command" {
		return m[1], map[string]any{"code": input}
	}
	var cmds []string
	for rest := input; ; {
		loc := codexCmdRE.FindStringIndex(rest)
		if loc == nil {
			break
		}
		s, n, ok := jsString(rest[loc[1]-1:])
		if !ok {
			break
		}
		cmds = append(cmds, s)
		rest = rest[loc[1]-1+n:]
	}
	if len(cmds) == 0 {
		return "exec", map[string]any{"code": input}
	}
	return "Bash", map[string]any{"command": strings.Join(cmds, "\n")}
}

// jsString decodes the JavaScript string literal at the start of s (quoted
// with ", ' or `) and returns its value and length. ok is false when the
// literal is unterminated.
func jsString(s string) (val string, n int, ok bool) {
	if s == "" {
		return "", 0, false
	}
	q := s[0]
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		c := s[i]
		switch {
		case c == q:
			return b.String(), i + 1, true
		case c != '\\':
			b.WriteByte(c)
		case i+1 >= len(s):
			return "", 0, false
		default:
			i++
			switch e := s[i]; e {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case '0':
				b.WriteByte(0)
			case 'u':
				if r, size := jsHex(s[i+1:], 4); size > 0 {
					b.WriteRune(r)
					i += size
				}
			case 'x':
				if r, size := jsHex(s[i+1:], 2); size > 0 {
					b.WriteRune(r)
					i += size
				}
			case '\n':
				// line continuation
			default:
				b.WriteByte(e)
			}
		}
	}
	return "", 0, false
}

// jsHex parses exactly digits hex digits at the start of s, returning the
// rune and the digit count (0 when s does not start with that many).
func jsHex(s string, digits int) (rune, int) {
	if len(s) < digits {
		return 0, 0
	}
	v, err := strconv.ParseUint(s[:digits], 16, 32)
	if err != nil || !utf8.ValidRune(rune(v)) {
		return 0, 0
	}
	return rune(v), digits
}

// codexToolResult unwraps a code-mode exec result. Codex prints
// "Script completed\nWall time 0.5 seconds\nOutput:\n" followed by the tool's
// own JSON ({"chunk_id", "exit_code", "output": "..."}); the shell output and
// exit code are what a reader wants. A script that failed (for instance one
// a PreToolUse hook blocked), an interrupted call and a non-zero exit are
// errors. Anything else is returned as is.
func codexToolResult(text string) (content string, failed bool) {
	failed = strings.HasPrefix(text, "Script failed") || strings.HasPrefix(text, "aborted by user")
	_, tail, ok := strings.Cut(text, "Output:\n")
	if !ok || failed {
		return text, failed
	}
	var res struct {
		Output   *string  `json:"output"`
		ExitCode *float64 `json:"exit_code"`
	}
	if json.Unmarshal([]byte(tail), &res) != nil || res.Output == nil {
		return text, false
	}
	return *res.Output, res.ExitCode != nil && *res.ExitCode != 0
}
