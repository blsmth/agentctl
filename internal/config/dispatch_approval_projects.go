package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/blsmth/agentctl/internal/paths"
)

// DispatchApprovalFor returns the dispatch_approval mode for a dispatch
// issued from, or launched into, the project rooted at root (a main
// checkout root: callers map a worktree to its checkout first). A root
// listed in dispatch_approval_projects uses that entry, else the global
// mode. The project-local config layer may only tighten the result: a
// listed root is judged by the stricter of its entry and the project
// file's raw dispatch_approval. An empty root is the unlisted case.
func (c Config) DispatchApprovalFor(root string) string {
	entry, ok := c.dispatchApprovalProjectEntry(root)
	if !ok {
		return c.EffectiveDispatchApproval()
	}
	if c.projectDispatchApproval != "" &&
		DispatchApprovalStrictness(c.projectDispatchApproval) > DispatchApprovalStrictness(entry) {
		entry = c.projectDispatchApproval
	}
	return Config{DispatchApproval: entry}.EffectiveDispatchApproval()
}

// StricterDispatchApproval returns whichever of the modes a and b gates more
// dispatches, normalized.
func StricterDispatchApproval(a, b string) string {
	if DispatchApprovalStrictness(b) > DispatchApprovalStrictness(a) {
		a = b
	}
	return Config{DispatchApproval: a}.EffectiveDispatchApproval()
}

// dispatchApprovalProjectEntry returns the dispatch_approval_projects value
// for root, when one of the keys names it. Keys that name the same
// directory (~/x and /Users/me/x) are combined by taking the strictest.
func (c Config) dispatchApprovalProjectEntry(root string) (string, bool) {
	if len(c.DispatchApprovalProjects) == 0 || root == "" {
		return "", false
	}
	want, ok := normalizeProjectKey(root)
	if !ok {
		return "", false
	}
	v, found := dispatchApprovalProjectModes(c.DispatchApprovalProjects)[want]
	return v, found
}

// dispatchApprovalProjectModes maps each usable key of m, normalized, to
// its raw value (the strictest one when several keys normalize alike; an
// empty value becomes "all").
// Relative keys are skipped (DispatchApprovalWarning reports them).
func dispatchApprovalProjectModes(m map[string]string) map[string]string {
	return projectModesBy(m, normalizeProjectKey)
}

// projectModesBy is dispatchApprovalProjectModes with the key normalizer
// norm.
func projectModesBy(m map[string]string, norm func(string) (string, bool)) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		nk, ok := norm(k)
		if !ok {
			continue
		}
		if v == "" {
			// An entry is an explicit choice: empty is unrecognized, so it
			// fails closed like any other unknown value.
			v = DispatchApprovalAll
		}
		if prev, dup := out[nk]; dup && DispatchApprovalStrictness(prev) >= DispatchApprovalStrictness(v) {
			continue
		}
		out[nk] = v
	}
	return out
}

// normalizeProjectKey turns a dispatch_approval_projects key or a project
// root into its comparison form: ~ expanded, absolute, cleaned, symlinks
// resolved when the path exists, and case-folded on macOS (whose default
// file system ignores case). ok is false for a relative or empty key.
func normalizeProjectKey(p string) (string, bool) {
	p, ok := lexicalProjectKey(p)
	if !ok {
		return "", false
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = foldCase(r)
	}
	return p, true
}

// lexicalProjectKey is normalizeProjectKey without symlink resolution: the
// key as written, ~ expanded, cleaned and case-folded on macOS.
func lexicalProjectKey(p string) (string, bool) {
	p = strings.TrimSpace(p)
	if p == "~" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", false
		}
		p = home
	}
	p = paths.ExpandHome(p)
	if p == "" || !filepath.IsAbs(p) {
		return "", false
	}
	return foldCase(filepath.Clean(p)), true
}

// foldCase lower-cases p on macOS, whose default file system ignores case.
func foldCase(p string) string {
	if runtime.GOOS == "darwin" {
		return strings.ToLower(p)
	}
	return p
}

// dispatchApprovalProjectsWarnings lists the problems with
// dispatch_approval_projects: unrecognized values (treated as "all") and
// relative keys (ignored). Sorted for stable output.
func (c Config) dispatchApprovalProjectsWarnings() []string {
	keys := make([]string, 0, len(c.DispatchApprovalProjects))
	for k := range c.DispatchApprovalProjects {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []string
	for _, k := range keys {
		v := c.DispatchApprovalProjects[k]
		if _, ok := normalizeProjectKey(k); !ok {
			out = append(out, fmt.Sprintf("dispatch_approval_projects key %q is not an absolute or ~/ path; ignoring it", k))
			continue
		}
		if v == "" || !ValidDispatchApproval(v) {
			out = append(out, fmt.Sprintf("dispatch_approval_projects[%q] %q is not one of %q, %q, %q; treating it as %q",
				k, v, DispatchApprovalAll, DispatchApprovalNonReview, DispatchApprovalOff, DispatchApprovalAll))
		}
	}
	return out
}

// DispatchApprovalSettings is the part of a config file that decides which
// dispatches are gated: the global dispatch_approval and the per-project
// overrides.
type DispatchApprovalSettings struct {
	Mode     string            `json:"dispatch_approval,omitempty"`
	Projects map[string]string `json:"dispatch_approval_projects,omitempty"`
}

// ParseDispatchApprovalSettings returns the dispatch approval settings in
// config file content data. Empty or whitespace-only content is an empty
// config. It errors when data is not a valid config file.
func ParseDispatchApprovalSettings(data []byte) (DispatchApprovalSettings, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return DispatchApprovalSettings{}, nil
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return DispatchApprovalSettings{}, fmt.Errorf("parsing config: %w", err)
	}
	return DispatchApprovalSettings{Mode: cfg.DispatchApproval, Projects: cfg.DispatchApprovalProjects}, nil
}

// LooserThan reports whether s gates fewer dispatches than prev anywhere: a
// looser global mode, or a project whose effective mode (its entry, else
// the global mode) is looser. That covers adding an entry looser than the
// global mode, loosening an entry, and removing an entry that was stricter
// than the global mode. Unrecognized values rank as "all".
//
// Keys are compared both resolved (symlinks followed, so ~/x and /home/u/x
// are one project) and as written: otherwise a strict entry's key could be
// renamed to a symlink pointing at it, which resolves alike, and the
// symlink removed afterwards, dropping the entry.
func (s DispatchApprovalSettings) LooserThan(prev DispatchApprovalSettings) bool {
	if DispatchApprovalStrictness(s.Mode) < DispatchApprovalStrictness(prev.Mode) {
		return true
	}
	return s.projectsLooser(prev, normalizeProjectKey) || s.projectsLooser(prev, lexicalProjectKey)
}

// projectsLooser reports whether some project key, normalized by norm, has
// a looser effective mode in s than in prev.
func (s DispatchApprovalSettings) projectsLooser(prev DispatchApprovalSettings, norm func(string) (string, bool)) bool {
	before := projectModesBy(prev.Projects, norm)
	after := projectModesBy(s.Projects, norm)
	effective := func(m map[string]string, global, key string) int {
		if v, ok := m[key]; ok {
			return DispatchApprovalStrictness(v)
		}
		return DispatchApprovalStrictness(global)
	}
	for _, m := range []map[string]string{before, after} {
		for key := range m {
			if effective(after, s.Mode, key) < effective(before, prev.Mode, key) {
				return true
			}
		}
	}
	return false
}
