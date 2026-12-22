package ctlmode

import (
	"fmt"
	"strings"
)

// MaxCommandLen bounds one send-keys command line from EncodeKeys.
const MaxCommandLen = 512

// keysPerChunk keeps "send-keys -t %NNNNNNNNNN -H" plus 3 chars per byte under
// MaxCommandLen.
const keysPerChunk = 150

// EncodeKeys turns typed bytes into `send-keys -H` commands for the control
// client's current pane. Hex keeps ESC sequences, UTF-8, NUL and mouse reports
// byte-exact, with nothing to quote. Each command is at most MaxCommandLen
// bytes.
func EncodeKeys(b []byte) []string { return encodeKeys("", b) }

// EncodeKeysTo is EncodeKeys addressed to pane (like "%4"). It returns an
// error for anything that is not a pane ID.
func EncodeKeysTo(pane string, b []byte) ([]string, error) {
	if !validPane(pane) || len(pane) > 11 {
		return nil, fmt.Errorf("invalid pane ID %q", pane)
	}
	return encodeKeys(pane, b), nil
}

// MaxLineLen bounds one line Batch joins: a big paste goes out as a few
// lines of many send-keys commands, not one round trip per command.
const MaxLineLen = 8 << 10

// Batch groups commands into lines of at most MaxLineLen bytes joined with
// " ; " (a single longer command gets a line of its own). tmux answers every
// command of a line with its own %begin/%end (or %error) block, in order,
// and skips the rest of a line after an %error: callers count replies per
// group.
func Batch(cmds []string) [][]string {
	var out [][]string
	var cur []string
	n := 0
	for _, c := range cmds {
		if len(cur) > 0 && n+len(" ; ")+len(c) > MaxLineLen {
			out = append(out, cur)
			cur, n = nil, 0
		}
		if len(cur) > 0 {
			n += len(" ; ")
		}
		cur = append(cur, c)
		n += len(c)
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

// JoinLine joins one Batch group into a command line (no newline).
func JoinLine(group []string) string { return strings.Join(group, " ; ") }

func encodeKeys(pane string, b []byte) []string {
	prefix := "send-keys "
	if pane != "" {
		prefix += "-t " + pane + " "
	}
	prefix += "-H"
	var out []string
	for len(b) > 0 {
		n := min(len(b), keysPerChunk)
		var sb strings.Builder
		sb.WriteString(prefix)
		for _, c := range b[:n] {
			fmt.Fprintf(&sb, " %02x", c)
		}
		out = append(out, sb.String())
		b = b[n:]
	}
	return out
}
