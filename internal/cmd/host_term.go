package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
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

// HostTermOptions are `agentctl host term`'s arguments.
type HostTermOptions struct {
	// Ref is <host>:<window>: @12, 12, a handle or an agent name.
	Ref      string
	ReadOnly bool
	In       *os.File
	Out      io.Writer
}

// RunHostTerm shows a remote window live: it dials the host's terminal
// WebSocket and pipes the frames to this terminal and this terminal's keys
// back. It never resizes the remote window: the remote size is printed in a
// one-line header and the window is shown at that size. Input is dropped when
// --read-only is given, the credential lacks the act scope, or the host says
// the terminal is read-only. A dropped connection is redialled with backoff.
func RunHostTerm(ctx context.Context, o HostTermOptions) error {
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
		readOnly: o.ReadOnly || c.Host().Can(hosts.ActionInput) != nil,
		dial: func(ctx context.Context) (*websocket.Conn, error) {
			return c.DialTerminal(ctx, g.Session, r.WindowID)
		},
		min: hostTermBackoff[0], max: hostTermBackoff[1],
	}
	return b.run(ctx, in)
}

// termBridge pipes one remote window to a local terminal.
type termBridge struct {
	out   io.Writer
	label string
	// readOnly drops local input; the host's own read_only flag adds to it.
	readOnly bool
	dial     func(context.Context) (*websocket.Conn, error)
	min, max time.Duration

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
	mode := "live"
	if b.readOnly || m.ReadOnly {
		mode = "read-only"
	}
	b.write([]byte(fmt.Sprintf("\r\n[%s %dx%d %s, ctrl-] to leave]\r\n", hosts.Clean(b.label), m.Cols, m.Rows, mode)))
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

// session is one connection's lifetime.
func (b *termBridge) session(ctx context.Context, keys <-chan []byte) error {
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
