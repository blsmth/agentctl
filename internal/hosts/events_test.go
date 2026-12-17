package hosts

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestNextBackoff(t *testing.T) {
	limit := 30 * time.Second
	d := time.Second
	var got []time.Duration
	for range 7 {
		got = append(got, d)
		d = nextBackoff(d, limit)
	}
	want := []time.Duration{1, 2, 4, 8, 16, 30, 30}
	for i := range want {
		if got[i] != want[i]*time.Second {
			t.Fatalf("backoff sequence = %v", got)
		}
	}
}

// recv waits for the next event, failing after a deadline.
func recv(t *testing.T, ch <-chan Event) Event {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("event channel closed")
		}
		return ev
	case <-time.After(10 * time.Second):
		t.Fatal("no event within 10s")
	}
	return Event{}
}

// TestEventsStreamAndReconnect runs Events against a real TLS server that
// closes the first stream after one event and serves a second one.
func TestEventsStreamAndReconnect(t *testing.T) {
	ca := newTestCA(t)
	var conns atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/events", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("local") != "1" {
			// A controller asks for the host's own windows only.
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		n := conns.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if n == 1 {
			fmt.Fprint(w, "event: fleet\ndata: {\"groups\":[]}\n\n: ping\n\n")
			return // the host drops the stream
		}
		fmt.Fprint(w, "event: approval\ndata: {\"id\":\"a1\",\ndata: \"x\":1}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	srv := newHostServer(t, ca, mux)
	c, err := NewClient(Host{Name: "homelab", URL: srv.URL, CAPEM: encodeCAPEM(ca.Cert.Raw), Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	c.minBackoff = 10 * time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	ch := c.Events(ctx)

	if ev := recv(t, ch); ev.Type != EventConnected {
		t.Fatalf("first event = %+v", ev)
	}
	if ev := recv(t, ch); ev.Type != "fleet" || string(ev.Data) != `{"groups":[]}` {
		t.Fatalf("fleet event = %+v", ev)
	}
	if ev := recv(t, ch); ev.Type != EventPing {
		t.Fatalf("ping event = %+v", ev)
	}
	if ev := recv(t, ch); ev.Type != EventDisconnected || ev.Err == nil {
		t.Fatalf("disconnect event = %+v", ev)
	}
	if ev := recv(t, ch); ev.Type != EventConnected {
		t.Fatalf("reconnect event = %+v", ev)
	}
	if ev := recv(t, ch); ev.Type != "approval" || string(ev.Data) != "{\"id\":\"a1\",\n\"x\":1}" {
		t.Fatalf("multi-line data event = %+v", ev)
	}
	cancel()
	for range ch { //nolint:revive // drain until Events closes the channel
	}
}

// fakeRT answers each round trip with the next scripted response.
type fakeRT struct {
	mu    sync.Mutex
	calls []time.Time
	// respond returns the response for call n (0-based).
	respond func(n int, r *http.Request) (*http.Response, error)
}

func (f *fakeRT) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	n := len(f.calls)
	f.calls = append(f.calls, time.Now())
	f.mu.Unlock()
	return f.respond(n, r)
}

// TestEventsBackoff checks the reconnect schedule with a fake clock:
// failures back off 1s, 2s, 4s, ... up to 30s, and a stream that opened
// resets the backoff to 1s.
func TestEventsBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rt := &fakeRT{respond: func(n int, r *http.Request) (*http.Response, error) {
			if n == 7 {
				// One stream opens and ends at once.
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
			}
			return nil, errors.New("connection refused")
		}}
		c, err := NewClient(Host{Name: "homelab", URL: "https://homelab.local:8443", Token: "tok"})
		if err != nil {
			t.Fatal(err)
		}
		c.stream = &http.Client{Transport: rt}
		ctx, cancel := context.WithCancel(t.Context())
		ch := c.Events(ctx)
		disconnects := 0
		for disconnects < 10 {
			if ev := <-ch; ev.Type == EventDisconnected {
				disconnects++
			}
		}
		cancel()
		for range ch { //nolint:revive // drain
		}
		rt.mu.Lock()
		defer rt.mu.Unlock()
		var gaps []time.Duration
		for i := 1; i < len(rt.calls); i++ {
			gaps = append(gaps, rt.calls[i].Sub(rt.calls[i-1]))
		}
		want := []time.Duration{1, 2, 4, 8, 16, 30, 30, 1, 2}
		if len(gaps) < len(want) {
			t.Fatalf("gaps = %v", gaps)
		}
		for i, w := range want {
			if gaps[i] != w*time.Second {
				t.Fatalf("gaps = %v, want %v (seconds)", gaps, want)
			}
		}
	})
}

// TestEventsIdleTimeout: a stream that sends nothing for the idle timeout
// is dropped and reopened.
func TestEventsIdleTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rt := &fakeRT{respond: func(_ int, r *http.Request) (*http.Response, error) {
			pr, pw := io.Pipe()
			go func() {
				<-r.Context().Done()
				_ = pw.CloseWithError(r.Context().Err())
			}()
			return &http.Response{StatusCode: http.StatusOK, Body: pr, Request: r}, nil
		}}
		c, err := NewClient(Host{Name: "homelab", URL: "https://homelab.local:8443", Token: "tok"})
		if err != nil {
			t.Fatal(err)
		}
		c.stream = &http.Client{Transport: rt}
		ctx, cancel := context.WithCancel(t.Context())
		ch := c.Events(ctx)
		start := time.Now()
		if ev := <-ch; ev.Type != EventConnected {
			t.Fatalf("event = %+v", ev)
		}
		ev := <-ch
		if ev.Type != EventDisconnected || !errors.Is(ev.Err, errStreamIdle) {
			t.Fatalf("event = %+v, want an idle disconnect", ev)
		}
		if d := time.Since(start); d != c.idleTimeout {
			t.Errorf("idle disconnect after %v, want %v", d, c.idleTimeout)
		}
		cancel()
		for range ch { //nolint:revive // drain
		}
	})
}

// TestEventsUnauthorized: a refused stream is reported with the host's
// error and retried.
func TestEventsUnauthorized(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rt := &fakeRT{respond: func(_ int, r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusUnauthorized,
				Body:       io.NopCloser(strings.NewReader(`{"error":"device not paired","code":"unauthorized"}`)),
				Request:    r,
			}, nil
		}}
		c, err := NewClient(Host{Name: "homelab", URL: "https://homelab.local:8443", Token: "tok"})
		if err != nil {
			t.Fatal(err)
		}
		c.stream = &http.Client{Transport: rt}
		ctx, cancel := context.WithCancel(t.Context())
		ch := c.Events(ctx)
		ev := <-ch
		apiErr, ok := errors.AsType[*APIError](ev.Err)
		if ev.Type != EventDisconnected || !ok || apiErr.Code != "unauthorized" {
			t.Fatalf("event = %+v", ev)
		}
		cancel()
		for range ch { //nolint:revive // drain
		}
	})
}
