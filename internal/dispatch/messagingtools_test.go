package dispatch

import (
	"errors"
	"regexp"
	"slices"
	"testing"

	"github.com/blsmth/agentctl/internal/agent"
	"github.com/blsmth/agentctl/internal/windowstate"
)

func TestMissingMessagingTools(t *testing.T) {
	tests := []struct {
		name string
		md   string
		want []string
	}{
		{"no tools line", "---\nname: a\n---\nbody", nil},
		{"both present", "---\nname: a\ntools: Read, Bash, SendMessage, ListAgents\n---\n", nil},
		{"neither present", "---\nname: a\ntools: Read, Bash\n---\n", []string{"SendMessage", "ListAgents"}},
		{"one missing", "---\nname: a\ntools: Read, SendMessage\n---\n", []string{"ListAgents"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fm, err := agent.ParseFrontmatter([]byte(tt.md))
			if err != nil {
				t.Fatal(err)
			}
			if got := missingMessagingTools(fm.Tools); !slices.Equal(got, tt.want) {
				t.Errorf("missingMessagingTools(%q) = %v, want %v", fm.Tools, got, tt.want)
			}
		})
	}
}

func TestSessionNameFor(t *testing.T) {
	defer SetRandomWordsForTest(func() string { return "jolly-clarke" })()
	tests := []struct {
		name                        string
		agent, instance, work, repo string
		worktree                    bool
		nick                        string
		want                        string
	}{
		{"worktree is slug plus nick", "go-engineer", "go-engineer:3", "/r/proj/.worktrees/agent-go-engineer-issue-42", "/r/proj", true, "proud-raven", "agent-go-engineer-issue-42-proud-raven"},
		{"first bare instance counts as 1", "brandon", "brandon", "/r/proj", "/r/proj", false, "proud-raven", "brandon-proj-1-proud-raven"},
		{"numbered bare instance", "brandon", "brandon:30", "/r/proj", "/r/proj", false, "proud-raven", "brandon-proj-30-proud-raven"},
		{"no instance omits the number", "go-engineer", "", "/r/proj", "/r/proj", false, "proud-raven", "go-engineer-proj-proud-raven"},
		{"worktree fell back to repo", "go-engineer", "go-engineer:2", "/r/proj", "/r/proj", true, "proud-raven", "go-engineer-proj-2-proud-raven"},
		{"no nick gets random words", "brandon", "brandon", "/r/proj", "/r/proj", false, "", "brandon-proj-1-jolly-clarke"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := SessionNameFor(tt.agent, tt.instance, tt.work, tt.repo, tt.worktree, tt.nick); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRandomWordsDefault(t *testing.T) {
	re := regexp.MustCompile(`^[a-z]+-[a-z]+$`)
	for range 200 {
		if w := randomWords(); !re.MatchString(w) {
			t.Fatalf("randomWords() = %q", w)
		}
	}
}

func TestOrchestratorFor(t *testing.T) {
	read := func(m map[string]windowstate.WindowState) func(string) (windowstate.WindowState, error) {
		return func(id string) (windowstate.WindowState, error) {
			ws, ok := m[id]
			if !ok {
				return windowstate.WindowState{}, errors.New("not found")
			}
			return ws, nil
		}
	}
	recs := map[string]windowstate.WindowState{
		"@26": {SessionID: "s26", SessionName: "brandon", SessionNameVerified: true, MainPane: "%5"},
		"@28": {SessionID: "s28", SessionName: "stale-name"},
		"@27": {SessionID: "s27"},
		"@1":  {State: "idle"}, // plain shell window: record, no Claude session
	}
	tests := []struct {
		name, window, env string
		want              Orchestrator
	}{
		{"tracked named", "@26", "", Orchestrator{WindowID: "@26", Pane: "%5", Name: "brandon"}},
		{"unverified name is dropped", "@28", "", Orchestrator{WindowID: "@28"}},
		{"tracked unnamed", "@27", "", Orchestrator{WindowID: "@27"}},
		{"tracked via env only", "@30", "env-sid", Orchestrator{WindowID: "@30"}},
		{"untracked shell window", "@1", "", Orchestrator{}},
		{"unknown window", "@99", "", Orchestrator{}},
		{"outside tmux", "", "", Orchestrator{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := orchestratorFor(tt.window, tt.env, read(recs)); got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestRestoreSessionName(t *testing.T) {
	taken := map[string]bool{}
	got := []string{
		RestoreSessionName("brandon-proj", "brandon", "brandon", "/r/proj", "amber-acorn", taken),
		RestoreSessionName("brandon-proj", "brandon", "brandon:2", "/r/proj", "bold-badger", taken),
		RestoreSessionName("brandon-proj", "brandon", "brandon:3", "/r/proj", "brave-beacon", taken),
	}
	want := []string{"brandon-proj-1-amber-acorn", "brandon-proj-2-bold-badger", "brandon-proj-3-brave-beacon"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("legacy[%d] = %q, want %q", i, got[i], want[i])
		}
	}
	taken = map[string]bool{}
	if g := RestoreSessionName("my-rename", "brandon", "brandon:2", "/r/proj", "calm-cedar", taken); g != "my-rename" {
		t.Errorf("renamed kept: got %q", g)
	}
	if g := RestoreSessionName("my-rename", "brandon", "brandon:3", "/r/proj", "crisp-cloud", taken); g != "brandon-proj-3-crisp-cloud" {
		t.Errorf("duplicate regenerated: got %q", g)
	}
	if g := RestoreSessionName("", "brandon", "brandon", "/r/proj", "calm-cedar", taken); g != "" {
		t.Errorf("empty stays empty: got %q", g)
	}
	if g := RestoreSessionName("brandon-proj-5-jolly-raven", "brandon", "brandon:5", "/r/proj", "jolly-raven", map[string]bool{}); g != "brandon-proj-5-jolly-raven" {
		t.Errorf("unique name kept: got %q", g)
	}
	// The recorded nick was taken by a live window: the kept name's tail
	// follows the new nick.
	if g := RestoreSessionName("agent-go-engineer-issue-42-jolly-raven", "go-engineer", "go-engineer", "/r/proj", "warm-wren", map[string]bool{}); g != "agent-go-engineer-issue-42-warm-wren" {
		t.Errorf("nick tail swapped: got %q", g)
	}
	// A name from before nicks (no valid pair at the end) is kept as is.
	if g := RestoreSessionName("agent-go-engineer-issue-42", "go-engineer", "go-engineer", "/r/proj", "warm-wren", map[string]bool{}); g != "agent-go-engineer-issue-42" {
		t.Errorf("pre-nick worktree name kept: got %q", g)
	}
}

func TestRestoreNick(t *testing.T) {
	defer SetRandomWordsForTest(func() string { return "proud-raven" })()
	tests := []struct {
		name        string
		recorded    string
		live, taken map[string]bool
		want        string
	}{
		{"free recorded nick is kept", "warm-wren", map[string]bool{"proud-owl": true}, nil, "warm-wren"},
		{"live recorded nick is replaced", "warm-wren", map[string]bool{"warm-wren": true}, nil, "proud-raven"},
		{"batch-taken recorded nick is replaced", "warm-wren", nil, map[string]bool{"warm-wren": true}, "proud-raven"},
		{"no recorded nick picks one", "", nil, nil, "proud-raven"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			taken := tt.taken
			if taken == nil {
				taken = map[string]bool{}
			}
			got := RestoreNick(tt.recorded, tt.live, taken)
			if got != tt.want {
				t.Errorf("RestoreNick = %q, want %q", got, tt.want)
			}
			if !taken[got] {
				t.Errorf("result %q not added to taken", got)
			}
		})
	}
}

// TestRestoreNickBatch restores two windows that recorded the same nick: the
// second gets a fresh one, never the first's.
func TestRestoreNickBatch(t *testing.T) {
	picks := []string{"warm-wren", "warm-wren", "tidy-tulip"}
	n := 0
	defer SetRandomWordsForTest(func() string { p := picks[n%len(picks)]; n++; return p })()
	taken := map[string]bool{}
	a := RestoreNick("warm-wren", nil, taken)
	b := RestoreNick("warm-wren", nil, taken)
	if a != "warm-wren" || b == "warm-wren" || b == "" {
		t.Errorf("batch nicks = %q, %q; want warm-wren then a different one", a, b)
	}
}

func TestPickNickAvoidsLive(t *testing.T) {
	picks := []string{"proud-raven", "proud-raven", "warm-wren"}
	n := 0
	defer SetRandomWordsForTest(func() string { p := picks[n%len(picks)]; n++; return p })()
	defer SetLiveNicksForTest(func() map[string]bool { return map[string]bool{"proud-raven": true} })()
	if got := PickNick(); got != "warm-wren" {
		t.Errorf("PickNick = %q, want warm-wren (proud-raven is live)", got)
	}
}
