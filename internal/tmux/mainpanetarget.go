package tmux

import "strings"

// mainPaneTarget returns the tmux target for windowID's main pane in session:
// its pane ID when the window can be listed, the window target otherwise.
//
// A window target ("=sess:@5") resolves to the window's ACTIVE pane. Once a
// shell is split next to an agent (the right-click pane menu) and focused,
// that is the shell, so captures and keys aimed at the agent must name its
// pane. The main pane is the window's first pane: chrome bars are split off
// the last pane with -f and pane-menu splits never use -b, so both land after
// it (the same rule pickMainPane applies).
//
// A var so tests can stub tmux.
var mainPaneTarget = func(session, windowID string) string {
	if id, err := MainPaneOf(session, windowID, "", ""); err == nil {
		return id
	}
	return sessionWindowTarget(session, windowID)
}

// firstPanePerWindow keeps the first line of each run of lines sharing a
// first tab-separated field (the window ID) in `list-panes -s` output, so a
// per-window query that names a pane format reads the window's first (main)
// pane instead of list-windows' active pane. list-panes -s walks windows in
// index order and each window's panes in pane order. Blank lines are dropped.
func firstPanePerWindow(out string) []string {
	var lines []string
	prev := ""
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		id, _, _ := strings.Cut(line, "\t")
		if id == prev {
			continue
		}
		prev = id
		lines = append(lines, line)
	}
	return lines
}
