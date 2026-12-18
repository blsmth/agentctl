package tmux

import (
	"fmt"
	"os/exec"
)

// topologyFormat lists what a fleet row derives from tmux: the session and its
// path, the window's ID, index and name, and each pane's ID, working directory
// and dead flag. pane_current_command is left out: it flips with every
// subprocess the agent runs and no fleet field depends on it.
const topologyFormat = "#{session_name}\t#{session_path}\t#{window_id}\t#{window_index}\t#{pane_id}\t#{pane_current_path}\t#{window_name}\t#{pane_dead}"

var topologyRun = func() ([]byte, error) {
	return exec.Command("tmux", "list-panes", "-a", "-F", topologyFormat).Output()
}

// SetTopologyRunForTest replaces the tmux call behind Topology and returns a
// func restoring it. Tests only.
func SetTopologyRunForTest(fn func() ([]byte, error)) (restore func()) {
	prev := topologyRun
	topologyRun = fn
	return func() { topologyRun = prev }
}

// Topology returns one cheap snapshot of every pane on the server (one tmux
// call). Two equal snapshots mean no fleet field that comes from tmux changed.
// An error (including no server) means the caller should assume it did.
func Topology() (string, error) {
	out, err := topologyRun()
	if err != nil {
		return "", fmt.Errorf("tmux list-panes -a: %w", err)
	}
	return string(out), nil
}
