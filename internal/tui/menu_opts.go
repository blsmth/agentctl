package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/blsmth/agentctl/internal/harness"
	"github.com/blsmth/agentctl/internal/launchopts"
	"github.com/blsmth/agentctl/internal/sessions"
	"github.com/blsmth/agentctl/internal/tokens"
)

// backendAnthropic is the first entry of the backend selector: no backend,
// plain Claude Code against Anthropic.
const backendAnthropic = launchopts.BackendAnthropic

// modelOpt is one entry of the model selector.
type modelOpt = launchopts.ModelChoice

// agentOpts is the editable launch configuration for the highlighted agent.
type agentOpts struct {
	agent     string
	harness   string   // selected entry of harnessChoices
	backends  []string // backendAnthropic first, then configured names (sorted)
	backend   string   // selected entry of backends
	model     string   // selected model value
	effort    string
	dir       string
	worktree  bool
	defaultBE string // backends entry the agent config selects
}

// inputs gathers the pure choice inputs for a from config and the fetched
// model lists.
func (m MenuModel) inputs(a MenuAgent) launchopts.Inputs {
	in := launchopts.Inputs{
		AgentBackend: a.Backend,
		AgentModel:   a.Model,
		AgentEffort:  a.Effort,
		Backends:     launchopts.SpecsFromConfig(m.cfg.Backends),
		AnthropicIDs: launchopts.AnthropicIDNotes(),
		NousModels:   m.nousModels(),
		OllamaModels: map[string][]string{},
	}
	for be, st := range m.ollama {
		if st != nil && st.done && st.err == nil {
			in.OllamaModels[be] = st.models
		}
	}
	return in
}

// newAgentOpts prefills the options for a from its effective config.
func (m MenuModel) newAgentOpts(a MenuAgent) agentOpts {
	in := m.inputs(a)
	names, def := in.BackendNames()
	h := agentHarness(a)
	model := in.DefaultModel(def)
	if h == harness.Codex {
		model = codexDefaultModel(a)
	}
	return agentOpts{
		agent:     a.Name,
		harness:   h,
		backends:  names,
		defaultBE: def,
		backend:   def,
		model:     model,
		effort:    in.DefaultEffort(),
		dir:       a.Dir,
		worktree:  true,
	}
}

// defaultModel is the model the agent would run on the given backend.
func (m MenuModel) defaultModel(a MenuAgent, backend string) string {
	return m.inputs(a).DefaultModel(backend)
}

// agentHarness is the harness a plain launch of a runs on: what
// harness.Resolve picks from the agent's configured harness (an unknown name
// falls back to the default; the launch itself reports it).
func agentHarness(a MenuAgent) string {
	if h, err := harness.Resolve("", a.Harness, ""); err == nil {
		return h.Name()
	}
	return harness.Default
}

// codexDefaultModel is the model a plain Codex launch of a uses: the agent's
// own model when Codex can run it, else launchopts.Inherit so Codex keeps its
// own default (a Claude model is dropped, and so is a model of a backend
// Codex cannot use).
func codexDefaultModel(a MenuAgent) string {
	if a.Backend == "" && a.Model != "" && !harness.IsClaudeModel(a.Model) {
		return a.Model
	}
	return launchopts.Inherit
}

// harnessModelDefault is the model value the form starts from for harness h.
func (m MenuModel) harnessModelDefault(a MenuAgent, h, backend string) string {
	if h == harness.Codex {
		return codexDefaultModel(a)
	}
	return m.defaultModel(a, backend)
}

// setHarness switches the form to harness h. A model still at the old
// harness's default moves to the new one's; a model the user chose is kept
// unless it cannot run there (a Claude model on Codex).
func (m MenuModel) setHarness(a MenuAgent, h string) (tea.Model, tea.Cmd) {
	old := m.opts.harness
	atDefault := m.opts.model == m.harnessModelDefault(a, old, m.opts.backend)
	m.opts.harness = h
	if atDefault || (h == harness.Codex && harness.IsClaudeModel(m.opts.model)) {
		m.opts.model = m.harnessModelDefault(a, h, m.opts.backend)
	}
	m.errMsg = ""
	return m, m.fetchCmds()
}

// resultHarness is the Request.Harness for the current selection: "" while it
// is the agent's own harness, else the explicit name (so choosing claude for
// an agent configured for codex is sent as an override).
func (m MenuModel) resultHarness(a MenuAgent) string {
	if m.opts.harness == agentHarness(a) {
		return ""
	}
	return m.opts.harness
}

// isNous reports whether the named backend is a Nous Portal backend.
func (m MenuModel) isNous(backend string) bool {
	b, ok := m.cfg.Backends[backend]
	return ok && b.IsNous()
}

// nousModels returns the cached Nous catalog ids.
func (m MenuModel) nousModels() []string {
	if m.cfg.NousModels != nil {
		return m.cfg.NousModels()
	}
	return tokens.CatalogModelIDs()
}

// modelChoices lists the selectable models for the current backend. The
// default entry comes first.
func (m MenuModel) modelChoices() []modelOpt {
	a, ok := m.current()
	if !ok {
		return nil
	}
	if m.opts.harness == harness.Codex {
		// Codex picks from its own catalog: inherit, the agent's own model,
		// and whatever is typed in the picker.
		def := codexDefaultModel(a)
		out := []modelOpt{{Value: def, Default: true}}
		if def != launchopts.Inherit {
			out = append(out, modelOpt{Value: launchopts.Inherit})
		}
		return out
	}
	return m.inputs(a).ModelChoices(m.opts.backend)
}

// resultModel is the Request.Model for the current selection: "" lets the
// agent config / backend decide.
func (m MenuModel) resultModel(a MenuAgent) string {
	if m.opts.harness == harness.Codex {
		if m.opts.model == codexDefaultModel(a) {
			return ""
		}
		return m.opts.model
	}
	return m.inputs(a).ResultModel(m.opts.backend, m.opts.model)
}

// resultBackend is the Request.Backend for the current selection.
func (m MenuModel) resultBackend(a MenuAgent) string {
	if m.opts.harness == harness.Codex {
		return "" // Codex rejects an explicit backend and uses its own login
	}
	return m.inputs(a).ResultBackend(m.opts.backend)
}

// resultEffort is the Request.Effort for the current selection.
func (m MenuModel) resultEffort(a MenuAgent) string {
	return m.inputs(a).ResultEffort(m.opts.effort)
}

// effortOptions lists the effort values, adding a configured value outside the
// standard set so the default stays selectable.
func (m MenuModel) effortOptions() []string {
	a, _ := m.current()
	return m.inputs(a).EffortOptions()
}

// validateModel applies the launch-time rules to a model value for backend:
// charset, and for nous an explicit model must be a provider/model slug
// (mirrors launchopts.ResolveBackend).
func (m MenuModel) validateModel(backend, value string) error {
	if value == "" || value == launchopts.Inherit {
		return nil
	}
	if !launchopts.ValidModel(value) {
		return fmt.Errorf("model %q has invalid characters", value)
	}
	if m.opts.harness == harness.Codex {
		if harness.IsClaudeModel(value) {
			return fmt.Errorf("model %q is a Claude model; Codex cannot run it (pick inherit or a Codex model)", value)
		}
		return nil
	}
	if m.isNous(backend) && !strings.Contains(value, "/") {
		return fmt.Errorf("model %q is not a Nous model slug (expected provider/model, e.g. %s)", value, m.cfg.Backends[backend].Model)
	}
	return nil
}

// validate checks the whole selection before launch and returns the options
// field the first error belongs to.
func (m MenuModel) validate(a MenuAgent) (optField, error) {
	if ok, known := m.harnessOK[m.opts.harness]; known && !ok {
		return fHarness, fmt.Errorf("%s not installed", m.opts.harness)
	}
	if strings.TrimSpace(m.opts.dir) == "" {
		return fDir, fmt.Errorf("working directory is empty")
	}
	if err := launchopts.ValidateEffort(m.opts.effort); err != nil {
		return fEffort, err
	}
	if rm := m.resultModel(a); rm != "" {
		return fModel, m.validateModel(m.opts.backend, rm)
	}
	return fModel, nil
}

// preflightHarness mirrors the launch's own check that the harness's program
// is installed.
func (m MenuModel) preflightHarness(name string) error {
	if m.cfg.Preflight != nil {
		return m.cfg.Preflight(name)
	}
	h, err := harness.Lookup(name)
	if err != nil {
		return err
	}
	return harness.Preflight(h)
}

// expandHome expands a leading "~" in dir.
func expandHome(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(dir, "~"))
		}
	}
	return dir
}

// modelWarning explains why the selected Ollama model may not launch.
func (m MenuModel) modelWarning() string {
	if m.opts.harness == harness.Codex {
		return ""
	}
	be := m.opts.backend
	b, ok := m.cfg.Backends[be]
	if !ok || be == backendAnthropic || b.IsNous() {
		return ""
	}
	st := m.ollama[be]
	if st == nil || !st.done || st.err != nil {
		return ""
	}
	for _, id := range st.models {
		if launchopts.SameModel(id, m.opts.model) {
			return ""
		}
	}
	return fmt.Sprintf("%s is not on the server; launch preflight will fail", m.opts.model)
}

// billingFor classifies the billing of model on backend and returns the
// model id to price ("" when there is nothing to look up).
func (m MenuModel) billingFor(be, model string) (sessions.Billing, string) {
	var class sessions.Billing
	lookup := model
	if be == backendAnthropic {
		if model == launchopts.Inherit {
			lookup = ""
		}
		if lookup == "" || !strings.Contains(lookup, "/") {
			class = sessions.BillingSub
		}
		return class, lookup
	}
	return sessions.ClassifyBilling(model, be, m.cfg.Backends), lookup
}

// priceHint describes cost for the selected model: per-MTok price and billing
// class. Unknown prices are reported as unknown, never guessed.
func (m MenuModel) priceHint() string {
	if m.opts.harness == harness.Codex {
		return "billed through the codex login"
	}
	class, lookup := m.billingFor(m.opts.backend, m.opts.model)
	label := class.String()
	switch class {
	case sessions.BillingFree:
		return "$0 · free (local)"
	case sessions.BillingUnknown:
		label = "billing unknown"
	}
	if lookup != "" {
		if p := tokens.Lookup(lookup); p.Source != "family" && p.HasPricing() && p.Known {
			return fmt.Sprintf("$%s in / $%s out per MTok · %s", priceNum(p.Pricing.InputPerMTok), priceNum(p.Pricing.OutputPerMTok), label)
		}
	}
	return "price unknown · " + label
}

// priceShort is the compact per-row price of the model picker: "free",
// "sub" (covered by a subscription), "$in/$out" per MTok, or "" when unknown.
func (m MenuModel) priceShort(be, model string) string {
	if m.opts.harness == harness.Codex {
		return ""
	}
	class, lookup := m.billingFor(be, model)
	if class == sessions.BillingFree {
		return "free"
	}
	if lookup != "" {
		if p := tokens.Lookup(lookup); p.Source != "family" && p.HasPricing() && p.Known {
			return "$" + priceNum(p.Pricing.InputPerMTok) + "/$" + priceNum(p.Pricing.OutputPerMTok)
		}
	}
	if class == sessions.BillingSub {
		return "sub"
	}
	return ""
}

// priceNum formats a $/MTok figure compactly.
func priceNum(v float64) string {
	s := fmt.Sprintf("%.2f", v)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	if s == "" {
		return "0"
	}
	return s
}

// harnessChoices lists the harnesses a new agent can run on, Claude first.
func harnessChoices() []string {
	out := []string{harness.Default}
	for _, n := range harness.Names() {
		if n != harness.Default {
			out = append(out, n)
		}
	}
	return out
}
