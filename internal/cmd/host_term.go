package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/term"

	"github.com/blsmth/agentctl/internal/hosts"
)

// Seams for tests.
var (
	// hostClientFn is the API client for a paired host.
	hostClientFn = func(name string) (*hosts.Client, error) {
		store, err := hosts.DefaultStore()
		if err != nil {
			return nil, err
		}
		h, err := store.Load(name)
		if err != nil {
			return nil, err
		}
		return hosts.NewClient(h)
	}
	// hostTermBackoff is the reconnect delay schedule's start and limit.
	hostTermBackoff = [2]time.Duration{time.Second, 30 * time.Second}
)

// termLeaveKey (Ctrl-]) ends `host term`, as in telnet: every other key,
// Ctrl-C included, goes to the remote agent.
const termLeaveKey = 0x1d

// Transports of `host term`.
const (
	// TransportAuto is control mode over ssh when the host record has an
	// ssh target, else (or when ssh fails) the WebSocket.
	TransportAuto = "auto"
	TransportSSH  = "ssh"
	TransportWS   = "ws"
)

// HostTermOptions are `agentctl host term`'s arguments.
type HostTermOptions struct {
	// Ref is <host>:<window>: @12, 12, a handle or an agent name.
	Ref      string
	ReadOnly bool
	// Transport is TransportAuto (""), TransportSSH or TransportWS.
	Transport string
	In        *os.File
	Out       io.Writer
}

// RunHostTerm shows a remote window live. With an ssh target on the host
// record (and --transport auto or ssh) it drives the host's tmux in control
// mode over ssh: the remote window follows this terminal's size, unless this
// viewer is read-only. Otherwise, or when ssh fails, it dials the host's
// terminal WebSocket, which never resizes the remote window: the remote size
// is printed in a one-line header and the window is shown at that size.
// Input is dropped when --read-only is given, the credential lacks the act
// scope, or the host says the terminal is read-only (over ssh: its /healthz
// says serve.allow_write is off). A dropped connection is redialled with
// backoff.
func RunHostTerm(ctx context.Context, o HostTermOptions) error {
	transport := o.Transport
	if transport == "" {
		transport = TransportAuto
	}
	if transport != TransportAuto && transport != TransportSSH && transport != TransportWS {
		return fmt.Errorf("unknown transport %q: use auto, ssh or ws", o.Transport)
	}
	host, ref, ok := parseHostRef(o.Ref)
	if !ok {
		return fmt.Errorf("%q is not a window on a paired host: use <host>:<window>, e.g. homelab:@12 (agentctl host list)", o.Ref)
	}
	g, r, err := resolveRemote(host, ref)
	if err != nil {
		return err
	}
	c, err := hostClientFn(host)
	if err != nil {
		return err
	}
	h := c.Host()
	if transport == TransportSSH && h.SSH == "" {
		return fmt.Errorf("%s has no ssh target: set one with agentctl host set %s --ssh <user@host>, or use --transport ws", host, host)
	}
	in := o.In
	if in == nil {
		in = os.Stdin
	}
	if term.IsTerminal(int(in.Fd())) {
		old, err := term.MakeRaw(int(in.Fd()))
		if err == nil {
			defer func() { _ = term.Restore(int(in.Fd()), old) }()
		}
	}
	label := host + ":" + r.WindowID
	b := &termBridge{
		out:      o.Out,
		label:    label,
		readOnly: o.ReadOnly || h.Can(hosts.ActionInput) != nil,
		dial: func(ctx context.Context) (*websocket.Conn, error) {
			return c.DialTerminal(ctx, g.Session, r.WindowID)
		},
		min: hostTermBackoff[0], max: hostTermBackoff[1],
		transport: transport,
	}
	if transport != TransportWS && h.SSH != "" {
		roReason := ""
		switch {
		case o.ReadOnly:
			roReason = "--read-only"
		case h.Can(hosts.ActionInput) != nil:
			roReason = "no act scope"
		}
		winch := make(chan os.Signal, 1)
		signal.Notify(winch, syscall.SIGWINCH)
		defer signal.Stop(winch)
		b.ctl = &ctlBridge{
			host: h, home: g.Session, window: r.WindowID,
			transport: ctlTransportFn, socket: ctlTmuxSocket,
			roReason: roReason,
			health:   c.Healthz,
			size:     termSize(o.Out, in),
			winch:    winch,
			viewer:   func() string { return viewerName(h.ControllerID) },
		}
	}
	return b.run(ctx, in)
}

// termSize reads the size of whichever of out and in is a terminal.
func termSize(out io.Writer, in *os.File) func() (int, int, bool) {
	return func() (int, int, bool) {
		for _, f := range []any{out, in} {
			if f, ok := f.(*os.File); ok && f != nil && term.IsTerminal(int(f.Fd())) {
				if w, h, err := term.GetSize(int(f.Fd())); err == nil {
					return w, h, true
				}
			}
		}
		return 0, 0, false
	}
}

// termHeader is the one-line banner: the window, the live transport, the
// size it is shown at and whether keys go through, with the reasons.
func termHeader(label, via string, cols, rows int, readOnly bool, notes []string) string {
	mode := "live"
	if readOnly {
		mode = "read-only"
	}
	if len(notes) > 0 {
		mode += " (" + strings.Join(notes, "; ") + ")"
	}
	return fmt.Sprintf("\r\n[%s %s %dx%d %s, ctrl-] to leave]\r\n", hosts.Clean(label), via, cols, rows, mode)
}

// termBridge pipes one remote window to a local terminal.
type termBridge struct {
	out   io.Writer
	label string
	// readOnly drops local input; the host's own read_only flag adds to it.
	readOnly bool
	dial     func(context.Context) (*websocket.Conn, error)
	min, max time.Duration
	// transport is TransportAuto, TransportSSH or TransportWS; "" is auto.
	transport string
	// ctl is the control-mode path (nil: the host has no ssh target, or
	// --transport ws).
	ctl *ctlBridge
	// sshOff is why ssh failed for good this run (the run goroutine only):
	// later sessions go straight to the WebSocket.
	sshOff string
	// wsNote is why the WebSocket is used although ssh is configured.
	wsNote string

	// statusUp is set while the connection status lines are on screen (the run
	// goroutine only).
	statusUp bool
	outMu    sync.Mutex
	hostRO   atomic.Bool
}

// sizeMsg is the host's {type:"size"} control message.
type sizeMsg struct {
	Type     string `json:"type"`
	Cols     int    `json:"cols"`
	Rows     int    `json:"rows"`
	ReadOnly bool   `json:"read_only"`
}

func (b *termBridge) write(p []byte) {
	b.outMu.Lock()
	defer b.outMu.Unlock()
	_, _ = b.out.Write(p)
}

// header prints the one-line banner naming the window and its remote size.
func (b *termBridge) header(m sizeMsg) {
	var notes []string
	if b.wsNote != "" {
		notes = append(notes, b.wsNote)
	}
	b.write([]byte(termHeader(b.label, "ws", m.Cols, m.Rows, b.readOnly || m.ReadOnly, notes)))
}

// run keeps a connection up until ctx ends, the local input ends or the
// user leaves, or the host refuses for good.
func (b *termBridge) run(ctx context.Context, in io.Reader) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	keys := make(chan []byte, 8)
	var inputDone atomic.Bool
	go func() {
		defer inputDone.Store(true)
		defer close(keys)
		buf := make([]byte, 4096)
		for {
			n, err := in.Read(buf)
			if n > 0 {
				k := append([]byte(nil), buf[:n]...)
				if i := bytes.IndexByte(k, termLeaveKey); i >= 0 {
					cancel()
					return
				}
				select {
				case keys <- k:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				cancel()
				return
			}
		}
	}()

	delay := b.min
	attempt := 0
	b.status("connecting to "+hosts.Clean(b.label)+"…", "")
	for {
		started := time.Now()
		err := b.session(ctx, keys)
		if ctx.Err() != nil {
			return nil
		}
		if fatalTermError(err) {
			return err
		}
		if time.Since(started) > 10*time.Second {
			delay = b.min
		}
		attempt++
		b.status(fmt.Sprintf("%s unreachable · retrying in %s (attempt %d)", hosts.Clean(b.label), delay, attempt), cutRunes(hosts.Clean(errText(err)), termStatusWidth))
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
		delay = min(delay*2, b.max)
	}
}

func errText(err error) string {
	if err == nil {
		return "closed"
	}
	return err.Error()
}

// fatalTermError reports a refusal retrying cannot fix.
func fatalTermError(err error) bool {
	if errors.Is(err, errWindowClosed) {
		return true
	}
	if se, ok := errors.AsType[*ctlSetupError](err); ok && se.fatal {
		return true
	}
	if hosts.IsAuthError(err) {
		return true
	}
	if _, ok := errors.AsType[*hosts.DisabledError](err); ok {
		return true
	}
	if e, ok := errors.AsType[*hosts.APIError](err); ok && e.Status == 404 {
		return true
	}
	var ce websocket.CloseError
	if errors.As(err, &ce) && (ce.Reason == "window closed" || ce.Code == websocket.StatusPolicyViolation) {
		return true
	}
	return false
}

// session is one connection's lifetime: control mode over ssh when it is
// configured and has not failed for good, else (and, with auto, when it
// cannot start) the WebSocket in the same attempt.
func (b *termBridge) session(ctx context.Context, keys <-chan []byte) error {
	if b.ctl == nil {
		return b.wsSession(ctx, keys)
	}
	forced := b.transport == TransportSSH
	if b.sshOff == "" {
		for len(keys) > 0 {
			<-keys // typed while disconnected: not for this connection
		}
		err := b.ctl.session(ctx, keys, b)
		se, ok := errors.AsType[*ctlSetupError](err)
		if !ok || ctx.Err() != nil {
			return err
		}
		if se.permanent {
			b.sshOff = se.reason
		}
		if forced {
			se.fatal = se.permanent
			return se
		}
		b.wsNote = "ssh: " + se.reason
		if err := b.wsSession(ctx, keys); err != nil {
			return fmt.Errorf("%v; websocket: %w", se, err)
		}
		return nil
	}
	if forced {
		return &ctlSetupError{reason: b.sshOff, permanent: true, fatal: true}
	}
	b.wsNote = "ssh: " + b.sshOff
	return b.wsSession(ctx, keys)
}

// wsSession is one WebSocket connection's lifetime.
func (b *termBridge) wsSession(ctx context.Context, keys <-chan []byte) error {
	conn, err := b.dial(ctx)
	if err != nil {
		return err
	}
	b.clearStatus()
	for len(keys) > 0 {
		<-keys // typed while disconnected: not for this connection
	}
	conn.SetReadLimit(4 << 20)
	defer func() { _ = conn.CloseNow() }()
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()

	sendErr := make(chan error, 1)
	go func() {
		for {
			select {
			case <-cctx.Done():
				return
			case k, ok := <-keys:
				if !ok {
					return
				}
				if b.readOnly || b.hostRO.Load() {
					continue
				}
				if err := conn.Write(cctx, websocket.MessageBinary, k); err != nil {
					sendErr <- err
					return
				}
			}
		}
	}()

	for {
		typ, data, err := conn.Read(cctx)
		if err != nil {
			select {
			case e := <-sendErr:
				return e
			default:
			}
			return err
		}
		if typ == websocket.MessageBinary {
			b.write(data)
			continue
		}
		var m sizeMsg
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		switch m.Type {
		case "size":
			b.hostRO.Store(m.ReadOnly)
			b.header(m)
		case "ping":
			_ = conn.Write(cctx, websocket.MessageText, []byte(`{"type":"ping"}`))
		}
	}
}

// termStatusWidth cuts the error line of the connection status.
const termStatusWidth = 100

// status shows the connection status as two lines redrawn in place, so
// retries never stack up: l2 is the error under the status line. The cursor
// rests at the start of the first line.
func (b *termBridge) status(l1, l2 string) {
	var sb strings.Builder
	if !b.statusUp {
		sb.WriteString("\r\n")
	}
	sb.WriteString("\r\x1b[K" + l1 + "\r\n\x1b[K" + l2 + "\x1b[A\r")
	b.statusUp = true
	b.write([]byte(sb.String()))
}

// clearStatus erases the connection status once connected.
func (b *termBridge) clearStatus() {
	if !b.statusUp {
		return
	}
	b.statusUp = false
	b.write([]byte("\r\x1b[K\x1b[B\r\x1b[K\x1b[A\r"))
}
