package launchwatch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeLog(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "launch-123.out")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadOutcome(t *testing.T) {
	tests := []struct {
		name     string
		out      string // the launch's output file
		wantOK   bool
		wantCode string
		wantLine string
		failed   bool
	}{
		{name: "still running", out: "", wantOK: false},
		{name: "running with stderr", out: "warning: something\n", wantOK: false},
		{
			name:     "unknown agent",
			out:      "Error: --agent 'go-engineer' not found\n[10:00:01] Exit code: 1\n",
			wantOK:   true,
			wantCode: "1",
			wantLine: "Error: --agent 'go-engineer' not found",
			failed:   true,
		},
		{
			name:     "no stderr",
			out:      "[10:00:01] Exit code: 127\n",
			wantOK:   true,
			wantCode: "127",
			wantLine: "agent program exited with code 127",
			failed:   true,
		},
		{
			name:     "ansi and blank lines",
			out:      "\n\x1b[31mfork failed: Device not configured\x1b[0m\n[10:00:01] Exit code: 1\n",
			wantOK:   true,
			wantCode: "1",
			wantLine: "fork failed: Device not configured",
			failed:   true,
		},
		{
			// The launch script retries a not-found launch: until its last
			// attempt exits there is no exit-code line, so a failed attempt
			// awaiting a retry is not an outcome.
			name:   "not found, retry pending",
			out:    "\x1b[31m--agent 'go-engineer' not found. Available agents: auditor, claude\x1b[39m\n",
			wantOK: false,
		},
		{
			// After the last retry fails the file holds that attempt's
			// stderr (earlier attempts' were cleared) and one exit line.
			name:     "retried then failed",
			out:      "\x1b[31m--agent 'go-engineer' not found. Available agents: auditor, brandon, claude\x1b[39m\n[10:00:09] Exit code: 1\n",
			wantOK:   true,
			wantCode: "1",
			wantLine: "--agent 'go-engineer' not found. Available agents: auditor, brandon, claude",
			failed:   true,
		},
		{name: "clean exit", out: "[10:00:01] Exit code: 0\n", wantOK: true, wantCode: "0", wantLine: "agent program exited with code 0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o, ok := ReadOutcome(writeLog(t, tt.out))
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
	if _, ok := ReadOutcome(""); ok {
		t.Error("empty path read as an outcome")
	}
	if _, ok := ReadOutcome(filepath.Join(t.TempDir(), "missing.out")); ok {
		t.Error("missing log read as an outcome")
	}
	// A symlink planted at the log path is not followed.
	dir := t.TempDir()
	target := writeLog(t, "boom\n[10:00:01] Exit code: 1\n")
	link := filepath.Join(dir, "launch-x.out")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadOutcome(link); ok {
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
