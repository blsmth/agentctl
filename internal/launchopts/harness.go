package launchopts

import (
	"fmt"

	"github.com/blsmth/agentctl/internal/harness"
)

// The harness rules below are shared by the launch popup / hub (internal/tui)
// and the phone's dispatch route (internal/serve), so a pick means the same
// launch from either.

// AgentHarness is the harness a plain launch of an agent runs on, given its
// configured harness name (agents.<name>.harness, else its frontmatter): what
// harness.Resolve picks. An unknown name falls back to harness.Default; the
// launch itself reports it.
func AgentHarness(configured string) string {
	if h, err := harness.Resolve("", configured, ""); err == nil {
		return h.Name()
	}
	return harness.Default
}

// HarnessChoices lists the harnesses a new agent can run on, Claude first.
func HarnessChoices() []string {
	out := []string{harness.Default}
	for _, n := range harness.Names() {
		if n != harness.Default {
			out = append(out, n)
		}
	}
	return out
}

// HasBackends reports whether the backend choice applies on harness h. Codex
// uses its own login and rejects an explicit backend.
func HasBackends(h string) bool { return h != harness.Codex }

// DefaultHarness is the harness the agent runs on without an override.
func (in Inputs) DefaultHarness() string { return AgentHarness(in.AgentHarness) }

// CodexDefaultModel is the model a plain Codex launch of the agent uses: its
// own model when Codex can run it, else Inherit so Codex keeps its own
// default (a Claude model is dropped, and so is a model of a backend Codex
// cannot use).
func (in Inputs) CodexDefaultModel() string {
	if in.AgentBackend == "" && in.AgentModel != "" && !harness.IsClaudeModel(in.AgentModel) {
		return in.AgentModel
	}
	return Inherit
}

// HarnessDefaultModel is the model a launch on harness h and backend starts
// from.
func (in Inputs) HarnessDefaultModel(h, backend string) string {
	if h == harness.Codex {
		return in.CodexDefaultModel()
	}
	return in.DefaultModel(backend)
}

// HarnessModelChoices lists the selectable models on harness h and backend,
// default first. Codex picks from its own catalog, which agentctl does not
// know: the list is its default, Inherit, and whatever the user types.
func (in Inputs) HarnessModelChoices(h, backend string) []ModelChoice {
	if h != harness.Codex {
		return in.ModelChoices(backend)
	}
	def := in.CodexDefaultModel()
	out := []ModelChoice{{Value: def, Default: true}}
	if def != Inherit {
		out = append(out, ModelChoice{Value: Inherit})
	}
	return out
}

// HarnessResultModel is the dispatch Model for selecting model on harness h
// and backend: "" lets the agent config / backend decide.
func (in Inputs) HarnessResultModel(h, backend, model string) string {
	if h == harness.Codex {
		if model == in.CodexDefaultModel() {
			return ""
		}
		return model
	}
	return in.ResultModel(backend, model)
}

// HarnessResultBackend is the dispatch Backend for selecting backend on
// harness h. On a harness without backends it is always "": the selection is
// ignored, never sent.
func (in Inputs) HarnessResultBackend(h, backend string) string {
	if !HasBackends(h) {
		return ""
	}
	return in.ResultBackend(backend)
}

// ResultHarness is the dispatch Harness for selecting h: "" while it is the
// agent's own harness, else the explicit name (so choosing claude for an
// agent configured for codex is sent as an override).
func (in Inputs) ResultHarness(h string) string {
	if h == in.DefaultHarness() {
		return ""
	}
	return h
}

// CheckHarnessModel rejects a model harness h cannot run: a Claude model on
// Codex. "" and Inherit always pass.
func CheckHarnessModel(h, model string) error {
	if model == "" || model == Inherit {
		return nil
	}
	if h == harness.Codex && harness.IsClaudeModel(model) {
		return fmt.Errorf("model %q is a Claude model; Codex cannot run it (pick inherit or a Codex model)", model)
	}
	return nil
}
