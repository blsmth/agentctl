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

// maxOutcomeBytes bounds how much of a launch output file ReadOutcome
// reads: a failed launch's stderr plus the script's trailer is a few lines.
const maxOutcomeBytes = 64 << 10

// maxErrorLine bounds the error line kept in windowstate.
const maxErrorLine = 300

var (
	// exitCodeLine is the line the launch script appends once the agent
	// program has exited (tmux.buildLaunchScript).
	exitCodeLine = regexp.MustCompile(`^\[\d\d:\d\d:\d\d\] Exit code: (\d+)$`)
	// scriptLine is any line the launch script wrote (as opposed to the
	// program's stderr).
	scriptLine = regexp.MustCompile(`^\[\d\d:\d\d:\d\d\] `)
)

// Outcome is how a launch ended, read from its output file.
type Outcome struct {
	// ExitCode is the agent program's exit status.
	ExitCode string
	// ErrorLine is the first line the program wrote to stderr, else a
	// generic "exited with code N".
	ErrorLine string
}

// Failed reports whether the program exited non-zero.
func (o Outcome) Failed() bool { return o.ExitCode != "" && o.ExitCode != "0" }

// ReadOutcome reads a launch's own output file (windowstate LaunchOutput:
// the program's stderr and the script's exit-code line, for that launch
// only) and reports whether the agent program has exited, with its exit
// code and first stderr line. ok is false while the program is still
// running (no exit-code line yet), or when the file cannot be read (no
// file recorded, or the script already removed it).
//
// The exit-code line is the launch script's explicit marker: it is written
// only after the program returns, so a slow start never reads as an exit.
// The file belongs to one launch, so a parallel launch sharing the window
// name (and so the launch log) can never be read as this one.
func ReadOutcome(outPath string) (Outcome, bool) {
	if outPath == "" {
		return Outcome{}, false
	}
	f, err := os.OpenFile(outPath, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return Outcome{}, false
	}
	defer f.Close()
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
