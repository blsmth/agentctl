package tui

import (
	"regexp"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/blsmth/agentctl/internal/nick"
	"github.com/blsmth/agentctl/internal/theme"
)

// Message entries (LogEntry.Kind == "message") are the inter-agent messages in
// a transcript: an outgoing SendMessage tool call, and an incoming user turn
// that carries a cross-session message, a cross-session notice or an
// `[agentctl]` notice typed into the window. All text is untrusted and goes
// through sanitizeToolOutput.

const (
	msgOut = "out"
	msgIn  = "in"

	msgPreviewRunes = 80
	msgNameRunes    = 60

	crossOpen  = "<cross-session-message"
	crossClose = "</cross-session-message>"
)

var (
	hudMsgOutStyle lipgloss.Style
	hudMsgInStyle  lipgloss.Style
)

func initHudMsgStyles() {
	t := theme.Current()
	hudMsgOutStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(t.Accent))
	hudMsgInStyle = lipgloss.NewStyle().Foreground(lipgloss.Color(t.Sky))
}

var xmlAttrRe = regexp.MustCompile(`([A-Za-z_][\w-]*)="([^"]*)"`)

// cleanName sanitizes an untrusted peer name to one short line.
func cleanName(s string) string {
	s = oneLine(sanitizeToolOutput(s))
	return truncRunes(s, msgNameRunes)
}

// peerLabel is how a stream row names a peer session: its nick when the name
// ends in one ("brandon-agentctl-265-proud-raven" reads "proud-raven"), else
// the name as sent. Only the stream summary shortens; the expanded message
// and LogEntry.Peer keep the full name.
func peerLabel(name string) string {
	if n := nick.Derive(name); n != "" {
		return n
	}
	return name
}

// truncRunes cuts s to at most n runes, adding … when it cut.
func truncRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// firstLine returns the first non-blank line of s, cut for the stream row.
func msgFirstLine(s string) string {
	for l := range strings.SplitSeq(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return truncRunes(oneLine(l), msgPreviewRunes)
		}
	}
	return ""
}

// outgoingMessage turns a SendMessage tool call into a message entry. ok is
// false when the input has no recipient and no text (fall back to a tool line).
func outgoingMessage(ts time.Time, id string, input map[string]any) (LogEntry, bool) {
	to, _ := input["to"].(string)
	msg, _ := input["message"].(string)
	summary, _ := input["summary"].(string)
	to = cleanName(to)
	msg = sanitizeToolOutput(msg)
	if to == "" && strings.TrimSpace(msg) == "" {
		return LogEntry{}, false
	}
	if to == "" {
		to = "?"
	}
	notify, _ := input["notify_when_idle"].(bool)

	e := LogEntry{
		Timestamp: ts,
		Kind:      "message",
		Direction: msgOut,
		Peer:      to,
		ToolName:  "SendMessage",
		ToolUseID: id,
		Style:     hudMsgOutStyle,
	}
	text := msgFirstLine(sanitizeToolOutput(summary))
	if text == "" {
		text = msgFirstLine(msg)
	}
	if strings.TrimSpace(msg) == "" && notify {
		// Bare idle subscription: one short dim line.
		e.Dim = true
		e.Style = hudDimStyle
		e.FullText = "(notify when idle)"
		e.Summary = "→ " + peerLabel(to) + "  (notify when idle)"
		return e, true
	}
	if text == "" {
		text = "(empty)"
	}
	e.FullText = strings.TrimSpace(msg)
	e.Summary = "→ " + peerLabel(to) + "  " + text
	return e, true
}

// incomingMessages parses a user-turn text into message entries. ok is false
// when it is not an inter-agent message (a human prompt, or a malformed
// wrapper), so the caller renders it as before.
func incomingMessages(ts time.Time, text string) ([]LogEntry, bool) {
	trimmed := strings.TrimSpace(text)
	switch {
	case strings.Contains(trimmed, crossOpen):
		return parseCrossSession(ts, trimmed)
	case strings.HasPrefix(trimmed, "[Cross-session "):
		return parseCrossNotice(ts, trimmed)
	case strings.HasPrefix(trimmed, "[agentctl] "):
		body := sanitizeToolOutput(strings.TrimPrefix(trimmed, "[agentctl] "))
		return []LogEntry{inEntry(ts, "agentctl", body, false)}, true
	}
	return nil, false
}

func inEntry(ts time.Time, from, body string, dim bool) LogEntry {
	preview := msgFirstLine(body)
	if preview == "" {
		preview = "(empty)"
	}
	e := LogEntry{
		Timestamp: ts,
		Kind:      "message",
		Direction: msgIn,
		Peer:      from,
		Dim:       dim,
		FullText:  body,
		Summary:   "← " + peerLabel(from) + "  " + preview,
		Style:     hudMsgInStyle,
	}
	if dim {
		e.Style = hudDimStyle
	}
	return e
}

// parseCrossSession extracts every <cross-session-message> element. Any
// unclosed or unterminated element makes the whole turn fall back.
func parseCrossSession(ts time.Time, s string) ([]LogEntry, bool) {
	var out []LogEntry
	for {
		i := strings.Index(s, crossOpen)
		if i < 0 {
			break
		}
		s = s[i+len(crossOpen):]
		gt := strings.IndexByte(s, '>')
		if gt < 0 {
			return nil, false
		}
		attrs := s[:gt]
		rest := s[gt+1:]
		end := strings.Index(rest, crossClose)
		if end < 0 {
			return nil, false
		}
		body := sanitizeToolOutput(strings.TrimSpace(rest[:end]))
		s = rest[end+len(crossClose):]

		var from, fromName string
		for _, m := range xmlAttrRe.FindAllStringSubmatch(attrs, -1) {
			switch m[1] {
			case "from":
				from = m[2]
			case "from-name":
				fromName = m[2]
			}
		}
		name := cleanName(fromName)
		if name == "" {
			name = cleanName(from)
		}
		if name == "" {
			name = "unknown"
		}
		out = append(out, inEntry(ts, name, body, false))
	}
	return out, len(out) > 0
}

// parseCrossNotice handles `[Cross-session idle notice] "name", which you ...`
// and the delivery/expiry variants: short dim incoming lines.
func parseCrossNotice(ts time.Time, s string) ([]LogEntry, bool) {
	rb := strings.IndexByte(s, ']')
	if rb < 0 {
		return nil, false
	}
	kind := strings.TrimSpace(strings.TrimPrefix(s[1:rb], "Cross-session "))
	kind = strings.ToLower(kind)
	rest := strings.TrimSpace(s[rb+1:])

	name := ""
	if q := strings.IndexByte(rest, '"'); q >= 0 {
		if q2 := strings.IndexByte(rest[q+1:], '"'); q2 >= 0 {
			name = cleanName(rest[q+1 : q+1+q2])
		}
	}
	if name == "" {
		name = "session"
	}
	label := strings.TrimSuffix(kind, " notice")
	if label == "" {
		label = "notice"
	}
	e := inEntry(ts, name, sanitizeToolOutput(rest), true)
	e.Summary = "← " + peerLabel(name) + "  " + truncRunes(oneLine(sanitizeToolOutput(label)), msgNameRunes)
	return []LogEntry{e}, true
}

// systemTurnPrefixes start user turns Claude Code injects (task notices,
// slash-command echoes, reminders, interrupts): not human input.
var systemTurnPrefixes = []string{
	"<task-notification", "<command-name>", "<command-message>", "<local-command-",
	"<system-reminder", "Caveat:", "[Request interrupted",
}

// isSystemUserText reports whether a user-turn text is system-injected.
func isSystemUserText(s string) bool {
	s = strings.TrimSpace(s)
	for _, p := range systemTurnPrefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}
