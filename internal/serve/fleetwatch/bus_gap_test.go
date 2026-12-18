package fleetwatch

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/blsmth/agentctl/internal/windowstate"
)

// recSource is a Source that reads @1's record from disk on every load (as
// fleet.load does) and logs when each load ran and what it saw.
type recSource struct {
	fakeSource
	dir string

	mu    sync.Mutex
	loads []time.Time
	seen  []string // @1's state at each load
}

func (r *recSource) Fleet() ([]Group, error) {
	ws := windowstate.AllFrom(r.dir)["@1"]
	r.mu.Lock()
	r.loads = append(r.loads, time.Now())
	r.seen = append(r.seen, ws.State+"/"+ws.PendingTool)
	r.mu.Unlock()
	return r.fakeSource.Fleet()
}

func (r *recSource) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.loads)
}

func (r *recSource) last() (time.Time, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.loads[len(r.loads)-1], r.seen[len(r.seen)-1]
}

// loopEnv runs Bus.loop on synctest's fake clock with a fake event channel.
type loopEnv struct {
	t      *testing.T
	b      *Bus
	src    *recSource
	dir    string
	events chan fsnotify.Event
}

// startLoop must run inside a synctest bubble. @1.json holds body.
func startLoop(t *testing.T, opts Options, body string, w dirWatcher) *loopEnv {
	t.Helper()
	rt := t.TempDir()
	dir := filepath.Join(rt, "windows")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	src := &recSource{dir: dir}
	g := grp(win("@1", "idle", false))
	g.RuntimeDir = rt
	src.set(g)
	e := &loopEnv{t: t, src: src, dir: dir, events: make(chan fsnotify.Event)}
	e.write(body)
	if opts.Rediscover == 0 {
		opts.Rediscover = time.Hour
	}
	opts.FullRefresh = time.Hour
	opts.Probe = func() (string, error) { return "topology", nil }
	opts.Prune = func([]string) {}
	e.b = NewBus(src, opts)
	e.b.records = windowstate.NewRecordCache()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	go e.b.loop(ctx, w, e.events, nil)
	synctest.Wait()
	if src.count() != 1 {
		t.Fatalf("initial loads = %d", src.count())
	}
	return e
}

// write renames body over @1.json, like the real writer.
func (e *loopEnv) write(body string) {
	e.t.Helper()
	p := filepath.Join(e.dir, "@1.json")
	if err := os.WriteFile(p+".tmp", []byte(body), 0o600); err != nil {
		e.t.Fatal(err)
	}
	if err := os.Rename(p+".tmp", p); err != nil {
		e.t.Fatal(err)
	}
}

// change writes body and delivers its fsnotify event.
func (e *loopEnv) change(body string) {
	e.t.Helper()
	e.write(body)
	e.events <- fsnotify.Event{Name: filepath.Join(e.dir, "@1.json"), Op: fsnotify.Create}
}

// advance moves the fake clock by d and lets the loop settle.
func advance(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

func TestBusMinEventGapCoalesces(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := startLoop(t, Options{}, `{"state":"idle"}`, nil)
		start := time.Now()

		e.change(`{"state":"working"}`)
		advance(DefaultDebounce)
		if n := e.src.count(); n != 2 {
			t.Fatalf("leading event load: loads = %d, want 2", n)
		}
		lead, _ := e.src.last()

		advance(100 * time.Millisecond)
		e.change(`{"state":"working","pending_tool":"Bash"}`)
		advance(300 * time.Millisecond)
		e.change(`{"state":"blocked","pending_tool":"Bash"}`)

		gapEnd := lead.Add(DefaultMinEventGap)
		advance(time.Until(gapEnd) - time.Millisecond)
		if n := e.src.count(); n != 2 {
			t.Fatalf("load inside the gap: loads = %d at %v", n, time.Since(start))
		}
		advance(2 * time.Millisecond)
		if n := e.src.count(); n != 3 {
			t.Fatalf("loads = %d at the gap's end, want 3", n)
		}
		at, seen := e.src.last()
		if got := at.Sub(lead); got < DefaultMinEventGap {
			t.Fatalf("second event load %v after the first, want >= %v", got, DefaultMinEventGap)
		}
		if seen != "blocked/Bash" {
			t.Fatalf("coalesced load saw %q, want the last write", seen)
		}
		advance(5 * time.Second)
		if n := e.src.count(); n != 3 {
			t.Fatalf("loads = %d, want the two events in one load", n)
		}
	})
}

// A tool's pending set and clear inside one gap net out: no load at all.
func TestBusMinEventGapMergesSetAndClear(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := startLoop(t, Options{}, `{"state":"idle"}`, nil)
		e.change(`{"state":"working"}`)
		advance(DefaultDebounce)
		if e.src.count() != 2 {
			t.Fatal("no leading load")
		}
		e.change(`{"state":"working","pending_tool":"Read"}`)
		advance(300 * time.Millisecond)
		e.change(`{"state":"working"}`)
		advance(3 * time.Second)
		if n := e.src.count(); n != 2 {
			t.Fatalf("loads = %d, want the set/clear pair merged away", n)
		}
	})
}

// A blocked write landing just after an event load reaches the fleet within
// the gap bound.
func TestBusMinEventGapBlockedLatency(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := startLoop(t, Options{}, `{"state":"idle"}`, nil)
		e.change(`{"state":"working"}`)
		advance(DefaultDebounce)
		if e.src.count() != 2 {
			t.Fatal("no leading load")
		}
		advance(time.Millisecond)
		wrote := time.Now()
		e.change(`{"state":"blocked","pending_tool":"Bash"}`)
		for e.src.count() < 3 {
			if time.Since(wrote) > 5*time.Second {
				t.Fatal("blocked change never loaded")
			}
			advance(10 * time.Millisecond)
		}
		at, seen := e.src.last()
		if lat := at.Sub(wrote); lat > 1200*time.Millisecond {
			t.Fatalf("blocked reached the fleet after %v, want <= 1.2s", lat)
		}
		if seen != "blocked/Bash" {
			t.Fatalf("load saw %q", seen)
		}
	})
}

func TestBusLogPRCursorOnlyIsNoop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := startLoop(t, Options{}, `{"state":"idle","log_pr":{"path":"/l","offset":10,"size":20,"pr_number":5}}`, nil)
		e.change(`{"state":"idle","log_pr":{"path":"/l","offset":30,"size":40,"pr_number":5}}`)
		advance(3 * time.Second)
		if n := e.src.count(); n != 1 {
			t.Fatalf("cursor-only change loaded: loads = %d", n)
		}
		e.change(`{"state":"idle","log_pr":{"path":"/l","offset":50,"size":60,"pr_number":6,"pr_url":"u"}}`)
		advance(3 * time.Second)
		if n := e.src.count(); n != 2 {
			t.Fatalf("PR change: loads = %d, want 2", n)
		}
	})
}

func TestRecordHashIgnoresCursorAndKeepFresh(t *testing.T) {
	base := windowstate.WindowState{State: "idle", LogPR: windowstate.LogPRScan{Path: "/l", Offset: 1, Size: 2, PRNumber: 5}}
	h0, err := recordHash(base)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name string
		edit func(*windowstate.WindowState)
		same bool
	}{
		{"cursor", func(w *windowstate.WindowState) { w.LogPR.Offset, w.LogPR.Size = 9, 9 }, true},
		{"keep-fresh", func(w *windowstate.WindowState) { w.UpdatedAt, w.CtxPushedAt = time.Unix(5, 0), time.Unix(6, 0) }, true},
		{"pr number", func(w *windowstate.WindowState) { w.LogPR.PRNumber = 6 }, false},
		{"pr url", func(w *windowstate.WindowState) { w.LogPR.PRURL = "u" }, false},
		{"state", func(w *windowstate.WindowState) { w.State = "blocked" }, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ws := base
			tt.edit(&ws)
			h, err := recordHash(ws)
			if err != nil {
				t.Fatal(err)
			}
			if (h == h0) != tt.same {
				t.Fatalf("hash equal = %v, want %v", h == h0, tt.same)
			}
		})
	}
}

// fakeWatcher counts Add and Remove calls.
type fakeWatcher struct {
	mu            sync.Mutex
	adds, removes map[string]int
}

func newFakeWatcher() *fakeWatcher {
	return &fakeWatcher{adds: map[string]int{}, removes: map[string]int{}}
}

func (f *fakeWatcher) Add(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.adds[name]++
	return nil
}

func (f *fakeWatcher) Remove(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removes[name]++
	return nil
}

func (f *fakeWatcher) counts(dir string) (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.adds[dir], f.removes[dir]
}

// A load that misses a session (a failed tmux listing renders no local
// groups; an unreadable registry entry changes its RuntimeDir) must not drop
// and re-add its watch, which costs a full refresh on the next tick.
func TestSyncWatchesKeepsWatchAcrossOneMissingLoad(t *testing.T) {
	rt := t.TempDir()
	dir := filepath.Join(rt, "windows")
	src := &fakeSource{}
	g := grp(win("@1", "idle", false))
	g.RuntimeDir = rt
	src.set(g)
	b := NewBus(src, Options{})
	b.records = windowstate.NewRecordCache()
	w := newFakeWatcher()
	watched := map[string]int{}
	b.Refresh()
	if !b.syncWatches(w, watched) {
		t.Fatal("first sync added nothing")
	}

	src.set() // one load without the session
	b.Refresh()
	if b.syncWatches(w, watched) {
		t.Fatal("sync re-added a watch")
	}
	src.set(g)
	b.Refresh()
	if b.syncWatches(w, watched) {
		t.Fatal("sync re-added a watch after the session came back")
	}
	if adds, removes := w.counts(dir); adds != 1 || removes != 0 {
		t.Fatalf("adds=%d removes=%d, want 1 and 0", adds, removes)
	}

	// A session that is really gone is unwatched after goneAfter syncs.
	src.set()
	for range goneAfter {
		b.Refresh()
		b.syncWatches(w, watched)
	}
	if _, removes := w.counts(dir); removes != 1 {
		t.Fatalf("removes = %d after the session left", removes)
	}
	if len(watched) != 0 {
		t.Fatalf("watched = %v", watched)
	}
}

// A watched dir that is deleted (its backend watch dies with it) is re-added
// once it exists again, and only then.
func TestLoopReaddsRecreatedDir(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newFakeWatcher()
		e := startLoop(t, Options{Rediscover: 5 * time.Second}, `{"state":"idle"}`, w)
		if adds, _ := w.counts(e.dir); adds != 1 {
			t.Fatalf("initial adds = %d", adds)
		}
		advance(12 * time.Second) // two ticks, nothing changed
		if adds, _ := w.counts(e.dir); adds != 1 {
			t.Fatalf("adds = %d with no dir change", adds)
		}
		loads := e.src.count()
		e.events <- fsnotify.Event{Name: e.dir, Op: fsnotify.Remove}
		advance(5 * time.Second)
		if adds, _ := w.counts(e.dir); adds != 2 {
			t.Fatalf("adds = %d after the dir was recreated, want 2", adds)
		}
		if e.src.count() <= loads {
			t.Fatal("re-added dir did not refresh")
		}
	})
}
