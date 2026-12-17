package hostwatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/hosts"
	"github.com/blsmth/agentctl/internal/hosts/hoststest"
	"github.com/blsmth/agentctl/internal/testenv"
)

func TestMain(m *testing.M) { testenv.Main(m) }

// fakeStream is a Streamer fed by the test; it records each stream's ctx.
type fakeStream struct {
	ch   chan hosts.Event
	mu   sync.Mutex
	ctxs []context.Context
}

func newFakeStream() *fakeStream { return &fakeStream{ch: make(chan hosts.Event)} }

func (f *fakeStream) Events(ctx context.Context) <-chan hosts.Event {
	f.mu.Lock()
	f.ctxs = append(f.ctxs, ctx)
	f.mu.Unlock()
	out := make(chan hosts.Event)
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case ev := <-f.ch:
				select {
				case out <- ev:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out
}

func (f *fakeStream) lastCtx() context.Context {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ctxs[len(f.ctxs)-1]
}

func saveHost(t *testing.T, s *hosts.Store, name string, paired time.Time) hosts.Host {
	t.Helper()
	h := hosts.Host{Name: name, URL: "https://127.0.0.1:1", ControllerID: "c-" + name, Token: "tok", Scopes: []string{hosts.ScopeRead}, PairedAt: paired}
	if err := s.Save(h); err != nil {
		t.Fatal(err)
	}
	return h
}

func dataEvent(t *testing.T, typ string, v any) hosts.Event {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return hosts.Event{Type: typ, Data: b}
}

func readCache(t *testing.T, dir string) hosts.FleetCache {
	t.Helper()
	c, err := hosts.ReadCache(dir, "homelab")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func win(id, state string) fleet.Window {
	return fleet.Window{Session: "agentctl-proj", Project: "proj", WindowID: id, Agent: "go-engineer", State: state}
}

// settle lets the debounce fire and every goroutine block.
func settle() {
	time.Sleep(DefaultDebounce + 10*time.Millisecond)
	synctest.Wait()
}

// TestWatchHostLifecycle drives one host's stream: fleet, window, gone,
// ping freshness, a disconnect that keeps the rows, and a reconnect. Run
// returns only once every goroutine it started has.
func TestWatchHostLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		store := hosts.NewStore(dir)
		saveHost(t, store, "homelab", time.Now())
		fs := newFakeStream()
		var dials atomic.Int32
		w := New(Options{Store: store, StateDir: dir, Dial: func(hosts.Host) (Streamer, error) {
			dials.Add(1)
			return fs, nil
		}})
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { w.Run(ctx); close(done) }()

		fs.ch <- hosts.Event{Type: hosts.EventConnected}
		fs.ch <- dataEvent(t, "fleet", hosts.FleetBody{Groups: []hosts.Group{{Session: "agentctl-proj", Project: "proj", Rollup: "idle", Windows: []fleet.Window{win("@12", "idle")}}}})
		synctest.Wait()
		if _, err := hosts.ReadCache(dir, "homelab"); err == nil {
			t.Fatal("cache written before the debounce")
		}
		settle()
		c := readCache(t, dir)
		if !c.Connected || len(c.Groups) != 1 || len(c.Groups[0].Windows) != 1 || c.Groups[0].Windows[0].WindowID != "@12" {
			t.Fatalf("after fleet: %+v", c)
		}

		fs.ch <- dataEvent(t, "window", win("@13", "working"))
		fs.ch <- dataEvent(t, "gone", map[string]string{"session": "agentctl-proj", "window_id": "@12"})
		fs.ch <- dataEvent(t, "window", fleet.Window{Session: "agentctl-new", Project: "new", WindowID: "@20", State: "blocked"})
		settle()
		c = readCache(t, dir)
		if len(c.Groups) != 2 || len(c.Groups[0].Windows) != 1 || c.Groups[0].Windows[0].WindowID != "@13" || c.Groups[0].Rollup != "working" {
			t.Fatalf("after window/gone: %+v", c.Groups)
		}
		if g := c.Groups[1]; g.Session != "agentctl-new" || g.Rollup != "blocked" {
			t.Fatalf("new session group: %+v", g)
		}

		before := c.FetchedAt
		time.Sleep(20 * time.Second)
		fs.ch <- hosts.Event{Type: hosts.EventPing}
		settle()
		if c = readCache(t, dir); !c.FetchedAt.After(before.Add(19 * time.Second)) {
			t.Fatalf("ping did not touch fetched_at: %v -> %v", before, c.FetchedAt)
		}

		fs.ch <- hosts.Event{Type: hosts.EventDisconnected, Err: errors.New("the host closed the event stream")}
		synctest.Wait() // a disconnect is written at once
		c = readCache(t, dir)
		if c.Connected || c.Error != "the host closed the event stream" || c.DisconnectedAt.IsZero() || len(c.Groups) != 2 {
			t.Fatalf("after disconnect: %+v", c)
		}

		fs.ch <- hosts.Event{Type: hosts.EventConnected}
		settle()
		if c = readCache(t, dir); !c.Connected || c.Error != "" || !c.DisconnectedAt.IsZero() {
			t.Fatalf("after reconnect: %+v", c)
		}
		if dials.Load() != 1 {
			t.Errorf("dials = %d: an unchanged record was redialed", dials.Load())
		}

		cancel()
		<-done
		if fs.lastCtx().Err() == nil {
			t.Error("stream still open after Run returned")
		}
	})
}

// TestWatchHostRevoked: a 401 marks the cache revoked, ends the stream and is
// not retried until the record changes.
func TestWatchHostRevoked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		store := hosts.NewStore(dir)
		h := saveHost(t, store, "homelab", time.Now())
		fs := newFakeStream()
		var dials atomic.Int32
		w := New(Options{Store: store, StateDir: dir, Dial: func(hosts.Host) (Streamer, error) {
			dials.Add(1)
			return fs, nil
		}})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go w.Run(ctx)

		fs.ch <- hosts.Event{Type: hosts.EventConnected}
		fs.ch <- hosts.Event{Type: hosts.EventDisconnected, Err: &hosts.APIError{Status: http.StatusUnauthorized, Code: "unauthorized"}}
		synctest.Wait()
		c := readCache(t, dir)
		if !c.Revoked || c.Connected {
			t.Fatalf("cache = %+v, want revoked", c)
		}
		if fs.lastCtx().Err() == nil {
			t.Fatal("the stream kept retrying a revoked credential")
		}

		time.Sleep(time.Minute) // several rescans
		synctest.Wait()
		if dials.Load() != 1 {
			t.Fatalf("dials = %d, want 1", dials.Load())
		}

		// `agentctl host add` again: a new record is dialed on the next rescan.
		h.PairedAt = h.PairedAt.Add(time.Hour)
		if err := store.Save(h); err != nil {
			t.Fatal(err)
		}
		time.Sleep(DefaultRescan)
		synctest.Wait()
		if dials.Load() != 2 {
			t.Fatalf("dials = %d after a re-pair, want 2", dials.Load())
		}
		fs.ch <- hosts.Event{Type: hosts.EventConnected}
		settle()
		if c := readCache(t, dir); c.Revoked || !c.Connected {
			t.Fatalf("after re-pair: %+v", c)
		}
	})
}

// TestWatchRevokedCacheNotRedialed: a restart of serve does not retry a
// credential its cache already recorded as revoked.
func TestWatchRevokedCacheNotRedialed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		store := hosts.NewStore(dir)
		h := saveHost(t, store, "homelab", time.Now())
		if err := hosts.WriteCache(dir, "homelab", hosts.FleetCache{Revoked: true, PairedAt: h.PairedAt}); err != nil {
			t.Fatal(err)
		}
		var dials atomic.Int32
		w := New(Options{Store: store, StateDir: dir, Dial: func(hosts.Host) (Streamer, error) {
			dials.Add(1)
			return newFakeStream(), nil
		}})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go w.Run(ctx)
		time.Sleep(time.Minute)
		synctest.Wait()
		if dials.Load() != 0 {
			t.Fatalf("dialed a revoked host %d times", dials.Load())
		}
	})
}

// TestWatchHostRemoved: `agentctl host rm` stops the host's stream on the
// next rescan; a new host starts one.
func TestWatchHostRemoved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		store := hosts.NewStore(dir)
		saveHost(t, store, "homelab", time.Now())
		streams := map[string]*fakeStream{}
		var mu sync.Mutex
		w := New(Options{Store: store, StateDir: dir, Dial: func(h hosts.Host) (Streamer, error) {
			mu.Lock()
			defer mu.Unlock()
			s := newFakeStream()
			streams[h.Name] = s
			return s, nil
		}})
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { w.Run(ctx); close(done) }()
		synctest.Wait()

		if err := store.Remove("homelab"); err != nil {
			t.Fatal(err)
		}
		saveHost(t, store, "nas", time.Now())
		time.Sleep(DefaultRescan)
		synctest.Wait()
		mu.Lock()
		old, added := streams["homelab"], streams["nas"]
		mu.Unlock()
		if old.lastCtx().Err() == nil {
			t.Error("removed host still streamed")
		}
		if added == nil || added.lastCtx().Err() != nil {
			t.Error("new host not streamed")
		}
		cancel()
		<-done
	})
}

func TestDialErrorIsRecorded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		store := hosts.NewStore(dir)
		saveHost(t, store, "homelab", time.Now())
		w := New(Options{Store: store, StateDir: dir, Dial: func(hosts.Host) (Streamer, error) {
			return nil, errors.New("bad pinned CA")
		}})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go w.Run(ctx)
		synctest.Wait()
		if c := readCache(t, dir); c.Connected || c.Error != "bad pinned CA" {
			t.Fatalf("cache = %+v", c)
		}
	})
}

// TestWatchRealStream follows a TLS SSE server through hosts.Client: a
// fleet snapshot, a dropped stream, then a 401 that ends the retries.
func TestWatchRealStream(t *testing.T) {
	ca := hoststest.NewCA(t)
	var conns atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/events", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("local") != "1" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if conns.Add(1) > 1 {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":"revoked","code":"unauthorized"}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, `event: fleet`+"\n"+`data: {"groups":[{"session":"agentctl-proj","project":"proj","rollup":"working","windows":[{"session":"agentctl-proj","window_id":"@4","agent":"lead","state":"working"}]}]}`+"\n\n")
	})
	srv := hoststest.NewServer(t, ca, mux)

	dir := t.TempDir()
	store := hosts.NewStore(dir)
	if err := store.Save(hosts.Host{Name: "homelab", URL: srv.URL, CAPEM: ca.PEM(), ControllerID: "c1", Token: "tok", Scopes: []string{hosts.ScopeRead}}); err != nil {
		t.Fatal(err)
	}
	writes := make(chan hosts.FleetCache, 16)
	w := New(Options{Store: store, StateDir: dir, Debounce: 10 * time.Millisecond, OnWrite: func(_ string, c hosts.FleetCache) {
		select {
		case writes <- c:
		default:
		}
	}})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()

	deadline := time.After(15 * time.Second)
	var sawRows bool
	for {
		var c hosts.FleetCache
		select {
		case c = <-writes:
		case <-deadline:
			t.Fatalf("no revoked write within 15s (rows seen: %v)", sawRows)
		}
		if len(c.Groups) == 1 && c.Groups[0].Windows[0].WindowID == "@4" {
			sawRows = true
		}
		if c.Revoked {
			if !sawRows || len(c.Groups) != 1 {
				t.Fatalf("revoked cache lost the last known rows: %+v", c)
			}
			break
		}
	}
	cancel()
	<-done
	if n := conns.Load(); n != 2 {
		t.Errorf("connections = %d, want 2 (no retry after 401)", n)
	}
}

func TestRollupOf(t *testing.T) {
	tests := []struct {
		ws   []fleet.Window
		want string
	}{
		{nil, "idle"},
		{[]fleet.Window{{State: "idle", Done: true}}, "done"},
		{[]fleet.Window{{State: "idle", Done: true}, {State: "working"}}, "working"},
		{[]fleet.Window{{State: "working"}, {State: "blocked"}}, "blocked"},
	}
	for _, tc := range tests {
		if got := rollupOf(tc.ws); got != tc.want {
			t.Errorf("rollupOf(%+v) = %q, want %q", tc.ws, got, tc.want)
		}
	}
}
