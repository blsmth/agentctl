package hosts

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// Pin is the trust `agentctl host add` settles on for a host. The zero Pin
// means the host's certificate is publicly trusted (system roots).
type Pin struct {
	CAPEM    string
	CASHA256 string
}

// ErrNeedFingerprint is returned by Probe when the host's certificate does
// not chain to a publicly trusted root and no fingerprint was given.
var ErrNeedFingerprint = errors.New("the host's certificate is not publicly trusted: pass --fingerprint with the CA fingerprint `agentctl serve pair --controller` printed on the host")

// Probe reaches rawURL's /healthz and decides how to trust it. A chain that
// verifies against the system roots needs no pin, and fingerprint is then
// not used. Otherwise fingerprint is required: the handshake is verified by
// hand (VerifyPeerCertificate), requiring the last certificate the host
// sends to be a CA whose SHA-256 matches fingerprint and the leaf to verify
// against it for the URL's host name (Go applies the CA's name
// constraints). The returned Pin carries that CA.
func Probe(ctx context.Context, rawURL, fingerprint string) (Pin, Health, error) {
	norm, err := NormalizeURL(rawURL)
	if err != nil {
		return Pin{}, Health{}, err
	}
	u, _ := url.Parse(norm)
	host := u.Hostname()

	public := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host, RootCAs: rootsForTest}
	health, err := probeHealthz(ctx, norm, public)
	if err == nil {
		return Pin{}, health, nil
	}
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); !ok {
		return Pin{}, Health{}, fmt.Errorf("reaching %s: %w", norm, err)
	}
	if fingerprint == "" {
		return Pin{}, Health{}, ErrNeedFingerprint
	}
	want, err := NormalizeFingerprint(fingerprint)
	if err != nil {
		return Pin{}, Health{}, err
	}

	var (
		mu sync.Mutex
		ca *x509.Certificate
	)
	pinned := &tls.Config{
		MinVersion: tls.VersionTLS12,
		ServerName: host,
		// Verification is done by VerifyPeerCertificate below, against the
		// pinned CA only; nothing is accepted without it.
		InsecureSkipVerify: true, //nolint:gosec // verified by verifyPinned
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			c, err := verifyPinned(raw, want, host, time.Now())
			if err != nil {
				return err
			}
			mu.Lock()
			ca = c
			mu.Unlock()
			return nil
		},
	}
	health, err = probeHealthz(ctx, norm, pinned)
	if err != nil {
		return Pin{}, Health{}, fmt.Errorf("reaching %s with the pinned CA: %w", norm, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if ca == nil {
		return Pin{}, Health{}, errors.New("the host's certificate was not verified")
	}
	return Pin{CAPEM: encodeCAPEM(ca.Raw), CASHA256: Fingerprint(ca.Raw)}, health, nil
}

// probeHealthz fetches base/healthz over a fresh transport with cfg.
func probeHealthz(ctx context.Context, base string, cfg *tls.Config) (Health, error) {
	tr := newTransport(cfg)
	defer tr.CloseIdleConnections()
	c := &Client{
		base: mustParse(base),
		http: &http.Client{Transport: tr, Timeout: requestTimeout, CheckRedirect: noRedirect},
	}
	return c.Healthz(ctx)
}

func mustParse(s string) *url.URL {
	u, err := url.Parse(s)
	if err != nil {
		panic(err)
	}
	return u
}

// verifyPinned checks the chain a host presented: the last certificate is
// a CA with fingerprint want, and the leaf verifies against it (through any
// certificates in between) for host at now. It returns the CA.
func verifyPinned(raw [][]byte, want, host string, now time.Time) (*x509.Certificate, error) {
	if len(raw) < 2 {
		return nil, errors.New("the host sent no CA certificate in its chain")
	}
	certs := make([]*x509.Certificate, 0, len(raw))
	for _, der := range raw {
		c, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, fmt.Errorf("parsing the host's certificate: %w", err)
		}
		certs = append(certs, c)
	}
	ca := certs[len(certs)-1]
	if got := Fingerprint(ca.Raw); got != want {
		return nil, fmt.Errorf("the host's CA fingerprint is %s, not the expected %s: refusing to pair", got, want)
	}
	if !ca.IsCA {
		return nil, errors.New("the host's pinned certificate is not a CA")
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	inter := x509.NewCertPool()
	for _, c := range certs[1 : len(certs)-1] {
		inter.AddCert(c)
	}
	if _, err := certs[0].Verify(x509.VerifyOptions{
		DNSName:       host,
		Roots:         roots,
		Intermediates: inter,
		CurrentTime:   now,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}); err != nil {
		return nil, fmt.Errorf("the host's certificate does not verify against the pinned CA: %w", err)
	}
	return ca, nil
}
