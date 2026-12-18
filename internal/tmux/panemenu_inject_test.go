package tmux

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

var splitItemRe = regexp.MustCompile(`\{ (split-window .*?") \} `)

// splitItems returns the split-window commands of a menu's items, as
// display-menu sees them before it expands and parses them.
func splitItems(t *testing.T, menu string) []string {
	t.Helper()
	var out []string
	for _, m := range splitItemRe.FindAllStringSubmatch(menu, -1) {
		out = append(out, m[1])
	}
	if len(out) != 2 {
		t.Fatalf("found %d split items in menu, want 2:\n%s", len(out), menu)
	}
	return out
}

// fileAppears reports whether path exists within d, polling.
func fileAppears(path string, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for {
		if _, err := os.Stat(path); err == nil {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// TestPaneMenuSplitCwdInjectionOnTmux runs the right-click menus' split
// items against a pane whose cwd is a directory named with a #() payload, on
// a private tmux server. display-menu format-expands an item's command and
// then parses it, which is what run-shell -C does, so the items go through
// run-shell -C. The viewer items are taken after the run-shell -C pass that
// paneMenuViewerCommand adds (TestPaneMenuViewerFormatsOnTmux checks that
// pass gives them back unchanged). The new pane must open in the hostile
// directory and the payload must not run: the directory also carries a
// #{session_name}, so a pane that opens in it exactly proves its name was not
// expanded. A control run with the old #{q:...} quoting checks that the
// harness catches that expansion.
func TestPaneMenuSplitCwdInjectionOnTmux(t *testing.T) {
	tests := []struct {
		name string
		menu string
	}{
		{"agentctl menu", paneMenuAgentctlMenu},
		{"hub viewer menu", paneMenuViewerItems},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newPrivateTmux(t)
			dir, hit := hostileDir(t, p)
			p.run("set-option", "-g", "default-command", "sleep 60")
			agent := p.run("new-session", "-d", "-P", "-F", "#{pane_id}", "-s", "agentctl-proj",
				"-c", FormatEscape(dir), "sleep 60")
			p.run(agentPaneMarkArgs(agent)...)
			if got := p.run("display-message", "-p", "-t", agent, "#{pane_current_path}"); got != dir {
				t.Fatalf("agent pane cwd = %q, want %q", got, dir)
			}

			for _, item := range splitItems(t, tt.menu) {
				p.run("run-shell", "-C", "-t", agent, item)
			}
			if fileAppears(hit, time.Second) {
				t.Fatalf("payload in the cwd ran: %s was created", hit)
			}
			panes := strings.Split(p.run("list-panes", "-t", agent, "-F", "#{pane_current_path}"), "\n")
			if len(panes) != 3 {
				t.Fatalf("window has %d panes, want 3 (agent + 2 splits)", len(panes))
			}
			for i, got := range panes {
				if got != dir {
					t.Errorf("pane %d cwd = %q, want %q", i, got, dir)
				}
			}

			// Control: with the old #{q:...} quoting the split's -c is
			// expanded a second time, so #{session_name} turns into the
			// session name and the split misses the directory (tmux falls
			// back to the home dir). This is deterministic, unlike the #()
			// payload: tmux starts that job, but it does not always run
			// before the test looks.
			old := strings.ReplaceAll(splitItems(t, tt.menu)[0], "#{q;q/h:", "#{q:")
			p.run("run-shell", "-C", "-t", agent, old)
			panes = strings.Split(p.run("list-panes", "-t", agent, "-F", "#{pane_current_path}"), "\n")
			if len(panes) != 4 || !slices.ContainsFunc(panes, func(p string) bool { return p != dir }) {
				t.Errorf("control with #{q:...} opened in %q; the harness would miss a regression", panes)
			}
		})
	}
}
