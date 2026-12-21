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
