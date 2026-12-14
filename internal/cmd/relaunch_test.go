package cmd

import (
	"errors"
	"testing"

	"github.com/blsmth/agentctl/internal/registry"
)

func TestResolveRelaunchRoot(t *testing.T) {
	tests := []struct {
		name, cwd, env, want string
	}{
		{"plain repo", "/home/u/proj", "", "/home/u/proj"},
		{"worktree cwd", "/home/u/proj/.worktrees/agent-x-issue-1", "", "/home/u/proj"},
		{"nested in worktree", "/home/u/proj/.worktrees/agent-x/internal/cmd", "", "/home/u/proj"},
		{"worktrees dir itself", "/home/u/proj/.worktrees", "", "/home/u/proj"},
		{"env wins over worktree cwd", "/home/u/proj/.worktrees/w", "/home/u/proj/.agentctl", "/home/u/proj"},
		{"env trailing slash", "/elsewhere", "/home/u/proj/.agentctl/", "/home/u/proj"},
		{"lookalike dir", "/home/u/.worktreesx/p", "", "/home/u/.worktreesx/p"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ResolveRelaunchRoot(tt.cwd, tt.env); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDeregisterKilled(t *testing.T) {
	tests := []struct {
		name      string
		killErr   error
		alive     bool
		wantEntry bool
	}{
		{name: "kill succeeded", wantEntry: false},
		{name: "kill failed, session still alive", killErr: errors.New("permission denied"), alive: true, wantEntry: true},
		{name: "kill failed, session already gone", killErr: errors.New("can't find session"), wantEntry: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			registry.SetDirForTest(t.TempDir())
			t.Cleanup(func() { registry.SetDirForTest("") })
			if err := registry.Register(registry.Entry{SessionName: "agentctl-p", RuntimeDir: "/p/.agentctl"}); err != nil {
				t.Fatal(err)
			}
			deregisterKilled("agentctl-p", tt.killErr, func(string) bool { return tt.alive })
			if _, ok := registry.Get("agentctl-p"); ok != tt.wantEntry {
				t.Errorf("entry present = %v, want %v", ok, tt.wantEntry)
			}
		})
	}
}
