// Package hostwatch is the laptop side of fleet federation inside `agentctl
// serve`: one goroutine per paired host (internal/hosts) follows the host's
// event stream and keeps <StateDir>/hosts/<name>/fleet.json current, which
// the hub and `agentctl status` merge with this machine's fleet
// (hosts.RemoteGroups). Host records are re-read every Rescan, so `agentctl
// host add|rm` take effect without a restart.
//
// A host that refuses the credential (401/403) is marked revoked in its
// cache and is not retried until its record changes: hammering a revoked
// token helps nobody.
package hostwatch

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/hosts"
	"github.com/blsmth/agentctl/internal/logging"
)

// Defaults for Options.
const (
	DefaultRescan   = 10 * time.Second
	DefaultDebounce = 500 * time.Millisecond
)

// Streamer is a host's event stream (hosts.Client.Events).
type Streamer interface {
	Events(ctx context.Context) <-chan hosts.Event
}

// Options configures a Watcher.
type Options struct {
	// Store lists the host records; StateDir is where the caches go.
	Store    *hosts.Store
	StateDir string
	// Rescan is how often the records are re-read (default 10s) and
	// Debounce how long cache writes are coalesced (default 500ms).
	Rescan   time.Duration
	Debounce time.Duration
	// Dial opens a host's stream; nil means hosts.NewClient.
	Dial func(hosts.Host) (Streamer, error)
	// OnWrite, when set, runs after each cache write with the host's name and
	// what was written (tests).
	OnWrite func(name string, c hosts.FleetCache)
}

// Watcher follows every paired host. Run it once.
type Watcher struct {
	opts Options
}

// New returns a Watcher with opts' defaults filled in.
func New(opts Options) *Watcher {
	if opts.Rescan <= 0 {
		opts.Rescan = DefaultRescan
	}
	if opts.Debounce <= 0 {
		opts.Debounce = DefaultDebounce
	}
	if opts.Dial == nil {
		opts.Dial = func(h hosts.Host) (Streamer, error) { return hosts.NewClient(h) }
	}
	return &Watcher{opts: opts}
}

// running is one host's goroutine.
type running struct {
	host   hosts.Host
	cancel context.CancelFunc
	done   chan struct{}
}

func (r *running) stop() {
	r.cancel()
	<-r.done
}

// Run follows the hosts until ctx ends, then stops every host goroutine and
// returns once they all have.
func (w *Watcher) Run(ctx context.Context) {
	active := map[string]*running{}
	defer func() {
		for _, r := range active {
			r.cancel()
		}
		for _, r := range active {
			<-r.done
		}
	}()
	w.sync(ctx, active)
	tick := time.NewTicker(w.opts.Rescan)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			w.sync(ctx, active)
		}
	}
}

// sync starts a goroutine for each new host, and restarts or stops those
// whose record changed or went away.
func (w *Watcher) sync(ctx context.Context, active map[string]*running) {
	list, err := w.opts.Store.List()
	if err != nil {
		logging.Debug("hostwatch: %v", err)
	}
	want := make(map[string]hosts.Host, len(list))
	for _, h := range list {
		want[h.Name] = h
	}
	for name, r := range active {
		if h, ok := want[name]; !ok || !sameRecord(r.host, h) {
			r.stop()
			delete(active, name)
		}
	}
	for name, h := range want {
		if _, ok := active[name]; ok {
			continue
		}
		hctx, cancel := context.WithCancel(ctx)
		r := &running{host: h, cancel: cancel, done: make(chan struct{})}
		active[name] = r
		go func() {
			defer close(r.done)
			w.watchHost(hctx, h)
		}()
	}
}

// sameRecord reports whether two records of one host name connect the same
// way; any difference (a re-pair) restarts the host's stream.
func sameRecord(a, b hosts.Host) bool {
	return a.URL == b.URL && a.Token == b.Token && a.CAPEM == b.CAPEM && a.PairedAt.Equal(b.PairedAt)
}

// hostState is one host goroutine's view, written to the cache.
type hostState struct {
	name  string
	cache hosts.FleetCache
}

// watchHost follows h's stream until ctx ends.
func (w *Watcher) watchHost(ctx context.Context, h hosts.Host) {
	st := &hostState{name: h.Name, cache: hosts.FleetCache{PairedAt: h.PairedAt}}
	if prev, err := hosts.ReadCache(w.opts.StateDir, h.Name); err == nil {
		// Keep the last known rows until the host answers.
		st.cache.Groups, st.cache.FetchedAt = prev.Groups, prev.FetchedAt
		st.cache.DisconnectedAt = prev.DisconnectedAt
		if prev.Revoked && prev.PairedAt.Equal(h.PairedAt) {
			// Same record that was refused: wait for a re-pair.
			<-ctx.Done()
			return
		}
	}
	s, err := w.opts.Dial(h)
	if err != nil {
		logging.Warn("hostwatch: %s: %v", h.Name, err)
		st.disconnect(time.Now(), err)
		w.write(st)
		<-ctx.Done()
		return
	}
	sctx, scancel := context.WithCancel(ctx)
	defer scancel()
	events := s.Events(sctx)

	var timer *time.Timer
	var fire <-chan time.Time
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	schedule := func() {
		if fire == nil {
			timer = time.NewTimer(w.opts.Debounce)
			fire = timer.C
		}
	}
	flush := func() {
		if timer != nil {
			timer.Stop()
		}
		fire = nil
		w.write(st)
	}
	for {
		select {
		case <-ctx.Done():
			if fire != nil {
				flush()
			}
			return
		case <-fire:
			fire = nil
			w.write(st)
		case ev, ok := <-events:
			if !ok {
				events = nil // closed only once sctx ends
				continue
			}
			switch st.apply(ev, time.Now()) {
			case applyDebounced:
				schedule()
			case applyNow:
				flush()
			case applyRevoked:
				logging.Warn("hostwatch: %s refused this machine's credential (%v); not retrying: pair it again with `agentctl host add`", h.Name, ev.Err)
				flush()
				scancel()
				events = nil
			}
		}
	}
}

// What apply asks the loop to do.
type applyResult int

const (
	applyNone      applyResult = iota
	applyDebounced             // write within Debounce
	applyNow                   // write at once (a disconnect)
	applyRevoked               // write at once and stop the stream
)

// apply folds one stream event into the state.
func (st *hostState) apply(ev hosts.Event, now time.Time) applyResult {
	c := &st.cache
	switch ev.Type {
	case hosts.EventConnected:
		if !c.Connected {
			logging.Log("hostwatch: %s connected", st.name)
		}
		c.Connected, c.Error, c.Revoked, c.DisconnectedAt = true, "", false, time.Time{}
		c.FetchedAt = now
		return applyDebounced
	case hosts.EventPing:
		c.FetchedAt = now
		return applyDebounced
	case hosts.EventDisconnected:
		if c.Connected {
			logging.Log("hostwatch: %s disconnected: %v", st.name, ev.Err)
		}
		st.disconnect(now, ev.Err)
		if hosts.IsAuthError(ev.Err) {
			c.Revoked = true
			return applyRevoked
		}
		return applyNow
	case "fleet":
		var body hosts.FleetBody
		if err := json.Unmarshal(ev.Data, &body); err != nil {
			logging.Debug("hostwatch: %s: fleet event: %v", st.name, err)
			return applyNone
		}
		c.Groups, c.FetchedAt = body.Groups, now
		return applyDebounced
	case "window":
		var win fleet.Window
		if err := json.Unmarshal(ev.Data, &win); err != nil || win.WindowID == "" {
			logging.Debug("hostwatch: %s: window event: %v", st.name, err)
			return applyNone
		}
		c.Groups, c.FetchedAt = upsertWindow(c.Groups, win), now
		return applyDebounced
	case "gone":
		var g struct {
			Session  string `json:"session"`
			WindowID string `json:"window_id"`
		}
		if err := json.Unmarshal(ev.Data, &g); err != nil {
			logging.Debug("hostwatch: %s: gone event: %v", st.name, err)
			return applyNone
		}
		c.Groups, c.FetchedAt = removeWindow(c.Groups, g.Session, g.WindowID), now
		return applyDebounced
	}
	// approval, artifact, ...: later PRs. Still proof of life.
	c.FetchedAt = now
	return applyNone
}

// disconnect marks the host down at now (keeping the rows), recording when
// it went down the first time.
func (st *hostState) disconnect(now time.Time, err error) {
	c := &st.cache
	if c.Connected || c.DisconnectedAt.IsZero() {
		c.DisconnectedAt = now
	}
	c.Connected = false
	if err != nil {
		c.Error = err.Error()
	}
}

// write saves the cache (errors are logged: the next event retries).
func (w *Watcher) write(st *hostState) {
	if err := hosts.WriteCache(w.opts.StateDir, st.name, st.cache); err != nil {
		logging.Warn("hostwatch: %v", err)
		return
	}
	if w.opts.OnWrite != nil {
		w.opts.OnWrite(st.name, st.cache)
	}
}

// upsertWindow returns groups with win replacing the window of the same ID
// in its session (or added, with a new group when the session is new). The
// slices it changes are copied: a written cache is never mutated.
func upsertWindow(groups []hosts.Group, win fleet.Window) []hosts.Group {
	out := make([]hosts.Group, len(groups))
	copy(out, groups)
	for i := range out {
		if out[i].Session != win.Session {
			continue
		}
		ws := make([]fleet.Window, 0, len(out[i].Windows)+1)
		found := false
		for _, w := range out[i].Windows {
			if w.WindowID == win.WindowID {
				w, found = win, true
			}
			ws = append(ws, w)
		}
		if !found {
			ws = append(ws, win)
		}
		out[i].Windows = ws
		out[i].Rollup = rollupOf(ws)
		return out
	}
	return append(out, hosts.Group{Session: win.Session, Project: win.Project, Windows: []fleet.Window{win}, Rollup: rollupOf([]fleet.Window{win})})
}

// removeWindow returns groups without the window (session, id). The group
// stays, as the host's own fleet keeps a session with no agents.
func removeWindow(groups []hosts.Group, session, id string) []hosts.Group {
	out := make([]hosts.Group, len(groups))
	copy(out, groups)
	for i := range out {
		if out[i].Session != session {
			continue
		}
		ws := make([]fleet.Window, 0, len(out[i].Windows))
		for _, w := range out[i].Windows {
			if w.WindowID != id {
				ws = append(ws, w)
			}
		}
		out[i].Windows = ws
		out[i].Rollup = rollupOf(ws)
	}
	return out
}

// rollupOf is the group rollup of ws: blocked > working > done > idle.
func rollupOf(ws []fleet.Window) string {
	r := fleet.RollupIdle
	for _, w := range ws {
		switch {
		case w.State == "blocked":
			r = min(r, fleet.RollupBlocked)
		case w.State == "working":
			r = min(r, fleet.RollupWorking)
		case w.Done:
			r = min(r, fleet.RollupDone)
		}
	}
	return r.String()
}

// Start runs w in a goroutine tracked by wg (serve.Server's background
// group), so Server.Close joins it.
func (w *Watcher) Start(ctx context.Context, wg *sync.WaitGroup) {
	wg.Go(func() { w.Run(ctx) })
}
