package dispatch

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/blsmth/agentctl/internal/agent"
	"github.com/blsmth/agentctl/internal/claudehome"
	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/harness"
	"github.com/blsmth/agentctl/internal/hooks"
	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/paths"
	"github.com/blsmth/agentctl/internal/shellquote"
	"github.com/blsmth/agentctl/internal/tmux"
)

// resolveHarness picks the harness for launching agentName: override
// (dispatch --harness) > agents.<name>.harness > the agent's frontmatter
// harness > harness.Default. An unknown name is an error.
func resolveHarness(cfg *config.Config, agentName, override, workDir string) (harness.Harness, error) {
	fm := ""
	if override == "" && cfg.ForAgent(agentName).Harness == "" {
		fm = frontmatterHarnessFn(cfg, agentName, workDir)
	}
	h, err := harness.Resolve(override, cfg.ForAgent(agentName).Harness, fm)
	if err != nil {
		return nil, fmt.Errorf("agent %s: %w", agentName, err)
	}
	return h, nil
}

// frontmatterHarnessFn returns the harness named in agentName's definition
// frontmatter ("" when none or not found). A var for tests.
var frontmatterHarnessFn = frontmatterHarness

func frontmatterHarness(cfg *config.Config, agentName, workDir string) string {
	agents, err := agent.DiscoverAll(cfg, projectDirsForBodyResolve(cfg, workDir))
	if err != nil {
		return ""
	}
	for _, a := range agents {
		if a.Name == agentName {
			return a.Harness
		}
	}
	return ""
}

// ResolveHarness is resolveHarness for launch paths outside this package
// (improvement sessions, the sessions browser's resume).
func ResolveHarness(cfg *config.Config, agentName, override, workDir string) (harness.Harness, error) {
	return resolveHarness(cfg, agentName, override, workDir)
}

// modeDefaultModel is the mode's default model for h. Mode defaults are
// Claude model aliases ("sonnet"), which mean nothing to another harness's
// model resolution, so other harnesses keep their own default.
func modeDefaultModel(h harness.Harness, spec modeSpec) string {
	if h.Name() != harness.Claude {
		return ""
	}
	return spec.DefaultModel
}

// launchAccount is the account a launch runs under, plus the dispatching
// window's account it was resolved against.
type launchAccount struct {
	claudehome.Resolution
	parent string
}

// prepareAccountAndBackend resolves the Claude account and the backend for a
// launch and returns the env they add, plus the backend for PrepareWorkspace
// when the harness registers it itself. Account comes first: a nous
// preflight checks the account's own settings.json. It never falls back to
// another account on error.
//
// Harnesses without accounts (pi) skip them. An explicit --account for such
// a harness is an error (the user asked for something that cannot happen).
func prepareAccountAndBackend(cfg *config.Config, h harness.Harness, ac *config.AgentConfig, req Request, explicitModel, workDir string) (launchAccount, map[string]string, *harness.Backend, error) {
	env := map[string]string{}
	var acct launchAccount
	if h.Caps().Accounts {
		if !req.Detached && cfg.HasAccounts() {
			acct.parent = parentAccountFn()
		}
		res, err := resolveAccountFn(cfg, req.Account, req.AgentName, workDir, acct.parent)
		if err != nil {
			return acct, nil, nil, fmt.Errorf("resolving account: %w", err)
		}
		acct.Resolution = res
		ApplyAccountEnv(env, res)
	} else if req.Account != "" {
		return acct, nil, nil, fmt.Errorf("--account %q: the %s harness has no accounts", req.Account, h.Name())
	}
	hb, err := PrepareBackendFor(cfg, h, ac, req.Backend, explicitModel, workDir, env)
	if err != nil {
		return acct, nil, nil, err
	}
	return acct, env, hb, nil
}

// PrepareBackendFor resolves a launch's backend for harness h and merges the
// env it needs into env. override is the --backend value ("" = the agent's
// config, BackendNone = the harness's own provider).
//
// On Claude it is PrepareBackend: Claude Code is pointed at the endpoint
// through env and the settings file. On a harness that registers backends
// itself (pi) the backend is resolved and preflighted the same way (catalog
// and key availability for nous, reachability for Ollama; the Claude
// settings-layer check does not apply), AGENTCTL_BACKEND is recorded, and the
// returned harness.Backend goes to PrepareWorkspace. It is nil when no
// backend applies.
//
// A harness without backends rejects an explicit --backend and ignores (with
// a warning) one from the agent's config, so one agent config can serve
// several harnesses.
func PrepareBackendFor(cfg *config.Config, h harness.Harness, ac *config.AgentConfig, override, explicitModel, workDir string, env map[string]string) (*harness.Backend, error) {
	caps := h.Caps()
	switch {
	case !caps.Backends:
		if override != "" && override != BackendNone {
			return nil, fmt.Errorf("--backend %q: backends do not apply to the %s harness", override, h.Name())
		}
		if ac.Backend != "" {
			logging.Warn("dispatch: backend %q ignored on the %s harness", ac.Backend, h.Name())
			ac.Backend = ""
		}
		return nil, nil
	case !caps.RegistersBackends:
		if _, err := PrepareBackend(cfg, ac, override, explicitModel, workDir, env); err != nil {
			return nil, fmt.Errorf("resolving backend: %w", err)
		}
		return nil, nil
	}
	be, err := ResolveBackend(cfg, ac, override, explicitModel)
	if err != nil {
		return nil, fmt.Errorf("resolving backend: %w", err)
	}
	if be == nil {
		ac.Backend = ""
		if err := preflightPiDefault(); err != nil {
			return nil, err
		}
		return nil, nil
	}
	if be.IsNous() {
		info, err := preflightNousCatalog(be.Name, be.BackendConfig, explicitModel)
		if err != nil {
			return nil, fmt.Errorf("resolving backend: backend %q: %w", be.Name, err)
		}
		if be.MaxContextTokens == 0 {
			be.MaxContextTokens = info.ContextLength
		}
	} else if err := PreflightBackend(be.BackendConfig); err != nil {
		return nil, fmt.Errorf("resolving backend: backend %q: %w", be.Name, err)
	}
	env[EnvBackend] = be.Name
	ac.Backend = be.Name
	return harnessBackend(be, ac.Model), nil
}

// harnessBackend describes be for a harness that registers it itself. model
// is the launch model (the explicit --model or the backend's). A nous key is
// fetched at request time by `agentctl backend-token <name>`, the same
// helper Claude's apiKeyHelper runs, so it never enters env or a file.
func harnessBackend(be *Backend, model string) *harness.Backend {
	hb := &harness.Backend{
		Name:          be.Name,
		Kind:          be.Kind,
		BaseURL:       be.BaseURL,
		Models:        []string{model, be.Model},
		ContextWindow: be.MaxContextTokens,
	}
	if be.IsNous() {
		for _, a := range []string{"opus", "sonnet", "haiku", "subagent"} {
			hb.Models = append(hb.Models, be.AliasModel(a))
		}
		hb.KeyCommand = shellquote.Quote(agentctlExe()) + " backend-token " + shellquote.Quote(be.Name)
		return hb
	}
	hb.Kind = config.BackendKindOllama
	hb.AuthToken = be.AuthToken
	if hb.AuthToken == "" {
		hb.AuthToken = config.DefaultBackendAuthToken
	}
	return hb
}

// agentctlExe is the agentctl binary a credential helper command runs, the
// same resolution BuildAgentSettingsJSON uses for hook commands.
func agentctlExe() string {
	exe, _ := execPath()
	if exe == "" {
		home, _ := os.UserHomeDir()
		exe = filepath.Join(home, ".local", "bin", "agentctl")
	}
	return exe
}

// baseInvocation is the part of a harness invocation every launch path
// shares: agent, session name, model and effort from ac, and what
// PrepareWorkspace produced (files, and the provider and model of a backend
// the harness registered).
func baseInvocation(agentName, sessionName string, ac config.AgentConfig, prep harness.Prepared) harness.Invocation {
	inv := harness.Invocation{
		Agent:         agentName,
		Name:          sessionName,
		Model:         ac.Model,
		Effort:        ac.EffortLevel,
		SettingsPath:  prep.SettingsPath,
		ExtensionPath: prep.ExtensionPath,
	}
	if prep.Provider != "" {
		inv.Provider, inv.Model = prep.Provider, prep.Model
	}
	return inv
}

// ApplyHarnessEnv adds h's launch env, the env prep needs, and (for a
// non-default harness) its name to extraEnv. Keys the caller already set win
// over h's launch env, as they did when it was built inside tmux.LaunchAgent.
//
// It first rewrites shell-prefix.sh (hooks.EnsureShellPrefixScript), which
// the launch env points CLAUDE_CODE_SHELL_PREFIX at, so every launch path
// (dispatch, improve, restore, resume and fork) starts with a script that is
// present and names the current binary. A failure is logged and the launch
// goes on without it.
func ApplyHarnessEnv(extraEnv map[string]string, h harness.Harness, permissionMode string, prep harness.Prepared) {
	if err := hooks.EnsureShellPrefixScript(); err != nil {
		logging.Log("launch: EnsureShellPrefixScript: %v", err)
	}
	for k, v := range h.LaunchEnv(harness.EnvParams{
		PermissionMode:    permissionMode,
		ShellPrefixScript: tmux.ShellPrefixScriptPath(),
	}) {
		if _, set := extraEnv[k]; !set {
			extraEnv[k] = v
		}
	}
	for k, v := range prep.Env {
		extraEnv[k] = v
	}
	if name := harness.Canonical(h.Name()); name != "" {
		extraEnv[harness.EnvHarness] = name
	}
}

// launchDirFn is the private directory harness files are written to. A var
// for tests.
var launchDirFn = func() string {
	dir, err := tmux.LaunchDir()
	if err != nil {
		logging.Warn("dispatch: launch dir: %v", err)
		return ""
	}
	return dir
}

// writeLaunchSettings writes the Claude Code settings for a dispatch and
// returns the --settings path.
//
// For a worktree dispatch it first writes project-local settings into the
// worktree so hooks fire there, and does it BEFORE the --settings file.
// Needed because Claude Code ignores --settings when --agent is also passed
// (bug #37730). Project-local resolution honours the worktree directory and
// is NOT affected by the bug.
//
// Ordering matters for the single-hooks-source invariant: writeAgentSettings
// checks workDir and its ancestors up to repoDir (via
// ancestorHasAgentctlHooks) and omits hooks from the --settings file when it
// finds agentctl hooks already registered anywhere in that chain. Writing the
// worktree settings first means that check sees them and correctly excludes
// hooks from the --settings file for this dispatch, so hooks fire from exactly
// one source instead of two (see BuildAgentSettingsJSON's doc comment).
//
// repoDir is passed as the ancestor-walk boundary in both calls: an agentctl
// worktree lives at <repoDir>/.worktrees/<slug>/, nested INSIDE the repo, and
// Claude Code's project-local settings resolution walks up the directory tree
// from cwd rather than stopping at the immediate directory -- so a
// hand-maintained <repoDir>/.claude/settings.local.json that already
// registers agentctl hooks gets loaded IN ADDITION TO whatever this dispatch
// writes into the worktree, unless both writers here account for it. See
// ancestorHasAgentctlHooks's doc comment for the empirical verification.
//
// A failure aborts the dispatch rather than launching anyway: the usual
// cause is a branch that commits .claude/ (or its settings.local.json) as a
// symlink, and launching regardless would run the worker -- often in auto
// permission mode -- without agentctl's hooks, including hook-validate-bash.
// The --settings file is held to the same rule whenever a runtime dir exists.
func writeLaunchSettings(agentName string, ac config.AgentConfig, workDir, repoDir string, useWorktree bool) (string, error) {
	if useWorktree && workDir != repoDir {
		if err := WriteWorktreeSettings(workDir, repoDir, ac); err != nil {
			logging.Warn("dispatch: WriteWorktreeSettings: %v", err)
			return "", fmt.Errorf("writing worktree settings in %s (refusing to launch without agentctl hooks): %w", workDir, err)
		}
	}
	settingsPath, err := writeAgentSettings(agentName, ac, workDir, repoDir)
	if err != nil && paths.RuntimeDir() != "" {
		return "", fmt.Errorf("writing agent settings (refusing to launch without agentctl hooks): %w", err)
	}
	return settingsPath, nil
}

// BaseInvocation is baseInvocation for launch paths outside this package.
func BaseInvocation(agentName, sessionName string, ac config.AgentConfig, prep harness.Prepared) harness.Invocation {
	return baseInvocation(agentName, sessionName, ac, prep)
}

// LaunchDir is the private directory harness files (the pi bridge
// extension) are written to; "" when it cannot be created.
func LaunchDir() string { return launchDirFn() }

// ApplySpawnedBy records the calling window and session as the launched
// window's dispatcher (AGENTCTL_SPAWNED_BY and AGENTCTL_SPAWNED_BY_SESSION),
// for launch paths outside this package.
func ApplySpawnedBy(extraEnv map[string]string) { applySpawnedByEnv(extraEnv) }
