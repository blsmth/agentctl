package tmux

import (
	"slices"
	"testing"
)

func TestRemoteMirrorIsAViewerSession(t *testing.T) {
	for name, want := range map[string]bool{
		RemoteMirrorSession: true, "agentctl-remote2": false, "agentctl-proj": false,
		ViewerSessionPrefix + "1": true, MobileViewerSessionPrefix + "ab": true,
	} {
		if got := IsAnyViewerSession(name); got != want {
			t.Errorf("IsAnyViewerSession(%q) = %v, want %v", name, got, want)
		}
	}
	// The hub may still show it, as a home session; the other viewers it may not.
	if err := ShowLiveViewer(MobileViewerSessionPrefix+"x", "@1", 40); err == nil {
		t.Error("ShowLiveViewer accepted a phone viewer as home")
	}
}

func TestRemoteMirrorNamingAndArgs(t *testing.T) {
	if got := RemoteMirrorWindowName("homelab", "agentctl-proj", "@12"); got != "homelab:agentctl-proj:@12" {
		t.Errorf("name = %q", got)
	}
	if got := remoteMirrorNewWindowArgs("n", "cmd"); !slices.Equal(got, []string{"new-window", "-d", "-t", "=agentctl-remote:", "-n", "n", "-P", "-F", "#{window_id}", "cmd"}) {
		t.Errorf("new-window args = %q", got)
	}
	if got := remoteMirrorNewSessionArgs(); got[0] != "new-session" || !slices.Contains(got, RemoteMirrorSession) {
		t.Errorf("new-session args = %q", got)
	}
	if got := remoteMirrorKillArgs("@4"); !slices.Equal(got, []string{"kill-window", "-t", "@4"}) {
		t.Errorf("kill args = %q", got)
	}
}

func TestStaleMirrorWindows(t *testing.T) {
	ws := ParseMirrorWindows("@3\thomelab:agentctl-a:@12\n@4\thomelab:agentctl-a:@13\nbogus\n@5\t\n")
	if len(ws) != 2 || ws[0].ID != "@3" || ws[1].Name != "homelab:agentctl-a:@13" {
		t.Fatalf("parsed = %+v", ws)
	}
	stale := StaleMirrorWindows(ws, map[string]bool{"homelab:agentctl-a:@12": true})
	if len(stale) != 1 || stale[0].ID != "@4" {
		t.Errorf("stale = %+v", stale)
	}
	if got := StaleMirrorWindows(ws, nil); len(got) != 2 {
		t.Errorf("no rows left should prune everything, got %+v", got)
	}
}

func TestShellQuote(t *testing.T) {
	if got := ShellQuote("it's"); got != `'it'\''s'` {
		t.Errorf("quote = %q", got)
	}
}

func TestRemoteMirrorNameIsFormatEscaped(t *testing.T) {
	got := remoteMirrorNewWindowArgs("h:s#(date):@1", "cmd")
	if !slices.Contains(got, "h:s##(date):@1") {
		t.Errorf("window name not escaped: %q", got)
	}
}

func TestStaleMirrorWindowsNeverTargetsHold(t *testing.T) {
	ws := []MirrorWindow{{ID: "@1", Name: MirrorHoldWindow}, {ID: "@2", Name: "h:s:@3"}}
	for name, keep := range map[string]map[string]bool{"nil": nil, "empty": {}, "other": {"x": true}} {
		t.Run(name, func(t *testing.T) {
			for _, w := range StaleMirrorWindows(ws, keep) {
				if w.Name == MirrorHoldWindow {
					t.Fatalf("hold window offered for pruning: %v", w)
				}
			}
			if got := StaleMirrorWindows(ws, keep); len(got) != 1 || got[0].ID != "@2" {
				t.Errorf("stale = %v, want only @2", got)
			}
		})
	}
}
