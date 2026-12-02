package tmux

import (
	"slices"
	"testing"
)

func TestNewSessionArgsPinsDir(t *testing.T) {
	for _, tc := range []struct {
		name, instance string
		wantEnv        bool
	}{
		{"no instance", "", false},
		{"instance", "dev", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := newSessionArgs("/work/proj", tc.instance)
			i := slices.Index(args, "-c")
			if i < 0 || i+1 >= len(args) || args[i+1] != "/work/proj" {
				t.Fatalf("args %v lack -c /work/proj", args)
			}
			if got := slices.Contains(args, "AGENTCTL_INSTANCE=dev"); got != tc.wantEnv {
				t.Errorf("instance env present = %v, want %v (%v)", got, tc.wantEnv, args)
			}
		})
	}
}
