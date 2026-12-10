package cli

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestPinnedSessionSurvivesPulledSymlinks reproduces the mid-session
// `git pull` scenario: the runtime dir is pinned through AGENTCTL_RUNTIME_DIR
// (so the startup git check is skipped), and upstream has replaced the
// ignored audit/, logs/ and windows/ dirs with committed symlinks
// into the user's home. Running the real hook-post-tool path must not
// write, move, or read through any of them.
//
// HOME and XDG_CONFIG_HOME point at a temp dir; nothing touches the real
// home or the real repository's .agentctl/.
func TestPinnedSessionSurvivesPulledSymlinks(t *testing.T) {
	bin := getTestBinary(t)

	home := t.TempDir()
	repo := t.TempDir()
	rt := filepath.Join(repo, ".agentctl")
	if err := os.MkdirAll(rt, 0o700); err != nil {
		t.Fatal(err)
	}

	// Targets the planted symlinks point at, in the fake home.
	targets := map[string]string{}
	for _, name := range []string{"audit", "logs", "windows"} {
		target := filepath.Join(home, "target-"+name)
		if err := os.MkdirAll(target, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(rt, name)); err != nil {
			t.Fatal(err)
		}
		targets[name] = target
	}

	payload := `{"tool_name":"Bash","tool_input":{"command":"echo secret-command"},"tool_response":{"stdout":"x"},"session_id":"sess-1","cwd":"` + repo + `"}`
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(bin, "hook-post-tool")
	cmd.Dir = repo
	cmd.Env = append(os.Environ(),
		"HOME="+home,
		"XDG_CONFIG_HOME="+filepath.Join(home, ".config"),
		"AGENTCTL=1",
		"AGENTCTL_RUNTIME_DIR="+rt,
		"AGENTCTL_INSTANCE=",
		"AGENTCTL_SESSION_ID=",
		"AGENTCTL_WINDOW_ID=@99",
		"TMUX=",
		"TMUX_PANE=",
	)
	cmd.Stdin = strings.NewReader(payload)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if _, ok := errors.AsType[*exec.ExitError](err); !ok {
			t.Fatalf("hook-post-tool did not run: %v", err) // a nonzero exit is fine; side effects are what matter
		}
	}

	for name, target := range targets {
		entries, err := os.ReadDir(target)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			var names []string
			for _, e := range entries {
				names = append(names, e.Name())
			}
			t.Errorf("%s target was written through the symlink: %v", name, names)
		}
	}
}
