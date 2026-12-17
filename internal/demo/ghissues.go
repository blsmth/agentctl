package demo

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// issuesFile holds the scene's issues under the storyboard dir; the gh stub
// answers `gh issue view N` from it (the dispatch approval's issue preview).
const issuesFile = "issues.json"

// writeIssueStore writes the scene's issues for the gh stub. No issues
// writes nothing, so every `gh issue view` fails as it did before.
func writeIssueStore(dir string, issues []Issue) error {
	if len(issues) == 0 {
		return nil
	}
	data, err := json.MarshalIndent(issues, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(dir, issuesFile), append(data, '\n'), 0o600)
}

// readIssueStore reads the scene's issues; none is not an error.
func readIssueStore(dir string) ([]Issue, error) {
	data, err := os.ReadFile(filepath.Join(dir, issuesFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var issues []Issue
	if err := json.Unmarshal(data, &issues); err != nil {
		return nil, fmt.Errorf("reading %s: %w", issuesFile, err)
	}
	return issues, nil
}

// ghIssueView answers `gh issue view N [--repo r] [--json fields]` from the
// issue store: the repo resolves as for PRs, the issue by number.
func ghIssueView(env ghEnv, a ghArgs, o ghOut) int {
	project, err := env.repoProject(a)
	if err != nil {
		return o.fail(1, "%v", err)
	}
	if len(a.pos) == 0 {
		return o.fail(1, "gh issue view: an issue number is required")
	}
	n, err := strconv.Atoi(strings.TrimPrefix(a.pos[0], "#"))
	if err != nil {
		return o.fail(1, "invalid issue format: %q", a.pos[0])
	}
	issues, err := readIssueStore(env.dir)
	if err != nil {
		return o.fail(1, "%v", err)
	}
	for _, is := range issues {
		if is.Number == n {
			return writeIssue(is, project, a, o)
		}
	}
	return o.fail(1, "GraphQL: Could not resolve to an issue or pull request with the number of %d. (repository.issue)", n)
}

// writeIssue prints is, an issue of project, as `gh issue view --json
// fields` does, or a short plain view without --json.
func writeIssue(is Issue, project string, a ghArgs, o ghOut) int {
	state := is.State
	if state == "" {
		state = "OPEN"
	}
	labels := make([]map[string]string, 0, len(is.Labels))
	for _, l := range is.Labels {
		labels = append(labels, map[string]string{"name": l})
	}
	url := fmt.Sprintf("https://github.com/%s/%s/issues/%d", demoOwner, project, is.Number)
	all := map[string]any{"url": url, "number": is.Number, "title": is.Title, "body": is.Body, "state": state, "labels": labels}
	if !a.has("--json") {
		fmt.Fprintf(o.stdout, "%s #%d\n%s\n\n%s\n", is.Title, is.Number, state, strings.TrimSpace(is.Body))
		return 0
	}
	out := map[string]any{}
	for _, f := range strings.Split(a.flags["--json"], ",") {
		f = strings.TrimSpace(f)
		v, ok := all[f]
		if !ok {
			return o.fail(1, "Unknown JSON field: %q", f)
		}
		out[f] = v
	}
	return writeJSON(out, a.flags["--jq"], o)
}
