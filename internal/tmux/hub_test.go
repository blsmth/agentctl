package tmux

import (
	"errors"
	"os/exec"
	"strings"
	"testing"
)

// TestHubNewSessionArgs_ClearsRuntimeDir verifies the hub session's
// tmux new-session args always explicitly clear AGENTCTL_RUNTIME_DIR, so the
// hub can never silently inherit a project's runtime dir from whatever
// process happened to invoke it and start writing into that project's
// .agentctl/ instead of hubDir().
func TestHubNewSessionArgs_ClearsRuntimeDir(t *testing.T) {
	args := hubNewSessionArgs("/home/user/.config/agentctl/hub", "/usr/local/bin/agentctl")

	found := false
	for i := 0; i+1 < len(args); i++ {
		if args[i] != "-e" {
			continue
		}
		if args[i+1] == "AGENTCTL_RUNTIME_DIR=" {
			found = true
		}
		// Guard against a stray non-empty value slipping in.
		if strings.HasPrefix(args[i+1], "AGENTCTL_RUNTIME_DIR=") && args[i+1] != "AGENTCTL_RUNTIME_DIR=" {
			t.Errorf("hubNewSessionArgs: AGENTCTL_RUNTIME_DIR set to non-empty value %q, want cleared", args[i+1])
		}
	}
	if !found {
		t.Error("hubNewSessionArgs: missing explicit -e AGENTCTL_RUNTIME_DIR= (empty) to prevent inheriting a stray value")
	}
}

// TestParseSessionList verifies the parsing of `tmux list-sessions -F
// '#{session_name}'` output, mirroring how TestListWindowsParsing tests
// ListWindows in tmux_test.go.
func TestParseSessionList(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want []string
	}{
		{
			name: "single session",
			raw:  "agentctl-myproject\n",
			want: []string{"agentctl-myproject"},
		},
		{
			name: "multiple sessions",
			raw:  "agentctl-myproject\nagentctl-hub\nagentctl-other\n",
			want: []string{"agentctl-myproject", "agentctl-hub", "agentctl-other"},
		},
		{
			name: "no server running — empty output",
			raw:  "",
			want: nil,
		},
		{
			name: "blank lines are skipped",
			raw:  "agentctl-a\n\n  \nagentctl-b\n",
			want: []string{"agentctl-a", "agentctl-b"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseSessionList(tt.raw)
			if len(got) != len(tt.want) {
				t.Fatalf("parseSessionList(%q) = %v, want %v", tt.raw, got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("session[%d] = %q, want %q", i, got[i], tt.want[i])
				}
			}
		})
	}
}

// TestSessionWindowTarget verifies the session-qualified target string used
// by SwitchToSessionWindow, which must reference the hub's *destination*
// session, not the package-global SessionName.
func TestSessionWindowTarget(t *testing.T) {
	tests := []struct {
		name     string
		session  string
		windowID string
		want     string
	}{
		{"typical", "agentctl-myproject", "@5", "=agentctl-myproject:@5"},
		{"hub session", "agentctl-hub", "@0", "=agentctl-hub:@0"},
		{"empty window id", "agentctl-acme", "", "=agentctl-acme:"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := sessionWindowTarget(tt.session, tt.windowID)
			if got != tt.want {
				t.Errorf("sessionWindowTarget(%q, %q) = %q, want %q", tt.session, tt.windowID, got, tt.want)
			}
		})
	}
}

// TestHubSessionNameConstant guards against an accidental rename — the hub
// session name is referenced by both applyConfig's summon keybind and
// jump-next-blocked, and must stay in sync.
func TestHubSessionNameConstant(t *testing.T) {
	if HubSessionName != "agentctl-hub" {
		t.Errorf("HubSessionName = %q, want %q", HubSessionName, "agentctl-hub")
	}
}

// TestFleetListWindowNameConstant guards against an accidental rename — the
// fleet-list window name is referenced by both StartHubSession (which pins
// it) and SelectFleetListWindow (which targets it), and must stay in sync.
func TestFleetListWindowNameConstant(t *testing.T) {
	if FleetListWindowName != "fleet-list" {
		t.Errorf("FleetListWindowName = %q, want %q", FleetListWindowName, "fleet-list")
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestTrimTrailingBlankLines covers the parsing/trimming CapturePane applies
// to raw `tmux capture-pane -p` output: trailing blank lines (which tmux
// pads its result with to fill the pane's full height), empty output, and
// content that already has no trailing blanks.
func TestTrimTrailingBlankLines(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "trailing blank lines trimmed",
			in:   "line one\nline two\n\n\n\n",
			want: "line one\nline two",
		},
		{
			name: "trailing whitespace-only lines trimmed",
			in:   "line one\n   \n\t\n",
			want: "line one",
		},
		{
			name: "empty output",
			in:   "",
			want: "",
		},
		{
			name: "all blank",
			in:   "\n\n\n",
			want: "",
		},
		{
			name: "no trailing blanks — unchanged",
			in:   "line one\nline two",
			want: "line one\nline two",
		},
		{
			name: "blank lines in the middle are preserved",
			in:   "line one\n\nline two\n\n",
			want: "line one\n\nline two",
		},
		{
			name: "single line, no trailing newline",
			in:   "just one line",
			want: "just one line",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := trimTrailingBlankLines(tt.in)
			if got != tt.want {
				t.Errorf("trimTrailingBlankLines(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestKillSessionWindow_Guards(t *testing.T) {
	tests := []struct {
		name, session, window string
	}{
		{"hub session refused", HubSessionName, "@1"},
		{"empty session refused", "", "@1"},
		{"non window id refused", "agentctl-x", "shell"},
		{"empty window refused", "agentctl-x", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := KillSessionWindow(tt.session, tt.window); err == nil {
				t.Error("expected refusal")
			}
		})
	}
}

func TestParseListPane(t *testing.T) {
	if got := parseListPane("%1 1\n%0 \n"); got != "%0" {
		t.Errorf("got %q, want %%0", got)
	}
	if got := parseListPane("%1 1\n"); got != "" {
		t.Errorf("got %q, want empty", got)
	}
}

func TestSendKeyToWindow(t *testing.T) {
	old := sendKeyFn
	t.Cleanup(func() { sendKeyFn = old })
	var gotTarget, gotKey string
	sendKeyFn = func(target, key string) error { gotTarget, gotKey = target, key; return nil }
	oldTarget := mainPaneTarget
	t.Cleanup(func() { mainPaneTarget = oldTarget })
	var gotSession, gotWindow string
	mainPaneTarget = func(session, windowID string) string { gotSession, gotWindow = session, windowID; return "%7" }

	if err := SendKeyToWindow("agentctl-proj", "@523", "Escape"); err != nil {
		t.Fatal(err)
	}
	// The key goes to the window's main pane, never the window target, which
	// tmux resolves to the active pane (a split shell, once one is focused).
	if gotSession != "agentctl-proj" || gotWindow != "@523" || gotTarget != "%7" || gotKey != "Escape" {
		t.Errorf("sent %q to %q", gotKey, gotTarget)
	}
	want := []string{"send-keys", "-t", "s:@1", "--", "-X"}
	if got := sendKeyArgs("s:@1", "-X"); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("sendKeyArgs = %q, want %q", got, want)
	}
}

func TestNoServer(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		stderr string
		want   bool
	}{
		{name: "no server running", stderr: "no server running on /tmp/tmux-501/default\n", want: true},
		{name: "no sessions", stderr: "no sessions\n", want: true},
		{name: "socket missing", stderr: "error connecting to /tmp/tmux-501/default (No such file or directory)\n", want: true},
		{name: "connection refused", stderr: "error connecting to /tmp/tmux-501/default (Connection refused)\n", want: true},
		// A permission error is a failure: treating it as "no sessions" would
		// let fleet.Load prune every registry entry.
		{name: "permission denied", stderr: "error connecting to /var/root/sock (Permission denied)\n", want: false},
		{name: "other tmux error", stderr: "server exited unexpectedly\n", want: false},
		{name: "not an exit error", err: errors.New("exec: \"tmux\": executable file not found in $PATH"), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.err
			if err == nil {
				err = &exec.ExitError{Stderr: []byte(tt.stderr)}
			}
			if got := noServer(err); got != tt.want {
				t.Errorf("noServer(%q) = %v, want %v", tt.stderr, got, tt.want)
			}
		})
	}
}
