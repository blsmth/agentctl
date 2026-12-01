package demo

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// PR is one pull request the demo's fake gh knows: canned, scene-driven
// data, plus the state gh calls change (opened by a worker, merged).
type PR struct {
	Number  int    `yaml:"number" json:"number"`
	Project string `yaml:"project" json:"project"`
	Title   string `yaml:"title" json:"title"`
	Body    string `yaml:"body" json:"body,omitempty"`
	// Branch is the head branch; default: the branch it is opened from.
	Branch string `yaml:"branch" json:"branch,omitempty"`
	// Author is the GitHub login; default dana-demo.
	Author string `yaml:"author" json:"author"`
	// State is open (default), merged or closed.
	State string `yaml:"state" json:"state"`
	// Checks is the CI result: pass (default), fail, pending or none.
	Checks string `yaml:"checks" json:"checks"`
	// Mergeable is yes (default), no (a conflict) or unknown.
	Mergeable string   `yaml:"mergeable" json:"mergeable"`
	Files     []string `yaml:"files" json:"files,omitempty"`
	Additions int      `yaml:"additions" json:"additions"`
	Deletions int      `yaml:"deletions" json:"deletions"`
	// Diff is what `gh pr diff` prints; default: a header per file.
	Diff string `yaml:"diff" json:"diff,omitempty"`

	// Opened is false for a PR a worker script opens, until it does.
	Opened bool `yaml:"-" json:"opened"`
	// Review is the last `gh pr review` decision (APPROVED, ...).
	Review string `yaml:"-" json:"review,omitempty"`
}

var (
	validPRStates    = []string{"open", "merged", "closed"}
	validPRChecks    = []string{"pass", "fail", "pending", "none"}
	validPRMergeable = []string{"yes", "no", "unknown"}
)

// demoOwner is the GitHub owner of every demo repository.
const demoOwner = "acme"

// defaultPRAuthor is the login of a PR whose scene sets no author.
const defaultPRAuthor = "dana-demo"

func (s *Scene) applyPRDefaults() {
	for i := range s.PRs {
		p := &s.PRs[i]
		if p.Author == "" {
			p.Author = defaultPRAuthor
		}
		if p.State == "" {
			p.State = "open"
		}
		if p.Checks == "" {
			p.Checks = "pass"
		}
		if p.Mergeable == "" {
			p.Mergeable = "yes"
		}
	}
}

// validatePRs checks the scene's prs.
func (s *Scene) validatePRs(projects map[string]bool) []error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	seen := map[string]bool{}
	for i, p := range s.PRs {
		f := fmt.Sprintf("prs[%d]", i)
		if p.Number <= 0 {
			add("%s.number: required, a positive PR number", f)
		}
		if !projects[p.Project] {
			add("%s.project: unknown project %q", f, p.Project)
		}
		k := p.Project + "#" + strconv.Itoa(p.Number)
		if seen[k] {
			add("%s.number: duplicate PR %d in project %s", f, p.Number, p.Project)
		}
		seen[k] = true
		if !slices.Contains(validPRStates, p.State) {
			add("%s.state: %q is not one of %s", f, p.State, strings.Join(validPRStates, ", "))
		}
		if !slices.Contains(validPRChecks, p.Checks) {
			add("%s.checks: %q is not one of %s", f, p.Checks, strings.Join(validPRChecks, ", "))
		}
		if !slices.Contains(validPRMergeable, p.Mergeable) {
			add("%s.mergeable: %q is not one of %s", f, p.Mergeable, strings.Join(validPRMergeable, ", "))
		}
		if p.Additions < 0 || p.Deletions < 0 {
			add("%s.additions/deletions: must not be negative", f)
		}
		for _, file := range p.Files {
			if err := checkRelPath(file); err != nil {
				add("%s.files: %v", f, err)
			}
		}
	}
	return errs
}

// prStore is the fake gh's world: every demo PR and each project's
// default branch. It lives in prsFile under the storyboard dir; writers
// hold an flock on it.
type prStore struct {
	Branches map[string]string `json:"branches"` // project -> default branch
	PRs      []PR              `json:"prs"`
}

const (
	prsFile  = "prs.json"
	prsLock  = "prs.lock"
	firstPR  = 101 // the number `gh pr create` starts from in an empty project
	demoHost = "https://github.com/"
)

// scenePRs is the store a scene starts with: its prs, plus one for each
// window and worker pr: not listed there. A PR a worker script opens starts
// unopened, so gh does not see it before the worker opens it.
func scenePRs(s *Scene) *prStore {
	st := &prStore{Branches: map[string]string{}}
	for _, p := range s.Projects {
		st.Branches[p.Name] = p.Branch
	}
	workerOpens := func(project string, n int) bool {
		for _, w := range s.Workers {
			if w.PR == n && (w.Project == "" || w.Project == project) {
				return true
			}
		}
		return false
	}
	for _, p := range s.PRs {
		p.Opened = !workerOpens(p.Project, p.Number)
		st.PRs = append(st.PRs, p)
	}
	for _, w := range s.Windows {
		if w.PR <= 0 || st.find(w.Project, w.PR) != nil {
			continue
		}
		title := w.Title
		if title == "" {
			title = w.TicketTitle
		}
		if title == "" {
			title = "Demo change"
		}
		st.PRs = append(st.PRs, PR{Number: w.PR, Project: w.Project, Title: title, Branch: w.Branch,
			Author: defaultPRAuthor, State: "open", Checks: "pass", Mergeable: "yes", Opened: true})
	}
	return st
}

// find returns the PR, or nil.
func (st *prStore) find(project string, n int) *PR {
	for i := range st.PRs {
		if st.PRs[i].Project == project && st.PRs[i].Number == n {
			return &st.PRs[i]
		}
	}
	return nil
}

// visible returns the PR when gh can see it (opened).
func (st *prStore) visible(project string, n int) *PR {
	if p := st.find(project, n); p != nil && p.Opened {
		return p
	}
	return nil
}

// byBranch returns the newest opened PR whose head is branch.
func (st *prStore) byBranch(project, branch string) *PR {
	var out *PR
	for i := range st.PRs {
		p := &st.PRs[i]
		if p.Project == project && p.Opened && p.Branch == branch && (out == nil || p.Number > out.Number) {
			out = p
		}
	}
	return out
}

// nextNumber is the number a new PR in project gets.
func (st *prStore) nextNumber(project string) int {
	n := firstPR - 1
	for _, p := range st.PRs {
		if p.Project == project && p.Number > n {
			n = p.Number
		}
	}
	return n + 1
}

// writePRStore writes the store (seeding; no lock needed).
func writePRStore(dir string, st *prStore) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding PRs: %w", err)
	}
	return writeFile(filepath.Join(dir, prsFile), append(data, '\n'), 0o600)
}

// readPRStore reads the store; a missing file is an empty store.
func readPRStore(dir string) (*prStore, error) {
	st := &prStore{Branches: map[string]string{}}
	data, err := os.ReadFile(filepath.Join(dir, prsFile))
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading PRs: %w", err)
	}
	if err := json.Unmarshal(data, st); err != nil {
		return nil, fmt.Errorf("parsing PRs: %w", err)
	}
	if st.Branches == nil {
		st.Branches = map[string]string{}
	}
	return st, nil
}

// updatePRStore runs fn on the store under an exclusive lock and writes it
// back (atomically) when fn reports a change.
func updatePRStore(dir string, fn func(*prStore) (bool, error)) error {
	if dir == "" {
		return fmt.Errorf("no storyboard dir")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(dir, prsLock), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("locking PRs: %w", err)
	}
	st, err := readPRStore(dir)
	if err != nil {
		return err
	}
	changed, err := fn(st)
	if err != nil || !changed {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, prsFile+".tmp")
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, prsFile))
}

// openPRRecord marks PR n of project opened from branch (creating it when
// the scene did not list it), as a worker that opens its PR does.
func openPRRecord(dir, project string, n int, branch, title string) error {
	return updatePRStore(dir, func(st *prStore) (bool, error) {
		p := st.find(project, n)
		if p == nil {
			if title == "" {
				title = "Demo change"
			}
			st.PRs = append(st.PRs, PR{Number: n, Project: project, Title: title,
				Author: defaultPRAuthor, State: "open", Checks: "pass", Mergeable: "yes"})
			p = &st.PRs[len(st.PRs)-1]
		}
		if p.Opened && (p.Branch != "" || branch == "") {
			return false, nil
		}
		p.Opened = true
		if p.Branch == "" {
			p.Branch = branch
		}
		return true, nil
	})
}

// slug is the PR's owner/repo.
func (p PR) slug() string { return demoOwner + "/" + p.Project }

// URL is the PR's GitHub URL.
func (p PR) URL() string { return PRURL(p.Project, p.Number) }

// headSHA is a stable 40-hex head commit for the PR.
func (p PR) headSHA() string {
	sum := sha256.Sum256([]byte(p.Project + "#" + strconv.Itoa(p.Number) + "@" + p.Branch))
	return hex.EncodeToString(sum[:20])
}
