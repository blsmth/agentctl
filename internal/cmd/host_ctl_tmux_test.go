package cmd

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/blsmth/agentctl/internal/hosts"
)

// tmuxServer is a private tmux server (tmux -L) for the control-mode
// integration test.
type tmuxServer struct {
	t      *testing.T
	socket string
}

func (s *tmuxServer) run(args ...string) (string, error) {
	out, err := exec.Command("tmux", append([]string{"-L", s.socket, "-f", "/dev/null"}, args...)...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (s *tmuxServer) must(args ...string) string {
	s.t.Helper()
	out, err := s.run(args...)
	if err != nil {
		s.t.Fatalf("tmux %v: %v: %s", args, err, out)
	}
	return out
}

// startTmux skips unless AGENTCTL_TEST_TMUX is set and tmux is 3.2 or newer,
// then starts session agentctl-t with a cat window (the one viewed) and a
// second window, both at default-size 111x33.
func startTmux(t *testing.T) (s *tmuxServer, viewed, other string) {
	t.Helper()
	if os.Getenv("AGENTCTL_TEST_TMUX") == "" {
		t.Skip("set AGENTCTL_TEST_TMUX=1 to run against a private tmux server")
	}
	v, err := exec.Command("tmux", "-V").Output()
	if err != nil {
		t.Skipf("no tmux: %v", err)
	}
	if major, minor, ok := hosts.ParseTmuxVersion(string(v)); !ok || major < hosts.MinTmuxMajor || major == hosts.MinTmuxMajor && minor < hosts.MinTmuxMinor {
		t.Skipf("tmux %s is older than 3.2", strings.TrimSpace(string(v)))
	}
	var r [3]byte
	_, _ = rand.Read(r[:])
	// Short: the sandbox TMUX_TMPDIR is long and a socket path is limited
	// to 104 bytes on macOS.
	s = &tmuxServer{t: t, socket: "ac" + hex.EncodeToString(r[:])}
	s.must("new-session", "-d", "-s", "agentctl-t", "-x", "111", "-y", "33", "cat")
	t.Cleanup(func() { _, _ = s.run("kill-server") })
	s.must("set-option", "-g", "default-size", "111x33")
	s.must("new-window", "-d", "-t", "agentctl-t", "cat")
	ids := strings.Fields(s.must("list-windows", "-t", "agentctl-t", "-F", "#{window_id}"))
	if len(ids) != 2 {
		t.Fatalf("windows = %v", ids)
	}
	return s, ids[0], ids[1]
}

// shTransport runs the remote command with sh -c on this machine: the
// seam the ssh transport replaces.
func shTransport(ctx context.Context, _ hosts.Host, remote string) (io.ReadCloser, io.WriteCloser, func() error, error) {
	return execTransport(ctx, []string{"sh", "-c", remote}, func(code int, stderr string) error {
		return fmt.Errorf("sh exited %d: %s", code, stderr)
	})
}

func (s *tmuxServer) bridge(window string) (*termBridge, *syncBuf) {
	out := &syncBuf{}
	return &termBridge{out: out, label: "local:" + window, min: time.Millisecond, max: time.Millisecond, transport: TransportSSH,
		ctl: &ctlBridge{
			host: hosts.Host{Name: "local", SSH: "unused"}, home: "agentctl-t", window: window,
			transport: shTransport, socket: s.socket, health: writeHealth,
			size:   func() (int, int, bool) { return 90, 25, true },
			viewer: func() string { return viewerName("test") },
		}}, out
}

func TestCtlBridgeAgainstTmux(t *testing.T) {
	s, viewed, other := startTmux(t)

	b, out := s.bridge(viewed)
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- b.run(t.Context(), pr) }()

	waitFor(t, "the header", func() bool { return strings.Contains(out.String(), "ssh 90x25 live") })
	_, _ = pw.Write([]byte("typed-565\r"))
	waitFor(t, "typed bytes in the pane", func() bool {
		got, _ := s.run("capture-pane", "-p", "-t", viewed)
		return strings.Contains(got, "typed-565")
	})
	waitFor(t, "the echo on this terminal", func() bool { return strings.Contains(out.String(), "typed-565") })

	// Only the viewed window follows this terminal; refresh-client -C would
	// have resized the other window too.
	if got := s.must("display", "-p", "-t", viewed, "#{window_width}x#{window_height} #{window-size}"); got != "90x25 manual" {
		t.Errorf("viewed window = %q, want 90x25 manual", got)
	}
	if got := s.must("display", "-p", "-t", other, "#{window_width}x#{window_height}"); got != "111x33" {
		t.Errorf("other window = %q, want 111x33", got)
	}
	viewers := func() []string {
		var v []string
		names, _ := s.run("list-sessions", "-F", "#{session_name}")
		for n := range strings.FieldsSeq(names) {
			if strings.HasPrefix(n, "agentctl-mobileview-ssh-") {
				v = append(v, n)
			}
		}
		return v
	}
	if v := viewers(); len(v) != 1 {
		t.Errorf("viewer sessions while viewing = %v", v)
	}

	_, _ = pw.Write([]byte{termLeaveKey})
	if err := <-done; err != nil {
		t.Fatalf("run = %v", err)
	}
	_ = pw.Close()
	waitFor(t, "the viewer session gone", func() bool { return len(viewers()) == 0 })
	if got := s.must("display", "-p", "-t", viewed, "#{window_width}x#{window_height} #{window-size}"); got != "90x25 latest" {
		t.Errorf("after leave = %q, want 90x25 latest", got)
	}

	// Killing the viewed window ends the run for good.
	b, out = s.bridge(viewed)
	pr, pw = io.Pipe()
	defer func() { _ = pw.Close() }()
	go func() { done <- b.run(t.Context(), pr) }()
	waitFor(t, "the header", func() bool { return strings.Contains(out.String(), "ssh 90x25 live") })
	s.must("kill-window", "-t", viewed)
	select {
	case err := <-done:
		if !errors.Is(err, errWindowClosed) {
			t.Fatalf("run = %v, want window closed", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not end after the window was killed")
	}
	waitFor(t, "the viewer session gone", func() bool { return len(viewers()) == 0 })
}
