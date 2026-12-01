package fleet

import (
	"github.com/blsmth/agentctl/internal/harness"
	"github.com/blsmth/agentctl/internal/panestate"
)

// PaneVerdict is what a pane's visible contents say the agent is doing, as
// opposed to what windowstate claims. When the two disagree, the pane wins.
//
// The classification predicate itself lives in internal/panestate so
// internal/tmux can share it (fleet imports tmux, so the reverse import would
// be a cycle). This type is a thin fleet-facing wrapper over it.
type PaneVerdict int

const (
	// PaneUnknown means the pane could not be read or matched no rule.
	PaneUnknown = PaneVerdict(panestate.Unknown)
	// PaneAwaitingInput means a permission/confirmation dialog is on screen.
	PaneAwaitingInput = PaneVerdict(panestate.AwaitingInput)
	// PaneBusy means the agent is mid-turn.
	PaneBusy = PaneVerdict(panestate.Busy)
	// PaneIdle means the agent finished its turn and is sitting at a prompt.
	PaneIdle = PaneVerdict(panestate.Idle)
	// PaneDead means the agent program exited and the window shows the
	// launch script's "Launch failed" screen.
	PaneDead = PaneVerdict(panestate.Dead)
)

// String returns a lowercase, stable name suitable for JSON and table output.
func (v PaneVerdict) String() string { return panestate.Verdict(v).String() }

// ClassifyPane derives a verdict from captured pane text. See
// panestate.Classify.
func ClassifyPane(text string) PaneVerdict {
	if _, dead := panestate.LaunchFailed(text); dead {
		return PaneDead
	}
	return PaneVerdict(panestate.Classify(text))
}

// PromptCount returns the number of "❯" prompt lines in the pane. See
// panestate.PromptCount.
func PromptCount(text string) int { return panestate.PromptCount(text) }

// AgreesWith reports whether a pane verdict is consistent with a windowstate
// state string ("working", "blocked", "idle"). Used to flag the disagreements
// worth a human's attention rather than printing both and leaving the reader
// to diff them.
func (v PaneVerdict) AgreesWith(recorded string) bool {
	switch v {
	case PaneAwaitingInput:
		return recorded == "blocked"
	case PaneBusy:
		return recorded == "working"
	case PaneIdle:
		return recorded == "idle" || recorded == ""
	case PaneDead:
		return false // no recorded state means "the program is gone"
	}
	return true // Unknown never contradicts anything.
}

// ClassifyPaneFor classifies pane text with the reader of the named harness
// ("" = claude). A harness agentctl cannot read (pi) yields PaneUnknown, so
// `status --verify` falls back to the recorded state instead of misreading.
// The launch script's failure screen is agentctl's own text, so PaneDead is
// read for every harness.
func ClassifyPaneFor(harnessName, text string) PaneVerdict {
	if _, dead := panestate.LaunchFailed(text); dead {
		return PaneDead
	}
	return PaneVerdict(harness.For(harnessName).ClassifyPane(text))
}

// InputBoxPromptCount returns the "❯" lines inside the input box only. See
// panestate.InputBoxPromptCount.
func InputBoxPromptCount(text string) int { return panestate.InputBoxPromptCount(text) }

// StagedInput reports unsubmitted text in the input box of a non-busy pane.
// See panestate.StagedInput.
func StagedInput(text string) bool { return panestate.StagedInput(text) }
