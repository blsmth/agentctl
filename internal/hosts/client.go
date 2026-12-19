package hosts

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"
)

// Header names the host's serve checks.
const (
	csrfHeader = "X-Agentctl-CSRF"
	// OnBehalfOfHeader names the person or device a controller acts for; the
	// host records it in its audit log (unverified).
	OnBehalfOfHeader = "X-Agentctl-On-Behalf-Of"
)

// Timeouts for a host call. A stream (Events) has no overall timeout; it
// relies on the idle watchdog instead.
const (
	dialTimeout      = 5 * time.Second
	handshakeTimeout = 5 * time.Second
	headerTimeout    = 10 * time.Second
	requestTimeout   = 15 * time.Second
	// maxResponseBytes bounds a JSON response body.
	maxResponseBytes = 8 << 20
)

// Client talks to one host's `agentctl serve` as a controller.
type Client struct {
	host Host
	base *url.URL
	// http has an overall timeout; stream does not (Events).
	http   *http.Client
	stream *http.Client

	// Events reconnect tuning; NewClient sets the defaults.
	minBackoff, maxBackoff, idleTimeout time.Duration
}

// NewClient returns a client for h. With h.CAPEM set it trusts only that
// CA (Go enforces the CA's name constraints); otherwise the system roots.
// Proxy environment variables are ignored: a host is reached directly.
func NewClient(h Host) (*Client, error) {
	norm, err := NormalizeURL(h.URL)
	if err != nil {
		return nil, err
	}
	base, _ := url.Parse(norm)
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: base.Hostname()}
	if h.CAPEM != "" {
		ca, err := parseCAPEM(h.CAPEM, h.CASHA256)
		if err != nil {
			return nil, fmt.Errorf("host %s: %w", h.Name, err)
		}
		pool := x509.NewCertPool()
		pool.AddCert(ca)
		cfg.RootCAs = pool
	} else if rootsForTest != nil {
		cfg.RootCAs = rootsForTest
	}
	tr := newTransport(cfg)
	return &Client{
		host:        h,
		base:        base,
		http:        &http.Client{Transport: tr, Timeout: requestTimeout, CheckRedirect: noRedirect},
		stream:      &http.Client{Transport: tr, CheckRedirect: noRedirect},
		minBackoff:  time.Second,
		maxBackoff:  30 * time.Second,
		idleTimeout: 75 * time.Second,
	}, nil
}

// rootsForTest replaces the system roots in tests (a "publicly trusted"
// chain is one that verifies against it).
var rootsForTest *x509.CertPool

// SetSystemRootsForTest makes pool stand in for the system roots and
// returns the restore func. Tests only.
func SetSystemRootsForTest(pool *x509.CertPool) (restore func()) {
	prev := rootsForTest
	rootsForTest = pool
	return func() { rootsForTest = prev }
}

// newTransport is an http.Transport with bounded dial, handshake and
// header waits and no proxy.
func newTransport(cfg *tls.Config) *http.Transport {
	return &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig:       cfg,
		TLSHandshakeTimeout:   handshakeTimeout,
		ResponseHeaderTimeout: headerTimeout,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConnsPerHost:   4,
		ForceAttemptHTTP2:     true,
	}
}

// noRedirect refuses redirects: the Bearer token must only go to the
// paired URL.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// Host is the record the client was built from.
func (c *Client) Host() Host { return c.host }

// APIError is a non-2xx answer from the host: its HTTP status and the
// {"error","code"} body.
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = http.StatusText(e.Status)
	}
	if e.Code != "" {
		return fmt.Sprintf("%s (%d %s)", msg, e.Status, e.Code)
	}
	return fmt.Sprintf("%s (%d)", msg, e.Status)
}

// newRequest builds a request to path (which may carry a query) with the
// controller's Bearer token and the CSRF header.
func (c *Client) newRequest(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	ref, err := url.Parse(path)
	if err != nil || ref.IsAbs() || ref.Host != "" {
		return nil, fmt.Errorf("invalid host API path %q", path)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base.ResolveReference(ref).String(), body)
	if err != nil {
		return nil, err
	}
	if c.host.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.host.Token)
	}
	req.Header.Set(csrfHeader, "1")
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

// Do sends method path with in (JSON, when non-nil) and decodes a 2xx
// answer into out (when non-nil). A non-2xx answer is an *APIError.
func (c *Client) Do(ctx context.Context, method, path string, in, out any) error {
	return c.doWith(ctx, c.http, method, path, in, out)
}

// doWith is Do over hc (c.stream for a call that outlasts requestTimeout,
// bounded by ctx instead).
func (c *Client) doWith(ctx context.Context, hc *http.Client, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("encoding request: %w", err)
		}
		body = bytes.NewReader(data)
	}
	req, err := c.newRequest(ctx, method, path, body)
	if err != nil {
		return err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("host %s: %s %s: %w", c.label(), method, req.URL.Path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return readAPIError(resp)
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(out); err != nil {
		return fmt.Errorf("host %s: decoding %s: %w", c.label(), req.URL.Path, err)
	}
	return nil
}

// Forward sends method path with a raw JSON body (nil for none) on behalf of
// a person or device (the X-Agentctl-On-Behalf-Of header, when set) and
// returns the host's status and body, whatever the status: the laptop's
// serve relays them to the phone. The body is read up to maxResponseBytes;
// a longer one is an error. Only a transport failure is an error.
func (c *Client) Forward(ctx context.Context, method, path, onBehalfOf string, body []byte) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := c.newRequest(ctx, method, path, rd)
	if err != nil {
		return 0, nil, err
	}
	if onBehalfOf != "" {
		req.Header.Set(OnBehalfOfHeader, onBehalfOf)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("host %s: %s %s: %w", c.label(), method, req.URL.Path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return 0, nil, fmt.Errorf("host %s: reading %s: %w", c.label(), req.URL.Path, err)
	}
	if len(data) > maxResponseBytes {
		return 0, nil, fmt.Errorf("host %s: %s answer is larger than %d bytes", c.label(), req.URL.Path, maxResponseBytes)
	}
	return resp.StatusCode, data, nil
}

// label names the host in errors: its name, or the URL before pairing.
func (c *Client) label() string {
	if c.host.Name != "" {
		return c.host.Name
	}
	return c.base.Host
}

// readAPIError turns a non-2xx response into an *APIError.
func readAPIError(resp *http.Response) error {
	e := &APIError{Status: resp.StatusCode}
	var body struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if json.Unmarshal(data, &body) == nil {
		e.Code, e.Message = Clean(body.Code), Clean(body.Error)
	}
	return e
}

// Health is the host's GET /healthz answer.
type Health struct {
	OK       bool     `json:"ok"`
	Version  string   `json:"version"`
	Started  string   `json:"started"`
	Features []string `json:"features"`
	PhoneOff bool     `json:"phone_off,omitempty"`
}

// Healthz fetches /healthz (no credential needed).
func (c *Client) Healthz(ctx context.Context) (Health, error) {
	var h Health
	err := c.Do(ctx, http.MethodGet, "/healthz", nil, &h)
	return h, err
}

// PairResult is the host's POST /v1/controllers/pair answer.
type PairResult struct {
	ControllerID string   `json:"controller_id"`
	Token        string   `json:"token"`
	Scopes       []string `json:"scopes"`
	Version      string   `json:"version"`
	Features     []string `json:"features"`
}

// Pair redeems a controller pairing code (from `agentctl serve pair
// --controller` on the host) and returns the new credential.
func (c *Client) Pair(ctx context.Context, code, name string) (PairResult, error) {
	var out PairResult
	in := struct {
		Code string `json:"code"`
		Name string `json:"name"`
	}{code, name}
	if err := c.Do(ctx, http.MethodPost, "/v1/controllers/pair", in, &out); err != nil {
		return PairResult{}, err
	}
	if out.Token == "" || out.ControllerID == "" || len(out.Scopes) == 0 {
		return PairResult{}, errors.New("the host's pairing answer has no credential")
	}
	return out, nil
}

// RevokeSelf deletes this controller's credential on the host.
func (c *Client) RevokeSelf(ctx context.Context) error {
	return c.Do(ctx, http.MethodDelete, "/v1/controllers/self", nil, nil)
}

// HostInfo is the part of GET /v1/host the laptop uses.
type HostInfo struct {
	ServerTime string `json:"server_time"`
	Agentctl   struct {
		Version   string `json:"version"`
		UptimeSec int64  `json:"uptime_sec"`
		// PublicURL is the host's serve.public_hostname base while it holds
		// a valid certificate (links on it open without a LAN route).
		PublicURL string `json:"public_url,omitempty"`
	} `json:"agentctl"`
}

// HostInfo fetches GET /v1/host (read scope).
func (c *Client) HostInfo(ctx context.Context) (HostInfo, error) {
	var h HostInfo
	err := c.Do(ctx, http.MethodGet, "/v1/host", nil, &h)
	return h, err
}

// Agent is one entry of the host's GET /v1/agents.
type Agent struct {
	Name         string `json:"name"`
	Description  string `json:"description"`
	Scope        string `json:"scope"`
	Project      string `json:"project,omitempty"`
	Orchestrator bool   `json:"orchestrator,omitempty"`
}

// Agents fetches the agents the host can dispatch (read scope).
func (c *Client) Agents(ctx context.Context) ([]Agent, error) {
	var out struct {
		Agents []Agent `json:"agents"`
	}
	err := c.Do(ctx, http.MethodGet, "/v1/agents", nil, &out)
	return out.Agents, err
}

// parseCAPEM decodes a single CA certificate and, when want is set, checks
// its fingerprint.
func parseCAPEM(caPEM, want string) (*x509.Certificate, error) {
	block, rest := pem.Decode([]byte(caPEM))
	if block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) != 0 {
		return nil, errors.New("pinned CA is not a single PEM certificate")
	}
	ca, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parsing pinned CA: %w", err)
	}
	if !ca.IsCA {
		return nil, errors.New("pinned certificate is not a CA")
	}
	if want != "" {
		norm, err := NormalizeFingerprint(want)
		if err != nil {
			return nil, err
		}
		if got := Fingerprint(ca.Raw); got != norm {
			return nil, fmt.Errorf("pinned CA fingerprint %s does not match the recorded %s", got, norm)
		}
	}
	return ca, nil
}

// encodeCAPEM is the PEM form stored in a record.
func encodeCAPEM(der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// Fleet fetches the host's own windows: GET /v1/fleet?local=1 (read scope).
func (c *Client) Fleet(ctx context.Context) ([]Group, error) {
	var body FleetBody
	if err := c.Do(ctx, http.MethodGet, "/v1/fleet?local=1", nil, &body); err != nil {
		return nil, err
	}
	return body.Groups, nil
}

// IsAuthError reports whether err is the host refusing the controller
// credential (401 or 403): retrying cannot help until the host is paired
// again.
func IsAuthError(err error) bool {
	if e, ok := errors.AsType[*APIError](err); ok {
		return e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden
	}
	return false
}
