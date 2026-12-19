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
//
// It also brings the host's attention needs to this machine:
//
//   - A host's pending approval ("approval" event) opens this machine's
//     approval popup through a hidden `agentctl host-approval-popup`
//     process (at most DefaultMaxPopups at once, the rest queued), unless
//     the host's payload hash differs from the one computed here (build
//     skew: nothing is shown, here or on the phone). "approval_resolved"
//     closes it. The verified pending approvals are also kept for this
//     machine's phone (Approvals), until resolved or the stream drops.
//   - A window this machine dispatched there (`dispatch --host`) that goes
//     idle, done or fails to launch gets a one-line `[agentctl]` notice
//     typed into the window that dispatched it (Local.Deliver), once: the
//     notices ledger survives reconnects and restarts.
//   - A remote row that goes blocked raises a desktop notification.
//   - Every RatelimitEvery it swaps plan usage with the host: it stores the
//     host's own 5h/7d readings as peer files (ratelimit.StorePeer) and
//     pushes this machine's own, so each side gates cron on the newest.
//   - Every PresenceEvery it tells the host whether the person is at this
//     machine, so the host holds its phone pushes meanwhile.
package hostwatch

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/hosts"
	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/notify"
	"github.com/blsmth/agentctl/internal/ratelimit"
)

// Defaults for Options.
const (
	DefaultRescan   = 10 * time.Second
	DefaultDebounce = 500 * time.Millisecond
	// DefaultPresenceEvery is how often the person's presence at this
	// machine is reported to each host (the host counts a report for 45s).
	DefaultPresenceEvery = 20 * time.Second
	// DefaultNoticeRetry is how often an undelivered notice is retried.
	DefaultNoticeRetry = 15 * time.Second
	// presenceTimeout bounds one presence report.
	presenceTimeout = 10 * time.Second
	// DefaultRatelimitEvery is how often plan usage is swapped with each host.
	DefaultRatelimitEvery = 60 * time.Second
	// ratelimitTimeout bounds one usage exchange call.
	ratelimitTimeout = 15 * time.Second
)

// Streamer is a host's event stream (hosts.Client.Events).
type Streamer interface {
	Events(ctx context.Context) <-chan hosts.Event
}

// Presencer is implemented by a Streamer that can report presence to its
// host (hosts.Client.ReportPresence).
type Presencer interface {
	ReportPresence(ctx context.Context, laptopActive bool) error
}

// RateExchanger is implemented by a Streamer that can swap plan usage with
// its host (hosts.Client.Ratelimits and PushRatelimits).
type RateExchanger interface {
	Ratelimits(ctx context.Context) ([]ratelimit.AccountLimits, error)
	PushRatelimits(ctx context.Context, accounts []ratelimit.AccountLimits) error
}

// Local is what the watcher needs from this machine's serve. Either func may
// be nil (that part is then off).
type Local struct {
	// LaptopActive reports whether the person is at this machine (serve's
	// laptop activity probe).
	LaptopActive func() bool
	// Deliver types a one-line notice into this machine's window
	// parentWindow, through serve's guarded inject path (queued when the
	// agent is working, refused on a dialog), only while the window still
	// runs session parentSession. ErrNoticeUndeliverable drops the notice;
	// any other error retries it.
	Deliver func(parentWindow, parentSession, text string) error
	// Changed is told after a host's cache is written or its pending
	// approvals change, so serve can update the phone. It must not block.
	Changed func()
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

	// Spawn starts a host approval popup process; nil means `agentctl
	// host-approval-popup` (refused in tests). MaxPopups bounds the
	// concurrent ones (default DefaultMaxPopups).
	Spawn     SpawnFunc
	MaxPopups int
	// Alert raises a desktop notification; nil means
	// notify.NotifyWithOptions.
	Alert func(notify.Options)
	// Config reads the remote_hosts settings, per event; nil means the
	// global config.
	Config func() config.RemoteHostsConfig
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// PresenceEvery and NoticeRetry default to DefaultPresenceEvery and
	// DefaultNoticeRetry.
	PresenceEvery time.Duration
	NoticeRetry   time.Duration
	// RatelimitEvery defaults to DefaultRatelimitEvery. LocalLimits (default
	// ratelimit.LocalSnapshot) reads this machine's own usage and StorePeer
	// (default ratelimit.StorePeer) records a host's.
	RatelimitEvery time.Duration
	LocalLimits    func() []ratelimit.AccountLimits
	StorePeer      func(host string, in []ratelimit.AccountLimits, now time.Time) (int, error)
}

// Watcher follows every paired host. Run it once.
type Watcher struct {
	opts   Options
	popups *popups

	mu  sync.Mutex
	loc Local
	// approvals are the hosts' pending approvals by host, then ID.
	approvals map[string]map[string]hosts.Approval
}

// Store is the host record store the watcher follows.
func (w *Watcher) Store() *hosts.Store { return w.opts.Store }

// StateDir is where the watcher writes the hosts' caches.
func (w *Watcher) StateDir() string { return w.opts.StateDir }

// SetLocal connects the watcher to this machine's serve. Call it before
// Start.
func (w *Watcher) SetLocal(l Local) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.loc = l
}

func (w *Watcher) local() Local {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.loc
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
	if opts.Spawn == nil {
		opts.Spawn = spawnPopupProcess
	}
	if opts.MaxPopups <= 0 {
		opts.MaxPopups = DefaultMaxPopups
	}
	if opts.Alert == nil {
		opts.Alert = notify.NotifyWithOptions
	}
	if opts.Config == nil {
		opts.Config = func() config.RemoteHostsConfig { return config.Load().RemoteHosts }
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.PresenceEvery <= 0 {
		opts.PresenceEvery = DefaultPresenceEvery
	}
	if opts.NoticeRetry <= 0 {
		opts.NoticeRetry = DefaultNoticeRetry
	}
	if opts.RatelimitEvery <= 0 {
		opts.RatelimitEvery = DefaultRatelimitEvery
	}
	if opts.LocalLimits == nil {
		opts.LocalLimits = ratelimit.LocalSnapshot
	}
	if opts.StorePeer == nil {
		opts.StorePeer = ratelimit.StorePeer
	}
	return &Watcher{opts: opts, popups: newPopups(opts.Spawn, opts.MaxPopups)}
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
	defer w.popups.close()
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

// hostState is one host goroutine's view, written to the cache, and its
// completion notices.
type hostState struct {
	name  string
	cache hosts.FleetCache
	// notices is the delivered-notices ledger; pending the notices not yet
	// typed into their parent window.
	notices *hosts.Notices
	pending map[hosts.NoticeKey]pendingNotice
}

// watchHost follows h's stream until ctx ends.
func (w *Watcher) watchHost(ctx context.Context, h hosts.Host) {
	st := &hostState{name: h.Name, cache: hosts.FleetCache{PairedAt: h.PairedAt}, pending: map[hosts.NoticeKey]pendingNotice{}}
	// The approvals end with the stream that reported them (a re-pair, the
	// record removed, or serve stopping).
	defer w.dropApprovals(h.Name)
	var err error
	if st.notices, err = hosts.LoadNotices(w.opts.StateDir, h.Name); err != nil {
		logging.Warn("hostwatch: %v", err)
	}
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
	if p, ok := s.(Presencer); ok && h.Allows(hosts.ScopeRead) {
		var pwg sync.WaitGroup
		pwg.Go(func() { w.reportPresence(sctx, h.Name, p) })
		defer pwg.Wait()
		defer scancel()
	}
	if x, ok := s.(RateExchanger); ok && h.Allows(hosts.ScopeRead) {
		var rwg sync.WaitGroup
		rwg.Go(func() { w.exchangeLimits(sctx, h, x) })
		defer rwg.Wait()
		defer scancel()
	}
	retry := time.NewTicker(w.opts.NoticeRetry)
	defer retry.Stop()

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
		case <-retry.C:
			w.deliverNotices(h, st, w.opts.Now())
		case ev, ok := <-events:
			if !ok {
				events = nil // closed only once sctx ends
				continue
			}
			now := w.opts.Now()
			w.approvalEvent(h, ev)
			if ev.Type == hosts.EventDisconnected {
				w.dropApprovals(h.Name)
			}
			prev := st.cache.Groups
			res := st.apply(ev, now)
			if res == applyDebounced && changesWindows(ev.Type) {
				w.observe(h, st, prev, now)
				w.deliverNotices(h, st, now)
			}
			switch res {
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

// changesWindows reports whether an event of type typ can change the rows.
func changesWindows(typ string) bool {
	return typ == "fleet" || typ == "window" || typ == "gone"
}

// approvalEvent opens or closes this machine's popup for a host approval
// event. An approval is shown only when the popups are on, the credential
// may answer it (approve scope), and its payload hash matches the one
// computed here.
func (w *Watcher) approvalEvent(h hosts.Host, ev hosts.Event) {
	switch ev.Type {
	case "approval":
		var a hosts.Approval
		if err := json.Unmarshal(ev.Data, &a); err != nil {
			logging.Debug("hostwatch: %s: approval event: %v", h.Name, err)
			return
		}
		if !h.Allows(hosts.ScopeApprove) {
			return
		}
		if !a.PayloadOK() {
			logging.Warn("hostwatch: %s approval %s: payload hash mismatch (build skew between this machine and %s); not shown here or on this machine's phone; answer it on %s or its own phone", h.Name, hosts.Clean(a.ID), h.Name, h.Name)
			return
		}
		w.trackApproval(h.Name, a)
		if w.opts.Config().ApprovalPopupsEnabled() {
			w.popups.open(h.Name, a.ID)
		}
	case "approval_resolved":
		var r hosts.ApprovalResolved
		if err := json.Unmarshal(ev.Data, &r); err != nil {
			logging.Debug("hostwatch: %s: approval_resolved event: %v", h.Name, err)
			return
		}
		w.untrackApproval(h.Name, r.ID)
		w.popups.resolve(h.Name, r.ID)
	}
}

// HostApproval is a host's pending approval this machine may show (and
// answer): its credential has the approve scope and the host's payload
// hash matched the one computed here.
type HostApproval struct {
	Host     string
	Approval hosts.Approval
}

// Approvals returns the hosts' pending approvals, oldest first, leaving out
// those past their deadline. A host's list is emptied when its stream
// drops; the host sends its pending approvals again when it reconnects.
func (w *Watcher) Approvals() []HostApproval {
	now := w.opts.Now()
	w.mu.Lock()
	var out []HostApproval
	for host, m := range w.approvals {
		for _, a := range m {
			if d := a.DeadlineTime(); !d.IsZero() && now.After(d) {
				continue
			}
			out = append(out, HostApproval{Host: host, Approval: a})
		}
	}
	w.mu.Unlock()
	slices.SortFunc(out, func(a, b HostApproval) int {
		return cmp.Or(cmp.Compare(a.Approval.Opened, b.Approval.Opened), cmp.Compare(a.Host, b.Host), cmp.Compare(a.Approval.ID, b.Approval.ID))
	})
	return out
}

// trackApproval records a pending host approval and tells serve.
func (w *Watcher) trackApproval(host string, a hosts.Approval) {
	w.mu.Lock()
	if w.approvals == nil {
		w.approvals = map[string]map[string]hosts.Approval{}
	}
	if w.approvals[host] == nil {
		w.approvals[host] = map[string]hosts.Approval{}
	}
	w.approvals[host][a.ID] = a
	w.mu.Unlock()
	w.changed()
}

// untrackApproval forgets a resolved host approval.
func (w *Watcher) untrackApproval(host, id string) {
	w.mu.Lock()
	_, ok := w.approvals[host][id]
	delete(w.approvals[host], id)
	w.mu.Unlock()
	if ok {
		w.changed()
	}
}

// dropApprovals forgets every approval of host: its stream is down, so
// nothing would say when they resolve.
func (w *Watcher) dropApprovals(host string) {
	w.mu.Lock()
	n := len(w.approvals[host])
	delete(w.approvals, host)
	w.mu.Unlock()
	if n > 0 {
		w.changed()
	}
}

// changed tells serve that the hosts' rows or approvals changed.
func (w *Watcher) changed() {
	if c := w.local().Changed; c != nil {
		c()
	}
}

// reportPresence tells the host every PresenceEvery whether the person is
// at this machine, until ctx ends. A host without the route (older build)
// is not asked again.
func (w *Watcher) reportPresence(ctx context.Context, name string, p Presencer) {
	tick := time.NewTicker(w.opts.PresenceEvery)
	defer tick.Stop()
	for {
		active := w.local().LaptopActive
		if active != nil {
			rctx, cancel := context.WithTimeout(ctx, presenceTimeout)
			err := p.ReportPresence(rctx, active())
			cancel()
			if e, ok := errors.AsType[*hosts.APIError](err); ok && e.Status == http.StatusNotFound {
				logging.Log("hostwatch: %s does not take presence reports (older agentctl); its phone pushes ignore this machine", name)
				return
			}
			if err != nil && ctx.Err() == nil {
				logging.Debug("hostwatch: %s: presence: %v", name, err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// exchangeLimits swaps plan usage with the host every RatelimitEvery until
// ctx ends: its readings come in (read scope), this machine's go out (act
// scope, skipped without it). A host without the routes (older build) is not
// asked again.
func (w *Watcher) exchangeLimits(ctx context.Context, h hosts.Host, x RateExchanger) {
	tick := time.NewTicker(w.opts.RatelimitEvery)
	defer tick.Stop()
	for {
		rctx, cancel := context.WithTimeout(ctx, ratelimitTimeout)
		err := w.exchangeOnce(rctx, h, x)
		cancel()
		if e, ok := errors.AsType[*hosts.APIError](err); ok && e.Status == http.StatusNotFound {
			logging.Log("hostwatch: %s does not share plan usage (older agentctl)", h.Name)
			return
		}
		if err != nil && ctx.Err() == nil {
			logging.Debug("hostwatch: %s: plan usage: %v", h.Name, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (w *Watcher) exchangeOnce(ctx context.Context, h hosts.Host, x RateExchanger) error {
	theirs, err := x.Ratelimits(ctx)
	if err != nil {
		return err
	}
	if _, err := w.opts.StorePeer(h.Name, theirs, w.opts.Now()); err != nil {
		return err
	}
	if !h.Allows(hosts.ScopeAct) {
		return nil
	}
	return x.PushRatelimits(ctx, w.opts.LocalLimits())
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
	w.changed()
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
