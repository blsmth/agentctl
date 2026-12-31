package cmd

import (
	"testing"

	"github.com/blsmth/agentctl/internal/dispatch"
	"github.com/blsmth/agentctl/internal/paths"
	"github.com/blsmth/agentctl/internal/sessionname"
)

func TestResumeSessionName(t *testing.T) {
	defer dispatch.SetRandomWordsForTest(func() string { return "jolly-clarke" })()
	paths.Init(t.TempDir())
	if err := sessionname.Record("sid-worktree", "agent-go-engineer-issue-42"); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name      string
		sessionID string
		want      string
	}{
		{"recorded name is reused verbatim", "sid-worktree", "agent-go-engineer-issue-42"},
		{"legacy session derives agent-project", "sid-legacy", "go-engineer-proj-jolly-clarke"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := resumeSessionName("go-engineer", "", tt.sessionID, "/r/proj", "jolly-clarke"); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestResumeNick(t *testing.T) {
	defer dispatch.SetRandomWordsForTest(func() string { return "tidy-tulip" })()
	paths.Init(t.TempDir())
	for sid, n := range map[string]string{"sid-nick": "proud-raven", "sid-live": "warm-wren"} {
		if err := sessionname.RecordNick(sid, n); err != nil {
			t.Fatal(err)
		}
	}
	if err := sessionname.Record("sid-legacy-name", "brandon-proj-3-calm-cedar"); err != nil {
		t.Fatal(err)
	}
	live := map[string]bool{"warm-wren": true}
	tests := []struct{ name, sessionID, want string }{
		{"recorded nick is kept", "sid-nick", "proud-raven"},
		{"recorded nick a live window holds is replaced", "sid-live", "tidy-tulip"},
		{"nick derived from a recorded pre-nick name", "sid-legacy-name", "calm-cedar"},
		{"unknown session gets a fresh one", "sid-unknown", "tidy-tulip"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := resumeNick(tt.sessionID, live); got != tt.want {
				t.Errorf("resumeNick = %q, want %q", got, tt.want)
			}
		})
	}
}
