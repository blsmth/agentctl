package serve

import (
	"net/http"
	"slices"
	"time"
)

// Router registers handlers at one of these access levels. Every request
// has already passed the source-CIDR filter and, for non-GET methods, the
// CSRF header check (see Server.chain) before it reaches a handler.
//
//   - Public: no credential.
//   - Device: a paired phone (cookie) or a controller with the read scope.
//   - Write: a phone or a controller with act, plus serve.allow_write.
//   - PhoneWrite: a phone only, plus serve.allow_write (launches and edits
//     a controller has no scope for).
//   - Approve: a phone or a controller with approve, plus allow_write.
//   - Dispatch: a controller with dispatch (never a phone), plus
//     allow_write.
//   - Self: any paired device, whatever its scopes.
//
// Later PRs add a file per area (routes_read.go, routes_write.go, ...) with a
// method such as
//
//	func (s *Server) registerRead(rt *Router) {
//		rt.Feature("fleet")
//		rt.Device("GET /v1/fleet", s.handleFleet)
//	}
//
// and one line in Server.routes calling it.
type Router struct {
	mux        *http.ServeMux
	auth       deviceAuthenticator
	allowWrite bool
	features   []string
	now        func() time.Time
	// onWriteDenied, when set, is told of every request the allow_write
	// gate or a scope check refuses (for the audit log).
	onWriteDenied func(r *http.Request, code string)
	// phoneOff, when set, makes every Device and Write route answer 503
	// phone_off to a phone while it reports true (see phone.go). Public
	// routes, the artifact content among them, never consult it, and
	// controllers are never gated by it.
	phoneOff func() bool
	// registered lists every authenticated route, for the route table
	// tests.
	registered []registeredRoute
}

// registeredRoute is one authenticated route and what it demands.
type registeredRoute struct {
	pattern string
	scope   routeScope
	write   bool
}

func newRouter(auth deviceAuthenticator, allowWrite bool, now func() time.Time) *Router {
	return &Router{mux: http.NewServeMux(), auth: auth, allowWrite: allowWrite, now: now}
}

// Public registers a handler that needs no device cookie. Use it only for
// what an unpaired phone must reach: /healthz, /pair, and assets the
// "not paired" page or the manifest needs.
func (rt *Router) Public(pattern string, h http.HandlerFunc) {
	rt.mux.Handle(pattern, h)
}

// Device registers a handler that requires a paired phone with phone access
// on, or a controller with the read scope. The device is available to the
// handler through DeviceFrom.
func (rt *Router) Device(pattern string, h http.HandlerFunc) {
	rt.handle(pattern, routeScope{scope: ScopeRead}, false, h)
}

// Write registers a state-changing handler: it requires a paired phone or a
// controller with the act scope, and serve.allow_write. Register write
// routes with a non-GET method so the CSRF check applies.
func (rt *Router) Write(pattern string, h http.HandlerFunc) {
	rt.handle(pattern, routeScope{scope: ScopeAct}, true, h)
}

// PhoneWrite is Write for a paired phone only: controllers are refused
// whatever their scopes. It is for launches and edits (dispatch, shells,
// cron, sweep) that the controller scopes do not cover.
func (rt *Router) PhoneWrite(pattern string, h http.HandlerFunc) {
	rt.handle(pattern, routeScope{phoneOnly: true}, true, h)
}

// Approve registers an approval decision handler: a paired phone or a
// controller with the approve scope, and serve.allow_write.
func (rt *Router) Approve(pattern string, h http.HandlerFunc) {
	rt.handle(pattern, routeScope{scope: ScopeApprove}, true, h)
}

// Dispatch registers a controller dispatch handler: a controller with the
// dispatch scope (a phone never has it) and serve.allow_write.
func (rt *Router) Dispatch(pattern string, h http.HandlerFunc) {
	rt.handle(pattern, routeScope{scope: ScopeDispatch}, true, h)
}

// HostProxy registers a route that forwards a phone's request to a paired
// remote host (routes_hosts.go). Only a paired phone may call it, and it is
// held to the level the same request has on this machine: scope (a phone
// has read, act and approve) and, when write is set, serve.allow_write. A
// controller is always refused, so no machine relays another's requests
// onward.
func (rt *Router) HostProxy(pattern, scope string, write bool, h http.HandlerFunc) {
	rt.handle(pattern, routeScope{scope: scope, phoneOnly: true}, write, h)
}

// Self registers a handler any paired device may call about itself,
// whatever its scopes (a controller revoking its own credential).
func (rt *Router) Self(pattern string, h http.HandlerFunc) {
	rt.handle(pattern, routeScope{}, false, h)
}

// handle wraps h, outermost first: device auth, the scope check, the phone
// access gate, then (for writes) the allow_write gate.
func (rt *Router) handle(pattern string, rs routeScope, write bool, h http.Handler) {
	rt.registered = append(rt.registered, registeredRoute{pattern: pattern, scope: rs, write: write})
	if write {
		h = requireWrite(rt.allowWrite, rt.onDenied, h)
	}
	h = requireScope(rs, rt.onDenied, rt.phone(h))
	rt.mux.Handle(pattern, requireDevice(rt.auth, rt.now, h))
}

// onDenied forwards to onWriteDenied, which may be set after registration.
func (rt *Router) onDenied(r *http.Request, code string) {
	if rt.onWriteDenied != nil {
		rt.onWriteDenied(r, code)
	}
}

// phone wraps h in the phone access gate. The switch is read per request
// (rt.phoneOff may be set after registration). A controller is never gated:
// phone-off is about the phone app.
func (rt *Router) phone(h http.Handler) http.Handler {
	gated := requirePhone(func() bool { return rt.phoneOff != nil && rt.phoneOff() }, h)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d, _ := DeviceFrom(r.Context()); d.IsController() {
			h.ServeHTTP(w, r)
			return
		}
		gated.ServeHTTP(w, r)
	})
}

// Feature advertises a capability in /healthz "features" so the web app can
// feature-detect endpoints that later PRs add.
func (rt *Router) Feature(name string) {
	if !slices.Contains(rt.features, name) {
		rt.features = append(rt.features, name)
	}
}

// Features returns the advertised features, never nil.
func (rt *Router) Features() []string {
	out := make([]string, len(rt.features))
	copy(out, rt.features)
	return out
}

// ServeHTTP dispatches to the registered handlers.
func (rt *Router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rt.mux.ServeHTTP(w, r)
}
