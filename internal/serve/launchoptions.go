package serve

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/blsmth/agentctl/internal/claudehome"
	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/dispatch"
	"github.com/blsmth/agentctl/internal/harness"
	"github.com/blsmth/agentctl/internal/launchopts"
	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/tokens"
)

const (
	// ollamaFetchTimeout bounds the live model list fetch of one request.
	ollamaFetchTimeout = 3 * time.Second
	// ollamaCacheTTL is how long a fetched list is reused per backend;
	// ollamaErrorTTL is the shorter reuse of a failure.
	ollamaCacheTTL = 60 * time.Second
	ollamaErrorTTL = 10 * time.Second
)

// LaunchConfig is the configuration a launch-options answer is built from,
// read for one project session and agent.
type LaunchConfig struct {
	Backends     map[string]config.BackendConfig
	AgentBackend string
	AgentModel   string
	AgentEffort  string
	// AgentHarness is the agent's configured harness name: agents.<name>.harness,
	// else its frontmatter's (harness.Resolve's precedence). "" or an unknown
	// name launches on harness.Default.
	AgentHarness string
	NousModels   []string
	// Accounts are the configured account names, sorted. Empty when none.
	Accounts []string
	// AgentAccount is agents.<name>.account, AccountRules and DefaultAccount
	// the rest of the resolution chain an unpinned launch follows.
	AgentAccount   string
	AccountRules   []config.AccountRule
	DefaultAccount string
}

// LaunchConfigSource reads the effective launch configuration of agent in a
// session's project (projectDir, where project agent definitions are found).
type LaunchConfigSource interface {
	LaunchConfig(session, runtimeDir, agent, projectDir string) (LaunchConfig, error)
}

// OllamaLister lists an Ollama backend's live models.
type OllamaLister func(ctx context.Context, b config.BackendConfig) ([]string, error)

// configLaunchSource reads the real config under the project's session.
type configLaunchSource struct{}

func (configLaunchSource) LaunchConfig(session, runtimeDir, agent, projectDir string) (LaunchConfig, error) {
	var out LaunchConfig
	err := withSession(session, runtimeDir, func() error {
		cfg := config.Load()
		ac := cfg.ForAgent(agent)
		// Resolved exactly as the launch does (config, then frontmatter); an
		// unknown configured name is kept so the default falls back to
		// harness.Default, as the launch popup shows it.
		hName := ac.Harness
		if hName == "" {
			if h, err := dispatch.ResolveHarness(cfg, agent, "", projectDir); err == nil {
				hName = h.Name()
			}
		}
		out = LaunchConfig{
			Backends:     cfg.Backends,
			AgentBackend: ac.Backend,
			AgentModel:   ac.Model,
			AgentEffort:  ac.EffortLevel,
			AgentHarness: hName,
			NousModels:   tokens.CatalogModelIDs(),

			AgentAccount:   ac.Account,
			AccountRules:   cfg.AccountRules,
			DefaultAccount: cfg.DefaultAccount,
		}
		for name := range cfg.Accounts {
			out.Accounts = append(out.Accounts, name)
		}
		sort.Strings(out.Accounts)
		return nil
	})
	return out, err
}

type ollamaEntry struct {
	models []string
	err    string
	at     time.Time
}

// ollamaCache fetches and caches Ollama model lists per backend.
type ollamaCache struct {
	list OllamaLister
	now  func() time.Time

	mu sync.Mutex
	m  map[string]ollamaEntry
}

func (c *ollamaCache) lookup(key string) (ollamaEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[key]
	if !ok {
		return ollamaEntry{}, false
	}
	ttl := ollamaCacheTTL
	if e.err != "" {
		ttl = ollamaErrorTTL
	}
	return e, c.now().Sub(e.at) < ttl
}

func (c *ollamaCache) store(key string, e ollamaEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = make(map[string]ollamaEntry)
	}
	e.at = c.now()
	c.m[key] = e
}

// models returns the backend's model list, or an error message. It never
// blocks longer than ollamaFetchTimeout, even if the lister ignores its
// context.
func (c *ollamaCache) models(name string, b config.BackendConfig) ([]string, string) {
	key := name + "\x00" + b.BaseURL
	if e, fresh := c.lookup(key); fresh {
		return e.models, e.err
	}
	ctx, cancel := context.WithTimeout(context.Background(), ollamaFetchTimeout)
	defer cancel()
	type result struct {
		models []string
		err    error
	}
	ch := make(chan result, 1)
	go func() {
		m, err := c.list(ctx, b)
		ch <- result{m, err}
	}()
	var e ollamaEntry
	select {
	case r := <-ch:
		if r.err != nil {
			logging.Warn("serve: listing models of backend %s: %v", name, r.err)
			e.err = "the model list could not be fetched"
		} else {
			e.models = r.models
		}
	case <-ctx.Done():
		logging.Warn("serve: listing models of backend %s: timed out", name)
		e.err = "the model list fetch timed out"
	}
	c.store(key, e)
	return e.models, e.err
}

// launchChoices is the shared view of the options one agent in one project
// offers, used by GET /v1/launch-options and to validate POST /v1/dispatch.
type launchChoices struct {
	in launchopts.Inputs
	// accounts and defaultAccount are the configured account names and the
	// one an unpinned launch in the requested project would use.
	accounts       []string
	defaultAccount string
	// listErrors maps an Ollama backend whose list could not be fetched to
	// the reason.
	listErrors map[string]string
}

func (s *Server) launchChoices(session, runtimeDir, agent, projectDir string) (launchChoices, error) {
	lc, err := s.launchCfg.LaunchConfig(session, runtimeDir, agent, projectDir)
	if err != nil {
		return launchChoices{}, err
	}
	in := launchopts.Inputs{
		AgentBackend: lc.AgentBackend,
		AgentModel:   lc.AgentModel,
		AgentEffort:  lc.AgentEffort,
		AgentHarness: lc.AgentHarness,
		Backends:     launchopts.SpecsFromConfig(lc.Backends),
		AnthropicIDs: launchopts.AnthropicIDNotes(),
		NousModels:   lc.NousModels,
		OllamaModels: map[string][]string{},
	}
	out := launchChoices{in: in, listErrors: map[string]string{}, accounts: lc.Accounts, defaultAccount: resolveDefaultAccount(lc, projectDir)}
	var wg sync.WaitGroup
	var mu sync.Mutex
	for name, b := range lc.Backends {
		if b.IsNous() {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			models, msg := s.ollama.models(name, b)
			mu.Lock()
			defer mu.Unlock()
			if msg != "" {
				out.listErrors[name] = msg
			} else {
				in.OllamaModels[name] = models
			}
		}()
	}
	wg.Wait()
	return out, nil
}

// resolveDefaultAccount is the account a launch with no pin runs under:
// the agent's own, then the account_rules match for the project, then
// default_account. "" when no accounts are configured or none applies.
func resolveDefaultAccount(lc LaunchConfig, projectDir string) string {
	if len(lc.Accounts) == 0 {
		return ""
	}
	if lc.AgentAccount != "" {
		return lc.AgentAccount
	}
	if r := claudehome.MatchRule(lc.AccountRules, projectDir); r != "" {
		return r
	}
	return lc.DefaultAccount
}

type launchBackend struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Default bool   `json:"default"`
}

type launchModels struct {
	Models         []launchopts.ModelChoice `json:"models"`
	ModelListError string                   `json:"model_list_error,omitempty"`
}

// launchHarness is one entry of the harness selector.
type launchHarness struct {
	Name    string `json:"name"`
	Default bool   `json:"default"`
	// Installed is false when the harness's program is missing on this
	// machine; Note then says what to do. A dispatch on it is refused.
	Installed bool   `json:"installed"`
	Note      string `json:"note,omitempty"`
	// Backends is whether the backend choice applies (false on codex, which
	// uses its own login: the backend is ignored).
	Backends bool `json:"backends"`
	// Models is the model list on a harness without backends, default
	// first; omitted when models[backend] applies.
	Models []launchopts.ModelChoice `json:"models,omitempty"`
}

type launchDefaults struct {
	// Harness is the agent's own harness (no override).
	Harness string `json:"harness"`
	Backend string `json:"backend"`
	Model   string `json:"model"`
	Effort  string `json:"effort"`
	// Account is the resolved default account, omitted with no accounts.
	Account string `json:"account,omitempty"`
}

type launchOptionsBody struct {
	// Harnesses are the harnesses a launch can pick, claude first.
	Harnesses []launchHarness         `json:"harnesses"`
	Backends  []launchBackend         `json:"backends"`
	Models    map[string]launchModels `json:"models"`
	Efforts   []string                `json:"efforts"`
	Defaults  launchDefaults          `json:"defaults"`
	// Accounts are the configured account names; omitted when none, so a
	// client hides its Account field.
	Accounts []string `json:"accounts,omitempty"`
}

// body is the launch-options answer. notes maps each harness name to why it
// cannot launch ("" or absent = installed), from harnessNotes.
func (c launchChoices) body(notes map[string]string) launchOptionsBody {
	names, def := c.in.BackendNames()
	defH := c.in.DefaultHarness()
	b := launchOptionsBody{
		Models:  map[string]launchModels{},
		Efforts: c.in.EffortOptions(),
		Defaults: launchDefaults{
			Harness: defH,
			Backend: def, Model: c.in.DefaultModel(def), Effort: c.in.DefaultEffort(),
			Account: c.defaultAccount,
		},
		Accounts: c.accounts,
	}
	for _, h := range launchopts.HarnessChoices() {
		e := launchHarness{Name: h, Default: h == defH, Installed: notes[h] == "", Note: notes[h], Backends: launchopts.HasBackends(h)}
		if !e.Backends {
			e.Models = c.in.HarnessModelChoices(h, def)
		}
		b.Harnesses = append(b.Harnesses, e)
	}
	for _, n := range names {
		kind := "anthropic"
		switch {
		case n == launchopts.BackendAnthropic:
		case c.in.IsNous(n):
			kind = "nous"
		default:
			kind = "ollama"
		}
		b.Backends = append(b.Backends, launchBackend{Name: n, Kind: kind, Default: n == def})
		b.Models[n] = launchModels{Models: c.in.ModelChoices(n), ModelListError: c.listErrors[n]}
	}
	return b
}

// handleLaunchOptions answers GET /v1/launch-options?agent=&project_dir=,
// validating both exactly as POST /v1/dispatch does.
func (s *Server) handleLaunchOptions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	g, out, ok := s.dispatchTarget(q.Get("agent"), q.Get("project_dir"), nil)
	if !ok {
		writeError(w, out.status, out.code, out.msg)
		return
	}
	c, err := s.launchChoices(g.Session, g.RuntimeDir, q.Get("agent"), g.Dir)
	if err != nil {
		logging.Warn("serve: launch options: %v", err)
		writeError(w, http.StatusInternalServerError, codeInternal, "reading launch options")
		return
	}
	writeJSON(w, http.StatusOK, c.body(s.harnessNotes()))
}

// harnessInstallHint names what to install for a harness whose program is
// missing.
var harnessInstallHint = map[string]string{
	harness.Claude: "Claude Code",
	harness.Codex:  "Codex CLI",
	harness.Pi:     "pi",
}

// harnessNote is the reason a launch on harness name cannot run because its
// program is not installed.
func harnessNote(name string) string {
	hint := harnessInstallHint[name]
	if hint == "" {
		hint = name
	}
	if name == harness.Default {
		return fmt.Sprintf("%s not installed: install %s", name, hint)
	}
	return fmt.Sprintf("%s not installed: install %s or pick %s", name, hint, harness.Default)
}

// harnessNotes preflights every harness once and maps each one that cannot
// launch to its note.
func (s *Server) harnessNotes() map[string]string {
	out := map[string]string{}
	for _, h := range launchopts.HarnessChoices() {
		if err := s.harnessPreflight(h); err != nil {
			logging.Debug("serve: harness %s preflight: %v", h, err)
			out[h] = harnessNote(h)
		}
	}
	return out
}

// preflightHarness is the real harness check: the program is on PATH.
func preflightHarness(name string) error {
	h, err := harness.Lookup(name)
	if err != nil {
		return err
	}
	return harness.Preflight(h)
}
