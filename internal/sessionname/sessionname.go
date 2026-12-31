// Package sessionname persists the claude `-n` session name and the window's
// nick (internal/nick) per Claude session ID, so resuming a session
// (including a forked resume) can reuse its original name and nick.
// windowstate cannot serve this: a window's record is removed when the
// window closes, which is exactly when a session gets resumed.
package sessionname

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/blsmth/agentctl/internal/paths"
)

const (
	namesDir = "session-names"
	nicksDir = "session-nicks"
)

func file(dir, sessionID string) string {
	root := paths.RuntimeDir()
	if root == "" || sessionID == "" || strings.ContainsAny(sessionID, "/\\") || strings.Contains(sessionID, "..") {
		return ""
	}
	return filepath.Join(root, dir, sessionID)
}

func record(dir, sessionID, value string) error {
	p := file(dir, sessionID)
	if p == "" || value == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(value), 0o600)
}

func lookup(dir, sessionID string) string {
	p := file(dir, sessionID)
	if p == "" {
		return ""
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// Record stores name for sessionID. Best-effort: a no-op without a runtime
// dir, session ID or name.
func Record(sessionID, name string) error { return record(namesDir, sessionID, name) }

// Lookup returns the recorded name for sessionID, or "" when unknown (legacy
// sessions launched before names were recorded).
func Lookup(sessionID string) string { return lookup(namesDir, sessionID) }

// RecordNick stores the window's nick for sessionID. Best-effort like Record.
func RecordNick(sessionID, nick string) error { return record(nicksDir, sessionID, nick) }

// LookupNick returns the nick recorded for sessionID, or "" when unknown
// (sessions launched before nicks were recorded).
func LookupNick(sessionID string) string { return lookup(nicksDir, sessionID) }
