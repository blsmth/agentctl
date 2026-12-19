package serve

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

// DeviceCookie is the cookie that carries a paired device's token.
const DeviceCookie = "agentctl_device"

// CSRFHeader must be "1" on every non-GET request. Combined with the
// SameSite=Strict cookie it keeps a page on another origin from driving
// write endpoints.
const CSRFHeader = "X-Agentctl-CSRF"

// cidrFilter is the source-address allowlist.
type cidrFilter []netip.Prefix

// parseCIDRs parses allow_cidrs entries. A bare address is accepted as a
// single-host prefix.
func parseCIDRs(cidrs []string) (cidrFilter, error) {
	out := make(cidrFilter, 0, len(cidrs))
	for _, c := range cidrs {
		c = strings.TrimSpace(c)
		if p, err := netip.ParsePrefix(c); err == nil {
			out = append(out, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(c)
		if err != nil {
			return nil, fmt.Errorf("serve.allow_cidrs: invalid entry %q", c)
		}
		out = append(out, netip.PrefixFrom(a, a.BitLen()))
	}
	return out, nil
}

// allows reports whether the connection's remote address (http.Request
// RemoteAddr, "ip:port") is inside the allowlist. Proxy headers such as
// X-Forwarded-For are deliberately never consulted: anyone can send them.
func (f cidrFilter) allows(remoteAddr string) bool {
	host := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	addr = addr.WithZone("").Unmap()
	for _, p := range f {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// middleware wraps the CIDR filter around next. It runs first, before any
// other check, /healthz included.
func (f cidrFilter) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !f.allows(r.RemoteAddr) {
			writeError(w, http.StatusForbidden, codeForbiddenSource, "source address not allowed")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// securityHeaders sets conservative defaults. Handlers may override them
// (e.g. Cache-Control for static assets).
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// requireCSRF rejects every state-changing method without CSRFHeader: 1.
// onReject, when set, is told of each rejection (for the audit log).
func requireCSRF(next http.Handler, onReject func(*http.Request, string)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			if r.Header.Get(CSRFHeader) != "1" {
				if onReject != nil {
					onReject(r, codeCSRF)
				}
				writeError(w, http.StatusForbidden, codeCSRF, "missing "+CSRFHeader+" header")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// deviceAuthenticator resolves a device token to a paired device.
// *DeviceStore implements it; tests may substitute a fake.
type deviceAuthenticator interface {
	Authenticate(token string, now time.Time) (Device, bool)
}

type deviceKey struct{}

// bearerKey marks a request authenticated by an Authorization: Bearer token
// (a controller) rather than the device cookie.
type bearerKey struct{}

// DeviceFrom returns the authenticated device for a request that passed a
// Device or Write route.
func DeviceFrom(ctx context.Context) (Device, bool) {
	d, ok := ctx.Value(deviceKey{}).(Device)
	return d, ok
}

// viaBearer reports whether the request's device authenticated with a
// Bearer token.
func viaBearer(ctx context.Context) bool {
	b, _ := ctx.Value(bearerKey{}).(bool)
	return b
}

// bearerToken returns the token of an "Authorization: Bearer <token>"
// header, or "".
func bearerToken(r *http.Request) string {
	scheme, tok, ok := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(tok)
}

// deviceFromCookie authenticates the request's device cookie, if any. Only
// a phone signs in with the cookie: a controller token sent as the cookie
// is refused, so it can never sign in a browser. A Public handler that
// serves more to a paired phone calls it directly.
func deviceFromCookie(auth deviceAuthenticator, now func() time.Time, r *http.Request) (Device, bool) {
	c, err := r.Cookie(DeviceCookie)
	if err != nil || c.Value == "" {
		return Device{}, false
	}
	d, ok := auth.Authenticate(c.Value, now())
	if !ok || d.IsController() {
		return Device{}, false
	}
	return d, true
}

// deviceFromRequest authenticates the request: the device cookie when one
// is sent, else an Authorization: Bearer token. A Bearer token must belong
// to a controller, so a phone's cookie value cannot be replayed as a
// controller credential. bearer reports which one authenticated.
func deviceFromRequest(auth deviceAuthenticator, now func() time.Time, r *http.Request) (d Device, bearer, ok bool) {
	if c, err := r.Cookie(DeviceCookie); err == nil && c.Value != "" {
		d, ok = deviceFromCookie(auth, now, r)
		return d, false, ok
	}
	tok := bearerToken(r)
	if tok == "" {
		return Device{}, false, false
	}
	d, ok = auth.Authenticate(tok, now())
	if !ok || !d.IsController() {
		return Device{}, false, false
	}
	return d, true, true
}

// routeScope is what a route demands of the authenticated device beyond
// being paired.
type routeScope struct {
	// scope must be allowed (Device.Allows); "" demands nothing more.
	scope string
	// phoneOnly refuses every controller.
	phoneOnly bool
}

func (rs routeScope) allows(d Device) bool {
	if rs.phoneOnly && d.IsController() {
		return false
	}
	return rs.scope == "" || d.Allows(rs.scope)
}

// requireScope returns 403 forbidden_scope unless the request's device
// satisfies rs. It runs after requireDevice. onDeny, when set, is told of
// each refusal (for the audit log).
func requireScope(rs routeScope, onDeny func(*http.Request, string), next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d, _ := DeviceFrom(r.Context())
		if rs.allows(d) {
			next.ServeHTTP(w, r)
			return
		}
		if onDeny != nil {
			onDeny(r, codeForbiddenScope)
		}
		msg := "this credential lacks the " + rs.scope + " scope"
		if rs.phoneOnly {
			msg = "this endpoint is for paired phones only"
		}
		writeError(w, http.StatusForbidden, codeForbiddenScope, msg)
	})
}

// requireDevice rejects requests without a valid device cookie or
// controller Bearer token: JSON 401 for API clients, the "not paired" page
// for browsers.
func requireDevice(auth deviceAuthenticator, now func() time.Time, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d, bearer, ok := deviceFromRequest(auth, now, r); ok {
			ctx := context.WithValue(r.Context(), deviceKey{}, d)
			if bearer {
				ctx = context.WithValue(ctx, bearerKey{}, true)
			}
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		if wantsHTML(r) {
			writeHTML(w, http.StatusUnauthorized, pageNotPaired)
			return
		}
		writeError(w, http.StatusUnauthorized, codeUnauthorized, "device not paired: run `agentctl serve pair`")
	})
}

// requireWrite returns 403 unless serve.allow_write is on. onDeny, when set,
// is told of each refusal (for the audit log).
func requireWrite(allowed bool, onDeny func(*http.Request, string), next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowed {
			if onDeny != nil {
				onDeny(r, codeWriteDisabled)
			}
			writeError(w, http.StatusForbidden, codeWriteDisabled, "write actions are disabled (serve.allow_write is false)")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// wantsHTML reports whether an unauthenticated request should get the HTML
// "not paired" page rather than JSON: a GET outside /v1/ that accepts HTML.
func wantsHTML(r *http.Request) bool {
	if r.Method != http.MethodGet || strings.HasPrefix(r.URL.Path, "/v1/") {
		return false
	}
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}
