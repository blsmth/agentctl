package logstream

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const codexRollout = "../transcript/testdata/codex-rollout.jsonl"

// TestCodexRolloutThroughStream feeds the scrubbed codex 0.178 rollout through
// the same stream, accumulator and state tracker the monitor runs, growing the
// file the way Codex does: the last line is half written at first.
func TestCodexRolloutThroughStream(t *testing.T) {
	data, err := os.ReadFile(codexRollout)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(strings.TrimRight(string(data), "\n"), "\n")
	path := filepath.Join(t.TempDir(), "rollout-2026-12-17T09-48-46-01a2847a-2187-78f1-96c5-e1d6773a281a.jsonl")
	s := NewStream(path)
	u, st := &UsageAccumulator{}, &StateTracker{}
	s.Subscribe(u)
	s.Subscribe(st)

	if n := s.Tick(); n != 0 { // the rollout does not exist yet (SessionStart is lazy)
		t.Fatalf("Tick on a missing rollout delivered %d entries", n)
	}
	body := strings.Join(lines[:len(lines)-1], "\n") + "\n" + lines[len(lines)-1][:20] // a partial last line
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	s.Tick()
	if err := os.WriteFile(path, append([]byte(strings.Join(lines, "\n")), '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	s.Tick()

	if u.TurnCount != 8 || u.ModelName != "gpt-6.3-astra" || u.ContextWindow != 258400 {
		t.Errorf("turns %d model %q window %d", u.TurnCount, u.ModelName, u.ContextWindow)
	}
	// Cumulative 100873 input (97827 cached), 316 output: counted once.
	if u.InputTokens != 100873 || u.CacheReadTokens != 97827 || u.OutputTokens != 316 {
		t.Errorf("input %d cache read %d output %d", u.InputTokens, u.CacheReadTokens, u.OutputTokens)
	}
	// Context fill is the last request's whole prompt.
	if u.LastTurnInput != 12881 || u.LastTurnCacheRead != 12791 || u.LastTurnOutput != 51 {
		t.Errorf("last request: input %d cache read %d output %d", u.LastTurnInput, u.LastTurnCacheRead, u.LastTurnOutput)
	}
	// The usage record that ends a request does not wipe what the agent was doing.
	if st.ToolName != "Bash" || st.ToolDetail != "sleep 30" {
		t.Errorf("state tracker: tool %q detail %q", st.ToolName, st.ToolDetail)
	}
}

// TestStateTrackerIgnoresUsageOnlyRecord: an assistant record with usage and
// no content leaves the last tool and text alone.
func TestStateTrackerIgnoresUsageOnlyRecord(t *testing.T) {
	st := &StateTracker{}
	st.OnEntry(Entry{Type: "assistant", Content: []ContentBlock{{Type: "text", Text: "hello"}}})
	st.OnEntry(Entry{Type: "assistant", Usage: &Usage{InputTokens: 1}})
	if st.LastText != "hello" || st.LastType != "assistant" {
		t.Errorf("state = %+v", st)
	}
}
