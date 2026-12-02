package cmd

import (
	"errors"
	"strings"
	"testing"
)

func TestEnsureSessionAt(t *testing.T) {
	const dir = "/work/proj"
	for _, tc := range []struct {
		name      string
		exists    bool
		path      string
		startErr  error
		wantStart bool
		wantErr   string
	}{
		{"starts a missing session in the project dir", false, "", nil, true, ""},
		{"start failure is wrapped", false, "", errors.New("boom"), true, "starting session agentctl-proj"},
		{"existing session in the dir is reused", true, dir, nil, false, ""},
		{"existing session of another dir is refused", true, "/home/u/.local/state/agentctl/cron", nil, false, "already belongs to /home/u/.local/state/agentctl/cron"},
		{"existing session with unknown dir is refused", true, "", nil, false, "directory is unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var startedIn string
			started := false
			err := ensureSessionAt("agentctl-proj", dir,
				func() bool { return tc.exists },
				func(string) string { return tc.path },
				func(d string) error { started, startedIn = true, d; return tc.startErr })
			if started != tc.wantStart {
				t.Errorf("started = %v, want %v", started, tc.wantStart)
			}
			if started && startedIn != dir {
				t.Errorf("started in %q, want %q", startedIn, dir)
			}
			if tc.wantErr == "" && err != nil {
				t.Fatalf("err = %v", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}
