package dispatchplan

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strings"

	"github.com/blsmth/agentctl/internal/agentlabel"
	"github.com/blsmth/agentctl/internal/config"
)

// ApprovalMode returns the dispatch_approval mode for a dispatch that
// involves dirs (the issuing session's directories and every directory the
// dispatch may run in): the strictest of cfg.DispatchApprovalFor over the
// project each dir belongs to (see ProjectRoot). With no dirs it is the
// global mode. A project whose entry is "off" therefore never turns a
// dispatch into another project ungated.
func ApprovalMode(cfg *config.Config, dirs ...string) string {
	if len(dirs) == 0 || len(cfg.DispatchApprovalProjects) == 0 {
		return cfg.EffectiveDispatchApproval()
	}
	mode := config.DispatchApprovalOff
	for _, d := range dirs {
		d = absDir(d)
		// The textual root (a .worktrees/<x> path belongs to its parent)
		// and the root git will launch in (worktree.MainRepoRoot) can
		// differ: a symlink or a foreign repo's worktree placed under an
		// off project's .worktrees/. Judge by the stricter of the two.
		mode = config.StricterDispatchApproval(mode, cfg.DispatchApprovalFor(ProjectRoot(d)))
		if root := GitProjectRoot(d); root != "" {
			mode = config.StricterDispatchApproval(mode, cfg.DispatchApprovalFor(root))
		}
	}
	return mode
}

// GitProjectRoot returns the main checkout git resolves dir to, the way
// worktree.MainRepoRoot does with `git rev-parse --git-common-dir`, but
// from the files alone: symlinks resolved (the longest existing prefix of
// dir), the nearest ancestor with a .git entry, and for a linked worktree
// (.git is a file) the parent of its common git dir. It returns "" when
// no .git is found.
func GitProjectRoot(dir string) string {
	if dir == "" {
		return ""
	}
	dir = resolveExisting(absDir(dir))
	for d := dir; ; {
		fi, err := os.Lstat(filepath.Join(d, ".git"))
		if err == nil {
			if fi.IsDir() {
				return d
			}
			return filepath.Dir(gitCommonDir(d))
		}
		parent := filepath.Dir(d)
		if parent == d {
			return ""
		}
		d = parent
	}
}

// resolveExisting evaluates the symlinks in the longest existing prefix of
// p and appends the rest, so a dir that does not exist yet still resolves
// through a symlinked parent.
func resolveExisting(p string) string {
	p = filepath.Clean(p)
	var rest []string
	for d := p; ; {
		if r, err := filepath.EvalSymlinks(d); err == nil {
			return filepath.Join(append([]string{r}, rest...)...)
		}
		parent := filepath.Dir(d)
		if parent == d {
			return p
		}
		rest = append([]string{filepath.Base(d)}, rest...)
		d = parent
	}
}

// absDir makes d absolute ("" stays ""), so a relative dir resolves to the
// project it is in rather than to itself.
func absDir(d string) string {
	if d == "" {
		return ""
	}
	if a, err := filepath.Abs(d); err == nil {
		return a
	}
	return d
}

// TargetDirs returns every directory a dispatch with in may run in, under
// the rules Resolve uses: --dir (or the template dir), else the configured
// dir of the agent, else the cwd. An issue dispatch without --agent picks
// its agent from the issue labels at launch, so every agent the labels can
// select contributes its dir.
func TargetDirs(cfg *config.Config, in Input) []string {
	if in.Cwd == "" {
		in.Cwd, _ = os.Getwd()
	}
	agentName := in.Agent
	if agentName == "" {
		agentName = in.TemplateAgent
	}
	if in.Dir == "" {
		in.Dir = in.TemplateDir
	}
	var names []string
	switch {
	case agentName != "":
		names = []string{agentName}
	case in.ReviewPR > 0:
		names = []string{config.DefaultReviewAgent}
	case in.Issue > 0:
		names = agentlabel.Candidates()
	default:
		names = []string{""}
	}
	dirs := make([]string, 0, len(names))
	for _, n := range names {
		d, _ := resolveDir(cfg, in, n)
		dirs = append(dirs, d)
	}
	return dirs
}

// RepoSlugOf returns the owner/name of the GitHub remote "origin" of the
// checkout at root, read from its git config file (nothing is spawned), or
// "" when it has none or the file cannot be read. A worktree's .git file is
// followed to the common git dir.
func RepoSlugOf(root string) string {
	data, err := os.ReadFile(filepath.Join(gitCommonDir(root), "config"))
	if err != nil {
		return ""
	}
	return GitHubSlug(originURL(data))
}

// gitCommonDir returns the git dir holding root's config: root/.git, or for
// a worktree (.git is a file) the common dir its gitdir points at.
func gitCommonDir(root string) string {
	dotGit := filepath.Join(root, ".git")
	data, err := os.ReadFile(dotGit)
	if err != nil {
		return dotGit // a directory (normal clone) or missing
	}
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
	if !ok {
		return dotGit
	}
	gitdir = strings.TrimSpace(gitdir)
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(root, gitdir)
	}
	if c, err := os.ReadFile(filepath.Join(gitdir, "commondir")); err == nil {
		common := strings.TrimSpace(string(c))
		if !filepath.IsAbs(common) {
			common = filepath.Join(gitdir, common)
		}
		return filepath.Clean(common)
	}
	return gitdir
}

// originURL returns the url of [remote "origin"] in git config data.
func originURL(data []byte) string {
	sc := bufio.NewScanner(bytes.NewReader(data))
	in := false
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") {
			in = strings.EqualFold(strings.Join(strings.Fields(line), " "), `[remote "origin"]`)
			continue
		}
		if !in {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok && strings.EqualFold(strings.TrimSpace(k), "url") {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// GitHubSlug returns owner/name for a github.com remote URL (https, ssh or
// scp form, with or without .git), else "". It is lower-cased: GitHub
// names are case-insensitive.
func GitHubSlug(url string) string {
	u := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(url), "/"), ".git")
	var rest string
	for _, prefix := range []string{"https://github.com/", "http://github.com/", "ssh://git@github.com/", "git@github.com:", "git://github.com/"} {
		if r, ok := strings.CutPrefix(u, prefix); ok {
			rest = r
			break
		}
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	return strings.ToLower(rest)
}

// RepoOutside reports whether a dispatch --repo slug names a repository
// other than the GitHub repo of the project of each dir. Such a dispatch
// works on a repo no project entry can be matched to, so callers judge it by
// the global mode as well. An empty repo is never outside.
func RepoOutside(repo string, dirs ...string) bool {
	if repo == "" {
		return false
	}
	want := strings.ToLower(strings.TrimSpace(repo))
	for _, d := range dirs {
		if RepoSlugOf(ProjectRoot(absDir(d))) != want {
			return true
		}
	}
	return false
}
