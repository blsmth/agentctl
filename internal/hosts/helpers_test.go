package hosts

import (
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/blsmth/agentctl/internal/hosts/hoststest"
	"github.com/blsmth/agentctl/internal/testenv"
)

func TestMain(m *testing.M) { testenv.Main(m) }

func newTestCA(t *testing.T, permittedIPs ...string) hoststest.CA {
	t.Helper()
	return hoststest.NewCA(t, permittedIPs...)
}

func newHostServer(t *testing.T, ca hoststest.CA, h http.Handler) *httptest.Server {
	t.Helper()
	return hoststest.NewServer(t, ca, h)
}

// healthzHandler answers /healthz like serve.
func healthzHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"version":"v9.9.9","started":"2026-12-17T00:00:00Z","features":["fleet","controller-v1"]}`))
	})
	return mux
}

// trustPublicly makes ca count as a system root for the test.
func trustPublicly(t *testing.T, ca hoststest.CA) {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(ca.Cert)
	t.Cleanup(SetSystemRootsForTest(pool))
}

// TestFingerprintMatchesHelper: hoststest's fingerprint is the same form.
func TestFingerprintMatchesHelper(t *testing.T) {
	ca := newTestCA(t)
	if Fingerprint(ca.Cert.Raw) != ca.Fingerprint() {
		t.Fatal("fingerprint forms differ")
	}
	if encodeCAPEM(ca.Cert.Raw) != ca.PEM() {
		t.Fatal("PEM forms differ")
	}
}
