package hosts

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
)

func TestProbe(t *testing.T) {
	ca := newTestCA(t)
	other := newTestCA(t)
	srv := newHostServer(t, ca, healthzHandler())

	t.Run("publicly trusted needs no pin", func(t *testing.T) {
		trustPublicly(t, ca)
		pin, h, err := Probe(t.Context(), srv.URL, "")
		if err != nil {
			t.Fatal(err)
		}
		if pin != (Pin{}) {
			t.Errorf("pin = %+v, want none", pin)
		}
		if h.Version != "v9.9.9" {
			t.Errorf("version = %q", h.Version)
		}
		// A fingerprint given anyway is not needed and not stored.
		pin, _, err = Probe(t.Context(), srv.URL, other.Fingerprint())
		if err != nil || pin != (Pin{}) {
			t.Errorf("Probe with a needless fingerprint = %+v, %v", pin, err)
		}
	})

	t.Run("untrusted without fingerprint", func(t *testing.T) {
		_, _, err := Probe(t.Context(), srv.URL, "")
		if !errors.Is(err, ErrNeedFingerprint) {
			t.Fatalf("err = %v, want ErrNeedFingerprint", err)
		}
	})

	t.Run("mismatched fingerprint refused", func(t *testing.T) {
		_, _, err := Probe(t.Context(), srv.URL, other.Fingerprint())
		if err == nil || !strings.Contains(err.Error(), "fingerprint") {
			t.Fatalf("err = %v, want a fingerprint mismatch", err)
		}
	})

	t.Run("matching fingerprint pins the CA", func(t *testing.T) {
		fp := strings.ToLower(strings.ReplaceAll(ca.Fingerprint(), ":", ""))
		pin, h, err := Probe(t.Context(), srv.URL, fp)
		if err != nil {
			t.Fatal(err)
		}
		if pin.CASHA256 != ca.Fingerprint() || !strings.Contains(pin.CAPEM, "BEGIN CERTIFICATE") {
			t.Errorf("pin = %+v", pin)
		}
		if !h.OK {
			t.Errorf("health = %+v", h)
		}
		// The pinned record then works through a normal client.
		c, err := NewClient(Host{Name: "homelab", URL: srv.URL, CAPEM: pin.CAPEM, CASHA256: pin.CASHA256})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Healthz(t.Context()); err != nil {
			t.Fatalf("pinned client: %v", err)
		}
	})

	t.Run("invalid fingerprint", func(t *testing.T) {
		if _, _, err := Probe(t.Context(), srv.URL, "abc"); err == nil || !strings.Contains(err.Error(), "invalid fingerprint") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("not https", func(t *testing.T) {
		if _, _, err := Probe(t.Context(), strings.Replace(srv.URL, "https", "http", 1), ""); err == nil {
			t.Fatal("http URL accepted")
		}
	})
}

// TestProbeNameConstraints: a CA constrained to other addresses cannot vouch
// for this one, even when its fingerprint is pinned.
func TestProbeNameConstraints(t *testing.T) {
	constrained := newTestCA(t, "10.0.0.0/8")
	srv := newHostServer(t, constrained, healthzHandler())
	_, _, err := Probe(t.Context(), srv.URL, constrained.Fingerprint())
	if err == nil || !strings.Contains(err.Error(), "does not verify") {
		t.Fatalf("err = %v, want the name constraint to refuse 127.0.0.1", err)
	}
	// Constrained to the loopback range it verifies.
	ok := newTestCA(t, "127.0.0.0/8")
	srv2 := newHostServer(t, ok, healthzHandler())
	if _, _, err := Probe(t.Context(), srv2.URL, ok.Fingerprint()); err != nil {
		t.Fatalf("permitted range: %v", err)
	}
	// And a pinned client refuses the constrained CA too.
	c, err := NewClient(Host{Name: "x", URL: srv.URL, CAPEM: encodeCAPEM(constrained.Cert.Raw)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Healthz(t.Context()); err == nil {
		t.Fatal("pinned client accepted a certificate outside the CA's constraints")
	}
}

func TestVerifyPinnedNeedsCAInChain(t *testing.T) {
	ca := newTestCA(t)
	leaf := ca.Leaf(t)
	if _, err := verifyPinned(leaf.Certificate[:1], ca.Fingerprint(), "127.0.0.1", ca.Cert.NotBefore); err == nil {
		t.Fatal("a chain without the CA was accepted")
	}
	// The leaf pinned as if it were the CA is refused: it is not a CA.
	self := [][]byte{leaf.Certificate[0], leaf.Certificate[0]}
	if _, err := verifyPinned(self, Fingerprint(leaf.Certificate[0]), "127.0.0.1", ca.Cert.NotBefore); err == nil {
		t.Fatal("a non-CA pin was accepted")
	}
}

// TestClientPinnedCARefusesOtherCA: a record pinned to one CA does not
// trust a server whose certificate another CA issued.
func TestClientPinnedCARefusesOtherCA(t *testing.T) {
	ca, other := newTestCA(t), newTestCA(t)
	srv := newHostServer(t, other, healthzHandler())
	c, err := NewClient(Host{Name: "x", URL: srv.URL, CAPEM: encodeCAPEM(ca.Cert.Raw), CASHA256: ca.Fingerprint()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Healthz(t.Context()); err == nil {
		t.Fatal("pinned client trusted another CA")
	}
	// A record whose stored fingerprint does not match its PEM is refused.
	if _, err := NewClient(Host{Name: "x", URL: srv.URL, CAPEM: encodeCAPEM(ca.Cert.Raw), CASHA256: other.Fingerprint()}); err == nil {
		t.Fatal("record with a mismatched fingerprint accepted")
	}
}

// TestClientSystemRoots: with no pinned CA the client uses the system
// roots, which do not include a private CA.
func TestClientSystemRoots(t *testing.T) {
	ca := newTestCA(t)
	srv := newHostServer(t, ca, healthzHandler())
	c, err := NewClient(Host{Name: "x", URL: srv.URL, Token: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if c.http.Transport.(*http.Transport).TLSClientConfig.RootCAs != nil {
		t.Fatal("RootCAs set without a pin: want the system roots")
	}
	if _, err := c.Healthz(t.Context()); err == nil {
		t.Fatal("system roots trusted a private CA")
	}
}

func TestClientHeadersAndErrors(t *testing.T) {
	ca := newTestCA(t)
	var mu sync.Mutex
	var seen []*http.Request
	mux := http.NewServeMux()
	record := func(r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, r.Clone(r.Context()))
	}
	mux.HandleFunc("DELETE /v1/controllers/self", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	mux.HandleFunc("GET /v1/host", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"this credential lacks the read scope","code":"forbidden_scope"}`))
	})
	mux.HandleFunc("GET /v1/agents", func(w http.ResponseWriter, r *http.Request) {
		record(r)
		http.Redirect(w, r, "https://evil.example/v1/agents", http.StatusFound)
	})
	srv := newHostServer(t, ca, mux)
	// Proxy variables must not divert a host call.
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("https_proxy", "http://127.0.0.1:1")
	c, err := NewClient(Host{Name: "homelab", URL: srv.URL, CAPEM: encodeCAPEM(ca.Cert.Raw), Token: "tok-1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.RevokeSelf(t.Context()); err != nil {
		t.Fatal(err)
	}
	_, err = c.HostInfo(t.Context())
	apiErr, ok := errors.AsType[*APIError](err)
	if !ok || apiErr.Status != http.StatusForbidden || apiErr.Code != "forbidden_scope" {
		t.Fatalf("HostInfo err = %#v", err)
	}
	if _, err := c.Agents(t.Context()); err == nil {
		t.Fatal("a redirect was followed or accepted")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 3 {
		t.Fatalf("requests = %d", len(seen))
	}
	for _, r := range seen {
		if got := r.Header.Get("Authorization"); got != "Bearer tok-1" {
			t.Errorf("%s %s: Authorization = %q", r.Method, r.URL.Path, got)
		}
		if got := r.Header.Get("X-Agentctl-CSRF"); got != "1" {
			t.Errorf("%s %s: CSRF = %q", r.Method, r.URL.Path, got)
		}
	}
}

func TestClientPair(t *testing.T) {
	ca := newTestCA(t)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/controllers/pair", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("pairing sent a credential")
		}
		_, _ = w.Write([]byte(`{"controller_id":"c1","token":"tok","scopes":["read"],"version":"v1","features":["controller-v1"]}`))
	})
	srv := newHostServer(t, ca, mux)
	c, err := NewClient(Host{URL: srv.URL, CAPEM: encodeCAPEM(ca.Cert.Raw)})
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.Pair(t.Context(), "CODE", "laptop")
	if err != nil || res.Token != "tok" || res.ControllerID != "c1" {
		t.Fatalf("Pair = %+v, %v", res, err)
	}

	// An answer without a credential is refused.
	partial := newHostServer(t, ca, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"controller_id":"c1"}`))
	}))
	c2, err := NewClient(Host{URL: partial.URL, CAPEM: encodeCAPEM(ca.Cert.Raw)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c2.Pair(t.Context(), "CODE", "laptop"); err == nil {
		t.Fatal("a pairing answer without a token was accepted")
	}
}
