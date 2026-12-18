package serve

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/blsmth/agentctl/internal/dispatchplan"
	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/paths"
	"github.com/blsmth/agentctl/internal/registry"
)

// A remote dispatch names its repository by GitHub slug; the host runs it
// in its own clone. repoFinder maps a slug to a clone, looking only under
// serve.dispatch_roots: first the projects this machine knows (the session
// registry and the live fleet), then a scan of the roots. The slug of a
// directory is read from its git config's origin URL (nothing is spawned,
// no network).

const (
	// repoScanDepth is how deep under a root the scan looks for clones
	// (~/code/owner/name is depth 2).
	repoScanDepth = 3
	// repoScanTTL is how long a scan is reused.
	repoScanTTL = 5 * time.Minute
	// repoRescanAfter is how soon a miss may rescan a cached scan, so a
	// clone made after "clone it there and retry" is found on the retry
	// without letting a stream of misses rescan on every request.
	repoRescanAfter = 10 * time.Second
)

// repoFinder finds the clone of a GitHub repo under the dispatch roots.
type repoFinder struct {
	// roots are the configured dispatch roots, as written ("~/" allowed).
	roots []string
	// known lists the project dirs this machine already knows (registry
	// entries and live fleet groups).
	known func() []string
	// slugOf is a checkout's lower-cased GitHub slug, or "".
	slugOf func(dir string) string
	now    func() time.Time

	mu      sync.Mutex
	scanned time.Time
	index   map[string][]string // slug -> clone dirs, sorted
}

func newRepoFinder(roots []string, known func() []string, now func() time.Time) *repoFinder {
	return &repoFinder{roots: roots, known: known, slugOf: dispatchplan.RepoSlugOf, now: now}
}

// liveKnownDirs is the production repoFinder.known: the session registry's
// project dirs and the fleet's group dirs.
func liveKnownDirs(fleet FleetSource) func() []string {
	return func() []string {
		var dirs []string
		if entries, err := registry.List(); err != nil {
			logging.Warn("serve: remote dispatch: reading the registry: %v", err)
		} else {
			for _, e := range entries {
				dirs = append(dirs, e.ProjectDir)
			}
		}
		if groups, err := fleet.Fleet(); err != nil {
			logging.Warn("serve: remote dispatch: loading fleet: %v", err)
		} else {
			// A remote group's dir names the other machine's disk; the
			// roots and slug checks in find drop it.
			for _, g := range groups {
				dirs = append(dirs, g.Dir)
			}
		}
		return dirs
	}
}

// rootDirs are the roots expanded, made absolute and resolved through
// symlinks; roots that do not exist are dropped.
func (f *repoFinder) rootDirs() []string {
	var out []string
	for _, r := range f.roots {
		p := paths.ExpandHome(strings.TrimSpace(r))
		if !filepath.IsAbs(p) {
			continue
		}
		if real, err := filepath.EvalSymlinks(p); err == nil {
			p = real
		} else {
			continue
		}
		if !slices.Contains(out, p) {
			out = append(out, filepath.Clean(p))
		}
	}
	return out
}

// RootLabels are the roots as configured, for messages.
func (f *repoFinder) rootLabels() string {
	if len(f.roots) == 0 {
		return "no dispatch root"
	}
	return strings.Join(f.roots, ", ")
}

// under reports whether dir, resolved through symlinks, is one of roots or
// lies beneath one, and returns the resolved dir.
func under(dir string, roots []string) (string, bool) {
	if dir == "" || !filepath.IsAbs(dir) {
		return "", false
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", false
	}
	real = filepath.Clean(real)
	for _, r := range roots {
		if real == r || strings.HasPrefix(real, r+string(filepath.Separator)) {
			return real, true
		}
	}
	return "", false
}

// find returns the clone of slug (owner/name, any case) under the roots.
func (f *repoFinder) find(slug string) (string, bool) {
	slug = strings.ToLower(slug)
	roots := f.rootDirs()
	if len(roots) == 0 {
		return "", false
	}
	known := f.known()
	slices.Sort(known)
	for _, d := range known {
		if real, ok := under(d, roots); ok && isClone(real) && f.slugOf(real) == slug {
			return real, true
		}
	}
	return f.scanFind(slug, roots)
}

// scanFind looks slug up in the cached scan of roots, rescanning when the
// cache is stale or (rate-limited) when it misses. A cached dir is checked
// again before it is returned.
func (f *repoFinder) scanFind(slug string, roots []string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now()
	if f.index == nil || now.Sub(f.scanned) > repoScanTTL {
		f.rescan(roots, now)
	}
	if d, ok := f.lookup(slug, roots); ok {
		return d, true
	}
	if now.Sub(f.scanned) < repoRescanAfter {
		return "", false
	}
	f.rescan(roots, now)
	return f.lookup(slug, roots)
}

func (f *repoFinder) lookup(slug string, roots []string) (string, bool) {
	for _, d := range f.index[slug] {
		if real, ok := under(d, roots); ok && isClone(real) && f.slugOf(real) == slug {
			return real, true
		}
	}
	return "", false
}

// isClone reports whether dir is a clone's root: its .git is a directory.
// A worktree (.git file) or a subdirectory of a repo is not a dispatch
// target: the dispatch makes its own worktree from the clone.
func isClone(dir string) bool {
	fi, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil && fi.IsDir()
}

func (f *repoFinder) rescan(roots []string, now time.Time) {
	f.index = map[string][]string{}
	for _, r := range roots {
		f.scanDir(r, 0)
	}
	for _, dirs := range f.index {
		slices.SortFunc(dirs, func(a, b string) int {
			if len(a) != len(b) {
				return len(a) - len(b)
			}
			return strings.Compare(a, b)
		})
	}
	f.scanned = now
}

// scanDir records dir when it is a clone (a .git directory: worktrees are
// not candidates), else descends into its subdirectories down to
// repoScanDepth. Symlinked and hidden directories are skipped.
func (f *repoFinder) scanDir(dir string, depth int) {
	if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
		if isClone(dir) {
			if slug := f.slugOf(dir); slug != "" {
				f.index[slug] = append(f.index[slug], dir)
			}
		}
		return
	}
	if depth >= repoScanDepth {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || strings.HasPrefix(name, ".") || name == "node_modules" {
			continue
		}
		f.scanDir(filepath.Join(dir, name), depth+1)
	}
}
