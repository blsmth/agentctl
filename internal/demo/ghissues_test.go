package demo

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestGhIssueView pins the gh stub's `gh issue view`: scene issues answer
// (in the JSON shape the dispatch approval reads), alongside the PR store,
// and anything else fails.
func TestGhIssueView(t *testing.T) {
	dir := ghStore(t)
	issues := []Issue{
		{Number: 142, Title: "Add rate limiter", Body: "Body.", Labels: []string{"go", "backend"}},
		{Number: 7, Title: "Old", State: "CLOSED"},
	}
	if err := writeIssueStore(dir, issues); err != nil {
		t.Fatal(err)
	}
	env := ghEnv{dir: dir, project: "acme-api", branch: "main"}

	out, errOut, code := gh(t, env, "issue", "view", "142", "--json", "title,body,state,labels")
	if code != 0 {
		t.Fatalf("issue view: %d %s", code, errOut)
	}
	var got struct {
		Title, Body, State string
		Labels             []struct{ Name string }
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.Title != "Add rate limiter" || got.State != "OPEN" || len(got.Labels) != 2 || got.Labels[1].Name != "backend" {
		t.Errorf("issue = %s", out)
	}
	tests := []struct {
		name    string
		args    []string
		code    int
		out     string
		errText string
	}{
		{"closed", []string{"issue", "view", "7", "--json", "state"}, 0, `{"state":"CLOSED"}`, ""},
		{"repo flag", []string{"issue", "view", "142", "--repo", "acme/acme-api", "--json", "title"}, 0, "Add rate limiter", ""},
		{"unknown repo", []string{"issue", "view", "142", "--repo", "other/x"}, 1, "", "Could not resolve to a Repository"},
		{"unknown issue", []string{"issue", "view", "999", "--json", "title"}, 1, "", "number of 999"},
		{"unknown field", []string{"issue", "view", "142", "--json", "nope"}, 1, "", "Unknown JSON field"},
		{"other issue command", []string{"issue", "list"}, 1, "", "not faked"},
		// The PR store still answers next to the issues.
		{"pr view", []string{"pr", "view", "64", "--json", "number"}, 0, `{"number":64}`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, errOut, code := gh(t, env, tt.args...)
			if code != tt.code || !strings.Contains(out, tt.out) || !strings.Contains(errOut, tt.errText) {
				t.Errorf("gh %v = (%q, %q, %d)", tt.args, out, errOut, code)
			}
		})
	}
}

// TestGhIssueViewNoStore pins that a scene without issues fails every
// issue view, as the old stub did.
func TestGhIssueViewNoStore(t *testing.T) {
	dir := t.TempDir()
	if err := writeIssueStore(dir, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, issuesFile)); !os.IsNotExist(err) {
		t.Errorf("issue store written for no issues: %v", err)
	}
	if _, _, code := gh(t, ghEnv{dir: dir, project: "acme-api"}, "issue", "view", "1"); code == 0 {
		t.Error("issue view succeeded without issues")
	}
}
