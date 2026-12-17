package cli

import "testing"

func TestIsStatuslineIngestCmd(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want bool
	}{
		{"bare statusline", []string{"agentctl", "statusline"}, true},
		{"statusline --dry-run", []string{"agentctl", "statusline", "--dry-run"}, true},
		{"statusline install", []string{"agentctl", "statusline", "install"}, false},
		{"statusline install --force", []string{"agentctl", "statusline", "install", "--force"}, false},
		{"statusline --dry-run extra arg", []string{"agentctl", "statusline", "--dry-run", "extra"}, false},
		{"statusline unknown flag", []string{"agentctl", "statusline", "--bogus"}, false},
		{"unrelated command", []string{"agentctl", "status"}, false},
		{"hook command", []string{"agentctl", "hook-notify"}, false},
		{"no args", []string{"agentctl"}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isStatuslineIngestCmd(tt.args); got != tt.want {
				t.Errorf("isStatuslineIngestCmd(%v) = %v, want %v", tt.args, got, tt.want)
			}
		})
	}
}

func TestIsHookCmd(t *testing.T) {
	tests := []struct {
		subcmd string
		want   bool
	}{
		{"hook-notify", true},
		{"hook-session-start", true},
		{"statusline", false},
		{"status", false},
		{"", false},
	}

	for _, tt := range tests {
		t.Run(tt.subcmd, func(t *testing.T) {
			if got := isHookCmd(tt.subcmd); got != tt.want {
				t.Errorf("isHookCmd(%q) = %v, want %v", tt.subcmd, got, tt.want)
			}
		})
	}
}

// TestHookIsNoop: Codex hooks are global ($CODEX_HOME/hooks.json), so they
// are no-ops outside an agentctl Codex window even when AGENTCTL=1 is
// inherited (an agentctl Claude window running a plain codex).
func TestHookIsNoop(t *testing.T) {
	tests := []struct {
		name         string
		args         []string
		agentctl, hn string
		want         bool
	}{
		{"claude hook in agentctl", []string{"agentctl", "hook-pre-tool"}, "1", "", false},
		{"claude hook outside", []string{"agentctl", "hook-pre-tool"}, "", "", true},
		{"unguarded hook outside", []string{"agentctl", "hook-permission-request"}, "", "", false},
		{"codex hook in codex window", []string{"agentctl", "hook-pre-tool", "--harness", "codex"}, "1", "codex", false},
		{"codex hook in a claude window", []string{"agentctl", "hook-pre-tool", "--harness", "codex"}, "1", "", true},
		{"codex hook outside agentctl", []string{"agentctl", "hook-validate-bash", "--harness=codex"}, "", "", true},
		{"pi hook in pi window", []string{"agentctl", "hook-pre-tool", "--harness", "pi"}, "1", "pi", false},
		{"not a hook", []string{"agentctl", "status"}, "", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("AGENTCTL", tt.agentctl)
			t.Setenv("AGENTCTL_HARNESS", tt.hn)
			if got := hookIsNoop(tt.args); got != tt.want {
				t.Errorf("hookIsNoop(%q) = %v, want %v", tt.args, got, tt.want)
			}
		})
	}
}
