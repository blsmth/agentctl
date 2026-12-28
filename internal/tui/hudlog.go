package tui

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/blsmth/agentctl/internal/logstream"
	"github.com/blsmth/agentctl/internal/paths"
	"github.com/blsmth/agentctl/internal/sessionlog"
	"github.com/blsmth/agentctl/internal/theme"
	"github.com/blsmth/agentctl/internal/transcript"
)

// LogEntry is a single formatted entry shown in the HUD log stream.
type LogEntry struct {
	Timestamp time.Time
	Kind      string         // "tool_call", "text", "user", "message", "system"
	Direction string         // message entries: "out" (SendMessage) or "in"
	Peer      string         // message entries: recipient or sender, sanitized
	Dim       bool           // message entries: notices and idle subscriptions render muted
	Summary   string         // One-line formatted summary
	FullInput map[string]any // Raw tool input (nil for non-tool entries)
	FullText  string         // Full text content (for text/user entries, untruncated)
	ToolName  string         // e.g. "Bash", "Edit", "Read" (empty for non-tool entries)
	ToolUseID string         // tool_use id, used to pair the later tool_result
	HasResult bool           // a tool_result has been paired to this call
	Output    string         // sanitized, capped tool output (valid when HasResult)
	IsError   bool           // the tool_result was flagged is_error
	Style     lipgloss.Style
}

// hudLogStyles holds the lipgloss styles used to render log entries.
var (
	hudToolStyle lipgloss.Style
	hudTextStyle lipgloss.Style
	hudUserStyle lipgloss.Style
	hudTimeStyle lipgloss.Style
)

// TailResult holds all data returned by a single TailLog call.
type TailResult struct {
	Entries           []LogEntry
	NewOffset         int64
	InputTokens       int
	OutputTokens      int
	CacheReadTokens   int
	CacheCreateTokens int
	Turns             int
	Model             string
	// Results holds tool results whose tool_use was not in this read (it was
	// returned by an earlier call). Apply them with ApplyToolResults.
	Results []ToolResult
}

// TailLog reads new JSONL entries from the given file starting at fromOffset.
// Returns a TailResult with parsed entries, new file offset, token counts,
// cache token counts, turn count (one per assistant JSONL entry), model name,
// and any scan error.
func TailLog(logPath string, fromOffset int64) (TailResult, error) {
	var result TailResult
	result.NewOffset = fromOffset
	// Index of tool_use id -> position in result.Entries, for pairing results
	// that arrive in the same read as their call.
	pending := map[string]int{}

	f, err := os.Open(logPath)
	if err != nil {
		return result, err
	}
	defer f.Close()

	// File-shrink detection: if the file is smaller than the last-known
	// offset (rotation or /clear-style truncation), reset to the start of
	// the new file instead of seeking past EOF (which is legal in Go and
	// would silently yield zero lines forever).
	if info, statErr := f.Stat(); statErr == nil && fromOffset > info.Size() {
		fromOffset = 0
	}
	result.NewOffset = fromOffset

	// Seek to last known position.
	if fromOffset > 0 {
		if _, seekErr := f.Seek(fromOffset, 0); seekErr != nil {
			return result, seekErr
		}
	}

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 1024*1024), 10*1024*1024)

	currentOffset := fromOffset
	for scanner.Scan() {
		line := scanner.Bytes()
		currentOffset += int64(len(line)) + 1 // +1 for newline

		var raw map[string]any
		if err := json.Unmarshal(line, &raw); err != nil {
			continue
		}
		raw = transcript.Normalize(raw)

		entryType, _ := raw["type"].(string)
		ts := parseHudTimestamp(raw)

		switch entryType {
		case "assistant":
			msg, _ := raw["message"].(map[string]any)
			if msg == nil {
				continue
			}

			// Each assistant JSONL entry is one turn.
			if noTurn, _ := raw[transcript.NoTurnKey].(bool); !noTurn {
				result.Turns++
			}

			// Extract model name (keep latest).
			if m, ok := msg["model"].(string); ok && m != "" {
				result.Model = m
			}

			// Extract token usage.
			if usage, ok := msg["usage"].(map[string]any); ok {
				inp := logstream.JSONFloat(usage, "input_tokens")
				cacheCreate := logstream.JSONFloat(usage, "cache_creation_input_tokens")
				cacheRead := logstream.JSONFloat(usage, "cache_read_input_tokens")
				out := logstream.JSONFloat(usage, "output_tokens")
				result.InputTokens += int(inp + cacheCreate + cacheRead)
				result.OutputTokens += int(out)
				result.CacheReadTokens += int(cacheRead)
				result.CacheCreateTokens += int(cacheCreate)
			}

			content, _ := msg["content"].([]any)
			for _, block := range content {
				b, ok := block.(map[string]any)
				if !ok {
					continue
				}
				switch b["type"] {
				case "tool_use":
					name, _ := b["name"].(string)
					input, _ := b["input"].(map[string]any)
					if name == "SendMessage" {
						id, _ := b["id"].(string)
						if e, ok := outgoingMessage(ts, id, input); ok {
							if id != "" {
								pending[id] = len(result.Entries)
							}
							result.Entries = append(result.Entries, e)
							continue
						}
					}
					detail := extractHudToolDetail(name, input)
					summary := "▶ " + name
					if detail != "" {
						summary += "  " + detail
					}
					id, _ := b["id"].(string)
					if id != "" {
						pending[id] = len(result.Entries)
					}
					result.Entries = append(result.Entries, LogEntry{
						Timestamp: ts,
						Kind:      "tool_call",
						Summary:   summary,
						FullInput: input,
						ToolName:  name,
						ToolUseID: id,
						Style:     hudToolStyle,
					})
				case "text":
					text, _ := b["text"].(string)
					// Transcript text is untrusted too: strip escapes and
					// control characters before it reaches either render mode.
					text = sanitizeToolOutput(text)
					if text == "" {
						continue
					}
					preview := strings.ReplaceAll(text, "\n", " ")
					if len(preview) > 80 {
						preview = preview[:80] + "…"
					}
					result.Entries = append(result.Entries, LogEntry{
						Timestamp: ts,
						Kind:      "text",
						Summary:   "💬 \"" + preview + "\"",
						FullText:  text,
						Style:     hudTextStyle,
					})
				}
			}

		case "user":
			msg, _ := raw["message"].(map[string]any)
			if msg == nil {
				continue
			}
			// Content is a plain string for typed prompts and injected
			// notices, a block array otherwise.
			content, _ := msg["content"].([]any)
			if s, ok := msg["content"].(string); ok {
				content = []any{map[string]any{"type": "text", "text": s}}
			}
			meta, _ := raw["isMeta"].(bool)
			compact, _ := raw["isCompactSummary"].(bool)
			for _, block := range content {
				b, ok := block.(map[string]any)
				if !ok {
					continue
				}
				if b["type"] == "tool_result" {
					tr := parseToolResult(b)
					if tr.ToolUseID == "" {
						continue
					}
					if idx, ok := pending[tr.ToolUseID]; ok {
						result.Entries[idx].applyResult(tr)
						delete(pending, tr.ToolUseID)
					} else {
						result.Results = append(result.Results, tr)
					}
					continue
				}
				if b["type"] == "text" {
					rawText, _ := b["text"].(string)
					if compact {
						continue
					}
					if msgs, ok := incomingMessages(ts, rawText); ok {
						result.Entries = append(result.Entries, msgs...)
						continue
					}
					if meta || compact || isSystemUserText(rawText) {
						// Other system-injected turns are not human input.
						continue
					}
					// Transcript text is untrusted too: strip escapes and
					// control characters before it reaches either render mode.
					text := sanitizeToolOutput(rawText)
					if text == "" {
						continue
					}
					preview := strings.ReplaceAll(text, "\n", " ")
					if len(preview) > 80 {
						preview = preview[:80] + "…"
					}
					result.Entries = append(result.Entries, LogEntry{
						Timestamp: ts,
						Kind:      "user",
						Summary:   "👤 \"" + preview + "\"",
						FullText:  text,
						Style:     hudUserStyle,
					})
				}
			}
		}
	}

	result.NewOffset = currentOffset
	return result, scanner.Err()
}

// parseHudTimestamp extracts the timestamp field from a JSONL entry.
func parseHudTimestamp(entry map[string]any) time.Time {
	if ts, ok := entry["timestamp"].(string); ok {
		t, err := time.Parse(time.RFC3339Nano, ts)
		if err == nil {
			return t
		}
	}
	return time.Now()
}

// extractHudToolDetail pulls the most useful display detail from a tool call.
func extractHudToolDetail(toolName string, input map[string]any) string {
	if input == nil {
		return ""
	}
	switch toolName {
	case "Bash":
		if cmd, ok := input["command"].(string); ok {
			// Strip newlines, trim.
			cmd = strings.ReplaceAll(cmd, "\n", " ")
			cmd = strings.TrimSpace(cmd)
			if len(cmd) > 60 {
				cmd = cmd[:60] + "…"
			}
			return cmd
		}
		if desc, ok := input["description"].(string); ok {
			return desc
		}
	case "Read", "Write", "Edit":
		if fp, ok := input["file_path"].(string); ok {
			return abbreviateHudPath(fp)
		}
	case "Glob":
		if p, ok := input["pattern"].(string); ok {
			return p
		}
	case "Grep":
		if p, ok := input["pattern"].(string); ok {
			return p
		}
	case "Agent":
		if desc, ok := input["description"].(string); ok {
			if len(desc) > 60 {
				desc = desc[:60] + "…"
			}
			return desc
		}
	}
	return ""
}

// abbreviateHudPath replaces the home directory prefix with ~.
func abbreviateHudPath(p string) string {
	home, _ := os.UserHomeDir()
	if home != "" && strings.HasPrefix(p, home) {
		p = "~" + p[len(home):]
	}
	return p
}

// ── Agentctl Runtime Log (Logs tab) ─────────────────────────────────────────

var (
	hudRuntimeDefaultStyle lipgloss.Style
	hudLogDimStyle         lipgloss.Style
	hudLogCompStyle        lipgloss.Style
	hudLogErrStyle         lipgloss.Style
	hudLogWarnStyle        lipgloss.Style
	hudLogInfoStyle        lipgloss.Style
)

// initHudlogStyles initialises HUD log styles from the active theme.
func initHudlogStyles() {
	t := theme.Current()
	hudToolStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(t.Blue))
	hudTextStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(t.Green))
	hudUserStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(t.Yellow))
	hudTimeStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(t.Subtle))

	initHudTerminalStyles()
	initHudMsgStyles()

	hudLogDimStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(t.Muted))
	hudLogCompStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(t.Accent))
	hudLogErrStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color(t.Red))
	hudLogWarnStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(t.Yellow))
	hudLogInfoStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(t.Blue))
	hudRuntimeDefaultStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(t.Text))
}

// agentctlLogPath returns the path to the agentctl runtime log file.
// Uses the paths package to resolve .agentctl/logs/agentctl.log.
func agentctlLogPath() (string, error) {
	logDir := paths.LogDir()
	if logDir == "" {
		return "", fmt.Errorf("paths not initialized")
	}
	return filepath.Join(logDir, "agentctl.log"), nil
}

// TailAgentctlLog reads new plain-text lines from the agentctl runtime log
// starting at fromOffset. The caller provides the logPath (either a
// session-specific path or the global agentctl.log fallback).
// Returns sanitized raw lines (parse them with appendLogRecs), the new
// offset, and any error.
func TailAgentctlLog(logPath string, fromOffset int64) ([]string, int64, error) {
	f, err := os.Open(logPath)
	if err != nil {
		return nil, fromOffset, err
	}
	defer f.Close()

	// File-shrink detection: rotation (e.g. lumberjack) or a /clear-style
	// truncation replaces the file with a smaller one. Seeking past EOF is
	// legal in Go and returns no error, so without this check the scanner
	// would silently read zero lines forever and the offset would never
	// self-heal. Reset to the start of the new file instead.
	if info, statErr := f.Stat(); statErr == nil && fromOffset > info.Size() {
		fromOffset = 0
	}

	if fromOffset > 0 {
		if _, seekErr := f.Seek(fromOffset, 0); seekErr != nil {
			return nil, fromOffset, seekErr
		}
	}

	var lines []string
	currentOffset := fromOffset
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 512*1024), 4*1024*1024)

	for scanner.Scan() {
		text := scanner.Text()
		currentOffset += int64(len(scanner.Bytes())) + 1 // +1 for newline

		lines = append(lines, sanitizeToolOutput(text))
	}

	return lines, currentOffset, scanner.Err()
}

// ── Tool results ────────────────────────────────────────────────────────────

// maxToolOutputBytes caps the output stored per entry to bound memory.
const maxToolOutputBytes = sessionlog.MaxOutputBytes

// ToolResult is a parsed tool_result block awaiting pairing with its call.
type ToolResult struct {
	ToolUseID string
	Output    string
	IsError   bool
}

func (e *LogEntry) applyResult(tr ToolResult) {
	e.HasResult = true
	e.Output = tr.Output
	e.IsError = tr.IsError
	if e.Kind == "message" && tr.IsError && !strings.HasSuffix(e.Summary, " ✗") {
		// A failed SendMessage (no such session...) must show on the row.
		e.Summary += " ✗"
	}
}

// ApplyToolResults pairs results returned by TailLog with calls already in
// entries (searching newest first). Results with no matching call (evicted
// from the ring buffer, or from before the tail started) are dropped.
// It reports whether any entry changed.
func ApplyToolResults(entries []LogEntry, results []ToolResult) bool {
	changed := false
	for _, tr := range results {
		for i := len(entries) - 1; i >= 0; i-- {
			if entries[i].ToolUseID == tr.ToolUseID && (entries[i].Kind == "tool_call" || entries[i].Kind == "message") {
				entries[i].applyResult(tr)
				changed = true
				break
			}
		}
	}
	return changed
}

// parseToolResult extracts the id, text and error flag from a tool_result
// block (see sessionlog.ParseToolResult).
func parseToolResult(b map[string]any) ToolResult {
	r := sessionlog.ParseToolResult(b)
	return ToolResult{ToolUseID: r.ToolUseID, Output: r.Output, IsError: r.IsError}
}

// sanitizeToolOutput strips escapes and control characters and caps the size
// (see sessionlog.Sanitize).
func sanitizeToolOutput(s string) string { return sessionlog.Sanitize(s) }
