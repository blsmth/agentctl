package serve

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"reflect"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/hosts"
	"github.com/blsmth/agentctl/internal/serve/fleetwatch"
	"github.com/blsmth/agentctl/internal/serve/hostwatch"
)

// The phone sees the laptop's paired hosts through the laptop: their groups
// are merged into /v1/fleet and the event stream, their pending approvals
// into /v1/approvals, and the routes under /v1/hosts/{host}/ (routes_hosts.go)
// forward a window's detail, pane, actions and terminal, and an approval's
// answer, to the host with this machine's controller credential. Only a
// paired phone gets any of it: a controller always sees this machine alone,
// so two machines paired both ways never loop.

// RemoteHosts is this machine's paired hosts as the phone sees them.
type RemoteHosts interface {
	// Views returns each host's cached fleet, cleaned (hosts.Merger.Cached).
	// It never contacts a host.
	Views() []hosts.HostView
	// Approvals returns the hosts' pending approvals whose payload hash
	// matched this machine's (hostwatch.Watcher.Approvals).
	Approvals() []hostwatch.HostApproval
	// Client returns the controller client of a paired host; an unknown
	// host is an error.
	Client(host string) (HostClient, error)
}

// HostClient is one host's controller client, as the proxy routes use it
// (hosts.Client).
type HostClient interface {
	// Forward sends a request built from the proxy's allowlist and returns
	// the host's status and body.
	Forward(ctx context.Context, method, path, onBehalfOf string, body []byte) (int, []byte, error)
	// DialTerminal opens the window's terminal WebSocket on the host.
	DialTerminal(ctx context.Context, session, windowID, onBehalfOf string) (*websocket.Conn, error)
}

// watchedHosts is the production RemoteHosts: the records and caches
// hostwatch keeps, and a client per record.
type watchedHosts struct {
	merger *hosts.Merger
	watch  *hostwatch.Watcher

	mu      sync.Mutex
	clients map[string]cachedClient
}

type cachedClient struct {
	host   hosts.Host
	client *hosts.Client
}

func newWatchedHosts(w *hostwatch.Watcher) *watchedHosts {
	return &watchedHosts{
		// StaleAfter is fixed here: Views runs from many goroutines at once.
		merger:  &hosts.Merger{Store: w.Store(), StateDir: w.StateDir(), Now: time.Now, StaleAfter: config.Load().RemoteHosts.EffectiveStaleAfter()},
		watch:   w,
		clients: map[string]cachedClient{},
	}
}

func (r *watchedHosts) Views() []hosts.HostView {
	if r.merger.Store == nil {
		return nil
	}
	return r.merger.Cached()
}

func (r *watchedHosts) Approvals() []hostwatch.HostApproval { return r.watch.Approvals() }

// Client loads the host's record and reuses the client built for the same
// record (a re-pair builds a new one).
func (r *watchedHosts) Client(name string) (HostClient, error) {
	if err := hosts.ValidateName(name); err != nil {
		return nil, err
	}
	if r.merger.Store == nil {
		return nil, errors.New("no paired hosts")
	}
	h, err := r.merger.Store.Load(name)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.clients[name]; ok && sameHostRecord(c.host, h) {
		return hostClient{c.client}, nil
	}
	c, err := hosts.NewClient(h)
	if err != nil {
		return nil, err
	}
	r.clients[name] = cachedClient{host: h, client: c}
	return hostClient{c}, nil
}

// sameHostRecord reports whether two records of a host connect the same way.
func sameHostRecord(a, b hosts.Host) bool {
	return a.URL == b.URL && a.Token == b.Token && a.CAPEM == b.CAPEM && a.PairedAt.Equal(b.PairedAt)
}

// hostClient adapts *hosts.Client to HostClient.
type hostClient struct{ c *hosts.Client }

func (h hostClient) Forward(ctx context.Context, method, path, onBehalfOf string, body []byte) (int, []byte, error) {
	return h.c.Forward(ctx, method, path, onBehalfOf, body)
}

func (h hostClient) DialTerminal(ctx context.Context, session, windowID, onBehalfOf string) (*websocket.Conn, error) {
	return h.c.DialTerminalAs(ctx, session, windowID, onBehalfOf)
}

// remoteGroups converts the hosts' views into the groups /v1/fleet serves:
// each keyed "<host>:<key>", with Host (and HostState when the rows are last
// known) set, and no shells (a host's shells are not offered remotely).
func remoteGroups(views []hosts.HostView) []fleetwatch.Group {
	var out []fleetwatch.Group
	for _, v := range views {
		state := hostStateJSON(v)
		if len(v.Groups) == 0 && state != nil {
			// Nothing to show, but the phone can still say the host is down.
			out = append(out, fleetwatch.Group{Host: v.Host.Name, HostState: state, Session: v.Host.Name, Key: v.Host.Name + ":", Rollup: "idle", Windows: []fleet.Window{}, Shells: []fleetwatch.Shell{}})
			continue
		}
		for _, g := range v.Groups {
			ws := g.Windows
			if ws == nil {
				ws = []fleet.Window{}
			}
			out = append(out, fleetwatch.Group{
				Session:   g.Session,
				Key:       v.Host.Name + ":" + cmp.Or(g.Key, g.Dir, g.Session),
				Project:   g.Project,
				Dir:       g.Dir,
				Rollup:    cmp.Or(g.Rollup, "idle"),
				Windows:   ws,
				Shells:    []fleetwatch.Shell{},
				Host:      v.Host.Name,
				HostState: state,
			})
		}
	}
	return out
}

// hostStateJSON is a view's HostState as served, nil while live.
func hostStateJSON(v hosts.HostView) *fleetwatch.HostState {
	if v.State == nil {
		return nil
	}
	hs := &fleetwatch.HostState{Connected: v.State.Connected, Error: v.State.Error, Revoked: v.State.Revoked}
	if !v.State.Since.IsZero() {
		hs.Since = v.State.Since.UTC().Format(time.RFC3339)
	}
	return hs
}

// mergesRemote reports whether the request gets the paired hosts' groups and
// approvals merged in: a phone that did not ask for this machine alone
// (?local=1), on a serve that follows hosts.
func (s *Server) mergesRemote(r *http.Request) bool {
	if s.remote == nil || r.URL.Query().Get("local") == "1" {
		return false
	}
	d, _ := DeviceFrom(r.Context())
	return !d.IsController()
}

// withRemote returns local followed by the paired hosts' groups.
func (s *Server) withRemote(local []fleetwatch.Group) []fleetwatch.Group {
	rg := remoteGroups(s.remote.Views())
	if len(rg) == 0 {
		return local
	}
	out := make([]fleetwatch.Group, 0, len(local)+len(rg))
	out = append(out, local...)
	return append(out, rg...)
}

// remoteApprovalViews are the hosts' pending approvals as GET /v1/approvals
// lists them: ID "<host>:<id>", Host set, seconds remaining on this
// machine's clock.
func remoteApprovalViews(list []hostwatch.HostApproval, now time.Time) []approvalView {
	out := make([]approvalView, 0, len(list))
	for _, ha := range list {
		out = append(out, remoteApprovalView(ha, now))
	}
	return out
}

func remoteApprovalView(ha hostwatch.HostApproval, now time.Time) approvalView {
	a := ha.Approval
	secs := 0
	if d := a.DeadlineTime(); !d.IsZero() {
		secs = max(0, int(d.Sub(now).Seconds()))
	}
	return approvalView{
		ID: ha.Host + ":" + a.ID, Host: ha.Host, Kind: a.Kind, AskingAgent: a.AskingAgent, Session: a.Session,
		Project: a.Project, WindowID: a.WindowID, TargetAgent: a.TargetAgent, Issue: a.Issue,
		Prompt: a.Prompt, Command: a.Command, Details: a.Details,
		Opened: a.Opened, Deadline: a.Deadline, SecondsRemaining: secs,
		PayloadSHA256: a.PayloadSHA256,
	}
}

// findRemoteApproval returns host's pending approval id, if listed.
func (s *Server) findRemoteApproval(host, id string) (hostwatch.HostApproval, bool) {
	if s.remote == nil {
		return hostwatch.HostApproval{}, false
	}
	for _, ha := range s.remote.Approvals() {
		if ha.Host == host && ha.Approval.ID == id {
			return ha, true
		}
	}
	return hostwatch.HostApproval{}, false
}

// remoteRecheck is how often a phone's event stream re-reads the hosts
// without a change signal, so a host whose cache goes stale is shown so.
const remoteRecheck = 15 * time.Second

// remoteFeed is one phone event stream's view of the paired hosts: the
// groups and approvals it last sent.
type remoteFeed struct {
	on        bool
	groups    []fleetwatch.Group
	approvals map[string]approvalView
}

// with returns local followed by the feed's remote groups.
func (rf *remoteFeed) with(local []fleetwatch.Group) []fleetwatch.Group {
	if !rf.on || len(rf.groups) == 0 {
		return local
	}
	out := make([]fleetwatch.Group, 0, len(local)+len(rf.groups))
	out = append(out, local...)
	return append(out, rf.groups...)
}

// sendApprovals sends an approval event for each host approval the stream
// has not sent yet, and approval_resolved for each one gone from list.
func (rf *remoteFeed) sendApprovals(send func(string, any) bool, list []hostwatch.HostApproval, now time.Time) bool {
	cur := make(map[string]approvalView, len(list))
	for _, v := range remoteApprovalViews(list, now) {
		cur[v.ID] = v
		if _, sent := rf.approvals[v.ID]; !sent && !send("approval", v) {
			return false
		}
	}
	for id, v := range rf.approvals {
		if _, ok := cur[id]; ok {
			continue
		}
		if !send("approval_resolved", approvalResolved{ID: id, Session: v.Session, WindowID: v.WindowID, Outcome: resolvedAnswered}) {
			return false
		}
	}
	rf.approvals = cur
	return true
}

// sendRemote re-reads the hosts and sends what changed: a fleet event
// (this machine's latest snapshot, else local, plus the hosts' groups) when
// their groups did, and the approval events.
func (s *Server) sendRemote(send func(string, any) bool, rf *remoteFeed, local []fleetwatch.Group) bool {
	if g := remoteGroups(s.remote.Views()); !reflect.DeepEqual(g, rf.groups) {
		rf.groups = g
		if snap := s.bus.Snapshot(); len(snap) > 0 {
			local = snap
		}
		if !send("fleet", s.fleetBody(rf.with(local))) {
			return false
		}
	}
	return rf.sendApprovals(send, s.remote.Approvals(), s.now())
}

// remoteSubs fans "the hosts changed" out to the phone's event streams. A
// signal is coalesced: a subscriber that has not yet read the last one
// misses nothing by skipping the next.
type remoteSubs struct {
	mu   sync.Mutex
	subs map[chan struct{}]struct{}
}

func (rs *remoteSubs) subscribe() (<-chan struct{}, func()) {
	c := make(chan struct{}, 1)
	rs.mu.Lock()
	if rs.subs == nil {
		rs.subs = map[chan struct{}]struct{}{}
	}
	rs.subs[c] = struct{}{}
	rs.mu.Unlock()
	return c, func() {
		rs.mu.Lock()
		delete(rs.subs, c)
		rs.mu.Unlock()
	}
}

func (rs *remoteSubs) notify() {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	for c := range rs.subs {
		select {
		case c <- struct{}{}:
		default:
		}
	}
}

// RemoteChanged tells the phone's event streams that a paired host's rows or
// approvals changed. hostwatch calls it; it never blocks.
func (s *Server) RemoteChanged() { s.remoteSubs.notify() }
