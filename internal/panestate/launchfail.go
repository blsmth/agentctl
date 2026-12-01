package panestate

import (
	"regexp"
	"strings"
)

// The agentctl launch script (tmux.buildLaunchScript) keeps the window open
// when the agent program exits non-zero, showing:
//
//	<the program's stderr>
//	Launch failed with exit code 1. Check /…/launch-go-engineer.log for details.
//	Press Enter to close...
//
// Both script lines are matched as whole lines, so prose that quotes them
// mid-line does not count.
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
// "Press Enter to close..." prompt. The last such screen wins.
func LaunchFailed(text string) (LaunchFailure, bool) {
	lines := strings.Split(StripANSI(text), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != launchFailedPrompt {
			continue
		}
		j := i - 1
		for j >= 0 && strings.TrimSpace(lines[j]) == "" {
			j--
		}
		if j < 0 {
			return LaunchFailure{}, false
		}
		m := launchFailedLine.FindStringSubmatch(strings.TrimSpace(lines[j]))
		if m == nil {
			return LaunchFailure{}, false
		}
		f := LaunchFailure{ExitCode: m[1]}
		for k := j - 1; k >= 0; k-- {
			if s := strings.TrimSpace(lines[k]); s != "" {
				f.ErrorLine = s
				break
			}
		}
		return f, true
	}
	return LaunchFailure{}, false
}
