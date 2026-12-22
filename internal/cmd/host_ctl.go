package cmd

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/blsmth/agentctl/internal/ctlmode"
	"github.com/blsmth/agentctl/internal/hosts"
	"github.com/blsmth/agentctl/internal/tmux"
)

// `host term` over ssh: a tmux control-mode client (tmux -C) in a grouped
// viewer session on the host, driven through the user's own ssh. The remote
// window follows this terminal's size (resize-window on that window only,
// never refresh-client -C, which resizes every window of the group), input
// goes in as send-keys -H, and the pane is repainted from capture-pane plus
// its modes (ctlmode.Replay) at attach and after every pause or resize.

// ctlTransport starts remoteCmd on host h and returns its stdout and stdin.
// wait reports how it ended; call it only after stdout hit EOF. Cancelling
// ctx kills it.
type ctlTransport func(ctx context.Context, h hosts.Host, remoteCmd string) (stdout io.ReadCloser, stdin io.WriteCloser, wait func() error, err error)

var (
	// ctlTransportFn runs the remote command; tests replace it.
	ctlTransportFn ctlTransport = sshTransport
	// ctlTmuxSocket is the host tmux server (tmux -L); "" is the default
	// one. Tests point it at a private server.
	ctlTmuxSocket = ""
)

// Timings of a control-mode session.
const (
	ctlHelloTimeout   = 15 * time.Second
	ctlHealthTimeout  = 3 * time.Second
	ctlHealthEvery    = 60 * time.Second
	ctlResizeDebounce = 100 * time.Millisecond
	ctlSnapshotEvery  = 250 * time.Millisecond
	ctlLeaveTimeout   = 2 * time.Second
	ctlExitTimeout    = 3 * time.Second
)

// ctlHelloMark starts the first reply of a session, so it cannot be
// mistaken for anything else.
const ctlHelloMark = "agentctl-hello"

// ctlHelloFormat is the format of the hello reply (list-panes on the
// viewed window, one line per pane).
const ctlHelloFormat = ctlHelloMark + " #{version} #{window_panes} #{pane_id} #{session_id} #{window_width} #{window_height}"

// errWindowClosed ends `host term` for good: the viewed window is gone.
var errWindowClosed = errors.New("window closed")

// ctlSetupError means control mode is not usable for this session: ssh
// failed, the host's tmux is too old, or the window has (or got) several
// panes. auto falls back to the WebSocket in the same attempt; a permanent
// one sticks to the WebSocket until restart.
type ctlSetupError struct {
	// reason is the short text in the header ("host key unknown").
	reason    string
	permanent bool
	// fatal ends the run (--transport ssh with a permanent failure).
	fatal bool
	err   error
}

func (e *ctlSetupError) Error() string {
	if e.err != nil {
		return "ssh: " + e.reason + ": " + e.err.Error()
	}
	return "ssh: " + e.reason
}

func (e *ctlSetupError) Unwrap() error { return e.err }

// sshReason is the header text of an ssh failure.
func sshReason(err error) (reason string, permanent bool) {
	if se, ok := errors.AsType[*hosts.SSHError](err); ok {
		switch se.Kind {
		case hosts.SSHHostKey:
			return "host key unknown", true
		case hosts.SSHAuth:
			return "login needs a prompt", true
		case hosts.SSHNoTmux:
			return "no tmux on the host", true
		case hosts.SSHOldTmux:
			return "tmux too old", true
		case hosts.SSHUnreachable:
			return "unreachable", false
		case hosts.SSHNoServer:
			return "no tmux server", false
		}
		return "failed", false
	}
	if errors.Is(err, exec.ErrNotFound) {
		return "ssh not installed", true
	}
	return "failed", false
}

// sshTransport is the production ctlTransport: ssh through hosts.SSHArgv.
func sshTransport(ctx context.Context, h hosts.Host, remote string) (io.ReadCloser, io.WriteCloser, func() error, error) {
	argv, err := hosts.SSHArgv(h.SSH, remote, "")
	if err != nil {
		return nil, nil, nil, err
	}
	return execTransport(ctx, argv, func(code int, stderr string) error {
		return hosts.SSHExitError(h.SSH, code, stderr)
	})
}

// execTransport runs argv with its stdin and stdout as the control-mode
// stream; exited turns a non-zero exit status and stderr into the error.
func execTransport(ctx context.Context, argv []string, exited func(code int, stderr string) error) (io.ReadCloser, io.WriteCloser, func() error, error) {
	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	stderr := &cappedBuffer{max: 64 << 10}
	c.Stderr = stderr
	c.WaitDelay = 2 * time.Second
	stdin, err := c.StdinPipe()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%s stdin: %w", argv[0], err)
	}
	stdout, err := c.StdoutPipe()
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%s stdout: %w", argv[0], err)
	}
	if err := c.Start(); err != nil {
		return nil, nil, nil, fmt.Errorf("starting %s: %w", argv[0], err)
	}
	wait := func() error {
		err := c.Wait()
		if ee, ok := errors.AsType[*exec.ExitError](err); ok && ee.Exited() {
			return exited(ee.ExitCode(), stderr.String())
		}
		return err
	}
	return stdout, stdin, wait, nil
}

// cappedBuffer keeps the first max bytes written to it.
type cappedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if room := b.max - b.buf.Len(); room > 0 {
		b.buf.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

func (b *cappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// ctlBridge shows one remote window over control mode. It holds what every
// session (connection) of a `host term` run shares.
type ctlBridge struct {
	host      hosts.Host
	home      string // the window's tmux session on the host
	window    string // @id
	transport ctlTransport
	socket    string
	// roReason is set when input is off for the whole run: --read-only or
	// no act scope. Then nothing is ever typed or resized.
	roReason string
	// health fetches the host's /healthz: its "write" feature is
	// serve.allow_write. nil counts as unreachable.
	health func(context.Context) (hosts.Health, error)
	// size is this terminal's size; ok is false when unknown.
	size  func() (w, h int, ok bool)
	winch <-chan os.Signal
	// viewer names the session's grouped viewer session.
	viewer func() string

	// writeConfirmed is set once /healthz answered this run, writeOn to
	// whether it listed "write". Sessions run one at a time on the run
	// goroutine.
	writeConfirmed, writeOn bool
}

// viewerName is agentctl-mobileview-ssh-<ctl8>-<8 hex>: hosts already hide
// agentctl-mobileview-* sessions, and <ctl8> (this laptop's controller ID)
// keeps other laptops' viewers apart.
func viewerName(controllerID string) string {
	var ctl []byte
	for _, c := range []byte(strings.ToLower(controllerID)) {
		if len(ctl) == 8 {
			break
		}
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
			ctl = append(ctl, c)
		}
	}
	if len(ctl) == 0 {
		ctl = []byte("00000000")
	}
	var r [4]byte
	_, _ = rand.Read(r[:])
	return tmux.MobileViewerSessionPrefix + "ssh-" + string(ctl) + "-" + hex.EncodeToString(r[:])
}

// healthResult is one /healthz check.
type healthResult struct {
	h   hosts.Health
	err error
}

// ctlExpect is a command waiting for its %begin/%end reply.
type ctlExpect struct {
	line int
	on   func(ctlmode.Block) error
}

// ctlCmd is a command and what to do with its reply (on may be nil).
type ctlCmd struct {
	cmd string
	on  func(ctlmode.Block) error
}

// ctlSession is one control-mode connection. Everything but the reader,
// writer and health goroutines runs on the loop goroutine.
type ctlSession struct {
	c      *ctlBridge
	tb     *termBridge
	viewer string

	stdout io.ReadCloser
	stdin  io.WriteCloser
	wait   func() error
	kill   context.CancelFunc
	sctx   context.Context
	stop   context.CancelFunc
	wg     sync.WaitGroup

	events     chan ctlmode.Event
	readErr    error // set before events is closed
	readerDone chan struct{}
	lines      chan string
	writeErr   chan error
	health     chan healthResult

	queue   []ctlExpect
	lineSeq int

	hello      bool
	pane       string
	sessionID  string
	exitReason string

	writable    bool
	healthKnown bool
	healthNote  string
	checking    bool

	localW, localH   int
	localOK          bool
	remoteW, remoteH int
	wantW, wantH     int // size this viewer last set (0: none)
	resized          bool

	resyncs  int  // resync lines in flight: target output is dropped
	live     bool // streaming the target's output
	snapshot bool
	snapDirt bool
	snapBusy bool

	leaving  bool
	leftDone chan struct{}
	// dead: the stream ended or a write failed, nothing more can be sent.
	dead bool
}

// session runs one connection until it drops, the window closes, or ctx
// ends (then it gives the window back its automatic size and leaves).
func (c *ctlBridge) session(ctx context.Context, keys <-chan []byte, tb *termBridge) error {
	viewer := c.viewer()
	remote, err := ctlmode.RemoteCommandSocket(c.socket, c.home, viewer, c.window)
	if err != nil {
		return &ctlSetupError{reason: "invalid target", permanent: true, err: err}
	}
	// The transport outlives ctx: on leave it still carries the size reset.
	tctx, kill := context.WithCancel(context.WithoutCancel(ctx))
	defer kill()
	stdout, stdin, wait, err := c.transport(tctx, c.host, remote)
	if err != nil {
		reason, perm := sshReason(err)
		return &ctlSetupError{reason: reason, permanent: perm, err: err}
	}
	sctx, stop := context.WithCancel(context.WithoutCancel(ctx))
	s := &ctlSession{
		c: c, tb: tb, viewer: viewer, stdout: stdout, stdin: stdin, wait: wait, kill: kill, sctx: sctx, stop: stop,
		events: make(chan ctlmode.Event, 64), readerDone: make(chan struct{}),
		lines: make(chan string, 256), writeErr: make(chan error, 1), health: make(chan healthResult, 1),
	}
	s.wg.Go(s.read)
	s.wg.Go(s.write)
	if c.roReason == "" {
		s.checkHealth()
	} else {
		s.healthKnown = true
	}
	err = s.loop(ctx, keys)
	if err != nil && !errors.Is(err, errWindowClosed) {
		s.resetSize()
	}
	waitErr := s.close()
	if se, ok := errors.AsType[*ctlSetupError](err); ok && se.err == nil && !s.hello {
		// The stream ended before tmux answered: ssh's exit says why.
		if waitErr != nil {
			se.reason, se.permanent = sshReason(waitErr)
			se.err = waitErr
		}
	}
	return err
}

// read feeds stdout to the parser. After stop it keeps reading (and drops
// everything) until EOF, so the remote side is never blocked on a write.
func (s *ctlSession) read() {
	defer close(s.readerDone)
	var p ctlmode.Parser
	buf := make([]byte, 32<<10)
	sending := true
	defer func() {
		if sending {
			close(s.events)
		}
	}()
	for {
		n, err := s.stdout.Read(buf)
		if n > 0 && sending {
			for _, ev := range p.Write(buf[:n]) {
				select {
				case s.events <- ev:
				case <-s.sctx.Done():
				}
			}
			if p.Err() != nil {
				s.readErr = fmt.Errorf("%w: dropping the connection", p.Err())
				sending = false
				close(s.events)
				s.kill()
			}
		}
		if err != nil {
			return
		}
	}
}

// write sends command lines to tmux's stdin in order.
func (s *ctlSession) write() {
	for {
		select {
		case <-s.sctx.Done():
			return
		case l := <-s.lines:
			if _, err := io.WriteString(s.stdin, l+"\n"); err != nil {
				s.writeErr <- err
				return
			}
		}
	}
}

// close ends the connection: tmux sees stdin end (and destroys the viewer
// session), the transport is killed if it does not exit in time, and every
// goroutine has ended when it returns. It returns the transport's exit.
func (s *ctlSession) close() error {
	s.stop()
	_ = s.stdin.Close()
	select {
	case <-s.readerDone:
	case <-time.After(ctlExitTimeout):
		s.kill()
		<-s.readerDone
	}
	err := s.wait()
	s.kill()
	_ = s.stdout.Close()
	s.wg.Wait()
	return err
}

// checkHealth fetches /healthz in the background (at most one at a time).
func (s *ctlSession) checkHealth() {
	if s.checking {
		return
	}
	s.checking = true
	s.wg.Go(func() {
		var r healthResult
		if s.c.health == nil {
			r.err = errors.New("no client")
		} else {
			ctx, cancel := context.WithTimeout(s.sctx, ctlHealthTimeout)
			r.h, r.err = s.c.health(ctx)
			cancel()
		}
		select {
		case s.health <- r:
		case <-s.sctx.Done():
		}
	})
}

// applyHealth sets whether this viewer may type and resize. Brendan's rule:
// /healthz without "write" (serve.allow_write off) is read-only; a serve that
// does not answer does not block typing, and the header says so.
func (s *ctlSession) applyHealth(r healthResult) {
	s.checking = false
	wasKnown, wasWritable, wasNote := s.healthKnown, s.writable, s.healthNote
	s.healthKnown = true
	c := s.c
	switch {
	case r.err != nil && !c.writeConfirmed:
		s.writable, s.healthNote = true, "serve unreachable: allow_write not confirmed"
	case r.err != nil:
		// An answer this run wins over a later blip: a serve restart must
		// not undo the host owner's allow_write off.
		s.writable = c.writeOn
		s.healthNote = "serve unreachable"
		if !c.writeOn {
			s.healthNote = "allow_write off; serve unreachable"
		}
	case slices.Contains(r.h.Features, "write"):
		c.writeConfirmed, c.writeOn = true, true
		s.writable, s.healthNote = true, ""
	default:
		c.writeConfirmed, c.writeOn = true, false
		s.writable, s.healthNote = false, "allow_write off"
	}
	if !s.hello || !wasKnown || (wasWritable == s.writable && wasNote == s.healthNote) {
		return
	}
	s.printHeader()
	if s.writable && !wasWritable {
		s.takeSize()
		return
	}
	if !s.writable && s.localOK && (s.remoteW != s.localW || s.remoteH != s.localH) {
		s.enterSnapshot()
	}
}

// loop is the session's event loop.
func (s *ctlSession) loop(ctx context.Context, keys <-chan []byte) error {
	helloTimer := time.NewTimer(ctlHelloTimeout)
	defer helloTimer.Stop()
	healthTick := time.NewTicker(ctlHealthEvery)
	defer healthTick.Stop()
	snapTick := time.NewTicker(ctlSnapshotEvery)
	defer snapTick.Stop()
	debounce := time.NewTimer(time.Hour)
	debounce.Stop()
	defer debounce.Stop()

	s.send(ctlCmd{cmd: "list-panes -t " + tmux.ShellQuote("="+s.viewer+":"+s.c.window) + " -F " + tmux.ShellQuote(ctlHelloFormat), on: s.onHello})

	done := ctx.Done()
	var leaveTimer <-chan time.Time
	for {
		select {
		case <-done:
			done = nil
			if !s.startLeave() {
				return nil
			}
			leaveTimer = time.After(ctlLeaveTimeout)
		case <-leaveTimer:
			return nil
		case <-s.leftDone:
			return nil
		case ev, ok := <-s.events:
			if !ok {
				s.dead = true
				return s.streamEnded()
			}
			if s.leaving {
				if b, isBlock := ev.(ctlmode.Block); isBlock && b.Flags == "1" {
					if err := s.onBlock(b); err != nil {
						return nil
					}
				}
				continue
			}
			if err := s.onEvent(ev); err != nil {
				return err
			}
		case err := <-s.writeErr:
			s.dead = true
			if !s.hello {
				return &ctlSetupError{reason: "connection failed"}
			}
			return fmt.Errorf("writing to the host's tmux: %w", err)
		case k, ok := <-keys:
			if !ok || s.leaving {
				keys = nil
				continue
			}
			s.onKeys(k)
		case r := <-s.health:
			s.applyHealth(r)
		case <-healthTick.C:
			if s.c.roReason == "" {
				s.checkHealth()
			}
		case _, ok := <-s.c.winch:
			if ok {
				debounce.Reset(ctlResizeDebounce)
			}
		case <-debounce.C:
			s.onLocalResize()
		case <-snapTick.C:
			if s.snapshot && s.snapDirt && !s.snapBusy {
				s.captureSnapshot()
			}
		case <-helloTimer.C:
			if !s.hello {
				return &ctlSetupError{reason: "no answer from tmux", err: fmt.Errorf("nothing within %s", ctlHelloTimeout)}
			}
		}
	}
}

// streamEnded is the reader's EOF (or a parser overrun).
func (s *ctlSession) streamEnded() error {
	if s.readErr != nil {
		return s.readErr
	}
	if !s.hello {
		return &ctlSetupError{reason: "connection closed"}
	}
	if s.exitReason != "" {
		return fmt.Errorf("the host's tmux ended the session: %s", hosts.Clean(s.exitReason))
	}
	return errors.New("the host's tmux ended the session")
}

// startLeave gives the window back its automatic size (when this viewer set
// it) and reports whether a reply is awaited.
func (s *ctlSession) startLeave() bool {
	s.leaving = true
	if !s.resized {
		return false
	}
	unset, err := ctlmode.UnsetSizeCommand(s.c.window)
	if err != nil {
		return false
	}
	s.leftDone = make(chan struct{})
	s.send(ctlCmd{cmd: unset, on: func(ctlmode.Block) error {
		close(s.leftDone)
		return nil
	}})
	return true
}

// resetSize gives the window back its automatic size when the session ends
// with an error while the connection still works (a split falling back to
// the WebSocket, a refused command): the WebSocket never resizes, so the
// window would otherwise stay at this viewer's size for good. It waits for
// the reply at most ctlLeaveTimeout.
func (s *ctlSession) resetSize() {
	if s.dead || s.leaving || !s.startLeave() {
		return
	}
	timer := time.NewTimer(ctlLeaveTimeout)
	defer timer.Stop()
	for {
		select {
		case <-s.leftDone:
			return
		case <-timer.C:
			return
		case <-s.writeErr:
			return
		case ev, ok := <-s.events:
			if !ok {
				return
			}
			if b, isBlock := ev.(ctlmode.Block); isBlock {
				_ = s.onBlock(b)
			}
		}
	}
}

// send queues commands, batched into lines, each awaiting its reply.
func (s *ctlSession) send(cmds ...ctlCmd) {
	strs := make([]string, len(cmds))
	for i, c := range cmds {
		strs[i] = c.cmd
	}
	i := 0
	for _, group := range ctlmode.Batch(strs) {
		s.lineSeq++
		for range group {
			s.queue = append(s.queue, ctlExpect{line: s.lineSeq, on: cmds[i].on})
			i++
		}
		select {
		case s.lines <- ctlmode.JoinLine(group):
		case <-s.sctx.Done():
		}
	}
}

// onEvent handles one parsed message.
func (s *ctlSession) onEvent(ev ctlmode.Event) error {
	switch e := ev.(type) {
	case ctlmode.Block:
		return s.onBlock(e)
	case ctlmode.Output:
		if !s.hello || e.Pane != s.pane {
			return nil
		}
		if s.snapshot {
			s.snapDirt = true
			return nil
		}
		if s.live && s.resyncs == 0 {
			s.tb.write(e.Data)
		}
	case ctlmode.Pause:
		if !s.hello || e.Pane != s.pane || s.resyncs > 0 {
			return nil
		}
		if s.snapshot {
			s.send(ctlCmd{cmd: "refresh-client -A " + tmux.ShellQuote(s.pane+":continue")})
			s.snapDirt = true
			return nil
		}
		s.resync()
	case ctlmode.LayoutChange:
		if s.hello && e.Window == s.c.window {
			return s.onLayout(e)
		}
	case ctlmode.WindowClose:
		if e.Window == s.c.window {
			return errWindowClosed
		}
	case ctlmode.UnlinkedWindowClose:
		if e.Window == s.c.window {
			return errWindowClosed
		}
	case ctlmode.SessionWindowChanged:
		if s.hello && e.Session == s.sessionID && e.Window != s.c.window {
			s.checkWindow()
		}
	case ctlmode.WindowAdd:
		if s.hello && e.Window != s.c.window && hosts.ValidWindowID(e.Window) {
			s.send(ctlCmd{cmd: "list-panes -t " + e.Window + " -F '#{pane_id}'", on: s.pauseOthers})
		}
	case ctlmode.Exit:
		s.exitReason = e.Reason
	}
	return nil
}

// onBlock routes a command reply to the command that asked for it. Replies
// to the commands on the remote command line (flags 0) are not ours. After
// an %error tmux skips the rest of that line, so their replies never come.
func (s *ctlSession) onBlock(b ctlmode.Block) error {
	if b.Flags != "1" || len(s.queue) == 0 {
		return nil
	}
	e := s.queue[0]
	s.queue = s.queue[1:]
	if b.Error {
		for len(s.queue) > 0 && s.queue[0].line == e.line {
			s.queue = s.queue[1:]
		}
	}
	if e.on == nil {
		return nil
	}
	return e.on(b)
}

// onHello checks the window and starts showing it.
func (s *ctlSession) onHello(b ctlmode.Block) error {
	if b.Error {
		if strings.Contains(b.Text(), "can't find") {
			return errWindowClosed
		}
		return &ctlSetupError{reason: "tmux refused", err: errors.New(hosts.Clean(b.Text()))}
	}
	f := strings.Fields(firstLine(b.Lines))
	if len(f) != 7 || f[0] != ctlHelloMark {
		return &ctlSetupError{reason: "unexpected answer", err: fmt.Errorf("%q", hosts.Clean(b.Text()))}
	}
	ver := hosts.Clean(f[1])
	if major, minor, ok := hosts.ParseTmuxVersion(ver); ok && (major < hosts.MinTmuxMajor || major == hosts.MinTmuxMajor && minor < hosts.MinTmuxMinor) {
		return &ctlSetupError{reason: "tmux " + ver + " too old", permanent: true}
	}
	if n, err := strconv.Atoi(f[2]); err != nil || n != 1 {
		return &ctlSetupError{reason: "window has " + hosts.Clean(f[2]) + " panes", permanent: true}
	}
	if _, err := ctlmode.EncodeKeysTo(f[3], nil); err != nil {
		return &ctlSetupError{reason: "unexpected answer", err: err}
	}
	w, err1 := strconv.Atoi(f[5])
	h, err2 := strconv.Atoi(f[6])
	if err1 != nil || err2 != nil {
		return &ctlSetupError{reason: "unexpected answer", err: fmt.Errorf("size %q", hosts.Clean(f[5]+"x"+f[6]))}
	}
	s.hello = true
	s.pane, s.sessionID, s.remoteW, s.remoteH = f[3], f[4], w, h
	s.tb.clearStatus()
	if !s.healthKnown {
		// The header and the first resize need to know whether this
		// viewer may type: wait for /healthz (bounded by its timeout).
		select {
		case r := <-s.health:
			s.applyHealth(r)
		case <-s.sctx.Done():
		}
	}
	s.send(ctlCmd{cmd: "list-panes -s -F '#{pane_id}'", on: s.pauseOthers})
	s.localW, s.localH, s.localOK = s.localSize()
	switch {
	case s.writable && s.localOK:
		s.resize()
	case !s.writable && s.localOK && (w != s.localW || h != s.localH):
		s.printHeader()
		s.enterSnapshot()
		return nil
	}
	s.printHeader()
	s.resync()
	return nil
}

func firstLine(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return lines[0]
}

func (s *ctlSession) localSize() (int, int, bool) {
	if s.c.size == nil {
		return 0, 0, false
	}
	w, h, ok := s.c.size()
	if !ok || w < 1 || h < 1 || w > 10000 || h > 10000 {
		return 0, 0, false
	}
	return w, h, true
}

// pauseOthers pauses every listed pane but the target. Their output is
// never shown, and a paused pane keeps being read for other clients (never
// "off": with ours the only client, tmux would stop reading that agent).
func (s *ctlSession) pauseOthers(b ctlmode.Block) error {
	if b.Error {
		return nil
	}
	var cmds []ctlCmd
	for _, l := range b.Lines {
		p := strings.TrimSpace(l)
		if p == s.pane {
			continue
		}
		if _, err := ctlmode.EncodeKeysTo(p, nil); err != nil {
			continue
		}
		cmds = append(cmds, ctlCmd{cmd: "refresh-client -A " + tmux.ShellQuote(p+":pause")})
	}
	if len(cmds) > 0 {
		s.send(cmds...)
	}
	return nil
}

// resize sets the viewed window to this terminal's size. Read-only viewers
// never call it. (A viewer that turned read-only after resizing still sends
// the set-option -u on leave: it hands back the size this viewer set.)
func (s *ctlSession) resize() {
	if !s.writable || !s.localOK {
		return
	}
	cmd, err := ctlmode.ResizeCommand(s.c.window, s.localW, s.localH)
	if err != nil {
		return
	}
	s.wantW, s.wantH, s.resized = s.localW, s.localH, true
	s.send(ctlCmd{cmd: cmd})
}

// resync repaints the pane: pause it, capture it with its modes, continue.
// Target output from now until the continue's reply is dropped; the capture
// already holds it, and output after the continue is new.
func (s *ctlSession) resync() {
	line, err := ctlmode.ResyncCommand(s.pane)
	if err != nil {
		return
	}
	parts := strings.Split(line, " ; ")
	if len(parts) != 4 {
		return
	}
	s.resyncs++
	var capture []byte
	failed := func(b ctlmode.Block) error {
		s.resyncs--
		// tmux skipped the rest of the line, the continue too: a pane
		// left paused would freeze the view.
		s.send(ctlCmd{cmd: "refresh-client -A " + tmux.ShellQuote(s.pane+":continue")})
		s.checkWindow()
		return nil
	}
	s.send(
		ctlCmd{cmd: parts[0], on: func(b ctlmode.Block) error {
			if b.Error {
				return failed(b)
			}
			return nil
		}},
		ctlCmd{cmd: parts[1], on: func(b ctlmode.Block) error {
			if b.Error {
				return failed(b)
			}
			capture = []byte(b.Text())
			return nil
		}},
		ctlCmd{cmd: parts[2], on: func(b ctlmode.Block) error {
			if b.Error {
				return failed(b)
			}
			st, err := ctlmode.ParseState(firstLine(b.Lines))
			if err != nil {
				return nil
			}
			if !s.snapshot && !s.leaving {
				s.tb.write(ctlmode.Replay(capture, st))
			}
			return nil
		}},
		ctlCmd{cmd: parts[3], on: func(b ctlmode.Block) error {
			s.resyncs--
			s.live = !s.snapshot
			return nil
		}},
	)
}

// checkWindow asks whether the viewed window still exists; an error reply
// ends the run with "window closed".
func (s *ctlSession) checkWindow() {
	s.send(ctlCmd{cmd: "list-panes -t " + s.c.window + " -F '#{pane_id}'", on: func(b ctlmode.Block) error {
		if b.Error {
			return errWindowClosed
		}
		return nil
	}})
}

// onLayout follows the viewed window's layout: a split falls back to the
// WebSocket, a size this viewer did not set (another viewer) or that does
// not fit a read-only viewer shows a snapshot instead of the stream.
func (s *ctlSession) onLayout(e ctlmode.LayoutChange) error {
	if ctlmode.IsSplitLayout(e.Layout) {
		return &ctlSetupError{reason: "window split", permanent: true}
	}
	w, h, ok := ctlmode.LayoutSize(e.Layout)
	if !ok {
		return nil
	}
	s.remoteW, s.remoteH = w, h
	switch {
	case s.writable && s.resized:
		// A layout of an earlier own resize can land after a newer one was
		// sent (ssh round trip over the debounce) and reads as another
		// viewer's: once the window is back at the size wanted, stream
		// again. That is also right when another viewer resizes back.
		switch {
		case (w != s.wantW || h != s.wantH) && !s.snapshot:
			s.enterSnapshot()
		case w == s.wantW && h == s.wantH && s.snapshot:
			s.leaveSnapshot()
		}
	case !s.writable && s.localOK:
		if w != s.localW || h != s.localH {
			if !s.snapshot {
				s.enterSnapshot()
			}
		} else if s.snapshot {
			s.leaveSnapshot()
		}
	}
	if s.snapshot {
		s.snapDirt = true
	}
	return nil
}

// onLocalResize follows this terminal's size (debounced SIGWINCH).
func (s *ctlSession) onLocalResize() {
	w, h, ok := s.localSize()
	if !ok || (w == s.localW && h == s.localH && s.localOK) {
		return
	}
	s.localW, s.localH, s.localOK = w, h, true
	if !s.hello {
		return
	}
	switch {
	case s.writable && !s.snapshot:
		s.resize()
		s.resync()
	case s.writable:
		s.snapDirt = true
	case s.remoteW == w && s.remoteH == h:
		if s.snapshot {
			s.leaveSnapshot()
		} else {
			s.resync()
		}
	default:
		if !s.snapshot {
			s.enterSnapshot()
		} else {
			s.snapDirt = true
		}
	}
}

// onKeys types k into the pane. In snapshot mode the first key takes the
// window back to this terminal's size first.
func (s *ctlSession) onKeys(k []byte) {
	if !s.hello || !s.writable {
		return
	}
	if s.snapshot {
		s.takeSize()
	}
	cmds, err := ctlmode.EncodeKeysTo(s.pane, k)
	if err != nil {
		return
	}
	out := make([]ctlCmd, len(cmds))
	for i, c := range cmds {
		out[i] = ctlCmd{cmd: c}
	}
	s.send(out...)
}

// takeSize resizes the window to this terminal and streams again.
func (s *ctlSession) takeSize() {
	s.snapshot = false
	s.resize()
	s.resync()
}

func (s *ctlSession) enterSnapshot() {
	s.snapshot, s.live, s.snapDirt = true, false, true
	if !s.snapBusy {
		s.captureSnapshot()
	}
}

func (s *ctlSession) leaveSnapshot() {
	s.snapshot = false
	s.resync()
}

// captureSnapshot fetches the pane as plain text for snapshot mode.
func (s *ctlSession) captureSnapshot() {
	s.snapBusy, s.snapDirt = true, false
	s.send(ctlCmd{cmd: "capture-pane -p -t " + tmux.ShellQuote(s.pane), on: func(b ctlmode.Block) error {
		s.snapBusy = false
		if b.Error || !s.snapshot || s.leaving {
			return nil
		}
		s.tb.write(snapshotFrame(b.Lines, s.localW, s.localH, s.snapshotStatus()))
		return nil
	}})
}

func (s *ctlSession) snapshotStatus() string {
	if s.writable {
		return fmt.Sprintf("remote is %dx%d (another viewer) · type to take it", s.remoteW, s.remoteH)
	}
	return fmt.Sprintf("remote is %dx%d, this terminal %dx%d · read-only", s.remoteW, s.remoteH, s.localW, s.localH)
}

// snapshotFrame draws a plain capture clipped to w x (h-1) with a status line
// on the last row.
func snapshotFrame(rows []string, w, h int, status string) []byte {
	if w < 1 || h < 1 {
		w, h = 80, 24
	}
	var b bytes.Buffer
	b.WriteString("\x1b[0m\x1b[r\x1b[?25l\x1b[H\x1b[2J")
	for i, row := range rows {
		if i >= h-1 {
			break
		}
		fmt.Fprintf(&b, "\x1b[%d;1H%s", i+1, clipRunes(strings.TrimRight(row, " \r"), w))
	}
	fmt.Fprintf(&b, "\x1b[%d;1H\x1b[7m%s\x1b[0m", h, clipRunes(status, w))
	return b.Bytes()
}

// clipRunes cuts s to at most n runes.
func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	i := 0
	for j := range s {
		if i == n {
			return s[:j]
		}
		i++
	}
	return s
}

// printHeader prints the one-line banner (once per session, and again when
// whether this viewer may type changes).
func (s *ctlSession) printHeader() {
	w, h := s.remoteW, s.remoteH
	if s.writable && s.localOK && !s.snapshot {
		w, h = s.localW, s.localH
	}
	var notes []string
	if s.c.roReason != "" {
		notes = append(notes, s.c.roReason)
	}
	if s.healthNote != "" {
		notes = append(notes, s.healthNote)
	}
	s.tb.write([]byte(termHeader(s.tb.label, "ssh", w, h, !s.writable, notes)))
}
