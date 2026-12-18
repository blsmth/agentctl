package hosts

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/blsmth/agentctl/internal/safefs"
)

// Notices ledger: <StateDir>/hosts/<name>/notices.json records the
// completion notices already typed into a parent window on this machine, so
// a notice is delivered once even across reconnects and serve restarts.

// Ledger bounds: entries older than noticeTTL, or beyond maxNotices (oldest
// first), are dropped on write.
const (
	noticeTTL  = 7 * 24 * time.Hour
	maxNotices = 500
)

// NoticeKey identifies one completion notice: the remote window, its agent
// session, and when it entered the state the notice reports.
type NoticeKey struct {
	Window     string `json:"window"`
	SessionID  string `json:"session_id"`
	StateSince string `json:"state_since"`
}

// noticeEntry is one delivered notice.
type noticeEntry struct {
	NoticeKey
	DeliveredAt time.Time `json:"delivered_at"`
}

// noticeLedger is the notices.json document.
type noticeLedger struct {
	Notices []noticeEntry `json:"notices"`
}

// NoticesPath is host name's notices ledger under stateDir.
func NoticesPath(stateDir, name string) string {
	return filepath.Join(stateDir, "hosts", name, "notices.json")
}

// Notices is one host's ledger in memory. Not safe for concurrent use: each
// host's hostwatch goroutine owns its own.
type Notices struct {
	stateDir, name string
	entries        []noticeEntry
}

// LoadNotices reads host name's ledger; a missing or unreadable one is
// empty (an unreadable ledger is logged by the caller through err, and the
// worst case is a repeated notice).
func LoadNotices(stateDir, name string) (*Notices, error) {
	n := &Notices{stateDir: stateDir, name: name}
	if err := ValidateName(name); err != nil {
		return n, err
	}
	data, err := os.ReadFile(NoticesPath(stateDir, name))
	if os.IsNotExist(err) {
		return n, nil
	}
	if err != nil {
		return n, fmt.Errorf("reading the %s notices ledger: %w", name, err)
	}
	var l noticeLedger
	if err := json.Unmarshal(data, &l); err != nil {
		return n, fmt.Errorf("parsing the %s notices ledger: %w", name, err)
	}
	n.entries = l.Notices
	return n, nil
}

// Delivered reports whether k is in the ledger.
func (n *Notices) Delivered(k NoticeKey) bool {
	return slices.ContainsFunc(n.entries, func(e noticeEntry) bool { return e.NoticeKey == k })
}

// Record adds k (delivered at now), prunes, and writes the ledger
// atomically (0600, dir 0700).
func (n *Notices) Record(k NoticeKey, now time.Time) error {
	if !n.Delivered(k) {
		n.entries = append(n.entries, noticeEntry{NoticeKey: k, DeliveredAt: now})
	}
	n.entries = slices.DeleteFunc(n.entries, func(e noticeEntry) bool { return now.Sub(e.DeliveredAt) > noticeTTL })
	if len(n.entries) > maxNotices {
		n.entries = n.entries[len(n.entries)-maxNotices:]
	}
	if err := ValidateName(n.name); err != nil {
		return err
	}
	data, err := json.Marshal(noticeLedger{Notices: n.entries})
	if err != nil {
		return fmt.Errorf("encoding the %s notices ledger: %w", n.name, err)
	}
	root := filepath.Clean(n.stateDir)
	dir := filepath.Join(root, "hosts", n.name)
	if err := safefs.MkdirAll(root, dir, 0o700); err != nil {
		return fmt.Errorf("creating %s: %w", dir, err)
	}
	if err := safefs.WriteFile(root, NoticesPath(root, n.name), append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("writing the %s notices ledger: %w", n.name, err)
	}
	return nil
}
