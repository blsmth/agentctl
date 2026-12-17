package hosts

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blsmth/agentctl/internal/fleet"
)

var t0 = time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)

// testRecord saves a minimal valid host record.
func testRecord(t *testing.T, s *Store, name string) Host {
	t.Helper()
	h := Host{Name: name, URL: "https://127.0.0.1:1", ControllerID: "ctl-" + name, Token: "tok", Scopes: []string{ScopeRead}, PairedAt: t0.Add(-time.Hour)}
	if err := s.Save(h); err != nil {
		t.Fatal(err)
	}
	return h
}

func oneGroup(state string) []Group {
	return []Group{{Session: "agentctl-proj", Project: "proj", Dir: "/home/me/code/proj", Rollup: state,
		Windows: []fleet.Window{{Session: "agentctl-proj", Project: "proj", WindowID: "@12", Agent: "go-engineer", State: state, Handle: "a3f9"}}}}
}

// fakeMerger is a Merger over a temp state dir with a fixed clock.
type fakeMerger struct {
	*Merger
	now     time.Time
	serving bool
	fetches atomic.Int32
	fetch   func(ctx context.Context, h Host) ([]Group, error)
}

func newFakeMerger(t *testing.T) *fakeMerger {
	t.Helper()
	dir := t.TempDir()
	f := &fakeMerger{now: t0}
	f.Merger = &Merger{
		Store: NewStore(dir), StateDir: dir, StaleAfter: time.Minute,
		Now:           func() time.Time { return f.now },
		ServeWatching: func() bool { return f.serving },
		Fetch: func(ctx context.Context, h Host) ([]Group, error) {
			f.fetches.Add(1)
			if f.fetch == nil {
				return nil, errors.New("no fetch stub")
			}
			return f.fetch(ctx, h)
		},
	}
	return f
}

func TestCacheRoundTripAndPerms(t *testing.T) {
	dir := t.TempDir()
	c := FleetCache{FetchedAt: t0, Connected: true, Groups: oneGroup("working")}
	if err := WriteCache(dir, "homelab", c); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(CachePath(dir, "homelab"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("cache mode %04o, want 0600", fi.Mode().Perm())
	}
	di, err := os.Stat(filepath.Dir(CachePath(dir, "homelab")))
	if err != nil {
		t.Fatal(err)
	}
	if di.Mode().Perm() != 0o700 {
		t.Errorf("cache dir mode %04o, want 0700", di.Mode().Perm())
	}
	got, err := ReadCache(dir, "homelab")
	if err != nil {
		t.Fatal(err)
	}
	if !got.FetchedAt.Equal(t0) || !got.Connected || len(got.Groups) != 1 || got.Groups[0].Windows[0].WindowID != "@12" {
		t.Fatalf("read back %+v", got)
	}
	if last, ok := LastEvent(dir, "homelab"); !ok || !last.Equal(t0) {
		t.Errorf("LastEvent = %v %v", last, ok)
	}
	if _, err := ReadCache(dir, "other"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing cache err = %v", err)
	}
	if err := WriteCache(dir, "../x", c); err == nil {
		t.Error("WriteCache accepted an invalid name")
	}
}

func TestRemoteNoHosts(t *testing.T) {
	f := newFakeMerger(t)
	f.ServeWatching = func() bool { t.Fatal("probed serve with no hosts"); return false }
	if got := f.Remote(t.Context()); got != nil {
		t.Fatalf("Remote = %+v", got)
	}
	local := []fleet.Group{{Session: "agentctl-a"}}
	if got := append(local, f.Remote(t.Context())...); len(got) != 1 {
		t.Fatalf("merged = %+v", got)
	}
}

func TestRemoteFromCache(t *testing.T) {
	tests := []struct {
		name      string
		cache     FleetCache
		age       time.Duration
		wantState *fleet.HostState // nil = live
	}{
		{"fresh", FleetCache{Connected: true}, 5 * time.Second, nil},
		{"quiet but within stale_after", FleetCache{Connected: true}, 50 * time.Second, nil},
		{"disconnected", FleetCache{Connected: false, Error: "boom", DisconnectedAt: t0.Add(30 * time.Second)}, 40 * time.Second,
			&fleet.HostState{Connected: false, Since: t0.Add(30 * time.Second), Error: "boom"}},
		{"revoked", FleetCache{Revoked: true, Error: "401", DisconnectedAt: t0}, 5 * time.Second,
			&fleet.HostState{Since: t0, Error: "401", Revoked: true}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeMerger(t)
			f.serving = true // the serve keeps the cache; no direct fetch
			testRecord(t, f.Store, "homelab")
			c := tc.cache
			c.FetchedAt, c.Groups = t0, oneGroup("working")
			if err := WriteCache(f.StateDir, "homelab", c); err != nil {
				t.Fatal(err)
			}
			f.now = t0.Add(tc.age)
			got := f.Remote(t.Context())
			if len(got) != 1 {
				t.Fatalf("groups = %+v", got)
			}
			g := got[0]
			if g.Host != "homelab" || g.Session != "agentctl-proj" || g.ProjectDir != "/home/me/code/proj" || g.Rollup != fleet.RollupWorking {
				t.Errorf("group = %+v", g)
			}
			if fleet.GroupKey(g) != "homelab:/home/me/code/proj" {
				t.Errorf("GroupKey = %q", fleet.GroupKey(g))
			}
			if len(g.Rows) != 1 || g.Rows[0].Host != "homelab" || g.Rows[0].Remote == nil || g.Rows[0].Remote.Host != "homelab" {
				t.Errorf("rows = %+v", g.Rows)
			}
			switch {
			case tc.wantState == nil && g.HostState != nil:
				t.Errorf("HostState = %+v, want live", *g.HostState)
			case tc.wantState != nil && (g.HostState == nil || *g.HostState != *tc.wantState):
				t.Errorf("HostState = %+v, want %+v", g.HostState, *tc.wantState)
			}
			if f.fetches.Load() != 0 {
				t.Error("fetched directly while serve runs")
			}
		})
	}
}

// A serve that does not advertise hostwatch (started before it existed)
// never refreshes the caches, so readers fetch.
func TestRemoteServeWithoutHostWatchFetches(t *testing.T) {
	f := newFakeMerger(t)
	f.serving = false
	testRecord(t, f.Store, "homelab")
	if err := WriteCache(f.StateDir, "homelab", FleetCache{FetchedAt: t0, Connected: true, Groups: oneGroup("working")}); err != nil {
		t.Fatal(err)
	}
	f.fetch = func(context.Context, Host) ([]Group, error) { return oneGroup("blocked"), nil }
	f.now = t0.Add(15 * time.Second)
	got := f.Remote(t.Context())
	if f.fetches.Load() != 1 || got[0].Rows[0].State != "blocked" {
		t.Fatalf("fetches=%d groups=%+v", f.fetches.Load(), got)
	}
}

// With hostwatch advertised, a cache older than stale_after_seconds means
// hostwatch is stuck: fetch anyway.
func TestRemoteHostWatchStaleCacheFetches(t *testing.T) {
	f := newFakeMerger(t)
	f.serving = true
	testRecord(t, f.Store, "homelab")
	if err := WriteCache(f.StateDir, "homelab", FleetCache{FetchedAt: t0, Connected: true, Groups: oneGroup("working")}); err != nil {
		t.Fatal(err)
	}
	f.fetch = func(context.Context, Host) ([]Group, error) { return oneGroup("blocked"), nil }
	f.now = t0.Add(30 * time.Second)
	f.Remote(t.Context())
	if f.fetches.Load() != 0 {
		t.Fatalf("fetched a cache within stale_after")
	}
	f.now = t0.Add(2 * time.Minute)
	got := f.Remote(t.Context())
	if f.fetches.Load() != 1 || got[0].HostState != nil || got[0].Rows[0].State != "blocked" {
		t.Fatalf("fetches=%d groups=%+v", f.fetches.Load(), got)
	}
}

func TestRemoteCleansHostText(t *testing.T) {
	f := newFakeMerger(t)
	f.serving = true
	testRecord(t, f.Store, "homelab")
	g := oneGroup("working")
	g[0].Windows[0].Agent = "go\x1b]0;pwned\x07-engineer"
	g[0].Windows[0].Recap = "fix \x1b[2Jthe\x1b[31m bug\u009b"
	g[0].Windows[0].Activity = "ran\x07 ls\n"
	if err := WriteCache(f.StateDir, "homelab", FleetCache{FetchedAt: t0, Connected: false, Error: "boom\x1b]52;c;AAAA\x07!", DisconnectedAt: t0, Groups: g}); err != nil {
		t.Fatal(err)
	}
	f.now = t0.Add(time.Second)
	f.fetch = func(context.Context, Host) ([]Group, error) { return nil, errors.New("x") }
	got := f.Remote(t.Context())
	r := got[0].Rows[0]
	if r.Name != "go-engineer" || r.Remote.Recap != "fix the bug" || r.Remote.Activity != "ran ls " {
		t.Errorf("row not cleaned: %q %q %q", r.Name, r.Remote.Recap, r.Remote.Activity)
	}
	if e := got[0].HostState.Error; strings.ContainsAny(e, "\x1b\x07") {
		t.Errorf("host error not cleaned: %q", e)
	}
}

func TestRemoteMissingCacheWithServe(t *testing.T) {
	f := newFakeMerger(t)
	f.serving = true
	testRecord(t, f.Store, "homelab")
	got := f.Remote(t.Context())
	if len(got) != 1 || got[0].Host != "homelab" || len(got[0].Rows) != 0 || got[0].HostState == nil || got[0].HostState.Connected {
		t.Fatalf("placeholder = %+v", got)
	}
}

func TestRemoteDirectFetchWithoutServe(t *testing.T) {
	f := newFakeMerger(t)
	testRecord(t, f.Store, "homelab")
	f.fetch = func(context.Context, Host) ([]Group, error) { return oneGroup("blocked"), nil }

	got := f.Remote(t.Context())
	if f.fetches.Load() != 1 {
		t.Fatalf("fetches = %d, want 1 (no cache)", f.fetches.Load())
	}
	if len(got) != 1 || got[0].HostState != nil || got[0].Rows[0].State != "blocked" {
		t.Fatalf("groups = %+v", got)
	}
	c, err := ReadCache(f.StateDir, "homelab")
	if err != nil || !c.Connected || !c.FetchedAt.Equal(t0) {
		t.Fatalf("cache not written: %+v %v", c, err)
	}

	// Within 10s the cache is used as is.
	f.now = t0.Add(9 * time.Second)
	f.Remote(t.Context())
	if f.fetches.Load() != 1 {
		t.Fatalf("refetched a 9s old cache")
	}
	// At 10s it is refreshed.
	f.now = t0.Add(10 * time.Second)
	f.Remote(t.Context())
	if f.fetches.Load() != 2 {
		t.Fatalf("fetches = %d, want 2", f.fetches.Load())
	}
}

func TestRemoteDirectFetchFailureKeepsRows(t *testing.T) {
	f := newFakeMerger(t)
	testRecord(t, f.Store, "homelab")
	if err := WriteCache(f.StateDir, "homelab", FleetCache{FetchedAt: t0, Connected: true, Groups: oneGroup("working")}); err != nil {
		t.Fatal(err)
	}
	f.fetch = func(context.Context, Host) ([]Group, error) { return nil, errors.New("connection refused") }
	f.now = t0.Add(30 * time.Second)
	got := f.Remote(t.Context())
	if len(got) != 1 || len(got[0].Rows) != 1 {
		t.Fatalf("last known rows dropped: %+v", got)
	}
	hs := got[0].HostState
	if hs == nil || hs.Connected || !hs.Since.Equal(f.now) || hs.Error != "connection refused" {
		t.Fatalf("HostState = %+v", hs)
	}
	// A failed attempt is not repeated within 10s, and the down time sticks.
	f.now = t0.Add(35 * time.Second)
	got = f.Remote(t.Context())
	if f.fetches.Load() != 1 {
		t.Errorf("retried a failed host after 5s")
	}
	if hs := got[0].HostState; hs == nil || !hs.Since.Equal(t0.Add(30*time.Second)) {
		t.Errorf("Since moved: %+v", hs)
	}
}

func TestRemoteDirectFetchRevokedIsNotRetried(t *testing.T) {
	f := newFakeMerger(t)
	h := testRecord(t, f.Store, "homelab")
	f.fetch = func(context.Context, Host) ([]Group, error) {
		return nil, &APIError{Status: http.StatusUnauthorized, Code: "unauthorized"}
	}
	got := f.Remote(t.Context())
	if hs := got[0].HostState; hs == nil || !hs.Revoked {
		t.Fatalf("HostState = %+v, want revoked", hs)
	}
	f.now = t0.Add(time.Hour)
	f.Remote(t.Context())
	if f.fetches.Load() != 1 {
		t.Fatalf("retried a revoked credential (%d fetches)", f.fetches.Load())
	}
	// Pairing again writes a new record: it is tried at once.
	h.PairedAt = t0.Add(time.Hour)
	if err := f.Store.Save(h); err != nil {
		t.Fatal(err)
	}
	f.Remote(t.Context())
	if f.fetches.Load() != 2 {
		t.Fatalf("a re-paired host was not retried")
	}
}

// TestRemoteDirectFetchTimeout: a host that never answers costs the reader
// the 2s timeout, and the hosts are fetched in parallel.
func TestRemoteDirectFetchTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFakeMerger(t)
		testRecord(t, f.Store, "alpha")
		testRecord(t, f.Store, "beta")
		f.fetch = func(ctx context.Context, h Host) ([]Group, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		f.Now = time.Now
		start := time.Now()
		got := f.Remote(t.Context())
		if d := time.Since(start); d != directFetchTimeout {
			t.Errorf("Remote took %v, want %v (parallel, bounded)", d, directFetchTimeout)
		}
		if len(got) != 2 || got[0].Host != "alpha" || got[1].Host != "beta" {
			t.Fatalf("groups = %+v", got)
		}
		for _, g := range got {
			if g.HostState == nil || g.HostState.Connected {
				t.Errorf("%s: HostState = %+v", g.Host, g.HostState)
			}
		}
	})
}

func TestClientFleetLocalOnly(t *testing.T) {
	ca := newTestCA(t)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/fleet", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("local") != "1" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"generated":"x","groups":[{"session":"agentctl-proj","project":"proj","rollup":"idle","windows":[{"window_id":"@3","agent":"lead","state":"idle"}],"shells":[]}]}`))
	})
	srv := newHostServer(t, ca, mux)
	c, err := NewClient(Host{Name: "homelab", URL: srv.URL, CAPEM: encodeCAPEM(ca.Cert.Raw), Token: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	groups, err := c.Fleet(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || groups[0].Windows[0].WindowID != "@3" {
		t.Fatalf("groups = %+v", groups)
	}
	bad, _ := NewClient(Host{Name: "homelab", URL: srv.URL, CAPEM: encodeCAPEM(ca.Cert.Raw), Token: "nope"})
	if _, err := bad.Fleet(t.Context()); !IsAuthError(err) {
		t.Fatalf("revoked token err = %v, want an auth error", err)
	}
}

func TestIsAuthError(t *testing.T) {
	tests := []struct {
		err  error
		want bool
	}{
		{&APIError{Status: http.StatusUnauthorized}, true},
		{&APIError{Status: http.StatusForbidden}, true},
		{fmtWrap(&APIError{Status: http.StatusForbidden}), true},
		{&APIError{Status: http.StatusServiceUnavailable}, false},
		{errors.New("dial tcp: refused"), false},
		{nil, false},
	}
	for _, tc := range tests {
		if got := IsAuthError(tc.err); got != tc.want {
			t.Errorf("IsAuthError(%v) = %v", tc.err, got)
		}
	}
}

func fmtWrap(err error) error { return errors.Join(errors.New("ctx"), err) }

// A window ID that is not "@<digits>" never becomes a row: it would reach tmux
// popup titles and window names (format-expanded, with #() running commands).
func TestRemoteDropsWindowsWithBadIDs(t *testing.T) {
	f := newFakeMerger(t)
	f.serving = true
	testRecord(t, f.Store, "homelab")
	g := oneGroup("working")
	for _, id := range []string{"@1#(curl evil|sh)", "@2#{host}", "12", "@", "@x"} {
		w := g[0].Windows[0]
		w.WindowID = id
		g[0].Windows = append(g[0].Windows, w)
	}
	if err := WriteCache(f.StateDir, "homelab", FleetCache{FetchedAt: t0, Connected: true, Groups: g}); err != nil {
		t.Fatal(err)
	}
	f.now = t0.Add(time.Second)
	got := f.Remote(t.Context())
	if len(got) != 1 || len(got[0].Rows) != 1 || got[0].Rows[0].WindowID != "@12" {
		t.Fatalf("rows = %+v", got)
	}
}
