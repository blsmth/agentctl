package launchwatch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// launchHeader is what tmux.writeLaunchLogHeader writes before the script
// runs.
const launchHeader = "[10:00:00] Launch script starting\n[10:00:00] PWD: /w\n[10:00:00] Command: claude --agent x\n"

func writeLog(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "launch-x.log")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadOutcome(t *testing.T) {
	// An earlier launch of the same window name failed: it must not count.
	earlier := launchHeader + "old failure\n[09:00:01] Exit code: 1\n"
	tests := []struct {
		name     string
		after    string // this launch's part of the log
		wantOK   bool
		wantCode string
		wantLine string
		failed   bool
	}{
		{name: "still running", after: "", wantOK: false},
		{name: "running with stderr", after: "warning: something\n", wantOK: false},
		{
			name:     "unknown agent",
			after:    "Error: --agent 'go-engineer' not found\n[10:00:01] Exit code: 1\n[10:00:01] ERROR: Command failed with exit code 1\n",
			wantOK:   true,
			wantCode: "1",
			wantLine: "Error: --agent 'go-engineer' not found",
			failed:   true,
		},
		{
			name:     "no stderr",
			after:    "[10:00:01] Exit code: 127\n",
			wantOK:   true,
			wantCode: "127",
			wantLine: "agent program exited with code 127",
			failed:   true,
		},
		{
			name:     "ansi and blank lines",
			after:    "\n\x1b[31mfork failed: Device not configured\x1b[0m\n[10:00:01] Exit code: 1\n",
			wantOK:   true,
			wantCode: "1",
			wantLine: "fork failed: Device not configured",
			failed:   true,
		},
		{name: "clean exit", after: "[10:00:01] Exit code: 0\n", wantOK: true, wantCode: "0", wantLine: "agent program exited with code 0"},
		{
			name:   "next launch header ends this launch",
			after:  launchHeader + "other\n[10:05:01] Exit code: 1\n",
			wantOK: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := writeLog(t, earlier+launchHeader+tt.after)
			offset := int64(len(earlier + launchHeader))
			o, ok := ReadOutcome(p, offset)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v (%+v)", ok, tt.wantOK, o)
			}
			if !ok {
				return
			}
			if o.ExitCode != tt.wantCode || o.ErrorLine != tt.wantLine || o.Failed() != tt.failed {
				t.Errorf("got %+v failed=%v, want code %q line %q failed=%v", o, o.Failed(), tt.wantCode, tt.wantLine, tt.failed)
			}
		})
	}
}

func TestReadOutcomeUnreadable(t *testing.T) {
	if _, ok := ReadOutcome("", 0); ok {
		t.Error("empty path read as an outcome")
	}
	if _, ok := ReadOutcome(filepath.Join(t.TempDir(), "missing.log"), 0); ok {
		t.Error("missing log read as an outcome")
	}
	// A symlink planted at the log path is not followed.
	dir := t.TempDir()
	target := writeLog(t, "boom\n[10:00:01] Exit code: 1\n")
	link := filepath.Join(dir, "launch-x.log")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadOutcome(link, 0); ok {
		t.Error("followed a symlinked log")
	}
}

func TestCleanErrorLine(t *testing.T) {
	long := strings.Repeat("x", maxErrorLine+50)
	got := CleanErrorLine("  " + long + "  ")
	if r := []rune(got); len(r) != maxErrorLine || !strings.HasSuffix(got, "…") {
		t.Errorf("len=%d, want %d ending in …", len(r), maxErrorLine)
	}
	if got := CleanErrorLine("\x1b[1m boom \x1b[0m"); got != "boom" {
		t.Errorf("got %q", got)
	}
}
