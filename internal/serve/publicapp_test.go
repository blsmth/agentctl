package serve

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/blsmth/agentctl/internal/config"
)

// newPublicAppServer is a test server holding a valid public certificate
// for testPublicHost, with writes allowed.
func newPublicAppServer(t *testing.T) *testServer {
	t.Helper()
	ca := newTestCA(t)
	return newTestServerWith(t, config.ServeConfig{AllowWrite: true}, func(o *Options) {
		src := &fakeSource{}
		now := o.Now()
		src.set(ca.leafPair(t, []string{testPublicSubject}, now.Add(-time.Hour), now.Add(90*24*time.Hour)))
		o.Public = newPublicCert(testPublicHost, false, src, o.Now, nil)
	})
}

// TestPublicHostPairingRoundTrip pairs a device on the public hostname (the
// pairing URL serve pair prints first) and uses the app there: the cookie
// is host-only (no Domain), an authenticated /v1 read works, and a
// CSRF-protected write passes with the header from the public origin and is
// refused without it. The CIDR filter still runs first.
func TestPublicHostPairingRoundTrip(t *testing.T) {
	ts := newPublicAppServer(t)
	info, err := ts.OpenPairing("laptop")
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(info.PairURL)
	if err != nil {
		t.Fatal(err)
	}
	if u.Host != testPublicHost+":8443" {
		t.Fatalf("pair URL host = %q, want the public hostname", u.Host)
	}

	// httptest.NewRequest takes r.Host from the absolute target, as a
	// browser's Host header (and TLS SNI) would carry the public name.
	w := do(ts.Handler(), http.MethodGet, info.PairURL)
	if w.Code != http.StatusOK {
		t.Fatalf("pair on public host: %d (%s)", w.Code, w.Body)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies = %v", cookies)
	}
	c := cookies[0]
	if c.Domain != "" || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
		t.Errorf("cookie must stay host-only, Secure, HttpOnly, SameSite=Strict: %+v", c)
	}

	base := "https://" + testPublicHost + ":8443"
	if w := do(ts.Handler(), http.MethodGet, base+"/v1/push/vapid", withCookie(c.Value)); w.Code != http.StatusOK {
		t.Errorf("authenticated read on public host: %d (%s)", w.Code, w.Body)
	}
	if w := do(ts.Handler(), http.MethodGet, base+"/v1/push/vapid"); w.Code != http.StatusUnauthorized {
		t.Errorf("read without cookie: %d, want 401", w.Code)
	}
	if w := do(ts.Handler(), http.MethodGet, base+"/v1/push/vapid", withCookie(c.Value), from("203.0.113.9:4444")); w.Code != http.StatusForbidden {
		t.Errorf("public host from outside allow_cidrs: %d, want 403", w.Code)
	}

	write := func(csrf bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, base+"/v1/approvals/nosuchid", strings.NewReader(`{"decision":"deny"}`))
		r.RemoteAddr = "192.168.1.20:51515"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", base)
		if csrf {
			r.Header.Set(CSRFHeader, "1")
		}
		r.AddCookie(&http.Cookie{Name: DeviceCookie, Value: c.Value})
		rec := httptest.NewRecorder()
		ts.Handler().ServeHTTP(rec, r)
		return rec
	}
	// Past CSRF, auth and the write gate, the handler answers "no such
	// approval".
	if w := write(true); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), codeNotFound) {
		t.Errorf("write with CSRF header from public origin: %d (%s)", w.Code, w.Body)
	}
	if w := write(false); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), codeCSRF) {
		t.Errorf("write without CSRF header: %d (%s), want 403 %s", w.Code, w.Body, codeCSRF)
	}
}

// TestLANPairURLStillPairs: the LAN pairing URL printed as the secondary
// option carries the same one-time code and pairs a device on the LAN
// address; after that the public URL's code is spent.
func TestLANPairURLStillPairs(t *testing.T) {
	ts := newPublicAppServer(t)
	info, err := ts.OpenPairing("phone")
	if err != nil {
		t.Fatal(err)
	}
	if info.LANPairURL == "" {
		t.Fatal("no LAN pairing URL with a public PairURL")
	}
	w := do(ts.Handler(), http.MethodGet, info.LANPairURL)
	if w.Code != http.StatusOK || len(w.Result().Cookies()) != 1 {
		t.Fatalf("LAN pair: %d cookies %v", w.Code, w.Result().Cookies())
	}
	if w := do(ts.Handler(), http.MethodGet, info.PairURL); w.Code != http.StatusForbidden {
		t.Errorf("public pair URL after the code was used on LAN: %d, want 403", w.Code)
	}
}

// TestSameOriginPublicHostname: the terminal WebSocket origin check
// compares Origin with r.Host, so the public origin works on the public
// host and is refused on the LAN host (and vice versa).
func TestSameOriginPublicHostname(t *testing.T) {
	pub := "https://" + testPublicHost + ":8443"
	lan := "https://192.168.1.10:8443"
	tests := []struct {
		name, target, origin string
		want                 bool
	}{
		{"public on public", pub + "/v1/x", pub, true},
		{"lan on lan", lan + "/v1/x", lan, true},
		{"public origin on lan host", lan + "/v1/x", pub, false},
		{"lan origin on public host", pub + "/v1/x", lan, false},
		{"other name under the wildcard", pub + "/v1/x", "https://evil.agentctl.example.com:8443", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, tt.target, nil)
			r.Header.Set("Origin", tt.origin)
			if got := sameOrigin(r); got != tt.want {
				t.Errorf("sameOrigin = %v, want %v", got, tt.want)
			}
		})
	}
}
