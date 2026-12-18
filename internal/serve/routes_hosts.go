package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/coder/websocket"

	"github.com/blsmth/agentctl/internal/hosts"
	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/remoteapproval"
)

// Proxy routes: the phone acting on a paired host's window or approval
// through this machine. Each route is registered with the level the same
// request has here (Device for reads, Write for actions, Approve for an
// approval answer), for paired phones only (Router.HostProxy). The request
// sent to the host is built from this allowlist alone: the host name must be
// a paired host, the session and window are validated and escaped, and the
// host path is WindowPath(session, window, suffix) with a fixed suffix,
// never the raw request path. Routes the host reserves for its own phones
// (dispatch, shells, schedules, sweep, resume, projects) have no proxy, and
// an unknown subpath is the mux's 404.
//
// Every forwarded request carries X-Agentctl-On-Behalf-Of: <phone device
// name>, which the host records in its audit log; the actions are audited
// here too, with the host's name.

const (
	codeHostUnavailable = "host_unavailable"
	codeHostRefused     = "host_refused"
	codeUnknownHost     = "unknown_host"
	// maxSessionNameBytes bounds a proxied session name.
	maxSessionNameBytes = 128
)

// hostWindowActions are the POST actions a phone may proxy to a host
// window: the host's own Write routes for windows, minus upload (images are
// stored on this machine).
var hostWindowActions = []string{"reply", "queue", "answer", "interrupt", "close", "command"}

// hostWindowRoute is the prefix of every proxied window route.
const hostWindowRoute = "/v1/hosts/{host}/sessions/{session}/windows/{window}"

// registerHosts registers the proxy routes when this serve follows hosts.
func (s *Server) registerHosts(rt *Router) {
	if s.remote == nil {
		return
	}
	rt.Feature("remote-hosts")
	rt.HostProxy("GET "+hostWindowRoute+"/detail", ScopeRead, false, s.handleHostDetail)
	rt.HostProxy("GET "+hostWindowRoute+"/pane", ScopeRead, false, s.handleHostPane)
	rt.HostProxy("GET "+hostWindowRoute+"/terminal", ScopeRead, false, s.handleHostTerminal)
	for _, action := range hostWindowActions {
		rt.HostProxy("POST "+hostWindowRoute+"/"+action, ScopeAct, true, writeRoute(s, action, s.hostWindowAction(action)))
	}
	rt.HostProxy("POST /v1/hosts/{host}/approvals/{id}", ScopeApprove, true, writeRoute(s, "approval", s.handleHostApproval))
}

// hostTarget is a validated proxied window.
type hostTarget struct {
	host, session, window string
	client                HostClient
}

// validSessionName reports whether s may be sent to a host as a tmux session
// name: non-empty, bounded, no path separators or dot segments, no ':' (a
// tmux target separator), no control characters.
func validSessionName(s string) bool {
	if s == "" || s == "." || s == ".." || len(s) > maxSessionNameBytes {
		return false
	}
	for _, r := range s {
		if r == '/' || r == '\\' || r == ':' || unicode.IsControl(r) || r == unicode.ReplacementChar {
			return false
		}
	}
	return true
}

// resolveHost validates the {host} path value and returns its client.
func (s *Server) resolveHost(host string) (HostClient, outcome, bool) {
	if hosts.ValidateName(host) != nil {
		return nil, failure(http.StatusNotFound, codeUnknownHost, "no such paired host"), false
	}
	c, err := s.remote.Client(host)
	if err != nil {
		logging.Debug("serve: host %s: %v", host, err)
		return nil, failure(http.StatusNotFound, codeUnknownHost, "no paired host "+host), false
	}
	return c, outcome{}, true
}

// resolveHostWindow validates the request's host, session and window.
func (s *Server) resolveHostWindow(r *http.Request) (hostTarget, outcome, bool) {
	host, session := r.PathValue("host"), r.PathValue("session")
	window := normalizeWindowID(r.PathValue("window"))
	if hosts.ValidateName(host) != nil {
		return hostTarget{}, failure(http.StatusNotFound, codeUnknownHost, "no such paired host"), false
	}
	if !validSessionName(session) || !hosts.ValidWindowID(window) {
		return hostTarget{}, failure(http.StatusBadRequest, codeBadRequest, "invalid session or window"), false
	}
	c, out, ok := s.resolveHost(host)
	if !ok {
		return hostTarget{}, out, false
	}
	return hostTarget{host: host, session: session, window: window, client: c}, outcome{}, true
}

// onBehalfOf names the phone a forwarded request acts for.
func onBehalfOf(r *http.Request) string {
	d, _ := DeviceFrom(r.Context())
	return d.Name
}

// hostReply turns a host's answer into this machine's outcome. A 2xx JSON
// body is relayed as is; an error keeps the host's status and code with its
// message cleaned and prefixed with the host's name, except that the host
// refusing this machine's credential (401) is a 502: the phone itself is
// fine.
func hostReply(host string, status int, body []byte, err error) outcome {
	if err != nil {
		return failure(http.StatusBadGateway, codeHostUnavailable, host+" could not be reached: "+hosts.Clean(err.Error()))
	}
	if status >= 200 && status <= 299 {
		if len(bytes.TrimSpace(body)) == 0 {
			return success(okBody)
		}
		if !json.Valid(body) {
			return failure(http.StatusBadGateway, codeHostUnavailable, host+" sent an answer that is not JSON")
		}
		out := success(json.RawMessage(body))
		out.status = status
		return out
	}
	var e struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	_ = json.Unmarshal(body, &e)
	code, msg := hosts.Clean(e.Code), hosts.Clean(e.Error)
	if msg == "" {
		msg = http.StatusText(status)
	}
	if status == http.StatusUnauthorized {
		return failure(http.StatusBadGateway, codeHostRefused, host+" refused this machine's credential: pair it again with `agentctl host add`")
	}
	if status < 400 || status > 599 {
		status = http.StatusBadGateway
	}
	if code == "" || len(code) > 64 {
		code = codeHostUnavailable
	}
	out := failure(status, code, host+": "+msg)
	return out
}

// writeOutcome writes a read route's outcome.
func writeOutcome(w http.ResponseWriter, out outcome) {
	if out.status >= 400 {
		writeError(w, out.status, out.code, out.msg)
		return
	}
	writeJSON(w, out.status, out.body)
}

// hostForward sends method suffix to the target's host window and returns
// the outcome to relay.
func hostForward(ctx context.Context, t hostTarget, method, suffix, who string, body []byte) outcome {
	status, resp, err := t.client.Forward(ctx, method, hosts.WindowPath(t.session, t.window, suffix), who, body)
	return hostReply(t.host, status, resp, err)
}

// handleHostDetail proxies GET …/detail to the host's window route.
func (s *Server) handleHostDetail(w http.ResponseWriter, r *http.Request) {
	t, out, ok := s.resolveHostWindow(r)
	if ok {
		out = hostForward(r.Context(), t, http.MethodGet, "", onBehalfOf(r), nil)
	}
	writeOutcome(w, out)
}

// handleHostPane proxies GET …/pane, passing only a validated lines.
func (s *Server) handleHostPane(w http.ResponseWriter, r *http.Request) {
	t, out, ok := s.resolveHostWindow(r)
	if !ok {
		writeOutcome(w, out)
		return
	}
	suffix := "/pane"
	if v := r.URL.Query().Get("lines"); v == "all" {
		suffix += "?lines=all"
	} else if v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, codeBadRequest, "lines must be a positive integer")
			return
		}
		suffix += "?lines=" + strconv.Itoa(min(n, maxPaneLines))
	}
	writeOutcome(w, hostForward(r.Context(), t, http.MethodGet, suffix, onBehalfOf(r), nil))
}

// hostWindowAction proxies POST …/{action} with the phone's JSON object as
// the body; the host validates it as it would its own phone's.
func (s *Server) hostWindowAction(action string) func(*http.Request, json.RawMessage, *auditEntry) outcome {
	return func(r *http.Request, in json.RawMessage, a *auditEntry) outcome {
		t, out, ok := s.resolveHostWindow(r)
		a.Host = clip(r.PathValue("host"))
		if !ok {
			return out
		}
		a.Session, a.Window = clip(t.session), clip(t.window)
		if b := bytes.TrimSpace(in); len(b) == 0 || b[0] != '{' {
			return failure(http.StatusBadRequest, codeBadRequest, "the body must be a JSON object")
		}
		s.auditAttempt(*a)
		return hostForward(r.Context(), t, http.MethodPost, "/"+action, onBehalfOf(r), in)
	}
}

// handleHostApproval answers a paired host's approval. It must be one this
// machine lists (its payload hash matched the one computed here), and the
// phone's payload hash must be that one: the phone can only approve what it
// was shown, and this machine only what it could verify.
func (s *Server) handleHostApproval(r *http.Request, in approvalAnswerBody, a *auditEntry) outcome {
	host, id := r.PathValue("host"), r.PathValue("id")
	a.Host = clip(host)
	a.ApprovalID = clip(host + ":" + id)
	a.Decision = clip(in.Decision)
	a.PayloadSHA256 = clip(in.PayloadSHA256)
	if in.Decision != remoteapproval.Allow && in.Decision != remoteapproval.Deny {
		return failure(http.StatusBadRequest, codeBadRequest, `decision must be "allow" or "deny"`)
	}
	if hosts.ValidateName(host) != nil || !remoteapproval.ValidID(id) {
		return failure(http.StatusNotFound, codeNotFound, "no such approval")
	}
	ha, found := s.findRemoteApproval(host, id)
	if !found {
		return failure(http.StatusNotFound, codeNotFound, "no such approval (answered, expired, or "+host+" is unreachable)")
	}
	p := ha.Approval
	a.Session, a.Window = clip(p.Session), clip(p.WindowID)
	a.Agent, a.Project = clip(p.TargetAgent), clip(p.Project)
	a.ApprovalKind, a.AskingAgent = clip(p.Kind), clip(p.AskingAgent)
	if in.PayloadSHA256 != p.PayloadSHA256 {
		return failure(http.StatusConflict, codeApprovalChanged, "the approval changed since it was shown")
	}
	c, out, ok := s.resolveHost(host)
	if !ok {
		return out
	}
	body, err := json.Marshal(approvalAnswerBody{Decision: in.Decision, PayloadSHA256: p.PayloadSHA256})
	if err != nil {
		return failure(http.StatusInternalServerError, codeInternal, "encoding the answer")
	}
	s.auditAttempt(*a)
	status, resp, err := c.Forward(r.Context(), http.MethodPost, "/v1/approvals/"+url.PathEscape(id), onBehalfOf(r), body)
	return hostReply(host, status, resp, err)
}

// handleHostTerminal bridges the phone's terminal WebSocket to the host
// window's: the host's terminal is dialed first (so a refusal is an HTTP
// answer), then the phone's is accepted under the same Origin check as a
// local terminal. Keystrokes go through only with serve.allow_write here
// (and the host drops them unless this machine's credential has act); the
// size message the phone gets says read-only when either side is.
func (s *Server) handleHostTerminal(w http.ResponseWriter, r *http.Request) {
	if !terminalOriginOK(r) {
		writeError(w, http.StatusForbidden, codeForbiddenOrigin, "cross-origin terminal request refused")
		return
	}
	t, out, ok := s.resolveHostWindow(r)
	if !ok {
		writeOutcome(w, out)
		return
	}
	if code, ok := s.term.acquire(); !ok {
		if code == codeTooManyTerminals {
			w.Header().Set("Retry-After", "5")
			writeError(w, http.StatusTooManyRequests, code, "too many live terminals are open")
		} else {
			writeError(w, http.StatusServiceUnavailable, code, "server is shutting down")
		}
		return
	}
	defer s.term.release()

	d, _ := DeviceFrom(r.Context())
	hconn, err := t.client.DialTerminal(r.Context(), t.session, t.window, d.Name)
	if err != nil {
		if e, ok := errors.AsType[*hosts.APIError](err); ok {
			writeOutcome(w, hostReply(t.host, e.Status, apiErrorBody(e), nil))
			return
		}
		writeOutcome(w, hostReply(t.host, 0, nil, err))
		return
	}
	defer func() { _ = hconn.CloseNow() }()
	hconn.SetReadLimit(termReadLimit)

	rc := http.NewResponseController(w)
	if err := rc.SetReadDeadline(time.Time{}); err != nil {
		logging.Debug("serve: lifting read deadline: %v", err)
	}
	if err := rc.SetWriteDeadline(time.Time{}); err != nil {
		logging.Debug("serve: lifting write deadline: %v", err)
	}
	// Origin was verified above (terminalOriginOK).
	pconn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		logging.Debug("serve: host terminal upgrade: %v", err)
		return
	}
	pconn.SetReadLimit(termReadLimit)
	s.bridgeTerminal(r, d, t, pconn, hconn)
}

// apiErrorBody re-encodes a host's error for hostReply.
func apiErrorBody(e *hosts.APIError) []byte {
	b, _ := json.Marshal(apiError{Error: e.Message, Code: e.Code})
	return b
}

// bridgeTerminal pipes frames between the phone and the host until either
// side ends, the server closes or phone access is switched off.
func (s *Server) bridgeTerminal(r *http.Request, d Device, t hostTarget, pconn, hconn *websocket.Conn) {
	readOnly := !s.opts.Config.AllowWrite
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	phoneOff := s.phone.turnedOffFor(d)
	go func() {
		select {
		case <-s.done:
			cancel()
		case <-phoneOff:
			cancel()
		case <-ctx.Done():
		}
	}()
	target := WindowTarget{Session: t.session, WindowID: t.window}
	logging.Log("serve: host terminal opened: device %s, %s:%s:%s (read-only %v)", d.Name, t.host, t.session, t.window, readOnly)
	var in, out atomic.Int64
	if !readOnly {
		a := s.terminalAudit(r, d, target)
		a.Host, a.Result = t.host, "connected"
		s.recordAudit(a)
	}
	defer func() {
		ni, no := in.Load(), out.Load()
		logging.Log("serve: host terminal closed: device %s, %s:%s:%s (%d bytes in, %d out)", d.Name, t.host, t.session, t.window, ni, no)
		if !readOnly {
			a := s.terminalAudit(r, d, target)
			a.Host, a.Result = t.host, "disconnected"
			a.BytesIn, a.BytesOut = &ni, &no
			s.recordAudit(a)
		}
	}()

	go func() { // host -> phone
		defer cancel()
		for {
			typ, data, err := hconn.Read(ctx)
			if err != nil {
				return
			}
			if typ == websocket.MessageText {
				if data = hostControl(data, readOnly); data == nil {
					continue
				}
			} else {
				out.Add(int64(len(data)))
			}
			if pconn.Write(ctx, typ, data) != nil {
				return
			}
		}
	}()
	go func() { // phone -> host
		defer cancel()
		for {
			typ, data, err := pconn.Read(ctx)
			if err != nil {
				return
			}
			switch {
			case typ == websocket.MessageBinary:
				if readOnly || len(data) == 0 {
					continue
				}
				if hconn.Write(ctx, websocket.MessageBinary, data) != nil {
					return
				}
				in.Add(int64(len(data)))
			case isTermPing(data):
				if writeControl(ctx, hconn, termPing{Type: "ping"}) != nil {
					return
				}
			}
		}
	}()
	<-ctx.Done()
	_ = pconn.Close(websocket.StatusNormalClosure, "")
	_ = hconn.Close(websocket.StatusNormalClosure, "")
}

// hostControl re-encodes a host's text frame for the phone: a size message
// (read_only forced on when this machine is read-only) or a ping. Anything
// else is dropped (nil).
func hostControl(data []byte, readOnly bool) []byte {
	var m termSize
	if json.Unmarshal(data, &m) != nil {
		return nil
	}
	var v any
	switch m.Type {
	case "size":
		m.ReadOnly = m.ReadOnly || readOnly
		v = m
	case "ping":
		v = termPing{Type: "ping"}
	default:
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

// isTermPing reports whether a phone text frame is {"type":"ping"}.
func isTermPing(data []byte) bool {
	var m termPing
	return json.Unmarshal(data, &m) == nil && m.Type == "ping"
}

// hostActionFor names the proxied action a /v1/hosts/... path targets, for
// auditing requests refused before their handler runs.
func hostActionFor(path string) (host, action, session, window string, ok bool) {
	p := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(p) < 4 || p[0] != "v1" || p[1] != "hosts" {
		return "", "", "", "", false
	}
	host = p[2]
	if len(p) == 5 && p[3] == "approvals" {
		return host, "approval", "", "", true
	}
	if len(p) == 8 && p[3] == "sessions" && p[5] == "windows" {
		for _, a := range hostWindowActions {
			if p[7] == a {
				return host, a, p[4], p[6], true
			}
		}
	}
	return "", "", "", "", false
}

