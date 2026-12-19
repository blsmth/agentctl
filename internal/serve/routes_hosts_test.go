package serve

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/hosts"
	"github.com/blsmth/agentctl/internal/remoteapproval"
	"github.com/blsmth/agentctl/internal/serve/hostwatch"
)

// fakeRemote is a RemoteHosts over fixed views and approvals, with a
// client per host.
type fakeRemote struct {
	mu        sync.Mutex
	views     []hosts.HostView
	approvals []hostwatch.HostApproval
	clients   map[string]HostClient
}

func (f *fakeRemote) Views() []hosts.HostView {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.views
}

func (f *fakeRemote) Approvals() []hostwatch.HostApproval {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.approvals
}

func (f *fakeRemote) Client(name string) (HostClient, error) {
	if c, ok := f.clients[name]; ok {
		return c, nil
	}
	return nil, fmt.Errorf("no host %s", name)
}

// hostReq is one request the fake host received.
type hostReq struct {
	method, uri, onBehalfOf, auth, body string
}

// fakeRemoteHost records what reaches a host and answers status with body.
type fakeRemoteHost struct {
	mu     sync.Mutex
	reqs   []hostReq
	status int
	body   string
	// terminal, when set, serves …/terminal.
	terminal http.HandlerFunc
}

func (f *fakeRemoteHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if f.terminal != nil && strings.HasSuffix(r.URL.Path, "/terminal") {
		f.record(r, "")
		f.terminal(w, r)
		return
	}
	b, _ := io.ReadAll(r.Body)
	f.record(r, string(b))
	f.mu.Lock()
	status, body := f.status, f.body
	f.mu.Unlock()
	if status == 0 {
		status, body = http.StatusOK, `{"ok":true}`
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func (f *fakeRemoteHost) record(r *http.Request, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs = append(f.reqs, hostReq{r.Method, r.URL.RequestURI(), r.Header.Get(hosts.OnBehalfOfHeader), r.Header.Get("Authorization"), body})
}

func (f *fakeRemoteHost) requests() []hostReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.reqs)
}

// httpHostClient is a HostClient over plain HTTP to a test server, sending
// what hosts.Client sends (Bearer token, CSRF header, on-behalf-of).
type httpHostClient struct {
	base, token string
}

func (c httpHostClient) Forward(ctx context.Context, method, path, who string, body []byte) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		rd = strings.NewReader(string(body))
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set(CSRFHeader, "1")
	req.Header.Set("Content-Type", "application/json")
	if who != "" {
		req.Header.Set(hosts.OnBehalfOfHeader, who)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	return resp.StatusCode, b, err
}

func (c httpHostClient) DialTerminal(ctx context.Context, session, window, who string) (*websocket.Conn, error) {
	h := http.Header{"Authorization": {"Bearer " + c.token}, hosts.OnBehalfOfHeader: {who}}
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(c.base, "http")+hosts.WindowPath(session, window, "/terminal"), &websocket.DialOptions{HTTPHeader: h})
	return conn, err
}

// proxyEnv is a laptop serve whose phone reaches a fake "homelab".
type proxyEnv struct {
	*writeEnv
	host   *fakeRemoteHost
	remote *fakeRemote
}

func newProxyEnv(t *testing.T, allowWrite bool) *proxyEnv {
	t.Helper()
	fh := &fakeRemoteHost{}
	srv := httptest.NewServer(fh)
	t.Cleanup(srv.Close)
	fr := &fakeRemote{clients: map[string]HostClient{"homelab": httpHostClient{base: srv.URL, token: "laptop-token"}}}
	e := newWriteEnvWith(t, allowWrite, func(o *Options) { o.Remote = fr })
	return &proxyEnv{writeEnv: e, host: fh, remote: fr}
}

const hostWin = "/v1/hosts/homelab/sessions/agentctl-shop/windows/@12"

// TestHostProxyForwards: each allowlisted route reaches the host at the
// path built from the allowlist (never the request's), with the phone's
// device name as on-behalf-of and the body passed through.
func TestHostProxyForwards(t *testing.T) {
	tests := []struct {
		name, method, path, body string
		wantURI, wantBody        string
	}{
		{name: "detail", method: "GET", path: hostWin + "/detail", wantURI: "/v1/sessions/agentctl-shop/windows/12"},
		{name: "pane", method: "GET", path: hostWin + "/pane?lines=50", wantURI: "/v1/sessions/agentctl-shop/windows/12/pane?lines=50"},
		{name: "pane extra query dropped", method: "GET", path: hostWin + "/pane?lines=50&x=../../dispatch", wantURI: "/v1/sessions/agentctl-shop/windows/12/pane?lines=50"},
		{name: "pane lines capped", method: "GET", path: hostWin + "/pane?lines=999999", wantURI: fmt.Sprintf("/v1/sessions/agentctl-shop/windows/12/pane?lines=%d", maxPaneLines)},
		{name: "pane all", method: "GET", path: hostWin + "/pane?lines=all", wantURI: "/v1/sessions/agentctl-shop/windows/12/pane?lines=all"},
		{name: "window id without @", method: "GET", path: "/v1/hosts/homelab/sessions/agentctl-shop/windows/12/detail", wantURI: "/v1/sessions/agentctl-shop/windows/12"},
		{name: "reply", method: "POST", path: hostWin + "/reply", body: `{"text":"go on"}`, wantURI: "/v1/sessions/agentctl-shop/windows/12/reply", wantBody: `{"text":"go on"}`},
		{name: "queue", method: "POST", path: hostWin + "/queue", body: `{"text":"next"}`, wantURI: "/v1/sessions/agentctl-shop/windows/12/queue", wantBody: `{"text":"next"}`},
		{name: "answer", method: "POST", path: hostWin + "/answer", body: `{"key":"1","dialog_hash":"x"}`, wantURI: "/v1/sessions/agentctl-shop/windows/12/answer", wantBody: `{"key":"1","dialog_hash":"x"}`},
		{name: "interrupt", method: "POST", path: hostWin + "/interrupt", body: `{}`, wantURI: "/v1/sessions/agentctl-shop/windows/12/interrupt", wantBody: `{}`},
		{name: "close", method: "POST", path: hostWin + "/close", body: `{}`, wantURI: "/v1/sessions/agentctl-shop/windows/12/close", wantBody: `{}`},
		{name: "command", method: "POST", path: hostWin + "/command", body: `{"text":"/compact"}`, wantURI: "/v1/sessions/agentctl-shop/windows/12/command", wantBody: `{"text":"/compact"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newProxyEnv(t, true)
			w := send(e.Handler(), tt.method, tt.path, tt.body, withCookie(e.tok))
			if w.Code != http.StatusOK {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}
			reqs := e.host.requests()
			if len(reqs) != 1 {
				t.Fatalf("host got %d requests, want 1: %+v", len(reqs), reqs)
			}
			got := reqs[0]
			if got.method != tt.method || got.uri != tt.wantURI {
				t.Errorf("host got %s %s, want %s %s", got.method, got.uri, tt.method, tt.wantURI)
			}
			if got.onBehalfOf != "phone" {
				t.Errorf("on-behalf-of = %q, want the phone's device name", got.onBehalfOf)
			}
			if got.auth != "Bearer laptop-token" {
				t.Errorf("authorization = %q, want the laptop's controller token", got.auth)
			}
			if got.body != tt.wantBody {
				t.Errorf("body = %q, want %q", got.body, tt.wantBody)
			}
		})
	}
}

// TestHostProxyAllowlist: anything outside the allowlist is refused before
// the host is contacted.
func TestHostProxyAllowlist(t *testing.T) {
	tests := []struct {
		name, method, path string
		want               int
	}{
		{name: "unknown subpath", method: "GET", path: hostWin + "/secrets", want: http.StatusNotFound},
		{name: "upload not proxied", method: "POST", path: hostWin + "/upload", want: http.StatusNotFound},
		{name: "host dispatch", method: "POST", path: "/v1/hosts/homelab/dispatch", want: http.StatusNotFound},
		{name: "host remote dispatch", method: "POST", path: "/v1/hosts/homelab/remote/dispatch", want: http.StatusNotFound},
		{name: "host shell", method: "POST", path: "/v1/hosts/homelab/shell", want: http.StatusNotFound},
		{name: "host sweep", method: "POST", path: "/v1/hosts/homelab/sweep", want: http.StatusNotFound},
		{name: "host schedules", method: "GET", path: "/v1/hosts/homelab/schedules", want: http.StatusNotFound},
		{name: "host projects", method: "GET", path: "/v1/hosts/homelab/projects", want: http.StatusNotFound},
		{name: "host closed resume", method: "POST", path: "/v1/hosts/homelab/closed/abcd/resume", want: http.StatusNotFound},
		{name: "unknown host", method: "GET", path: "/v1/hosts/nope/sessions/s/windows/@1/pane", want: http.StatusNotFound},
		{name: "invalid host name", method: "GET", path: "/v1/hosts/Home%2Elab/sessions/s/windows/@1/pane", want: http.StatusNotFound},
		{name: "dot-dot session", method: "GET", path: "/v1/hosts/homelab/sessions/%2E%2E/windows/@1/pane", want: -1},
		{name: "encoded slash session", method: "GET", path: "/v1/hosts/homelab/sessions/a%2Fb/windows/@1/pane", want: http.StatusBadRequest},
		{name: "colon session", method: "GET", path: "/v1/hosts/homelab/sessions/a:b/windows/@1/pane", want: http.StatusBadRequest},
		{name: "bad window", method: "GET", path: "/v1/hosts/homelab/sessions/s/windows/%2E%2E/pane", want: -1},
		{name: "window not an id", method: "GET", path: "/v1/hosts/homelab/sessions/s/windows/abc/pane", want: http.StatusBadRequest},
		{name: "bad lines", method: "GET", path: hostWin + "/pane?lines=-1", want: http.StatusBadRequest},
		{name: "reply body not an object", method: "POST", path: hostWin + "/reply", want: http.StatusBadRequest},
		{name: "approval bad id", method: "POST", path: "/v1/hosts/homelab/approvals/..", want: -1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newProxyEnv(t, true)
			body := `{}`
			if tt.name == "reply body not an object" {
				body = `"text"`
			}
			w := send(e.Handler(), tt.method, tt.path, body, withCookie(e.tok))
			if tt.want > 0 && w.Code != tt.want {
				t.Errorf("status = %d, want %d (%s)", w.Code, tt.want, w.Body)
			}
			if w.Code >= 200 && w.Code <= 299 {
				t.Errorf("status = %d, want a refusal", w.Code)
			}
			if reqs := e.host.requests(); len(reqs) != 0 {
				t.Errorf("host was contacted: %+v", reqs)
			}
		})
	}
}

// TestHostProxyLevels: a proxy route is held to the level the phone has
// here: reads need only pairing, actions need allow_write, and a
// controller is refused outright (no relaying onward).
func TestHostProxyLevels(t *testing.T) {
	t.Run("allow_write off", func(t *testing.T) {
		e := newProxyEnv(t, false)
		if w := send(e.Handler(), "GET", hostWin+"/pane", "", withCookie(e.tok)); w.Code != http.StatusOK {
			t.Errorf("pane: %d %s", w.Code, w.Body)
		}
		for _, p := range []string{hostWin + "/reply", hostWin + "/close", "/v1/hosts/homelab/approvals/" + strings.Repeat("a", 32)} {
			w := send(e.Handler(), "POST", p, `{"text":"x","decision":"allow"}`, withCookie(e.tok))
			if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), codeWriteDisabled) {
				t.Errorf("%s: %d %s, want 403 write_disabled", p, w.Code, w.Body)
			}
		}
		if n := len(e.host.requests()); n != 1 {
			t.Errorf("host got %d requests, want only the pane", n)
		}
		var host bool
		for _, a := range e.auditLines(t) {
			host = host || (a.Host == "homelab" && a.Result == codeWriteDisabled)
		}
		if !host {
			t.Errorf("refused proxy writes not audited with the host: %+v", e.auditLines(t))
		}
	})
	t.Run("controller refused", func(t *testing.T) {
		e := newProxyEnv(t, true)
		_, tok := e.pairController(t, "other-laptop", AllScopes...)
		for _, p := range []string{"GET " + hostWin + "/pane", "GET " + hostWin + "/detail", "POST " + hostWin + "/reply", "POST /v1/hosts/homelab/approvals/" + strings.Repeat("a", 32)} {
			method, path, _ := strings.Cut(p, " ")
			w := send(e.Handler(), method, path, `{}`, withBearer(tok))
			if w.Code != http.StatusForbidden {
				t.Errorf("%s: %d %s, want 403", p, w.Code, w.Body)
			}
		}
		if n := len(e.host.requests()); n != 0 {
			t.Errorf("host got %d requests from a controller", n)
		}
	})
	t.Run("route table", func(t *testing.T) {
		e := newProxyEnv(t, true)
		n := 0
		for _, rr := range e.router.registered {
			if !strings.Contains(rr.pattern, "/v1/hosts/") {
				continue
			}
			n++
			if !rr.scope.phoneOnly {
				t.Errorf("%s is not phone-only", rr.pattern)
			}
			if strings.HasPrefix(rr.pattern, "POST ") != rr.write {
				t.Errorf("%s: write = %v", rr.pattern, rr.write)
			}
		}
		if n != 3+len(hostWindowActions)+1 {
			t.Errorf("%d proxy routes registered", n)
		}
	})
}

// TestHostProxyRelaysHostRefusal: the host is the authority on what this
// machine's credential may do. A host that refuses (a read-only pairing)
// is relayed with its status and code; one that refuses the credential
// itself is a 502, not a 401 that would read as the phone being unpaired.
func TestHostProxyRelaysHostRefusal(t *testing.T) {
	t.Run("real host, read-only controller", func(t *testing.T) {
		hostSrv := newTestServer(t, config.ServeConfig{AllowWrite: true})
		_, tok := hostSrv.pairController(t, "laptop", ScopeRead)
		srv := httptest.NewServer(hostSrv.Handler())
		t.Cleanup(srv.Close)
		e := newProxyEnv(t, true)
		e.remote.clients["homelab"] = httpHostClient{base: srv.URL, token: tok}
		for _, p := range []string{hostWin + "/reply", hostWin + "/interrupt", "/v1/hosts/homelab/approvals/" + strings.Repeat("b", 32)} {
			if strings.Contains(p, "approvals") {
				e.remote.approvals = []hostwatch.HostApproval{{Host: "homelab", Approval: testHostApproval(strings.Repeat("b", 32))}}
			}
			body := `{"text":"hi"}`
			if strings.Contains(p, "approvals") {
				body = fmt.Sprintf(`{"decision":"allow","payload_sha256":%q}`, testHostApproval(strings.Repeat("b", 32)).PayloadSHA256)
			}
			w := send(e.Handler(), "POST", p, body, withCookie(e.tok))
			var got apiError
			_ = json.Unmarshal(w.Body.Bytes(), &got)
			if w.Code != http.StatusForbidden || got.Code != codeForbiddenScope || !strings.HasPrefix(got.Error, "homelab: ") {
				t.Errorf("%s: %d %+v, want the host's 403 forbidden_scope", p, w.Code, got)
			}
		}
	})
	t.Run("credential refused", func(t *testing.T) {
		e := newProxyEnv(t, true)
		e.host.status, e.host.body = http.StatusUnauthorized, `{"error":"device not paired","code":"unauthorized"}`
		w := send(e.Handler(), "GET", hostWin+"/pane", "", withCookie(e.tok))
		if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), codeHostRefused) {
			t.Errorf("%d %s, want 502 host_refused", w.Code, w.Body)
		}
	})
	t.Run("host error message cleaned", func(t *testing.T) {
		e := newProxyEnv(t, true)
		e.host.status, e.host.body = http.StatusConflict, "{\"error\":\"busy \\u001b[31mnow\",\"code\":\"not_idle\"}"
		w := send(e.Handler(), "POST", hostWin+"/reply", `{"text":"x"}`, withCookie(e.tok))
		var got apiError
		_ = json.Unmarshal(w.Body.Bytes(), &got)
		if w.Code != http.StatusConflict || got.Code != "not_idle" || got.Error != "homelab: busy now" {
			t.Errorf("%d %+v", w.Code, got)
		}
	})
	t.Run("host down", func(t *testing.T) {
		e := newProxyEnv(t, true)
		e.remote.clients["homelab"] = httpHostClient{base: "http://127.0.0.1:1"}
		w := send(e.Handler(), "GET", hostWin+"/pane", "", withCookie(e.tok))
		if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), codeHostUnavailable) {
			t.Errorf("%d %s, want 502 host_unavailable", w.Code, w.Body)
		}
	})
}

// TestHostProxyAudit: a proxied action is audited here with the host, an
// attempt line before it is forwarded and the result after.
func TestHostProxyAudit(t *testing.T) {
	e := newProxyEnv(t, true)
	w := send(e.Handler(), "POST", hostWin+"/reply", `{"text":"go on"}`, withCookie(e.tok))
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	lines := e.auditLines(t)
	if len(lines) != 2 {
		t.Fatalf("audit lines = %+v, want attempt + result", lines)
	}
	for i, want := range []string{auditAttemptResult, "ok"} {
		a := lines[i]
		if a.Result != want || a.Action != "reply" || a.Host != "homelab" || a.Session != "agentctl-shop" || a.Window != "@12" || a.DeviceName != "phone" || a.BodySHA256 == "" {
			t.Errorf("line %d = %+v", i, a)
		}
	}
}

// testHostApproval is a pending host approval with its real payload hash.
func testHostApproval(id string) hosts.Approval {
	a := hosts.Approval{
		ID: id, Kind: "bash", AskingAgent: "go-engineer", Session: "agentctl-shop", WindowID: "@12",
		Command: "rm -rf build", Opened: "2026-11-16T11:59:00Z", Deadline: "2026-11-16T12:05:00Z", Status: "pending",
	}
	a.PayloadSHA256 = a.Hash()
	return a
}

// TestHostApprovals: a phone lists the hosts' approvals ("<host>:<id>",
// host set) and answers one only with the payload hash it was shown,
// which must be the one this machine verified; a controller sees none.
func TestHostApprovals(t *testing.T) {
	id := strings.Repeat("c", 32)
	ha := testHostApproval(id)
	e := newProxyEnv(t, true)
	e.remote.approvals = []hostwatch.HostApproval{{Host: "homelab", Approval: ha}}

	var list struct {
		Approvals []approvalView `json:"approvals"`
	}
	w := do(e.Handler(), "GET", "/v1/approvals", withCookie(e.tok))
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list.Approvals) != 1 {
		t.Fatalf("phone list: %s", w.Body)
	}
	got := list.Approvals[0]
	if got.ID != "homelab:"+id || got.Host != "homelab" || got.PayloadSHA256 != ha.PayloadSHA256 || got.SecondsRemaining != 300 {
		t.Errorf("listed %+v", got)
	}
	_, ctl := e.pairController(t, "ctl", AllScopes...)
	w = do(e.Handler(), "GET", "/v1/approvals", withBearer(ctl))
	if strings.Contains(w.Body.String(), "homelab") {
		t.Errorf("controller sees host approvals: %s", w.Body)
	}
	if w := do(e.Handler(), "GET", "/v1/approvals/homelab:"+id, withCookie(e.tok)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"status":"pending"`) {
		t.Errorf("get one: %d %s", w.Code, w.Body)
	}
	if w := do(e.Handler(), "GET", "/v1/approvals/homelab:"+strings.Repeat("d", 32), withCookie(e.tok)); w.Code != http.StatusNotFound {
		t.Errorf("get unknown: %d", w.Code)
	}

	answer := func(id, hash string) *httptest.ResponseRecorder {
		return send(e.Handler(), "POST", "/v1/hosts/homelab/approvals/"+id, fmt.Sprintf(`{"decision":"allow","payload_sha256":%q}`, hash), withCookie(e.tok))
	}
	if w := answer(id, strings.Repeat("0", 64)); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), codeApprovalChanged) {
		t.Errorf("wrong hash: %d %s", w.Code, w.Body)
	}
	if w := answer(strings.Repeat("d", 32), ha.PayloadSHA256); w.Code != http.StatusNotFound {
		t.Errorf("unlisted: %d %s", w.Code, w.Body)
	}
	if n := len(e.host.requests()); n != 0 {
		t.Fatalf("host contacted for refused answers: %d", n)
	}
	if w := answer(id, ha.PayloadSHA256); w.Code != http.StatusOK {
		t.Fatalf("answer: %d %s", w.Code, w.Body)
	}
	reqs := e.host.requests()
	if len(reqs) != 1 || reqs[0].method != "POST" || reqs[0].uri != "/v1/approvals/"+id || reqs[0].onBehalfOf != "phone" {
		t.Fatalf("host got %+v", reqs)
	}
	var body approvalAnswerBody
	if err := json.Unmarshal([]byte(reqs[0].body), &body); err != nil || body.Decision != remoteapproval.Allow || body.PayloadSHA256 != ha.PayloadSHA256 {
		t.Errorf("forwarded body %q", reqs[0].body)
	}
	lines := e.auditLines(t)
	last := lines[len(lines)-1]
	if last.Action != "approval" || last.Host != "homelab" || last.ApprovalID != "homelab:"+id || last.Decision != "allow" || last.PayloadSHA256 != ha.PayloadSHA256 || last.Result != "ok" {
		t.Errorf("audit %+v", last)
	}
}

// TestFleetMergesHosts: the phone's fleet ends with the hosts' groups, keyed
// by host; a controller and ?local=1 get this machine alone.
func TestFleetMergesHosts(t *testing.T) {
	e := newProxyEnv(t, true)
	since := time.Date(2026, 11, 16, 11, 0, 0, 0, time.UTC)
	e.remote.views = []hosts.HostView{
		{Host: hosts.Host{Name: "homelab"}, Groups: []hosts.Group{{
			Session: "agentctl-shop", Key: "/home/me/shop", Project: "shop", Dir: "/home/me/shop", Rollup: "working",
			Windows: []fleet.Window{{Session: "agentctl-shop", WindowID: "@12", Agent: "go-engineer", State: "working", Host: "homelab"}},
		}}},
		{Host: hosts.Host{Name: "nas"}, State: &fleet.HostState{Since: since, Error: "connection refused"}},
	}
	var body struct {
		Groups []map[string]any `json:"groups"`
	}
	w := do(e.Handler(), "GET", "/v1/fleet", withCookie(e.tok))
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Groups) != 3 {
		t.Fatalf("groups = %d: %s", len(body.Groups), w.Body)
	}
	if _, ok := body.Groups[0]["host"]; ok {
		t.Errorf("local group has a host: %v", body.Groups[0])
	}
	g := body.Groups[1]
	if g["host"] != "homelab" || g["key"] != "homelab:/home/me/shop" || g["session"] != "agentctl-shop" {
		t.Errorf("remote group %v", g)
	}
	if ws := g["windows"].([]any); len(ws) != 1 || ws[0].(map[string]any)["host"] != "homelab" {
		t.Errorf("remote windows %v", g["windows"])
	}
	down := body.Groups[2]
	hs, _ := down["host_state"].(map[string]any)
	if down["host"] != "nas" || hs["connected"] != false || hs["error"] != "connection refused" || hs["since"] != "2026-11-16T11:00:00Z" {
		t.Errorf("down host group %v", down)
	}
	for _, opt := range []struct {
		name, path string
		o          reqOpt
	}{
		{"local=1", "/v1/fleet?local=1", withCookie(e.tok)},
	} {
		if w := do(e.Handler(), "GET", opt.path, opt.o); strings.Contains(w.Body.String(), "homelab") {
			t.Errorf("%s: %s", opt.name, w.Body)
		}
	}
	_, ctl := e.pairController(t, "ctl", ScopeRead)
	if w := do(e.Handler(), "GET", "/v1/fleet", withBearer(ctl)); strings.Contains(w.Body.String(), "homelab") || w.Code != http.StatusOK {
		t.Errorf("controller: %d %s", w.Code, w.Body)
	}
}

// TestRemoteFeed: a phone stream sends a host approval once, and
// approval_resolved when it leaves the list (answered, or the host's
// stream dropped).
func TestRemoteFeed(t *testing.T) {
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	var sent []string
	send := func(ev string, v any) bool {
		b, _ := json.Marshal(v)
		sent = append(sent, ev+" "+string(b))
		return true
	}
	rf := &remoteFeed{on: true}
	list := []hostwatch.HostApproval{{Host: "homelab", Approval: testHostApproval(strings.Repeat("e", 32))}}
	rf.sendApprovals(send, list, now)
	rf.sendApprovals(send, list, now)
	if len(sent) != 1 || !strings.HasPrefix(sent[0], `approval {"id":"homelab:eeee`) {
		t.Fatalf("sent %q", sent)
	}
	rf.sendApprovals(send, nil, now)
	if len(sent) != 2 || !strings.HasPrefix(sent[1], `approval_resolved {"id":"homelab:eeee`) {
		t.Fatalf("sent %q", sent)
	}
	rf.sendApprovals(send, nil, now)
	if len(sent) != 2 {
		t.Fatalf("resolved twice: %q", sent)
	}
}

// TestHostTerminalBridge: the phone's terminal reaches the host window's
// through this machine, under the same Origin check, read-only unless
// allow_write is on here.
func TestHostTerminalBridge(t *testing.T) {
	for _, allowWrite := range []bool{true, false} {
		t.Run(fmt.Sprintf("allow_write=%v", allowWrite), func(t *testing.T) {
			e := newProxyEnv(t, allowWrite)
			keys := make(chan string, 4)
			e.host.terminal = func(w http.ResponseWriter, r *http.Request) {
				c, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer func() { _ = c.CloseNow() }()
				ctx := r.Context()
				_ = writeControl(ctx, c, termSize{Type: "size", Cols: 80, Rows: 24})
				_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"title","text":"x"}`))
				_ = c.Write(ctx, websocket.MessageBinary, []byte("hello"))
				for {
					typ, b, err := c.Read(ctx)
					if err != nil {
						return
					}
					if typ == websocket.MessageBinary {
						keys <- string(b)
					}
				}
			}
			srv := httptest.NewServer(e.Handler())
			t.Cleanup(srv.Close)
			te := &termEnv{writeEnv: e.writeEnv, http: srv}
			path := hostWin + "/terminal"
			if _, resp, err := te.dialPath(t, path, "https://evil.example", true); err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
				t.Fatalf("foreign origin: err %v resp %v", err, resp)
			}
			c, _, err := te.dialPath(t, path, srv.URL, true)
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			if sz := readSize(t, c); sz.Cols != 80 || sz.ReadOnly != !allowWrite {
				t.Errorf("size = %+v", sz)
			}
			typ, b := readMsg(t, c)
			if typ != websocket.MessageBinary || string(b) != "hello" {
				t.Errorf("output = %v %q (the unknown control message must be dropped)", typ, b)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := c.Write(ctx, websocket.MessageBinary, []byte("ls\r")); err != nil {
				t.Fatal(err)
			}
			if allowWrite {
				select {
				case k := <-keys:
					if k != "ls\r" {
						t.Errorf("host got %q", k)
					}
				case <-ctx.Done():
					t.Fatal("keystrokes never reached the host")
				}
			}
			reqs := e.host.requests()
			if len(reqs) != 1 || reqs[0].onBehalfOf != "phone" {
				t.Errorf("host terminal requests %+v", reqs)
			}
			_ = c.Close(websocket.StatusNormalClosure, "")
			if allowWrite {
				waitFor(t, "disconnect audit", func() bool {
					ls := e.auditLines(t)
					return len(ls) == 2 && ls[1].Result == "disconnected" && ls[1].Host == "homelab" && *ls[1].BytesIn == 3
				})
			} else {
				select {
				case k := <-keys:
					t.Errorf("read-only bridge forwarded %q", k)
				default:
				}
				if ls := e.auditLines(t); len(ls) != 0 {
					t.Errorf("read-only terminal audited: %+v", ls)
				}
			}
		})
	}
}
