// Package issueprompt renders the issue part of a `dispatch --issue N`
// worker's first message: the issue section and the ticket spec section
// (its repo-scoped key, see ctxstore.TicketSpecKey). internal/dispatch
// composes the launch with it and the dispatch approval hook
// (internal/hooks) previews the same text, so the two cannot drift. It also cleans untrusted GitHub text for display.
package issueprompt

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	ctxstore "github.com/blsmth/agentctl/internal/context"
)

// Section is the "## Issue #N: title" block of the worker's first message.
func Section(n int, title, body string) string {
	return fmt.Sprintf("## Issue #%d: %s\n\n%s", n, title, body)
}

// SpecSection renders the injected ticket spec entries under
// "## Shared Context", or "" for none.
func SpecSection(entries []ctxstore.Entry) string {
	if len(entries) == 0 {
		return ""
	}
	formatted := make([]string, 0, len(entries))
	for _, e := range entries {
		formatted = append(formatted, ctxstore.Format(e))
	}
	return "## Shared Context\n\n" + strings.Join(formatted, "\n\n---\n\n")
}

// Task is the issue part of an issue dispatch's task block: the issue
// section followed by the spec section, when there is a spec.
func Task(n int, title, body string, specs []ctxstore.Entry) string {
	parts := []string{Section(n, title, body)}
	if s := SpecSection(specs); s != "" {
		parts = append(parts, s)
	}
	return strings.Join(parts, "\n\n")
}

// WithNote appends a preview-only note (ctxstore.TicketSpecLookup.Note) to
// prompt as its own "> note: ..." paragraph; prompt unchanged when note is
// "". The launch never sends it: only previews of the launch show it.
func WithNote(prompt, note string) string {
	if note == "" {
		return prompt
	}
	line := "> note: " + note
	if prompt == "" {
		return line
	}
	return prompt + "\n\n" + line
}

// Clean makes untrusted text (an issue title, body or label from GitHub, a
// context entry) safe to draw in a terminal: escape sequences (CSI, OSC,
// DCS, ...) are removed, CRLF becomes LF, a tab becomes a space, and every
// other C0/C1 control character, DEL and bidirectional override is dropped.
// Invalid UTF-8 is dropped too. With multiline false a newline becomes a
// space, for one-line fields such as a title.
func Clean(s string, multiline bool) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = ansi.Strip(s)
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			if multiline {
				return r
			}
			return ' '
		case r == '\t':
			return ' '
		case r < 0x20, r == 0x7f, r >= 0x80 && r < 0xa0:
			return -1
		case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
			return -1
		}
		return r
	}, s)
}

// Cap cuts s to at most max bytes on a rune boundary and reports whether it
// cut anything. The cut text ends with a line saying how much was left out.
func Cap(s string, max int) (string, bool) {
	if len(s) <= max {
		return s, false
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + fmt.Sprintf("\n\n… (truncated: %s more not shown)", FormatSize(len(s)-cut)), true
}

// FormatSize renders a byte count as "512 B" or "3.2 KB".
func FormatSize(n int) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f KB", float64(n)/1024)
}
