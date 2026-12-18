package windowstate

import (
	"errors"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/blsmth/agentctl/internal/safefs"
)

// PruneResult counts what PruneSidecars removed.
type PruneResult struct {
	Locks, Tombstones int
}

// PruneSidecars removes the orphan sidecars of the windows dir under
// runtimeDir: tmux window IDs are never reused for long, so a dir
// accumulates one "<id>.json.lock" and one "<id>.gone" per window ever
// closed (over a thousand files), and each costs an fd and an lstat per
// change to a kqueue watcher.
//
//   - A tombstone older than TombstoneTTL is removed. Past the TTL it no
//     longer blocks any write (tombstoneFresh deletes it lazily the next time
//     the window is locked, which for a closed window is never), so removing
//     it changes nothing.
//   - A lock file whose "<id>.json" is gone is removed, but only while this
//     call holds its flock (non-blocking: a held lock is skipped). lockWindow
//     rechecks after it wins the flock that the path still names the file it
//     locked, so a writer that was waiting on the unlinked inode retries on a
//     fresh file rather than running unprotected.
//
// Records, fresh tombstones and anything that is not a regular file are left
// alone (a symlink is never followed or removed). A window ID recycled
// meanwhile is safe: its writer holds the same flock to create the record,
// and the record is checked again under the lock here.
func PruneSidecars(runtimeDir string, now time.Time) PruneResult {
	var res PruneResult
	if runtimeDir == "" {
		return res
	}
	s := store{root: runtimeDir, dir: WindowsDirFor(runtimeDir)}
	if s.checkDir() != nil {
		return res
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return res
	}
	ids := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		switch {
		case strings.HasSuffix(name, ".json.lock"):
			ids[strings.TrimSuffix(name, ".json.lock")] = true
		case strings.HasSuffix(name, ".gone"):
			ids[strings.TrimSuffix(name, ".gone")] = true
		}
	}
	for id := range ids {
		if id == "" || strings.HasPrefix(id, ".") {
			continue
		}
		r := s.pruneOne(id, now)
		res.Locks += r.Locks
		res.Tombstones += r.Tombstones
	}
	return res
}

func (s store) pruneOne(id string, now time.Time) PruneResult {
	var res PruneResult
	if _, err := os.Lstat(s.filePath(id)); err == nil || !errors.Is(err, os.ErrNotExist) {
		return res // live record (or unknown): leave its sidecars
	}
	lockPath := s.filePath(id) + ".lock"
	f, err := safefs.OpenNoFollow(s.root, lockPath, os.O_RDWR, 0o600)
	if err != nil {
		// No lock file (only a tombstone): create-free path, expire it alone.
		if errors.Is(err, os.ErrNotExist) {
			if s.pruneTombstone(id, now) {
				res.Tombstones++
			}
		}
		return res
	}
	defer f.Close() //nolint:errcheck
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return res // held
	}
	if !lockIsCurrent(f, lockPath) {
		return res
	}
	// Recheck under the lock: a launch may have written the record.
	if _, err := os.Lstat(s.filePath(id)); err == nil || !errors.Is(err, os.ErrNotExist) {
		return res
	}
	if s.pruneTombstone(id, now) {
		res.Tombstones++
	}
	if os.Remove(lockPath) == nil {
		res.Locks++
	}
	return res
}

// pruneTombstone removes id's tombstone when it is past TombstoneTTL, by the
// same age rule as tombstoneFresh. The caller holds the window lock, or knows
// no lock file exists.
func (s store) pruneTombstone(id string, now time.Time) bool {
	gp := s.goneFilePath(id)
	fi, err := os.Lstat(gp)
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	data, err := readNoFollow(gp)
	if err != nil {
		return false
	}
	at := fi.ModTime()
	if t, perr := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(data))); perr == nil {
		at = t
	}
	if now.Sub(at) <= TombstoneTTL {
		return false
	}
	return os.Remove(gp) == nil
}
