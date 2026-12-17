package hooks

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/blsmth/agentctl/internal/audit"
	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/paths"
	"github.com/blsmth/agentctl/internal/toolinput"
	"github.com/blsmth/agentctl/internal/windowstate"
	"github.com/blsmth/agentctl/internal/winname"
)

// maxToolDetailLen caps toolinput.Summarize's output for the pending-tool
// notification banner. Separate from truncateSummary's 160-char cap (which
// serves the audit table) -- this feeds a one-line notification banner,
// which wants to stay shorter.
const maxToolDetailLen = 120

// PreTool is called by Claude Code's PreToolUse hook (matcher: *).
// It sets @agentctl_state=working on the agent's tmux window so the monitor
// immediately shows the spinner. This fires before every tool use.
func PreTool() {
	if !guardAgentctl() {
		return
	}

	var input struct {
		ToolName  string          `json:"tool_name"`
		ToolInput json.RawMessage `json:"tool_input"`
		Cwd       string          `json:"cwd"`
	}
	decodeInput(&input) // non-fatal: ignore return value

	// Remote-host controller credentials are not readable by agents at all
	// (Read, Grep, Glob); writing them is serveEditTarget below.
	if p := secretReadTarget(input.ToolName, input.ToolInput, input.Cwd); p != "" {
		denyFileEdit(input.ToolName, p, "remote-host credential read", secretReadDenyReason(p), input.ToolInput)
		return
	}
	// The Edit/Write side door around cron approval (see checkCronTamper for
	// the Bash one). This is the only PreToolUse registration that sees
	// file-editing tools.
	if p := cronEditTarget(input.ToolName, input.ToolInput); p != "" {
		denyFileEdit(input.ToolName, p, "cron schedule or state", cronEditDenyReason(p), input.ToolInput)
		return
	}
	// And for writing the artifact store (checkArtifactsTamper is the Bash
	// side): `agentctl artifact` is its only writer.
	if p := artifactsEditTarget(input.ToolName, input.ToolInput); p != "" {
		denyFileEdit(input.ToolName, p, "artifact store", artifactsEditDenyReason(p), input.ToolInput)
		return
	}
	// And for rewriting a prompt template (checkTemplateTamper is the Bash
	// side).
	if p := templateEditTarget(input.ToolName, input.ToolInput); p != "" {
		denyFileEdit(input.ToolName, p, "prompt template", templateEditDenyReason(p), input.ToolInput)
		return
	}
	// And for forging a dispatch approval marker (checkApprovalTamper is the
	// Bash side).
	if p := approvalEditTarget(input.ToolName, input.ToolInput); p != "" {
		denyFileEdit(input.ToolName, p, "dispatch approval record", approvalEditDenyReason(p), input.ToolInput)
		return
	}
	// And for serve's state, the phone-off switch among it (checkServeTamper
	// is the Bash side).
	if p := serveEditTarget(input.ToolName, input.ToolInput); p != "" {
		denyFileEdit(input.ToolName, p, "agentctl serve state", serveEditDenyReason(p), input.ToolInput)
		return
	}
	// And for the agent history stores (checkHistoryTamper is the Bash side).
	if p := historyEditTarget(input.ToolName, input.ToolInput); p != "" {
		denyFileEdit(input.ToolName, p, "agent history store", historyEditDenyReason(p), input.ToolInput)
		return
	}
	// The same for loosening dispatch_approval or dispatch_approval_projects
	// in the global config (see checkConfigTamper for the Bash side).
	if p := globalConfigEditTarget(input.ToolName, input.ToolInput); p != "" {
		denyFileEdit(input.ToolName, p, "dispatch_approval change in", configTamperReason, input.ToolInput)
		return
	}

	windowID := resolveHookWindowID()
	if windowID == "" {
		logging.Log("hook-pre-tool: cannot determine window ID, skipping")
		return
	}

	agentName := os.Getenv("AGENTCTL_AGENT_NAME")
	// One INFO line per call, written when the handler returns so it carries
	// the state change (if any) and the total duration.
	t0 := time.Now()
	var change string
	defer func() { logToolHook("pre-tool", input.ToolName, windowID, agentName, change, time.Since(t0)) }()

	detail := toolinput.Summarize(input.ToolName, input.ToolInput, maxToolDetailLen)
	pendingAt := time.Now()

	// Write state (plus the pending-tool fields the Notification hook reads
	// to describe a permission prompt) in one Update -- visual updates
	// (window renaming, tab style) are owned by the Bubble Tea monitor view.
	if err := winname.Update(windowID, func(ws *windowstate.WindowState) {
		change = stateChange(ws.State, "working")
		ws.State = "working"
		ws.PendingTool = input.ToolName
		ws.PendingToolDetail = detail
		ws.PendingToolAt = pendingAt
	}); err != nil {
		logUpdateErr("hook-pre-tool", err)
	}

	// Auto-accept is now handled via broad permission allows in --settings
	// (see dispatch.WriteAgentSettings). Returning hookSpecificOutput JSON
	// here caused "hook error" on every tool call because Claude Code v2.1.86
	// fails Zod schema validation on the output before checking permissionDecision.

	// Fire user lifecycle hooks (async, non-blocking).
	runUserHooks("pre_tool", map[string]string{
		"AGENTCTL_AGENT_NAME": agentName,
		"AGENTCTL_WINDOW_ID":  windowID,
		"AGENTCTL_TOOL_NAME":  input.ToolName,
	})
}

// PostTool is called by Claude Code's PostToolUse hook (matcher: *).
// It confirms Claude is actively working by refreshing @agentctl_last_tool_time.
// The monitor uses this timestamp to detect stuck states: if working/blocked but
// no tool completed in the last 5s, override to idle.
func PostTool() {
	if !guardAgentctl() {
		return
	}

	// Fields beyond ToolName are verified against a real captured PostToolUse
	// payload (captured from a live PostToolUse hook): session_id, transcript_path,
	// cwd, and permission_mode are documented common fields on every hook
	// (docs/claude-code-hooks.md); tool_input, tool_response, tool_use_id, and
	// duration_ms are PostToolUse-specific and confirmed present.
	var input struct {
		ToolName       string          `json:"tool_name"`
		ToolInput      json.RawMessage `json:"tool_input"`
		ToolResponse   json.RawMessage `json:"tool_response"`
		ToolUseID      string          `json:"tool_use_id"`
		SessionID      string          `json:"session_id"`
		TranscriptPath string          `json:"transcript_path"`
		PromptID       string          `json:"prompt_id"`
		PermissionMode string          `json:"permission_mode"`
		Cwd            string          `json:"cwd"`
		DurationMS     int64           `json:"duration_ms"`
	}
	decodeInput(&input) // non-fatal: ignore return value

	windowID := resolveHookWindowID()
	if windowID == "" {
		logging.Log("hook-post-tool: cannot determine window ID, skipping")
		return
	}

	agentName := os.Getenv("AGENTCTL_AGENT_NAME")
	t0 := time.Now()
	var change string
	defer func() { logToolHook("post-tool", input.ToolName, windowID, agentName, change, time.Since(t0)) }()

	nowUnix := time.Now().Unix()
	lastToolDetail := toolinput.Summarize(input.ToolName, input.ToolInput, maxToolDetailLen)
	if err := winname.Update(windowID, func(w *windowstate.WindowState) {
		change = stateChange(w.State, "working")
		w.State = "working"
		w.LastToolTime = nowUnix
		w.LastToolDetail = lastToolDetail
		w.ToolFailures = 0
		clearPendingToolIfMatch(w, input.ToolName)
	}); err != nil {
		logUpdateErr("hook-post-tool", err)
	}

	appendAuditRecord(audit.Record{
		Event:          audit.EventTool,
		Tool:           input.ToolName,
		ToolUseID:      input.ToolUseID,
		Session:        input.SessionID,
		PromptID:       input.PromptID,
		Transcript:     input.TranscriptPath,
		Agent:          agentName,
		Instance:       os.Getenv("AGENTCTL_INSTANCE_NAME"),
		Window:         windowID,
		Cwd:            input.Cwd,
		PermissionMode: input.PermissionMode,
		DurationMS:     input.DurationMS,
		OK:             true,
		Summary:        summarizeToolResult(input.ToolName, input.ToolResponse, ""),
		Input:          input.ToolInput,
		Result:         input.ToolResponse,
	})

	if input.ToolName == "SendMessage" {
		recordVerdict(input.ToolInput, windowID, input.SessionID, agentName)
	}

	// Fire user lifecycle hooks (async, non-blocking).
	runUserHooks("post_tool", map[string]string{
		"AGENTCTL_AGENT_NAME": agentName,
		"AGENTCTL_WINDOW_ID":  windowID,
		"AGENTCTL_TOOL_NAME":  input.ToolName,
	})
}

// PostToolFailure is called by Claude Code's PostToolUseFailure hook (matcher: *).
// Logs tool failures, records the last error, and sets idle state on user interrupt.
func PostToolFailure() {
	if !guardAgentctl() {
		return
	}

	// tool_name, error, and is_interrupt are the documented/verified
	// PostToolUseFailure-specific fields (docs/claude-code-hooks.md).
	// session_id, transcript_path, cwd, and permission_mode are the common
	// fields present on every hook payload. tool_response, exit_code, and
	// duration_ms are claimed by some docs but UNVERIFIED against a real
	// failure payload on this hook -- they are deliberately not decoded here
	// until confirmed; see the spec for this increment.
	var input struct {
		ToolName       string `json:"tool_name"`
		Error          string `json:"error"`
		IsInterrupt    bool   `json:"is_interrupt"`
		SessionID      string `json:"session_id"`
		TranscriptPath string `json:"transcript_path"`
		Cwd            string `json:"cwd"`
		PermissionMode string `json:"permission_mode"`
	}
	decodeInput(&input) // non-fatal: ignore return value

	windowID := resolveHookWindowID()
	if windowID == "" {
		logging.Log("hook-post-tool-failure: cannot determine window ID, skipping")
		return
	}

	agentName := os.Getenv("AGENTCTL_AGENT_NAME")

	// Record last error for diagnostics.
	errSummary := fmt.Sprintf("%s: %s", input.ToolName, input.Error)
	if len(errSummary) > 120 {
		errSummary = errSummary[:120]
	}

	if input.IsInterrupt {
		// User interrupted the tool -- agent is no longer working.
		if err := winname.Update(windowID, func(ws *windowstate.WindowState) {
			ws.LastError = errSummary
			ws.State = "idle"
			// The human stopped it: not a failure streak.
			ws.ToolFailures = 0
			clearPendingToolIfMatch(ws, input.ToolName)
		}); err != nil {
			logUpdateErr("hook-post-tool-failure", err)
		}
		logging.Log("hook-post-tool-failure: interrupt, set state=idle window=%s agent=%s tool=%s", windowID, agentName, input.ToolName)
	} else {
		if err := windowstate.Update(windowID, func(ws *windowstate.WindowState) {
			ws.LastError = errSummary
			// Counted toward an "errors" attention at the turn end.
			ws.ToolFailures++
			clearPendingToolIfMatch(ws, input.ToolName)
		}); err != nil {
			logUpdateErr("hook-post-tool-failure", err)
		}
		logging.Log("hook-post-tool-failure: tool failure window=%s agent=%s tool=%s error=%s", windowID, agentName, input.ToolName, input.Error)
	}

	appendAuditRecord(audit.Record{
		Event:          audit.EventToolFailure,
		Tool:           input.ToolName,
		Session:        input.SessionID,
		Transcript:     input.TranscriptPath,
		Agent:          agentName,
		Instance:       os.Getenv("AGENTCTL_INSTANCE_NAME"),
		Window:         windowID,
		Cwd:            input.Cwd,
		PermissionMode: input.PermissionMode,
		OK:             false,
		Error:          input.Error,
		Summary:        errSummary,
	})
}

// stateChange renders a windowstate transition as "from->to", or "" when the
// state is unchanged (the common case on a tool call in a working window).
func stateChange(from, to string) string {
	if from == to {
		return ""
	}
	if from == "" {
		from = "none"
	}
	return from + "->" + to
}

// logToolHook writes the single INFO line for a pre/post-tool hook call. The
// state field appears only when the hook changed the window's state.
func logToolHook(hook, tool, windowID, agent, change string, d time.Duration) {
	state := ""
	if change != "" {
		state = " state=" + change
	}
	logging.Log("hook/%s: tool=%s window=%s agent=%s%s Δ%s", hook, tool, windowID, agent, state, d.Round(100*time.Microsecond))
}

// clearPendingToolIfMatch clears ws's pending-tool fields when they belong
// to toolName -- the tool call that is completing (PostTool/PostToolFailure).
// Claude Code issues parallel tool calls, so several PreToolUse events can
// land before the first PostToolUse; an unconditional clear here would erase
// a newer pending tool that is still in flight, so this only fires on a name
// match.
func clearPendingToolIfMatch(ws *windowstate.WindowState, toolName string) {
	if ws.PendingTool != toolName {
		return
	}
	ws.PendingTool = ""
	ws.PendingToolDetail = ""
	ws.PendingToolAt = time.Time{}
}

// appendAuditRecord fills in the User and project-attribution fields and
// appends rec to the audit trail. It is best-effort: an audit failure must
// never block or fail a tool call, so errors are logged and swallowed.
func appendAuditRecord(rec audit.Record) {
	rec.User = os.Getenv("USER")
	rec.Project, rec.RepoRoot = auditProjectAttribution()
	if err := audit.Append(rec); err != nil {
		logging.Log("hook: audit.Append error: %v", err)
	}
}

// auditProjectAttribution resolves the audit trail's Project/RepoRoot fields
// from paths.DirName()/paths.ProjectDir(), NOT from any per-record cwd. For a
// worktree dispatch, paths.RuntimeDir() already resolves to the PARENT
// project's .agentctl (see paths.ownsDir), so ProjectDir() yields the true
// project root while a cwd-derived value would report the worktree
// (<repo>/.worktrees/<slug>) -- exactly the case attribution matters most
// for. Both return "" when paths was never initialized; that is a real,
// distinct condition (see audit.Record.Project's doc comment), not something
// to paper over with a placeholder.
//
// Split out from appendAuditRecord so the uninitialized-paths case is
// unit-testable independent of whether audit.Append happens to succeed.
func auditProjectAttribution() (project, repoRoot string) {
	return paths.DirName(), paths.ProjectDir()
}

// summarizeToolResult builds a short, human-scannable one-line description
// of a tool result for the audit table view. It never returns an empty
// string.
func summarizeToolResult(toolName string, resp json.RawMessage, errMsg string) string {
	if errMsg != "" {
		return truncateSummary(errMsg)
	}
	if len(resp) > 0 {
		var probe struct {
			Stdout string `json:"stdout"`
			Stderr string `json:"stderr"`
		}
		if json.Unmarshal(resp, &probe) == nil {
			text := probe.Stdout
			if text == "" {
				text = probe.Stderr
			}
			if line := firstLine(text); line != "" {
				return truncateSummary(line)
			}
		}
	}
	return toolName + " completed"
}

// firstLine returns the first non-empty trimmed line of s.
func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}

// truncateSummary caps a summary string to a table-friendly length.
func truncateSummary(s string) string {
	const limit = 160
	if len(s) > limit {
		return s[:limit]
	}
	return s
}
