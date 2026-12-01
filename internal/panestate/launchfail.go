package panestate

import (
	"regexp"
	"strings"
	"unicode"
)

// The agentctl launch script (tmux.buildLaunchScript) keeps the window open
// when the agent program exits non-zero, showing:
//
//	<the program's stderr>
//	Launch failed with exit code 1. Check /…/launch-go-engineer.log for details.
//	Press Enter to close...
//
// Both script lines must be whole, unindented lines, and the prompt must be
// the last non-blank line of the capture (the script blocks on `read` right
// after printing it). A live session showing the screen as a quote (indented,
// or with its input box below) does not count.
var launchFailedLine = regexp.MustCompile(`^Launch failed with exit code (\d+)\. Check .+ for details\.$`)

const launchFailedPrompt = "Press Enter to close..."

// LaunchFailure is a failed launch read from the pane.
type LaunchFailure struct {
	// ExitCode is the agent program's exit status, as printed.
	ExitCode string
	// ErrorLine is the last non-empty line above the "Launch failed" line
	// (the program's own error), "" when there is none.
	ErrorLine string
}

// LaunchFailed reports whether the pane shows the launch script's failure
// screen: a "Launch failed with exit code N" line followed by the
// "Press Enter to close..." prompt as the last non-blank line.
func LaunchFailed(text string) (LaunchFailure, bool) {
	lines := strings.Split(StripANSI(text), "\n")
	for i := range lines {
		lines[i] = strings.TrimRightFunc(lines[i], unicode.IsSpace)
	}
	i := lastNonBlank(lines, len(lines)-1)
	if i < 0 || lines[i] != launchFailedPrompt {
		return LaunchFailure{}, false
	}
	j := lastNonBlank(lines, i-1)
	if j < 0 {
		return LaunchFailure{}, false
	}
	m := launchFailedLine.FindStringSubmatch(lines[j])
	if m == nil {
		return LaunchFailure{}, false
	}
	f := LaunchFailure{ExitCode: m[1]}
	if k := lastNonBlank(lines, j-1); k >= 0 {
		f.ErrorLine = strings.TrimSpace(lines[k])
	}
	return f, true
}

// lastNonBlank is the index of the last non-blank line at or before i, or -1.
func lastNonBlank(lines []string, i int) int {
	for ; i >= 0; i-- {
		if lines[i] != "" {
			return i
		}
	}
	return -1
}
