package hooks

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blsmth/agentctl/internal/config"
	ctxstore "github.com/blsmth/agentctl/internal/context"
	"github.com/blsmth/agentctl/internal/issueprompt"
)

// ghCall records one stubbed gh invocation.
type ghCall struct {
	dir  string
	args []string
}

// stubGhIssue replaces ghIssueView with fn and records every call.
func stubGhIssue(t *testing.T, fn func(ctx context.Context) ([]byte, error)) *[]ghCall {
	t.Helper()
	calls := new([]ghCall)
	orig := ghIssueView
	ghIssueView = func(ctx context.Context, dir string, args []string) ([]byte, error) {
		*calls = append(*calls, ghCall{dir, args})
		return fn(ctx)
	}
	t.Cleanup(func() { ghIssueView = orig })
	return calls
}

// stubTicketSpec points ticketSpec at a temp context store holding entries
// (each stored under its Key), read the way the launch reads it.
func stubTicketSpec(t *testing.T, entries ...ctxstore.Entry) {
	t.Helper()
	prevDir := ctxstore.Dir()
	ctxstore.SetPathForTest(t.TempDir())
	for _, e := range entries {
		if e.Key == "" {
			continue
		}
		if err := ctxstore.Set(e.Key, e); err != nil {
			t.Fatal(err)
		}
	}
	orig := ticketSpec
	ticketSpec = ctxstore.LookupTicketSpec
	t.Cleanup(func() {
		ticketSpec = orig
		ctxstore.SetPathForTest(prevDir)
	})
}

// testIssueURL is the URL issueJSON's issues carry: repo O/R, in mixed case
// so the spec key's lowercasing is exercised.
const testIssueURL = "https://github.com/O/R/issues/1"

func issueJSON(t *testing.T, title, body, state string, labels ...string) []byte {
	t.Helper()
	v := map[string]any{"url": testIssueURL, "title": title, "body": body, "state": state}
	var ls []map[string]string
	for _, l := range labels {
		ls = append(ls, map[string]string{"name": l})
	}
	v["labels"] = ls
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// crossContextCfg is a config whose agent "x" has cross_context on or off
// (every other agent gets the default, on).
func crossContextCfg(on bool) *config.Config {
	return &config.Config{Agents: map[string]config.AgentConfig{"x": {CrossContext: on}}}
}

func TestResolveIssuePreview_Success(t *testing.T) {
	calls := stubGhIssue(t, func(context.Context) ([]byte, error) {
		return issueJSON(t, "\x1b]0;pwned\x07Show the \x1b[31missue\x1b[0m", "Body line\x1b[2J\nsecond", "OPEN", "go", "\x1b[1mbug"), nil
	})
	stubTicketSpec(t, ctxstore.Entry{Key: "ticket-o__r-427-spec", Agent: "orch", Content: "Spec text."})

	p := resolveIssuePreview(crossContextCfg(true), "agentctl dispatch --issue 427 --agent go-engineer", "/repo", 427, "go-engineer")
	if p.Info.Unavailable != "" {
		t.Fatalf("Unavailable = %q", p.Info.Unavailable)
	}
	if p.Info.Title != "Show the issue" || p.Info.State != "OPEN" || !slices.Equal(p.Info.Labels, []string{"go", "bug"}) {
		t.Errorf("Info = %+v", p.Info)
	}
	if p.Info.SpecKey != "ticket-o__r-427-spec" || p.Info.SpecBytes != len("Spec text.") {
		t.Errorf("spec = %q %d", p.Info.SpecKey, p.Info.SpecBytes)
	}
	want := "## Issue #427: Show the issue\n\nBody line\nsecond\n\n## Shared Context\n\n## Context: ticket-o__r-427-spec (from orch)\n\nSpec text."
	if p.Prompt != want {
		t.Errorf("Prompt =\n%q\nwant\n%q", p.Prompt, want)
	}
	if strings.ContainsAny(p.Prompt, "\x1b\x07") {
		t.Errorf("control characters survived: %q", p.Prompt)
	}
	if p.Info.PromptLines != strings.Count(want, "\n")+1 || p.Info.Truncated {
		t.Errorf("lines %d truncated %v", p.Info.PromptLines, p.Info.Truncated)
	}
	if len(*calls) != 1 {
		t.Fatalf("gh calls = %d", len(*calls))
	}
	c := (*calls)[0]
	if c.dir != "/repo" || !slices.Equal(c.args, []string{"issue", "view", "427", "--json", "url,title,body,state,labels"}) {
		t.Errorf("gh call = %+v", c)
	}
}

func TestResolveIssuePreview_Spec(t *testing.T) {
	stubGhIssue(t, func(context.Context) ([]byte, error) { return issueJSON(t, "T", "B", "OPEN"), nil })
	tests := []struct {
		name     string
		spec     ctxstore.Entry
		cross    bool
		wantSpec bool
	}{
		{"absent", ctxstore.Entry{}, true, false},
		{"present", ctxstore.Entry{Key: "ticket-o__r-9-spec", Content: "S"}, true, true},
		{"other issue's spec", ctxstore.Entry{Key: "ticket-o__r-10-spec", Content: "S"}, true, false},
		{"other repo's spec", ctxstore.Entry{Key: "ticket-o__other-9-spec", Content: "S"}, true, false},
		{"legacy key only", ctxstore.Entry{Key: "ticket-9-spec", Content: "S"}, true, false},
		{"cross_context off", ctxstore.Entry{Key: "ticket-o__r-9-spec", Content: "S"}, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stubTicketSpec(t, tt.spec)
			p := resolveIssuePreview(crossContextCfg(tt.cross), "agentctl dispatch --issue 9 -a x", "/r", 9, "x")
			if got := p.Info.SpecKey != ""; got != tt.wantSpec {
				t.Errorf("SpecKey = %q, want spec %v", p.Info.SpecKey, tt.wantSpec)
			}
			if got := strings.Contains(p.Prompt, "## Shared Context"); got != tt.wantSpec {
				t.Errorf("prompt has spec = %v, want %v:\n%s", got, tt.wantSpec, p.Prompt)
			}
		})
	}
}

func TestResolveIssuePreview_FailsSoft(t *testing.T) {
	t.Run("gh error", func(t *testing.T) {
		stubGhIssue(t, func(context.Context) ([]byte, error) {
			return nil, &exec.ExitError{Stderr: []byte("GraphQL: Could not resolve to an issue\x1b[31m with the number of 427.\nmore")}
		})
		stubTicketSpec(t, ctxstore.Entry{Key: "ticket-427-spec", Content: "legacy"})
		p := resolveIssuePreview(crossContextCfg(true), "agentctl dispatch --issue 427", "/r", 427, "go-engineer")
		if p.Info.Unavailable != "GraphQL: Could not resolve to an issue with the number of 427." {
			t.Errorf("Unavailable = %q", p.Info.Unavailable)
		}
		// No --repo, no issue URL and /r has no git remote: the repo is
		// unknown, so no spec is read (never the legacy key) and the
		// prompt says the launch may still inject one.
		want := "> note: ticket spec not checked: the issue's GitHub repo is unknown here; the launch injects ticket-<owner>__<repo>-427-spec for the repo it resolves, if that is set"
		if p.Prompt != want || p.Info.Title != "" || p.Info.SpecKey != "" {
			t.Errorf("prompt %q title %q spec %q, want only the note", p.Prompt, p.Info.Title, p.Info.SpecKey)
		}
	})
	t.Run("timeout", func(t *testing.T) {
		orig := issueFetchTimeout
		issueFetchTimeout = 20 * time.Millisecond
		t.Cleanup(func() { issueFetchTimeout = orig })
		stubGhIssue(t, func(ctx context.Context) ([]byte, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		})
		stubTicketSpec(t, ctxstore.Entry{Key: "ticket-o__r-5-spec", Content: "still shown"})
		start := time.Now()
		p := resolveIssuePreview(crossContextCfg(true), "agentctl dispatch --issue 5 --repo O/R", "/r", 5, "go-engineer")
		if time.Since(start) > 2*time.Second {
			t.Errorf("fetch not bounded: %s", time.Since(start))
		}
		if p.Info.Unavailable != "timed out after 20ms" {
			t.Errorf("Unavailable = %q", p.Info.Unavailable)
		}
		// The spec is injected whether or not GitHub answered.
		if !strings.Contains(p.Prompt, "still shown") || p.Info.SpecKey != "ticket-o__r-5-spec" {
			t.Errorf("spec missing: %q", p.Prompt)
		}
	})
	t.Run("bad json", func(t *testing.T) {
		stubGhIssue(t, func(context.Context) ([]byte, error) { return []byte("nope"), nil })
		stubTicketSpec(t, ctxstore.Entry{})
		p := resolveIssuePreview(crossContextCfg(true), "agentctl dispatch --issue 5", "/r", 5, "")
		if !strings.HasPrefix(p.Info.Unavailable, "parsing gh output") {
			t.Errorf("Unavailable = %q", p.Info.Unavailable)
		}
	})
}

func TestResolveIssuePreview_Cap(t *testing.T) {
	stubGhIssue(t, func(context.Context) ([]byte, error) {
		return issueJSON(t, "Big", strings.Repeat("line of body text\n", 3000), "OPEN"), nil
	})
	stubTicketSpec(t, ctxstore.Entry{})
	p := resolveIssuePreview(crossContextCfg(true), "agentctl dispatch --issue 1", "/r", 1, "x")
	if !p.Info.Truncated || !strings.Contains(p.Prompt, "truncated:") {
		t.Errorf("not truncated: %d bytes", len(p.Prompt))
	}
	if len(p.Prompt) > issuePromptMaxBytes+100 {
		t.Errorf("prompt %d bytes, cap %d", len(p.Prompt), issuePromptMaxBytes)
	}
	if p.Info.PromptLines < 3000 {
		t.Errorf("PromptLines = %d, want the uncapped count", p.Info.PromptLines)
	}
}

func TestIssueRepoTarget(t *testing.T) {
	home, _ := os.UserHomeDir()
	tests := []struct {
		name     string
		command  string
		wantRepo string
		wantDir  string
		wantErr  string
	}{
		{"cwd", "agentctl dispatch --issue 5", "", "/work", ""},
		{"dir flag", "agentctl dispatch --issue 5 --dir /other/repo", "", "/other/repo", ""},
		{"dir inline", "agentctl dispatch --issue 5 --dir=/other/repo", "", "/other/repo", ""},
		{"relative dir", "agentctl dispatch --issue 5 --dir sub", "", "/work/sub", ""},
		{"home dir", "agentctl dispatch --issue 5 --dir ~/code/x", "", home + "/code/x", ""},
		{"repo flag wins", "agentctl dispatch --issue 5 --dir /x --repo acme/widgets", "acme/widgets", "", ""},
		{"bad repo", "agentctl dispatch --issue 5 --repo 'a b'", "", "", "invalid --repo"},
		{"cd first", "cd /tmp && agentctl dispatch --issue 5", "", "", dirChangedFirst},
		{"cd first with abs dir", "cd /tmp && agentctl dispatch --issue 5 --dir /abs", "", "/abs", ""},
		{"expanding dir", `agentctl dispatch --issue 5 --dir "$HOME/x"`, "", "", "not a literal"},
		{"prompt mentioning --dir", `agentctl dispatch --issue 5 --agent a --repo acme/w`, "acme/w", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, dir, err := issueRepoTarget(tt.command, "/work")
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if repo != tt.wantRepo || dir != tt.wantDir {
				t.Errorf("got (%q, %q), want (%q, %q)", repo, dir, tt.wantRepo, tt.wantDir)
			}
		})
	}
}

// TestResolveIssuePreview_DirRepo pins that the fetch runs against --dir's
// repo (or --repo), not the hook's cwd.
func TestResolveIssuePreview_DirRepo(t *testing.T) {
	calls := stubGhIssue(t, func(context.Context) ([]byte, error) { return issueJSON(t, "T", "B", "OPEN"), nil })
	stubTicketSpec(t, ctxstore.Entry{})
	resolveIssuePreview(nil, "agentctl dispatch --issue 3 --dir /elsewhere", "/asking", 3, "a")
	resolveIssuePreview(nil, "agentctl dispatch --issue 3 --repo acme/w", "/asking", 3, "a")
	if len(*calls) != 2 {
		t.Fatalf("calls = %d", len(*calls))
	}
	if (*calls)[0].dir != "/elsewhere" || slices.Contains((*calls)[0].args, "--repo") {
		t.Errorf("--dir call = %+v", (*calls)[0])
	}
	if (*calls)[1].dir != "" || !slices.Contains((*calls)[1].args, "acme/w") {
		t.Errorf("--repo call = %+v", (*calls)[1])
	}
}

// readPopupArgs reads the args file the gate wrote for the popup.
func readPopupArgs(t *testing.T, path string) DispatchPreviewArgs {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var args DispatchPreviewArgs
	if err := json.Unmarshal(data, &args); err != nil {
		t.Fatal(err)
	}
	return args
}

func TestDispatchPreviewGate_IssuePreview(t *testing.T) {
	t.Setenv("TMUX", "/tmp/fake-tmux-socket")
	t.Setenv("AGENTCTL_SESSION_ID", "sess-issue-preview")
	command := "agentctl dispatch --issue 427 --agent go-engineer"
	removeDispatchLockForTest(t, command)
	stubGhIssue(t, func(context.Context) ([]byte, error) {
		return issueJSON(t, "Show the issue", "Do the thing.", "OPEN", "go"), nil
	})
	stubTicketSpec(t, ctxstore.Entry{})

	var args DispatchPreviewArgs
	withFakeDispatchPopupRunner(t, func(_, _ int, argsFile string) error {
		args = readPopupArgs(t, argsFile)
		return nil
	})
	approved, decided, deny := dispatchPreviewGate("orch", command, t.TempDir())
	if !approved || !decided || deny != "" {
		t.Fatalf("got (%v, %v, %q)", approved, decided, deny)
	}
	if args.Details.Issue == nil || args.Details.Issue.Title != "Show the issue" {
		t.Fatalf("Details.Issue = %+v", args.Details.Issue)
	}
	if !strings.HasPrefix(args.Prompt, "## Issue #427: Show the issue\n\nDo the thing.") {
		t.Errorf("Prompt = %q", args.Prompt)
	}
	if args.Command != command {
		t.Errorf("Command = %q", args.Command)
	}
}

// TestDispatchPreviewGate_IssueFetchFailureStillAsks pins that a failed
// fetch neither denies nor approves: the popup opens and its verdict wins.
func TestDispatchPreviewGate_IssueFetchFailureStillAsks(t *testing.T) {
	for _, verdict := range []string{"allow", "deny"} {
		t.Run(verdict, func(t *testing.T) {
			t.Setenv("TMUX", "/tmp/fake-tmux-socket")
			t.Setenv("AGENTCTL_SESSION_ID", "sess-issue-fail-"+verdict)
			command := "agentctl dispatch --issue 428 --agent go-engineer"
			removeDispatchLockForTest(t, command)
			stubGhIssue(t, func(context.Context) ([]byte, error) { return nil, errors.New("offline") })
			stubTicketSpec(t, ctxstore.Entry{})

			var args DispatchPreviewArgs
			called := withFakeDispatchPopupRunner(t, func(_, _ int, argsFile string) error {
				args = readPopupArgs(t, argsFile)
				if verdict == "deny" {
					return exitError1(t)
				}
				return nil
			})
			approved, decided, deny := dispatchPreviewGate("orch", command, t.TempDir())
			if !*called || !decided || deny != "" {
				t.Fatalf("called %v decided %v deny %q", *called, decided, deny)
			}
			if approved != (verdict == "allow") {
				t.Errorf("approved = %v for %s", approved, verdict)
			}
			if args.Details.Issue == nil || args.Details.Issue.Unavailable != "offline" {
				t.Errorf("Details.Issue = %+v", args.Details.Issue)
			}
		})
	}
}

// TestDispatchPreviewGate_NoIssueNoFetch pins that only --issue dispatches
// reach GitHub.
func TestDispatchPreviewGate_NoIssueNoFetch(t *testing.T) {
	t.Setenv("TMUX", "/tmp/fake-tmux-socket")
	t.Setenv("AGENTCTL_SESSION_ID", "sess-issue-none")
	command := "agentctl dispatch --prompt hello --agent go-engineer"
	removeDispatchLockForTest(t, command)
	calls := stubGhIssue(t, func(context.Context) ([]byte, error) { return nil, errors.New("unused") })
	var args DispatchPreviewArgs
	withFakeDispatchPopupRunner(t, func(_, _ int, argsFile string) error {
		args = readPopupArgs(t, argsFile)
		return nil
	})
	dispatchPreviewGate("orch", command, t.TempDir())
	if len(*calls) != 0 || args.Details.Issue != nil || args.Prompt != "hello" {
		t.Errorf("calls %d issue %+v prompt %q", len(*calls), args.Details.Issue, args.Prompt)
	}
}

// TestResolveIssuePreview_RepoScopedSpec checks the popup reads the spec the
// launch injects: the key of the issue's own repo (--repo, else the fetched
// issue's URL), never a legacy ticket-<N>-spec, which only earns a note.
func TestResolveIssuePreview_RepoScopedSpec(t *testing.T) {
	const legacy, agentctlKey, apppackKey = "ticket-275-spec", "ticket-blsmth__agentctl-275-spec", "ticket-apppackio__apppack-backend-275-spec"
	issueAt := func(url string) []byte {
		return []byte(`{"url":"` + url + `","title":"T","body":"B","state":"OPEN","labels":[]}`)
	}
	tests := []struct {
		name     string
		keys     []string
		command  string
		url      string
		wantSpec string
		wantNote string
	}{
		{"scoped and legacy", []string{legacy, agentctlKey}, "agentctl dispatch --issue 275", "https://github.com/blsmth/agentctl/issues/275", agentctlKey, ""},
		{"legacy only", []string{legacy}, "agentctl dispatch --issue 275", "https://github.com/blsmth/agentctl/issues/275", "",
			"legacy ticket-275-spec not injected (not repo-scoped); re-set it as " + agentctlKey},
		{"same N, this repo", []string{agentctlKey, apppackKey}, "agentctl dispatch --issue 275", "https://github.com/Blsmth/AgentCtl/issues/275", agentctlKey, ""},
		{"same N, --dir repo", []string{agentctlKey, apppackKey}, "agentctl dispatch --issue 275 --dir /other", "https://github.com/apppackio/apppack-backend/issues/275", apppackKey, ""},
		{"same N, --repo", []string{agentctlKey, apppackKey}, "agentctl dispatch --issue 275 --repo ApppackIO/apppack-backend", "https://github.com/apppackio/apppack-backend/issues/275", apppackKey, ""},
		{"no URL, no --repo", []string{legacy, agentctlKey}, "agentctl dispatch --issue 275", "", "",
			"ticket spec not checked: the issue's GitHub repo is unknown here; the launch injects ticket-<owner>__<repo>-275-spec for the repo it resolves, if that is set"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stubGhIssue(t, func(context.Context) ([]byte, error) { return issueAt(tt.url), nil })
			var entries []ctxstore.Entry
			for _, k := range tt.keys {
				entries = append(entries, ctxstore.Entry{Key: k, Content: "SPEC FOR " + k})
			}
			stubTicketSpec(t, entries...)

			p := resolveIssuePreview(crossContextCfg(true), tt.command, "/r", 275, "x")
			if p.Info.SpecKey != tt.wantSpec {
				t.Errorf("SpecKey = %q, want %q", p.Info.SpecKey, tt.wantSpec)
			}
			// What the launch sends for the same store and repo, plus the
			// preview-only note.
			var specs []ctxstore.Entry
			if tt.wantSpec != "" {
				specs = []ctxstore.Entry{{Key: tt.wantSpec, Content: "SPEC FOR " + tt.wantSpec}}
			}
			want := issueprompt.WithNote(issueprompt.Task(275, "T", "B", specs), tt.wantNote)
			if p.Prompt != want {
				t.Errorf("Prompt =\n%s\nwant\n%s", p.Prompt, want)
			}
		})
	}
}

func TestIssueURLRepo(t *testing.T) {
	tests := map[string]string{
		"https://github.com/blsmth/agentctl/issues/275":    "blsmth/agentctl",
		"https://github.com/Blsmth/AgentCtl/pull/3":        "Blsmth/AgentCtl",
		"https://ghe.example.com/org/repo.name/issues/1":   "org/repo.name",
		"https://github.com/blsmth/agentctl":               "",
		"https://github.com/blsmth/agentctl/discussions/1": "",
		"github.com/blsmth/agentctl/issues/1":              "",
		"":                                                 "",
	}
	for url, want := range tests {
		if got := issueURLRepo(url); got != want {
			t.Errorf("issueURLRepo(%q) = %q, want %q", url, got, want)
		}
	}
}

// TestResolveIssuePreview_TimeoutUsesRemote checks a fetch that fails (a
// slow network) without --repo still previews the spec the launch will
// inject: the repo comes from the target checkout's origin remote, and the
// prompt says so.
func TestResolveIssuePreview_TimeoutUsesRemote(t *testing.T) {
	orig := issueFetchTimeout
	issueFetchTimeout = 20 * time.Millisecond
	t.Cleanup(func() { issueFetchTimeout = orig })
	stubGhIssue(t, func(ctx context.Context) ([]byte, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	const key = "ticket-blsmth__agentctl-275-spec"
	stubTicketSpec(t, ctxstore.Entry{Key: key, Content: "SCOPED"}, ctxstore.Entry{Key: "ticket-275-spec", Content: "LEGACY"})

	tests := []struct {
		name     string
		remote   string // origin URL in the checkout's git config; "" for no checkout
		wantSpec string
		wantNote string
	}{
		{"ssh remote", "git@github.com:Blsmth/AgentCtl.git", key,
			"the issue fetch failed, so the ticket spec key uses blsmth/agentctl, the repo of the checkout's origin remote; the launch uses the repo `gh repo view` reports"},
		{"https remote", "https://github.com/blsmth/agentctl.git", key,
			"the issue fetch failed, so the ticket spec key uses blsmth/agentctl, the repo of the checkout's origin remote; the launch uses the repo `gh repo view` reports"},
		{"no checkout", "", "",
			"ticket spec not checked: the issue's GitHub repo is unknown here; the launch injects ticket-<owner>__<repo>-275-spec for the repo it resolves, if that is set"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if tt.remote != "" {
				cfg := "[remote \"origin\"]\n\turl = " + tt.remote + "\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n"
				if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, ".git", "config"), []byte(cfg), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			p := resolveIssuePreview(crossContextCfg(true), "agentctl dispatch --issue 275", dir, 275, "x")
			if !strings.HasPrefix(p.Info.Unavailable, "timed out") {
				t.Errorf("Unavailable = %q", p.Info.Unavailable)
			}
			if p.Info.SpecKey != tt.wantSpec {
				t.Errorf("SpecKey = %q, want %q", p.Info.SpecKey, tt.wantSpec)
			}
			if !strings.HasSuffix(p.Prompt, "> note: "+tt.wantNote) {
				t.Errorf("prompt does not end with the note %q:\n%s", tt.wantNote, p.Prompt)
			}
			if strings.Contains(p.Prompt, "LEGACY") {
				t.Errorf("legacy spec previewed:\n%s", p.Prompt)
			}
		})
	}
}
