package codexhome

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// Result says what Install changed.
type Result struct {
	HooksPath    string
	ConfigPath   string
	HooksChanged bool
	TrustChanged bool
}

// Install writes hooks into dir's hooks.json (keeping every other entry)
// and records each as trusted in dir's config.toml, so Codex runs them
// without a review prompt. Idempotent: a second call with the same hooks
// writes nothing.
func Install(dir string, hooks []Hook) (Result, error) {
	real, err := realDir(dir)
	if err != nil {
		return Result{}, err
	}
	res := Result{HooksPath: filepath.Join(real, HooksFile), ConfigPath: filepath.Join(real, ConfigFile)}
	err = withLock(real, func() error {
		data, err := readFile(res.HooksPath)
		if err != nil {
			return fmt.Errorf("reading %s: %w", res.HooksPath, err)
		}
		out, where, changed, err := mergeHooks(data, hooks)
		if err != nil {
			return fmt.Errorf("%s: %w", res.HooksPath, err)
		}
		if changed {
			if err := writeAtomic(res.HooksPath, out); err != nil {
				return err
			}
			res.HooksChanged = true
		}
		hooksReal, err := filepath.EvalSymlinks(res.HooksPath)
		if err != nil {
			return fmt.Errorf("resolving %s: %w", res.HooksPath, err)
		}

		cfg, err := readFile(res.ConfigPath)
		if err != nil {
			return fmt.Errorf("reading %s: %w", res.ConfigPath, err)
		}
		cfgChanged := false
		for _, p := range where {
			key := TrustKey(hooksReal, p.Hook, p.Group)
			hash := Hash(p.Hook)
			next, ch, err := setValue(cfg, tablePath{"hooks", "state", key}, "trusted_hash", TOMLString(hash), hash, true)
			if err != nil {
				return fmt.Errorf("%s: %w", res.ConfigPath, err)
			}
			cfg, cfgChanged = next, cfgChanged || ch
			// Codex skips a hook whose state has enabled = false (its /hooks
			// toggle writes that) whatever its hash: turn agentctl's back on.
			if hookDisabled(cfg, key) {
				next, ch, err := setValue(cfg, tablePath{"hooks", "state", key}, "enabled", "true", true, true)
				if err != nil {
					return fmt.Errorf("%s: %w", res.ConfigPath, err)
				}
				cfg, cfgChanged = next, cfgChanged || ch
			}
		}
		if cfgChanged {
			if err := writeAtomic(res.ConfigPath, cfg); err != nil {
				return err
			}
			res.TrustChanged = true
		}
		return nil
	})
	return res, err
}

// TrustProject records project (resolved to its real path, as Codex keys
// it) as a trusted folder in dir's config.toml, so the Codex TUI does not
// stop on "Trust this folder?". A folder the user marked otherwise is left
// alone: trusted reports whether it is trusted afterwards.
func TrustProject(dir, project string) (trusted bool, err error) {
	real, err := realDir(dir)
	if err != nil {
		return false, err
	}
	proj, err := filepath.EvalSymlinks(project)
	if err != nil {
		return false, fmt.Errorf("resolving %s: %w", project, err)
	}
	cfgPath := filepath.Join(real, ConfigFile)
	err = withLock(real, func() error {
		cfg, err := readFile(cfgPath)
		if err != nil {
			return fmt.Errorf("reading %s: %w", cfgPath, err)
		}
		next, changed, err := setValue(cfg, tablePath{"projects", proj}, "trust_level", TOMLString("trusted"), "trusted", false)
		if err != nil {
			return fmt.Errorf("%s: %w", cfgPath, err)
		}
		if changed {
			if err := writeAtomic(cfgPath, next); err != nil {
				return err
			}
		}
		doc, err := decodeTOML(next)
		if err != nil {
			return err
		}
		_, v, _ := lookup(doc, tablePath{"projects", proj}, "trust_level")
		trusted = v == "trusted"
		return nil
	})
	return trusted, err
}

// Check compares dir's hooks.json and config.toml against hooks and returns
// one line per problem: a hook missing or different, or one Codex would
// skip because its trust entry is missing or stale. Empty means healthy.
func Check(dir string, hooks []Hook) ([]string, error) {
	if dir == "" {
		return nil, fmt.Errorf("codex home dir unknown")
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return []string{fmt.Sprintf("%s does not exist", dir)}, nil
	}
	hooksPath := filepath.Join(real, HooksFile)
	data, err := readFile(hooksPath)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", hooksPath, err)
	}
	installed, err := installedHooks(data)
	if err != nil {
		return nil, err
	}
	var problems []string
	for _, want := range hooks {
		if !slices.ContainsFunc(installed, func(p placed) bool { return sameHook(p.Hook, want) }) {
			problems = append(problems, fmt.Sprintf("%s: %s hook %q missing or changed", hooksPath, want.Event, hookName(want.Command)))
		}
	}
	if hr, err := filepath.EvalSymlinks(hooksPath); err == nil {
		hooksPath = hr
	}
	cfg, err := readFile(filepath.Join(real, ConfigFile))
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", ConfigFile, err)
	}
	trusted, err := trustedHashes(cfg)
	if err != nil {
		return nil, err
	}
	doc, err := decodeTOML(cfg)
	if err != nil {
		return nil, fmt.Errorf("parsing %s: %w", ConfigFile, err)
	}
	slices.SortFunc(installed, func(a, b placed) int { return strings.Compare(a.Hook.Event, b.Hook.Event) })
	for _, p := range installed {
		key := TrustKey(hooksPath, p.Hook, p.Group)
		if _, v, _ := lookup(doc, tablePath{"hooks", "state", key}, "enabled"); v == false {
			problems = append(problems, fmt.Sprintf("%s hook %q is disabled in %s (Codex skips it)", p.Hook.Event, hookName(p.Hook.Command), ConfigFile))
		}
		switch got := trusted[key]; got {
		case Hash(p.Hook):
		case "":
			problems = append(problems, fmt.Sprintf("%s hook %q is not trusted (Codex skips it)", p.Hook.Event, hookName(p.Hook.Command)))
		default:
			problems = append(problems, fmt.Sprintf("%s hook %q trust hash is stale (Codex skips it)", p.Hook.Event, hookName(p.Hook.Command)))
		}
	}
	return problems, nil
}

func sameHook(a, b Hook) bool {
	return a.Event == b.Event && a.Matcher == b.Matcher && a.Command == b.Command && a.normalizedTimeout() == b.normalizedTimeout()
}

// hookName is the agentctl subcommand in a hook command ("hook-pre-tool").
func hookName(cmd string) string {
	for f := range strings.FieldsSeq(cmd) {
		if strings.HasPrefix(f, "hook-") {
			return f
		}
	}
	return cmd
}

// Installed reports whether dir's hooks.json has any agentctl hook, i.e.
// agentctl has launched Codex (or run hooks-install --harness codex) here.
func Installed(dir string) bool {
	if dir == "" {
		return false
	}
	data, err := readFile(filepath.Join(dir, HooksFile))
	if err != nil {
		return false
	}
	p, err := installedHooks(data)
	return err == nil && len(p) > 0
}
