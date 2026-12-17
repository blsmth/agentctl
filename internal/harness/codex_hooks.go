package harness

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// DecodeHook maps a Codex hook payload onto the canonical (Claude Code)
// shape. Codex's payloads are Claude-shaped already (session_id, cwd,
// transcript_path, tool_name, tool_input, ...), so every field is kept and
// only three things are rewritten:
//
//   - hook-notify (registered for PermissionRequest): Codex is showing its
//     approval prompt, which is Claude Code's permission_prompt
//     notification. The message is the request's description, else its
//     command.
//   - hook-post-tool: tool_response is a plain string in Codex; it goes
//     under "stdout" for Bash and "output" otherwise, as Claude Code's does.
//   - hook-session-end: Codex reports every end as "other", which never
//     closes the window (the pane's exit does, through reconcile).
//
// Unknown events and fields decode without error.
func (codexHarness) DecodeHook(hook string, raw []byte) (Event, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return Event{}, nil
	}
	m := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return Event{}, fmt.Errorf("codex %s payload: %w", hook, err)
	}
	str := func(k string) string {
		var s string
		_ = json.Unmarshal(m[k], &s)
		return s
	}
	set := func(k string, v any) {
		if b, err := json.Marshal(v); err == nil {
			m[k] = b
		}
	}
	switch hook {
	case "hook-notify":
		var in struct {
			Command     string `json:"command"`
			Description string `json:"description"`
		}
		_ = json.Unmarshal(m["tool_input"], &in)
		msg := in.Description
		if msg == "" {
			msg = in.Command
		}
		set("notification_type", "permission_prompt")
		set("message", msg)
	case "hook-post-tool":
		var s string
		if json.Unmarshal(m["tool_response"], &s) == nil {
			key := "output"
			if str("tool_name") == "Bash" {
				key = "stdout"
			}
			set("tool_response", map[string]string{key: s})
		}
	}
	canon, err := json.Marshal(m)
	if err != nil {
		return Event{}, fmt.Errorf("codex %s payload: %w", hook, err)
	}
	var ev Event
	if err := json.Unmarshal(canon, &ev); err != nil {
		// A field of an unexpected type (stop_hook_active as a string,
		// say) must not lose the payload: the handlers decode Raw
		// themselves.
		ev = Event{SessionID: str("session_id"), Cwd: str("cwd"), TranscriptPath: str("transcript_path"), ToolName: str("tool_name")}
	}
	ev.Raw = canon
	return ev, nil
}

// EncodeDecision renders Codex's hook output. An allow is no output at all:
// Codex then applies its own approval policy, and an explicit allow would
// be indistinguishable from it. A deny is hookSpecificOutput with
// permissionDecision "deny" (the handler also exits 2 with the reason on
// stderr, which Codex honours too). There is no "ask": Codex 0.178 treats
// it as unsupported and runs the tool, so agentctl resolves every ask in
// its own popup before answering.
func (codexHarness) EncodeDecision(d Decision) []byte {
	switch d.Kind {
	case Deny:
		ev := d.HookEvent
		if ev == "" {
			ev = "PreToolUse"
		}
		return marshalLine(map[string]any{
			"hookSpecificOutput": map[string]string{
				"hookEventName":            ev,
				"permissionDecision":       "deny",
				"permissionDecisionReason": d.Reason,
			},
		})
	case Context:
		return marshalLine(map[string]any{
			"hookSpecificOutput": map[string]string{
				"hookEventName":     d.HookEvent,
				"additionalContext": d.Text,
			},
		})
	case SessionContext:
		return marshalLine(map[string]any{
			"hookSpecificOutput": map[string]string{
				"hookEventName":     "SessionStart",
				"additionalContext": d.Text,
			},
		})
	}
	return nil
}
