package tmux

import (
	"os/exec"
	"strings"

	"github.com/blsmth/agentctl/internal/windowstate"
)

// paneMenuKey is the root-table mouse key the pane context menu is bound to.
const paneMenuKey = "MouseDown3Pane"

// paneMousePassthroughCond is tmux's stock MouseDown3Pane test (tmux 3.4 to
// 3.6a): true when the application in the pane grabbed the mouse, or the pane
// is in a mode other than copy/view mode. The click is then forwarded to the
// pane (select-pane ; send-keys -M) so mouse-aware TUIs (the hub, the chrome
// bar, an editor in a split shell) keep their right-clicks.
const paneMousePassthroughCond = `#{||:#{mouse_any_flag},#{&&:#{pane_in_mode},#{?#{m/r:(copy|view)-mode,#{pane_mode}},0,1}}}`

// paneMenuSessionCond selects the agentctl menu: a pane in an agentctl project
// session or in one of the hub's viewer sessions. A viewer session is grouped
// with the project session, so its windows are the agent windows themselves:
// a split made there lands in the agent's own window and shows inside the
// hub's live pane. The hub session (its list window holds the hub layout)
// and the phone's viewer sessions are left out and keep tmux's stock menu.
const paneMenuSessionCond = `#{&&:#{m:agentctl-*,#{session_name}},#{&&:#{!=:#{session_name},` + HubSessionName +
	`},#{?#{m:` + MobileViewerSessionPrefix + `*,#{session_name}},0,1}}}`

// paneMenuStockMenu is tmux's stock right-click pane menu (the else branch of
// the stock MouseDown3Pane binding, tmux 3.6a), shown everywhere outside
// agentctl sessions. bind-key is server-global, so binding MouseDown3Pane
// replaces it in every session on the server; this restores it there.
const paneMenuStockMenu = `display-menu -T "#[align=centre]#{pane_index} (#{pane_id})" -t = -x M -y M ` +
	`"#{?#{m/r:(copy|view)-mode,#{pane_mode}},Go To Top,}" < { send-keys -X history-top } ` +
	`"#{?#{m/r:(copy|view)-mode,#{pane_mode}},Go To Bottom,}" > { send-keys -X history-bottom } ` +
	`'' ` +
	`"#{?mouse_word,Search For #[underscore]#{=/9/...:mouse_word},}" C-r { if-shell -F "#{?#{m/r:(copy|view)-mode,#{pane_mode}},0,1}" "copy-mode -t=" ; send-keys -X -t = search-backward -- "#{q:mouse_word}" } ` +
	`"#{?mouse_word,Type #[underscore]#{=/9/...:mouse_word},}" C-y { copy-mode -q ; send-keys -l "#{q:mouse_word}" } ` +
	`"#{?mouse_word,Copy #[underscore]#{=/9/...:mouse_word},}" c { copy-mode -q ; set-buffer "#{q:mouse_word}" } ` +
	`"#{?mouse_line,Copy Line,}" l { copy-mode -q ; set-buffer "#{q:mouse_line}" } ` +
	`'' ` +
	`"#{?mouse_hyperlink,Type #[underscore]#{=/9/...:mouse_hyperlink},}" C-h { copy-mode -q ; send-keys -l "#{q:mouse_hyperlink}" } ` +
	`"#{?mouse_hyperlink,Copy #[underscore]#{=/9/...:mouse_hyperlink},}" h { copy-mode -q ; set-buffer "#{q:mouse_hyperlink}" } ` +
	`'' ` +
	`"Horizontal Split" h { split-window -h } ` +
	`"Vertical Split" v { split-window -v } ` +
	`'' ` +
	`"#{?#{>:#{window_panes},1},,-}Swap Up" u { swap-pane -U } ` +
	`"#{?#{>:#{window_panes},1},,-}Swap Down" d { swap-pane -D } ` +
	`"#{?pane_marked_set,,-}Swap Marked" s { swap-pane } ` +
	`'' ` +
	`Kill X { kill-pane } ` +
	`Respawn R { respawn-pane -k } ` +
	`"#{?pane_marked,Unmark,Mark}" m { select-pane -m } ` +
	`"#{?#{>:#{window_panes},1},,-}#{?window_zoomed_flag,Unzoom,Zoom}" z { resize-pane -Z }`

// paneMenuAgentctlMenu is the agentctl pane menu: open the user's shell next
// to the clicked pane, in its current directory (an agent's worktree for a
// dispatched worker). Splits never use -b, so the new pane always comes after
// the clicked one in pane order and the agent pane stays the window's first
// pane, the one findMainPane and mainPaneTarget resolve. For the same reason
// Close is hidden on the marked agent pane and on the first pane: that is the
// agent itself (closing the agent belongs to prefix+x, which also cleans up
// its state).
//
// Menu commands run against the menu's target (-t =, the clicked pane), so
// split-window needs no -t. display-menu format-expands each item's command
// before parsing it, so the path goes through #{q:...} (as the stock menu
// does for mouse_word): a cwd containing ", $ or \ would otherwise misparse.
const paneMenuAgentctlMenu = `display-menu -T "#[align=centre]agentctl" -t = -x M -y M ` +
	`"Split right" | { split-window -h -c "#{q:pane_current_path}" } ` +
	`"Split below" - { split-window -v -c "#{q:pane_current_path}" } ` +
	`'' ` +
	`"#{?#{>:#{window_panes},1},,-}#{?window_zoomed_flag,Unzoom pane,Zoom pane}" z { resize-pane -Z } ` +
	`"#{?#{||:#{` + agentPaneOption + `},#{==:#{pane_index},#{pane-base-index}}},,Close pane}" X { kill-pane }`

// agentPaneOption is a pane user option LaunchAgent sets on the pane running
// the harness (Claude Code or pi), and MarkAgentPanes backfills on agent
// windows launched before it existed. It marks the pane the right-click menu
// claims even though the harness grabbed the mouse.
const agentPaneOption = "@agentctl_agent_pane"

// paneMenuAgentPaneCond is true on an agent's harness pane in an agentctl
// project session, outside any pane mode. Claude Code turns on mouse
// tracking, so on its pane #{mouse_any_flag} is always 1 and the stock
// pass-through would forward every right-click to it: this test runs first
// and shows the agentctl menu there instead. A pane in a mode (copy/view mode,
// or another mode that takes the mouse) falls through to the stock handling.
// The session test still applies: the phone's viewer sessions share the
// agent window, and with it the marked pane.
const paneMenuAgentPaneCond = `#{&&:` + paneMenuSessionCond + `,#{&&:#{` + agentPaneOption + `},#{?pane_in_mode,0,1}}}`

// paneMenuCommand is the MouseDown3Pane command string, in tmux config syntax
// (braces for nested command lists). bind-key parses it once at bind time and
// does not format-expand it, so every #{...} is evaluated at click time
// against the clicked pane.
//
// Order: the agent's harness pane gets the agentctl menu; otherwise the stock
// pass-through forwards the click to an app that grabbed the mouse (the chrome
// bar, the HUD, the hub, an editor in a split shell); otherwise panes in
// agentctl sessions get the agentctl menu and everything else tmux's stock
// menu.
func paneMenuCommand() string {
	var b strings.Builder
	b.WriteString(`if-shell -F -t = "` + paneMenuAgentPaneCond + `" { ` + paneMenuAgentctlMenu + ` } {`)
	b.WriteString(` if-shell -F -t = "` + paneMousePassthroughCond + `" { select-pane -t = ; send-keys -M } {`)
	b.WriteString(` if-shell -F -t = "` + paneMenuSessionCond + `" { ` + paneMenuAgentctlMenu + ` } { ` + paneMenuStockMenu + ` }`)
	b.WriteString(` } }`)
	return b.String()
}

// agentPaneMarkArgs marks the active pane of target (a just-created agent
// window, whose only pane runs the harness) as the agent pane.
func agentPaneMarkArgs(target string) []string {
	return []string{"set-option", "-p", "-t", target, agentPaneOption, "1"}
}

// paneMenuBindArgs returns the tmux argv that installs the right-click pane
// menu in the root table.
func paneMenuBindArgs() []string {
	return []string{"bind-key", "-n", paneMenuKey, paneMenuCommand()}
}

// MarkAgentPanes sets agentPaneOption on the harness pane of every agent
// window in the session, so agent windows launched before LaunchAgent set it
// get the right-click menu after an apply-config. Best-effort.
func MarkAgentPanes() {
	out, err := exec.Command("tmux", "list-panes", "-s", "-t", ExactSessionTarget(SessionName),
		"-F", "#{window_id}\t#{pane_id}").Output()
	if err != nil {
		return
	}
	isAgent := func(windowID string) bool {
		ws, err := windowstate.Read(windowID)
		return err == nil && (ws.AgentName != "" || ws.Instance != "")
	}
	for _, pane := range agentPanesToMark(string(out), isAgent) {
		_ = exec.Command("tmux", agentPaneMarkArgs(pane)...).Run()
	}
}

// agentPanesToMark returns the first (main) pane of each agent window in
// `list-panes -s -F "#{window_id}\t#{pane_id}"` output.
func agentPanesToMark(listPanes string, isAgent func(windowID string) bool) []string {
	var panes []string
	for _, line := range firstPanePerWindow(listPanes) {
		windowID, pane, _ := strings.Cut(line, "\t")
		if IsPaneID(pane) && isAgent(windowID) {
			panes = append(panes, pane)
		}
	}
	return panes
}
