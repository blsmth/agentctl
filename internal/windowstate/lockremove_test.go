package windowstate

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRemovalDeletesLockFile(t *testing.T) {
	for _, tt := range []struct {
		name string
		op   func(id string)
	}{
		{"Remove", Remove},
		{"Claim", func(id string) {
			if _, ok := Claim(id, nil); !ok {
				t.Fatal("claim failed")
			}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			SetDirForTest(dir)
			t.Cleanup(func() { SetDirForTest("") })
			if err := Write("@1", WindowState{State: "working"}); err != nil {
				t.Fatal(err)
			}
			// A real writer leaves the lock file behind.
			if err := Update("@1", func(ws *WindowState) { ws.State = "idle" }); err != nil {
				t.Fatal(err)
			}
			lock := filepath.Join(dir, "@1.json.lock")
			if !exists(lock) {
				t.Fatal("fixture: no lock file after Update")
			}
			tt.op("@1")
			if exists(lock) {
				t.Error("lock file left behind")
			}
			if !exists(filepath.Join(dir, "@1.gone")) {
				t.Error("no tombstone")
			}
			// A late hook is refused and does not leave a lock file either.
			if err := Update("@1", func(*WindowState) {}); !errors.Is(err, ErrGone) {
				t.Fatalf("late update = %v, want ErrGone", err)
			}
			if exists(lock) {
				t.Error("late update left a lock file")
			}
		})
	}
}

func TestClaimAbortKeepsLockFile(t *testing.T) {
	dir := t.TempDir()
	SetDirForTest(dir)
	t.Cleanup(func() { SetDirForTest("") })
	if err := Write("@1", WindowState{State: "idle"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := Claim("@1", func() bool { return false }); ok {
		t.Fatal("claimed despite confirm=false")
	}
	// The live window's lock stays usable either way; check it still works.
	if err := Update("@1", func(ws *WindowState) { ws.State = "working" }); err != nil {
		t.Fatal(err)
	}
}

// heldElsewhere reports whether another open file description holds the
// flock on the file path names now.
func heldElsewhere(t *testing.T, path string) bool {
	t.Helper()
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("lock path: %v", err)
	}
	defer f.Close() //nolint:errcheck
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return true
	}
	syscall.Flock(int(f.Fd()), syscall.LOCK_UN) //nolint:errcheck
	return false
}

// TestWaiterDuringRemovalLocksCurrentInode: a writer waiting on the lock
// while Remove deletes it must end up holding the file the path names, so
// nobody else can lock it meanwhile. Repeated, so both orders (the waiter
// opened the old inode before the unlink, or the new path after) run.
func TestWaiterDuringRemovalLocksCurrentInode(t *testing.T) {
	dir := t.TempDir()
	SetDirForTest(dir)
	t.Cleanup(func() { SetDirForTest("") })
	lock := filepath.Join(dir, "@1.json.lock")
	for i := range 20 {
		if err := Write("@1", WindowState{State: "working"}); err != nil {
			t.Fatal(err)
		}
		Revive("@1")
		release := lockForRemoval("@1", "test")
		got := make(chan func(), 1)
		go func() {
			unlock, err := lockWindow("@1")
			if err != nil {
				t.Error(err)
				got <- func() {}
				return
			}
			got <- unlock
		}()
		removeLocked("@1")
		release()
		unlock := <-got
		if !heldElsewhere(t, lock) {
			t.Fatalf("round %d: waiter holds an orphaned inode", i)
		}
		unlock()
	}
}

// TestTwoRemovesLeaveNoLock: the second Remove waits on the first's lock,
// retries on a fresh file and deletes that too.
func TestTwoRemovesLeaveNoLock(t *testing.T) {
	dir := t.TempDir()
	SetDirForTest(dir)
	t.Cleanup(func() { SetDirForTest("") })
	if err := Write("@1", WindowState{State: "working"}); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { Remove("@1"); close(done) }()
	Remove("@1")
	<-done
	if exists(filepath.Join(dir, "@1.json.lock")) {
		t.Error("lock file left behind")
	}
}

// TestPruneKeepsTombstoneRewrittenAfterCheck: Remove rewrites a tombstone
// between the prune's lockless expiry check and its removal. The prune
// re-checks under the lock and keeps the fresh one.
func TestPruneKeepsTombstoneRewrittenAfterCheck(t *testing.T) {
	rt, dir := pruneFixture(t)
	SetDirForTest(dir)
	t.Cleanup(func() { SetDirForTest(""); pruneCheckedHook = nil })
	now := time.Now()
	gone := filepath.Join(dir, "@4.gone")
	touch(t, gone, now.Add(-2*TombstoneTTL).UTC().Format(time.RFC3339Nano))
	pruneCheckedHook = func(id string) {
		if id == "@4" {
			Remove("@4")
		}
	}
	res := PruneSidecars(rt, now)
	if res.Tombstones != 0 {
		t.Errorf("result = %+v, want no tombstone removed", res)
	}
	data, err := os.ReadFile(gone)
	if err != nil {
		t.Fatalf("fresh tombstone deleted: %v", err)
	}
	at, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(data)))
	if err != nil || now.Sub(at) > TombstoneTTL {
		t.Errorf("tombstone = %q, want the fresh one", data)
	}
	if exists(filepath.Join(dir, "@4.json.lock")) {
		t.Error("prune left the lock file it created")
	}
}
