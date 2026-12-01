package launchwatch

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"syscall"

	"github.com/blsmth/agentctl/internal/panestate"
)

// maxOutcomeBytes bounds how much of a launch log ReadOutcome reads: one
// launch's stderr plus the script's trailer is a few lines.
const maxOutcomeBytes = 64 << 10

// maxErrorLine bounds the error line kept in windowstate.
const maxErrorLine = 300

var (
	// exitCodeLine is the line the launch script appends once the agent
	// program has exited (tmux.buildLaunchScript).
	exitCodeLine = regexp.MustCompile(`^\[\d\d:\d\d:\d\d\] Exit code: (\d+)$`)
	// scriptLine is any line the launch script or LaunchAgent wrote (as
	// opposed to the program's stderr).
	scriptLine = regexp.MustCompile(`^\[\d\d:\d\d:\d\d\] `)
)

// nextLaunchMarker starts the header of a later launch of the same window
// name; ReadOutcome stops there.
const nextLaunchMarker = "] Launch script starting"

// Outcome is how a launch ended, read from its launch log.
type Outcome struct {
	// ExitCode is the agent program's exit status.
	ExitCode string
	// ErrorLine is the first line the program wrote to stderr, else a
	// generic "exited with code N".
	ErrorLine string
}

// Failed reports whether the program exited non-zero.
func (o Outcome) Failed() bool { return o.ExitCode != "" && o.ExitCode != "0" }

// ReadOutcome reads this launch's part of the launch log (everything from
// offset on, up to the next launch's header) and reports whether the agent
// program has exited, with its exit code and first stderr line. ok is false
// while the program is still running (no exit-code line yet), or when the
// log cannot be read.
//
// The exit-code line is the launch script's explicit marker: it is written
// only after the program returns, so a slow start never reads as an exit.
func ReadOutcome(logPath string, offset int64) (Outcome, bool) {
	if logPath == "" {
		return Outcome{}, false
	}
	f, err := os.OpenFile(logPath, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return Outcome{}, false
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return Outcome{}, false
	}
	var first string
	sc := bufio.NewScanner(io.LimitReader(f, maxOutcomeBytes))
	sc.Buffer(make([]byte, 0, 4096), maxOutcomeBytes)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if m := exitCodeLine.FindStringSubmatch(line); m != nil {
			o := Outcome{ExitCode: m[1], ErrorLine: first}
			if o.ErrorLine == "" {
				o.ErrorLine = fmt.Sprintf("agent program exited with code %s", o.ExitCode)
			}
			return o, true
		}
		if strings.Contains(line, nextLaunchMarker) && scriptLine.MatchString(line) {
			break
		}
		if first == "" && !scriptLine.MatchString(line) {
			first = CleanErrorLine(line)
		}
	}
	return Outcome{}, false
}

// CleanErrorLine strips terminal escapes and surrounding space from an error
// line and bounds its length.
func CleanErrorLine(line string) string {
	s := strings.TrimSpace(panestate.StripANSI(line))
	if r := []rune(s); len(r) > maxErrorLine {
		s = string(r[:maxErrorLine-1]) + "…"
	}
	return s
}
