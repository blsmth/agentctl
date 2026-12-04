package tmux

import (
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

	// The pass-through comes first: an app that grabbed the mouse gets the
	// click before any menu is considered.
	pass := `if-shell -F -t = "` + paneMousePassthroughCond + `" { select-pane -t = ; send-keys -M }`
	if !strings.HasPrefix(cmd, pass) {
		t.Errorf("command does not start with the stock pass-through:\n%s", cmd)
	}

	agentctlAt := strings.Index(cmd, `-T "#[align=centre]agentctl"`)
	stockAt := strings.Index(cmd, `"Horizontal Split" h { split-window -h }`)
	condAt := strings.Index(cmd, paneMenuSessionCond)
	if agentctlAt < 0 || stockAt < 0 || condAt < 0 {
		t.Fatalf("command missing the session test, agentctl menu or stock menu:\n%s", cmd)
	}
	if !(condAt < agentctlAt && agentctlAt < stockAt) {
		t.Errorf("want session test, then agentctl menu (then branch), then stock menu (else branch)")
	}

	// Menu order: Split right, Split below, separator, Zoom, Close.
	menu := cmd[agentctlAt:stockAt]
	items := []string{
		`"Split right" | { split-window -h -c "#{q:pane_current_path}" }`,
		`"Split below" - { split-window -v -c "#{q:pane_current_path}" }`,
		`''`,
		`Zoom pane}" z { resize-pane -Z }`,
		`"#{?#{==:#{pane_index},#{pane-base-index}},,Close pane}" X { kill-pane }`,
	}
	last := -1
	for _, it := range items {
		at := strings.Index(menu, it)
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
	if strings.Contains(menu, "split-window -b") || strings.Contains(menu, " -b ") {
		t.Errorf("agentctl menu splits with -b:\n%s", menu)
	}
}

func TestPaneMenuSessionCondExcludesHub(t *testing.T) {
	for _, want := range []string{
		"#{m:agentctl-*,#{session_name}}",
		"#{!=:#{session_name}," + HubSessionName + "}",
		"#{m:" + ViewerSessionPrefix + "*,#{session_name}}",
		"#{m:" + MobileViewerSessionPrefix + "*,#{session_name}}",
	} {
		if !strings.Contains(paneMenuSessionCond, want) {
			t.Errorf("session test %q missing %q", paneMenuSessionCond, want)
		}
	}
}

// TestPaneMenuBindingOnTmux binds the menu on a private tmux server and checks
// that tmux parses it, that the else branch is exactly tmux's own stock menu,
// and which sessions the menu condition picks.
func TestPaneMenuBindingOnTmux(t *testing.T) {
	p := newPrivateTmux(t)
	stock := p.run("list-keys", "-T", "root", "MouseDown3Pane")
	const stockPrefix = `bind-key -T root MouseDown3Pane if-shell -F -t = "` + paneMousePassthroughCond + `" { select-pane -t = ; send-keys -M } { `
	if !strings.HasPrefix(stock, stockPrefix) || !strings.HasSuffix(stock, " }") {
		t.Fatalf("unexpected stock MouseDown3Pane binding on this tmux:\n%s", stock)
	}
	stockMenu := strings.TrimSuffix(strings.TrimPrefix(stock, stockPrefix), " }")

	p.run(paneMenuBindArgs()...)
	got := p.run("list-keys", "-T", "root", "MouseDown3Pane")
	if !strings.HasPrefix(got, stockPrefix) {
		t.Errorf("bound pass-through differs from stock:\n%s", got)
	}
	if !strings.Contains(got, "{ "+stockMenu+" }") {
		t.Errorf("else branch is not tmux's stock menu.\nstock: %s\ngot:   %s", stockMenu, got)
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
		{ViewerSessionName, "0"},
		{ViewerSessionName + "-2", "0"},
		{MobileViewerSessionPrefix + "0a1b", "0"},
		{"work", "0"},
	} {
		p.run("new-session", "-d", "-s", tc.session, "sleep 60")
		if v := p.run("display-message", "-p", "-t", ExactSessionTarget(tc.session), paneMenuSessionCond); v != tc.want {
			t.Errorf("session %q: menu condition = %q, want %q", tc.session, v, tc.want)
		}
	}
}
