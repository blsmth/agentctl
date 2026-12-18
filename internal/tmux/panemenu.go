package tmux

import (
	"slices"
	"strings"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/paths"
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
// before parsing it, so the path goes through #{q;q/h:...}: q shell-quotes
// it (a cwd containing ", $ or \ would otherwise misparse) and q/h then
// doubles its '#'s. Both are needed: split-window format-expands -c again
// when it spawns the pane, and the command parser turns q's \# back into a
// bare #, so with q alone a directory named x#(cmd) runs cmd when a split
// is picked. After q;q/h the parser leaves ## and the -c expansion turns it
// into a literal #.
//
// -O keeps the menu open when the button is released without choosing an
// item, so a quick right-click (press and release in one spot) leaves it up.
// The stock menu keeps tmux's own behaviour.
const paneMenuAgentctlMenu = `display-menu -O -T "#[align=centre]agentctl" -t = -x M -y M ` +
	`"Split right" | { split-window -h -c "#{q;q/h:pane_current_path}" } ` +
	`"Split below" - { split-window -v -c "#{q;q/h:pane_current_path}" } ` +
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
// Order: the hub's live viewer pane gets the agentctl menu for the window it
// shows (paneMenuViewerCommand); the agent's harness pane gets the agentctl
// menu; otherwise the stock
// pass-through forwards the click to an app that grabbed the mouse (the chrome
// bar, the HUD, the hub, an editor in a split shell); otherwise panes in
// agentctl sessions get the agentctl menu and everything else tmux's stock
// menu.
func paneMenuCommand() string {
	var b strings.Builder
	b.WriteString(`if-shell -F -t = "` + hubViewerPaneCond + `" { ` + paneMenuViewerCommand() + ` } {`)
	b.WriteString(` if-shell -F -t = "` + paneMenuAgentPaneCond + `" { ` + paneMenuAgentctlMenu + ` } {`)
	b.WriteString(` if-shell -F -t = "` + paneMousePassthroughCond + `" { select-pane -t = ; send-keys -M } {`)
	b.WriteString(` if-shell -F -t = "` + paneMenuSessionCond + `" { ` + paneMenuAgentctlMenu + ` } { ` + paneMenuStockMenu + ` }`)
	b.WriteString(` } } }`)
	return b.String()
}

// The hub's live viewer pane runs a nested tmux client attached to a viewer
// session. A right-click there is not reliably delivered to that inner client
// as a mouse key (it never fires the inner binding when the viewer session
// has mouse off, which is how older hubs create it), so the OUTER binding
// handles it: it opens the agentctl menu itself, on the clicking client, and
// points it at the window the viewer shows. Same server, no nesting.

// hubViewerPaneCond is true on the hub's live viewer pane outside any mode.
const hubViewerPaneCond = `#{&&:#{==:#{session_name},` + HubSessionName + `},#{&&:#{` + viewerPaneOption +
	`},#{?pane_in_mode,0,1}}}`

// hubViewerSessionFmt expands, in any context, to the attached hub viewer
// session (destroy-unattached removes the others; two attached ones exist
// only for the moment the hub switches its client across).
const hubViewerSessionFmt = `#{S:#{?#{&&:#{m:` + ViewerSessionPrefix + `*,#{session_name}},#{session_attached}},#{session_name},}}`

// viewerAgentPaneFmt and viewerAgentPathFmt expand, against a pane, to the
// marked agent pane of its window and that pane's quoted cwd, or to the pane
// itself when the window has no marked pane.
const (
	viewerAgentIDLoop   = `#{P:#{?#{` + agentPaneOption + `},#{pane_id},}}`
	viewerAgentPathLoop = `#{P:#{?#{` + agentPaneOption + `},#{q;q/h:pane_current_path},}}`
	viewerAgentPaneFmt  = `#{?` + viewerAgentIDLoop + `,` + viewerAgentIDLoop + `,#{pane_id}}`
	viewerAgentPathFmt  = `#{?` + viewerAgentIDLoop + `,` + viewerAgentPathLoop + `,#{q;q/h:pane_current_path}}`
)

// paneMenuViewerItems are the agentctl menu items for the viewed window,
// expanded against its active pane (the menu's target): the splits open next
// to the agent pane in its cwd, Zoom and Close act on the active pane. They
// use no single quote, since paneMenuViewerCommand single-quotes them.
const paneMenuViewerItems = `"Split right" | { split-window -h -t "` + viewerAgentPaneFmt + `" -c "` + viewerAgentPathFmt + `" } ` +
	`"Split below" - { split-window -v -t "` + viewerAgentPaneFmt + `" -c "` + viewerAgentPathFmt + `" } ` +
	`"" ` +
	`"#{?#{>:#{window_panes},1},,-}#{?window_zoomed_flag,Unzoom pane,Zoom pane}" z { resize-pane -Z } ` +
	`"#{?#{||:#{` + agentPaneOption + `},#{==:#{pane_index},#{pane-base-index}}},,Close pane}" X { kill-pane }`

// paneMenuViewerCommand opens the agentctl menu for the hub viewer's window.
// display-menu does not format-expand -t, so the command goes through
// run-shell -C, which expands it once (resolving the viewer session) and runs
// it as a tmux command with the click's mouse state, so -x M -y M still
// works. The items are format-escaped (##) to survive that expansion and be
// expanded by display-menu against the viewed pane instead; the title's
// #[...] style is left alone, since expansion keeps it as is.
func paneMenuViewerCommand() string {
	menu := `display-menu -O -T "#[align=centre]agentctl" -t "=` + hubViewerSessionFmt + `:" -x M -y M ` +
		FormatEscape(paneMenuViewerItems)
	return `run-shell -C '` + menu + `'`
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

// paneMenuStockBindArgs returns the tmux argv that puts back tmux's stock
// MouseDown3Pane binding (tmux 3.6a): the pass-through, else the stock menu.
func paneMenuStockBindArgs() []string {
	return []string{"bind-key", "-n", paneMenuKey,
		`if-shell -F -t = "` + paneMousePassthroughCond + `" { select-pane -t = ; send-keys -M } { ` + paneMenuStockMenu + ` }`}
}

// paneMenuMarker is text only agentctl's MouseDown3Pane binding contains (its
// menu title), used to tell it apart from the stock or a user's binding in
// list-keys output.
const paneMenuMarker = `#[align=centre]agentctl`

// paneMenuEnabled reports the global pane_menu switch. A seam so tests
// decide it without a config file.
var paneMenuEnabled = func() bool { return config.Load().PaneMenuEnabled() }

// paneMenuRun runs the pane menu's tmux commands (bind, list-keys,
// list-panes, show-environment, set-option); a seam so tests can point them
// at a private server.
var paneMenuRun = tmuxRun

// installPaneMenu binds the right-click pane menu and marks the agent panes
// of every project session. With the menu switched off it leaves
// MouseDown3Pane alone, unless the current binding is agentctl's (bound before
// the switch was flipped), which it replaces with tmux's stock binding. A
// user's own binding is never touched. Best-effort.
func installPaneMenu(enabled bool) {
	if enabled {
		_, _ = paneMenuRun(paneMenuBindArgs()...)
		MarkAgentPanes()
		return
	}
	cur, err := paneMenuRun("list-keys", "-T", "root", paneMenuKey)
	if err == nil && strings.Contains(cur, paneMenuMarker) {
		_, _ = paneMenuRun(paneMenuStockBindArgs()...)
	}
}

// MarkAgentPanes sets agentPaneOption on the harness pane of every agent
// window in every agentctl project session on the server, so agent windows
// launched before LaunchAgent set it get the right-click menu after an
// apply-config run from any one project. Each session's windows are checked
// against its own project's window state (the session's
// AGENTCTL_RUNTIME_DIR). The hub and viewer sessions are skipped: their
// windows are linked from, or grouped with, a project session and get marked
// there. Setting the option again is a no-op, so this is idempotent.
// Best-effort.
func MarkAgentPanes() {
	out, err := paneMenuRun("list-panes", "-a", "-F", "#{session_name}\t#{window_id}\t#{pane_id}")
	if err != nil {
		return
	}
	dirs := map[string]string{}
	runtimeDirOf := func(session string) string {
		if rd, ok := dirs[session]; ok {
			return rd
		}
		env, _ := paneMenuRun("show-environment", "-t", ExactSession(session), "AGENTCTL_RUNTIME_DIR")
		rd := parseEnvValue("AGENTCTL_RUNTIME_DIR", env)
		if rd == "" && session == SessionName {
			rd = paths.RuntimeDir()
		}
		dirs[session] = rd
		return rd
	}
	isAgent := func(runtimeDir, windowID string) bool {
		ws, err := windowstate.ReadIn(runtimeDir, windowID)
		return err == nil && (ws.AgentName != "" || ws.Instance != "")
	}
	for _, pane := range agentPanesToMark(out, runtimeDirOf, isAgent) {
		_, _ = paneMenuRun(agentPaneMarkArgs(pane)...)
	}
}

// isPaneMenuProjectSession reports whether session is an agentctl project
// session, as opposed to the hub, a hub viewer, a phone viewer or a session
// agentctl does not own.
func isPaneMenuProjectSession(session string) bool {
	return strings.HasPrefix(session, "agentctl-") && session != HubSessionName && !IsAnyViewerSession(session)
}

// agentPanesToMark returns the first (main) pane of each agent window of the
// project sessions in `list-panes -a -F
// "#{session_name}\t#{window_id}\t#{pane_id}"` output. runtimeDirOf maps a
// session to its project's runtime dir ("" skips the session), and isAgent
// says whether a window in that runtime dir runs an agent.
func agentPanesToMark(listPanes string, runtimeDirOf func(session string) string, isAgent func(runtimeDir, windowID string) bool) []string {
	var panes []string
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(listPanes), "\n") {
		session, rest, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok || !isPaneMenuProjectSession(session) {
			continue
		}
		windowID, pane, _ := strings.Cut(rest, "\t")
		key := session + "\t" + windowID
		if seen[key] {
			continue // only the window's first pane is the agent
		}
		seen[key] = true
		if !IsPaneID(pane) {
			continue
		}
		rd := runtimeDirOf(session)
		if rd != "" && isAgent(rd, windowID) && !slices.Contains(panes, pane) {
			panes = append(panes, pane)
		}
	}
	return panes
}
