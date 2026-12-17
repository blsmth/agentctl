// remotemirror.go holds the hub's live view of a remote host's window: a
// hidden local tmux session, RemoteMirrorSession, with one window per remote
// window that has been selected. Each window runs `agentctl host term
// <host>:<window>`, which bridges the host's terminal WebSocket, so the hub's
// ordinary live viewer (a grouped viewer session of the home session) can
// show it like a local agent. The session is a viewer-class session
// (IsAnyViewerSession): discovery, the hub's leave logic and popups skip it.
package tmux

import (
	"fmt"
	"strings"
)

// RemoteMirrorSession is the hidden local session holding the mirror windows.
const RemoteMirrorSession = "agentctl-remote"

// IsRemoteMirrorSession reports whether name is the remote mirror session.
func IsRemoteMirrorSession(name string) bool { return name == RemoteMirrorSession }

// RemoteMirrorWindowName names the mirror window of a remote window:
// <host>:<session>:<window>, the host's own session and window ID.
func RemoteMirrorWindowName(host, session, windowID string) string {
	return host + ":" + session + ":" + windowID
}

// MirrorHoldWindow is the permanent placeholder window that keeps the session
// from ever going empty. It is never pruned.
const MirrorHoldWindow = "_hold"

const holdCommand = "tail -f /dev/null"

// MirrorWindow is one window of the mirror session.
type MirrorWindow struct {
	ID   string
	Name string
}

func remoteMirrorNewSessionArgs() []string {
	return []string{"new-session", "-d", "-s", RemoteMirrorSession, "-n", MirrorHoldWindow, "-P", "-F", "#{window_id}", holdCommand}
}

func remoteMirrorNewWindowArgs(name, command string) []string {
	return []string{"new-window", "-d", "-t", ExactSessionTarget(RemoteMirrorSession), "-n", FormatEscape(name), "-P", "-F", "#{window_id}", command}
}

func remoteMirrorListArgs() []string {
	return []string{"list-windows", "-t", ExactSessionTarget(RemoteMirrorSession), "-F", "#{window_id}\t#{window_name}"}
}

func remoteMirrorKillArgs(windowID string) []string {
	return []string{"kill-window", "-t", windowID}
}

// ParseMirrorWindows parses remoteMirrorListArgs output.
func ParseMirrorWindows(out string) []MirrorWindow {
	var ws []MirrorWindow
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		id, name, ok := strings.Cut(line, "\t")
		if ok && strings.HasPrefix(id, "@") && name != "" {
			ws = append(ws, MirrorWindow{ID: id, Name: name})
		}
	}
	return ws
}

// StaleMirrorWindows are the windows whose name is not in keep: their row is
// gone.
func StaleMirrorWindows(ws []MirrorWindow, keep map[string]bool) []MirrorWindow {
	var stale []MirrorWindow
	for _, w := range ws {
		if w.Name == MirrorHoldWindow {
			continue
		}
		if !keep[w.Name] {
			stale = append(stale, w)
		}
	}
	return stale
}

// ShellQuote quotes s for a /bin/sh command line.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// EnsureRemoteMirror makes sure the mirror session has a window called name
// running command and returns its window ID. An existing window of that name
// is reused as is. command is a shell command line (build it with
// ShellQuote); the name carries the host-qualified target, so a different
// target is a different window. The session always keeps its MirrorHoldWindow.
func EnsureRemoteMirror(name, command string) (string, error) {
	if err := ensureMirrorSession(); err != nil {
		return "", err
	}
	out, err := tmuxRun(remoteMirrorListArgs()...)
	if err != nil {
		return "", err
	}
	for _, w := range ParseMirrorWindows(out) {
		if w.Name == name {
			return w.ID, nil
		}
	}
	return tmuxRun(remoteMirrorNewWindowArgs(name, command)...)
}

// ensureMirrorSession creates the session with its hold window, or adds the
// hold window to a session that lacks one.
func ensureMirrorSession() error {
	out, err := tmuxRun(remoteMirrorListArgs()...)
	if err != nil {
		if _, err := tmuxRun(remoteMirrorNewSessionArgs()...); err != nil {
			return fmt.Errorf("creating the remote mirror session: %w", err)
		}
		return nil
	}
	for _, w := range ParseMirrorWindows(out) {
		if w.Name == MirrorHoldWindow {
			return nil
		}
	}
	if _, err := tmuxRun(remoteMirrorNewWindowArgs(MirrorHoldWindow, holdCommand)...); err != nil {
		return fmt.Errorf("adding the remote mirror hold window: %w", err)
	}
	return nil
}

// PruneRemoteMirror kills the mirror windows whose name is not in keep, never
// the hold window. A missing mirror session is not an error. The session is
// never left empty: killing the last window of a session grouped with a
// viewer crashes tmux.
func PruneRemoteMirror(keep map[string]bool) error {
	out, err := tmuxRun(remoteMirrorListArgs()...)
	if err != nil {
		return nil // no mirror session: nothing to prune
	}
	stale := StaleMirrorWindows(ParseMirrorWindows(out), keep)
	if len(stale) == 0 {
		return nil
	}
	if err := ensureMirrorSession(); err != nil {
		return err
	}
	var firstErr error
	for _, w := range stale {
		if _, err := tmuxRun(remoteMirrorKillArgs(w.ID)...); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
