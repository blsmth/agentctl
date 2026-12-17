package sessionlog

import "strings"

// MaxOutputBytes caps the text kept per tool result to bound memory.
const MaxOutputBytes = 64 * 1024

// ToolResult is a parsed tool_result block.
type ToolResult struct {
	ToolUseID string
	Output    string
	IsError   bool
}

// ParseToolResult extracts the id, text and error flag from a tool_result
// block. Content may be a string or a list of text/image blocks. The text is
// sanitized and capped.
func ParseToolResult(b map[string]any) ToolResult {
	id, _ := b["tool_use_id"].(string)
	isErr, _ := b["is_error"].(bool)
	var text string
	switch c := b["content"].(type) {
	case string:
		text = c
	case []any:
		var parts []string
		for _, item := range c {
			blk, ok := item.(map[string]any)
			if !ok {
				continue
			}
			switch blk["type"] {
			case "text":
				if t, _ := blk["text"].(string); t != "" {
					parts = append(parts, t)
				}
			case "image":
				parts = append(parts, "[image]")
			}
		}
		text = strings.Join(parts, "\n")
	}
	return ToolResult{ToolUseID: id, Output: Sanitize(text), IsError: isErr}
}

// Sanitize strips ANSI escape sequences and control characters (other than
// newline and tab) so untrusted output cannot drive the terminal, normalizes
// line endings, and caps the size.
func Sanitize(s string) string {
	if len(s) > MaxOutputBytes {
		s = s[:MaxOutputBytes]
		// Do not leave a split rune at the cut.
		s = strings.ToValidUTF8(s, "")
		s += "\n… (output truncated)"
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var sb strings.Builder
	sb.Grow(len(s))
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		if r == 0x1b {
			i = SkipEscape(rs, i)
			continue
		}
		if r == '\r' {
			continue
		}
		if r == '\n' || r == '\t' {
			sb.WriteRune(r)
			continue
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			continue
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

// SkipEscape returns the index of the last rune of the escape sequence that
// starts at rs[i] (an ESC).
func SkipEscape(rs []rune, i int) int {
	if i+1 >= len(rs) {
		return i
	}
	switch rs[i+1] {
	case '[': // CSI: params then a final byte 0x40-0x7e
		j := i + 2
		for j < len(rs) && !(rs[j] >= 0x40 && rs[j] <= 0x7e) {
			j++
		}
		return j
	case ']', 'P', '_', '^', 'X': // OSC/DCS/APC/PM/SOS: until BEL or ST
		j := i + 2
		for j < len(rs) {
			if rs[j] == 0x07 {
				return j
			}
			if rs[j] == 0x1b && j+1 < len(rs) && rs[j+1] == '\\' {
				return j + 1
			}
			j++
		}
		return j
	default: // two-byte escape
		return i + 1
	}
}
