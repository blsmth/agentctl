package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/blsmth/agentctl/internal/agentlabel"
	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/dispatchplan"
	ctxstore "github.com/blsmth/agentctl/internal/context"
	"github.com/blsmth/agentctl/internal/issueprompt"
	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/paths"
	"github.com/blsmth/agentctl/internal/remoteapproval"
	"github.com/blsmth/agentctl/internal/textutil"
)

// issueFetchTimeout bounds the gh call the dispatch approval makes before
// the popup opens.
var issueFetchTimeout = 3 * time.Second

// issuePromptMaxBytes caps the composed issue prompt the popup and the phone
// carry; the rest is replaced by a "truncated" line.
const issuePromptMaxBytes = 16 * 1024

// ghIssueView runs `gh <args>` in dir (dir "" = this process's cwd) and
// returns its stdout. Seam for tests: TestMain makes it fail, so no test
// reaches GitHub.
var ghIssueView = func(ctx context.Context, dir string, args []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "gh", args...)
	cmd.Dir = dir
	return cmd.Output()
}

// ticketSpec looks issue n's repo-scoped spec up as the launch does
// (ctxstore.LookupTicketSpec: cut at 8KB, never the legacy key). Seam for
// tests.
var ticketSpec = func(repo string, n int) (ctxstore.TicketSpecLookup, error) {
	ctxstore.Init()
	return ctxstore.LookupTicketSpec(repo, n)
}

// repoSlugRE matches a GitHub owner/name slug, as `dispatch --repo` accepts
// it (cmd.repoFlagRE).
var repoSlugRE = regexp.MustCompile(`^[A-Za-z0-9-]+/[A-Za-z0-9._-]+$`)

// ghIssueJSON is the part of `gh issue view --json` the preview reads.
type ghIssueJSON struct {
	URL    string `json:"url"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	State  string `json:"state"`
	Labels []struct {
		Name string `json:"name"`
	} `json:"labels"`
}

// issuePreview is what the approval shows for a `dispatch --issue N`: the
// issue row (Info) and the prompt the worker is sent for its task (Prompt:
// the issue and its ticket spec, composed by issueprompt like the launch).
type issuePreview struct {
	Info   remoteapproval.IssueInfo
	Prompt string
	// Agent is the agent the labels infer, set only when no --agent was given
	// and the fetch succeeded.
	Agent string
	// Spec is the ticket spec the prompt carries (cut as the launch cuts
	// it); nil when none is injected.
	Spec *ctxstore.Entry
}

// resolveIssuePreview fetches issue n for the approval, bounded by
// issueFetchTimeout, and composes the prompt the worker gets for it. It
// fails soft: a fetch failure fills Info.Unavailable and the prompt then
// holds only the spec (if any), so the popup still asks. It never panics.
// cwd is the dispatch command's directory; agent is the --agent flag ("" =
// inferred from the labels, as dispatch does).
func resolveIssuePreview(cfg *config.Config, command, cwd string, n int, agent string) (p issuePreview) {
	defer func() {
		if r := recover(); r != nil {
			logging.Log("hook-validate-bash: issue preview panicked: %v", r)
			p = issuePreview{Info: remoteapproval.IssueInfo{Unavailable: "internal error"}}
		}
	}()
	issue, repo, fromRemote, err := fetchPreviewIssue(command, cwd, n)
	return buildIssuePreview(cfg, issue, repo, fromRemote, err, n, agent)
}

// buildIssuePreview is resolveIssuePreview after the fetch: issue as fetched
// from repo (err when it failed), composed with the repo's ticket spec.
func buildIssuePreview(cfg *config.Config, issue ghIssueJSON, repo string, fromRemote bool, err error, n int, agent string) (p issuePreview) {
	if err != nil {
		logging.Log("hook-validate-bash: issue #%d details unavailable: %v", n, err)
		p.Info.Unavailable = shortReason(err)
	} else {
		p.Info.Title = issueprompt.Clean(issue.Title, false)
		p.Info.State = issueprompt.Clean(issue.State, false)
		for _, l := range issue.Labels {
			p.Info.Labels = append(p.Info.Labels, issueprompt.Clean(l.Name, false))
		}
	}

	if agent == "" && err == nil {
		agent = agentlabel.InferOrDefault(issueLabelNames(issue))
		p.Agent = agent
	}
	var specs []ctxstore.Entry
	var specNote string
	if specInjected(cfg, agent) {
		if l, serr := ticketSpec(repo, n); serr != nil {
			logging.Log("hook-validate-bash: reading ticket spec for %s#%d: %v", repo, n, serr)
		} else {
			if l.Found {
				specs = []ctxstore.Entry{l.Entry}
				p.Spec = &l.Entry
				p.Info.SpecKey, p.Info.SpecBytes = l.Entry.Key, len(l.Entry.Content)
			}
			specNote = l.Note()
			if fromRemote {
				specNote = joinNotes(remoteRepoNote(repo), specNote)
			}
		}
	}

	var full string
	switch {
	case err == nil:
		full = issueprompt.Task(n, issue.Title, issue.Body, specs)
	case len(specs) > 0:
		full = issueprompt.SpecSection(specs)
	}
	full = issueprompt.WithNote(full, specNote)
	full = issueprompt.Clean(full, true)
	if full == "" {
		return p
	}
	p.Info.PromptLines = strings.Count(full, "\n") + 1
	p.Prompt, p.Info.Truncated = issueprompt.Cap(full, issuePromptMaxBytes)
	return p
}

// specInjected reports whether a launch of agent gets its ticket spec: the
// agent's cross_context setting, as dispatch reads it.
func specInjected(cfg *config.Config, agent string) bool {
	if cfg == nil {
		return true
	}
	return cfg.ForAgent(agent).CrossContext
}

func issueLabelNames(i ghIssueJSON) []string {
	names := make([]string, 0, len(i.Labels))
	for _, l := range i.Labels {
		names = append(names, l.Name)
	}
	return names
}

// fetchPreviewIssue fetches issue n from the repo the dispatch resolves it
// against (cmd.resolveDispatchRepo): --repo when given, else the repo of
// --dir, else of the command's cwd. gh resolves the repo of a directory the
// way `gh repo view` does for dispatch. repo is the owner/name slug the
// issue belongs to: --repo, else read from the fetched issue's URL. When the
// fetch fails without --repo, it is the GitHub "origin" remote of dir's
// checkout (read from git config, no network) and fromRemote is set, since
// the launch, which is not bounded by issueFetchTimeout, may well resolve
// the repo and inject its spec. "" when none of these is known. repo is
// returned even when the fetch fails.
func fetchPreviewIssue(command, cwd string, n int) (issue ghIssueJSON, repo string, fromRemote bool, err error) {
	repo, dir, err := issueRepoTarget(command, cwd)
	if err != nil {
		return ghIssueJSON{}, "", false, err
	}
	issue, err = fetchIssueJSON(repo, dir, n)
	if err != nil {
		if repo == "" && dir != "" {
			if repo = dispatchplan.RepoSlugOf(dispatchplan.ProjectRoot(dir)); repo != "" {
				fromRemote = true
			}
		}
		return ghIssueJSON{}, repo, fromRemote, err
	}
	if repo == "" {
		repo = issueURLRepo(issue.URL)
	}
	return issue, repo, false, nil
}

// joinNotes joins the non-empty notes into one line.
func joinNotes(notes ...string) string {
	var out []string
	for _, n := range notes {
		if n != "" {
			out = append(out, n)
		}
	}
	return strings.Join(out, "; ")
}

// remoteRepoNote is the preview note for a spec looked up under the repo
// of the checkout's git remote because the issue fetch failed.
func remoteRepoNote(repo string) string {
	return fmt.Sprintf("the issue fetch failed, so the ticket spec key uses %s, the repo of the checkout's origin remote; the launch uses the repo `gh repo view` reports", repo)
}

// issueURLRepo is the owner/name slug of an issue (or PR) URL such as
// https://github.com/owner/name/issues/5, or "" when url is not one.
func issueURLRepo(url string) string {
	_, rest, ok := strings.Cut(url, "://")
	if !ok {
		return ""
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 5 || (parts[3] != "issues" && parts[3] != "pull") {
		return ""
	}
	slug := parts[1] + "/" + parts[2]
	if !repoSlugRE.MatchString(slug) {
		return ""
	}
	return slug
}

// fetchIssueJSON runs `gh issue view n` against repo, or in dir when repo
// is "", bounded by issueFetchTimeout.
func fetchIssueJSON(repo, dir string, n int) (ghIssueJSON, error) {
	args := []string{"issue", "view", strconv.Itoa(n), "--json", "url,title,body,state,labels"}
	if repo != "" {
		args = append(args, "--repo", repo)
	}
	ctx, cancel := context.WithTimeout(context.Background(), issueFetchTimeout)
	defer cancel()
	out, err := ghIssueView(ctx, dir, args)
	if ctx.Err() != nil {
		return ghIssueJSON{}, fmt.Errorf("timed out after %s", issueFetchTimeout)
	}
	if err != nil {
		return ghIssueJSON{}, err
	}
	var issue ghIssueJSON
	if err := json.Unmarshal(out, &issue); err != nil {
		return ghIssueJSON{}, fmt.Errorf("parsing gh output: %w", err)
	}
	return issue, nil
}

// issueRepoTarget returns where to look issue n up: repo (an owner/name
// slug, from --repo) or else dir, the directory whose repo dispatch uses.
func issueRepoTarget(command, cwd string) (repo, dir string, err error) {
	var dirFlag string
	var dirTok cmdToken
	seg := gatedDispatchSegment(command)
	for i := 0; i < len(seg); i++ {
		name, value, inline := strings.Cut(seg[i].text, "=")
		if !inline || !strings.HasPrefix(name, "--") {
			name = seg[i].text
			if !isDispatchValueFlag(name) || i+1 >= len(seg) {
				continue
			}
			i++
			value = seg[i].text
			if name == "--dir" {
				dirTok = seg[i]
			}
		} else if name == "--dir" {
			dirTok = cmdToken{text: value, expands: seg[i].expands}
		}
		switch name {
		case "--repo":
			repo = value
		case "--dir":
			dirFlag = value
		}
	}
	if repo != "" {
		if !repoSlugRE.MatchString(repo) {
			return "", "", fmt.Errorf("invalid --repo %q", repo)
		}
		return repo, "", nil
	}
	if dirTok.expands {
		return "", "", errors.New("--dir is not a literal path")
	}
	dir = paths.ExpandHome(dirFlag)
	if dir == "" || !filepath.IsAbs(dir) {
		if lineChangesContext(command) {
			return "", "", errors.New(dirChangedFirst)
		}
		dir = filepath.Join(cwd, dir)
	}
	return "", dir, nil
}

// shortReason is a one-line, terminal-safe summary of a fetch error: gh's
// first stderr line when it printed one.
func shortReason(err error) string {
	msg := err.Error()
	var ee *exec.ExitError
	if errors.As(err, &ee) && len(ee.Stderr) > 0 {
		msg = string(ee.Stderr)
	}
	msg = strings.TrimSpace(strings.SplitN(strings.TrimSpace(msg), "\n", 2)[0])
	return textutil.Truncate(issueprompt.Clean(msg, false), 80, "…")
}
