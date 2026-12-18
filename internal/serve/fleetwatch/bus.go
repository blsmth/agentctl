package fleetwatch

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/tmux"
	"github.com/blsmth/agentctl/internal/windowstate"
)

// Kind is the type of an Event.
type Kind int

const (
	// KindFleet carries the full fleet. Sent when a subscriber fell behind
	// and had events dropped: it replaces whatever it had.
	KindFleet Kind = iota
	// KindWindow: a window appeared or a rendered field changed.
	KindWindow
	// KindGone: a window disappeared.
	KindGone
	// KindTransition: a window's status (blocked/working/done/idle) changed.
	// From is "" for a window seen for the first time.
	KindTransition
	// KindArtifact: the artifact store changed (see Event.Artifact). Not
	// derived from the fleet: the artifact watcher publishes it.
	KindArtifact
)

// Artifact actions.
const (
	ArtifactAdd    = "add"
	ArtifactUpdate = "update"
	ArtifactRemove = "rm"
)

// ArtifactChange is one change to the artifact store. Only ID and Action go
// to SSE clients; the rest is for the push notifier (never content).
type ArtifactChange struct {
	ID       string
	Action   string // ArtifactAdd, ArtifactUpdate or ArtifactRemove
	Title    string
	Agent    string
	Project  string
	NoNotify bool
}

// Event is one bus message. Only the fields for its Kind are set.
type Event struct {
	Kind     Kind
	Fleet    []Group        // KindFleet
	Window   fleet.Window   // KindWindow, KindTransition
	Session  string         // KindGone
	WindowID string         // KindGone
	From, To string         // KindTransition
	Artifact ArtifactChange // KindArtifact
}

// Timing defaults; tests override them through Options.
const (
	DefaultDebounce   = 200 * time.Millisecond
	DefaultRediscover = 5 * time.Second
	// DefaultFullRefresh is the longest the bus goes without a full refresh.
	// Neither the record compare nor the tmux probe sees every fleet field, so
	// these rely on it to reach clients: transcript-derived tokens, cost and
	// context figures (read from the session logs), the closed ledger and the
	// handles built from it, state.json enrichment, saved group order, remote
	// host caches, and any time-relative value computed while loading.
	DefaultFullRefresh = 30 * time.Second
	subBuffer          = 64
	// goneAfter is how many consecutive refreshes must miss a window before
	// it is reported gone, so one failed tmux call is not a mass exit.
	goneAfter = 2
)

// Options configures a Bus.
type Options struct {
	Debounce   time.Duration
	Rediscover time.Duration
	// FullRefresh bounds the time between full refreshes (default
	// DefaultFullRefresh).
	FullRefresh time.Duration
	// Probe returns a cheap fingerprint of the tmux topology; a rediscover
	// tick refreshes only when it differs from the last one (default
	// tmux.Topology). An error means "assume changed".
	Probe func() (string, error)
	// Prune removes orphan sidecars from the watched windows dirs' runtime
	// dirs; it runs off the bus goroutine, at most once per PruneEvery (default
	// windowstate.PruneSidecars).
	Prune func(runtimeDirs []string)
	// PruneEvery bounds how often Prune runs (default DefaultPruneEvery).
	PruneEvery time.Duration
}

// DefaultPruneEvery is the minimum time between sidecar prunes.
const DefaultPruneEvery = time.Hour

// Bus rebuilds the fleet on windowstate changes and publishes diffs.
type Bus struct {
	src  Source
	opts Options

	mu      sync.Mutex
	loaded  bool
	cur     []Group
	windows map[string]fleet.Window // key: session + "\x00" + window id
	missed  map[string]int
	subs    map[*Subscription]struct{}

	refreshMu sync.Mutex // serializes Refresh

	cacheMu     sync.Mutex
	cacheValid  bool
	recordCache map[string][sha256.Size]byte // record path -> hash ignoring keep-fresh fields
	lastFull    time.Time

	pruneMu   sync.Mutex
	lastPrune time.Time
	pruning   bool

	testErrs <-chan error // tests: stands in for watcher.Errors
}

// NewBus returns a Bus over src. Call Run to start watching.
func NewBus(src Source, opts Options) *Bus {
	if opts.Debounce <= 0 {
		opts.Debounce = DefaultDebounce
	}
	if opts.Rediscover <= 0 {
		opts.Rediscover = DefaultRediscover
	}
	if opts.FullRefresh <= 0 {
		opts.FullRefresh = DefaultFullRefresh
	}
	if opts.Probe == nil {
		opts.Probe = tmux.Topology
	}
	if opts.PruneEvery <= 0 {
		opts.PruneEvery = DefaultPruneEvery
	}
	if opts.Prune == nil {
		opts.Prune = pruneSidecars
	}
	return &Bus{
		src: src, opts: opts,
		windows: make(map[string]fleet.Window),
		missed:  make(map[string]int),
		subs:    make(map[*Subscription]struct{}),
	}
}

// Subscription receives events on C. A subscriber that does not keep up never
// blocks the bus: its backlog is dropped and replaced by one KindFleet event.
type Subscription struct {
	C <-chan Event
	c chan Event
	b *Bus
}

// Close unsubscribes. Safe to call more than once.
func (s *Subscription) Close() {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	delete(s.b.subs, s)
}

// Subscribe returns the current fleet and a subscription for every change
// after it, with no gap between the two. The first call loads the fleet if
// the bus has not yet.
func (b *Bus) Subscribe() ([]Group, *Subscription) {
	b.mu.Lock()
	loaded := b.loaded
	b.mu.Unlock()
	if !loaded {
		b.Refresh()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	c := make(chan Event, subBuffer)
	sub := &Subscription{C: c, c: c, b: b}
	b.subs[sub] = struct{}{}
	return b.cur, sub
}

// Snapshot returns the fleet as of the last refresh.
func (b *Bus) Snapshot() []Group {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cur
}

func key(session, windowID string) string { return session + "\x00" + windowID }

// Refresh rebuilds the fleet, diffs it against the previous one and
// publishes the resulting events. A failed load changes nothing.
func (b *Bus) Refresh() { b.refresh() }

// refresh is Refresh reporting whether the load succeeded.
func (b *Bus) refresh() bool {
	b.refreshMu.Lock()
	defer b.refreshMu.Unlock()
	// Snapshot the records before loading the fleet: a change landing between
	// the two is seen by the load and again by the next compare (one spare
	// refresh), never missed.
	b.mu.Lock()
	known := b.cur
	b.mu.Unlock()
	cache, scanned := scanRecords(known, nil)
	groups, err := b.src.Fleet()
	if err != nil {
		logging.Debug("fleetwatch: loading fleet: %v", err)
		// recordsChanged already cached the change that triggered this
		// refresh; forget the cache so the next event or tick retries.
		b.cacheMu.Lock()
		b.cacheValid = false
		b.cacheMu.Unlock()
		return false
	}
	// Directories of sessions that appeared with this load were not scanned
	// above; scan them now.
	fresh, _ := scanRecords(groups, scanned)
	for k, v := range fresh {
		cache[k] = v
	}
	b.cacheMu.Lock()
	b.recordCache, b.cacheValid, b.lastFull = cache, true, time.Now()
	b.cacheMu.Unlock()

	b.mu.Lock()
	events, next, snapshot := b.diffLocked(groups)
	if b.loaded && (groupOrderChanged(b.cur, snapshot) || shellsChanged(b.cur, snapshot)) {
		events = append(events, Event{Kind: KindFleet, Fleet: snapshot})
	}
	b.cur = snapshot
	b.windows = next
	b.loaded = true
	for _, ev := range events {
		b.publishLocked(ev)
	}
	b.mu.Unlock()
	return true
}

// recordHash hashes a windowstate record without the fields that change on a
// keep-fresh write (ctx_pushed_at, updated_at); key order is normalised.
func recordHash(data []byte) ([sha256.Size]byte, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil {
		return [sha256.Size]byte{}, err
	}
	delete(m, "ctx_pushed_at")
	delete(m, "updated_at")
	canon, err := json.Marshal(m) // map keys marshal sorted
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	return sha256.Sum256(canon), nil
}

// scanRecords hashes every readable *.json record in the windows/ dirs of
// groups, skipping dirs in skipDirs. Unreadable
// or unparseable files are left out, so a later event for one fails open.
// It returns the hashes and the dirs it scanned.
func scanRecords(groups []Group, skipDirs map[string]bool) (map[string][sha256.Size]byte, map[string]bool) {
	out := make(map[string][sha256.Size]byte)
	seen := make(map[string]bool)
	for _, g := range groups {
		dir := windowstate.WindowsDirFor(g.RuntimeDir)
		if dir == "" {
			continue
		}
		dir = filepath.Clean(dir)
		if seen[dir] || skipDirs[dir] {
			continue
		}
		seen[dir] = true
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			p := filepath.Join(dir, e.Name())
			data, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			if h, err := recordHash(data); err == nil {
				out[p] = h
			}
		}
	}
	return out, seen
}

// recordsChanged re-reads the named records and reports whether any differs
// from the cache taken at the last refresh (ignoring keep-fresh fields), was
// created or removed, or could not be read. It fails open: true.
func (b *Bus) recordsChanged(paths []string) bool {
	b.cacheMu.Lock()
	defer b.cacheMu.Unlock()
	if !b.cacheValid {
		return true
	}
	changed := false
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				delete(b.recordCache, p)
			}
			changed = true
			continue
		}
		h, err := recordHash(data)
		if err != nil {
			changed = true
			continue
		}
		if old, ok := b.recordCache[p]; !ok || old != h {
			b.recordCache[p] = h
			changed = true
		}
	}
	return changed
}

// fullRefreshDue reports whether FullRefresh has elapsed since the last one,
// or the last load failed (no valid cache): the next tick or batch retries.
func (b *Bus) fullRefreshDue() bool {
	b.cacheMu.Lock()
	defer b.cacheMu.Unlock()
	if !b.cacheValid {
		return true
	}
	return time.Since(b.lastFull) >= b.opts.FullRefresh
}

// Publish fans an event that does not come from the fleet (KindArtifact) out
// to every subscriber, with the same never-block rule as fleet events.
func (b *Bus) Publish(ev Event) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.publishLocked(ev)
}

// shellsChanged reports whether any group's shell windows differ between prev
// and next. Shells are not windows, so no window event carries a change.
func shellsChanged(prev, next []Group) bool {
	old := make(map[string][]Shell, len(prev))
	for _, g := range prev {
		old[g.Session] = g.Shells
	}
	for _, g := range next {
		if !slices.Equal(old[g.Session], g.Shells) {
			return true
		}
		delete(old, g.Session)
	}
	for _, sh := range old {
		if len(sh) > 0 {
			return true
		}
	}
	return false
}

// groupOrderChanged reports whether the groups present in both prev and next
// are in a different relative order: a saved-order change (the hub or the
// phone moved a project) that no window event would carry.
func groupOrderChanged(prev, next []Group) bool {
	inNext := make(map[string]bool, len(next))
	for _, g := range next {
		inNext[g.Session] = true
	}
	inPrev := make(map[string]bool, len(prev))
	var a, b []string
	for _, g := range prev {
		inPrev[g.Session] = true
		if inNext[g.Session] {
			a = append(a, g.Session)
		}
	}
	for _, g := range next {
		if inPrev[g.Session] {
			b = append(b, g.Session)
		}
	}
	return !slices.Equal(a, b)
}

// diffLocked computes events against b.windows and returns the new window
// map plus the snapshot to expose (groups, with windows that are missing but
// not yet gone kept in place).
func (b *Bus) diffLocked(groups []Group) ([]Event, map[string]fleet.Window, []Group) {
	next := make(map[string]fleet.Window, len(b.windows))
	var events []Event
	for _, g := range groups {
		for _, w := range g.Windows {
			k := key(g.Session, w.WindowID)
			next[k] = w
			delete(b.missed, k)
			prev, seen := b.windows[k]
			if seen && prev == w {
				continue
			}
			events = append(events, Event{Kind: KindWindow, Window: w})
			from := ""
			if seen {
				from = Status(prev)
			}
			if to := Status(w); from != to {
				events = append(events, Event{Kind: KindTransition, Window: w, From: from, To: to})
			}
		}
	}
	snapshot := groups
	for k, prev := range b.windows {
		if _, ok := next[k]; ok {
			continue
		}
		b.missed[k]++
		if b.missed[k] < goneAfter {
			next[k] = prev // keep until the absence is confirmed
			snapshot = keepWindow(snapshot, prev)
			continue
		}
		delete(b.missed, k)
		events = append(events, Event{Kind: KindGone, Session: prev.Session, WindowID: prev.WindowID})
	}
	return events, next, snapshot
}

// keepWindow returns groups with w present, copying only what it changes.
func keepWindow(groups []Group, w fleet.Window) []Group {
	out := make([]Group, len(groups))
	copy(out, groups)
	for i := range out {
		if out[i].Session == w.Session {
			ws := make([]fleet.Window, len(out[i].Windows), len(out[i].Windows)+1)
			copy(ws, out[i].Windows)
			out[i].Windows = append(ws, w)
			return out
		}
	}
	return out
}

// publishLocked fans ev out without blocking. A full subscriber has its
// backlog drained and replaced with a full-fleet event it can always accept.
func (b *Bus) publishLocked(ev Event) {
	for sub := range b.subs {
		select {
		case sub.c <- ev:
		default:
			drain(sub.c)
			select {
			case sub.c <- Event{Kind: KindFleet, Fleet: b.cur}:
			default:
			}
		}
	}
}

// relevantEvent reports whether ev can change a fleet view: a create, write,
// remove or rename of a *.json record. Lock files (CHMOD on every flock'd
// update), .tmp files of the write-then-rename, .gone tombstones and
// CHMOD-only events are noise. Matching on the name suffix works for both
// the kqueue and inotify backends.
func relevantEvent(ev fsnotify.Event) bool {
	if !strings.HasSuffix(ev.Name, ".json") {
		return false
	}
	return ev.Op&(fsnotify.Create|fsnotify.Write|fsnotify.Remove|fsnotify.Rename) != 0
}

func drain(c chan Event) {
	for {
		select {
		case <-c:
		default:
			return
		}
	}
}

// Run watches windowstate directories until ctx is done. A debounced batch of
// record events refreshes only if one of the named records really changed
// (see recordsChanged); every Rediscover tick probes tmux and refreshes only
// if the topology changed; and a full refresh happens at least every
// FullRefresh regardless.
func (b *Bus) Run(ctx context.Context) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		logging.Warn("fleetwatch: fsnotify unavailable, polling only: %v", err)
	}
	var events <-chan fsnotify.Event
	var werrs <-chan error
	if watcher != nil {
		defer func() { _ = watcher.Close() }()
		events = watcher.Events
		werrs = watcher.Errors
	}
	if b.testErrs != nil {
		werrs = b.testErrs
	}
	watched := make(map[string]bool)
	lastProbe, probeErr := b.opts.Probe()
	haveProbe := probeErr == nil
	if !b.refresh() {
		haveProbe = false
	}
	b.syncWatches(watcher, watched)

	tick := time.NewTicker(b.opts.Rediscover)
	defer tick.Stop()
	var debounce *time.Timer
	var fire <-chan time.Time
	defer func() {
		if debounce != nil {
			debounce.Stop()
		}
	}()
	pending := make(map[string]struct{}) // records named by the current batch
	forceFull := false                   // the batch lost events: refresh regardless
	arm := func() {
		// Hooks rewrite windowstate on every tool call: coalesce a burst into
		// one check Debounce after its first event.
		if fire == nil {
			debounce = time.NewTimer(b.opts.Debounce)
			fire = debounce.C
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-events:
			if !relevantEvent(ev) {
				continue
			}
			pending[filepath.Clean(ev.Name)] = struct{}{}
			arm()
		case err := <-werrs:
			// ErrEventOverflow or a backend failure: events were lost.
			logging.Debug("fleetwatch: watcher error: %v", err)
			forceFull = true
			arm()
		case <-fire:
			fire = nil
			paths := make([]string, 0, len(pending))
			for p := range pending {
				paths = append(paths, p)
			}
			clear(pending)
			full := forceFull
			forceFull = false
			if full || b.recordsChanged(paths) || b.fullRefreshDue() {
				b.refresh()
			}
		case <-tick.C:
			p, err := b.opts.Probe()
			if err != nil || !haveProbe || p != lastProbe || b.fullRefreshDue() {
				haveProbe = b.refresh() && err == nil
				lastProbe = p
			}
			b.maybePrune()
			if b.syncWatches(watcher, watched) {
				// A new session's records may have changed before its watch
				// was in place.
				b.refresh()
			}
		}
	}
}

// syncWatches adds watches for new sessions' windows/ dirs and drops those
// of sessions that are gone.
// It reports whether a watch was added.
func (b *Bus) syncWatches(w *fsnotify.Watcher, watched map[string]bool) bool {
	if w == nil {
		return false
	}
	added := false
	want := make(map[string]bool)
	for _, g := range b.Snapshot() {
		if dir := windowstate.WindowsDirFor(g.RuntimeDir); dir != "" {
			want[filepath.Clean(dir)] = true
		}
	}
	for dir := range want {
		if watched[dir] {
			continue
		}
		if err := w.Add(dir); err != nil {
			logging.Debug("fleetwatch: watching %s: %v", dir, err)
			continue // dir may not exist yet; retried on the next tick
		}
		watched[dir] = true
		added = true
	}
	for dir := range watched {
		if !want[dir] {
			_ = w.Remove(dir)
			delete(watched, dir)
		}
	}
	return added
}

// pruneSidecars is the default Options.Prune.
func pruneSidecars(runtimeDirs []string) {
	for _, d := range runtimeDirs {
		if r := windowstate.PruneSidecars(d, time.Now()); r.Locks+r.Tombstones > 0 {
			logging.Debug("fleetwatch: pruned %d locks, %d tombstones in %s", r.Locks, r.Tombstones, d)
		}
	}
}

// maybePrune starts a sidecar prune of the watched sessions' windows dirs when
// PruneEvery has passed since the last one. It never blocks the bus: the work
// runs on its own goroutine, one at a time. Windows dirs full of closed
// windows' lock and tombstone files (over a thousand) cost a kqueue watcher an
// fd and an lstat each.
func (b *Bus) maybePrune() {
	b.pruneMu.Lock()
	if b.pruning || (!b.lastPrune.IsZero() && time.Since(b.lastPrune) < b.opts.PruneEvery) {
		b.pruneMu.Unlock()
		return
	}
	b.pruning = true
	b.lastPrune = time.Now()
	b.pruneMu.Unlock()

	var dirs []string
	seen := map[string]bool{}
	for _, g := range b.Snapshot() {
		if g.RuntimeDir != "" && !seen[g.RuntimeDir] {
			seen[g.RuntimeDir] = true
			dirs = append(dirs, g.RuntimeDir)
		}
	}
	go func() {
		defer func() {
			b.pruneMu.Lock()
			b.pruning = false
			b.pruneMu.Unlock()
		}()
		b.opts.Prune(dirs)
	}()
}
