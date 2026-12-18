package fleetwatch

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io/fs"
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
	// DefaultMinEventGap is the least time between two event-driven
	// refreshes. One busy agent rewrites its record ~25 times a minute with
	// real changes (a tool's pending set and clear, cost pushes) that the
	// debounce rarely merges; events arriving inside the gap are coalesced
	// into the refresh at its end, never dropped. A blocked window therefore
	// reaches clients at most about this long after its write.
	DefaultMinEventGap = time.Second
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
	// MinEventGap is the least time from one event-driven refresh to the
	// next (default DefaultMinEventGap). Ticks and the fallback ignore it.
	MinEventGap time.Duration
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
	recordCache map[string][sha256.Size]byte // record path -> recordHash
	lastFull    time.Time

	// records is the stat-gated record cache shared with fleet loads
	// (windowstate.Records), so a changed record is parsed once per load.
	records  *windowstate.RecordCache
	hashMu   sync.Mutex
	hashMemo map[string]hashMemo // record path -> hash of its parse generation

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
	if opts.MinEventGap <= 0 {
		opts.MinEventGap = DefaultMinEventGap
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
		windows:  make(map[string]fleet.Window),
		missed:   make(map[string]int),
		subs:     make(map[*Subscription]struct{}),
		records:  windowstate.Records(),
		hashMemo: make(map[string]hashMemo),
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
	cache, scanned := b.scanRecords(known, nil)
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
	fresh, _ := b.scanRecords(groups, scanned)
	for k, v := range fresh {
		cache[k] = v
	}
	b.pruneHashMemo(cache)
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

// hashMemo is a record's recordHash for one parse generation.
type hashMemo struct {
	gen  uint64
	hash [sha256.Size]byte
}

// recordHash hashes a windowstate record without the fields that change
// with nothing visible changing: the keep-fresh stamps (ctx_pushed_at,
// updated_at) and the statusline's log_pr scan cursor (offset, size). The PR
// the scan found (number, URL) still counts. Unknown keys are not hashed:
// nothing the fleet renders comes from them.
func recordHash(ws windowstate.WindowState) ([sha256.Size]byte, error) {
	ws.UpdatedAt = time.Time{}
	ws.CtxPushedAt = time.Time{}
	ws.LogPR.Offset, ws.LogPR.Size = 0, 0
	data, err := json.Marshal(ws) // map keys marshal sorted
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	return sha256.Sum256(data), nil
}

// hashOf returns r's recordHash, computed once per parse generation.
func (b *Bus) hashOf(path string, r windowstate.CachedRecord) ([sha256.Size]byte, bool) {
	b.hashMu.Lock()
	defer b.hashMu.Unlock()
	if m, ok := b.hashMemo[path]; ok && m.gen == r.Gen {
		return m.hash, true
	}
	h, err := recordHash(r.State)
	if err != nil {
		delete(b.hashMemo, path)
		return h, false
	}
	b.hashMemo[path] = hashMemo{gen: r.Gen, hash: h}
	return h, true
}

// pruneHashMemo drops memoized hashes of records a refresh no longer saw.
func (b *Bus) pruneHashMemo(keep map[string][sha256.Size]byte) {
	b.hashMu.Lock()
	defer b.hashMu.Unlock()
	for p := range b.hashMemo {
		if _, ok := keep[p]; !ok {
			delete(b.hashMemo, p)
		}
	}
}

// scanRecords hashes every readable *.json record in the windows/ dirs of
// groups, skipping dirs in skipDirs. Records come from the shared record
// cache, so only files that changed since the last read are parsed, and the
// fleet load that follows parses none of them again. Unreadable or
// unparseable files are left out, so a later event for one fails open.
// It returns the hashes and the dirs it scanned.
func (b *Bus) scanRecords(groups []Group, skipDirs map[string]bool) (map[string][sha256.Size]byte, map[string]bool) {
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
		for id, r := range b.records.Scan(dir) {
			p := filepath.Join(dir, id+".json")
			if h, ok := b.hashOf(p, r); ok {
				out[p] = h
			}
		}
	}
	return out, seen
}

// recordsChanged re-reads the named records and reports whether any differs
// from the cache taken at the last refresh (ignoring the fields recordHash
// skips), was created or removed, or could not be read. It fails open: true.
func (b *Bus) recordsChanged(paths []string) bool {
	b.cacheMu.Lock()
	defer b.cacheMu.Unlock()
	if !b.cacheValid {
		return true
	}
	changed := false
	for _, p := range paths {
		r, err := b.records.Read(p)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				delete(b.recordCache, p)
			}
			changed = true
			continue
		}
		h, ok := b.hashOf(p, r)
		if !ok {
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
// (see recordsChanged), and never sooner than MinEventGap after the last
// event-driven refresh; every Rediscover tick probes tmux and refreshes only
// if the topology changed; and a full refresh happens at least every
// FullRefresh regardless.
func (b *Bus) Run(ctx context.Context) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		logging.Warn("fleetwatch: fsnotify unavailable, polling only: %v", err)
	}
	var w dirWatcher
	var events <-chan fsnotify.Event
	var werrs <-chan error
	if watcher != nil {
		defer func() { _ = watcher.Close() }()
		w = watcher
		events = watcher.Events
		werrs = watcher.Errors
	}
	if b.testErrs != nil {
		werrs = b.testErrs
	}
	b.loop(ctx, w, events, werrs)
}

// dirWatcher is the part of *fsnotify.Watcher syncWatches uses.
type dirWatcher interface {
	Add(name string) error
	Remove(name string) error
}

// loop is Run's event loop over a watcher (nil: polling only) and its
// channels, separate so tests can drive it with fakes on a fake clock.
func (b *Bus) loop(ctx context.Context, w dirWatcher, events <-chan fsnotify.Event, werrs <-chan error) {
	watched := make(map[string]int) // watched dir -> consecutive syncs it was not wanted
	lastProbe, probeErr := b.opts.Probe()
	haveProbe := probeErr == nil
	if !b.refresh() {
		haveProbe = false
	}
	b.syncWatches(w, watched)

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
	var lastEventLoad time.Time          // start of the last event-driven refresh
	after := func(d time.Duration) {
		debounce = time.NewTimer(d)
		fire = debounce.C
	}
	arm := func() {
		// Hooks rewrite windowstate on every tool call: coalesce a burst into
		// one check Debounce after its first event.
		if fire == nil {
			after(b.opts.Debounce)
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-events:
			if dir := filepath.Clean(ev.Name); isWatched(watched, dir) && ev.Op&(fsnotify.Remove|fsnotify.Rename) != 0 {
				// The watched dir itself went away (the backend dropped its
				// watch): forget it, so the next tick re-adds it if the
				// session recreates it.
				delete(watched, dir)
				continue
			}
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
			if !lastEventLoad.IsZero() {
				if wait := b.opts.MinEventGap - time.Since(lastEventLoad); wait > 0 {
					// Too soon after the last event refresh: hold the batch
					// (later events join it) until the gap is up.
					after(wait)
					continue
				}
			}
			paths := make([]string, 0, len(pending))
			for p := range pending {
				paths = append(paths, p)
			}
			clear(pending)
			full := forceFull
			forceFull = false
			if full || b.recordsChanged(paths) || b.fullRefreshDue() {
				lastEventLoad = time.Now()
				b.refresh()
			}
		case <-tick.C:
			p, err := b.opts.Probe()
			if err != nil || !haveProbe || p != lastProbe || b.fullRefreshDue() {
				haveProbe = b.refresh() && err == nil
				lastProbe = p
			}
			b.maybePrune()
			if b.syncWatches(w, watched) {
				// A new session's records may have changed before its watch
				// was in place.
				b.refresh()
			}
		}
	}
}

// isWatched reports whether dir is a key of watched.
func isWatched(watched map[string]int, dir string) bool {
	_, ok := watched[dir]
	return ok
}

// syncWatches adds watches for new sessions' windows/ dirs and drops those
// of sessions that are gone. It reports whether a watch was added.
//
// A dir leaves the snapshot for one load whenever that load could not see its
// session (a failed tmux listing renders no local sessions; a registry entry
// briefly unreadable changes a session's RuntimeDir), and dropping its watch
// there meant re-adding it, and a full refresh, on the next tick. So a watch
// is dropped only after goneAfter consecutive syncs without its dir; a dir
// that really went away is forgotten by the loop on its Remove event.
func (b *Bus) syncWatches(w dirWatcher, watched map[string]int) bool {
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
		if _, ok := watched[dir]; ok {
			watched[dir] = 0
			continue
		}
		if err := w.Add(dir); err != nil {
			logging.Debug("fleetwatch: watching %s: %v", dir, err)
			continue // dir may not exist yet; retried on the next tick
		}
		watched[dir] = 0
		added = true
	}
	for dir := range watched {
		if want[dir] {
			continue
		}
		watched[dir]++
		if watched[dir] >= goneAfter {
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
