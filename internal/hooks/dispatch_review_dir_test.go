package hooks

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/blsmth/agentctl/internal/agent"
	"github.com/blsmth/agentctl/internal/config"
)

// reviewDirFixture is a temp $HOME with the global code-reviewer in its
// registry, and checkouts the review --dir can point at.
type reviewDirFixture struct {
	home string
	// good has no project-local reviewer; shadow ships its own
	// .claude/agents/code-reviewer.md.
	good, shadow string
	// goodWT and shadowWT are .worktrees/<x> dirs under them; goodLink and
	// shadowLink are symlinks to them.
	goodWT, shadowWT     string
	goodLink, shadowLink string
	// cwd is a neutral directory the Bash tool runs in.
	cwd string
}

func newReviewDirFixture(t *testing.T) reviewDirFixture {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	registry := filepath.Join(home, ".claude", "agents")
	orig := agent.RegistryDir
	agent.RegistryDir = registry
	t.Cleanup(func() { agent.RegistryDir = orig })
	writeReviewer := func(dir string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		body := "---\nname: " + config.DefaultReviewAgent + "\n---\nreview\n"
		if err := os.WriteFile(filepath.Join(dir, config.DefaultReviewAgent+".md"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mkdir := func(parts ...string) string {
		t.Helper()
		d := filepath.Join(append([]string{home}, parts...)...)
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		return d
	}
	writeReviewer(registry)
	f := reviewDirFixture{
		home:   home,
		good:   mkdir("code", "good"),
		shadow: mkdir("code", "shadow"),
		cwd:    mkdir("cwd"),
	}
	mkdir("code", "good", ".git")
	mkdir("code", "shadow", ".git")
	writeReviewer(filepath.Join(f.shadow, ".claude", "agents"))
	f.goodWT = mkdir("code", "good", ".worktrees", "agent-x")
	f.shadowWT = mkdir("code", "shadow", ".worktrees", "agent-x")
	f.goodLink = filepath.Join(home, "good-link")
	f.shadowLink = filepath.Join(home, "shadow-link")
	if err := os.Symlink(f.good, f.goodLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(f.shadow, f.shadowLink); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "a-file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

// A review with --dir keeps the "non-review" exemption only when the --dir
// is a literal, existing directory and the reviewer resolves to the global
// definition from it. Real agent discovery, not the reviewerGlobalFrom stub.
func TestValidateBash_ReviewDir(t *testing.T) {
	f := newReviewDirFixture(t)
	const rv = "agentctl dispatch --review-pr 37 "
	q := strconv.Quote
	tests := []struct {
		name      string
		command   string
		cwd       string // "" = f.cwd
		wantGated bool
	}{
		{"absolute dir, global reviewer", rv + "--dir " + f.good, "", false},
		{"the documented form", rv + "--agent code-reviewer --model opus --dir " + f.good, "", false},
		{"inline absolute dir", rv + "--dir=" + f.good, "", false},
		{"quoted absolute dir", rv + "--dir " + q(f.good), "", false},
		{"single-quoted absolute dir", rv + "--dir '" + f.good + "'", "", false},
		{"unquoted ~/ dir", rv + "--dir ~/code/good", "", false},
		{"no --dir still judged from cwd", rv, "", false},
		{"last --dir wins: global", rv + "--dir " + f.shadow + " --dir " + f.good, "", false},
		{"with --wait and --prompt", rv + "--dir " + f.good + " --wait --prompt 'focus on locking'", "", false},

		{"project-local reviewer in --dir", rv + "--dir " + f.shadow, "", true},
		{"last --dir wins: local", rv + "--dir " + f.good + " --dir " + f.shadow, "", true},
		{"worktree of a global repo", rv + "--dir " + f.goodWT, "", false},
		{"worktree of a shadowing repo is judged as that repo", rv + "--dir " + f.shadowWT, "", true},
		{"symlink to a global repo", rv + "--dir " + f.goodLink, "", false},
		{"symlink to a shadowing repo", rv + "--dir " + f.shadowLink, "", true},
		{"cwd shadows even with a global --dir", rv + "--dir " + f.good, f.shadow, true},

		{"empty inline --dir", rv + "--dir=", "", true},
		{"empty quoted --dir", rv + "--dir ''", "", true},
		{"--dir with no value", rv + "--dir", "", true},
		{"$HOME in --dir", rv + `--dir "$HOME/code/good"`, "", true},
		{"unquoted $HOME in --dir", rv + "--dir $HOME/code/good", "", true},
		{"command substitution in --dir", rv + "--dir $(pwd)", "", true},
		{"backticks in --dir", rv + "--dir `pwd`", "", true},
		{"~user in --dir", rv + "--dir ~user/x", "", true},
		{"bare ~ in --dir", rv + "--dir ~", "", true},
		{"quoted ~ in --dir", rv + `--dir "~/code/good"`, "", true},
		{"partly quoted ~ in --dir", rv + `--dir ~/"code/good"`, "", true},
		{"inline ~ in --dir", rv + "--dir=~/code/good", "", true},
		{"relative --dir", rv + "--dir './x'", "", true},
		{"relative --dir to a real repo", rv + "--dir code/good", f.home, true},
		{"missing ~/ dir", rv + "--dir ~/does-not-exist", "", true},
		{"missing absolute dir", rv + "--dir " + filepath.Join(f.home, "nope"), "", true},
		{"--dir is a file", rv + "--dir " + filepath.Join(f.home, "a-file"), "", true},
		{"glob in --dir", rv + "--dir " + f.home + "/code/g*", "", true},
		{"brace in --dir", rv + "--dir " + f.home + "/code/{good,shadow}", "", true},
		{"expanding --dir overridden later", rv + "--dir $X --dir " + f.good, "", true},

		{"two exempt reviews, each from its own dir", rv + "--dir " + f.good + "; " + rv + "--dir " + f.goodWT, "", false},
		{"two reviews, one local", rv + "--dir " + f.good + " && " + rv + "--dir " + f.shadow, "", true},
		{"review with dir and a plain dispatch", rv + "--dir " + f.good + " && agentctl dispatch --issue 7", "", true},
		{"cd first stays gated", "cd " + f.good + " && " + rv, "", true},
		{"cd first with --dir stays gated", "cd " + f.good + " && " + rv + "--dir " + f.good, "", true},
		{"xargs wrapper", "echo " + f.good + " | xargs " + rv + "--dir", "", true},
		{"env wrapper", "env " + rv + "--dir " + f.good, "", true},
		{"variable assignment", "X=1 " + rv + "--dir " + f.good, "", true},
		{"--account stays gated", rv + "--dir " + f.good + " --account work", "", true},
		{"--no-worktree stays gated", rv + "--dir " + f.good + " --no-worktree", "", true},
		{"another agent stays gated", rv + "--dir " + f.good + " --agent go-engineer", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cwd := tt.cwd
			if cwd == "" {
				cwd = f.cwd
			}
			gated, out := runValidateBashPayload(t, &config.Config{}, tt.command, cwd)
			if gated != tt.wantGated {
				t.Errorf("gated = %v, want %v", gated, tt.wantGated)
			}
			if out != "" {
				t.Errorf("ValidateBash wrote %q, want no output", out)
			}
		})
	}
}

// The reviewer is resolved from the --dir and the project it belongs to (and
// the cwd, as the CLI does), not from the cwd alone.
func TestReviewerDirs(t *testing.T) {
	f := newReviewDirFixture(t)
	dirs := stubReviewerGlobal(t, true)
	if gated, _ := runValidateBashPayload(t, &config.Config{}, "agentctl dispatch --review-pr 37 --dir "+f.goodWT, f.cwd); gated {
		t.Fatal("gated")
	}
	for _, want := range []string{f.goodWT, f.good, f.cwd} {
		if !slices.Contains(*dirs, want) {
			t.Errorf("reviewer resolved from %v, want %s among them", *dirs, want)
		}
	}
}

// Per-project mode counts the --dir target: a review into a project set to
// "all" is gated, one into a "non-review" project is not.
func TestValidateBash_ReviewDirProjectMode(t *testing.T) {
	f := newReviewDirFixture(t)
	orig := askingWindowWorkDir
	askingWindowWorkDir = func() string { return "" }
	t.Cleanup(func() { askingWindowWorkDir = orig })
	// Literal dirs whose names are zsh glob patterns for code/good: the
	// hook must not judge the literal dir when zsh hands the CLI good.
	for _, name := range []string{"go(o)d", "(good|x)", "go<->d", "^x", "go#d", "g~x", "go!d"} {
		if err := os.MkdirAll(filepath.Join(f.home, "code", name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	allGood := map[string]string{f.good: config.DispatchApprovalAll}
	tests := []struct {
		name      string
		projects  map[string]string
		dir       string
		wantGated bool
	}{
		{"target project all", map[string]string{f.good: config.DispatchApprovalAll}, f.good, true},
		{"target project all via ~/", map[string]string{f.good: config.DispatchApprovalAll}, "~/code/good", true},
		{"target project all via its worktree", map[string]string{f.good: config.DispatchApprovalAll}, f.goodWT, true},
		{"target project all via a symlink", map[string]string{f.good: config.DispatchApprovalAll}, f.goodLink, true},
		{"target project non-review", map[string]string{f.good: config.DispatchApprovalNonReview}, f.good, false},
		{"asking project all", map[string]string{f.cwd: config.DispatchApprovalAll}, f.good, true},
		{"zsh glob group", allGood, f.home + "/code/go(o)d", true},
		{"zsh glob group via ~/", allGood, "~/code/go(o)d", true},
		{"quoted zsh glob group", allGood, strconv.Quote(f.home + "/code/go(o)d"), true},
		{"zsh alternation", allGood, f.home + "/code/(good|x)", true},
		{"zsh numeric range", allGood, "'" + f.home + "/code/go<->d'", true},
		{"extendedglob ^", allGood, f.home + "/code/^x", true},
		{"extendedglob #", allGood, f.home + "/code/go#d", true},
		{"extendedglob ~ mid-word", allGood, f.home + "/code/g~x", true},
		{"history !", allGood, "'" + f.home + "/code/go!d'", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.Config{DispatchApproval: config.DispatchApprovalNonReview, DispatchApprovalProjects: tt.projects}
			gated, _ := runValidateBashPayload(t, cfg, "agentctl dispatch --review-pr 37 --dir "+tt.dir, f.cwd)
			if gated != tt.wantGated {
				t.Errorf("gated = %v, want %v", gated, tt.wantGated)
			}
		})
	}
}

// An approved review with --dir records the marker with the --dir words, so
// the CLI's backstop finds it.
func TestValidateBash_ApprovedReviewDirRecordsDir(t *testing.T) {
	f := newReviewDirFixture(t)
	got := stubRecordApproval(t)
	runValidateBashGate(t, "agentctl dispatch --review-pr 37 --dir "+f.shadow, true)
	want := []string{"--review-pr", "37", "--dir", f.shadow}
	if len(*got) != 1 || !slices.Equal((*got)[0].args, want) {
		t.Errorf("recorded %+v, want args %q", *got, want)
	}
}
