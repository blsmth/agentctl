package cmd

import (
	"bufio"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"

	"github.com/blsmth/agentctl/internal/hosts"
)

// fakeTmux is a control-mode tmux on the far end of a fake transport: it
// answers each command of a line with its own %begin/%end block (skipping
// the rest of the line after an %error, as tmux does) and records what it
// got.
type fakeTmux struct {
	panes      int
	winW, winH int
	// inflight is pane output tmux "had already sent" when a resync line
	// arrives: it lands before the pause's reply and must never be shown.
	inflight string
	// windowGone makes list-panes on the window fail.
	windowGone bool

	mu      sync.Mutex
	cmds    []string
	lines   []string
	typed   []byte
	starts  int
	closed  bool
	stdout  *io.PipeWriter
	writeMu sync.Mutex
	num     int
}

func (f *fakeTmux) commands() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.cmds...)
}

func (f *fakeTmux) count(prefix string) int {
	n := 0
	for _, c := range f.commands() {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func (f *fakeTmux) typedText() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return string(f.typed)
}

// emit writes protocol lines as tmux would, unprompted.
func (f *fakeTmux) emit(lines ...string) {
	f.writeMu.Lock()
	defer f.writeMu.Unlock()
	for _, l := range lines {
		_, _ = io.WriteString(f.stdout, l+"\n")
	}
}

func (f *fakeTmux) transport(ctx context.Context, _ hosts.Host, remote string) (io.ReadCloser, io.WriteCloser, func() error, error) {
	if !strings.HasPrefix(remote, "exec tmux -u -C new-session -f pause-after=2 -t '=agentctl-agentctl' -s 'agentctl-mobileview-ssh-") {
		return nil, nil, nil, fmt.Errorf("unexpected remote command %q", remote)
	}
	outR, outW := io.Pipe()
	inR, inW := io.Pipe()
	f.mu.Lock()
	f.starts++
	f.stdout = outW
	f.mu.Unlock()
	done := make(chan struct{})
	go func() {
		<-ctx.Done()
		_ = inR.CloseWithError(io.EOF)
		_ = outW.CloseWithError(io.EOF)
		<-done
	}()
	go func() {
		defer close(done)
		// The remote command line's own replies (flags 0), then the attach.
		f.emit("%begin 1 1 0", "%end 1 1 0", "%begin 1 2 0", "%end 1 2 0", "%begin 1 3 0", "%end 1 3 0",
			"%window-add @12", "%session-changed $1 viewer")
		sc := bufio.NewScanner(inR)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			f.mu.Lock()
			f.lines = append(f.lines, sc.Text())
			f.mu.Unlock()
			for c := range strings.SplitSeq(sc.Text(), " ; ") {
				if !f.answer(c) {
					break
				}
			}
		}
		f.emit("%exit")
		f.mu.Lock()
		f.closed = true
		f.mu.Unlock()
		_ = outW.Close()
	}()
	return outR, inW, func() error { <-done; return nil }, nil
}

// answer replies to one command; false is an %error.
func (f *fakeTmux) answer(c string) bool {
	f.mu.Lock()
	f.cmds = append(f.cmds, c)
	f.num++
	n := f.num
	gone := f.windowGone
	f.mu.Unlock()
	var body []string
	var after []string
	ok := true
	switch {
	case strings.HasPrefix(c, "list-panes -t '=agentctl-mobileview-ssh-"):
		body = []string{fmt.Sprintf("agentctl-hello 3.6a %d %%5 $1 %d %d", f.panes, f.winW, f.winH)}
	case strings.HasPrefix(c, "list-panes -s"):
		body = []string{"%5", "%6"}
	case strings.HasPrefix(c, "list-panes -t @12"):
		if gone {
			body, ok = []string{"can't find window: @12"}, false
		} else {
			body = []string{"%5"}
		}
	case c == "refresh-client -A '%5:pause'":
		if f.inflight != "" {
			f.emit("%output %5 " + f.inflight)
		}
		body = []string{"%pause %5"}
	case strings.HasPrefix(c, "capture-pane -p -e"):
		body = []string{"SCREEN-ROW-1", "SCREEN-ROW-2"}
	case strings.HasPrefix(c, "capture-pane -p -t"):
		body = []string{"PLAIN-ROW-1 is a long row that gets clipped"}
	case strings.HasPrefix(c, "display -p -t '%5'"):
		body = []string{"0 3 1 90 25 1 0 0 0 1 0 0 0 0 0 0 24"}
	case c == "refresh-client -A '%5:continue'":
		body = []string{"%continue %5"}
	case strings.HasPrefix(c, "resize-window -t @12"):
		var w, h int
		_, _ = fmt.Sscanf(c, "resize-window -t @12 -x %d -y %d", &w, &h)
		after = []string{fmt.Sprintf("%%layout-change @12 b69d,%dx%d,0,0,5 b69d,%dx%d,0,0,5 *", w, h, w, h)}
	case strings.HasPrefix(c, "send-keys -t %5 -H "):
		for x := range strings.FieldsSeq(strings.TrimPrefix(c, "send-keys -t %5 -H ")) {
			b, _ := hex.DecodeString(x)
			f.mu.Lock()
			f.typed = append(f.typed, b...)
			f.mu.Unlock()
		}
	}
	end := "%end"
	if !ok {
		end = "%error"
	}
	lines := []string{fmt.Sprintf("%%begin 9 %d 1", n)}
	lines = append(lines, body...)
	lines = append(lines, fmt.Sprintf("%s 9 %d 1", end, n))
	f.emit(append(lines, after...)...)
	return ok
}

// ctlCase is one bridge under test.
type ctlCase struct {
	f        *fakeTmux
	out      *syncBuf
	in       *io.PipeWriter
	done     chan error
	health   func(context.Context) (hosts.Health, error)
	roReason string
	size     [2]int
	sizeMu   sync.Mutex
	winch    chan os.Signal
}

// resizeTo changes this terminal's size and signals SIGWINCH.
func (c *ctlCase) resizeTo(w, h int) {
	c.sizeMu.Lock()
	c.size = [2]int{w, h}
	c.sizeMu.Unlock()
	c.winch <- syscall.SIGWINCH
	time.Sleep(2 * ctlResizeDebounce)
	synctest.Wait()
}

func writeHealth(context.Context) (hosts.Health, error) {
	return hosts.Health{OK: true, Features: []string{"controller-v1", "write"}}, nil
}

// start runs a ssh-only bridge on the fake (call inside a synctest bubble).
func (c *ctlCase) start(t *testing.T) {
	t.Helper()
	if c.f == nil {
		c.f = &fakeTmux{panes: 1, winW: 111, winH: 33}
	}
	if c.health == nil {
		c.health = writeHealth
	}
	if c.size == [2]int{} {
		c.size = [2]int{90, 25}
	}
	c.out = &syncBuf{}
	pr, pw := io.Pipe()
	c.in = pw
	c.done = make(chan error, 1)
	c.winch = make(chan os.Signal, 1)
	b := &termBridge{out: c.out, label: "homelab:@12", min: time.Millisecond, max: time.Millisecond, transport: TransportSSH,
		ctl: &ctlBridge{
			host: hosts.Host{Name: "homelab", SSH: "brendan@homelab", ControllerID: "ctl-ABCD1234xyz"},
			home: "agentctl-agentctl", window: "@12", transport: c.f.transport,
			roReason: c.roReason, health: c.health,
			size: func() (int, int, bool) {
				c.sizeMu.Lock()
				defer c.sizeMu.Unlock()
				return c.size[0], c.size[1], true
			},
			winch:  c.winch,
			viewer: func() string { return viewerName("ctl-ABCD1234xyz") },
		}}
	go func() { c.done <- b.run(t.Context(), pr) }()
	synctest.Wait()
}

func (c *ctlCase) typeKeys(b []byte) {
	_, _ = c.in.Write(b)
	synctest.Wait()
}

// leave presses ctrl-] and returns run's error.
func (c *ctlCase) leave(t *testing.T) error {
	t.Helper()
	_, _ = c.in.Write([]byte{termLeaveKey})
	err := <-c.done
	_ = c.in.Close()
	return err
}

func TestCtlBridgeResyncDropsInflightOutput(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &ctlCase{f: &fakeTmux{panes: 1, winW: 111, winH: 33, inflight: "INFLIGHT"}}
		c.start(t)
		c.f.emit("%output %5 LIVE\\015\\012")
		synctest.Wait()
		got := c.out.String()
		if !strings.Contains(got, "[homelab:@12 ssh 90x25 live, ctrl-] to leave]") {
			t.Errorf("no ssh header: %q", got)
		}
		if !strings.Contains(got, "\x1b[1;1HSCREEN-ROW-1") || !strings.Contains(got, "LIVE\r\n") {
			t.Errorf("no replay or live output: %q", got)
		}
		if strings.Contains(got, "INFLIGHT") {
			t.Errorf("output in flight during the resync was shown: %q", got)
		}
		if i, j := strings.Index(got, "SCREEN-ROW-1"), strings.Index(got, "LIVE"); i > j {
			t.Errorf("live output before the replay: %q", got)
		}
		// Only the viewed window is resized, and other panes are paused,
		// never turned off.
		cmds := strings.Join(c.f.commands(), "\n")
		if !strings.Contains(cmds, "resize-window -t @12 -x 90 -y 25") || strings.Contains(cmds, "refresh-client -C") {
			t.Errorf("commands: %s", cmds)
		}
		if !strings.Contains(cmds, "refresh-client -A '%6:pause'") || strings.Contains(cmds, ":off") {
			t.Errorf("other panes: %s", cmds)
		}
		if err := c.leave(t); err != nil {
			t.Fatal(err)
		}
	})
}

func TestCtlBridgePauseResyncs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &ctlCase{}
		c.start(t)
		if n := c.f.count("capture-pane -p -e"); n != 1 {
			t.Fatalf("captures after attach = %d", n)
		}
		c.f.emit("%pause %5")
		synctest.Wait()
		if n := c.f.count("capture-pane -p -e"); n != 2 {
			t.Errorf("captures after %%pause = %d, want 2", n)
		}
		// A pause of another pane is ours: nothing happens.
		c.f.emit("%pause %6")
		synctest.Wait()
		if n := c.f.count("capture-pane -p -e"); n != 2 {
			t.Errorf("captures after another pane's pause = %d", n)
		}
		if err := c.leave(t); err != nil {
			t.Fatal(err)
		}
	})
}

func TestCtlBridgeWindowCloseIsFatal(t *testing.T) {
	for name, emit := range map[string][]string{
		"unlinked-window-close": {"%unlinked-window-close @12"},
		"window-close":          {"%window-close @12"},
		"session moved on":      {"%session-window-changed $1 @13"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := &ctlCase{}
				c.start(t)
				c.f.mu.Lock()
				c.f.windowGone = true
				c.f.mu.Unlock()
				c.f.emit(emit...)
				err := <-c.done
				_ = c.in.Close()
				if !errors.Is(err, errWindowClosed) {
					t.Fatalf("run = %v, want window closed", err)
				}
				if n := c.f.starts; n != 1 {
					t.Errorf("reconnected %d times after the window closed", n-1)
				}
			})
		})
	}
	// Another window closing is not ours.
	synctest.Test(t, func(t *testing.T) {
		c := &ctlCase{}
		c.start(t)
		c.f.emit("%unlinked-window-close @13", "%window-close @14")
		synctest.Wait()
		select {
		case err := <-c.done:
			t.Fatalf("run ended on another window: %v", err)
		default:
		}
		if err := c.leave(t); err != nil {
			t.Fatal(err)
		}
	})
}

func TestCtlBridgeReadOnlyNeverTypesOrResizes(t *testing.T) {
	for name, c := range map[string]*ctlCase{
		"--read-only":     {roReason: "--read-only"},
		"no act scope":    {roReason: "no act scope"},
		"allow_write off": {health: func(context.Context) (hosts.Health, error) { return hosts.Health{OK: true}, nil }},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c.start(t)
				c.typeKeys([]byte("rm -rf\r"))
				c.f.emit("%output %5 more", "%layout-change @12 b69d,120x40,0,0,5 b69d,120x40,0,0,5 *")
				time.Sleep(2 * ctlSnapshotEvery) // the snapshot refresh tick
				synctest.Wait()
				c.typeKeys([]byte("x"))
				if err := c.leave(t); err != nil {
					t.Fatal(err)
				}
				for _, cmd := range c.f.commands() {
					if strings.HasPrefix(cmd, "send-keys") || strings.HasPrefix(cmd, "resize-window") || strings.HasPrefix(cmd, "set-option") || strings.HasPrefix(cmd, "refresh-client -C") {
						t.Errorf("read-only viewer sent %q", cmd)
					}
				}
				got := c.out.String()
				want := "read-only (" + name + ")"
				if name == "allow_write off" {
					want = "read-only (allow_write off)"
				}
				if !strings.Contains(got, "[homelab:@12 ssh 111x33 "+want+", ctrl-] to leave]") {
					t.Errorf("header: %q", got)
				}
				// The remote size differs from this terminal's: a snapshot,
				// clipped to 90 columns, with the reason.
				if !strings.Contains(got, "remote is 111x33, this terminal 90x25 · read-only") || !strings.Contains(got, "remote is 120x40") {
					t.Errorf("no snapshot status: %q", got)
				}
				if strings.Contains(got, "more") {
					t.Errorf("snapshot mode streamed output: %q", got)
				}
			})
		})
	}
}

func TestCtlBridgeForeignResizeSnapshotsUntilAKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &ctlCase{}
		c.start(t)
		// Another laptop takes the window to 120x40.
		c.f.emit("%layout-change @12 b69d,120x40,0,0,5 b69d,120x40,0,0,5 *", "%output %5 HIDDEN")
		synctest.Wait()
		got := c.out.String()
		if !strings.Contains(got, "remote is 120x40 (another viewer) · type to take it") {
			t.Fatalf("no snapshot status: %q", got)
		}
		if !strings.Contains(got, "PLAIN-ROW-1") || strings.Contains(got, "HIDDEN") {
			t.Errorf("snapshot frame: %q", got)
		}
		resizes := c.f.count("resize-window")
		if resizes != 1 {
			t.Fatalf("resizes before a key = %d: the viewer must not take the size back on its own", resizes)
		}
		c.typeKeys([]byte("y"))
		if got := c.f.count("resize-window -t @12 -x 90 -y 25"); got != 2 {
			t.Errorf("a key did not take the size back: %d resizes", got)
		}
		if got := c.f.typedText(); got != "y" {
			t.Errorf("typed = %q", got)
		}
		c.f.emit("%output %5 SHOWN")
		synctest.Wait()
		if !strings.Contains(c.out.String(), "SHOWN") {
			t.Errorf("streaming did not resume: %q", c.out.String())
		}
		if err := c.leave(t); err != nil {
			t.Fatal(err)
		}
	})
}

func TestCtlBridgeLeaveResetsWindowSize(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &ctlCase{}
		c.start(t)
		if err := c.leave(t); err != nil {
			t.Fatal(err)
		}
		cmds := c.f.commands()
		if last := cmds[len(cmds)-1]; last != "set-option -w -u -t @12 window-size" {
			t.Errorf("last command = %q", last)
		}
		if !c.f.closed {
			t.Error("stdin was not closed: tmux keeps the viewer session")
		}
	})
}

func TestCtlBridgeTypingAndPasteBatching(t *testing.T) {
	for name, tc := range map[string]struct {
		health func(context.Context) (hosts.Health, error)
		note   string
	}{
		"allow_write on": {health: writeHealth},
		// Brendan's rule: serve down but ssh up, the act scope and no
		// --read-only: typing is allowed, and the header says it is not
		// confirmed.
		"serve unreachable": {
			health: func(context.Context) (hosts.Health, error) { return hosts.Health{}, errors.New("connection refused") },
			note:   " (serve unreachable: allow_write not confirmed)",
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := &ctlCase{health: tc.health}
				c.start(t)
				if got := c.out.String(); !strings.Contains(got, "[homelab:@12 ssh 90x25 live"+tc.note+", ctrl-] to leave]") {
					t.Errorf("header: %q", got)
				}
				paste := strings.Repeat("é\x1b[A\x00", 400)
				c.typeKeys([]byte(paste))
				if got := c.f.typedText(); got != paste {
					t.Fatalf("typed %d bytes, want %d", len(got), len(paste))
				}
				n := c.f.count("send-keys")
				c.f.mu.Lock()
				var keyLines int
				for _, l := range c.f.lines {
					if strings.HasPrefix(l, "send-keys") {
						keyLines++
					}
				}
				c.f.mu.Unlock()
				if n < 10 || keyLines >= n/4 {
					t.Errorf("%d send-keys commands in %d lines: not batched", n, keyLines)
				}
				if err := c.leave(t); err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}

func TestCtlBridgeFollowsLocalResize(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &ctlCase{}
		c.start(t)
		c.resizeTo(100, 30)
		if n := c.f.count("resize-window -t @12 -x 100 -y 30"); n != 1 {
			t.Errorf("resizes to 100x30 = %d", n)
		}
		if n := c.f.count("capture-pane -p -e"); n != 2 {
			t.Errorf("no resync after the resize: %d captures", n)
		}
		if err := c.leave(t); err != nil {
			t.Fatal(err)
		}
	})
	// A read-only viewer never resizes: a size that fits again leaves the
	// snapshot and streams.
	synctest.Test(t, func(t *testing.T) {
		c := &ctlCase{roReason: "--read-only"}
		c.start(t)
		if !strings.Contains(c.out.String(), "· read-only") {
			t.Fatalf("no snapshot at 90x25 for a 111x33 window: %q", c.out.String())
		}
		c.resizeTo(111, 33)
		c.f.emit("%output %5 STREAMED")
		synctest.Wait()
		if !strings.Contains(c.out.String(), "STREAMED") {
			t.Errorf("not streaming at a matching size: %q", c.out.String())
		}
		if n := c.f.count("resize-window"); n != 0 {
			t.Errorf("read-only viewer resized %d times", n)
		}
		if err := c.leave(t); err != nil {
			t.Fatal(err)
		}
	})
}

// /healthz is checked again every minute: allow_write turned off stops
// typing, a serve that then stops answering keeps it off (the last answer
// wins over a blip), and turned back on allows it again.
func TestCtlBridgeRechecksAllowWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		state := "on"
		c := &ctlCase{health: func(context.Context) (hosts.Health, error) {
			mu.Lock()
			defer mu.Unlock()
			switch state {
			case "on":
				return hosts.Health{OK: true, Features: []string{"write"}}, nil
			case "off":
				return hosts.Health{OK: true}, nil
			}
			return hosts.Health{}, errors.New("connection refused")
		}}
		c.start(t)
		c.typeKeys([]byte("a"))
		set := func(v string) {
			mu.Lock()
			state = v
			mu.Unlock()
			time.Sleep(ctlHealthEvery + time.Second)
			synctest.Wait()
		}
		set("off")
		if !strings.Contains(c.out.String(), "read-only (allow_write off)") {
			t.Errorf("no read-only header: %q", c.out.String())
		}
		c.typeKeys([]byte("b"))
		set("down")
		if !strings.Contains(c.out.String(), "read-only (allow_write off; serve unreachable)") {
			t.Errorf("no unreachable note: %q", c.out.String())
		}
		c.typeKeys([]byte("c"))
		set("on")
		c.typeKeys([]byte("d"))
		set("down")
		c.typeKeys([]byte("e"))
		if got := c.f.typedText(); got != "ade" {
			t.Errorf("typed = %q, want ade", got)
		}
		if err := c.leave(t); err != nil {
			t.Fatal(err)
		}
	})
}

// A split ends control mode (the run falls back), but the window gets its
// automatic size back first: the WebSocket would never reset it.
func TestCtlBridgeSplitResetsWindowSize(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &ctlCase{}
		c.start(t)
		c.f.emit("%layout-change @12 b69d,90x25,0,0[90x12,0,0,5,90x12,0,13,7] b69d,90x25,0,0[90x12,0,0,5,90x12,0,13,7] *")
		err := <-c.done
		_ = c.in.Close()
		if err == nil || !strings.Contains(err.Error(), "window split") {
			t.Fatalf("run = %v", err)
		}
		cmds := c.f.commands()
		if last := cmds[len(cmds)-1]; last != "set-option -w -u -t @12 window-size" {
			t.Errorf("last command = %q, want the window-size reset", last)
		}
	})
}

// The layout of an earlier own resize arriving after a newer resize was
// sent must not leave the viewer stuck in snapshot mode.
func TestCtlBridgeStaleOwnLayoutRecovers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &ctlCase{}
		c.start(t)
		c.resizeTo(100, 30)
		c.f.emit("%layout-change @12 b69d,95x28,0,0,5 b69d,95x28,0,0,5 *")
		synctest.Wait()
		c.f.emit("%layout-change @12 b69d,100x30,0,0,5 b69d,100x30,0,0,5 *")
		synctest.Wait()
		c.f.emit("%output %5 STREAMED")
		synctest.Wait()
		if !strings.Contains(c.out.String(), "STREAMED") {
			t.Errorf("stuck in snapshot mode: %q", c.out.String())
		}
		if err := c.leave(t); err != nil {
			t.Fatal(err)
		}
	})
}

// The host's tmux going away (restart, reboot) reconnects; it is not fatal.
func TestCtlBridgeReconnectsAfterExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &ctlCase{}
		c.start(t)
		c.f.emit("%exit server exited")
		c.f.mu.Lock()
		_ = c.f.stdout.Close()
		c.f.mu.Unlock()
		time.Sleep(time.Second)
		synctest.Wait()
		c.f.mu.Lock()
		starts := c.f.starts
		c.f.mu.Unlock()
		if starts != 2 {
			t.Errorf("starts = %d, want a reconnect", starts)
		}
		if !strings.Contains(c.out.String(), "the host's tmux ended the session: server exited") {
			t.Errorf("no reason in the status: %q", c.out.String())
		}
		if err := c.leave(t); err != nil {
			t.Fatal(err)
		}
	})
}

func TestSnapshotFrameClips(t *testing.T) {
	got := string(snapshotFrame([]string{"abcdéfgh  ", "row2", "row3", "row4"}, 5, 3, "remote is 120x40 · type"))
	want := "\x1b[0m\x1b[r\x1b[?25l\x1b[H\x1b[2J\x1b[1;1Habcdé\x1b[2;1Hrow2\x1b[3;1H\x1b[7mremot\x1b[0m"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestViewerName(t *testing.T) {
	for _, tc := range []struct{ id, prefix string }{
		{"ctl-ABCD1234xyz", "agentctl-mobileview-ssh-ctlabcd1-"},
		{"", "agentctl-mobileview-ssh-00000000-"},
		{"'; rm -rf /", "agentctl-mobileview-ssh-rmrf-"},
	} {
		got := viewerName(tc.id)
		if !strings.HasPrefix(got, tc.prefix) || len(got) != len(tc.prefix)+8 {
			t.Errorf("viewerName(%q) = %q", tc.id, got)
		}
	}
	if a, b := viewerName("x"), viewerName("x"); a == b {
		t.Error("two viewers got the same name")
	}
}

// hostKeyTransport is ssh refusing an unknown host key: stdout ends at once.
type hostKeyTransport struct {
	mu     sync.Mutex
	starts int
}

func (h *hostKeyTransport) transport(context.Context, hosts.Host, string) (io.ReadCloser, io.WriteCloser, func() error, error) {
	h.mu.Lock()
	h.starts++
	h.mu.Unlock()
	_, inW := io.Pipe()
	return io.NopCloser(strings.NewReader("")), inW, func() error {
		return hosts.SSHExitError("brendan@homelab", 255, "Host key verification failed.\n")
	}, nil
}

func (h *hostKeyTransport) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.starts
}

// With auto, a window ssh cannot show (several panes, a refused host key)
// is shown over the WebSocket in the same attempt, the header says why, and
// ssh is not tried again this run.
func TestCtlBridgeFallsBackToWebSocket(t *testing.T) {
	for name, tc := range map[string]struct {
		transport func(*testing.T) (ctlTransport, func() int)
		note      string
	}{
		"multi-pane": {
			transport: func(*testing.T) (ctlTransport, func() int) {
				f := &fakeTmux{panes: 2, winW: 100, winH: 30}
				return f.transport, func() int { f.mu.Lock(); defer f.mu.Unlock(); return f.starts }
			},
			note: "ssh: window has 2 panes",
		},
		"host key": {
			transport: func(*testing.T) (ctlTransport, func() int) {
				h := &hostKeyTransport{}
				return h.transport, h.count
			},
			note: "ssh: host key unknown",
		},
	} {
		t.Run(name, func(t *testing.T) {
			th := &termHost{dropFirst: false}
			hostServer(t, []string{hosts.ScopeRead, hosts.ScopeAct}, th.mux())
			out := &syncBuf{}
			b := newBridge(t, out, false)
			tr, starts := tc.transport(t)
			b.transport = TransportAuto
			b.ctl = &ctlBridge{
				host: hosts.Host{Name: "homelab", SSH: "brendan@homelab"},
				home: "agentctl-agentctl", window: "@12", transport: tr,
				health: writeHealth,
				size:   func() (int, int, bool) { return 90, 25, true },
				viewer: func() string { return viewerName("ctl") },
			}
			pr, pw := io.Pipe()
			done := make(chan error, 1)
			go func() { done <- b.run(t.Context(), pr) }()
			waitFor(t, "screen", func() bool { return strings.Contains(out.String(), "SCREEN") })
			if want := "[homelab:@12 ws 100x30 live (" + tc.note + "), ctrl-] to leave]"; !strings.Contains(out.String(), want) {
				t.Errorf("header: want %q in %q", want, out.String())
			}
			_, _ = pw.Write([]byte("ab"))
			waitFor(t, "echo", func() bool { return strings.Contains(out.String(), "echo:ab") })
			_, _ = pw.Write([]byte{termLeaveKey})
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if b.sshOff == "" || starts() != 1 {
				t.Errorf("ssh not off for the run: sshOff=%q starts=%d", b.sshOff, starts())
			}
		})
	}
}

// --transport ssh never falls back: a refused host key ends the run.
func TestCtlBridgeForcedSSHFailsForGood(t *testing.T) {
	h := &hostKeyTransport{}
	b := &termBridge{out: &syncBuf{}, label: "homelab:@12", min: time.Millisecond, max: time.Millisecond, transport: TransportSSH,
		dial: func(context.Context) (*websocket.Conn, error) {
			t.Error("dialled the WebSocket with --transport ssh")
			return nil, errors.New("no")
		},
		ctl: &ctlBridge{host: hosts.Host{Name: "homelab", SSH: "brendan@homelab"}, home: "agentctl-agentctl", window: "@12",
			transport: h.transport, health: writeHealth, viewer: func() string { return viewerName("ctl") }}}
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close() }()
	err := b.run(t.Context(), pr)
	if err == nil || !strings.Contains(err.Error(), "host key unknown") || !fatalTermError(err) {
		t.Fatalf("run = %v", err)
	}
	if h.count() != 1 {
		t.Errorf("ssh started %d times", h.count())
	}
}

func TestHostTermTransportFlag(t *testing.T) {
	hostServer(t, []string{hosts.ScopeRead, hosts.ScopeAct}, http.NewServeMux())
	err := RunHostTerm(t.Context(), HostTermOptions{Ref: "homelab:@12", Transport: TransportSSH, Out: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "no ssh target") {
		t.Errorf("--transport ssh without a target: %v", err)
	}
	err = RunHostTerm(t.Context(), HostTermOptions{Ref: "homelab:@12", Transport: "telnet", Out: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "unknown transport") {
		t.Errorf("--transport telnet: %v", err)
	}
}
