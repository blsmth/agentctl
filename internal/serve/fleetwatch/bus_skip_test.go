package fleetwatch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// countSource counts Fleet calls (one per full refresh).
type countSource struct {
	fakeSource
	n atomic.Int32
}

func (c *countSource) Fleet() ([]Group, error) {
	c.n.Add(1)
	return c.fakeSource.Fleet()
}

type skipEnv struct {
	t      *testing.T
	src    *countSource
	winDir string
	probe  atomic.Value // string
	perr   atomic.Bool
}

func (e *skipEnv) rec(name, state, pending string, ts time.Time) {
	e.t.Helper()
	body := fmt.Sprintf(`{"state":%q,"pending_tool":%q,"ctx_pushed_at":%q,"updated_at":%q}`,
		state, pending, ts.Format(time.RFC3339Nano), ts.Format(time.RFC3339Nano))
	p := filepath.Join(e.winDir, name)
	// Rename-over, like the real writer.
	if err := os.WriteFile(p+".tmp", []byte(body), 0o600); err != nil {
		e.t.Fatal(err)
	}
	if err := os.Rename(p+".tmp", p); err != nil {
		e.t.Fatal(err)
	}
}

func (e *skipEnv) waitCount(atLeast int32) {
	e.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for e.src.n.Load() < atLeast {
		if time.Now().After(deadline) {
			e.t.Fatalf("Fleet calls = %d, want >= %d", e.src.n.Load(), atLeast)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// settle asserts no further refresh arrives within a short window.
func (e *skipEnv) noRefresh(window time.Duration) {
	e.t.Helper()
	before := e.src.n.Load()
	time.Sleep(window)
	if got := e.src.n.Load(); got != before {
		e.t.Fatalf("Fleet calls went %d -> %d, want no refresh", before, got)
	}
}

// newSkipEnv starts a bus over a watched dir holding @1.json. The warm-up
// write proves the watch is live and the cache is primed before the test acts.
func newSkipEnv(t *testing.T, opts Options) *skipEnv {
	t.Helper()
	rt := t.TempDir()
	winDir := filepath.Join(rt, "windows")
	if err := os.MkdirAll(winDir, 0o700); err != nil {
		t.Fatal(err)
	}
	e := &skipEnv{t: t, src: &countSource{}, winDir: winDir}
	e.probe.Store("topology-1")
	g := grp(win("@1", "idle", false))
	g.RuntimeDir = rt
	e.src.set(g)
	e.rec("@1.json", "idle", "", time.Unix(1000, 0))
	opts.Debounce = 10 * time.Millisecond
	if opts.MinEventGap == 0 {
		// These tests time single batches; the gap has its own (synctest) tests.
		opts.MinEventGap = time.Nanosecond
	}
	if opts.Rediscover == 0 {
		opts.Rediscover = time.Hour
	}
	opts.Probe = func() (string, error) {
		if e.perr.Load() {
			return "", errors.New("tmux down")
		}
		return e.probe.Load().(string), nil
	}
	b := NewBus(e.src, opts)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go b.Run(ctx)
	e.waitCount(1)
	// Warm-up: keep rewriting a changed record until a refresh proves the watch.
	deadline := time.Now().Add(3 * time.Second)
	for i := 0; e.src.n.Load() < 2; i++ {
		if time.Now().After(deadline) {
			t.Fatal("watch never fired")
		}
		e.rec("@1.json", "working", "", time.Unix(1000, 0))
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	return e
}

func TestBusSkipsKeepFreshOnlyRewrite(t *testing.T) {
	e := newSkipEnv(t, Options{})
	e.rec("@1.json", "working", "", time.Unix(2000, 0))
	e.noRefresh(300 * time.Millisecond)
}

func TestBusRefreshesOnRecordFieldChange(t *testing.T) {
	for _, tt := range []struct{ name, state, pending string }{
		{"state", "blocked", ""},
		{"pending_tool", "working", "Bash"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newSkipEnv(t, Options{})
			n := e.src.n.Load()
			e.rec("@1.json", tt.state, tt.pending, time.Unix(2000, 0))
			e.waitCount(n + 1)
		})
	}
}

// A record that changes and changes back is compared against the last
// refresh's copy, so it is a no-op (tested on the compare itself: a debounce
// timer cannot make this deterministic).
func TestRecordsChangedRevertIsNoop(t *testing.T) {
	rt := t.TempDir()
	winDir := filepath.Join(rt, "windows")
	if err := os.MkdirAll(winDir, 0o700); err != nil {
		t.Fatal(err)
	}
	e := &skipEnv{t: t, src: &countSource{}, winDir: winDir}
	g := grp(win("@1", "idle", false))
	g.RuntimeDir = rt
	e.src.set(g)
	e.rec("@1.json", "working", "", time.Unix(1000, 0))
	b := NewBus(e.src, Options{})
	b.Refresh()
	p := filepath.Join(winDir, "@1.json")
	e.rec("@1.json", "blocked", "", time.Unix(2000, 0))
	e.rec("@1.json", "working", "", time.Unix(2001, 0))
	if b.recordsChanged([]string{p}) {
		t.Fatal("revert reported as a change")
	}
}

// A record created after the fleet load read its dir must not be cached as
// known: the load never saw it.
type lateWriteSource struct {
	fakeSource
	write func()
}

func (l *lateWriteSource) Fleet() ([]Group, error) {
	g, err := l.fakeSource.Fleet()
	if l.write != nil {
		l.write()
	}
	return g, err
}

func TestRefreshDoesNotCacheRecordCreatedAfterLoad(t *testing.T) {
	rt := t.TempDir()
	winDir := filepath.Join(rt, "windows")
	if err := os.MkdirAll(winDir, 0o700); err != nil {
		t.Fatal(err)
	}
	e := &skipEnv{t: t, winDir: winDir}
	src := &lateWriteSource{}
	g := grp(win("@1", "idle", false))
	g.RuntimeDir = rt
	src.set(g)
	e.rec("@1.json", "idle", "", time.Unix(1000, 0))
	b := NewBus(src, Options{})
	b.Refresh() // primes b.cur so the next load's dir counts as already scanned
	src.write = func() { e.rec("@2.json", "blocked", "", time.Unix(2000, 0)) }
	b.Refresh()
	if !b.recordsChanged([]string{filepath.Join(winDir, "@2.json")}) {
		t.Fatal("record created after the load was treated as already seen")
	}
}

// A failed load must not leave the triggering change cached as known.
func TestFailedRefreshRetriesChange(t *testing.T) {
	rt := t.TempDir()
	winDir := filepath.Join(rt, "windows")
	if err := os.MkdirAll(winDir, 0o700); err != nil {
		t.Fatal(err)
	}
	e := &skipEnv{t: t, winDir: winDir}
	src := &fakeSource{}
	g := grp(win("@1", "idle", false))
	g.RuntimeDir = rt
	src.set(g)
	e.rec("@1.json", "idle", "", time.Unix(1000, 0))
	b := NewBus(src, Options{})
	b.Refresh()
	p := filepath.Join(winDir, "@1.json")
	e.rec("@1.json", "blocked", "", time.Unix(2000, 0))
	if !b.recordsChanged([]string{p}) {
		t.Fatal("state change not detected")
	}
	src.mu.Lock()
	src.err = errors.New("tmux hiccup")
	src.mu.Unlock()
	if b.refresh() {
		t.Fatal("refresh should fail")
	}
	if !b.recordsChanged([]string{p}) {
		t.Fatal("change forgotten after a failed refresh")
	}
	if !b.fullRefreshDue() {
		t.Fatal("tick would not retry after a failed refresh")
	}
}

func TestBusRefreshesOnCreateAndRemove(t *testing.T) {
	e := newSkipEnv(t, Options{})
	n := e.src.n.Load()
	e.rec("@2.json", "idle", "", time.Unix(2000, 0))
	e.waitCount(n + 1)
	time.Sleep(100 * time.Millisecond)
	n = e.src.n.Load()
	if err := os.Remove(filepath.Join(e.winDir, "@2.json")); err != nil {
		t.Fatal(err)
	}
	e.waitCount(n + 1)
}

func TestBusRefreshesOnUnreadableRecord(t *testing.T) {
	e := newSkipEnv(t, Options{})
	n := e.src.n.Load()
	if err := os.WriteFile(filepath.Join(e.winDir, "@1.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.waitCount(n + 1)
}

func TestRecordsChangedFailsOpen(t *testing.T) {
	b := NewBus(&fakeSource{}, Options{})
	if !b.recordsChanged([]string{"/nope.json"}) {
		t.Fatal("no cache yet must refresh")
	}
}

func TestBusTickProbe(t *testing.T) {
	e := newSkipEnv(t, Options{Rediscover: 30 * time.Millisecond})
	// The warm-up may race a tick; settle on a refresh with the probe stable.
	time.Sleep(150 * time.Millisecond)
	e.noRefresh(300 * time.Millisecond)

	n := e.src.n.Load()
	e.probe.Store("topology-2")
	e.waitCount(n + 1)
	time.Sleep(150 * time.Millisecond)
	e.noRefresh(200 * time.Millisecond)

	n = e.src.n.Load()
	e.perr.Store(true)
	e.waitCount(n + 2) // a failing probe refreshes on every tick
}

func TestBusFullRefreshFallback(t *testing.T) {
	e := newSkipEnv(t, Options{Rediscover: 30 * time.Millisecond, FullRefresh: 400 * time.Millisecond})
	time.Sleep(50 * time.Millisecond)
	n := e.src.n.Load()
	e.waitCount(n + 1) // probe never changes: only the fallback can fire
}

func TestBusWatcherErrorRefreshes(t *testing.T) {
	errs := make(chan error, 1)
	src := &countSource{}
	src.set(grp(win("@1", "idle", false)))
	b := NewBus(src, Options{Debounce: 10 * time.Millisecond, Rediscover: time.Hour,
		Probe: func() (string, error) { return "t", nil }})
	b.testErrs = errs
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go b.Run(ctx)
	e := &skipEnv{t: t, src: src}
	e.waitCount(1)
	time.Sleep(50 * time.Millisecond)
	errs <- errors.New("fsnotify: queue overflow")
	e.waitCount(2)
}

// noTmux is a Probe that always fails, so every tick refreshes.
func noTmux() (string, error) { return "", errors.New("no tmux in tests") }
