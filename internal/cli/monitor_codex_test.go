package cli

import (
	"testing"

	"github.com/blsmth/agentctl/internal/logstream"
)

// TestUpdateMetrics_CodexRollout: a Codex session's tokens, model and context
// % come from its rollout. The window is the one Codex reports (258400), not
// the registry's, and the percentage is the last request's whole prompt.
func TestUpdateMetrics_CodexRollout(t *testing.T) {
	inst := &instanceState{
		instance:     "codex-tester",
		stream:       logstream.NewStream("../transcript/testdata/codex-rollout.jsonl"),
		usage:        &logstream.UsageAccumulator{},
		stateTracker: &logstream.StateTracker{},
	}
	inst.stream.Subscribe(inst.usage)
	inst.stream.Subscribe(inst.stateTracker)
	(&monitorModel{}).updateMetrics(inst, "@1")

	if inst.lastModelName != "gpt-6.3-astra" || inst.lastTurnInput != 12881 || inst.turnCount != 8 {
		t.Errorf("model %q last input %d turns %d", inst.lastModelName, inst.lastTurnInput, inst.turnCount)
	}
	if want := 12881 * 100 / 258400; inst.lastCtxPct != want || want != 4 {
		t.Errorf("ctx%% = %d, want %d", inst.lastCtxPct, want)
	}
	if got := logContextWindow(inst); got != 258400 {
		t.Errorf("logContextWindow = %d", got)
	}
	if logContextWindow(&instanceState{}) != 0 || logContextWindow(nil) != 0 {
		t.Error("logContextWindow of an instance with no log must be 0")
	}
}
