package panestate

import "testing"

func TestLaunchFailed(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		wantDead bool
		wantCode string
		wantLine string
	}{
		{
			name:     "failure screen",
			text:     "Error: --agent 'go-engineer' not found\nLaunch failed with exit code 1. Check /x/launch-go.log for details.\nPress Enter to close...\n\n\n",
			wantDead: true, wantCode: "1", wantLine: "Error: --agent 'go-engineer' not found",
		},
		{
			name:     "no error output",
			text:     "Launch failed with exit code 127. Check /x/l.log for details.\nPress Enter to close...",
			wantDead: true, wantCode: "127",
		},
		{
			name:     "ansi",
			text:     "\x1b[31mfork failed: Device not configured\x1b[0m\n\x1b[0mLaunch failed with exit code 1. Check /l.log for details.\nPress Enter to close...\n",
			wantDead: true, wantCode: "1", wantLine: "fork failed: Device not configured",
		},
		{name: "empty", text: ""},
		{name: "idle claude", text: "╭──╮\n│ > │\n╰──╯\n❯ \n"},
		{name: "launch line without the prompt", text: "Launch failed with exit code 1. Check /l.log for details.\n❯ \n"},
		{name: "prompt without the launch line", text: "something\nPress Enter to close...\n"},
		{
			name: "indented quote above the input box",
			text: "⏺ The window showed:\n\n     Launch failed with exit code 1. Check /x/l.log for details.\n     Press Enter to close...\n\n  That means the agent name was wrong.\n\n╭──╮\n│ > │\n╰──╯\n",
		},
		{
			name: "indented quote at the bottom",
			text: "⏺ The window showed:\n     Launch failed with exit code 1. Check /x/l.log for details.\n     Press Enter to close...\n",
		},
		{
			name: "screen followed by more output",
			text: "Launch failed with exit code 1. Check /l.log for details.\nPress Enter to close...\n❯ \n",
		},
		{
			name:     "trailing pane padding",
			text:     "boom   \nLaunch failed with exit code 2. Check /l.log for details.   \nPress Enter to close...   \n   \n",
			wantDead: true, wantCode: "2", wantLine: "boom",
		},
		{name: "quoted mid-line", text: "it said \"Launch failed with exit code 1. Check /l for details.\"\nPress Enter to close...\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, dead := LaunchFailed(tt.text)
			if dead != tt.wantDead || f.ExitCode != tt.wantCode || f.ErrorLine != tt.wantLine {
				t.Errorf("got %+v dead=%v, want code %q line %q dead=%v", f, dead, tt.wantCode, tt.wantLine, tt.wantDead)
			}
		})
	}
}

func TestDeadString(t *testing.T) {
	if Dead.String() != "dead" {
		t.Errorf("Dead.String() = %q", Dead.String())
	}
	if Classify("Launch failed with exit code 1. Check /l for details.\nPress Enter to close...") == Dead {
		t.Error("Classify returned Dead; only fleet.ClassifyPaneFor reads it")
	}
}
