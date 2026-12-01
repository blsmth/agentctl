package launchwatch

import (
	"errors"
	"slices"
	"testing"
)

func TestStart(t *testing.T) {
	tests := []struct {
		name     string
		windowID string
		want     []string
	}{
		// Every harness is watched: any agent program can fail to start.
		{name: "window", windowID: "@7", want: []string{"@7"}},
		{name: "no window (no tmux)", windowID: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			restore := SetSpawnForTest(func(windowID string) error {
				got = append(got, windowID)
				return nil
			})
			defer restore()
			Start(tt.windowID)
			if !slices.Equal(got, tt.want) {
				t.Errorf("spawned %v, want %v", got, tt.want)
			}
		})
	}
}

// A spawn failure is logged, never returned or fatal.
func TestStartSpawnFailure(t *testing.T) {
	defer SetSpawnForTest(func(string) error { return errors.New("boom") })()
	Start("@7")
}

// The default spawn refuses to fork inside a test binary, so a launch test
// that forgot to stub it cannot start watchers (or re-run the suite).
func TestDefaultSpawnRefusesInTests(t *testing.T) {
	if err := spawnFn("@7"); !errors.Is(err, errTestSpawn) {
		t.Fatalf("default spawn in a test binary = %v, want errTestSpawn", err)
	}
}
