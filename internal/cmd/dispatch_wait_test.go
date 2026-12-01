package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/blsmth/agentctl/internal/windowstate"
)

func TestLaunchFailure(t *testing.T) {
	logWith := func(output string) string {
		p := filepath.Join(t.TempDir(), "launch-x.out")
		if err := os.WriteFile(p, []byte(output), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	failedLog := logWith("Error: --agent 'x' not found\n[10:00:01] Exit code: 1\n")
	tests := []struct {
		name     string
		ws       windowstate.WindowState
		wantLine string
		want     bool
	}{
		{name: "pending, no log", ws: windowstate.WindowState{Launch: windowstate.LaunchPending}},
		{
			name: "recorded by the watcher",
			ws:   windowstate.WindowState{Launch: windowstate.LaunchFailed, LaunchError: "boom"},
			want: true, wantLine: "boom",
		},
		{
			name: "read from the log (no watcher)",
			ws:   windowstate.WindowState{Launch: windowstate.LaunchPending, LaunchOutput: failedLog},
			want: true, wantLine: "Error: --agent 'x' not found",
		},
		{
			name: "still running",
			ws:   windowstate.WindowState{Launch: windowstate.LaunchPending, LaunchOutput: logWith("starting\n")},
		},
		{
			name: "session started",
			ws:   windowstate.WindowState{SessionID: "sid", Launch: windowstate.LaunchFailed, LaunchOutput: failedLog},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			line, failed := launchFailure(tt.ws)
			if failed != tt.want || line != tt.wantLine {
				t.Errorf("got (%q, %v), want (%q, %v)", line, failed, tt.wantLine, tt.want)
			}
		})
	}
}
