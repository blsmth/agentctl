package hosts

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/servectl"
)

// Direct fetch tuning for readers running without the laptop's serve.
const (
	// directFetchEvery is how old a cache (or the last failed attempt) must
	// be before a reader fetches the host itself.
	directFetchEvery = 10 * time.Second
	// directFetchTimeout bounds one direct fetch, so a down host costs a
	// reader at most this long.
	directFetchTimeout = 2 * time.Second
)

// Merger adds the paired hosts' cached fleets to this machine's. The zero
// value is not usable; see DefaultMerger.
type Merger struct {
	Store    *Store
	StateDir string
	// StaleAfter is how old a cache may get before its rows read as last
	// known; 0 reads remote_hosts.stale_after_seconds, only once a host is
	// paired.
	StaleAfter time.Duration
	Now        func() time.Time
	// ServeWatching reports whether this machine's serve is up and advertises
	// hostwatch, and so keeps the caches fresh itself. A serve started before
	// hostwatch existed does not, and its caches are never refreshed. Asked
	// only when a cache is old.
	ServeWatching func() bool
	// Fetch fetches a host's own windows directly (GET /v1/fleet?local=1).
	Fetch func(ctx context.Context, h Host) ([]Group, error)
}

// DefaultMerger is the Merger over the agentctl state dir and config.
func DefaultMerger() (*Merger, error) {
	store, err := DefaultStore()
	if err != nil {
		return nil, err
	}
	return &Merger{
		Store:    store,
		StateDir: store.Root(),
		Now:      time.Now,
		ServeWatching: func() bool {
			dir, err := servectl.Dir()
			return err == nil && servectl.HasFeature(dir, FeatureHostWatch)
		},
		Fetch: fetchFleet,
	}, nil
}

func fetchFleet(ctx context.Context, h Host) ([]Group, error) {
	c, err := NewClient(h)
	if err != nil {
		return nil, err
	}
	return c.Fleet(ctx)
}

// RemoteGroups is the paired hosts' groups from DefaultMerger, or nil.
func RemoteGroups() []fleet.Group {
	m, err := DefaultMerger()
	if err != nil {
		return nil
	}
	return m.Remote(context.Background())
}

// Remote returns each paired host's groups, hosts in name order and groups
// in the host's order, with Host set on every group, row and window. A host
// whose rows are not current (unreachable, revoked, or a cache older than
// StaleAfter) has HostState set on its groups; one with no rows to show
// gets a single empty group carrying the HostState, so readers can still
// say it is down.
//
// The laptop's serve keeps the caches fresh, when it runs hostwatch. A reader
// fetches a host directly (2s timeout, every host in parallel, the result
// written back to the cache) when serve does not advertise hostwatch and the
// cache (or last failed attempt) is older than 10s, or when serve does but
// the cache is missing or older than StaleAfter (hostwatch is stuck or not
// started yet).
func (m *Merger) Remote(ctx context.Context) []fleet.Group {
	list, err := m.Store.List()
	if err != nil {
		logging.Debug("hosts: %v", err)
	}
	if len(list) == 0 {
		return nil
	}
	if m.StaleAfter <= 0 {
		m.StaleAfter = config.Load().RemoteHosts.EffectiveStaleAfter()
	}
	now := m.Now()
	caches := make([]FleetCache, len(list))
	missing := make([]bool, len(list))
	var due []int
	for i, h := range list {
		c, err := ReadCache(m.StateDir, h.Name)
		if err != nil && !cacheMissing(err) {
			logging.Debug("hosts: %v", err)
		}
		caches[i], missing[i] = c, err != nil
		if m.fetchDue(c, err != nil, h, now) {
			due = append(due, i)
		}
	}
	if len(due) > 0 && m.ServeWatching() {
		// serve keeps these fresh: only fetch what it has let go stale.
		var stale []int
		for _, i := range due {
			if missing[i] || caches[i].FetchedAt.IsZero() || now.Sub(caches[i].FetchedAt) > m.StaleAfter {
				stale = append(stale, i)
			}
		}
		due = stale
	}
	if len(due) > 0 {
		m.fetchAll(ctx, list, caches, missing, due)
	}
	var out []fleet.Group
	for i, h := range list {
		out = append(out, m.groupsOf(h, caches[i], missing[i], now)...)
	}
	return out
}

// fetchDue reports whether a reader should fetch h itself (serve allowing):
// its cache is missing, or both its last update and last attempt are older
// than directFetchEvery. A revoked credential is not retried until the
// record changes.
func (m *Merger) fetchDue(c FleetCache, missing bool, h Host, now time.Time) bool {
	if missing {
		return true
	}
	if c.Revoked && c.PairedAt.Equal(h.PairedAt) {
		return false
	}
	last := c.FetchedAt
	if c.CheckedAt.After(last) {
		last = c.CheckedAt
	}
	return now.Sub(last) >= directFetchEvery
}

// fetchAll fetches the due hosts in parallel and folds each answer into its
// cache (on disk too).
func (m *Merger) fetchAll(ctx context.Context, list []Host, caches []FleetCache, missing []bool, due []int) {
	var wg sync.WaitGroup
	for _, i := range due {
		wg.Go(func() {
			fctx, cancel := context.WithTimeout(ctx, directFetchTimeout)
			defer cancel()
			groups, err := m.Fetch(fctx, list[i])
			now := m.Now()
			caches[i] = foldFetch(caches[i], list[i], groups, err, now)
			missing[i] = false
			if werr := WriteCache(m.StateDir, list[i].Name, caches[i]); werr != nil {
				logging.Debug("hosts: %v", werr)
			}
		})
	}
	wg.Wait()
}

// foldFetch is c after a direct fetch of h that returned groups or err at now.
func foldFetch(c FleetCache, h Host, groups []Group, err error, now time.Time) FleetCache {
	c.CheckedAt = now
	c.PairedAt = h.PairedAt
	if err == nil {
		return FleetCache{FetchedAt: now, CheckedAt: now, Connected: true, PairedAt: h.PairedAt, Groups: groups}
	}
	if c.Connected || c.DisconnectedAt.IsZero() {
		c.DisconnectedAt = now
	}
	c.Connected = false
	c.Error = err.Error()
	c.Revoked = IsAuthError(err)
	return c
}

// HostView is one paired host's cached fleet, cleaned for display: every
// string through Clean, windows with an invalid ID dropped, and Host set on
// each window.
type HostView struct {
	Host Host
	// Groups are the host's groups in its own order.
	Groups []Group
	// State is nil while the cache is live, else why its rows are last
	// known (as on fleet.Group.HostState).
	State *fleet.HostState
}

// Cached returns each paired host's cached fleet, hosts in name order,
// without contacting any host: for the laptop's serve, whose hostwatch keeps
// the caches itself. A host with no cache yet has State "not reached yet".
func (m *Merger) Cached() []HostView {
	list, err := m.Store.List()
	if err != nil {
		logging.Debug("hosts: %v", err)
	}
	if len(list) == 0 {
		return nil
	}
	// Read, never assigned: serve calls Cached from many goroutines.
	stale := m.staleAfter()
	now := m.Now()
	out := make([]HostView, 0, len(list))
	for _, h := range list {
		c, err := ReadCache(m.StateDir, h.Name)
		if err != nil && !cacheMissing(err) {
			logging.Debug("hosts: %v", err)
		}
		out = append(out, m.viewOf(h, c, err != nil, now, stale))
	}
	return out
}

// staleAfter is StaleAfter, or remote_hosts.stale_after_seconds when unset.
func (m *Merger) staleAfter() time.Duration {
	if m.StaleAfter > 0 {
		return m.StaleAfter
	}
	return config.Load().RemoteHosts.EffectiveStaleAfter()
}

// viewOf cleans host h's cache into a HostView.
func (m *Merger) viewOf(h Host, c FleetCache, missing bool, now time.Time, staleAfter time.Duration) HostView {
	v := HostView{Host: h, State: hostState(c, missing, now, staleAfter)}
	for _, cg := range c.Groups {
		g := Group{
			Session: Clean(cg.Session),
			Key:     Clean(cg.Key),
			Project: Clean(cg.Project),
			Dir:     Clean(cg.Dir),
			Rollup:  Clean(cg.Rollup),
		}
		for _, w := range cg.Windows {
			CleanStrings(&w)
			if !ValidWindowID(w.WindowID) {
				continue // never selectable: its ID reaches tmux targets and titles
			}
			w.Host = h.Name
			g.Windows = append(g.Windows, w)
		}
		v.Groups = append(v.Groups, g)
	}
	return v
}

// groupsOf converts host h's cache to fleet groups.
func (m *Merger) groupsOf(h Host, c FleetCache, missing bool, now time.Time) []fleet.Group {
	v := m.viewOf(h, c, missing, now, m.StaleAfter)
	hs := v.State
	out := make([]fleet.Group, 0, len(v.Groups))
	for _, cg := range v.Groups {
		g := fleet.Group{
			Host:       h.Name,
			HostState:  hs,
			Session:    cg.Session,
			Project:    cg.Project,
			ProjectDir: cg.Dir,
			Rollup:     fleet.ParseRollup(cg.Rollup),
		}
		for _, w := range cg.Windows {
			g.Rows = append(g.Rows, fleet.RowFromWindow(w))
		}
		out = append(out, g)
	}
	if len(out) == 0 && hs != nil {
		out = append(out, fleet.Group{Host: h.Name, HostState: hs, Rollup: fleet.RollupIdle})
	}
	return out
}

// hostState is nil for a live cache, else why its rows are last known.
func hostState(c FleetCache, missing bool, now time.Time, staleAfter time.Duration) *fleet.HostState {
	if missing {
		return &fleet.HostState{Error: "not reached yet"}
	}
	stale := c.FetchedAt.IsZero() || now.Sub(c.FetchedAt) > staleAfter
	if c.Connected && !stale {
		return nil
	}
	hs := &fleet.HostState{Connected: c.Connected, Since: c.FetchedAt, Error: Clean(c.Error), Revoked: c.Revoked}
	if !c.Connected && !c.DisconnectedAt.IsZero() {
		hs.Since = c.DisconnectedAt
	}
	if c.Connected && hs.Error == "" {
		hs.Error = fmt.Sprintf("no update for %s", now.Sub(c.FetchedAt).Round(time.Second))
	}
	return hs
}
