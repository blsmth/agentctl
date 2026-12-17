package serve

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/servectl"
)

// pairController adds a controller directly and returns its token.
func (ts *testServer) pairController(t *testing.T, name string, scopes ...string) (Device, string) {
	t.Helper()
	d, tok, err := ts.devices.AddController(name, scopes, ts.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	return d, tok
}

func withBearer(tok string) reqOpt {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok) }
}

// send sends method path with a JSON body, the CSRF header and opts through
// h from a LAN address.
func send(h http.Handler, method, path, body string, opts ...reqOpt) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = "192.168.1.20:51515"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(CSRFHeader, "1")
	for _, o := range opts {
		o(r)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestDeviceAllows(t *testing.T) {
	phone := Device{}
	ctl := Device{Scopes: []string{ScopeRead, ScopeApprove}}
	tests := []struct {
		d     Device
		scope string
		want  bool
	}{
		{phone, ScopeRead, true},
		{phone, ScopeAct, true},
		{phone, ScopeApprove, true},
		{phone, ScopeDispatch, false},
		{phone, "admin", false},
		{ctl, ScopeRead, true},
		{ctl, ScopeAct, false},
		{ctl, ScopeApprove, true},
		{ctl, ScopeDispatch, false},
	}
	for _, tt := range tests {
		t.Run(tt.d.Kind()+"/"+tt.scope, func(t *testing.T) {
			if got := tt.d.Allows(tt.scope); got != tt.want {
				t.Errorf("Allows(%q) = %v, want %v", tt.scope, got, tt.want)
			}
		})
	}
	if phone.Kind() != KindPhone || ctl.Kind() != KindController {
		t.Errorf("kinds = %q, %q", phone.Kind(), ctl.Kind())
	}
}

func TestParseScopes(t *testing.T) {
	tests := []struct {
		in      string
		want    []string
		wantErr bool
	}{
		{in: "read", want: []string{"read"}},
		{in: "dispatch, read ,read,act", want: []string{"read", "act", "dispatch"}},
		{in: "read,act,approve,dispatch", want: AllScopes},
		{in: "", wantErr: true},
		{in: " , ", wantErr: true},
		{in: "read,admin", wantErr: true},
		{in: "READ", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := ParseScopes(tt.in)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("scopes = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestAddControllerRefusesNoScopes(t *testing.T) {
	ts := newTestServer(t, config.ServeConfig{})
	// An empty scope list would be stored without "scopes" and read back as
	// a phone.
	if _, _, err := ts.devices.AddController("x", nil, ts.clock.Now()); err == nil {
		t.Fatal("controller without scopes accepted")
	}
	d, _ := ts.pairController(t, "", ScopeRead)
	if !strings.HasPrefix(d.Name, "controller-") {
		t.Errorf("default name = %q", d.Name)
	}
	// Scopes survive the round trip through devices.json.
	other, err := OpenDeviceStore(ts.dir)
	if err != nil {
		t.Fatal(err)
	}
	list, _ := other.List()
	if len(list) != 1 || !slices.Equal(list[0].Scopes, []string{ScopeRead}) {
		t.Errorf("stored = %+v", list)
	}
}

// TestCredentialKinds: a phone cookie value is refused as a Bearer token and
// a controller token is refused as the cookie.
func TestCredentialKinds(t *testing.T) {
	ts := newTestServer(t, config.ServeConfig{})
	_, phone := ts.pairDevice(t, "phone")
	_, ctl := ts.pairController(t, "macbook", ScopeRead)
	_, noRead := ts.pairController(t, "acting", ScopeAct)

	tests := []struct {
		name     string
		opts     []reqOpt
		want     int
		wantCode string
	}{
		{name: "phone cookie", opts: []reqOpt{withCookie(phone)}, want: http.StatusOK},
		{name: "controller bearer", opts: []reqOpt{withBearer(ctl)}, want: http.StatusOK},
		{name: "lowercase scheme", opts: []reqOpt{withHeader("Authorization", "bearer "+ctl)}, want: http.StatusOK},
		{name: "phone cookie as bearer", opts: []reqOpt{withBearer(phone)}, want: http.StatusUnauthorized, wantCode: codeUnauthorized},
		{name: "controller token as cookie", opts: []reqOpt{withCookie(ctl)}, want: http.StatusUnauthorized, wantCode: codeUnauthorized},
		{name: "invalid cookie does not fall back to bearer", opts: []reqOpt{withCookie("nope"), withBearer(ctl)}, want: http.StatusUnauthorized, wantCode: codeUnauthorized},
		{name: "basic scheme", opts: []reqOpt{withHeader("Authorization", "Basic "+ctl)}, want: http.StatusUnauthorized, wantCode: codeUnauthorized},
		{name: "bare token", opts: []reqOpt{withHeader("Authorization", ctl)}, want: http.StatusUnauthorized, wantCode: codeUnauthorized},
		{name: "empty bearer", opts: []reqOpt{withHeader("Authorization", "Bearer ")}, want: http.StatusUnauthorized, wantCode: codeUnauthorized},
		{name: "controller without read", opts: []reqOpt{withBearer(noRead)}, want: http.StatusForbidden, wantCode: codeForbiddenScope},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := do(ts.Handler(), http.MethodGet, "/v1/approvals", tt.opts...)
			if w.Code != tt.want {
				t.Fatalf("status = %d, want %d (%s)", w.Code, tt.want, w.Body)
			}
			if tt.wantCode != "" {
				if e := decodeError(t, w.Body.String()); e.Code != tt.wantCode {
					t.Errorf("code = %q, want %q", e.Code, tt.wantCode)
				}
			}
		})
	}
}

// concretePath turns a ServeMux pattern into a request: method and a path
// with every wildcard filled.
func concretePath(pattern string) (method, path string) {
	method, path, ok := strings.Cut(pattern, " ")
	if !ok {
		return http.MethodGet, pattern
	}
	path = strings.ReplaceAll(path, "{$}", "")
	path = regexp.MustCompile(`\{[^}]+\}`).ReplaceAllString(path, "x")
	return method, path
}

// TestRouteTableScopes walks every authenticated route and checks what each
// kind of credential gets: a read-only controller is refused every write, a
// controller is refused every phone-only route, and a phone is never refused
// for its scope.
func TestRouteTableScopes(t *testing.T) {
	ts := newTestServer(t, config.ServeConfig{AllowWrite: true})
	_, phone := ts.pairDevice(t, "phone")
	_, readOnly := ts.pairController(t, "ro", ScopeRead)
	_, all := ts.pairController(t, "all", AllScopes...)
	_, noRead := ts.pairController(t, "nr", ScopeAct, ScopeApprove, ScopeDispatch)

	routes := ts.router.registered
	if len(routes) < 50 {
		t.Fatalf("only %d routes registered", len(routes))
	}
	// A mirror of the server's route table with stub handlers: the real
	// access levels and middleware, without running any handler (SSE
	// streams, sweeps and launches).
	mirror := newRouter(ts.devices, true, ts.clock.Now)
	stub := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, http.StatusOK, okBody) })
	for _, rr := range routes {
		mirror.handle(rr.pattern, rr.scope, rr.write, stub)
	}
	h := ts.chain(mirror)
	writes := 0
	for _, rr := range routes {
		method, path := concretePath(rr.pattern)
		forbidden := func(tok string, cookie bool) bool {
			t.Helper()
			opt := withBearer(tok)
			if cookie {
				opt = withCookie(tok)
			}
			w := send(h, method, path, `{}`, opt)
			if w.Code != http.StatusOK && w.Code != http.StatusForbidden {
				t.Errorf("%s %s: unexpected status %d (%s)", method, path, w.Code, w.Body)
			}
			if w.Code != http.StatusForbidden {
				return false
			}
			var e apiError
			_ = json.Unmarshal(w.Body.Bytes(), &e)
			return e.Code == codeForbiddenScope
		}
		t.Run(rr.pattern, func(t *testing.T) {
			if forbidden(phone, true) && rr.scope.scope != ScopeDispatch {
				t.Errorf("phone refused for scope")
			}
			if rr.write && !forbidden(readOnly, false) {
				t.Errorf("read-only controller not refused a write route")
			}
			if !rr.write && rr.scope.scope == ScopeRead && !forbidden(noRead, false) {
				t.Errorf("controller without read not refused a read route")
			}
			if got := forbidden(all, false); got != rr.scope.phoneOnly {
				t.Errorf("all-scopes controller refused = %v, want %v (phone-only %v)", got, rr.scope.phoneOnly, rr.scope.phoneOnly)
			}
		})
		if rr.write {
			writes++
		}
	}
	if writes < 30 {
		t.Errorf("only %d write routes checked", writes)
	}
}

// TestPhoneOnlyRoutes pins which launches and edits controllers can never
// reach, whatever their scopes.
func TestPhoneOnlyRoutes(t *testing.T) {
	ts := newTestServer(t, config.ServeConfig{AllowWrite: true})
	want := []string{
		"POST /v1/dispatch", "POST /v1/dispatch/upload", "POST /v1/shell",
		"POST /v1/sweep", "POST /v1/sweep/preview", "POST /v1/projects/open",
		"POST /v1/closed/{handle}/resume", "POST /v1/schedules", "DELETE /v1/schedules/{name}",
		"POST /v1/schedules/{name}/run",
	}
	scopes := map[string]registeredRoute{}
	for _, rr := range ts.router.registered {
		scopes[rr.pattern] = rr
	}
	for _, p := range want {
		if rr, ok := scopes[p]; !ok || !rr.scope.phoneOnly || !rr.write {
			t.Errorf("%s: %+v, want a phone-only write", p, rr)
		}
	}
	if rr := scopes["POST /v1/approvals/{id}"]; rr.scope.scope != ScopeApprove || !rr.write {
		t.Errorf("approval answer = %+v, want approve + write", rr)
	}
	if rr := scopes["DELETE /v1/controllers/self"]; rr.scope != (routeScope{}) || rr.write {
		t.Errorf("self revoke = %+v, want any device, no write gate", rr)
	}
}

func TestDispatchLevel(t *testing.T) {
	ts := newTestServer(t, config.ServeConfig{})
	_, phone := ts.pairDevice(t, "phone")
	_, act := ts.pairController(t, "act", ScopeRead, ScopeAct)
	_, disp := ts.pairController(t, "disp", ScopeDispatch)
	ok := func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, http.StatusOK, okBody) }
	tests := []struct {
		name       string
		allowWrite bool
		opt        reqOpt
		want       int
		wantCode   string
	}{
		{name: "phone", allowWrite: true, opt: withCookie(phone), want: http.StatusForbidden, wantCode: codeForbiddenScope},
		{name: "controller without dispatch", allowWrite: true, opt: withBearer(act), want: http.StatusForbidden, wantCode: codeForbiddenScope},
		{name: "controller with dispatch", allowWrite: true, opt: withBearer(disp), want: http.StatusOK},
		{name: "allow_write off", opt: withBearer(disp), want: http.StatusForbidden, wantCode: codeWriteDisabled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rt := newRouter(ts.devices, tt.allowWrite, ts.clock.Now)
			rt.Dispatch("POST /v1/remote/dispatch", ok)
			w := send(rt, http.MethodPost, "/v1/remote/dispatch", `{}`, tt.opt)
			if w.Code != tt.want {
				t.Fatalf("status = %d, want %d (%s)", w.Code, tt.want, w.Body)
			}
			if tt.wantCode != "" {
				if e := decodeError(t, w.Body.String()); e.Code != tt.wantCode {
					t.Errorf("code = %q, want %q", e.Code, tt.wantCode)
				}
			}
		})
	}
}

func TestApproveScope(t *testing.T) {
	e := newWriteEnv(t, true)
	_, noApprove := e.pairController(t, "na", ScopeRead, ScopeAct)
	_, approve := e.pairController(t, "ap", ScopeApprove)
	body := `{"decision":"approve","payload_sha256":"x"}`
	if w := send(e.Handler(), http.MethodPost, "/v1/approvals/nope", body, withBearer(noApprove)); w.Code != http.StatusForbidden {
		t.Errorf("no approve scope: status %d (%s)", w.Code, w.Body)
	}
	// With the scope the request reaches the handler: an unknown approval.
	if w := send(e.Handler(), http.MethodPost, "/v1/approvals/nope", body, withBearer(approve)); w.Code == http.StatusForbidden || w.Code == http.StatusUnauthorized {
		t.Errorf("approve scope refused: status %d (%s)", w.Code, w.Body)
	}
}

func TestControllerRevocationAppliesOnNextRequest(t *testing.T) {
	ts := newTestServer(t, config.ServeConfig{})
	d, tok := ts.pairController(t, "macbook", ScopeRead)
	if w := do(ts.Handler(), http.MethodGet, "/v1/approvals", withBearer(tok)); w.Code != http.StatusOK {
		t.Fatalf("before revoke: %d", w.Code)
	}
	// `agentctl serve devices rm` opens its own store on the same file.
	cli, err := OpenDeviceStore(ts.dir)
	if err != nil {
		t.Fatal(err)
	}
	ts.clock.Advance(time.Second)
	if _, err := cli.Remove(d.Name); err != nil {
		t.Fatal(err)
	}
	if w := do(ts.Handler(), http.MethodGet, "/v1/approvals", withBearer(tok)); w.Code != http.StatusUnauthorized {
		t.Fatalf("after revoke: %d", w.Code)
	}
}

func TestControllerSelfRevoke(t *testing.T) {
	ts := newTestServer(t, config.ServeConfig{})
	_, phone := ts.pairDevice(t, "phone")
	_, tok := ts.pairController(t, "macbook", ScopeApprove) // no read: self-revoke needs none

	if w := send(ts.Handler(), http.MethodDelete, "/v1/controllers/self", "", withCookie(phone)); w.Code != http.StatusForbidden {
		t.Errorf("phone self-revoke: status %d", w.Code)
	}
	if w := send(ts.Handler(), http.MethodDelete, "/v1/controllers/self", "", withBearer(tok), withoutHeader(CSRFHeader)); w.Code != http.StatusForbidden {
		t.Errorf("without CSRF header: status %d", w.Code)
	}
	w := send(ts.Handler(), http.MethodDelete, "/v1/controllers/self", "", withBearer(tok))
	if w.Code != http.StatusOK {
		t.Fatalf("self-revoke: status %d (%s)", w.Code, w.Body)
	}
	if w := send(ts.Handler(), http.MethodDelete, "/v1/controllers/self", "", withBearer(tok)); w.Code != http.StatusUnauthorized {
		t.Errorf("token still valid after self-revoke: %d", w.Code)
	}
	list, _ := ts.devices.List()
	if len(list) != 1 || list[0].IsController() {
		t.Errorf("devices = %+v", list)
	}
}

func TestControllersIgnorePhoneOff(t *testing.T) {
	ts := newTestServer(t, config.ServeConfig{})
	_, phone := ts.pairDevice(t, "phone")
	_, ctl := ts.pairController(t, "macbook", ScopeRead)
	if err := os.WriteFile(filepath.Join(ts.dir, servectl.PhoneOffFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if w := do(ts.Handler(), http.MethodGet, "/v1/approvals", withCookie(phone)); w.Code != http.StatusServiceUnavailable {
		t.Errorf("phone during phone-off: %d", w.Code)
	}
	if w := do(ts.Handler(), http.MethodGet, "/v1/approvals", withBearer(ctl)); w.Code != http.StatusOK {
		t.Errorf("controller during phone-off: %d (%s)", w.Code, w.Body)
	}
	if ts.phone.turnedOffFor(Device{Scopes: []string{ScopeRead}}) != nil {
		t.Error("a controller's stream would end on phone-off")
	}
}

// pairCode opens a pairing window of the given kind and returns its code.
func pairCode(t *testing.T, ts *testServer, controller bool) string {
	t.Helper()
	var info PairInfo
	var err error
	if controller {
		info, err = ts.OpenControllerPairing("", []string{ScopeRead, ScopeAct})
	} else {
		info, err = ts.OpenPairing("")
	}
	if err != nil {
		t.Fatal(err)
	}
	return info.Code
}

func controllerPair(ts *testServer, code, name string) *httptest.ResponseRecorder {
	b, _ := json.Marshal(controllerPairRequest{Code: code, Name: name})
	return send(ts.Handler(), http.MethodPost, "/v1/controllers/pair", string(b))
}

func TestControllerPair(t *testing.T) {
	ts := newTestServer(t, config.ServeConfig{})
	info, err := ts.OpenControllerPairing("", []string{ScopeDispatch, ScopeRead})
	if err != nil {
		t.Fatal(err)
	}
	if !info.Controller || info.PairURL != "" || info.BootstrapURL != "" || info.URL != "https://192.168.1.10:8443" ||
		info.Fingerprint != ts.opts.CA.Fingerprint() || !slices.Equal(info.Scopes, []string{ScopeRead, ScopeDispatch}) {
		t.Errorf("pair info = %+v", info)
	}
	w := controllerPair(ts, info.Code, "mac\x1b[31mbook‮")
	if w.Code != http.StatusOK {
		t.Fatalf("pair: %d (%s)", w.Code, w.Body)
	}
	var resp ControllerPairResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Token == "" || resp.ControllerID == "" || resp.Version != "test" ||
		!slices.Equal(resp.Scopes, []string{ScopeRead, ScopeDispatch}) || !slices.Contains(resp.Features, "controller-v1") {
		t.Errorf("response = %+v", resp)
	}
	if len(w.Result().Cookies()) != 0 {
		t.Error("controller pairing set a cookie")
	}
	list, _ := ts.devices.List()
	if len(list) != 1 || list[0].Name != "mac[31mbook" || !list[0].IsController() {
		t.Errorf("devices = %+v", list)
	}
	if w := do(ts.Handler(), http.MethodGet, "/v1/approvals", withBearer(resp.Token)); w.Code != http.StatusOK {
		t.Errorf("new token refused: %d", w.Code)
	}
	if w := controllerPair(ts, info.Code, ""); w.Code != http.StatusForbidden {
		t.Errorf("reused code: %d", w.Code)
	}

	// The name from `serve pair --name` wins over the body's.
	info, _ = ts.OpenControllerPairing("homelab-ctl", []string{ScopeRead})
	if w := controllerPair(ts, info.Code, "other"); w.Code != http.StatusOK {
		t.Fatalf("second pair: %d", w.Code)
	}
	list, _ = ts.devices.List()
	if len(list) != 2 || list[1].Name != "homelab-ctl" {
		t.Errorf("devices = %+v", list)
	}

	if _, err := ts.OpenControllerPairing("", nil); err == nil {
		t.Error("controller pairing without scopes opened")
	}
}

// TestPairingKindConfusion: a controller code does not pair a phone and a
// phone code does not pair a controller; either stays usable by its own
// kind.
func TestPairingKindConfusion(t *testing.T) {
	t.Run("controller code on /pair", func(t *testing.T) {
		ts := newTestServer(t, config.ServeConfig{})
		code := pairCode(t, ts, true)
		w := do(ts.Handler(), http.MethodGet, "/pair?code="+code)
		if w.Code != http.StatusForbidden || len(w.Result().Cookies()) != 0 {
			t.Fatalf("status %d cookies %v", w.Code, w.Result().Cookies())
		}
		if list, _ := ts.devices.List(); len(list) != 0 {
			t.Fatalf("devices = %+v", list)
		}
		if w := controllerPair(ts, code, "mac"); w.Code != http.StatusOK {
			t.Errorf("code not usable by a controller afterwards: %d", w.Code)
		}
	})
	t.Run("phone code on controller pair", func(t *testing.T) {
		ts := newTestServer(t, config.ServeConfig{})
		code := pairCode(t, ts, false)
		w := controllerPair(ts, code, "mac")
		if w.Code != http.StatusForbidden {
			t.Fatalf("status %d (%s)", w.Code, w.Body)
		}
		if e := decodeError(t, w.Body.String()); e.Code != codeWrongKind {
			t.Errorf("code = %q", e.Code)
		}
		if list, _ := ts.devices.List(); len(list) != 0 {
			t.Fatalf("devices = %+v", list)
		}
		if w := do(ts.Handler(), http.MethodGet, "/pair?code="+code); w.Code != http.StatusOK {
			t.Errorf("code not usable by a phone afterwards: %d", w.Code)
		}
	})
	t.Run("one code at a time", func(t *testing.T) {
		ts := newTestServer(t, config.ServeConfig{})
		phoneCode := pairCode(t, ts, false)
		ctlCode := pairCode(t, ts, true)
		if w := do(ts.Handler(), http.MethodGet, "/pair?code="+phoneCode); w.Code != http.StatusForbidden {
			t.Errorf("phone code survived a controller code: %d", w.Code)
		}
		ts.clock.Advance(PairingWindow)
		if w := controllerPair(ts, ctlCode, ""); w.Code != http.StatusForbidden {
			t.Errorf("expired controller code: %d", w.Code)
		}
	})
	t.Run("controller pair needs CSRF and strict JSON", func(t *testing.T) {
		ts := newTestServer(t, config.ServeConfig{})
		code := pairCode(t, ts, true)
		if w := send(ts.Handler(), http.MethodPost, "/v1/controllers/pair", `{"code":"`+code+`"}`, withoutHeader(CSRFHeader)); w.Code != http.StatusForbidden {
			t.Errorf("without CSRF: %d", w.Code)
		}
		if w := send(ts.Handler(), http.MethodPost, "/v1/controllers/pair", `{"code":"`+code+`","scopes":["dispatch"]}`); w.Code != http.StatusBadRequest {
			t.Errorf("unknown field: %d", w.Code)
		}
		if w := controllerPair(ts, code, ""); w.Code != http.StatusOK {
			t.Errorf("valid request after refusals: %d", w.Code)
		}
	})
}

func TestControllerPairingIgnoresPhoneOff(t *testing.T) {
	ts := newTestServer(t, config.ServeConfig{})
	if err := os.WriteFile(filepath.Join(ts.dir, servectl.PhoneOffFile), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ts.OpenPairing(""); err == nil {
		t.Error("phone pairing opened during phone-off")
	}
	code := pairCode(t, ts, true)
	if w := controllerPair(ts, code, ""); w.Code != http.StatusOK {
		t.Errorf("controller pair during phone-off: %d (%s)", w.Code, w.Body)
	}
}

func TestControllerAuditFields(t *testing.T) {
	e := newWriteEnv(t, true)
	ctl, tok := e.pairController(t, "macbook", ScopeRead, ScopeAct)
	_, ro := e.pairController(t, "ro", ScopeRead)

	const path = "/v1/sessions/agentctl-proj/windows/@523/interrupt"
	if w := send(e.Handler(), http.MethodPost, path, `{}`, withBearer(tok), withHeader(OnBehalfOfHeader, "iphone "+strings.Repeat("x", 300))); w.Code != http.StatusOK {
		t.Fatalf("controller interrupt: %d (%s)", w.Code, w.Body)
	}
	if w := send(e.Handler(), http.MethodPost, path, `{}`, withBearer(ro)); w.Code != http.StatusForbidden {
		t.Fatalf("read-only interrupt: %d", w.Code)
	}
	if w := e.post(path, `{}`, withHeader(OnBehalfOfHeader, "spoofed")); w.Code != http.StatusOK {
		t.Fatalf("phone interrupt: %d (%s)", w.Code, w.Body)
	}
	lines := slices.DeleteFunc(e.auditLines(t), func(a auditEntry) bool { return a.Result == auditAttemptResult })
	if len(lines) != 3 {
		t.Fatalf("audit lines = %+v", lines)
	}
	if a := lines[0]; a.DeviceID != ctl.ID || a.ClientKind != KindController || !strings.HasPrefix(a.OnBehalfOf, "iphone x") ||
		len(a.OnBehalfOf) != maxAuditField || a.Result != "ok" || a.Action != "interrupt" {
		t.Errorf("controller line = %+v", a)
	}
	if a := lines[1]; a.ClientKind != KindController || a.Result != codeForbiddenScope || a.DeviceName != "ro" {
		t.Errorf("scope refusal line = %+v", a)
	}
	if a := lines[2]; a.ClientKind != KindPhone || a.OnBehalfOf != "" || a.Result != "ok" {
		t.Errorf("phone line = %+v", a)
	}
}

func TestControllerWriteRate(t *testing.T) {
	var l writeLimiter
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	for i := range controllerWritesPerMinute {
		if l.reserve("ctl", writeRate(Device{Scopes: []string{ScopeAct}}), now) != 0 {
			t.Fatalf("controller write %d refused", i+1)
		}
	}
	if l.reserve("ctl", controllerWritesPerMinute, now) == 0 {
		t.Error("controller write over the limit allowed")
	}
	if writeRate(Device{}) != writesPerMinute {
		t.Errorf("phone rate = %d", writeRate(Device{}))
	}
}

func TestControllerTerminal(t *testing.T) {
	dial := func(t *testing.T, e *termEnv, tok, origin string) (*websocket.Conn, *http.Response, error) {
		t.Helper()
		h := http.Header{"Authorization": {"Bearer " + tok}}
		if origin != "" {
			h.Set("Origin", origin)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.http.URL, "http")+termPath, &websocket.DialOptions{HTTPHeader: h})
		if c != nil {
			t.Cleanup(func() { _ = c.CloseNow() })
		}
		return c, resp, err
	}
	t.Run("foreign origin refused", func(t *testing.T) {
		e := newTermEnv(t, true)
		_, tok := e.pairController(t, "mac", ScopeRead, ScopeAct)
		_, resp, err := dial(t, e, tok, "https://evil.example")
		if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
			t.Fatalf("foreign origin: err %v resp %v", err, resp)
		}
	})
	t.Run("phone without origin refused", func(t *testing.T) {
		e := newTermEnv(t, true)
		_, resp, err := e.dial(t, "", true)
		if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
			t.Fatalf("phone without origin: err %v resp %v", err, resp)
		}
	})
	for _, tt := range []struct {
		name     string
		scopes   []string
		readOnly bool
	}{
		{name: "act types", scopes: []string{ScopeRead, ScopeAct}},
		{name: "read only", scopes: []string{ScopeRead}, readOnly: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newTermEnv(t, true)
			_, tok := e.pairController(t, "mac", tt.scopes...)
			c, _, err := dial(t, e, tok, "")
			if err != nil {
				t.Fatalf("dial: %v", err)
			}
			var p *fakePTY
			select {
			case p = <-e.ptys.ch:
			case <-time.After(5 * time.Second):
				t.Fatal("no PTY started")
			}
			if m := readSize(t, c); m.ReadOnly != tt.readOnly {
				t.Errorf("read_only = %v, want %v", m.ReadOnly, tt.readOnly)
			}
			if got := slices.Contains(p.args[:slices.Index(p.args, ";")], "-r"); got != tt.readOnly {
				t.Errorf("attach -r = %v, want %v (%q)", got, tt.readOnly, p.args)
			}
			if err := c.Write(context.Background(), websocket.MessageBinary, []byte("ls\r")); err != nil {
				t.Fatal(err)
			}
			if !tt.readOnly {
				waitFor(t, "input", func() bool { return string(p.gotInput()) == "ls\r" })
			}
			_ = c.Close(websocket.StatusNormalClosure, "")
			waitFor(t, "viewer killed", func() bool { return len(e.tmux.killedNames()) == 1 })
			if got := p.gotInput(); tt.readOnly && len(got) != 0 {
				t.Errorf("read-only controller typed %q", got)
			}
		})
	}
}

// TestRevokedControllerStreamEnds: a controller has no phone-off backstop,
// so revoking it must end its open event stream at the next ping.
func TestRevokedControllerStreamEnds(t *testing.T) {
	e := newReadEnv(t)
	e.Start(context.Background())
	d, tok := e.pairController(t, "macbook", ScopeRead)

	srv := httptest.NewServer(e.Handler())
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/v1/events", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	r := &sseReader{sc: bufio.NewScanner(resp.Body)}
	if ev, ok := r.next(t); !ok || ev.name != "fleet" {
		t.Fatalf("first event = %+v ok %v", ev, ok)
	}
	// `serve devices rm` from another store on the same file.
	cli, err := OpenDeviceStore(e.dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cli.Remove(d.ID); err != nil {
		t.Fatal(err)
	}
	for {
		if _, ok := r.next(t); !ok {
			break // stream ended (or the deadline cut it)
		}
	}
	if ctx.Err() != nil {
		t.Fatal("stream still open after revocation")
	}
}

func TestRevokedControllerTerminalEnds(t *testing.T) {
	e := &termEnv{
		markers: t.TempDir(),
		tmux:    &fakeTermTmux{cols: 120, rows: 40},
		ptys:    &fakePTYs{ch: make(chan *fakePTY, 8)},
	}
	e.writeEnv = newWriteEnvWith(t, true, func(o *Options) {
		o.Terminal, o.PTY = e.tmux, e.ptys
		o.TerminalSizeEvery = time.Hour
		o.PhoneViewDir = e.markers
		o.PingEvery = 20 * time.Millisecond
	})
	e.http = httptest.NewServer(e.Handler())
	t.Cleanup(e.http.Close)
	_, tok := e.pairController(t, "mac", ScopeRead, ScopeAct)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.http.URL, "http")+termPath,
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + tok}}})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = c.CloseNow() }()
	readSize(t, c)
	// The controller revokes itself; its open terminal must end.
	if w := send(e.Handler(), http.MethodDelete, "/v1/controllers/self", "", withBearer(tok)); w.Code != http.StatusOK {
		t.Fatalf("self-revoke: %d", w.Code)
	}
	for {
		if _, _, err := c.Read(ctx); err != nil {
			if ctx.Err() != nil {
				t.Fatal("terminal still open after revocation")
			}
			if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
				t.Errorf("close = %v, want policy violation", err)
			}
			break
		}
	}
	waitFor(t, "viewer killed", func() bool { return len(e.tmux.killedNames()) == 1 })
}
