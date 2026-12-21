package hosts

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/safefs"
)

// maxRecordBytes bounds a host record read from disk.
const maxRecordBytes = 64 << 10

// ErrNotFound is returned (wrapped) for a host that has no record.
var ErrNotFound = errors.New("no such host")

// Store reads and writes host records in <root>/serve/hosts.
type Store struct {
	// root is the state dir: the safefs root every directory below it is
	// checked from.
	root string
}

// DefaultStore is the store under the agentctl state dir, resolved now
// (never at package init).
func DefaultStore() (*Store, error) {
	dir, err := config.StateDir()
	if err != nil {
		return nil, fmt.Errorf("resolving the state dir: %w", err)
	}
	return NewStore(dir), nil
}

// NewStore returns the store for host records under stateDir.
func NewStore(stateDir string) *Store { return &Store{root: filepath.Clean(stateDir)} }

// Dir is the directory holding the records: <StateDir>/serve/hosts.
func (s *Store) Dir() string { return filepath.Join(s.root, "serve", "hosts") }

func (s *Store) path(name string) string { return filepath.Join(s.Dir(), name+".json") }

// Load reads one host record. It refuses a record that is not a regular
// file readable by the owner alone (like serve's cloudflare.token): a loose
// file means the token may have leaked.
func (s *Store) Load(name string) (Host, error) {
	if err := ValidateName(name); err != nil {
		return Host{}, err
	}
	return readRecord(s.path(name), name)
}

// List returns every host record, sorted by name. A record that cannot be
// read is reported in the error and left out; the others are still
// returned.
func (s *Store) List() ([]Host, error) {
	entries, err := os.ReadDir(s.Dir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", s.Dir(), err)
	}
	var out []Host
	var errs []error
	for _, e := range entries {
		n := e.Name()
		if strings.HasPrefix(n, ".") || !strings.HasSuffix(n, ".json") {
			continue
		}
		name := strings.TrimSuffix(n, ".json")
		if ValidateName(name) != nil {
			continue
		}
		h, err := readRecord(s.path(name), name)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, errors.Join(errs...)
}

// Names lists the configured host names; unreadable records are skipped.
func (s *Store) Names() []string {
	list, _ := s.List()
	names := make([]string, 0, len(list))
	for _, h := range list {
		names = append(names, h.Name)
	}
	return names
}

// ParseRef is the package ParseRef against the configured hosts.
func (s *Store) ParseRef(ref string) (host, rest string, ok bool) {
	return ParseRef(ref, s.Names())
}

// Exists reports whether a record (readable or not) is on disk for name.
func (s *Store) Exists(name string) bool {
	_, err := os.Lstat(s.path(name))
	return err == nil
}

// Save writes h atomically with mode 0600, creating the hosts dir 0700 (and
// tightening an existing one).
func (s *Store) Save(h Host) error {
	if err := ValidateName(h.Name); err != nil {
		return err
	}
	if err := validateRecord(h); err != nil {
		return err
	}
	// Checked on save only: a record whose target fails is still loaded so
	// `host set --no-ssh` can fix it, and SSHArgv refuses the target anyway.
	if h.SSH != "" {
		if err := ValidateSSHTarget(h.SSH); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(h, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding host %s: %w", h.Name, err)
	}
	if err := safefs.MkdirAll(s.root, s.Dir(), 0o700); err != nil {
		return fmt.Errorf("creating %s: %w", s.Dir(), err)
	}
	if err := safefs.ChmodDir(s.Dir(), 0o700); err != nil {
		return err
	}
	if err := safefs.WriteFile(s.root, s.path(h.Name), append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("writing host %s: %w", h.Name, err)
	}
	return nil
}

// Remove deletes the record for name.
func (s *Store) Remove(name string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	err := os.Remove(s.path(name))
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w %q", ErrNotFound, name)
	}
	if err != nil {
		return fmt.Errorf("removing host %s: %w", name, err)
	}
	return nil
}

// readRecord opens path without following a symlink, checks it is a
// regular file with no group or other permission bits, and decodes it. The
// token never appears in an error.
func readRecord(path, name string) (Host, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Host{}, fmt.Errorf("%w %q: pair it with `agentctl host add`", ErrNotFound, name)
	case errors.Is(err, syscall.ELOOP):
		return Host{}, fmt.Errorf("host %s: %s is not a regular file", name, path)
	case err != nil:
		return Host{}, fmt.Errorf("reading host %s: %w", name, err)
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return Host{}, fmt.Errorf("reading host %s: %w", name, err)
	}
	if !fi.Mode().IsRegular() {
		return Host{}, fmt.Errorf("host %s: %s is not a regular file", name, path)
	}
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		return Host{}, fmt.Errorf("host %s: %s has mode %04o, readable by others: run chmod 600 %s, then consider `agentctl host rm %s` and pairing again", name, path, perm, path, name)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxRecordBytes+1))
	if err != nil {
		return Host{}, fmt.Errorf("reading host %s: %w", name, err)
	}
	if len(data) > maxRecordBytes {
		return Host{}, fmt.Errorf("host %s: %s is too large", name, path)
	}
	var h Host
	if err := json.Unmarshal(data, &h); err != nil {
		// json errors quote at most an offset and a type, never the value.
		return Host{}, fmt.Errorf("host %s: parsing %s: %w", name, path, err)
	}
	if h.Name != name {
		return Host{}, fmt.Errorf("host %s: %s names host %q", name, path, h.Name)
	}
	if err := validateRecord(h); err != nil {
		return Host{}, fmt.Errorf("host %s: %w", name, err)
	}
	return h, nil
}

// validateRecord checks the fields every record needs.
func validateRecord(h Host) error {
	if _, err := NormalizeURL(h.URL); err != nil {
		return err
	}
	if h.Token == "" {
		return errors.New("record has no controller token")
	}
	if len(h.Scopes) == 0 {
		return errors.New("record has no scopes")
	}
	if h.CAPEM != "" {
		if _, err := parseCAPEM(h.CAPEM, h.CASHA256); err != nil {
			return err
		}
	}
	return nil
}

// LastEvent is when the laptop's serve last heard from the host: the
// fetched_at of <StateDir>/hosts/<name>/fleet.json, which its host watcher
// writes. ok is false when there is no such cache.
func LastEvent(stateDir, name string) (t time.Time, ok bool) {
	data, err := os.ReadFile(filepath.Join(stateDir, "hosts", name, "fleet.json"))
	if err != nil {
		return time.Time{}, false
	}
	var c struct {
		FetchedAt time.Time `json:"fetched_at"`
	}
	if json.Unmarshal(data, &c) != nil || c.FetchedAt.IsZero() {
		return time.Time{}, false
	}
	return c.FetchedAt, true
}

// Root is the state dir the store was opened on.
func (s *Store) Root() string { return s.root }
