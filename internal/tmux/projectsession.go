package tmux

import (
	"errors"
	"fmt"
	"strings"
)

// Project-session actions the hub offers on a project header: detach every
// client from a project session, or kill the session outright. Both refuse
// the hub and viewer sessions, so the hub can never take itself down.

// Seams so tests never run tmux or signal processes.
var (
	projectTmux     = tmuxRun
	projectSigPanes = sigTermPaneGroups
)

// errNotProjectSession is returned for the hub, a viewer or an empty name.
var errNotProjectSession = errors.New("not a project session")

// isProjectSession reports whether name may be detached or killed from the
// hub: anything but the hub itself, its viewers and the phone's viewers.
func isProjectSession(name string) bool {
	return name != "" && name != HubSessionName && !IsAnyViewerSession(name)
}

// DetachSessionClients detaches every client attached to session and returns
// how many there were. The session and its windows keep running. Zero
// clients is not an error: the caller reports that nothing was attached.
func DetachSessionClients(session string) (int, error) {
	if !isProjectSession(session) {
		return 0, fmt.Errorf("detach %q: %w", session, errNotProjectSession)
	}
	out, err := projectTmux("list-clients", "-t", ExactSession(session), "-F", "#{client_name}")
	if err != nil {
		return 0, fmt.Errorf("listing clients of %s: %w", session, err)
	}
	clients := parseClientNames(out)
	if len(clients) == 0 {
		return 0, nil
	}
	if _, err := projectTmux("detach-client", "-s", ExactSession(session)); err != nil {
		return 0, fmt.Errorf("detaching %s: %w", session, err)
	}
	return len(clients), nil
}

// groupedViewers returns the viewer sessions (hub or phone) grouped with
// session, from `list-sessions -F "#{session_name}\t#{session_group}"`
// output. A grouped session shares the project's windows, so the windows
// (and their agents) outlive a kill-session of the project while one exists.
func groupedViewers(out, session string) []string {
	type entry struct{ name, group string }
	var all []entry
	group := ""
	for _, line := range strings.Split(out, "\n") {
		name, g, _ := strings.Cut(strings.TrimSpace(line), "\t")
		if name == "" {
			continue
		}
		all = append(all, entry{name, g})
		if name == session {
			group = g
		}
	}
	if group == "" {
		return nil
	}
	var res []string
	for _, e := range all {
		if e.name != session && e.group == group && IsAnyViewerSession(e.name) {
			res = append(res, e.name)
		}
	}
	return res
}

// KillProjectSession destroys a project session and everything running in
// it, like KillSession does for this process's own session: pane PIDs are
// collected first and their process groups get SIGTERM after the kill, and
// its fleet registry entry is removed. Viewer sessions grouped with it go first, since a window shared with a
// viewer would otherwise survive. It never targets the hub or a viewer.
// Callers capture the tmux server PID beforehand to reap leftovers.
func KillProjectSession(session string) error {
	if !isProjectSession(session) {
		return fmt.Errorf("kill %q: %w", session, errNotProjectSession)
	}
	panes, err := projectTmux("list-panes", "-s", "-t", ExactSessionTarget(session), "-F", "#{pane_pid}")
	if err != nil {
		return fmt.Errorf("listing panes of %s: %w", session, err)
	}
	if out, err := projectTmux("list-sessions", "-F", "#{session_name}\t#{session_group}"); err == nil {
		for _, v := range groupedViewers(out, session) {
			_, _ = projectTmux("kill-session", "-t", ExactSession(v))
		}
	}
	if _, err := projectTmux("kill-session", "-t", ExactSession(session)); err != nil {
		return fmt.Errorf("killing %s: %w", session, err)
	}
	projectSigPanes(panes)
	deregisterSession(session)
	return nil
}
