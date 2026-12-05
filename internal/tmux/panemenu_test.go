package tmux

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPaneMenuBindArgs(t *testing.T) {
	args := paneMenuBindArgs()
	if len(args) != 4 {
		t.Fatalf("args = %q, want bind-key -n key command", args)
	}
	if args[0] != "bind-key" || args[1] != "-n" || args[2] != "MouseDown3Pane" {
		t.Errorf("args prefix = %q, want bind-key -n MouseDown3Pane", args[:3])
	}
	cmd := args[3]

	// The hub viewer test comes first (a click there must not reach the
	// nested client), then the agent pane test: the harness grabs the mouse,
	// so the pass-through would otherwise forward every right-click to it.
	viewer := `if-shell -F -t = "` + hubViewerPaneCond + `" { ` + paneMenuViewerCommand() + ` } {`
	if !strings.HasPrefix(cmd, viewer) {
		t.Errorf("command does not start with the hub viewer menu:\n%s", cmd)
	}
	first := viewer + ` if-shell -F -t = "` + paneMenuAgentPaneCond + `" { ` + paneMenuAgentctlMenu + ` }`
	if !strings.HasPrefix(cmd, first) {
		t.Errorf("hub viewer menu is not followed by the agent pane menu:\n%s", cmd)
	}
	pass := `if-shell -F -t = "` + paneMousePassthroughCond + `" { select-pane -t = ; send-keys -M }`
	sess := `if-shell -F -t = "` + paneMenuSessionCond + `" { ` + paneMenuAgentctlMenu + ` } { ` + paneMenuStockMenu + ` }`
	passAt, sessAt := strings.Index(cmd, pass), strings.Index(cmd, sess)
	if passAt < len(first) || sessAt < passAt {
		t.Errorf("want agent pane menu, then pass-through, then session menu / stock menu:\n%s", cmd)
	}

	// Menu order: Split right, Split below, separator, Zoom, Close.
	items := []string{
		`"Split right" | { split-window -h -c "#{q:pane_current_path}" }`,
		`"Split below" - { split-window -v -c "#{q:pane_current_path}" }`,
		`''`,
		`Zoom pane}" z { resize-pane -Z }`,
		`"#{?#{||:#{@agentctl_agent_pane},#{==:#{pane_index},#{pane-base-index}}},,Close pane}" X { kill-pane }`,
	}
	last := -1
	for _, it := range items {
		at := strings.Index(paneMenuAgentctlMenu, it)
		if at < 0 {
			t.Errorf("agentctl menu missing %s", it)
			continue
		}
		if at <= last {
			t.Errorf("agentctl menu item %s out of order", it)
		}
		last = at
	}
	// Splits must never use -b: the agent pane has to stay the window's first
	// pane, which findMainPane and mainPaneTarget rely on.
	if strings.Contains(paneMenuAgentctlMenu, " -b ") {
		t.Errorf("agentctl menu splits with -b:\n%s", paneMenuAgentctlMenu)
	}
}

func TestPaneMenuViewerCommand(t *testing.T) {
	cmd := paneMenuViewerCommand()
	// run-shell -C single-quotes the menu: the menu must hold no single quote.
	inner, ok := strings.CutPrefix(cmd, "run-shell -C '")
	if !ok || !strings.HasSuffix(inner, "'") || strings.Contains(strings.TrimSuffix(inner, "'"), "'") {
		t.Fatalf("viewer command is not one single-quoted run-shell -C argument:\n%s", cmd)
	}
	// Only the target is expanded by run-shell; every item is escaped.
	if !strings.Contains(cmd, `-t "=`+hubViewerSessionFmt+`:"`) {
		t.Errorf("viewer menu does not target the attached viewer session:\n%s", cmd)
	}
	if !strings.Contains(cmd, FormatEscape(paneMenuViewerItems)) {
		t.Errorf("viewer menu items are not format-escaped:\n%s", cmd)
	}
	// Splits go next to the agent pane, in its cwd.
	for _, want := range []string{
		`"Split right" | { split-window -h -t "` + viewerAgentPaneFmt + `" -c "` + viewerAgentPathFmt + `" }`,
		`"Split below" - { split-window -v -t "` + viewerAgentPaneFmt + `" -c "` + viewerAgentPathFmt + `" }`,
		`Zoom pane}" z { resize-pane -Z }`,
		`Close pane}" X { kill-pane }`,
	} {
		if !strings.Contains(paneMenuViewerItems, want) {
			t.Errorf("viewer menu items missing %s", want)
		}
	}
}

func TestPaneMenuAgentPaneCond(t *testing.T) {
	for _, want := range []string{paneMenuSessionCond, "#{@agentctl_agent_pane}", "#{?pane_in_mode,0,1}"} {
		if !strings.Contains(paneMenuAgentPaneCond, want) {
			t.Errorf("agent pane test %q missing %q", paneMenuAgentPaneCond, want)
		}
	}
	// The agent pane test must not look at the mouse: the harness always has it.
	if strings.Contains(paneMenuAgentPaneCond, "mouse_any_flag") {
		t.Errorf("agent pane test depends on mouse_any_flag: %q", paneMenuAgentPaneCond)
	}
}

func TestAgentPaneMarkArgs(t *testing.T) {
	want := "set-option -p -t =s:@3 @agentctl_agent_pane 1"
	if got := strings.Join(agentPaneMarkArgs("=s:@3"), " "); got != want {
		t.Errorf("agentPaneMarkArgs = %q, want %q", got, want)
	}
}

func TestAgentPanesToMark(t *testing.T) {
	agents := map[string]bool{"@1": true, "@3": true}
	out := "@1\t%1\n@1\t%4\n@1\t%2\n@2\t%5\n@3\t%7\n@3\t%8\n@4\tbad\n"
	got := agentPanesToMark(out, func(w string) bool { return agents[w] || w == "@4" })
	if strings.Join(got, ",") != "%1,%7" {
		t.Errorf("agentPanesToMark = %q, want first pane of each agent window [%%1 %%7]", got)
	}
}

func TestPaneMenuSessionCondExcludesHubAndPhone(t *testing.T) {
	for _, want := range []string{
		"#{m:agentctl-*,#{session_name}}",
		"#{!=:#{session_name}," + HubSessionName + "}",
		"#{m:" + MobileViewerSessionPrefix + "*,#{session_name}}",
	} {
		if !strings.Contains(paneMenuSessionCond, want) {
			t.Errorf("session test %q missing %q", paneMenuSessionCond, want)
		}
	}
}

// TestPaneMenuBindingOnTmux binds the menu on a private tmux server and checks
// that tmux parses it, that the fallback is exactly tmux's own stock
// pass-through and menu, and which sessions the menu condition picks.
func TestPaneMenuBindingOnTmux(t *testing.T) {
	p := newPrivateTmux(t)
	stock := p.run("list-keys", "-T", "root", "MouseDown3Pane")
	const stockPrefix = `bind-key -T root MouseDown3Pane `
	if !strings.HasPrefix(stock, stockPrefix+`if-shell -F -t = "`+paneMousePassthroughCond+`" { select-pane -t = ; send-keys -M } { `) {
		t.Fatalf("unexpected stock MouseDown3Pane binding on this tmux:\n%s", stock)
	}
	stockBody := strings.TrimPrefix(stock, stockPrefix)
	stockMenu := strings.TrimSuffix(strings.TrimPrefix(stockBody, `if-shell -F -t = "`+paneMousePassthroughCond+`" { select-pane -t = ; send-keys -M } { `), " }")

	p.run(paneMenuBindArgs()...)
	got := p.run("list-keys", "-T", "root", "MouseDown3Pane")
	if !strings.Contains(got, `"`+paneMousePassthroughCond+`" { select-pane -t = ; send-keys -M } { `) {
		t.Errorf("bound pass-through differs from stock:\n%s", got)
	}
	if !strings.Contains(got, "{ "+stockMenu+" }") {
		t.Errorf("fallback is not tmux's stock menu.\nstock: %s\ngot:   %s", stockMenu, got)
	}
	if !strings.Contains(got, `#[align=centre]agentctl`) {
		t.Errorf("agentctl menu missing after bind:\n%s", got)
	}

	for _, tc := range []struct {
		session string
		want    string
	}{
		{"agentctl-proj", "1"},
		{"agentctl-hubble", "1"},
		{HubSessionName, "0"},
		{ViewerSessionName, "1"},
		{ViewerSessionName + "-2", "1"},
		{MobileViewerSessionPrefix + "0a1b", "0"},
		{"work", "0"},
	} {
		p.run("new-session", "-d", "-s", tc.session, "sleep 60")
		if v := p.run("display-message", "-p", "-t", ExactSessionTarget(tc.session), paneMenuSessionCond); v != tc.want {
			t.Errorf("session %q: menu condition = %q, want %q", tc.session, v, tc.want)
		}
	}
}

// mouseAppCmd is a pane command that turns on mouse tracking, as Claude Code
// does, so tmux sets #{mouse_any_flag} on its pane.
const mouseAppCmd = `printf '\033[?1000h'; sleep 60`

// TestPaneMenuBranchesOnTmux runs the bound command on a private tmux server
// with each branch's body swapped for a marker, against real panes: the
// harness pane with mouse tracking on, a mouse-grabbing chrome-bar stand-in, a
// plain split shell, the same panes through a hub viewer session and a phone
// viewer session, the agent pane in copy mode, the hub's own panes, and panes
// outside agentctl.
func TestPaneMenuBranchesOnTmux(t *testing.T) {
	p := newPrivateTmux(t)
	cmd := paneMenuCommand()
	cmd = strings.Replace(cmd, `{ `+paneMenuViewerCommand()+` } {`, `{ set-option -g @hit viewer } {`, 1)
	cmd = strings.Replace(cmd, `{ `+paneMenuAgentctlMenu+` } {`, `{ set-option -g @hit agent } {`, 1)
	cmd = strings.Replace(cmd, `{ select-pane -t = ; send-keys -M }`, `{ set-option -g @hit pass }`, 1)
	cmd = strings.Replace(cmd, `{ `+paneMenuAgentctlMenu+` }`, `{ set-option -g @hit session }`, 1)
	cmd = strings.Replace(cmd, `{ `+paneMenuStockMenu+` }`, `{ set-option -g @hit stock }`, 1)
	if strings.Contains(cmd, "display-menu") || strings.Contains(cmd, "send-keys -M") {
		t.Fatalf("a branch was not replaced:\n%s", cmd)
	}

	agent := p.run("new-session", "-d", "-P", "-F", "#{pane_id}", "-s", "agentctl-proj", mouseAppCmd)
	p.run(agentPaneMarkArgs(agent)...)
	shell := p.run("split-window", "-d", "-P", "-F", "#{pane_id}", "-t", agent, "sleep 60")
	chrome := p.run("split-window", "-d", "-f", "-P", "-F", "#{pane_id}", "-t", shell, mouseAppCmd)
	hubList := p.run("new-session", "-d", "-P", "-F", "#{pane_id}", "-s", HubSessionName, mouseAppCmd)
	hubPlain := p.run("split-window", "-d", "-P", "-F", "#{pane_id}", "-t", hubList, "sleep 60")
	hubViewer := p.run("split-window", "-d", "-P", "-F", "#{pane_id}", "-t", hubList, mouseAppCmd)
	p.run("set-option", "-p", "-t", hubViewer, viewerPaneOption, "1")
	other := p.run("new-session", "-d", "-P", "-F", "#{pane_id}", "-s", "work", mouseAppCmd)
	otherPlain := p.run("split-window", "-d", "-P", "-F", "#{pane_id}", "-t", other, "sleep 60")
	p.run("new-session", "-d", "-t", "=agentctl-proj", "-s", ViewerSessionName)
	p.run("new-session", "-d", "-t", "=agentctl-proj", "-s", MobileViewerSessionPrefix+"0a1b")

	if v := p.run("display-message", "-p", "-t", agent, "#{mouse_any_flag}"); v != "1" {
		t.Fatalf("mouse tracking not on in the agent pane (mouse_any_flag=%q)", v)
	}

	hit := func(target string) string {
		t.Helper()
		c := strings.ReplaceAll(cmd, "-t = ", "-t "+target+" ")
		conf := filepath.Join(t.TempDir(), "click.conf")
		if err := os.WriteFile(conf, []byte(c+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		p.run("set-option", "-gu", "@hit")
		p.run("source-file", conf)
		return p.run("show-options", "-gv", "@hit")
	}

	// Targets name the session explicitly, as a click does (the clicking
	// client's session): a bare pane ID in a window shared with the viewer
	// session could resolve to either session.
	at := func(session string, pane string) string {
		return ExactSessionTarget(session) + "0." + p.run("display-message", "-p", "-t", pane, "#{pane_index}")
	}
	tests := []struct {
		name, target, want string
	}{
		{"agent pane with mouse tracking", at("agentctl-proj", agent), "agent"},
		{"chrome bar takes its click", at("agentctl-proj", chrome), "pass"},
		{"split shell", at("agentctl-proj", shell), "session"},
		{"agent pane through hub viewer", at(ViewerSessionName, agent), "agent"},
		{"split shell through hub viewer", at(ViewerSessionName, shell), "session"},
		{"chrome bar through hub viewer", at(ViewerSessionName, chrome), "pass"},
		{"agent pane through phone viewer", at(MobileViewerSessionPrefix+"0a1b", agent), "pass"},
		{"hub list takes its click", at(HubSessionName, hubList), "pass"},
		{"hub viewer pane opens the viewed window's menu", at(HubSessionName, hubViewer), "viewer"},
		{"plain pane in the hub", at(HubSessionName, hubPlain), "stock"},
		{"mouse app outside agentctl", at("work", other), "pass"},
		{"plain pane outside agentctl", at("work", otherPlain), "stock"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := hit(tt.target); got != tt.want {
				t.Errorf("branch = %q, want %q", got, tt.want)
			}
		})
	}

	// In copy mode the click keeps tmux's stock handling: forwarded to the
	// mode, since the harness still has mouse tracking on.
	t.Run("agent pane in copy mode", func(t *testing.T) {
		p.run("copy-mode", "-t", agent)
		defer p.run("send-keys", "-t", agent, "-X", "cancel")
		if got := hit(at("agentctl-proj", agent)); got != "pass" {
			t.Errorf("branch = %q, want pass", got)
		}
	})
}

// TestPaneMenuViewerFormatsOnTmux checks the viewer menu's formats against a
// private tmux server: the escaped items expand back to themselves once (the
// run-shell -C pass), and the split target and cwd resolve to the marked
// agent pane whichever pane of the window is active, or to the active pane
// in a window with no marked pane.
func TestPaneMenuViewerFormatsOnTmux(t *testing.T) {
	p := newPrivateTmux(t)
	dir := t.TempDir()
	agent := p.run("new-session", "-d", "-P", "-F", "#{pane_id}", "-s", "agentctl-proj", "-c", dir, "sleep 60")
	p.run(agentPaneMarkArgs(agent)...)
	shell := p.run("split-window", "-P", "-F", "#{pane_id}", "-t", agent, "-c", "/", "sleep 60")
	p.run("select-pane", "-t", shell)

	if got := p.run("display-message", "-p", "-t", shell, FormatEscape(paneMenuViewerItems)); got != paneMenuViewerItems {
		t.Errorf("escaped items expand to\n%s\nwant\n%s", got, paneMenuViewerItems)
	}
	if got := p.run("display-message", "-p", "-t", shell, viewerAgentPaneFmt); got != agent {
		t.Errorf("split target = %q, want agent pane %q", got, agent)
	}
	wantDir := p.run("display-message", "-p", "-t", agent, "#{q:pane_current_path}")
	if got := p.run("display-message", "-p", "-t", shell, viewerAgentPathFmt); got != wantDir {
		t.Errorf("split cwd = %q, want agent cwd %q", got, wantDir)
	}

	plain := p.run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "=agentctl-proj:", "sleep 60")
	if got := p.run("display-message", "-p", "-t", plain, viewerAgentPaneFmt); got != plain {
		t.Errorf("split target without a marked pane = %q, want the pane itself %q", got, plain)
	}
}
