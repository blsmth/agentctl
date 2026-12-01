package improve

import (
	"testing"

	"github.com/blsmth/agentctl/internal/dispatch"
)

func TestImproveSessionName(t *testing.T) {
	defer dispatch.SetRandomWordsForTest(func() string { return "jolly-clarke" })()
	tests := []struct{ name, project, work, want string }{
		{"uses project root, not .claude/agents dir", "/r/proj", "/r/proj/.claude/agents", "go-engineer-improve-proj-jolly-clarke"},
		{"falls back to workDir", "", "/r/other", "go-engineer-improve-other-jolly-clarke"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := improveSessionName("go-engineer", tt.project, tt.work); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
