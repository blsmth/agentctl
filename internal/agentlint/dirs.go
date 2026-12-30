package agentlint

import (
	"cmp"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/blsmth/agentctl/internal/agent"
	"github.com/blsmth/agentctl/internal/claudehome"
)

// DirAgent is the Finding.Agent of a finding about an agents dir rather than
// one agent.
const DirAgent = "(agents dir)"

// maxNonMD is how many non-.md files an agents dir may hold before it is
// flagged (any subdirectory is flagged).
const maxNonMD = 20

// maxWalk bounds how many entries one subdirectory's count walks.
const maxWalk = 100_000

// agentDirs returns the agents dirs Claude Code reads at launch: the global
// registry, every account config dir's agents/ and each project's
// .claude/agents, deduplicated by resolved path (an account's agents dir is
// often a symlink to ~/.claude/agents). Missing dirs are left out.
func agentDirs(projectDirs []string) []string {
	cands := []string{filepath.Dir(agent.RegistryIndexPath())}
	for _, a := range claudehome.All() {
		cands = append(cands, filepath.Join(a.Dir, "agents"))
	}
	for _, d := range projectDirs {
		if abs, err := filepath.Abs(d); err == nil {
			cands = append(cands, filepath.Join(abs, ".claude", "agents"))
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, d := range cands {
		real, err := filepath.EvalSymlinks(d)
		if err != nil || seen[real] {
			continue
		}
		if fi, err := os.Stat(real); err != nil || !fi.IsDir() {
			continue
		}
		seen[real] = true
		out = append(out, d)
	}
	return out
}

// LintDirs warns about agents dirs that hold subdirectories or many non-.md
// files. Claude Code walks everything under an agents dir (following
// symlinks) with a 3s budget at launch and keeps only the agents found when
// it runs out, so clutter there makes `--agent <name>` fail with "not found"
// under load.
func LintDirs(dirs []string) []Finding {
	var out []Finding
	for _, d := range dirs {
		if f, ok := lintDir(d); ok {
			out = append(out, f)
		}
	}
	return out
}

type subdirCount struct {
	name  string
	files int
}

func lintDir(dir string) (Finding, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return Finding{}, false
	}
	var subs []subdirCount
	nonMD := 0
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		fi, err := os.Stat(p) // follow symlinks, as Claude Code does
		if err != nil {
			nonMD++ // a broken symlink is still an entry to read
			continue
		}
		if fi.IsDir() {
			subs = append(subs, subdirCount{e.Name(), countFiles(p)})
			continue
		}
		if !strings.HasSuffix(e.Name(), ".md") {
			nonMD++
		}
	}
	if len(subs) == 0 && nonMD <= maxNonMD {
		return Finding{}, false
	}
	slices.SortStableFunc(subs, func(a, b subdirCount) int {
		return cmp.Or(cmp.Compare(b.files, a.files), strings.Compare(a.name, b.name))
	})
	var parts []string
	if len(subs) > 0 {
		list := make([]string, len(subs))
		for i, s := range subs {
			files := plural(s.files, "file")
			if s.files >= maxWalk {
				files = fmt.Sprintf("%d+ files", maxWalk)
			}
			list[i] = fmt.Sprintf("%s/ (%s)", s.name, files)
		}
		parts = append(parts, fmt.Sprintf("%s: %s", plural(len(subs), "subdirectory"), strings.Join(list, ", ")))
	}
	if nonMD > 0 {
		parts = append(parts, plural(nonMD, "non-.md file"))
	}
	msg := fmt.Sprintf("holds %s; Claude Code walks everything in an agents dir under a 3s budget at launch and drops the agents it has not reached (`--agent <name> not found`), so move these out",
		strings.Join(parts, " and "))
	return Finding{Warning, DirAgent, dir, msg}, true
}

// countFiles counts the files under dir (resolving dir itself if it is a
// symlink), stopping at maxWalk.
func countFiles(dir string) int {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	n := 0
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // skip what cannot be read
		}
		if !d.IsDir() {
			n++
		}
		if n >= maxWalk {
			return filepath.SkipAll
		}
		return nil
	})
	return n
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	if before, ok := strings.CutSuffix(word, "y"); ok {
		return fmt.Sprintf("%d %sies", n, before)
	}
	return fmt.Sprintf("%d %ss", n, word)
}
