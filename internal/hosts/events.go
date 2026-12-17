package hosts

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Synthesized event types, next to the host's own SSE event names (fleet,
// window, gone, approval, artifact, ...).
const (
	// EventConnected: the stream is open (sent on every (re)connect).
	EventConnected = "connected"
	// EventDisconnected: the stream ended; Err says why. Events reconnects
	// after a backoff.
	EventDisconnected = "disconnected"
	// EventPing: the host's keepalive comment arrived.
	EventPing = "ping"
)

// maxEventBytes bounds one SSE line (a fleet snapshot can be large).
const maxEventBytes = 8 << 20

// Event is one item of Client.Events.
type Event struct {
	// Type is the SSE event name, or one of the synthesized Event* types.
	Type string
	// Data is the event's JSON payload (nil for synthesized events).
	Data json.RawMessage
	// Err is set on EventDisconnected.
	Err error
}

// eventsPath is the stream Events opens: only the host's own windows, so a
// host that is itself a controller never relays a third machine's.
const eventsPath = "/v1/events?local=1"

// Events streams the host's GET /v1/events (its own windows only) until ctx
// ends, reconnecting
// after a failure with a backoff that doubles from 1s to 30s and resets once
// a stream opens. A stream that goes quiet for longer than the idle timeout
// (several keepalive intervals) is dropped and reopened. The channel is
// closed when ctx ends.
func (c *Client) Events(ctx context.Context) <-chan Event {
	ch := make(chan Event, 16)
	go func() {
		defer close(ch)
		backoff := c.minBackoff
		for {
			err := c.streamOnce(ctx, ch, func() { backoff = c.minBackoff })
			if ctx.Err() != nil {
				return
			}
			if !send(ctx, ch, Event{Type: EventDisconnected, Err: err}) {
				return
			}
			t := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
			backoff = nextBackoff(backoff, c.maxBackoff)
		}
	}()
	return ch
}

// nextBackoff doubles d, capped at limit.
func nextBackoff(d, limit time.Duration) time.Duration {
	return min(2*d, limit)
}

// send delivers ev unless ctx ends first.
func send(ctx context.Context, ch chan<- Event, ev Event) bool {
	select {
	case ch <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

// errStreamIdle ends a stream that sent nothing for the idle timeout.
var errStreamIdle = errors.New("event stream idle")

// streamOnce opens one event stream and relays it until it ends. connected
// runs once the host accepted the stream.
func (c *Client) streamOnce(ctx context.Context, ch chan<- Event, connected func()) error {
	sctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	req, err := c.newRequest(sctx, http.MethodGet, eventsPath, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := c.stream.Do(req)
	if err != nil {
		if cause := context.Cause(sctx); errors.Is(cause, errStreamIdle) {
			return cause
		}
		return fmt.Errorf("opening the event stream: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return readAPIError(resp)
	}
	connected()
	if !send(ctx, ch, Event{Type: EventConnected}) {
		return ctx.Err()
	}

	idle := time.AfterFunc(c.idleTimeout, func() { cancel(errStreamIdle) })
	defer idle.Stop()

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64<<10), maxEventBytes)
	var typ string
	var data strings.Builder
	for sc.Scan() {
		idle.Reset(c.idleTimeout)
		line := sc.Text()
		switch {
		case line == "":
			if data.Len() == 0 {
				typ = ""
				continue
			}
			if typ == "" {
				typ = "message"
			}
			ev := Event{Type: typ, Data: json.RawMessage(data.String())}
			typ = ""
			data.Reset()
			if !send(ctx, ch, ev) {
				return ctx.Err()
			}
		case strings.HasPrefix(line, ":"):
			if strings.TrimSpace(line[1:]) == "ping" {
				if !send(ctx, ch, Event{Type: EventPing}) {
					return ctx.Err()
				}
			}
		default:
			field, value, _ := strings.Cut(line, ":")
			value = strings.TrimPrefix(value, " ")
			switch field {
			case "event":
				typ = value
			case "data":
				if data.Len() > 0 {
					data.WriteByte('\n')
				}
				data.WriteString(value)
			}
		}
	}
	if cause := context.Cause(sctx); errors.Is(cause, errStreamIdle) {
		return cause
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("reading the event stream: %w", err)
	}
	return errors.New("the host closed the event stream")
}
