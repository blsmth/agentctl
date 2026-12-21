package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCtlWantsHelp(t *testing.T) {
	tests := []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{"restart"}, false},
		{[]string{"restart", "--help"}, true},
		{[]string{"restart", "-h"}, true},
		{[]string{"--help"}, true},
		{[]string{"quit", "--reason", "x", "--help"}, true},
		{[]string{"restart", "--", "--help"}, false},
	}
	for _, tt := range tests {
		if got := ctlWantsHelp(tt.args); got != tt.want {
			t.Errorf("ctlWantsHelp(%q) = %v, want %v", tt.args, got, tt.want)
		}
	}
}

// TestRunCmdCtlHelpDoesNotRestart puts a fake tmux on PATH and checks that a
// help request never invokes it.
func TestRunCmdCtlHelpDoesNotRestart(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "tmux-called")
	script := "#!/bin/sh\ntouch " + marker + "\n"
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	for _, args := range [][]string{{"restart", "--help"}, {"restart", "-h"}, {"--help"}, {"quit", "--help"}} {
		RunCmdCtl(false, args)
		RunCmdCtl(true, args)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("tmux was invoked for a --help request")
	}
}

func TestPrintCtlUsage(t *testing.T) {
	var b bytes.Buffer
	printCtlUsage(&b)
	for _, want := range []string{"restart", "quit", "Usage: agentctl ctl"} {
		if !bytes.Contains(b.Bytes(), []byte(want)) {
			t.Errorf("usage missing %q:\n%s", want, b.String())
		}
	}
}

func TestContextHelpRequest(t *testing.T) {
	tests := []struct {
		args    []string
		wantSub string
		wantOK  bool
	}{
		{[]string{"get", "--help"}, "get", true},
		{[]string{"set", "-h"}, "set", true},
		{[]string{"list", "--help"}, "list", true},
		{[]string{"--help"}, "", true},
		{[]string{"get", "key"}, "", false},
		{nil, "", false},
	}
	for _, tt := range tests {
		sub, ok := contextHelpRequest(tt.args)
		if sub != tt.wantSub || ok != tt.wantOK {
			t.Errorf("contextHelpRequest(%q) = %q,%v want %q,%v", tt.args, sub, ok, tt.wantSub, tt.wantOK)
		}
	}
	if u := contextSubUsage("get"); !bytes.Contains([]byte(u), []byte("timestamp")) {
		t.Errorf("get usage should mention the header: %s", u)
	}
	if u := contextSubUsage("set"); !bytes.Contains([]byte(u), []byte("--tag")) {
		t.Errorf("set usage should mention --tag: %s", u)
	}
}

func TestParseAuditSinceDaysAndWeeks(t *testing.T) {
	for _, tc := range []struct {
		in  string
		age time.Duration
	}{{"7d", 7 * 24 * time.Hour}, {"2w", 14 * 24 * time.Hour}, {"36h", 36 * time.Hour}} {
		got, err := ParseAuditSince(tc.in)
		if err != nil {
			t.Fatalf("ParseAuditSince(%q): %v", tc.in, err)
		}
		if d := time.Since(got) - tc.age; d < -time.Minute || d > time.Minute {
			t.Errorf("ParseAuditSince(%q) off by %v", tc.in, d)
		}
	}
}
