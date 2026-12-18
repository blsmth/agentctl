package tmux

import (
	"fmt"
	"os/exec"
	"strings"
)

// Listing is every tmux session and its windows, read with one tmux call.
type Listing struct {
	// Sessions are the sessions in tmux order, viewer sessions excluded.
	Sessions []SessionInfo
	// Windows maps a session name to its windows in tmux display order, as
	// ListWindowsInErr(session) returns them. A window linked into several
	// sessions appears under each.
	Windows map[string][]WindowInfo
}

// ListAllErr lists all sessions and their windows with a single
// `tmux list-panes -a`, instead of list-sessions plus one list-panes per
// session. Error semantics match ListSessionsWithPathsErr: no server running
// is an empty Listing with a nil error; any other failure is an error.
func ListAllErr() (Listing, error) {
	out, err := exec.Command("tmux", "list-panes", "-a", "-F", listingFormat).Output()
	if err != nil {
		if noServer(err) {
			return Listing{}, nil
		}
		return Listing{}, fmt.Errorf("tmux list-panes -a: %w", err)
	}
	return parseListing(string(out)), nil
}

// listingFormat is tab-delimited like ListWindowsInErr: names and paths may
// contain spaces but not a literal tab. The window name comes last, so a
// stray tab can only corrupt it.
const listingFormat = "#{session_name}\t#{session_path}\t#{window_id}\t#{pane_current_path}\t#{window_name}"

// parseListing parses `list-panes -a -F listingFormat`. Each window keeps
// its first pane (its main pane, see firstPanePerWindow). tmux lists panes
// grouped by session and window, so a repeated (session, window) pair is
// adjacent.
func parseListing(raw string) Listing {
	t := Listing{Windows: map[string][]WindowInfo{}}
	seen := map[string]bool{}
	prevSession, prevWindow := "", ""
	for line := range strings.SplitSeq(strings.TrimSpace(raw), "\n") {
		parts := strings.SplitN(line, "\t", 5)
		if len(parts) != 5 || parts[0] == "" || parts[2] == "" || IsAnyViewerSession(parts[0]) {
			continue
		}
		session, window := parts[0], parts[2]
		if session == prevSession && window == prevWindow {
			continue
		}
		prevSession, prevWindow = session, window
		if !seen[session] {
			seen[session] = true
			t.Sessions = append(t.Sessions, SessionInfo{Name: session, Path: parts[1]})
		}
		t.Windows[session] = append(t.Windows[session], WindowInfo{ID: window, Path: parts[3], Name: parts[4]})
	}
	return t
}
