package nick

import (
	"testing"
)

func TestPick(t *testing.T) {
	tests := []struct {
		name  string
		picks []string
		taken map[string]bool
		want  string
	}{
		{"first random pick is free", []string{"proud-raven"}, nil, "proud-raven"},
		{"taken picks are retried", []string{"proud-raven", "proud-raven", "warm-wren"}, map[string]bool{"proud-raven": true}, "warm-wren"},
		{"exhausted retries scan in order", []string{"proud-raven"}, map[string]bool{"proud-raven": true, "amber-acorn": true}, "amber-badger"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n := 0
			defer SetRandomForTest(func() string { p := tt.picks[n%len(tt.picks)]; n++; return p })()
			if got := Pick(tt.taken); got != tt.want {
				t.Errorf("Pick = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestPickEveryPairTaken: with all 2500 pairs live Pick still returns one
// (a collision beats a failed launch).
func TestPickEveryPairTaken(t *testing.T) {
	taken := map[string]bool{}
	for _, a := range adjectives {
		for _, n := range nouns {
			taken[a+"-"+n] = true
		}
	}
	if got := Pick(taken); !Valid(got) {
		t.Errorf("Pick = %q, want a valid pair", got)
	}
}

func TestRandomIsValid(t *testing.T) {
	for range 200 {
		if w := Random(); !Valid(w) {
			t.Fatalf("Random() = %q, not a valid pair", w)
		}
	}
}

func TestValid(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"proud-raven", true},
		{"zesty-zephyr", true},
		{"raven-proud", false},
		{"proud", false},
		{"proud-raven-x", false},
		{"5641d6c3", false},
		{"@12", false},
		{"%7", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := Valid(tt.in); got != tt.want {
			t.Errorf("Valid(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestDeriveAndOf(t *testing.T) {
	tests := []struct {
		name, stored, sessionName, want string
	}{
		{"legacy name ending in a pair", "", "brandon-agentctl-265-proud-raven", "proud-raven"},
		{"improve name", "", "go-engineer-improve-proj-warm-wren", "warm-wren"},
		{"hex tail is not a nick", "", "agent-code-reviewer-review-pr-573-5641d6c3", ""},
		{"worktree slug with no nick", "", "agent-go-engineer-issue-555", ""},
		{"bare pair is not derived", "", "proud-raven", ""},
		{"renamed session", "", "my-rename", ""},
		{"empty", "", "", ""},
		{"stored nick wins", "tidy-tulip", "brandon-agentctl-265-proud-raven", "tidy-tulip"},
		{"stored nick with a /renamed session", "tidy-tulip", "my-rename", "tidy-tulip"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Of(tt.stored, tt.sessionName); got != tt.want {
				t.Errorf("Of(%q, %q) = %q, want %q", tt.stored, tt.sessionName, got, tt.want)
			}
		})
	}
}
