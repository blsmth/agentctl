package demo

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The demo's fake gh: `gh` on the demo PATH runs the seeder's gh-stub
// subcommand, which answers the pull-request calls agentctl and scripted
// turns make (pr create/view/checks/merge/list/diff/review/comment, repo
// view, and the REST paths the hub's CI chip reads) from the scene's PRs in
// <storyboard>/prs.json. It never reaches the network; anything else fails
// the way the old stub did.

// ghShim is the demo's `gh` on PATH.
func ghShim(self, storyboard string) string {
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	return fmt.Sprintf("#!/bin/sh\n%s=%s exec %s gh-stub \"$@\"\n", storyboardEnv, q(storyboard), q(self))
}

// prEnv names the PR a worker script opens; the fake claude sets it for
// the commands its entries run, so `gh pr create` opens that one.
const prEnv = "DEMO_WORKER_PR"

// ghEnv is what one gh call knows about where it runs.
type ghEnv struct {
	dir     string // storyboard dir (the PR store)
	project string // project of the cwd ("" outside ~/code)
	branch  string // git branch of the cwd
	pr      int    // DEMO_WORKER_PR
}

// RunGhStub is the gh-stub subcommand: it answers args from the PR store
// and returns gh's exit code.
func RunGhStub(args []string, stdout, stderr io.Writer) int {
	cwd, _ := os.Getwd()
	home, _ := os.UserHomeDir()
	env := ghEnv{dir: os.Getenv(storyboardEnv), project: projectOf(home, cwd), branch: gitBranch(cwd)}
	env.pr, _ = strconv.Atoi(os.Getenv(prEnv))
	return runGh(env, args, stdout, stderr)
}

// gitBranch is the branch checked out in dir ("" when unknown).
func gitBranch(dir string) string {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// ghArgs is a parsed gh command line: positionals and flag values.
type ghArgs struct {
	pos   []string
	flags map[string]string
}

// ghBoolFlags take no value.
var ghBoolFlags = map[string]bool{
	"--squash": true, "--merge": true, "--rebase": true, "--delete-branch": true,
	"--approve": true, "--comment": true, "--request-changes": true, "--web": true,
	"--draft": true, "--fill": true, "--auto": true, "--admin": true, "--name-only": true,
	"--watch": true, "--required": true, "--fail-fast": true, "--patch": true,
	"--paginate": true, "--include": true, "--silent": true, "--verbose": true,
}

// ghAliases maps short flags to their long names; subAliases override them
// per pr subcommand (gh reuses letters: -s is --state for list, --squash
// for merge).
var (
	ghAliases = map[string]string{
		"-R": "--repo", "-q": "--jq", "-t": "--title", "-b": "--body", "-B": "--base", "-H": "--head",
		"-s": "--state", "-L": "--limit", "-F": "--body-file", "-l": "--label", "-w": "--web",
		"-f": "--fill", "-X": "--method", "-i": "--include", "-d": "--draft",
	}
	subAliases = map[string]map[string]string{
		"merge":  {"-s": "--squash", "-m": "--merge", "-r": "--rebase", "-d": "--delete-branch"},
		"review": {"-a": "--approve", "-c": "--comment", "-r": "--request-changes"},
		"api":    {"-f": "--raw-field", "-F": "--field"},
	}
)

// parseGhArgs parses the arguments after `gh pr <sub>` (sub is "" for
// other commands).
func parseGhArgs(args []string, sub string) ghArgs {
	a := ghArgs{flags: map[string]string{}}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			a.pos = append(a.pos, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			a.pos = append(a.pos, arg)
			continue
		}
		name, val, hasVal := strings.Cut(arg, "=")
		if long, ok := subAliases[sub][name]; ok {
			name = long
		} else if long, ok := ghAliases[name]; ok {
			name = long
		}
		switch {
		case hasVal:
			a.flags[name] = val
		case ghBoolFlags[name]:
			a.flags[name] = "true"
		case i+1 < len(args):
			a.flags[name] = args[i+1]
			i++
		default:
			a.flags[name] = ""
		}
	}
	return a
}

func (a ghArgs) has(name string) bool { _, ok := a.flags[name]; return ok }

// ghOut collects one call's output.
type ghOut struct {
	stdout, stderr io.Writer
}

func (o ghOut) fail(code int, format string, args ...any) int {
	fmt.Fprintf(o.stderr, format+"\n", args...)
	return code
}

func runGh(env ghEnv, args []string, stdout, stderr io.Writer) int {
	o := ghOut{stdout: stdout, stderr: stderr}
	if len(args) == 0 {
		return o.fail(1, "gh: no command (agentctl demo)")
	}
	switch args[0] {
	case "--version", "version":
		fmt.Fprintln(stdout, "gh version 2.63.0 (agentctl demo)")
		return 0
	case "auth":
		if len(args) > 1 && args[1] == "status" {
			fmt.Fprintf(stdout, "github.com\n  ✓ Logged in to github.com account %s (keyring)\n", defaultPRAuthor)
			return 0
		}
	case "pr":
		if len(args) > 1 {
			return runGhPR(env, args[1], parseGhArgs(args[2:], args[1]), o)
		}
	case "repo":
		if len(args) > 1 && args[1] == "view" {
			return ghRepoView(env, parseGhArgs(args[2:], ""), o)
		}
	case "api":
		return ghAPI(env, parseGhArgs(args[1:], "api"), o)
	case "issue":
		if len(args) > 1 && args[1] == "view" {
			return ghIssueView(env, parseGhArgs(args[2:], ""), o)
		}
	}
	return o.fail(1, "gh %s: not faked in the agentctl demo", strings.Join(args, " "))
}

// repoProject is the project a call is about: --repo owner/name, else the
// cwd's project.
func (env ghEnv) repoProject(a ghArgs) (string, error) {
	if r := a.flags["--repo"]; r != "" {
		owner, name, ok := strings.Cut(strings.TrimPrefix(r, "github.com/"), "/")
		if !ok || owner != demoOwner || name == "" {
			return "", fmt.Errorf("GraphQL: Could not resolve to a Repository with the name '%s'. (repository)", r)
		}
		return name, nil
	}
	if env.project == "" {
		return "", fmt.Errorf("failed to determine base repo: no git remotes found")
	}
	return env.project, nil
}

func runGhPR(env ghEnv, sub string, a ghArgs, o ghOut) int {
	var st *prStore
	project, err := env.repoProject(a)
	if err != nil {
		return o.fail(1, "%v", err)
	}
	switch sub {
	case "create":
		return ghPRCreate(env, project, a, o)
	case "list":
		if st, err = readPRStore(env.dir); err != nil {
			return o.fail(1, "%v", err)
		}
		return ghPRList(st, project, a, o)
	case "view", "checks", "diff":
		if st, err = readPRStore(env.dir); err != nil {
			return o.fail(1, "%v", err)
		}
		p, code := resolvePR(st, env, project, a, o)
		if p == nil {
			return code
		}
		switch sub {
		case "view":
			return ghPRView(*p, a, o)
		case "checks":
			return ghPRChecks(*p, o)
		}
		return ghPRDiff(*p, a, o)
	case "merge", "review", "comment", "close", "ready":
		return ghPRMutate(env, project, sub, a, o)
	}
	return o.fail(1, "gh pr %s: not faked in the agentctl demo", sub)
}

// resolvePR finds the PR the first positional names (number, URL or
// branch), else the cwd branch's PR.
func resolvePR(st *prStore, env ghEnv, project string, a ghArgs, o ghOut) (*PR, int) {
	sel := ""
	if len(a.pos) > 0 {
		sel = a.pos[0]
	}
	if sel == "" {
		if p := st.byBranch(project, env.branch); p != nil {
			return p, 0
		}
		return nil, o.fail(1, "no pull requests found for branch %q", env.branch)
	}
	if u, ok := strings.CutPrefix(sel, demoHost+demoOwner+"/"); ok {
		proj, rest, _ := strings.Cut(u, "/pull/")
		project, sel = proj, rest
	}
	sel = strings.TrimPrefix(sel, "#")
	if n, err := strconv.Atoi(sel); err == nil {
		if p := st.visible(project, n); p != nil {
			return p, 0
		}
		return nil, o.fail(1, "GraphQL: Could not resolve to a PullRequest with the number of %d. (repository.pullRequest)", n)
	}
	if p := st.byBranch(project, sel); p != nil {
		return p, 0
	}
	return nil, o.fail(1, "no pull requests found for branch %q", sel)
}

func ghPRCreate(env ghEnv, project string, a ghArgs, o ghOut) int {
	branch := a.flags["--head"]
	if branch == "" {
		branch = env.branch
	}
	var created PR
	var exists string
	err := updatePRStore(env.dir, func(st *prStore) (bool, error) {
		if p := st.byBranch(project, branch); p != nil && p.State == "open" {
			exists = p.URL()
			return false, nil
		}
		var p *PR
		if env.pr > 0 {
			if q := st.find(project, env.pr); q != nil && !q.Opened {
				p = q
			}
		}
		if p == nil {
			for i := range st.PRs {
				q := &st.PRs[i]
				if q.Project == project && !q.Opened && (q.Branch == "" || q.Branch == branch) && (p == nil || q.Number < p.Number) {
					p = q
				}
			}
		}
		if p == nil {
			n := st.nextNumber(project)
			if env.pr > 0 && st.find(project, env.pr) == nil {
				n = env.pr
			}
			st.PRs = append(st.PRs, PR{Number: n, Project: project, Author: defaultPRAuthor,
				State: "open", Checks: "pass", Mergeable: "yes"})
			p = &st.PRs[len(st.PRs)-1]
		}
		p.Opened, p.Branch = true, branch
		if t := a.flags["--title"]; t != "" && p.Title == "" {
			p.Title = t
		}
		if p.Title == "" {
			p.Title = "Demo change"
		}
		if b := a.flags["--body"]; b != "" && p.Body == "" {
			p.Body = b
		}
		created = *p
		return true, nil
	})
	switch {
	case err != nil:
		return o.fail(1, "%v", err)
	case exists != "":
		return o.fail(1, "a pull request for branch %q into branch %q already exists:\n%s", branch, "main", exists)
	}
	fmt.Fprintln(o.stdout, created.URL())
	return 0
}

func ghPRList(st *prStore, project string, a ghArgs, o ghOut) int {
	state := a.flags["--state"]
	if state == "" {
		state = "open"
	}
	var out []PR
	for _, p := range st.PRs {
		if p.Project != project || !p.Opened {
			continue
		}
		if state != "all" && p.State != state {
			continue
		}
		if h := a.flags["--head"]; h != "" && p.Branch != h {
			continue
		}
		out = append(out, p)
	}
	slices.SortFunc(out, func(x, y PR) int { return y.Number - x.Number })
	if fields := a.flags["--json"]; a.has("--json") {
		var list []any
		for _, p := range out {
			obj, err := prJSON(p, fields)
			if err != nil {
				return o.fail(1, "%v", err)
			}
			list = append(list, obj)
		}
		if list == nil {
			list = []any{}
		}
		return writeJSON(list, a.flags["--jq"], o)
	}
	if len(out) == 0 {
		fmt.Fprintf(o.stdout, "no open pull requests in %s/%s\n", demoOwner, project)
		return 0
	}
	for _, p := range out {
		fmt.Fprintf(o.stdout, "#%d\t%s\t%s\t%s\n", p.Number, p.Title, p.Branch, strings.ToUpper(p.State))
	}
	return 0
}

func ghPRView(p PR, a ghArgs, o ghOut) int {
	if a.has("--json") {
		obj, err := prJSON(p, a.flags["--json"])
		if err != nil {
			return o.fail(1, "%v", err)
		}
		return writeJSON(obj, a.flags["--jq"], o)
	}
	state := map[string]string{"open": "Open", "merged": "Merged", "closed": "Closed"}[p.State]
	fmt.Fprintf(o.stdout, "%s %s#%d\n", p.Title, p.slug(), p.Number)
	fmt.Fprintf(o.stdout, "%s • %s wants to merge 1 commit into main from %s • +%d -%d\n", state, p.Author, p.Branch, p.Additions, p.Deletions)
	fmt.Fprintf(o.stdout, "Checks: %s\n", checksSummary(p.Checks))
	if p.Body != "" {
		fmt.Fprintf(o.stdout, "\n  %s\n", strings.ReplaceAll(strings.TrimSpace(p.Body), "\n", "\n  "))
	}
	fmt.Fprintf(o.stdout, "\nView this pull request on GitHub: %s\n", p.URL())
	return 0
}

// demoChecks are the CI checks every demo PR runs.
var demoChecks = []string{"build", "lint", "test"}

// checkStates are each demo check's state for a PR's checks value.
func checkStates(checks string) []string {
	switch checks {
	case "fail":
		return []string{"pass", "pass", "fail"}
	case "pending":
		return []string{"pass", "pass", "pending"}
	case "none":
		return nil
	}
	return []string{"pass", "pass", "pass"}
}

func checksSummary(checks string) string {
	switch checks {
	case "fail":
		return "✗ 1 failing, 2 passing"
	case "pending":
		return "- 1 pending, 2 passing"
	case "none":
		return "none"
	}
	return "✓ 3 passing"
}

func ghPRChecks(p PR, o ghOut) int {
	states := checkStates(p.Checks)
	if len(states) == 0 {
		return o.fail(1, "no checks reported on the '%s' branch", p.Branch)
	}
	head, code := "All checks were successful", 0
	switch p.Checks {
	case "fail":
		head, code = "Some checks were not successful", 1
	case "pending":
		head, code = "Some checks are still pending", 8
	}
	count := func(s string) int {
		n := 0
		for _, x := range states {
			if x == s {
				n++
			}
		}
		return n
	}
	fmt.Fprintln(o.stdout, head)
	fmt.Fprintf(o.stdout, "0 cancelled, %d failing, %d successful, 0 skipped, and %d pending checks\n\n",
		count("fail"), count("pass"), count("pending"))
	glyph := map[string]string{"pass": "✓", "fail": "X", "pending": "*"}
	for i, name := range demoChecks {
		elapsed := []string{"1m12s", "34s", "2m41s"}[i]
		if states[i] == "pending" {
			elapsed = "0"
		}
		fmt.Fprintf(o.stdout, "%s  %-6s %6s  %s/checks\n", glyph[states[i]], name, elapsed, p.URL())
	}
	return code
}

func ghPRDiff(p PR, a ghArgs, o ghOut) int {
	if a.has("--name-only") {
		for _, f := range p.Files {
			fmt.Fprintln(o.stdout, f)
		}
		return 0
	}
	if p.Diff != "" {
		fmt.Fprint(o.stdout, strings.TrimRight(p.Diff, "\n")+"\n")
		return 0
	}
	for _, f := range p.Files {
		fmt.Fprintf(o.stdout, "diff --git a/%s b/%s\n--- a/%s\n+++ b/%s\n", f, f, f, f)
	}
	return 0
}

// ghPRMutate runs merge, review, comment, close and ready under the store
// lock.
func ghPRMutate(env ghEnv, project, sub string, a ghArgs, o ghOut) int {
	var msg string
	code := 0
	var errOut strings.Builder
	err := updatePRStore(env.dir, func(st *prStore) (bool, error) {
		p, c := resolvePR(st, env, project, a, ghOut{stdout: io.Discard, stderr: &errOut})
		if p == nil {
			code = c
			return false, nil
		}
		ref := fmt.Sprintf("%s#%d", p.slug(), p.Number)
		switch sub {
		case "merge":
			switch {
			case p.State == "merged":
				msg, code = fmt.Sprintf("X Pull request %s (%s) was already merged", ref, p.Title), 1
			case p.State == "closed":
				msg, code = fmt.Sprintf("X Pull request %s (%s) is closed", ref, p.Title), 1
			case p.Mergeable == "no":
				msg, code = fmt.Sprintf("X Pull request %s is not mergeable: the merge commit cannot be cleanly created.", ref), 1
			case p.Checks == "fail" || p.Checks == "pending":
				msg, code = fmt.Sprintf("X Pull request %s is not mergeable: the base branch policy prohibits the merge.", ref), 1
			}
			if code != 0 {
				return false, nil
			}
			verb := "Merged"
			switch {
			case a.has("--squash"):
				verb = "Squashed and merged"
			case a.has("--rebase"):
				verb = "Rebased and merged"
			}
			p.State = "merged"
			msg = fmt.Sprintf("✓ %s pull request %s (%s)", verb, ref, p.Title)
			if a.has("--delete-branch") && p.Branch != "" {
				msg += fmt.Sprintf("\n✓ Deleted remote branch %s", p.Branch)
			}
		case "review":
			switch {
			case a.has("--approve"):
				p.Review, msg = "APPROVED", "✓ Approved pull request "+ref
			case a.has("--request-changes"):
				p.Review, msg = "CHANGES_REQUESTED", "+ Requested changes to pull request "+ref
			default:
				msg = "- Reviewed pull request " + ref
			}
		case "comment":
			msg = p.URL() + "#issuecomment-1"
			return false, nil
		case "close":
			if p.State != "open" {
				msg, code = fmt.Sprintf("! Pull request %s (%s) is already %s", ref, p.Title, p.State), 0
				return false, nil
			}
			p.State, msg = "closed", fmt.Sprintf("✓ Closed pull request %s (%s)", ref, p.Title)
		case "ready":
			msg = fmt.Sprintf("✓ Pull request %s is marked as \"ready for review\"", ref)
			return false, nil
		}
		return true, nil
	})
	if err != nil {
		return o.fail(1, "%v", err)
	}
	if errOut.Len() > 0 {
		fmt.Fprint(o.stderr, errOut.String())
	}
	if msg != "" {
		w := o.stdout
		if code != 0 {
			w = o.stderr
		}
		fmt.Fprintln(w, msg)
	}
	return code
}

// prJSON is the PR as `gh pr view --json fields` shows it.
func prJSON(p PR, fields string) (map[string]any, error) {
	all := prJSONFields(p)
	out := map[string]any{}
	for _, f := range strings.Split(fields, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		v, ok := all[f]
		if !ok {
			return nil, fmt.Errorf("Unknown JSON field: %q", f)
		}
		out[f] = v
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("specify one or more comma-separated fields for `--json`")
	}
	return out, nil
}

func prJSONFields(p PR) map[string]any {
	files := []map[string]any{}
	for _, f := range p.Files {
		files = append(files, map[string]any{"path": f, "additions": 0, "deletions": 0})
	}
	var rollup []map[string]any
	for i, s := range checkStates(p.Checks) {
		run := map[string]any{"__typename": "CheckRun", "name": demoChecks[i], "status": "COMPLETED", "conclusion": "SUCCESS"}
		switch s {
		case "fail":
			run["conclusion"] = "FAILURE"
		case "pending":
			run["status"], run["conclusion"] = "IN_PROGRESS", ""
		}
		rollup = append(rollup, run)
	}
	if rollup == nil {
		rollup = []map[string]any{}
	}
	mergeable := map[string]string{"yes": "MERGEABLE", "no": "CONFLICTING", "unknown": "UNKNOWN"}[p.Mergeable]
	mergeState := "CLEAN"
	switch {
	case p.Mergeable == "no":
		mergeState = "DIRTY"
	case p.Checks == "fail":
		mergeState = "BLOCKED"
	case p.Checks == "pending":
		mergeState = "UNSTABLE"
	}
	return map[string]any{
		"number":            p.Number,
		"title":             p.Title,
		"url":               p.URL(),
		"body":              p.Body,
		"state":             strings.ToUpper(p.State),
		"isDraft":           false,
		"baseRefName":       "main",
		"headRefName":       p.Branch,
		"headRefOid":        p.headSHA(),
		"author":            map[string]any{"login": p.Author},
		"files":             files,
		"additions":         p.Additions,
		"deletions":         p.Deletions,
		"changedFiles":      len(p.Files),
		"statusCheckRollup": rollup,
		"mergeable":         mergeable,
		"mergeStateStatus":  mergeState,
		"reviewDecision":    p.Review,
		"createdAt":         time.Now().Add(-time.Hour).UTC().Format(time.RFC3339),
	}
}

// writeJSON prints v as gh does, through --jq when set.
func writeJSON(v any, jq string, o ghOut) int {
	if jq != "" {
		r, err := applyJQ(v, jq)
		if err != nil {
			return o.fail(1, "%v", err)
		}
		if s, ok := r.(string); ok {
			fmt.Fprintln(o.stdout, s)
			return 0
		}
		v = r
	}
	data, err := json.Marshal(v)
	if err != nil {
		return o.fail(1, "%v", err)
	}
	fmt.Fprintln(o.stdout, string(data))
	return 0
}

// applyJQ evaluates the path expressions agentctl uses (.a.b); anything
// richer is an error.
func applyJQ(v any, expr string) (any, error) {
	expr = strings.TrimSpace(expr)
	if expr == "." {
		return v, nil
	}
	if !strings.HasPrefix(expr, ".") {
		return nil, fmt.Errorf("jq %q: only .field paths are faked in the agentctl demo", expr)
	}
	// Round-trip so maps of typed values become map[string]any.
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var cur any
	if err := json.Unmarshal(data, &cur); err != nil {
		return nil, err
	}
	for _, f := range strings.Split(strings.TrimPrefix(expr, "."), ".") {
		m, ok := cur.(map[string]any)
		if !ok || f == "" || strings.ContainsAny(f, "[]|() ") {
			return nil, fmt.Errorf("jq %q: only .field paths are faked in the agentctl demo", expr)
		}
		cur = m[f]
	}
	return cur, nil
}

func ghRepoView(env ghEnv, a ghArgs, o ghOut) int {
	project := env.project
	if len(a.pos) > 0 {
		a.flags["--repo"] = a.pos[0]
	}
	if a.flags["--repo"] != "" {
		var err error
		if project, err = env.repoProject(a); err != nil {
			return o.fail(1, "%v", err)
		}
	}
	if project == "" {
		return o.fail(1, "no git remotes found")
	}
	slug := demoOwner + "/" + project
	obj := map[string]any{
		"nameWithOwner":    slug,
		"name":             project,
		"owner":            map[string]any{"login": demoOwner},
		"url":              demoHost + slug,
		"defaultBranchRef": map[string]any{"name": "main"},
	}
	if a.has("--json") {
		out := map[string]any{}
		for _, f := range strings.Split(a.flags["--json"], ",") {
			v, ok := obj[strings.TrimSpace(f)]
			if !ok {
				return o.fail(1, "Unknown JSON field: %q", f)
			}
			out[strings.TrimSpace(f)] = v
		}
		return writeJSON(out, a.flags["--jq"], o)
	}
	fmt.Fprintf(o.stdout, "%s\n%s\n", slug, demoHost+slug)
	return 0
}

// ghAPI answers the REST reads agentctl makes: a PR, its head's check runs
// and combined status, and the user. Writes are not faked.
func ghAPI(env ghEnv, a ghArgs, o ghOut) int {
	if m := strings.ToUpper(a.flags["--method"]); m != "" && m != "GET" {
		return o.fail(1, "gh api -X %s: not faked in the agentctl demo", m)
	}
	// Fields make gh send a POST unless -X says otherwise.
	if a.has("--raw-field") || a.has("--field") || a.has("--input") {
		return o.fail(1, "gh api with fields (a write): not faked in the agentctl demo")
	}
	if len(a.pos) == 0 {
		return o.fail(1, "gh api: an endpoint is required")
	}
	path, _, _ := strings.Cut(strings.TrimPrefix(a.pos[0], "/"), "?")
	if path == "user" {
		return writeJSON(map[string]any{"login": defaultPRAuthor}, a.flags["--jq"], o)
	}
	parts := strings.Split(path, "/")
	if len(parts) < 5 || parts[0] != "repos" || parts[1] != demoOwner {
		return o.fail(1, "gh api %s: not faked in the agentctl demo", path)
	}
	st, err := readPRStore(env.dir)
	if err != nil {
		return o.fail(1, "%v", err)
	}
	project := parts[2]
	notFound := func() int { return o.fail(1, "gh: Not Found (HTTP 404)") }
	switch {
	case parts[3] == "pulls" && len(parts) == 5:
		n, _ := strconv.Atoi(parts[4])
		p := st.visible(project, n)
		if p == nil {
			return notFound()
		}
		state := "open"
		if p.State != "open" {
			state = "closed"
		}
		var mergeable any
		if p.Mergeable != "unknown" {
			mergeable = p.Mergeable == "yes"
		}
		return writeJSON(map[string]any{
			"number": p.Number, "title": p.Title, "state": state, "merged": p.State == "merged",
			"html_url": p.URL(), "mergeable": mergeable,
			"head": map[string]any{"sha": p.headSHA(), "ref": p.Branch},
			"base": map[string]any{"ref": "main"},
			"user": map[string]any{"login": p.Author},
		}, a.flags["--jq"], o)
	case parts[3] == "commits" && len(parts) == 6:
		p := prBySHA(st, project, parts[4])
		if p == nil {
			return notFound()
		}
		states := checkStates(p.Checks)
		switch parts[5] {
		case "check-runs":
			runs := []map[string]any{}
			for i, s := range states {
				run := map[string]any{"name": demoChecks[i], "status": "completed", "conclusion": "success"}
				switch s {
				case "fail":
					run["conclusion"] = "failure"
				case "pending":
					run["status"], run["conclusion"] = "in_progress", nil
				}
				runs = append(runs, run)
			}
			return writeJSON(map[string]any{"total_count": len(runs), "check_runs": runs}, a.flags["--jq"], o)
		case "status":
			return writeJSON(map[string]any{"state": "pending", "total_count": 0, "statuses": []any{}}, a.flags["--jq"], o)
		}
	}
	return o.fail(1, "gh api %s: not faked in the agentctl demo", path)
}

// prBySHA finds the opened PR whose head is sha.
func prBySHA(st *prStore, project, sha string) *PR {
	for i := range st.PRs {
		p := &st.PRs[i]
		if p.Project == project && p.Opened && p.headSHA() == sha {
			return p
		}
	}
	return nil
}
