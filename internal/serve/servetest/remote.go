package servetest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/hosts"
	"github.com/blsmth/agentctl/internal/serve"
	"github.com/blsmth/agentctl/internal/serve/hostwatch"
)

// RemoteHostName is the paired host the harness can show (SetRemote).
const RemoteHostName = "homelab"

// HomelabFixture is the paired host's fleet: one project whose window IDs
// repeat the laptop's (@12, @13), as two tmux servers' would, a working
// worker and its blocked sub-agent.
func HomelabFixture() []Group {
	return []Group{{
		Session: "agentctl-media", Project: "media", Dir: "/home/me/code/media",
		Windows: []Window{
			{ID: "@12", Index: 1, Agent: "go-engineer", State: "working", Mode: "dispatch", Branch: "agent/go-engineer/issue-41",
				Activity: "go test ./transcode/...", Title: "Speed up the transcode queue", Issue: 41, Model: "claude-opus-4-1",
				Recap: "#41 Speed up the transcode queue", RecapSource: "task", ContextPct: 31},
			{ID: "@13", Index: 2, Agent: "test-writer", State: "blocked", Mode: "dispatch", Parent: "@12",
				PendingTool: "Bash", PendingDetail: "rm -rf testdata/cache", Activity: "rm -rf testdata/cache", Model: "claude-sonnet-4-5"},
			{ID: "@14", Index: 3, Agent: "docs", State: "idle", Done: true, Activity: "opened PR #42",
				PRURL: "https://github.com/example/media/pull/42", PRNumber: 42},
		},
	}}
}

// remoteWorld is the harness's serve.RemoteHosts: off (no hosts) until
// SetRemote, then a second harness standing in for "homelab", reached the
// way the laptop reaches a host (its own phone cookie stands in for the
// controller credential). Its terminal is not available.
type remoteWorld struct {
	dir string

	mu   sync.Mutex
	on   bool
	host *Harness
	// offline shows the host's rows as last known: unreachable since
	// offlineSince, as hostwatch's cache would after a disconnect.
	offline bool
}

// offlineSince is when SetRemoteOffline's host went away.
var offlineSince = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func (rw *remoteWorld) state() *fleet.HostState {
	rw.mu.Lock()
	defer rw.mu.Unlock()
	if !rw.offline {
		return nil
	}
	return &fleet.HostState{Since: offlineSince, Error: "connection refused"}
}

var errNoRemote = errors.New("servetest: no paired host")

func (rw *remoteWorld) current() *Harness {
	rw.mu.Lock()
	defer rw.mu.Unlock()
	if !rw.on {
		return nil
	}
	return rw.host
}

// Views implements serve.RemoteHosts: the host's /v1/fleet, as hostwatch
// would have cached it.
func (rw *remoteWorld) Views() []hosts.HostView {
	h := rw.current()
	if h == nil {
		return nil
	}
	var body hosts.FleetBody
	if err := h.getJSON("/v1/fleet?local=1", &body); err != nil {
		return []hosts.HostView{{Host: hosts.Host{Name: RemoteHostName}}}
	}
	for i := range body.Groups {
		for j := range body.Groups[i].Windows {
			body.Groups[i].Windows[j].Host = RemoteHostName
		}
	}
	return []hosts.HostView{{Host: hosts.Host{Name: RemoteHostName}, Groups: body.Groups, State: rw.state()}}
}

// Approvals implements serve.RemoteHosts: the host's pending approvals
// whose payload hash checks out.
func (rw *remoteWorld) Approvals() []hostwatch.HostApproval {
	h := rw.current()
	if h == nil {
		return nil
	}
	var body struct {
		Approvals []hosts.Approval `json:"approvals"`
	}
	if err := h.getJSON("/v1/approvals", &body); err != nil {
		return nil
	}
	var out []hostwatch.HostApproval
	for _, a := range body.Approvals {
		if a.PayloadOK() {
			out = append(out, hostwatch.HostApproval{Host: RemoteHostName, Approval: a})
		}
	}
	return out
}

// Client implements serve.RemoteHosts.
func (rw *remoteWorld) Client(name string) (serve.HostClient, error) {
	h := rw.current()
	if h == nil || name != RemoteHostName {
		return nil, errNoRemote
	}
	return remoteClient{h}, nil
}

// remoteClient forwards to the host harness's handler in process.
type remoteClient struct{ h *Harness }

func (c remoteClient) Forward(_ context.Context, method, path, _ string, body []byte) (int, []byte, error) {
	r := httptest.NewRequest(method, path, bytes.NewReader(body))
	r.RemoteAddr = "127.0.0.1:1"
	r.AddCookie(&http.Cookie{Name: serve.DeviceCookie, Value: c.h.Token})
	r.Header.Set("X-Agentctl-CSRF", "1")
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	c.h.Handler().ServeHTTP(rec, r)
	return rec.Code, rec.Body.Bytes(), nil
}

func (remoteClient) DialTerminal(context.Context, string, string, string) (*websocket.Conn, error) {
	return nil, errors.New("servetest: no live terminal on the paired host")
}

// getJSON GETs path from the harness's own app as its phone.
func (h *Harness) getJSON(path string, v any) error {
	status, body, err := remoteClient{h}.Forward(context.Background(), http.MethodGet, path, "", nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("GET %s: %d %s", path, status, body)
	}
	return json.Unmarshal(body, v)
}

// SetRemote shows or hides the paired host "homelab" (HomelabFixture) on
// the phone. Turning it off forgets its approvals and recorded actions and
// restores its fixture.
func (h *Harness) SetRemote(on bool) error {
	rw := h.remote
	rw.mu.Lock()
	if on && rw.host == nil {
		host, err := New(Options{Dir: filepath.Join(rw.dir, "homelab"), Fleet: HomelabFixture(), isRemote: true})
		if err != nil {
			rw.mu.Unlock()
			return fmt.Errorf("starting the paired host: %w", err)
		}
		rw.host = host
	}
	rw.on = on
	if !on {
		rw.offline = false
	}
	host := rw.host
	rw.mu.Unlock()
	if !on && host != nil {
		host.closeApprovals()
		host.world.setGroups(cloneGroups(host.initial))
		host.world.clearActions()
	}
	h.Server.RemoteChanged()
	return nil
}

// SetRemoteOffline shows the paired host's rows as last known (offline) or
// live again. SetRemote(false) clears it.
func (h *Harness) SetRemoteOffline(offline bool) {
	h.remote.mu.Lock()
	h.remote.offline = offline
	h.remote.mu.Unlock()
	h.Server.RemoteChanged()
}

// OpenRemoteApproval opens an approval on the paired host (SetRemote on).
func (h *Harness) OpenRemoteApproval(spec ApprovalSpec) (string, error) {
	host := h.remote.current()
	if host == nil {
		return "", errNoRemote
	}
	id, err := host.OpenApproval(spec)
	if err != nil {
		return "", err
	}
	h.Server.RemoteChanged()
	return id, nil
}

// RemoteActions is what the paired host recorded since SetRemote(true).
func (h *Harness) RemoteActions() []Action {
	if host := h.remote.current(); host != nil {
		return host.Actions()
	}
	return nil
}

// closeRemote stops the paired host's harness.
func (rw *remoteWorld) close() {
	rw.mu.Lock()
	host := rw.host
	rw.host, rw.on = nil, false
	rw.mu.Unlock()
	if host != nil {
		host.Close()
	}
}
