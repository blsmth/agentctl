// Package hosts is the laptop side of remote agentctl hosts: the paired host
// records (Store), the HTTP client that talks to a host's `agentctl serve` as
// a controller (Client), TLS pinning for pairing (Probe) and host-qualified
// refs (ParseRef).
//
// A host record holds the controller's Bearer token, so it lives under the
// serve state dir (<StateDir>/serve/hosts/<name>.json, dir 0700, file 0600),
// which the hook guards keep agents out of. It is written only by `agentctl
// host add` and `agentctl host set`.
package hosts

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Host is one paired remote host.
type Host struct {
	Name string `json:"name"`
	// URL is the host's serve base URL, https://host[:port] with no path.
	URL string `json:"url"`
	// CAPEM is the host's pinned CA certificate. Empty means the host's
	// certificate chains to a publicly trusted root (system roots).
	CAPEM string `json:"ca_pem,omitempty"`
	// CASHA256 is CAPEM's fingerprint (Fingerprint form).
	CASHA256     string    `json:"ca_sha256,omitempty"`
	ControllerID string    `json:"controller_id"`
	Token        string    `json:"token"`
	Scopes       []string  `json:"scopes"`
	PairedAt     time.Time `json:"paired_at"`
	// RemoteVersion is the host's agentctl version when it was paired.
	RemoteVersion string `json:"remote_version,omitempty"`
	// SSH is the optional ssh target ([user@]host[:port], ParseSSHTarget)
	// `host term` uses to view the host's tmux in control mode. Set only by
	// the human (`host add --ssh`, `host set --ssh|--no-ssh`); a binary
	// that predates it ignores the field.
	SSH string `json:"ssh,omitempty"`
}

// Allows reports whether the host granted this controller scope.
func (h Host) Allows(scope string) bool { return slices.Contains(h.Scopes, scope) }

// Controller scopes, as the host's serve names them.
const (
	ScopeRead     = "read"
	ScopeAct      = "act"
	ScopeApprove  = "approve"
	ScopeDispatch = "dispatch"
)

// FeatureController is the /healthz feature a host advertises when it
// accepts controllers.
const FeatureController = "controller-v1"

// FeatureHostWatch is the feature this machine's own serve advertises when
// it follows the paired hosts and keeps their fleet caches (hostwatch).
const FeatureHostWatch = "hostwatch"

var windowIDPattern = regexp.MustCompile(`^@[0-9]+$`)

// ValidWindowID reports whether id is a tmux window ID ("@12"). A host's rows
// with any other ID are dropped: the ID is used in API paths, tmux window
// names and popup titles.
func ValidWindowID(id string) bool { return windowIDPattern.MatchString(id) }

// LocalName is reserved: it would read as this machine.
const LocalName = "local"

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}$`)

// ValidateName checks a host name: a lowercase letter, then up to 30
// lowercase letters, digits or dashes, and not "local".
func ValidateName(name string) error {
	if name == LocalName {
		return fmt.Errorf("host name %q is reserved", name)
	}
	if !namePattern.MatchString(name) {
		return fmt.Errorf("invalid host name %q: use a lowercase letter, then up to 30 lowercase letters, digits or dashes", name)
	}
	return nil
}

// NormalizeURL checks a host's serve URL and returns it as
// https://host[:port]. It refuses any other scheme, credentials, a path,
// a query or a fragment.
func NormalizeURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("invalid host URL: %w", err)
	}
	switch {
	case u.Scheme != "https":
		return "", fmt.Errorf("invalid host URL %q: it must start with https://", raw)
	case u.Host == "" || u.Hostname() == "":
		return "", fmt.Errorf("invalid host URL %q: no host", raw)
	case u.User != nil:
		return "", fmt.Errorf("invalid host URL %q: credentials in the URL are not allowed", raw)
	case u.Path != "" && u.Path != "/", u.RawQuery != "", u.Fragment != "":
		return "", fmt.Errorf("invalid host URL %q: give only https://host[:port]", raw)
	}
	return "https://" + u.Host, nil
}

// Fingerprint formats the SHA-256 of der as AA:BB:..., the form `agentctl
// serve pair --controller` prints for the host's CA.
func Fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return formatFingerprint(sum[:])
}

func formatFingerprint(sum []byte) string {
	h := strings.ToUpper(hex.EncodeToString(sum))
	parts := make([]string, 0, len(sum))
	for i := 0; i < len(h); i += 2 {
		parts = append(parts, h[i:i+2])
	}
	return strings.Join(parts, ":")
}

// NormalizeFingerprint accepts a SHA-256 fingerprint as AA:BB:..., plain
// hex in either case, or with a "sha256:" prefix, and returns it in
// Fingerprint form.
func NormalizeFingerprint(s string) (string, error) {
	t := strings.TrimSpace(s)
	if len(t) > 7 && strings.EqualFold(t[:7], "sha256:") {
		t = t[7:]
	}
	t = strings.NewReplacer(":", "", " ", "", "-", "").Replace(t)
	b, err := hex.DecodeString(t)
	if err != nil || len(b) != sha256.Size {
		return "", fmt.Errorf("invalid fingerprint %q: want the 32-byte SHA-256 as hex (AA:BB:... as `agentctl serve pair --controller` prints it)", s)
	}
	return formatFingerprint(b), nil
}

// ParseRef splits a host-qualified ref "<host>:<ref>" (homelab:@12,
// homelab:a3f9). The prefix counts as a host only when it is one of hosts,
// so a tmux target such as "agentctl-x:@3" stays local. ok is false for a
// local ref, which is returned unchanged.
func ParseRef(s string, hosts []string) (host, ref string, ok bool) {
	h, r, found := strings.Cut(s, ":")
	if !found || r == "" || !slices.Contains(hosts, h) {
		return "", s, false
	}
	return h, r, true
}
