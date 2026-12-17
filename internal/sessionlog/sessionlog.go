// Package sessionlog turns a session transcript (Claude Code JSONL, or a
// normalized pi/Codex one) into a flat, oldest-first list of events: prompts,
// cross-session messages, assistant text, tool calls and errors. It backs
// `agentctl status log`. It has no terminal styling, so it is safe on CLI
// paths. Reads are tail-first: only as much of the file's end as the request
// needs is parsed.
package sessionlog

import (
	"bytes"
	"fmt"
	"html"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/blsmth/agentctl/internal/logstream"
)

// Event kinds.
const (
	KindUser  = "user"
	KindMsg   = "msg"
	KindText  = "text"
	KindTool  = "tool"
	KindError = "error"
	KindNote  = "note"
)

// TextWidth is the default cap, in runes, of a one-line text summary.
const TextWidth = 200

// Event is one line of the timeline.
type Event struct {
	TS   time.Time
	Kind string
	// Tool is the tool name (tool and error events).
	Tool string
	// From names the sender of a msg event.
	From string
	// Summary is the one-line, sanitized description.
	Summary string
	// Text is the full sanitized text of a user, msg or text event, or the
	// sanitized (capped) tool result of a tool or error event. Callers show
	// it only on request: results can hold secrets.
	Text      string
	IsError   bool
	ToolUseID string
	// HasResult reports a tool_result was paired to this tool call.
	HasResult bool
	// Running marks the last tool call, which has no result yet.
	Running bool
}

// Options selects which events Read returns.
type Options struct {
	// Last keeps the newest N events after filtering (<= 0: all).
	Last int
	// Since drops events older than Now-Since (0: no cutoff).
	Since time.Duration
	// Now anchors Since; zero means time.Now().
	Now time.Time
	// ErrorsOnly keeps error results and the calls that produced them.
	ErrorsOnly bool
	// MarkRunning marks a trailing call with no result as running. Set it only
	// for a live session: a closed one's last call never finished.
	MarkRunning bool
}

const initialWindow = 256 << 10

// Read returns the events of the transcript at path. It parses a window at the
// end of the file and widens it until the request is satisfied or the whole
// file has been read.
func Read(path string, o Options) ([]Event, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("opening transcript: %w", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("reading transcript: %w", err)
	}
	return ReadTail(f, st.Size(), o)
}

// ReadTail is Read over any ReaderAt of the given size.
func ReadTail(r io.ReaderAt, size int64, o Options) ([]Event, error) {
	now := o.Now
	if now.IsZero() {
		now = time.Now()
	}
	var cutoff time.Time
	if o.Since > 0 {
		cutoff = now.Add(-o.Since)
	}
	window := int64(initialWindow)
	for {
		start := max(size-window, 0)
		buf := make([]byte, size-start)
		if _, err := r.ReadAt(buf, start); err != nil && err != io.EOF {
			return nil, fmt.Errorf("reading transcript: %w", err)
		}
		if start > 0 {
			// The window starts mid-line: drop through the first newline.
			if i := bytes.IndexByte(buf, '\n'); i >= 0 {
				buf = buf[i+1:]
			} else {
				buf = nil
			}
		}
		entries, err := logstream.ReadAll(bytes.NewReader(buf))
		if err != nil {
			return nil, fmt.Errorf("parsing transcript: %w", err)
		}
		all := Parse(entries)
		if o.MarkRunning {
			markRunning(all)
		}
		out := filter(all, o, cutoff)
		if start == 0 || satisfied(all, out, o, cutoff) {
			if o.Last > 0 && len(out) > o.Last {
				out = out[len(out)-o.Last:]
			}
			return out, nil
		}
		window *= 4
	}
}

// satisfied reports whether the window already holds what the request needs.
func satisfied(all, out []Event, o Options, cutoff time.Time) bool {
	if !cutoff.IsZero() {
		for _, e := range all {
			if !e.TS.IsZero() {
				return e.TS.Before(cutoff)
			}
		}
		return false
	}
	return o.Last > 0 && len(out) >= o.Last
}

func filter(all []Event, o Options, cutoff time.Time) []Event {
	var out []Event
	for _, e := range all {
		if !cutoff.IsZero() && !e.TS.IsZero() && e.TS.Before(cutoff) {
			continue
		}
		if o.ErrorsOnly && !e.IsError {
			continue
		}
		out = append(out, e)
	}
	return out
}

func markRunning(evs []Event) {
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Kind == KindTool {
			if !evs[i].HasResult {
				evs[i].Running = true
			}
			return
		}
	}
}

var (
	reminderRe = regexp.MustCompile(`(?s)<system-reminder>.*?</system-reminder>`)
	crossRe    = regexp.MustCompile(`(?s)<cross-session-message([^>]*)>(.*?)(?:</cross-session-message>|$)`)
	fromNameRe = regexp.MustCompile(`from-name="([^"]*)"`)
	idleRe     = regexp.MustCompile(`(?s)^\[Cross-session idle notice\] "([^"]*)".*?(?:Its harness reports: «(.*?)»\.)?(?: This is an automated notice|$)`)
	summaryRe  = regexp.MustCompile(`(?s)<summary>(.*?)</summary>`)
)

// Parse converts transcript entries into events, oldest first, pairing each
// tool_result with its call when both are in entries.
func Parse(entries []logstream.Entry) []Event {
	var evs []Event
	pending := map[string]int{}
	for _, e := range entries {
		raw := e.Raw
		if raw == nil {
			continue
		}
		if side, _ := raw["isSidechain"].(bool); side {
			continue
		}
		msg, _ := raw["message"].(map[string]any)
		if msg == nil {
			continue
		}
		switch e.Type {
		case "assistant":
			content, _ := msg["content"].([]any)
			for _, blk := range content {
				b, _ := blk.(map[string]any)
				switch b["type"] {
				case "text":
					text, _ := b["text"].(string)
					text = Sanitize(text)
					if strings.TrimSpace(text) == "" {
						continue
					}
					evs = append(evs, Event{TS: e.Timestamp, Kind: KindText, Summary: Truncate(OneLine(text), TextWidth), Text: strings.TrimSpace(text)})
				case "tool_use":
					name, _ := b["name"].(string)
					input, _ := b["input"].(map[string]any)
					id, _ := b["id"].(string)
					sum := name
					if d := ToolDetail(name, input); d != "" {
						sum += "  " + d
					}
					if id != "" {
						pending[id] = len(evs)
					}
					evs = append(evs, Event{TS: e.Timestamp, Kind: KindTool, Tool: name, Summary: sum, ToolUseID: id})
				}
			}
		case "user":
			switch c := msg["content"].(type) {
			case string:
				evs = appendUser(evs, e, raw, c)
			case []any:
				for _, blk := range c {
					b, _ := blk.(map[string]any)
					switch b["type"] {
					case "tool_result":
						tr := ParseToolResult(b)
						tool := ""
						if i, ok := pending[tr.ToolUseID]; ok && tr.ToolUseID != "" {
							evs[i].HasResult, evs[i].Text, evs[i].IsError = true, tr.Output, tr.IsError
							tool = evs[i].Tool
							delete(pending, tr.ToolUseID)
						}
						if tr.IsError {
							if strings.TrimSpace(tr.Output) == "" {
								tr.Output = "(error, no output)"
							}
							evs = append(evs, Event{TS: e.Timestamp, Kind: KindError, Tool: tool, Summary: Truncate(firstLine(tr.Output), TextWidth),
								Text: tr.Output, IsError: true, ToolUseID: tr.ToolUseID, HasResult: true})
						}
					case "text":
						t, _ := b["text"].(string)
						evs = appendUser(evs, e, raw, t)
					}
				}
			}
		}
	}
	return evs
}

// appendUser classifies one user text: a human prompt, a peer message, or
// harness noise (skipped or reduced to a marker).
func appendUser(evs []Event, e logstream.Entry, raw map[string]any, text string) []Event {
	text = strings.TrimSpace(Sanitize(reminderRe.ReplaceAllString(text, "")))
	if text == "" {
		return evs
	}
	if c, _ := raw["isCompactSummary"].(bool); c {
		return append(evs, Event{TS: e.Timestamp, Kind: KindNote, Summary: "(context compacted)"})
	}
	// The harness's idle notice is a bare isMeta string, not a wrapped message.
	if m := idleRe.FindStringSubmatch(text); m != nil {
		sum := "from " + m[1] + ": idle"
		if r := strings.TrimSpace(m[2]); r != "" {
			sum += " (" + firstLine(unescapeEntities(r)) + ")"
		}
		return append(evs, Event{TS: e.Timestamp, Kind: KindMsg, From: m[1], Summary: Truncate(sum, TextWidth)})
	}
	if m := crossRe.FindStringSubmatch(text); m != nil {
		from := "peer"
		if n := fromNameRe.FindStringSubmatch(m[1]); n != nil && n[1] != "" {
			from = n[1]
		}
		body := strings.TrimSpace(unescapeEntities(m[2]))
		return append(evs, Event{TS: e.Timestamp, Kind: KindMsg, From: from, Summary: Truncate("from "+from+": "+firstLine(body), TextWidth), Text: body})
	}
	if meta, _ := raw["isMeta"].(bool); meta {
		return evs
	}
	switch {
	case strings.HasPrefix(text, "<task-notification"):
		s := "task notification"
		if m := summaryRe.FindStringSubmatch(text); m != nil {
			s += ": " + firstLine(strings.TrimSpace(unescapeEntities(m[1])))
		}
		return append(evs, Event{TS: e.Timestamp, Kind: KindNote, Summary: Truncate(s, TextWidth)})
	case strings.HasPrefix(text, "<command-"), strings.HasPrefix(text, "<local-command-"), strings.HasPrefix(text, "<bash-"):
		return evs
	case strings.HasPrefix(text, "[Request interrupted"):
		return append(evs, Event{TS: e.Timestamp, Kind: KindNote, Summary: firstLine(text)})
	}
	return append(evs, Event{TS: e.Timestamp, Kind: KindUser, Summary: Truncate(firstLine(text), TextWidth), Text: text})
}

// ToolDetail is the one-line input shown beside a tool call: Bash its
// description (else the command), file tools the path, Grep/Glob the pattern,
// SendMessage the recipient, Agent the subagent type and description.
func ToolDetail(name string, input map[string]any) string {
	str := func(k string) string {
		s, _ := input[k].(string)
		return strings.TrimSpace(s)
	}
	var d string
	switch name {
	case "Bash":
		d = firstNonEmpty(str("description"), str("command"))
	case "Read", "Write", "Edit", "MultiEdit", "NotebookEdit":
		d = firstNonEmpty(str("file_path"), str("notebook_path"), str("path"))
		if home, _ := os.UserHomeDir(); home != "" && strings.HasPrefix(d, home+"/") {
			d = "~" + d[len(home):]
		}
	case "Grep", "Glob":
		d = str("pattern")
	case "SendMessage":
		d = str("to")
	case "Agent", "Task":
		d = firstNonEmpty(str("subagent_type"), "agent")
		if desc := str("description"); desc != "" {
			d += ": " + desc
		}
	default:
		d = firstNonEmpty(str("description"), str("command"), str("file_path"), str("path"), str("url"), str("query"), str("pattern"))
	}
	return Truncate(OneLine(Sanitize(d)), 120)
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}

// OneLine collapses all whitespace runs, newlines included, to single spaces.
func OneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// unescapeEntities decodes the XML entities the harness wraps its notices in
// (&gt; &amp; ...) and strips any escape codes the decoding reveals.
func unescapeEntities(s string) string { return Sanitize(html.UnescapeString(s)) }

// firstLine is the first non-blank line of s, whitespace collapsed.
func firstLine(s string) string {
	for l := range strings.SplitSeq(s, "\n") {
		if l = OneLine(l); l != "" {
			return l
		}
	}
	return ""
}

// Truncate cuts s to at most n runes, marking the cut with an ellipsis.
func Truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}
