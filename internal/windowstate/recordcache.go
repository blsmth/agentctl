package windowstate

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// racyWindow is how long after a record's mtime the cache still re-reads its
// bytes on a stat match. A rewrite within one mtime tick, of the same size,
// onto a reused inode (writers rename over, and Linux may hand the freed
// inode straight to the next temp file) keeps the stat identical; its mtime
// is then within the filesystem's timestamp granularity of the last check
// (nanoseconds on APFS, a coarse jiffy clock on ext4, a second on HFS+), so
// comparing the content hash inside this window catches it.
const racyWindow = 2 * time.Second

// dirIdleTTL is how long a directory nobody scans stays cached (a session
// that ended).
const dirIdleTTL = 10 * time.Minute

// RecordCache reads windows-dir records, re-reading and re-parsing a file
// only when its size, mtime or inode changed (or, for a record written in the
// last racyWindow, its bytes). Files that disappeared, and dirs not scanned
// for dirIdleTTL, are dropped. Like AllFrom it skips a symlinked dir or entry
// and a file that does not parse (never cached as valid), and applies no
// log-path guard. Safe for concurrent use: scans of one dir are serialized, so
// concurrent readers parse a changed record once.
type RecordCache struct {
	mu        sync.Mutex
	dirs      map[string]*cachedDir
	lastSweep time.Time

	gen    atomic.Uint64
	parses atomic.Int64 // test seam: records parsed
	now    func() time.Time
}

type cachedDir struct {
	mu      sync.Mutex
	used    time.Time // guarded by RecordCache.mu
	entries map[string]*cachedRecord
}

type fileStamp struct {
	size  int64
	mtime int64
	ino   uint64
}

type cachedRecord struct {
	stamp   fileStamp
	sum     [sha256.Size]byte
	checked time.Time // when the bytes behind sum were last read
	gen     uint64
	ws      WindowState
}

// CachedRecord is one record from a RecordCache. Gen is unique to the parse
// that produced State: it changes whenever the file was re-read and parsed,
// so a caller can memoize work derived from State on (path, Gen).
type CachedRecord struct {
	State WindowState
	Gen   uint64
}

// NewRecordCache returns an empty cache.
func NewRecordCache() *RecordCache {
	return &RecordCache{dirs: map[string]*cachedDir{}, now: time.Now}
}

var records = NewRecordCache()

// Records is the process-wide cache that fleet loads and serve's event bus
// share, so a record changed between two loads is parsed once.
func Records() *RecordCache { return records }

// errNotRegular is returned for a record path that is a symlink or not a file.
var errNotRegular = errors.New("windowstate: record is not a regular file")

// AllFrom is the cached AllFrom: every readable record in dir, keyed by
// window ID.
func (c *RecordCache) AllFrom(dir string) map[string]WindowState {
	recs := c.Scan(dir)
	out := make(map[string]WindowState, len(recs))
	for id, r := range recs {
		out[id] = r.State
	}
	return out
}

// Scan returns every readable record in dir, keyed by window ID, with its
// parse generation. An empty, missing or symlinked dir yields an empty map
// and drops what was cached for it.
func (c *RecordCache) Scan(dir string) map[string]CachedRecord {
	out := make(map[string]CachedRecord)
	if dir == "" {
		return out
	}
	dir = filepath.Clean(dir)
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		c.drop(dir)
		return out
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		c.drop(dir)
		return out
	}
	d := c.dir(dir)
	d.mu.Lock()
	defer d.mu.Unlock()
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || !strings.HasSuffix(name, ".json") {
			continue
		}
		seen[name] = true
		r, err := c.lookup(d, dir, name)
		if err != nil {
			continue
		}
		out[strings.TrimSuffix(name, ".json")] = CachedRecord{State: r.ws.shareSafe(), Gen: r.gen}
	}
	for name := range d.entries {
		if !seen[name] {
			delete(d.entries, name)
		}
	}
	return out
}

// Read returns the record at path (a "<windows dir>/<id>.json" file). A
// missing, unreadable or unparseable file is an error, and evicts the entry.
func (c *RecordCache) Read(path string) (CachedRecord, error) {
	path = filepath.Clean(path)
	dir, name := filepath.Dir(path), filepath.Base(path)
	if fi, err := os.Lstat(dir); err != nil {
		c.drop(dir)
		return CachedRecord{}, err
	} else if !fi.IsDir() {
		c.drop(dir)
		return CachedRecord{}, fmt.Errorf("windowstate: %s is not a directory", dir)
	}
	d := c.dir(dir)
	d.mu.Lock()
	defer d.mu.Unlock()
	r, err := c.lookup(d, dir, name)
	if err != nil {
		return CachedRecord{}, err
	}
	return CachedRecord{State: r.ws.shareSafe(), Gen: r.gen}, nil
}

// dir returns dir's entry set, creating it, and sweeps idle dirs.
func (c *RecordCache) dir(dir string) *cachedDir {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if now.Sub(c.lastSweep) >= time.Minute {
		c.lastSweep = now
		for k, d := range c.dirs {
			if now.Sub(d.used) > dirIdleTTL {
				delete(c.dirs, k)
			}
		}
	}
	d := c.dirs[dir]
	if d == nil {
		d = &cachedDir{entries: map[string]*cachedRecord{}}
		c.dirs[dir] = d
	}
	d.used = now
	return d
}

func (c *RecordCache) drop(dir string) {
	c.mu.Lock()
	delete(c.dirs, dir)
	c.mu.Unlock()
}

// lookup returns name's record, re-reading it only when its stat changed or
// it was written within racyWindow of the last read. The caller holds d.mu.
// A failure evicts the entry: an unparseable file is never cached as valid.
func (c *RecordCache) lookup(d *cachedDir, dir, name string) (*cachedRecord, error) {
	r, err := c.lookupUncached(d, dir, name)
	if err != nil {
		delete(d.entries, name)
	}
	return r, err
}

func (c *RecordCache) lookupUncached(d *cachedDir, dir, name string) (*cachedRecord, error) {
	path := filepath.Join(dir, name)
	start := c.now()
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errNotRegular
	}
	st := stampOf(fi)
	old := d.entries[name]
	if old != nil && old.stamp == st && st.mtime < old.checked.Add(-racyWindow).UnixNano() {
		return old, nil
	}
	data, err := readNoFollow(path)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	if old != nil && old.stamp == st && old.sum == sum {
		old.checked = start
		return old, nil
	}
	r := &cachedRecord{stamp: st, sum: sum, checked: start}
	c.parses.Add(1)
	if err := json.Unmarshal(data, &r.ws); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	r.gen = c.gen.Add(1)
	d.entries[name] = r
	return r, nil
}

func stampOf(fi fs.FileInfo) fileStamp {
	st := fileStamp{size: fi.Size(), mtime: fi.ModTime().UnixNano()}
	if s, ok := fi.Sys().(*syscall.Stat_t); ok {
		st.ino = uint64(s.Ino) //nolint:unconvert // differs per OS
	}
	return st
}

// shareSafe returns a copy of a cached record that shares nothing mutable
// with the cache (its map and pointer fields are copied).
func (ws WindowState) shareSafe() WindowState {
	ws = ws.clone()
	ws.RemoteParent = copyPtr(ws.RemoteParent)
	ws.Attention = copyPtr(ws.Attention)
	ws.PendingVerdict = copyPtr(ws.PendingVerdict)
	ws.MissedApproval = copyPtr(ws.MissedApproval)
	ws.Review = copyPtr(ws.Review)
	return ws
}

// copyPtr returns a pointer to a copy of *p (nil for nil). The pointees are
// flat value structs; TestShareSafeCoversReferenceFields keeps it that way.
func copyPtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
