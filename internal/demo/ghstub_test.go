package demo

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// ghStore seeds a PR store in a temp dir: PR 64 (acme-api, open, passing,
// opened from agent/x/limiter), PR 65 (acme-api, a worker's, not opened
// yet), PR 31 (billing-svc, failing checks) and PR 12 (acme-api, a
// conflict).
func ghStore(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	st := &prStore{Branches: map[string]string{"acme-api": "main", "billing-svc": "main"}, PRs: []PR{
		{Number: 64, Project: "acme-api", Title: "Add orders rate limiter", Branch: "agent/x/limiter", Author: "dana-demo",
			State: "open", Checks: "pass", Mergeable: "yes", Files: []string{"internal/api/ratelimit.go"}, Additions: 58, Opened: true},
		{Number: 65, Project: "acme-api", Title: "Worker PR", Author: "dana-demo", State: "open", Checks: "pass", Mergeable: "yes"},
		{Number: 31, Project: "billing-svc", Title: "Idempotency", Branch: "agent/x/idem", Author: "dana-demo",
			State: "open", Checks: "fail", Mergeable: "yes", Opened: true},
		{Number: 12, Project: "acme-api", Title: "Conflicted", Branch: "agent/x/old", Author: "dana-demo",
			State: "open", Checks: "pass", Mergeable: "no", Opened: true},
	}}
	if err := writePRStore(dir, st); err != nil {
		t.Fatal(err)
	}
	return dir
}

func gh(t *testing.T, env ghEnv, args ...string) (string, string, int) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := runGh(env, args, &out, &errOut)
	return out.String(), errOut.String(), code
}

func TestGhStub(t *testing.T) {
	dir := ghStore(t)
	env := ghEnv{dir: dir, project: "acme-api", branch: "agent/x/limiter"}
	tests := []struct {
		name    string
		args    []string
		code    int
		out     string // substring of stdout
		errText string // substring of stderr
	}{
		{"view by number", []string{"pr", "view", "64"}, 0, "Add orders rate limiter acme/acme-api#64", ""},
		{"view current branch", []string{"pr", "view"}, 0, "acme/acme-api#64", ""},
		{"view url", []string{"pr", "view", "https://github.com/acme/billing-svc/pull/31"}, 0, "Idempotency acme/billing-svc#31", ""},
		{"view unopened", []string{"pr", "view", "65"}, 1, "", "Could not resolve to a PullRequest with the number of 65"},
		{"view jq", []string{"pr", "view", "64", "--json", "headRefName", "--jq", ".headRefName"}, 0, "agent/x/limiter\n", ""},
		{"view unknown field", []string{"pr", "view", "64", "--json", "nope"}, 1, "", `Unknown JSON field: "nope"`},
		{"view other repo", []string{"pr", "view", "31", "-R", "acme/billing-svc", "--json", "state"}, 0, `{"state":"OPEN"}`, ""},
		{"view unknown repo", []string{"pr", "view", "1", "--repo", "other/x"}, 1, "", "Could not resolve to a Repository"},
		{"checks pass", []string{"pr", "checks", "64"}, 0, "All checks were successful", ""},
		{"checks fail", []string{"pr", "checks", "31", "--repo", "acme/billing-svc"}, 1, "1 failing, 2 successful", ""},
		{"diff names", []string{"pr", "diff", "64", "--name-only"}, 0, "internal/api/ratelimit.go\n", ""},
		{"list", []string{"pr", "list"}, 0, "#64\tAdd orders rate limiter", ""},
		{"list json", []string{"pr", "list", "--state", "open", "--json", "number,headRefName"}, 0, `{"headRefName":"agent/x/limiter","number":64}`, ""},
		{"merge conflict", []string{"pr", "merge", "12", "--squash"}, 1, "", "is not mergeable: the merge commit cannot be cleanly created"},
		{"merge failing checks", []string{"pr", "merge", "31", "-s", "-R", "acme/billing-svc"}, 1, "", "base branch policy prohibits"},
		{"review approve", []string{"pr", "review", "64", "--approve"}, 0, "✓ Approved pull request acme/acme-api#64", ""},
		{"repo view jq", []string{"repo", "view", "--json", "nameWithOwner", "--jq", ".nameWithOwner"}, 0, "acme/acme-api\n", ""},
		{"api user", []string{"api", "user", "--jq", ".login"}, 0, "dana-demo\n", ""},
		{"api write refused", []string{"api", "-X", "POST", "repos/acme/acme-api/pulls"}, 1, "", "not faked"},
		{"api fields refused", []string{"api", "repos/acme/acme-api/pulls/64/reviews", "-f", "event=APPROVE"}, 1, "", "with fields (a write)"},
		{"issue not faked", []string{"issue", "list"}, 1, "", "not faked in the agentctl demo"},
		{"unknown issue", []string{"issue", "view", "3"}, 1, "", "number of 3"},
		{"no args", nil, 1, "", "no command"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, errOut, code := gh(t, env, tt.args...)
			if code != tt.code {
				t.Errorf("exit = %d, want %d (stdout %q, stderr %q)", code, tt.code, out, errOut)
			}
			if !strings.Contains(out, tt.out) {
				t.Errorf("stdout = %q, want it to contain %q", out, tt.out)
			}
			if !strings.Contains(errOut, tt.errText) {
				t.Errorf("stderr = %q, want it to contain %q", errOut, tt.errText)
			}
		})
	}
}

func TestGhStubMerge(t *testing.T) {
	dir := ghStore(t)
	env := ghEnv{dir: dir, project: "acme-api"}
	out, _, code := gh(t, env, "pr", "merge", "64", "--squash", "--delete-branch")
	if code != 0 || !strings.Contains(out, "✓ Squashed and merged pull request acme/acme-api#64 (Add orders rate limiter)") ||
		!strings.Contains(out, "Deleted remote branch agent/x/limiter") {
		t.Fatalf("merge = %d %q", code, out)
	}
	out, _, _ = gh(t, env, "pr", "view", "64", "--json", "state")
	if !strings.Contains(out, `"MERGED"`) {
		t.Errorf("state after merge = %q", out)
	}
	if _, errOut, code := gh(t, env, "pr", "merge", "64"); code != 1 || !strings.Contains(errOut, "was already merged") {
		t.Errorf("second merge = %d %q", code, errOut)
	}
	if out, _, _ := gh(t, env, "pr", "list"); strings.Contains(out, "#64") {
		t.Errorf("open list still has the merged PR: %q", out)
	}
}

func TestGhStubCreate(t *testing.T) {
	tests := []struct {
		name   string
		env    ghEnv
		args   []string
		want   string
		branch string
	}{
		{"opens the worker's PR", ghEnv{project: "acme-api", branch: "agent/go-engineer/adhoc-1", pr: 65}, nil,
			"https://github.com/acme/acme-api/pull/65\n", "agent/go-engineer/adhoc-1"},
		{"opens the lowest unopened PR", ghEnv{project: "acme-api", branch: "agent/go-engineer/adhoc-2"}, nil,
			"https://github.com/acme/acme-api/pull/65\n", "agent/go-engineer/adhoc-2"},
		{"allocates a new number", ghEnv{project: "billing-svc", branch: "feature"}, []string{"--title", "New thing"},
			"https://github.com/acme/billing-svc/pull/101\n", "feature"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.env.dir = ghStore(t)
			out, errOut, code := gh(t, tt.env, append([]string{"pr", "create"}, tt.args...)...)
			if code != 0 || out != tt.want {
				t.Fatalf("create = %d %q %q, want %q", code, out, errOut, tt.want)
			}
			out, _, _ = gh(t, tt.env, "pr", "view", "--json", "headRefName,headRefOid")
			var got struct{ HeadRefName, HeadRefOid string }
			if err := json.Unmarshal([]byte(out), &got); err != nil || got.HeadRefName != tt.branch || len(got.HeadRefOid) != 40 {
				t.Errorf("view after create = %q (%v)", out, err)
			}
		})
	}

	env := ghEnv{dir: ghStore(t), project: "acme-api", branch: "agent/x/limiter"}
	if _, errOut, code := gh(t, env, "pr", "create"); code != 1 || !strings.Contains(errOut, "already exists") {
		t.Errorf("create on a branch with an open PR = %d %q", code, errOut)
	}
}

func TestGhStubAPI(t *testing.T) {
	dir := ghStore(t)
	env := ghEnv{dir: dir}
	out, _, code := gh(t, env, "api", "repos/acme/acme-api/pulls/64")
	var pull struct {
		State string
		Head  struct{ SHA string }
	}
	if code != 0 || json.Unmarshal([]byte(out), &pull) != nil || pull.State != "open" || len(pull.Head.SHA) != 40 {
		t.Fatalf("pulls/64 = %d %q", code, out)
	}
	out, _, _ = gh(t, env, "api", "/repos/acme/acme-api/commits/"+pull.Head.SHA+"/check-runs?per_page=100")
	if !strings.Contains(out, `"total_count":3`) || strings.Contains(out, "failure") {
		t.Errorf("check-runs = %q", out)
	}
	if _, _, code := gh(t, env, "api", "repos/acme/acme-api/pulls/65"); code != 1 {
		t.Errorf("unopened PR via api: exit %d, want 1", code)
	}
}

func TestOpenPRRecord(t *testing.T) {
	dir := ghStore(t)
	if err := openPRRecord(dir, "acme-api", 65, "agent/x/w", "Ignored"); err != nil {
		t.Fatal(err)
	}
	if err := openPRRecord(dir, "docs-site", 7, "agent/x/docs", "Docs pass"); err != nil {
		t.Fatal(err)
	}
	st, err := readPRStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if p := st.visible("acme-api", 65); p == nil || p.Branch != "agent/x/w" || p.Title != "Worker PR" {
		t.Errorf("PR 65 = %+v", p)
	}
	if p := st.visible("docs-site", 7); p == nil || p.Title != "Docs pass" || p.Checks != "pass" {
		t.Errorf("PR 7 = %+v", p)
	}
}

func TestScenePRs(t *testing.T) {
	s, err := ParseScene([]byte(storyScene + `prs:
  - number: 64
    project: acme-api
    title: Add orders rate limiter
    checks: pending
  - number: 70
    project: billing-svc
    title: Already open
`))
	if err != nil {
		t.Fatal(err)
	}
	st := scenePRs(s)
	if p := st.find("acme-api", 64); p == nil || p.Opened || p.Checks != "pending" || p.Author != defaultPRAuthor {
		t.Errorf("worker PR 64 = %+v, want unopened with the scene's checks", p)
	}
	if p := st.find("billing-svc", 70); p == nil || !p.Opened || p.Mergeable != "yes" {
		t.Errorf("PR 70 = %+v, want opened with defaults", p)
	}
}

func TestParseScenePRErrors(t *testing.T) {
	tests := []struct{ name, prs, want string }{
		{"no number", "  - {project: acme-api}\n", "prs[0].number: required"},
		{"unknown project", "  - {number: 1, project: nope}\n", `prs[0].project: unknown project "nope"`},
		{"bad checks", "  - {number: 1, project: acme-api, checks: green}\n", `prs[0].checks: "green"`},
		{"bad state", "  - {number: 1, project: acme-api, state: draft}\n", `prs[0].state: "draft"`},
		{"bad mergeable", "  - {number: 1, project: acme-api, mergeable: maybe}\n", `prs[0].mergeable: "maybe"`},
		{"duplicate", "  - {number: 1, project: acme-api}\n  - {number: 1, project: acme-api}\n", "duplicate PR 1 in project acme-api"},
		{"bad file", "  - {number: 1, project: acme-api, files: [/etc/passwd]}\n", "prs[0].files"},
		{"unknown key", "  - {number: 1, project: acme-api, colour: red}\n", "field colour not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseScene([]byte(minimalScene + "prs:\n" + tt.prs))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestParseGhArgs(t *testing.T) {
	a := parseGhArgs([]string{"64", "-s", "-d", "--repo=acme/x"}, "merge")
	if a.flags["--squash"] != "true" || a.flags["--delete-branch"] != "true" || a.flags["--repo"] != "acme/x" || a.pos[0] != "64" {
		t.Errorf("merge args = %+v", a)
	}
	a = parseGhArgs([]string{"-s", "all", "-L", "5"}, "list")
	if a.flags["--state"] != "all" || a.flags["--limit"] != "5" || len(a.pos) != 0 {
		t.Errorf("list args = %+v", a)
	}
}

func TestApplyJQ(t *testing.T) {
	v := map[string]any{"a": map[string]any{"b": "x"}}
	if got, err := applyJQ(v, ".a.b"); err != nil || got != "x" {
		t.Errorf(".a.b = %v %v", got, err)
	}
	for _, expr := range []string{".a[]", "keys", ".a | .b"} {
		if _, err := applyJQ(v, expr); err == nil {
			t.Errorf("%q: want an error", expr)
		}
	}
}

func TestGhShim(t *testing.T) {
	got := ghShim("/bin/seed", "/r/story board")
	want := "#!/bin/sh\nDEMO_STORYBOARD_DIR='/r/story board' exec '/bin/seed' gh-stub \"$@\"\n"
	if got != want {
		t.Errorf("ghShim = %q, want %q", got, want)
	}
}
