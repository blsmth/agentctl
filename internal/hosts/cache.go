package hosts

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/blsmth/agentctl/internal/fleet"
	"github.com/blsmth/agentctl/internal/safefs"
)

// maxCacheBytes bounds a fleet cache read from disk.
const maxCacheBytes = 16 << 20

// Group is one session's worth of windows as a host's GET /v1/fleet serves
// it (the JSON of serve's fleetwatch.Group; hosts cannot import serve).
type Group struct {
	Session string         `json:"session"`
	Key     string         `json:"key"`
	Project string         `json:"project"`
	Dir     string         `json:"dir"`
	Rollup  string         `json:"rollup"`
	Windows []fleet.Window `json:"windows"`
}

// FleetBody is the body of a host's GET /v1/fleet and of its SSE "fleet"
// event.
type FleetBody struct {
	Generated string  `json:"generated"`
	Groups    []Group `json:"groups"`
}

// FleetCache is <StateDir>/hosts/<name>/fleet.json: the laptop's latest view
// of one host's fleet. The laptop's serve (hostwatch) writes it from the
// host's event stream; without serve, readers fetch and write it themselves
// (Merger).
type FleetCache struct {
	// FetchedAt is when the host was last heard from: the latest fleet, window
	// or keepalive. Zero when it never was.
	FetchedAt time.Time `json:"fetched_at"`
	// CheckedAt is the last attempt to reach the host, successful or not, so
	// readers without serve retry a down host at most every directFetchEvery.
	CheckedAt time.Time `json:"checked_at,omitzero"`
	Connected bool      `json:"connected"`
	Error     string    `json:"error,omitempty"`
	// DisconnectedAt is when Connected last went false (zero while connected).
	DisconnectedAt time.Time `json:"disconnected_at,omitzero"`
	// Revoked marks a host that refused the credential (401/403): nothing
	// retries it until the record changes (`agentctl host add` again).
	Revoked bool `json:"revoked,omitempty"`
	// PairedAt is the paired_at of the host record the cache was written
	// for, so a re-paired host (a new record) is retried even when revoked.
	PairedAt time.Time `json:"paired_at,omitzero"`
	Groups   []Group   `json:"groups"`
}

// CachePath is the fleet cache of host name under stateDir.
func CachePath(stateDir, name string) string {
	return filepath.Join(stateDir, "hosts", name, "fleet.json")
}

// ReadCache reads host name's fleet cache. A missing cache is fs.ErrNotExist
// (wrapped).
func ReadCache(stateDir, name string) (FleetCache, error) {
	if err := ValidateName(name); err != nil {
		return FleetCache{}, err
	}
	path := CachePath(stateDir, name)
	f, err := os.Open(path)
	if err != nil {
		return FleetCache{}, fmt.Errorf("reading %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	var c FleetCache
	dec := json.NewDecoder(&limitedReader{r: f, n: maxCacheBytes})
	if err := dec.Decode(&c); err != nil {
		return FleetCache{}, fmt.Errorf("parsing %s: %w", path, err)
	}
	return c, nil
}

// WriteCache writes host name's fleet cache atomically, mode 0600, creating
// <stateDir>/hosts/<name> 0700.
func WriteCache(stateDir, name string, c FleetCache) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	if c.Groups == nil {
		c.Groups = []Group{}
	}
	data, err := json.Marshal(c)
	if err != nil {
		return fmt.Errorf("encoding the %s fleet cache: %w", name, err)
	}
	root := filepath.Clean(stateDir)
	dir := filepath.Join(root, "hosts", name)
	if err := safefs.MkdirAll(root, dir, 0o700); err != nil {
		return fmt.Errorf("creating %s: %w", dir, err)
	}
	if err := safefs.WriteFile(root, CachePath(root, name), append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("writing the %s fleet cache: %w", name, err)
	}
	return nil
}

// cacheMissing reports whether err is a missing cache.
func cacheMissing(err error) bool { return errors.Is(err, fs.ErrNotExist) }

// limitedReader fails (rather than truncating) past n bytes, so an oversized
// cache is an error, not a silently cut JSON document.
type limitedReader struct {
	r io.Reader
	n int64
}

func (l *limitedReader) Read(p []byte) (int, error) {
	if l.n <= 0 {
		return 0, errors.New("fleet cache too large")
	}
	if int64(len(p)) > l.n {
		p = p[:l.n]
	}
	n, err := l.r.Read(p)
	l.n -= int64(n)
	return n, err
}
