package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// maxBranchNameLen bounds a dispatch branch name; git allows more, but a
// branch is also a PR head ref people read.
const maxBranchNameLen = 200

// ValidateBranchName reports whether name is usable as a dispatch branch:
// what `git check-ref-format --branch` accepts, narrowed to the characters
// [A-Za-z0-9._/-]. The narrowing matters because the name reaches a shell
// command line twice -- `git worktree add -b` and the `git push -u origin
// <branch>` finishing step an agent runs -- and may come from a cloned
// repo's .agentctl/config.json, so it must never carry a quote, $, ;, a
// backtick or whitespace, and must not start with "-".
func ValidateBranchName(name string) error {
	switch {
	case name == "":
		return errors.New("branch name is empty")
	case len(name) > maxBranchNameLen:
		return fmt.Errorf("branch name %q is longer than %d characters", name, maxBranchNameLen)
	case name == "HEAD":
		return errors.New(`"HEAD" is not a branch name`)
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '/' || r == '-') {
			return fmt.Errorf("branch name %q: character %q not allowed (use letters, digits, '.', '_', '/', '-')", name, r)
		}
	}
	switch {
	case strings.HasPrefix(name, "-"):
		return fmt.Errorf("branch name %q must not start with '-'", name)
	case strings.HasPrefix(name, "/"), strings.HasSuffix(name, "/"), strings.Contains(name, "//"):
		return fmt.Errorf("branch name %q has an empty path component", name)
	case strings.HasSuffix(name, "."):
		return fmt.Errorf("branch name %q must not end with '.'", name)
	case strings.Contains(name, ".."):
		return fmt.Errorf("branch name %q must not contain '..'", name)
	}
	for c := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(c, ".") || strings.HasSuffix(c, ".lock") {
			return fmt.Errorf("branch name %q: component %q must not start with '.' or end with '.lock'", name, c)
		}
	}
	return nil
}

// lsRemoteTimeout bounds the origin lookup in BranchExists.
var lsRemoteTimeout = 15 * time.Second

// BranchExists reports where branch already exists for the repository at
// repoDir: "locally" for refs/heads/<branch>, "on origin" for a branch on the
// origin remote, or "" when neither has it. The origin check asks the remote
// (`git ls-remote`); when that fails (offline, no origin) it falls back to the
// local remote-tracking ref refs/remotes/origin/<branch>. A repoDir that is
// not a git repository has no branches.
func BranchExists(repoDir, branch string) string {
	if gitQuiet(repoDir, "show-ref", "--verify", "--quiet", "refs/heads/"+branch) == nil {
		return "locally"
	}
	if !hasRemote(repoDir) {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), lsRemoteTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", repoDir, "ls-remote", "--exit-code", "--heads", "origin", "refs/heads/"+branch)
	// Never block on a credential prompt for an HTTPS remote.
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	err := cmd.Run()
	if err == nil {
		return "on origin"
	}
	// Exit status 2 is ls-remote's "no matching refs": a real answer.
	if ee, ok := errors.AsType[*exec.ExitError](err); ok && ee.ExitCode() == 2 {
		return ""
	}
	if gitQuiet(repoDir, "show-ref", "--verify", "--quiet", "refs/remotes/origin/"+branch) == nil {
		return "on origin"
	}
	return ""
}

func gitQuiet(repoDir string, args ...string) error {
	return exec.Command("git", append([]string{"-C", repoDir}, args...)...).Run()
}
