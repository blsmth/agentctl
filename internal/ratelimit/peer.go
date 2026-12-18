package ratelimit

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/blsmth/agentctl/internal/claudehome"
	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/safefs"
)

// Limits on what a peer may hand over, so a paired machine cannot fill the
// disk or pin its reading as the newest one forever.
const (
	// MaxPeerAccounts bounds the accounts one exchange carries.
	MaxPeerAccounts = 32
	// maxPeerFuture is how far past now a peer's UpdatedAt may be (clock skew).
	maxPeerFuture = 5 * time.Minute
)

// AccountLimits is one account's local reading in an exchange between two
// machines (GET /v1/ratelimits and POST /v1/ratelimits/peer). Account is the
// sender's account name; Home marks the sender's ~/.claude account, which the
// receiver maps to its own when the names differ ("" and the home account are
// the same account).
type AccountLimits struct {
	Account string           `json:"account"`
	Home    bool             `json:"home,omitempty"`
	Limits  PushedRateLimits `json:"limits"`
}

// peerPath is the file holding what host reported for account:
// ratelimits-<account>@<host>.json (ratelimits@<host>.json for the unnamed one).
func peerPath(account, host string) (string, error) {
	if account != "" && !config.ValidAccountName(account) {
		return "", fmt.Errorf("invalid account name %q", account)
	}
	dir, err := config.StateDir()
	if err != nil {
		return "", fmt.Errorf("resolving state dir: %w", err)
	}
	return filepath.Join(dir, peerPrefix(account)+host+".json"), nil
}

func peerPrefix(account string) string {
	if account == "" {
		return "ratelimits@"
	}
	return "ratelimits-" + account + "@"
}

// validPeerHost reports whether name is usable inside a file name: the host
// name syntax of internal/hosts (lowercase letters, digits, dashes).
func validPeerHost(name string) bool {
	if name == "" || len(name) > 31 || name[0] < 'a' || name[0] > 'z' {
		return false
	}
	for _, c := range name {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// LocalSnapshot is this machine's own reading of every account that has one:
// never what peers reported, so two machines cannot echo each other's data.
func LocalSnapshot() []AccountLimits {
	home := claudehome.HomeAccount()
	var out []AccountLimits
	for _, a := range claudehome.All() {
		pr, err := loadOwn(a.Name, a.Name == home)
		if err != nil || pr == nil {
			continue
		}
		out = append(out, AccountLimits{Account: a.Name, Home: a.Name == home, Limits: *pr})
	}
	return out
}

// loadOwn is LoadPushedFor without the peers.
func loadOwn(account string, ownsLegacy bool) (*PushedRateLimits, error) {
	path, err := pushedPathFor(account)
	if err != nil {
		return nil, err
	}
	pr, err := loadPushedFile(path)
	if err != nil || pr != nil || account == "" || !ownsLegacy {
		return pr, err
	}
	legacy, err := pushedRateLimitsPath()
	if err != nil {
		return nil, err
	}
	return loadPushedFile(legacy)
}

// MapAccount maps the sender's account to one of this machine's, or false
// when it has no counterpart. exact is true for a name match; false for the
// home fallback.
func MapAccount(a AccountLimits) (acct string, exact, ok bool) {
	for _, l := range claudehome.All() {
		if l.Name == a.Account {
			return l.Name, true, true
		}
	}
	if a.Home || a.Account == "" {
		return claudehome.HomeAccount(), false, true
	}
	return "", false, false
}

// StorePeer records what host reported, each account under this machine's
// account of the same name. Accounts with no counterpart, an unusable
// reading (percentages outside 0-100, a time in the future) or no window at
// all are skipped. It returns how many were stored. Files are 0600.
func StorePeer(host string, in []AccountLimits, now time.Time) (int, error) {
	if !validPeerHost(host) {
		return 0, fmt.Errorf("invalid peer name %q", host)
	}
	if len(in) > MaxPeerAccounts {
		return 0, fmt.Errorf("too many accounts (%d, max %d)", len(in), MaxPeerAccounts)
	}
	// Name matches first: a home fallback must never take the place of an
	// account another entry matched by name.
	type target struct {
		acct string
		l    PushedRateLimits
	}
	var exact, fallback []target
	claimed := map[string]bool{}
	for _, a := range in {
		acct, isExact, ok := MapAccount(a)
		if !ok || !usablePeer(&a.Limits, now) {
			continue
		}
		pr := a.Limits
		// The source text is the peer's own; the loader labels it by host.
		pr.Source = ""
		// A peer's clock may run ahead: never claim a time after ours.
		pr.UpdatedAt = min(pr.UpdatedAt, now.Unix())
		if isExact {
			exact = append(exact, target{acct, pr})
			claimed[acct] = true
		} else {
			fallback = append(fallback, target{acct, pr})
		}
	}
	for _, t := range fallback {
		if !claimed[t.acct] {
			exact = append(exact, t)
			claimed[t.acct] = true
		}
	}
	n := 0
	for _, t := range exact {
		path, err := peerPath(t.acct, host)
		if err != nil {
			return n, err
		}
		if err := writeJSON0600(path, &t.l); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// usablePeer vets a peer reading.
func usablePeer(pr *PushedRateLimits, now time.Time) bool {
	if pr.UpdatedAt <= 0 || time.Unix(pr.UpdatedAt, 0).After(now.Add(maxPeerFuture)) {
		return false
	}
	if pr.FiveHour == nil && pr.SevenDay == nil && pr.SpendLimit == nil {
		return false
	}
	for _, w := range []*PushedWindow{pr.FiveHour, pr.SevenDay, pr.SpendLimit} {
		if w != nil && (w.UsedPercentage < 0 || w.UsedPercentage > 100 || w.ResetsAt < 0) {
			return false
		}
	}
	return true
}

func writeJSON0600(path string, pr *PushedRateLimits) error {
	data, err := marshalPushed(pr)
	if err != nil {
		return err
	}
	if err := safefs.ReplaceFile(path, data, 0o600); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}

// loadPeers reads every peer file of account, keyed by host. Unreadable or
// future-dated files are skipped.
func loadPeers(account string, now time.Time) map[string]*PushedRateLimits {
	dir, err := config.StateDir()
	if err != nil {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	prefix := peerPrefix(account)
	out := map[string]*PushedRateLimits{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".json") {
			continue
		}
		host := strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".json")
		if !validPeerHost(host) {
			continue
		}
		pr, err := loadPushedFile(filepath.Join(dir, name))
		if err != nil || pr == nil || !usablePeer(pr, now) {
			continue
		}
		out[host] = pr
	}
	return out
}

// Reading is an account's newest usage and where it came from.
type Reading struct {
	Limits *PushedRateLimits
	// Host is the peer that reported it, "" for this machine's own.
	Host string
}

// Newest returns the reading with the newest UpdatedAt among this machine's
// own file and the peers' files (the own one wins a tie), with Source
// "@<host>" for a peer's. Nothing else decides: a peer's reading never
// lowers what a newer local one says. A nil Limits means no data.
func Newest(account string, ownsLegacy bool, now time.Time) (Reading, error) {
	own, err := loadOwn(account, ownsLegacy)
	if err != nil {
		return Reading{}, err
	}
	best := Reading{Limits: own}
	for host, pr := range loadPeers(account, now) {
		if best.Limits == nil || pr.UpdatedAt > best.Limits.UpdatedAt ||
			(pr.UpdatedAt == best.Limits.UpdatedAt && best.Host != "" && host < best.Host) {
			cp := *pr
			cp.Source = "@" + host
			best = Reading{Limits: &cp, Host: host}
		}
	}
	return best, nil
}
