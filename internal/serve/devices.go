package serve

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/blsmth/agentctl/internal/logging"
	"github.com/blsmth/agentctl/internal/safefs"
)

// DevicesFile is the paired-device list under the serve dir.
const DevicesFile = "devices.json"

// lastSeenEvery bounds how often an authenticated request rewrites
// devices.json to bump last_seen.
const lastSeenEvery = 5 * time.Minute

// Device is a paired phone (or browser) or controller. Only the SHA-256 of
// its token is stored; the token itself exists only in the phone's cookie or
// the controller's Bearer credential.
type Device struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Created     time.Time `json:"created"`
	LastSeen    time.Time `json:"last_seen,omitzero"`
	TokenSHA256 string    `json:"token_sha256"`
	// Scopes is nil for a phone (every route a phone has always reached) and
	// a non-empty subset of the Scope* constants for a controller, which
	// authenticates with a Bearer token instead of a cookie.
	Scopes []string `json:"scopes,omitempty"`
}

// Controller scopes. A phone (nil Scopes) has read, act and approve
// implicitly; dispatch is controller-only.
const (
	// ScopeRead covers the Device routes (fleet, panes, events, ...).
	ScopeRead = "read"
	// ScopeAct covers the Write routes (reply, answer, interrupt, ...) and
	// terminal input.
	ScopeAct = "act"
	// ScopeApprove covers POST /v1/approvals/{id}.
	ScopeApprove = "approve"
	// ScopeDispatch covers the controller dispatch routes.
	ScopeDispatch = "dispatch"
)

// AllScopes lists every scope in canonical order.
var AllScopes = []string{ScopeRead, ScopeAct, ScopeApprove, ScopeDispatch}

// Device kinds, for `serve devices` and the audit log.
const (
	KindPhone      = "phone"
	KindController = "controller"
)

// IsController reports whether d is a controller (has scopes).
func (d Device) IsController() bool { return len(d.Scopes) > 0 }

// Kind is KindController or KindPhone.
func (d Device) Kind() string {
	if d.IsController() {
		return KindController
	}
	return KindPhone
}

// Allows reports whether d may use scope. A phone allows everything a phone
// has always been able to do (read, act, approve) but not dispatch; a
// controller allows exactly its scopes.
func (d Device) Allows(scope string) bool {
	if !d.IsController() {
		return scope == ScopeRead || scope == ScopeAct || scope == ScopeApprove
	}
	return slices.Contains(d.Scopes, scope)
}

// ParseScopes validates a comma-separated scope list and returns it
// deduplicated in canonical order. An empty list is an error: a controller
// with no scopes would read back as a phone.
func ParseScopes(list string) ([]string, error) {
	return NormalizeScopes(strings.Split(list, ","))
}

// NormalizeScopes validates scopes and returns them deduplicated in
// canonical order (blank entries are ignored). It refuses an unknown scope
// and an empty result.
func NormalizeScopes(scopes []string) ([]string, error) {
	seen := map[string]bool{}
	for _, sc := range scopes {
		sc = strings.TrimSpace(sc)
		if sc == "" {
			continue
		}
		if !slices.Contains(AllScopes, sc) {
			return nil, fmt.Errorf("unknown scope %q (valid: %s)", sc, strings.Join(AllScopes, ", "))
		}
		seen[sc] = true
	}
	var out []string
	for _, sc := range AllScopes {
		if seen[sc] {
			out = append(out, sc)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("a controller needs at least one scope")
	}
	return out, nil
}

// DeviceStore persists devices to devices.json. The CLI (`serve devices rm`)
// and the running server both mutate the file, so every mutation takes an
// flock, re-reads the file, applies the change and replaces it atomically;
// readers reload whenever the file's mtime or size changes. A revocation from
// the CLI therefore takes effect on the server's next request.
type DeviceStore struct {
	path string

	mu      sync.Mutex
	devices []Device
	stamp   fileStamp
}

type fileStamp struct {
	mod  time.Time
	size int64
	ok   bool
}

// OpenDeviceStore returns the store for <dir>/devices.json. A missing file is
// an empty store.
func OpenDeviceStore(dir string) (*DeviceStore, error) {
	s := &DeviceStore{path: filepath.Join(dir, DevicesFile)}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reloadLocked(); err != nil {
		return nil, err
	}
	return s, nil
}

// List returns every device, oldest first.
func (s *DeviceStore) List() ([]Device, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reloadLocked(); err != nil {
		return nil, err
	}
	return append([]Device(nil), s.devices...), nil
}

// Add pairs a new phone and returns it together with its token, which the
// caller must hand to the device and then forget.
func (s *DeviceStore) Add(name string, now time.Time) (Device, string, error) {
	return s.add(name, nil, now)
}

// AddController pairs a new controller with scopes (validated by
// NormalizeScopes) and returns it with its Bearer token.
func (s *DeviceStore) AddController(name string, scopes []string, now time.Time) (Device, string, error) {
	scopes, err := NormalizeScopes(scopes)
	if err != nil {
		return Device{}, "", err
	}
	return s.add(name, scopes, now)
}

func (s *DeviceStore) add(name string, scopes []string, now time.Time) (Device, string, error) {
	token, err := randomToken(32)
	if err != nil {
		return Device{}, "", err
	}
	idBytes := make([]byte, 6)
	if _, err := rand.Read(idBytes); err != nil {
		return Device{}, "", fmt.Errorf("generating device id: %w", err)
	}
	d := Device{
		ID:          hex.EncodeToString(idBytes),
		Name:        strings.TrimSpace(name),
		Created:     now.UTC(),
		TokenSHA256: hashToken(token),
		Scopes:      scopes,
	}
	if d.Name == "" {
		d.Name = "device-" + d.ID[:4]
		if d.IsController() {
			d.Name = "controller-" + d.ID[:4]
		}
	}
	err = s.mutate(func(list []Device) ([]Device, error) {
		return append(list, d), nil
	})
	if err != nil {
		return Device{}, "", err
	}
	return d, token, nil
}

// Remove revokes the device whose id or name is ref. A name shared by
// several devices is ambiguous and must be removed by id.
func (s *DeviceStore) Remove(ref string) (Device, error) {
	var removed Device
	err := s.mutate(func(list []Device) ([]Device, error) {
		idx := -1
		for i, d := range list {
			if d.ID == ref {
				idx = i
				break
			}
		}
		if idx < 0 {
			for i, d := range list {
				if d.Name != ref {
					continue
				}
				if idx >= 0 {
					return nil, fmt.Errorf("several devices are named %q: remove by id", ref)
				}
				idx = i
			}
		}
		if idx < 0 {
			return nil, fmt.Errorf("no device with id or name %q", ref)
		}
		removed = list[idx]
		return append(list[:idx:idx], list[idx+1:]...), nil
	})
	if err == nil {
		if derr := dropSubscriptions(filepath.Dir(s.path), removed.ID); derr != nil {
			logging.Warn("serve: dropping subscriptions of device %s: %v", removed.ID, derr)
		}
	}
	return removed, err
}

// Authenticate returns the device whose token hashes to token's hash. It
// compares in constant time and bumps last_seen at most every lastSeenEvery.
func (s *DeviceStore) Authenticate(token string, now time.Time) (Device, bool) {
	if token == "" {
		return Device{}, false
	}
	want := hashToken(token)
	s.mu.Lock()
	if err := s.reloadLocked(); err != nil {
		s.mu.Unlock()
		return Device{}, false
	}
	var found Device
	ok := false
	for _, d := range s.devices {
		if subtle.ConstantTimeCompare([]byte(d.TokenSHA256), []byte(want)) == 1 {
			found, ok = d, true
		}
	}
	s.mu.Unlock()
	if !ok {
		return Device{}, false
	}
	if now.Sub(found.LastSeen) >= lastSeenEvery {
		_ = s.mutate(func(list []Device) ([]Device, error) {
			for i := range list {
				if list[i].ID == found.ID {
					list[i].LastSeen = now.UTC()
				}
			}
			return list, nil
		})
		found.LastSeen = now.UTC()
	}
	return found, true
}

// Clear revokes every device.
func (s *DeviceStore) Clear() error {
	if err := s.mutate(func([]Device) ([]Device, error) { return []Device{}, nil }); err != nil {
		return err
	}
	if err := clearSubscriptions(filepath.Dir(s.path)); err != nil {
		logging.Warn("serve: dropping subscriptions: %v", err)
	}
	return nil
}

// mutate applies fn to the on-disk list under an exclusive flock and writes
// the result back.
func (s *DeviceStore) mutate(fn func([]Device) ([]Device, error)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := lockFile(s.path + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	list, err := readDevices(s.path)
	if err != nil {
		return err
	}
	list, err = fn(list)
	if err != nil {
		return err
	}
	if list == nil {
		list = []Device{}
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding devices: %w", err)
	}
	if err := safefs.WriteFile(filepath.Dir(s.path), s.path, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("writing %s: %w", s.path, err)
	}
	s.devices = list
	s.stamp = statFile(s.path)
	return nil
}

// reloadLocked re-reads the file when it changed since the last read.
func (s *DeviceStore) reloadLocked() error {
	st := statFile(s.path)
	if s.devices != nil && st.same(s.stamp) {
		return nil
	}
	list, err := readDevices(s.path)
	if err != nil {
		return err
	}
	s.devices, s.stamp = list, st
	return nil
}

func (a fileStamp) same(b fileStamp) bool {
	return a.ok == b.ok && a.size == b.size && a.mod.Equal(b.mod)
}

func statFile(path string) fileStamp {
	fi, err := os.Stat(path)
	if err != nil {
		return fileStamp{}
	}
	return fileStamp{mod: fi.ModTime(), size: fi.Size(), ok: true}
}

func readDevices(path string) ([]Device, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return []Device{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	var list []Device
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Created.Before(list[j].Created) })
	if list == nil {
		list = []Device{}
	}
	return list, nil
}

// lockFile takes an exclusive flock on path (created 0600) and returns the
// release function.
func lockFile(path string) (func(), error) {
	f, err := safefs.OpenNoFollow(filepath.Dir(path), path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening lock %s: %w", path, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, fmt.Errorf("locking %s: %w", path, err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}

// randomToken returns n random bytes, base64url-encoded without padding.
func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generating token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// hashToken is the stored form of a device token.
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// readFileOrEmpty reads path; a missing file yields no bytes and no error.
func readFileOrEmpty(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	return data, nil
}
